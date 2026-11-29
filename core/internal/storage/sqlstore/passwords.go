package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
)

type Passwords struct {
	db     *sql.DB
	hasher *identity.PasswordHasher
	now    func() time.Time
}

func NewPasswords(db *sql.DB, hasher *identity.PasswordHasher) (*Passwords, error) {
	if db == nil || hasher == nil {
		return nil, platform.Validation
	}
	return &Passwords{db: db, hasher: hasher, now: time.Now}, nil
}

// Set is a privileged local operation; it atomically revokes existing browser
// sessions and records an audit entry in every organization of the member.
func (p *Passwords) Set(ctx context.Context, user, actor, password string) error {
	if user == "" || actor == "" || len(actor) > 256 {
		return platform.Validation
	}
	salt, hash, err := p.hasher.Hash(ctx, password)
	if err != nil {
		return err
	}
	now := p.now().UTC().UnixMicro()
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return dbError(ctx, err)
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT org_id FROM memberships WHERE user_id=$1 ORDER BY org_id`, user)
	if err != nil {
		return dbError(ctx, err)
	}
	var organizations []string
	for rows.Next() {
		var org string
		if err = rows.Scan(&org); err != nil {
			rows.Close()
			return dbError(ctx, err)
		}
		organizations = append(organizations, org)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return dbError(ctx, err)
	}
	if err = rows.Close(); err != nil {
		return dbError(ctx, err)
	}
	if len(organizations) == 0 {
		return platform.NotFound
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO user_passwords(user_id,salt,password_hash,changed_at) VALUES($1,$2,$3,$4) ON CONFLICT(user_id) DO UPDATE SET salt=excluded.salt,password_hash=excluded.password_hash,changed_at=excluded.changed_at,failures=0,blocked_until=0`, user, salt, hash, now)
	if err != nil {
		return dbError(ctx, err)
	}
	// Serialize password changes with exchanges of existing bearer tokens.
	_, err = tx.ExecContext(ctx, `UPDATE credentials SET expires_at=expires_at WHERE user_id=$1 AND kind='token'`, user)
	if err != nil {
		return dbError(ctx, err)
	}
	_, err = tx.ExecContext(ctx, `UPDATE management_sessions SET revoked_at=$1 WHERE user_id=$2 AND revoked_at IS NULL`, now, user)
	if err != nil {
		return dbError(ctx, err)
	}
	_, err = tx.ExecContext(ctx, `UPDATE credentials SET revoked_at=$1 WHERE user_id=$2 AND kind='user_session' AND revoked_at IS NULL`, now, user)
	if err != nil {
		return dbError(ctx, err)
	}
	for _, org := range organizations {
		audit, err := randomID()
		if err != nil {
			return platform.Unavailable
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) VALUES($1,$2,$3,'password.set','success',$4,$5)`, org, audit, actor, user, now)
		if err != nil {
			return dbError(ctx, err)
		}
	}
	if err = tx.Commit(); err != nil {
		return dbError(ctx, err)
	}
	return nil
}

// Verify returns only the user ID after a constant-time hash comparison. It
// does not create a session or assert MFA. Failed attempts are rate limited.
func (p *Passwords) Verify(ctx context.Context, login, password string) (string, error) {
	user, _, err := p.VerifySnapshot(ctx, login, password)
	return user, err
}

// VerifySnapshot returns the stored hash as an internal version for preventing
// a password change racing with session issuance. Never return it to clients.
func (p *Passwords) VerifySnapshot(ctx context.Context, login, password string) (string, []byte, error) {
	if login == "" || len(login) > 256 || len(password) > 1024 {
		return "", nil, platform.Unauthorized
	}
	now := p.now().UTC()
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return "", nil, dbError(ctx, err)
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE user_passwords SET failures=failures WHERE user_id=(SELECT user_id FROM users WHERE identity_key=$1)`, login)
	if err != nil {
		return "", nil, dbError(ctx, err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return "", nil, dbError(ctx, err)
	}
	if n == 0 {
		_, err = p.hasher.Verify(ctx, password, make([]byte, 16), make([]byte, 32))
		if err != nil {
			return "", nil, err
		}
		return "", nil, platform.Unauthorized
	}
	var user string
	var salt, hash []byte
	var failures int
	var blocked int64
	err = tx.QueryRowContext(ctx, `SELECT p.user_id,p.salt,p.password_hash,p.failures,p.blocked_until FROM user_passwords p JOIN users u ON u.user_id=p.user_id WHERE u.identity_key=$1`, login).Scan(&user, &salt, &hash, &failures, &blocked)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, platform.Unauthorized
	}
	if err != nil {
		return "", nil, dbError(ctx, err)
	}
	valid, err := p.hasher.Verify(ctx, password, salt, hash)
	if err != nil {
		return "", nil, err
	}
	if blocked > now.UnixMicro() {
		return "", nil, platform.Unauthorized
	}
	if !valid {
		failures++
		until := int64(0)
		if failures >= 5 {
			failures = 0
			until = now.Add(5 * time.Minute).UnixMicro()
		}
		_, err = tx.ExecContext(ctx, `UPDATE user_passwords SET failures=$1,blocked_until=$2 WHERE user_id=$3`, failures, until, user)
		if err != nil {
			return "", nil, dbError(ctx, err)
		}
		if err = tx.Commit(); err != nil {
			return "", nil, dbError(ctx, err)
		}
		return "", nil, platform.Unauthorized
	}
	_, err = tx.ExecContext(ctx, `UPDATE user_passwords SET failures=0,blocked_until=0 WHERE user_id=$1`, user)
	if err != nil {
		return "", nil, dbError(ctx, err)
	}
	if err = tx.Commit(); err != nil {
		return "", nil, dbError(ctx, err)
	}
	return user, hash, nil
}
