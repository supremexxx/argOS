package sqlstore

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
)

// CollectionKeys stores only fingerprints; each collection credential has a
// project and environment selected by the operator, never by the SDK.
type CollectionKeys struct {
	db    *sql.DB
	guard Guard
}
type CreatedCollectionKey struct {
	ID          string           `json:"id"`
	Project     platform.Project `json:"project_id"`
	Environment string           `json:"environment_id"`
	ExpiresAt   time.Time        `json:"expires_at"`
	Secret      string           `json:"secret"`
}

func NewCollectionKeys(db *sql.DB) (*CollectionKeys, error) {
	if db == nil {
		return nil, platform.Validation
	}
	return &CollectionKeys{db: db}, nil
}

func (k *CollectionKeys) Create(ctx context.Context, project platform.Project, environment, actor string, expires time.Time) (CreatedCollectionKey, error) {
	var out CreatedCollectionKey
	now := time.Now().UTC()
	if project == "" || environment == "" || actor == "" || len(actor) > 256 || !expires.After(now) {
		return out, platform.Validation
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return out, platform.Unavailable
	}
	id, err := randomID()
	if err != nil {
		return out, platform.Unavailable
	}
	audit, err := randomID()
	if err != nil {
		return out, platform.Unavailable
	}
	digest := sha256.Sum256(raw[:])
	tx, err := k.db.BeginTx(ctx, nil)
	if err != nil {
		return out, dbError(ctx, err)
	}
	defer tx.Rollback()
	if err = k.guard.check(ctx, tx); err != nil {
		return out, err
	}
	var org string
	err = tx.QueryRowContext(ctx, `SELECT p.org_id FROM projects p JOIN environments e ON e.project_id=p.project_id WHERE p.project_id=$1 AND e.environment_id=$2`, project, environment).Scan(&org)
	if errors.Is(err, sql.ErrNoRows) {
		return out, platform.NotFound
	}
	if err != nil {
		return out, dbError(ctx, err)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO credentials(org_id,credential_id,project_id,kind,fingerprint,expires_at) VALUES($1,$2,$3,'ingestion',$4,$5)`, org, id, project, digest[:], expires.UTC().UnixMicro())
	if err != nil {
		return out, dbError(ctx, err)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO collection_key_scopes(org_id,credential_id,project_id,environment_id) VALUES($1,$2,$3,$4)`, org, id, project, environment)
	if err != nil {
		return out, dbError(ctx, err)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) VALUES($1,$2,$3,'collection_key.create','success',$4,$5)`, org, audit, actor, id, now.UnixMicro())
	if err != nil {
		return out, dbError(ctx, err)
	}
	if err = tx.Commit(); err != nil {
		return out, dbError(ctx, err)
	}
	return CreatedCollectionKey{ID: id, Project: project, Environment: environment, ExpiresAt: expires.UTC(), Secret: "argos_ingest_" + base64.RawURLEncoding.EncodeToString(raw[:])}, nil
}

// Resolve accepts only a canonical collection key, rejects management tokens
// and rechecks expiry, revocation, and the complete database-bound scope.
func (k *CollectionKeys) Resolve(ctx context.Context, secret string) (identity.Collector, error) {
	var c identity.Collector
	if !strings.HasPrefix(secret, "argos_ingest_") {
		return c, platform.Unauthorized
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(strings.TrimPrefix(secret, "argos_ingest_"))
	if err != nil || len(raw) != 32 {
		return c, platform.Unauthorized
	}
	digest := sha256.Sum256(raw)
	err = k.db.QueryRowContext(ctx, `SELECT c.project_id,c.credential_id,s.environment_id FROM credentials c JOIN collection_key_scopes s ON s.org_id=c.org_id AND s.credential_id=c.credential_id AND s.project_id=c.project_id WHERE c.fingerprint=$1 AND c.kind='ingestion' AND c.user_id IS NULL AND c.revoked_at IS NULL AND c.expires_at>$2`, digest[:], time.Now().UTC().UnixMicro()).Scan(&c.Project, &c.KeyID, &c.Environment)
	if errors.Is(err, sql.ErrNoRows) {
		return identity.Collector{}, platform.Unauthorized
	}
	if err != nil {
		return identity.Collector{}, dbError(ctx, err)
	}
	return c, nil
}

func (k *CollectionKeys) Revoke(ctx context.Context, project platform.Project, id, actor string) error {
	if project == "" || id == "" || actor == "" || len(actor) > 256 {
		return platform.Validation
	}
	audit, err := randomID()
	if err != nil {
		return platform.Unavailable
	}
	tx, err := k.db.BeginTx(ctx, nil)
	if err != nil {
		return dbError(ctx, err)
	}
	defer tx.Rollback()
	if err = k.guard.check(ctx, tx); err != nil {
		return err
	}
	now := time.Now().UTC().UnixMicro()
	var org string
	err = tx.QueryRowContext(ctx, `UPDATE credentials SET revoked_at=$1 WHERE project_id=$2 AND credential_id=$3 AND kind='ingestion' AND revoked_at IS NULL RETURNING org_id`, now, project, id).Scan(&org)
	if errors.Is(err, sql.ErrNoRows) {
		return platform.NotFound
	}
	if err != nil {
		return dbError(ctx, err)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) VALUES($1,$2,$3,'collection_key.revoke','success',$4,$5)`, org, audit, actor, id, now)
	if err != nil {
		return dbError(ctx, err)
	}
	if err = tx.Commit(); err != nil {
		return dbError(ctx, err)
	}
	return nil
}

// List returns metadata only, allowing a lost one-time secret to be revoked.
func (k *CollectionKeys) List(ctx context.Context, project platform.Project, limit int) ([]CollectionKeyInfo, error) {
	if project == "" || limit < 1 || limit > 1000 {
		return nil, platform.Validation
	}
	rows, err := k.db.QueryContext(ctx, `SELECT c.credential_id,s.environment_id,c.expires_at,c.revoked_at FROM credentials c JOIN collection_key_scopes s ON s.org_id=c.org_id AND s.credential_id=c.credential_id AND s.project_id=c.project_id WHERE c.project_id=$1 AND c.kind='ingestion' ORDER BY c.credential_id LIMIT $2`, project, limit)
	if err != nil {
		return nil, dbError(ctx, err)
	}
	defer rows.Close()
	out := []CollectionKeyInfo{}
	for rows.Next() {
		var item CollectionKeyInfo
		var expiry int64
		var revoked sql.NullInt64
		if err = rows.Scan(&item.ID, &item.Environment, &expiry, &revoked); err != nil {
			return nil, dbError(ctx, err)
		}
		item.Project = project
		item.ExpiresAt = time.UnixMicro(expiry).UTC()
		if revoked.Valid {
			at := time.UnixMicro(revoked.Int64).UTC()
			item.RevokedAt = &at
		}
		out = append(out, item)
	}
	if err = rows.Err(); err != nil {
		return nil, dbError(ctx, err)
	}
	return out, nil
}

type CollectionKeyInfo struct {
	ID          string           `json:"id"`
	Project     platform.Project `json:"project_id"`
	Environment string           `json:"environment_id"`
	ExpiresAt   time.Time        `json:"expires_at"`
	RevokedAt   *time.Time       `json:"revoked_at,omitempty"`
}
