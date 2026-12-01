package sqlstore

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/supremexxx/argOS/core/internal/platform"
)

type TokenInfo struct {
	ID          string     `json:"id"`
	Project     string     `json:"project_id"`
	User        string     `json:"user_id"`
	ExpiresAt   time.Time  `json:"expires_at"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
	Permissions []string   `json:"permissions"`
}
type CreatedToken struct {
	TokenInfo
	Secret string `json:"secret"`
}
type TokenAdmin struct {
	db    *sql.DB
	guard Guard
}

func NewTokenAdmin(db *sql.DB) (*TokenAdmin, error) {
	if db == nil {
		return nil, platform.Validation
	}
	return &TokenAdmin{db: db}, nil
}
func randomID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 15) | 0x40
	b[8] = (b[8] & 63) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}

// Create is a privileged local operation. The caller must establish operator
// identity. Permissions must already be active grants for the project member.
func (a *TokenAdmin) Create(ctx context.Context, project platform.Project, user, actor string, expires time.Time, permissions []string) (CreatedToken, error) {
	var out CreatedToken
	now := time.Now().UTC()
	if project == "" || user == "" || actor == "" || len(actor) > 256 || !expires.After(now) || len(permissions) < 1 || len(permissions) > 6 {
		return out, platform.Validation
	}
	seen := map[string]bool{}
	for _, p := range permissions {
		if (p != "events.read" && p != "issues.read" && p != "jobs.cancel" && p != "jobs.replay" && p != "issues.triage" && p != "events.export") || seen[p] {
			return out, platform.Validation
		}
		seen[p] = true
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return out, platform.Unavailable
	}
	credential, err := randomID()
	if err != nil {
		return out, platform.Unavailable
	}
	audit, err := randomID()
	if err != nil {
		return out, platform.Unavailable
	}
	digest := sha256.Sum256(secret[:])
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return out, dbError(ctx, err)
	}
	defer tx.Rollback()
	var org string
	err = tx.QueryRowContext(ctx, `SELECT p.org_id FROM projects p JOIN memberships m ON m.org_id=p.org_id WHERE p.project_id=$1 AND m.user_id=$2`, project, user).Scan(&org)
	if errors.Is(err, sql.ErrNoRows) {
		return out, platform.Forbidden
	}
	if err != nil {
		return out, dbError(ctx, err)
	}
	for _, p := range permissions {
		var ok int
		err = tx.QueryRowContext(ctx, `SELECT 1 FROM grants WHERE project_id=$1 AND user_id=$2 AND permission=$3 AND revoked_audit_id IS NULL LIMIT 1`, project, user, p).Scan(&ok)
		if errors.Is(err, sql.ErrNoRows) {
			return out, platform.Forbidden
		}
		if err != nil {
			return out, dbError(ctx, err)
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO credentials(org_id,credential_id,project_id,user_id,kind,fingerprint,expires_at) VALUES($1,$2,$3,$4,'token',$5,$6)`, org, credential, project, user, digest[:], expires.UTC().UnixMicro())
	if err != nil {
		return out, dbError(ctx, err)
	}
	for _, p := range permissions {
		_, err = tx.ExecContext(ctx, `INSERT INTO token_permissions(org_id,credential_id,permission) VALUES($1,$2,$3)`, org, credential, p)
		if err != nil {
			return out, dbError(ctx, err)
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) VALUES($1,$2,$3,'token.create','success',$4,$5)`, org, audit, actor, credential, now.UnixMicro())
	if err != nil {
		return out, dbError(ctx, err)
	}
	if err = tx.Commit(); err != nil {
		return out, dbError(ctx, err)
	}
	return CreatedToken{TokenInfo: TokenInfo{ID: credential, Project: string(project), User: user, ExpiresAt: expires.UTC(), Permissions: append([]string(nil), permissions...)}, Secret: "argos_" + base64.RawURLEncoding.EncodeToString(secret[:])}, nil
}

// Revoke is idempotent and audits the first successful transition.
func (a *TokenAdmin) Revoke(ctx context.Context, project platform.Project, id, actor string) error {
	if project == "" || id == "" || actor == "" || len(actor) > 256 {
		return platform.Validation
	}
	audit, err := randomID()
	if err != nil {
		return platform.Unavailable
	}
	now := time.Now().UTC().UnixMicro()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return dbError(ctx, err)
	}
	defer tx.Rollback()
	var org string
	err = tx.QueryRowContext(ctx, `UPDATE credentials SET revoked_at=$1 WHERE project_id=$2 AND credential_id=$3 AND kind='token' AND revoked_at IS NULL RETURNING org_id`, now, project, id).Scan(&org)
	if errors.Is(err, sql.ErrNoRows) {
		var exists int
		err = tx.QueryRowContext(ctx, `SELECT 1 FROM credentials WHERE project_id=$1 AND credential_id=$2 AND kind='token' AND revoked_at IS NOT NULL`, project, id).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			return platform.NotFound
		}
		if err != nil {
			return dbError(ctx, err)
		}
		if err = tx.Commit(); err != nil {
			return dbError(ctx, err)
		}
		return nil
	}
	if err != nil {
		return dbError(ctx, err)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) VALUES($1,$2,$3,'token.revoke','success',$4,$5)`, org, audit, actor, id, now)
	if err != nil {
		return dbError(ctx, err)
	}
	if err = tx.Commit(); err != nil {
		return dbError(ctx, err)
	}
	return nil
}

// List returns metadata only. Permissions are included and fingerprints omitted.
func (a *TokenAdmin) List(ctx context.Context, project platform.Project, user string, limit int) ([]TokenInfo, error) {
	if project == "" || user == "" || limit < 1 || limit > 1000 {
		return nil, platform.Validation
	}
	rows, err := a.db.QueryContext(ctx, `SELECT c.credential_id,c.expires_at,c.revoked_at,tp.permission FROM credentials c LEFT JOIN token_permissions tp ON tp.org_id=c.org_id AND tp.credential_id=c.credential_id WHERE c.project_id=$1 AND c.user_id=$2 AND c.kind='token' AND c.credential_id IN (SELECT credential_id FROM credentials WHERE project_id=$1 AND user_id=$2 AND kind='token' ORDER BY credential_id LIMIT $3) ORDER BY c.credential_id,tp.permission`, project, user, limit)
	if err != nil {
		return nil, dbError(ctx, err)
	}
	defer rows.Close()
	out := []TokenInfo{}
	for rows.Next() {
		var id string
		var expires int64
		var revoked sql.NullInt64
		var permission sql.NullString
		if err = rows.Scan(&id, &expires, &revoked, &permission); err != nil {
			return nil, dbError(ctx, err)
		}
		if len(out) == 0 || out[len(out)-1].ID != id {
			info := TokenInfo{ID: id, Project: string(project), User: user, ExpiresAt: time.UnixMicro(expires).UTC(), Permissions: []string{}}
			if revoked.Valid {
				at := time.UnixMicro(revoked.Int64).UTC()
				info.RevokedAt = &at
			}
			out = append(out, info)
		}
		if permission.Valid {
			out[len(out)-1].Permissions = append(out[len(out)-1].Permissions, permission.String)
		}
	}
	if err = rows.Err(); err != nil {
		return nil, dbError(ctx, err)
	}
	return out, nil
}
