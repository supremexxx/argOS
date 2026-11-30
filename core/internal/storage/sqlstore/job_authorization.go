package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/supremexxx/argOS/core/internal/authorization"
	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/jobs"
	"github.com/supremexxx/argOS/core/internal/platform"
)

// ChangeAuthorized checks the current token, grant and MFA proof in the same
// transaction as the state change and audit. PostgreSQL locks the relevant
// grant and permission rows; SQLite's write lock serializes the operation.
func (s *JobStore) ChangeAuthorized(ctx context.Context, principal identity.Principal, project platform.Project, jobID string, action jobs.Action) error {
	member, ok := principal.(identity.Member)
	if !ok || member.UserID == "" || member.OrganizationID == "" || member.CredentialID == "" || project == "" || jobID == "" {
		return platform.Forbidden
	}
	var permission string
	var operation authorization.Operation
	switch action {
	case jobs.Cancel:
		permission = "jobs.cancel"
		operation = authorization.CancelJob
	case jobs.Replay:
		permission = "jobs.replay"
		operation = authorization.ReplayJob
	default:
		return platform.Validation
	}
	audit, err := randomID()
	if err != nil {
		return platform.Unavailable
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return dbError(ctx, err)
	}
	defer tx.Rollback()
	if err = s.authorizeMutation(ctx, tx, member, project, permission, operation, false); err != nil {
		return err
	}
	var set, states string
	if action == jobs.Cancel {
		set = "state=CASE WHEN state='running' THEN 'cancel_requested' ELSE 'cancelled' END"
		states = "'pending','retry_wait','running'"
	} else {
		set = "state='pending',attempt=0,next_attempt_at=(" + s.now + ")"
		states = "'dead_letter'"
	}
	result, err := tx.ExecContext(ctx, s.query(`UPDATE jobs SET `+set+` WHERE project_id=$1 AND job_id=$2 AND state IN (`+states+`)`), project, jobID)
	if err != nil {
		return dbError(ctx, err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return dbError(ctx, err)
	}
	if n != 1 {
		var exists int
		err = tx.QueryRowContext(ctx, s.query(`SELECT 1 FROM jobs WHERE project_id=$1 AND job_id=$2`), project, jobID).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			return platform.NotFound
		}
		if err != nil {
			return dbError(ctx, err)
		}
		return platform.Conflict
	}
	actor := "token:" + member.CredentialID
	_, err = tx.ExecContext(ctx, s.query(`INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) VALUES($1,$2,$3,$4,'success',$5,(`+s.now+`))`), member.OrganizationID, audit, actor, string(action), jobID)
	if err != nil {
		return dbError(ctx, err)
	}
	if err = tx.Commit(); err != nil {
		return dbError(ctx, err)
	}
	return nil
}

