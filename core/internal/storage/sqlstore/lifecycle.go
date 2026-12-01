package sqlstore

import (
	"context"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"time"

	"github.com/supremexxx/argOS/core/internal/platform"
)

const maxOverlap = 30 * 24 * time.Hour

// Rotated is the replacement credential. Its secret is shown once.
type Rotated struct {
	ID         string    `json:"id"`
	Replaces   string    `json:"replaces"`
	ExpiresAt  time.Time `json:"expires_at"`
	OldExpires time.Time `json:"replaced_expires_at"`
	Secret     string    `json:"secret"`
}

// Rotate replaces a live collection key or management token with a new secret
// of the same scope. The old one keeps working until the overlap ends, and is
// never extended. kind is "ingestion" or "token".
func (a *TokenAdmin) Rotate(ctx context.Context, project platform.Project, id, kind, actor string, expires time.Time, overlap time.Duration) (Rotated, error) {
	var empty Rotated
	now := time.Now().UTC()
	prefix := map[string]string{"ingestion": "argos_ingest_", "token": "argos_"}[kind]
	if project == "" || id == "" || prefix == "" || actor == "" || len(actor) > 256 || !expires.After(now) || overlap < 0 || overlap > maxOverlap {
		return empty, platform.Validation
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return empty, platform.Unavailable
	}
	digest := sha256.Sum256(raw[:])
	next, err := randomID()
	if err != nil {
		return empty, platform.Unavailable
	}
	audit, err := randomID()
	if err != nil {
		return empty, platform.Unavailable
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return empty, dbError(ctx, err)
	}
	defer tx.Rollback()
	if err = a.guard.check(ctx, tx); err != nil {
		return empty, err
	}
	n, err := affected(ctx, tx, `UPDATE credentials SET expires_at=expires_at WHERE project_id=$1 AND credential_id=$2 AND kind=$3 AND revoked_at IS NULL AND expires_at>$4`, project, id, kind, now.UnixMicro())
	if err != nil {
		return empty, err
	}
	if n != 1 {
		return empty, platform.NotFound
	}
	var org string
	var user sql.NullString
	var oldExpiry int64
	if err = tx.QueryRowContext(ctx, `SELECT org_id,user_id,expires_at FROM credentials WHERE project_id=$1 AND credential_id=$2`, project, id).Scan(&org, &user, &oldExpiry); err != nil {
		return empty, dbError(ctx, err)
	}
	var owner any
	if user.Valid {
		owner = user.String
	}
	if _, err = affected(ctx, tx, `INSERT INTO credentials(org_id,credential_id,project_id,user_id,kind,fingerprint,expires_at) VALUES($1,$2,$3,$4,$5,$6,$7)`, org, next, project, owner, kind, digest[:], expires.UTC().UnixMicro()); err != nil {
		return empty, err
	}
	if kind == "ingestion" {
		n, err = affected(ctx, tx, `INSERT INTO collection_key_scopes(org_id,credential_id,project_id,environment_id) SELECT org_id,$1,project_id,environment_id FROM collection_key_scopes WHERE org_id=$2 AND credential_id=$3`, next, org, id)
	} else {
		// Only permissions the owner still holds are carried over.
		n, err = affected(ctx, tx, `INSERT INTO token_permissions(org_id,credential_id,permission) SELECT p.org_id,$1,p.permission FROM token_permissions p WHERE p.org_id=$2 AND p.credential_id=$3
 AND EXISTS (SELECT 1 FROM grants g WHERE g.org_id=p.org_id AND g.project_id=$4 AND g.user_id=$5 AND g.permission=p.permission AND g.revoked_audit_id IS NULL)`, next, org, id, project, owner)
	}
	if err != nil {
		return empty, err
	}
	if n < 1 {
		return empty, platform.Forbidden
	}
	limit := now.Add(overlap).UnixMicro()
	if limit < oldExpiry {
		oldExpiry = limit
		if _, err = affected(ctx, tx, `UPDATE credentials SET expires_at=$1 WHERE project_id=$2 AND credential_id=$3`, oldExpiry, project, id); err != nil {
			return empty, err
		}
	}
	if _, err = affected(ctx, tx, `INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) VALUES($1,$2,$3,$4,'success',$5,$6)`, org, audit, actor, "credential.rotate."+kind, id, now.UnixMicro()); err != nil {
		return empty, err
	}
	if err = tx.Commit(); err != nil {
		return empty, dbError(ctx, err)
	}
	return Rotated{ID: next, Replaces: id, ExpiresAt: expires.UTC(), OldExpires: time.UnixMicro(oldExpiry).UTC(), Secret: prefix + base64.RawURLEncoding.EncodeToString(raw[:])}, nil
}

