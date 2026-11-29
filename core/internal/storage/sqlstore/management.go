package sqlstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/supremexxx/argOS/core/internal/authorization"
	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
)

// ManagementAccess authenticates opaque 32-byte bearer tokens and verifies
// scoped grants. The database stores only the SHA-256 fingerprint.
type ManagementAccess struct {
	db  *sql.DB
	now func() time.Time
}

func NewManagementAccess(db *sql.DB) (*ManagementAccess, error) {
	if db == nil {
		return nil, platform.Validation
	}
	return &ManagementAccess{db: db, now: time.Now}, nil
}

func (a *ManagementAccess) Authenticate(r *http.Request) (identity.Principal, error) {
	headers := r.Header.Values("Authorization")
	if len(headers) != 1 {
		return nil, platform.Unauthorized
	}
	scheme, encoded, ok := strings.Cut(headers[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || len(encoded) != 49 || !strings.HasPrefix(encoded, "argos_") {
		return nil, platform.Unauthorized
	}
	secret, err := base64.RawURLEncoding.Strict().DecodeString(strings.TrimPrefix(encoded, "argos_"))
	if err != nil || len(secret) != 32 {
		return nil, platform.Unauthorized
	}
	digest := sha256.Sum256(secret)
	var user, credential, org string
	err = a.db.QueryRowContext(r.Context(), `SELECT user_id,credential_id,org_id FROM credentials WHERE fingerprint=$1 AND kind='token' AND project_id IS NOT NULL AND revoked_at IS NULL AND expires_at>$2`, digest[:], a.now().UTC().UnixMicro()).Scan(&user, &credential, &org)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, platform.Unauthorized
	}
	if err != nil {
		return nil, dbError(r.Context(), err)
	}
	return identity.Member{UserID: user, CredentialID: credential, OrganizationID: org}, nil
}

// Check intersects the token's explicit scope with its owner's active grant.
// The credential, expiration and grant are rechecked for every resource.
func (a *ManagementAccess) Check(ctx context.Context, principal identity.Principal, action authorization.Action, resource authorization.Resource) error {
	member, ok := principal.(identity.Member)
	if !ok || member.UserID == "" || member.CredentialID == "" || member.OrganizationID == "" {
		return platform.Forbidden
	}
	if action != authorization.Read || resource.Project == "" || resource.ID == "" {
		return platform.Forbidden
	}
	var permission, resourceTable, resourceID string
	switch resource.Kind {
	case "events":
		permission = "events.read"
		resourceTable, resourceID = "events", "event_id"
	case "issues":
		permission = "issues.read"
		resourceTable, resourceID = "issues", "issue_id"
	default:
		return platform.Forbidden
	}
	// A member with any administrative grant in the organization must have MFA, even
	// if a second, less-privileged role also grants this read.
	query := `SELECT r.name, EXISTS (SELECT 1 FROM grants ga JOIN roles ra ON ra.org_id=ga.org_id AND ra.role_id=ga.role_id WHERE ga.org_id=c.org_id AND ga.user_id=c.user_id AND ga.revoked_audit_id IS NULL AND lower(ra.name) NOT IN ('viewer','reader','developer')), EXISTS (SELECT 1 FROM mfa_evidence me WHERE me.org_id=c.org_id AND me.credential_id=c.credential_id AND me.verified_until>$1) FROM credentials c JOIN token_permissions tp ON tp.org_id=c.org_id AND tp.credential_id=c.credential_id JOIN grants g ON g.org_id=c.org_id AND g.user_id=c.user_id AND g.project_id=c.project_id AND g.permission=tp.permission JOIN roles r ON r.org_id=g.org_id AND r.role_id=g.role_id JOIN memberships m ON m.org_id=g.org_id AND m.user_id=g.user_id WHERE c.org_id=$2 AND c.credential_id=$3 AND c.user_id=$4 AND c.project_id=$5 AND c.kind IN ('token','user_session') AND c.revoked_at IS NULL AND c.expires_at>$1 AND tp.permission=$6 AND g.revoked_audit_id IS NULL AND EXISTS (SELECT 1 FROM ` + resourceTable + ` item WHERE item.project_id=c.project_id AND item.` + resourceID + `=$7)`
	args := []any{a.now().UTC().UnixMicro(), member.OrganizationID, member.CredentialID, member.UserID, resource.Project, permission, resource.ID}
	if member.SessionID != "" {
		query += ` AND c.kind='user_session' AND EXISTS (SELECT 1 FROM management_sessions ss WHERE ss.org_id=c.org_id AND ss.session_id=$8 AND ss.source_credential_id=c.credential_id AND ss.revoked_at IS NULL AND ss.idle_until>$1 AND ss.expires_at>$1)`
		args = append(args, member.SessionID)
	} else {
		query += ` AND c.kind='token'`
	}
	rows, err := a.db.QueryContext(ctx, query, args...)
	if err != nil {
		return dbError(ctx, err)
	}
	defer rows.Close()
	for rows.Next() {
		var roleName string
		var required, verified bool
		if err = rows.Scan(&roleName, &required, &verified); err != nil {
			return dbError(ctx, err)
		}
		role := authorization.Role(strings.ToLower(roleName))
		switch role {
		case authorization.OrganizationOwner, authorization.ProjectAdmin, authorization.Developer, authorization.Viewer, authorization.InstanceAdmin:
		case "owner":
			role = authorization.OrganizationOwner
		case "reader":
			role = authorization.Viewer
		default:
			continue
		}
		_, err = authorization.Evaluate(ctx, authorization.Request{Authenticated: true, Active: true, Role: role, PrincipalOrganization: member.OrganizationID, ResourceOrganization: member.OrganizationID, PrincipalProject: resource.Project, ResourceProject: resource.Project, Operation: authorization.ReadTelemetry, Granted: true, Token: true, TokenAllows: true, MFARequired: required, MFAAuthenticated: verified})
		if err == nil {
			return nil
		}
	}
	if err = rows.Err(); err != nil {
		return dbError(ctx, err)
	}
	return platform.Forbidden
}
