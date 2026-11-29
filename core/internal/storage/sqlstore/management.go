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

// Check revalidates the same server-resolved resource policy used by direct reads.
func (a *ManagementAccess) Check(ctx context.Context, principal identity.Principal, action authorization.Action, resource authorization.Resource) error {
	if action != authorization.Read || resource.Project == "" || resource.ID == "" {
		return platform.Forbidden
	}
	var kind string
	switch resource.Kind {
	case "events":
		kind = "event-check"
	case "issues":
		kind = "issue-check"
	default:
		return platform.Forbidden
	}
	_, err := a.readResource(ctx, principal, resource.Project, resource.ID, kind)
	if errors.Is(err, platform.NotFound) {
		return platform.Forbidden
	}
	return err
}
