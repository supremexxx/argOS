package sqlstore

import (
	"context"
	"strconv"
	"strings"

	"github.com/supremexxx/argOS/core/internal/authorization"
	"github.com/supremexxx/argOS/core/internal/grouping"
	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/privacy"
)

// ReadEvent returns a filtered event with authorization in the same database snapshot.
func (a *ManagementAccess) ReadEvent(ctx context.Context, principal identity.Principal, project platform.Project, id string) (privacy.Canonical, error) {
	fields, err := a.readResource(ctx, principal, project, id, "events")
	if err != nil {
		return privacy.Canonical{}, err
	}
	return privacy.Canonical{ID: fields[0], Kind: fields[1], JSON: fields[2]}, nil
}

// CanListEvents checks project-level scope without revealing whether events exist.
func (a *ManagementAccess) CanListEvents(ctx context.Context, principal identity.Principal, project platform.Project) error {
	_, err := a.readResource(ctx, principal, project, string(project), "event-list")
	return err
}

// CanListIssues checks project-level incident scope.
func (a *ManagementAccess) CanListIssues(ctx context.Context, principal identity.Principal, project platform.Project) error {
	_, err := a.readResource(ctx, principal, project, string(project), "issue-list")
	return err
}

// ReadIssue returns incident metadata with the same live authorization checks.
func (a *ManagementAccess) ReadIssue(ctx context.Context, principal identity.Principal, project platform.Project, id string) (grouping.Issue, error) {
	fields, err := a.readResource(ctx, principal, project, id, "issues")
	if err != nil {
		return grouping.Issue{}, err
	}
	updated, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil {
		return grouping.Issue{}, platform.Internal
	}
	return grouping.Issue{ID: fields[0], Status: fields[1], UpdatedAt: updated}, nil
}

func (a *ManagementAccess) readResource(ctx context.Context, principal identity.Principal, project platform.Project, id, kind string) ([3]string, error) {
	var empty [3]string
	member, ok := principal.(identity.Member)
	if !ok || member.UserID == "" || member.OrganizationID == "" || member.CredentialID == "" || project == "" || id == "" {
		return empty, platform.Forbidden
	}
	args := []any{a.now().UTC().UnixMicro(), member.OrganizationID, member.CredentialID, member.UserID, project, id}
	var columns, join, condition, permission string
	switch kind {
	case "events":
		columns = "e.wire_id,e.event_type,p.body"
		join = "JOIN events e ON e.project_id=c.project_id JOIN event_payloads p ON p.project_id=e.project_id AND p.event_id=e.event_id"
		condition = "e.event_id"
		permission = "events.read"
	case "event-check":
		columns = "CAST(e.event_id AS TEXT),'',''"
		join = "JOIN events e ON e.project_id=c.project_id"
		condition = "e.event_id"
		permission = "events.read"
	case "issue-check":
		columns = "CAST(i.issue_id AS TEXT),'',''"
		join = "JOIN issues i ON i.project_id=c.project_id"
		condition = "i.issue_id"
		permission = "issues.read"
	case "event-list":
		columns = "CAST(c.project_id AS TEXT),'',''"
		join = ""
		condition = "c.project_id"
		permission = "events.read"
	case "issue-list":
		columns = "CAST(c.project_id AS TEXT),'',''"
		join = ""
		condition = "c.project_id"
		permission = "issues.read"
	case "issues":
		columns = "i.issue_id,i.status,CAST(i.updated_at AS TEXT)"
		join = "JOIN issues i ON i.project_id=c.project_id"
		condition = "i.issue_id"
		permission = "issues.read"
	default:
		return empty, platform.Forbidden
	}
	q := `SELECT ` + columns + `,r.name,
 EXISTS (SELECT 1 FROM grants ga JOIN roles ra ON ra.org_id=ga.org_id AND ra.role_id=ga.role_id WHERE ga.org_id=c.org_id AND ga.user_id=c.user_id AND ga.revoked_audit_id IS NULL AND lower(ra.name) NOT IN ('viewer','reader','developer')),
 EXISTS (SELECT 1 FROM mfa_evidence me WHERE me.org_id=c.org_id AND me.credential_id=c.credential_id AND me.verified_until>$1)
 FROM credentials c JOIN token_permissions tp ON tp.org_id=c.org_id AND tp.credential_id=c.credential_id AND tp.permission='` + permission + `'
 JOIN grants g ON g.org_id=c.org_id AND g.user_id=c.user_id AND g.project_id=c.project_id AND g.permission=tp.permission AND g.revoked_audit_id IS NULL
 JOIN roles r ON r.org_id=g.org_id AND r.role_id=g.role_id JOIN memberships m ON m.org_id=g.org_id AND m.user_id=g.user_id ` + join + `
 WHERE c.org_id=$2 AND c.credential_id=$3 AND c.user_id=$4 AND c.project_id=$5 AND ` + condition + `=$6 AND c.revoked_at IS NULL AND c.expires_at>$1`
	if member.SessionID != "" {
		q += ` AND c.kind='user_session' AND EXISTS (SELECT 1 FROM management_sessions ss WHERE ss.org_id=c.org_id AND ss.session_id=$7 AND ss.source_credential_id=c.credential_id AND ss.revoked_at IS NULL AND ss.idle_until>$1 AND ss.expires_at>$1)`
		args = append(args, member.SessionID)
	} else {
		q += ` AND c.kind='token'`
	}
	rows, err := a.db.QueryContext(ctx, q, args...)
	if err != nil {
		return empty, dbError(ctx, err)
	}
	defer rows.Close()
	for rows.Next() {
		var fields [3]string
		var name string
		var required, verified bool
		if err = rows.Scan(&fields[0], &fields[1], &fields[2], &name, &required, &verified); err != nil {
			return empty, dbError(ctx, err)
		}
		role := authorization.Role(strings.ToLower(name))
		switch role {
		case "owner":
			role = authorization.OrganizationOwner
		case "reader":
			role = authorization.Viewer
		}
		_, err = authorization.Evaluate(ctx, authorization.Request{Authenticated: true, Active: true, Role: role, PrincipalOrganization: member.OrganizationID, ResourceOrganization: member.OrganizationID, PrincipalProject: project, ResourceProject: project, Operation: authorization.ReadTelemetry, Granted: true, Token: true, TokenAllows: true, MFARequired: required, MFAAuthenticated: verified})
		if err == nil {
			return fields, nil
		}
	}
	if err = rows.Err(); err != nil {
		return empty, dbError(ctx, err)
	}
	if ctx.Err() != nil {
		return empty, platform.Deadline
	}
	return empty, platform.NotFound
}
