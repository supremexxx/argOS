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
	var found int
	err := a.db.QueryRowContext(ctx, `SELECT 1 FROM credentials c JOIN token_permissions tp ON tp.org_id=c.org_id AND tp.credential_id=c.credential_id JOIN grants g ON g.org_id=c.org_id AND g.user_id=c.user_id AND g.project_id=c.project_id AND g.permission=tp.permission JOIN memberships m ON m.org_id=g.org_id AND m.user_id=g.user_id WHERE c.org_id=$1 AND c.credential_id=$2 AND c.user_id=$3 AND c.project_id=$4 AND c.kind='token' AND c.revoked_at IS NULL AND c.expires_at>$5 AND tp.permission=$6 AND g.revoked_audit_id IS NULL AND EXISTS (SELECT 1 FROM `+resourceTable+` r WHERE r.project_id=c.project_id AND r.`+resourceID+`=$7) LIMIT 1`, member.OrganizationID, member.CredentialID, member.UserID, resource.Project, a.now().UTC().UnixMicro(), permission, resource.ID).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return platform.Forbidden
	}
	if err != nil {
		return dbError(ctx, err)
	}
	return nil
}