// Rekey re-encrypts every TOTP secret under a new key in one transaction and
// returns how many were changed. Servers must then be restarted with that key.
func (m *MFA) Rekey(ctx context.Context, next *MFA, actor string) (int, error) {
	if next == nil || actor == "" || len(actor) > 256 {
		return 0, platform.Validation
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, dbError(ctx, err)
	}
	defer tx.Rollback()
	if _, err = affected(ctx, tx, `UPDATE mfa_totp SET failures=failures`); err != nil {
		return 0, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT org_id,user_id,encrypted_secret FROM mfa_totp`)
	if err != nil {
		return 0, dbError(ctx, err)
	}
	defer rows.Close()
	type factor struct {
		org, user string
		encrypted []byte
	}
	var factors []factor
	for rows.Next() {
		var f factor
		if err = rows.Scan(&f.org, &f.user, &f.encrypted); err != nil {
			return 0, dbError(ctx, err)
		}
		factors = append(factors, f)
	}
	if err = rows.Err(); err != nil {
		return 0, dbError(ctx, err)
	}
	rows.Close()
	organizations := map[string]bool{}
	for _, f := range factors {
		sealed, err := reseal(m.aead, next.aead, f.encrypted, mfaAAD(f.org, f.user))
		if err != nil {
			return 0, err
		}
		if _, err = affected(ctx, tx, `UPDATE mfa_totp SET encrypted_secret=$1 WHERE org_id=$2 AND user_id=$3`, sealed, f.org, f.user); err != nil {
			return 0, err
		}
		organizations[f.org] = true
	}
	for org := range organizations {
		audit, err := randomID()
		if err != nil {
			return 0, platform.Unavailable
		}
		if _, err = affected(ctx, tx, `INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) VALUES($1,$2,$3,'mfa.rekey','success',$4,$5)`, org, audit, actor, org, time.Now().UTC().UnixMicro()); err != nil {
			return 0, err
		}
	}
	if err = tx.Commit(); err != nil {
		return 0, dbError(ctx, err)
	}
	return len(factors), nil
}

func reseal(from, to cipher.AEAD, sealed, data []byte) ([]byte, error) {
	if len(sealed) < from.NonceSize() {
		return nil, platform.Internal
	}
	secret, err := from.Open(nil, sealed[:from.NonceSize()], sealed[from.NonceSize():], data)
	if err != nil {
		// The current key does not open this factor: change nothing.
		return nil, platform.Validation
	}
	nonce := make([]byte, to.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return nil, platform.Unavailable
	}
	return to.Seal(nonce, nonce, secret, data), nil
}

// AuditEntry is one line of an organization's history.
type AuditEntry struct {
	ID         string    `json:"audit_id"`
	Actor      string    `json:"actor"`
	Action     string    `json:"action"`
	Result     string    `json:"result"`
	Resource   string    `json:"resource"`
	RecordedAt time.Time `json:"recorded_at"`
}

// DataAdmin performs audited local operations on stored data.
type DataAdmin struct {
	db *sql.DB
	// purgeLocks are taken before a purge, so that nothing arrives or is
	// processed while it runs. SQLite already serializes writers.
	purgeLocks []string
}

func NewDataAdmin(db *sql.DB, engine string) (*DataAdmin, error) {
	if db == nil {
		return nil, platform.Validation
	}
	switch engine {
	case "sqlite3":
		return &DataAdmin{db: db}, nil
	case "postgres":
		// Ingestion writes the receipt first and workers the job first.
		return &DataAdmin{db: db, purgeLocks: []string{`LOCK TABLE event_dedup IN EXCLUSIVE MODE`, `LOCK TABLE jobs IN EXCLUSIVE MODE`, `LOCK TABLE events IN EXCLUSIVE MODE`}}, nil
	default:
		return nil, platform.Validation
	}
}

// Audit returns the newest entries of an organization.
func (d *DataAdmin) Audit(ctx context.Context, org string, limit int) ([]AuditEntry, error) {
	if org == "" || limit < 1 || limit > 1000 {
		return nil, platform.Validation
	}
	rows, err := d.db.QueryContext(ctx, `SELECT audit_id,actor,action,result,resource,recorded_at FROM audit_logs WHERE org_id=$1 ORDER BY recorded_at DESC,audit_id LIMIT $2`, org, limit)
	if err != nil {
		return nil, dbError(ctx, err)
	}
	defer rows.Close()
	out := []AuditEntry{}
	for rows.Next() {
		var entry AuditEntry
		var at int64
		if err = rows.Scan(&entry.ID, &entry.Actor, &entry.Action, &entry.Result, &entry.Resource, &at); err != nil {
			return nil, dbError(ctx, err)
		}
		entry.RecordedAt = time.UnixMicro(at).UTC()
		out = append(out, entry)
	}
	if err = rows.Err(); err != nil {
		return nil, dbError(ctx, err)
	}
	return out, nil
}

func (d *DataAdmin) organization(ctx context.Context, project platform.Project) (string, error) {
	var org string
	if err := d.db.QueryRowContext(ctx, `SELECT org_id FROM projects WHERE project_id=$1`, project).Scan(&org); err != nil {
		return "", dbError(ctx, err)
	}
	return org, nil
}

// Export passes every retained filtered event of a project to emit, in event ID
// order. The audit entry is committed before the first event is read.
func (d *DataAdmin) Export(ctx context.Context, project platform.Project, actor string, emit func(string) error) (int, error) {
	if project == "" || actor == "" || len(actor) > 256 || emit == nil {
		return 0, platform.Validation
	}
	org, err := d.organization(ctx, project)
	if err != nil {
		return 0, err
	}
	audit, err := randomID()
	if err != nil {
		return 0, platform.Unavailable
	}
	if _, err = affected(ctx, d.db, `INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) VALUES($1,$2,$3,'project.export','success',$4,$5)`, org, audit, actor, project, time.Now().UTC().UnixMicro()); err != nil {
		return 0, err
	}
	count := 0
	after := "00000000-0000-0000-0000-000000000000"
	for {
		rows, err := d.db.QueryContext(ctx, `SELECT event_id,body FROM event_payloads WHERE project_id=$1 AND event_id>$2 ORDER BY event_id LIMIT 200`, project, after)
		if err != nil {
			return count, dbError(ctx, err)
		}
		var page []string
		for rows.Next() {
			var body string
			if err = rows.Scan(&after, &body); err != nil {
				rows.Close()
				return count, dbError(ctx, err)
			}
			page = append(page, body)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return count, dbError(ctx, err)
		}
		if len(page) == 0 {
			return count, nil
		}
		for _, body := range page {
			if err = emit(body); err != nil {
				return count, err
			}
			count++
		}
	}
}

// DeleteEvent removes one event, its projections and its job. The receipt stays
// until it expires, so that a retry cannot bring the event back.
func (d *DataAdmin) DeleteEvent(ctx context.Context, project platform.Project, event, actor string) error {
	if project == "" || event == "" {
		return platform.Validation
	}
	return d.change(ctx, project, actor, "data.delete.event", event, nil, func(tx *sql.Tx) error {
		n, err := affected(ctx, tx, `DELETE FROM events WHERE project_id=$1 AND event_id=$2`, project, event)
		if err != nil {
			return err
		}
		if n != 1 {
			return platform.NotFound
		}
		_, err = affected(ctx, tx, `DELETE FROM jobs WHERE project_id=$1 AND job_id=$2`, project, event)
		return err
	})
}

// PurgeProject erases a project's telemetry and incidents. confirm must equal
// the project slug. Configuration, members, keys and audit remain, as do copies
// held in backups.
func (d *DataAdmin) PurgeProject(ctx context.Context, project platform.Project, confirm, actor string) error {
	if project == "" || confirm == "" {
		return platform.Validation
	}
	return d.change(ctx, project, actor, "data.purge.project", string(project), d.purgeLocks, func(tx *sql.Tx) error {
		var slug string
		if err := tx.QueryRowContext(ctx, `SELECT slug FROM projects WHERE project_id=$1`, project).Scan(&slug); err != nil {
			return dbError(ctx, err)
		}
		if slug != confirm {
			return platform.Conflict
		}
		for _, table := range []string{"events", "jobs", "logs", "spans", "traces", "issue_fingerprints", "issues", "metric_samples", "metric_rollups", "metric_series"} {
			if _, err := affected(ctx, tx, `DELETE FROM `+table+` WHERE project_id=$1`, project); err != nil {
				return err
			}
		}
		return nil
	})
}

// change runs a deletion and its audit entry in one transaction.
func (d *DataAdmin) change(ctx context.Context, project platform.Project, actor, action, resource string, locks []string, apply func(*sql.Tx) error) error {
	if actor == "" || len(actor) > 256 {
		return platform.Validation
	}
	audit, err := randomID()
	if err != nil {
		return platform.Unavailable
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return dbError(ctx, err)
	}
	defer tx.Rollback()
	for _, lock := range locks {
		if _, err = affected(ctx, tx, lock); err != nil {
			return err
		}
	}
	n, err := affected(ctx, tx, `UPDATE projects SET slug=slug WHERE project_id=$1`, project)
	if err != nil {
		return err
	}
	if n != 1 {
		return platform.NotFound
	}
	if err = apply(tx); err != nil {
		var code platform.Code
		if errors.As(err, &code) {
			return code
		}
		return dbError(ctx, err)
	}
	if _, err = affected(ctx, tx, `INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) SELECT org_id,$1,$2,$3,'success',$4,$5 FROM projects WHERE project_id=$6`, audit, actor, action, resource, time.Now().UTC().UnixMicro(), project); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return dbError(ctx, err)
	}
	return nil
}