// authorizeMutation rechecks and locks the credential, session, grants, role,
// and MFA proof inside the caller's mutation transaction.
func (s *JobStore) authorizeMutation(ctx context.Context, tx *sql.Tx, member identity.Member, project platform.Project, permission string, operation authorization.Operation, reauthenticated bool) error {
	// The credential lock prevents concurrent revocation during authorization.
	q := `UPDATE credentials SET expires_at=expires_at WHERE org_id=$1 AND credential_id=$2 AND user_id=$3 AND project_id=$4 AND kind IN ('token','user_session') AND revoked_at IS NULL AND expires_at>(` + s.now + `)`
	result, err := tx.ExecContext(ctx, s.query(q), member.OrganizationID, member.CredentialID, member.UserID, project)
	if err != nil {
		return dbError(ctx, err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return dbError(ctx, err)
	}
	if n != 1 {
		return platform.Forbidden
	}
	// Lock and revalidate cookie sessions in the same transaction as the job change.
	if member.SessionID != "" {
		q = `SELECT 1 FROM management_sessions WHERE org_id=$1 AND session_id=$2 AND source_credential_id=$3 AND revoked_at IS NULL AND idle_until>(` + s.now + `) AND expires_at>(` + s.now + `)`
		if !s.sqlite {
			q += ` FOR SHARE`
		}
		var found int
		err = tx.QueryRowContext(ctx, s.query(q), member.OrganizationID, member.SessionID, member.CredentialID).Scan(&found)
		if errors.Is(err, sql.ErrNoRows) {
			return platform.Forbidden
		}
		if err != nil {
			return dbError(ctx, err)
		}
	} else {
		var kind string
		err = tx.QueryRowContext(ctx, s.query(`SELECT kind FROM credentials WHERE org_id=$1 AND credential_id=$2`), member.OrganizationID, member.CredentialID).Scan(&kind)
		if err != nil {
			return dbError(ctx, err)
		}
		if kind != "token" {
			return platform.Forbidden
		}
	}
	q = `SELECT r.name, EXISTS (SELECT 1 FROM grants ga JOIN roles ra ON ra.org_id=ga.org_id AND ra.role_id=ga.role_id WHERE ga.org_id=c.org_id AND ga.user_id=c.user_id AND ga.revoked_audit_id IS NULL AND lower(ra.name) NOT IN ('viewer','reader','developer')) FROM credentials c JOIN token_permissions tp ON tp.org_id=c.org_id AND tp.credential_id=c.credential_id JOIN grants g ON g.org_id=c.org_id AND g.user_id=c.user_id AND g.project_id=c.project_id AND g.permission=tp.permission JOIN roles r ON r.org_id=g.org_id AND r.role_id=g.role_id JOIN memberships m ON m.org_id=g.org_id AND m.user_id=g.user_id WHERE c.org_id=$1 AND c.credential_id=$2 AND c.user_id=$3 AND c.project_id=$4 AND c.kind IN ('token','user_session') AND c.revoked_at IS NULL AND c.expires_at>(` + s.now + `) AND tp.permission=$5 AND g.revoked_audit_id IS NULL`
	if !s.sqlite {
		q += ` FOR SHARE OF tp,g,r,m`
	}
	rows, err := tx.QueryContext(ctx, s.query(q), member.OrganizationID, member.CredentialID, member.UserID, project, permission)
	if err != nil {
		return dbError(ctx, err)
	}
	type roleEntry struct {
		name     string
		required bool
	}
	var roles []roleEntry
	for rows.Next() {
		var role roleEntry
		if err = rows.Scan(&role.name, &role.required); err != nil {
			rows.Close()
			return dbError(ctx, err)
		}
		roles = append(roles, role)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return dbError(ctx, err)
	}
	if err = rows.Close(); err != nil {
		return dbError(ctx, err)
	}
	if len(roles) == 0 {
		return platform.Forbidden
	}
	verified := false
	if roles[0].required {
		q = `SELECT 1 FROM mfa_evidence WHERE org_id=$1 AND credential_id=$2 AND verified_until>(` + s.now + `)`
		if !s.sqlite {
			q += ` FOR SHARE`
		}
		var found int
		err = tx.QueryRowContext(ctx, s.query(q), member.OrganizationID, member.CredentialID).Scan(&found)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return dbError(ctx, err)
		}
		verified = err == nil
	}
	allowed := false
	for _, entry := range roles {
		role := authorization.Role(strings.ToLower(entry.name))
		switch role {
		case authorization.OrganizationOwner, authorization.ProjectAdmin, authorization.Developer, authorization.Viewer, authorization.InstanceAdmin:
		case "owner":
			role = authorization.OrganizationOwner
		case "reader":
			role = authorization.Viewer
		default:
			continue
		}
		decision, e := authorization.Evaluate(ctx, authorization.Request{Authenticated: true, Active: true, Role: role, PrincipalOrganization: member.OrganizationID, ResourceOrganization: member.OrganizationID, PrincipalProject: project, ResourceProject: project, Operation: operation, Granted: true, Token: true, TokenAllows: true, MFARequired: entry.required, MFAAuthenticated: verified, Reauthenticated: reauthenticated})
		if e == nil && decision.Audit {
			allowed = true
			break
		}
	}
	if !allowed {
		return platform.Forbidden
	}
	return nil
}
