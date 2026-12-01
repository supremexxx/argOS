package sqlstore

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"database/sql"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"time"

	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
)

// MFA stores encrypted TOTP secrets using a key supplied outside the database.
type MFA struct {
	db   *sql.DB
	aead cipher.AEAD
	now  func() time.Time
}

func NewMFA(db *sql.DB, key []byte) (*MFA, error) {
	if db == nil || len(key) != 32 {
		return nil, platform.Validation
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &MFA{db: db, aead: aead, now: time.Now}, nil
}
func mfaAAD(org, user string) []byte { return []byte("argos-totp-v1\x00" + org + "\x00" + user) }

// Enroll is a privileged local operation. It never replaces an existing factor.
// The returned base32 secret is shown once to the operator.
func (m *MFA) Enroll(ctx context.Context, org, user, actor string) (string, error) {
	if org == "" || user == "" || actor == "" || len(actor) > 256 {
		return "", platform.Validation
	}
	secret := make([]byte, 20)
	if _, err := rand.Read(secret); err != nil {
		return "", platform.Unavailable
	}
	nonce := make([]byte, m.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", platform.Unavailable
	}
	encrypted := m.aead.Seal(nonce, nonce, secret, mfaAAD(org, user))
	audit, err := randomID()
	if err != nil {
		return "", platform.Unavailable
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return "", dbError(ctx, err)
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `INSERT INTO mfa_totp(org_id,user_id,encrypted_secret) SELECT org_id,user_id,$1 FROM memberships WHERE org_id=$2 AND user_id=$3 ON CONFLICT(org_id,user_id) DO NOTHING`, encrypted, org, user)
	if err != nil {
		return "", dbError(ctx, err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return "", dbError(ctx, err)
	}
	if n != 1 {
		return "", platform.Conflict
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) VALUES($1,$2,$3,'mfa.enroll','success',$4,$5)`, org, audit, actor, user, m.now().UTC().UnixMicro())
	if err != nil {
		return "", dbError(ctx, err)
	}
	if err = tx.Commit(); err != nil {
		return "", dbError(ctx, err)
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(secret), nil
}

func totp(secret []byte, step int64) string {
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(step))
	mac := hmac.New(sha1.New, secret)
	mac.Write(counter[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 15
	value := (binary.BigEndian.Uint32(sum[offset:offset+4]) & 0x7fffffff) % 1000000
	return fmt.Sprintf("%06d", value)
}

// Verify checks a token-bound TOTP and commits a short-lived proof. Attempts
// and consumed counters are serialized per user across sessions and instances.
func (m *MFA) Verify(ctx context.Context, principal identity.Principal, code string) error {
	return m.check(ctx, principal, code, true)
}

// check validates and consumes a TOTP or recovery code, and records the proof
// only when grant is set.
func (m *MFA) check(ctx context.Context, principal identity.Principal, code string, grant bool) error {
	member, ok := principal.(identity.Member)
	if !ok || member.UserID == "" || member.OrganizationID == "" || member.CredentialID == "" {
		return platform.Unauthorized
	}
	if !identity.ValidSecondFactor(code) {
		return platform.Validation
	}
	now := m.now().UTC()
	micros := now.UnixMicro()
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return dbError(ctx, err)
	}
	defer tx.Rollback()
	// A write lock works on SQLite and PostgreSQL and serializes replay checks.
	result, err := tx.ExecContext(ctx, `UPDATE mfa_totp SET failures=failures WHERE org_id=$1 AND user_id=$2`, member.OrganizationID, member.UserID)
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
	var encrypted []byte
	var last, blocked int64
	var failures int
	err = tx.QueryRowContext(ctx, `SELECT encrypted_secret,last_step,failures,blocked_until FROM mfa_totp WHERE org_id=$1 AND user_id=$2`, member.OrganizationID, member.UserID).Scan(&encrypted, &last, &failures, &blocked)
	if err != nil {
		return dbError(ctx, err)
	}
	if blocked > micros {
		return platform.Forbidden
	}
	if len(encrypted) < m.aead.NonceSize() {
		return platform.Internal
	}
	secret, err := m.aead.Open(nil, encrypted[:m.aead.NonceSize()], encrypted[m.aead.NonceSize():], mfaAAD(member.OrganizationID, member.UserID))
	if err != nil {
		return platform.Internal
	}
	var validUntil int64
	err = tx.QueryRowContext(ctx, `SELECT expires_at FROM credentials WHERE org_id=$1 AND credential_id=$2 AND user_id=$3 AND kind IN ('token','user_session') AND project_id IS NOT NULL AND revoked_at IS NULL AND expires_at>$4`, member.OrganizationID, member.CredentialID, member.UserID, micros).Scan(&validUntil)
	if errors.Is(err, sql.ErrNoRows) {
		return platform.Unauthorized
	}
	if err != nil {
		return dbError(ctx, err)
	}
	matched, accepted := last, false
	if identity.IsRecoveryCode(code) {
		used, err := affected(ctx, tx, `UPDATE mfa_recovery_codes SET used_at=$1 WHERE org_id=$2 AND user_id=$3 AND digest=$4 AND used_at IS NULL`, micros, member.OrganizationID, member.UserID, recoveryDigest(code))
		if err != nil {
			return err
		}
		if accepted = used == 1; accepted {
			audit, err := randomID()
			if err != nil {
				return platform.Unavailable
			}
			if _, err = affected(ctx, tx, `INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) VALUES($1,$2,$3,'mfa.recovery_used','success',$3,$4)`, member.OrganizationID, audit, member.UserID, micros); err != nil {
				return err
			}
		}
	} else {
		step := now.Unix() / 30
		for _, candidate := range []int64{step - 1, step, step + 1} {
			if candidate >= 0 && candidate > last && subtle.ConstantTimeCompare([]byte(totp(secret, candidate)), []byte(code)) == 1 {
				matched, accepted = candidate, true
			}
		}
	}
	if !accepted {
		failures++
		block := int64(0)
		if failures >= 5 {
			block = now.Add(5 * time.Minute).UnixMicro()
			failures = 0
		}
		_, err = tx.ExecContext(ctx, `UPDATE mfa_totp SET failures=$1,blocked_until=$2 WHERE org_id=$3 AND user_id=$4`, failures, block, member.OrganizationID, member.UserID)
		if err != nil {
			return dbError(ctx, err)
		}
		if err = tx.Commit(); err != nil {
			return dbError(ctx, err)
		}
		return platform.Forbidden
	}
	_, err = tx.ExecContext(ctx, `UPDATE mfa_totp SET last_step=$1,failures=0,blocked_until=0 WHERE org_id=$2 AND user_id=$3`, matched, member.OrganizationID, member.UserID)
	if err != nil {
		return dbError(ctx, err)
	}
	if !grant {
		if err = tx.Commit(); err != nil {
			return dbError(ctx, err)
		}
		return nil
	}
	until := now.Add(5 * time.Minute).UnixMicro()
	if validUntil < until {
		until = validUntil
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO mfa_evidence(org_id,credential_id,verified_until) VALUES($1,$2,$3) ON CONFLICT(org_id,credential_id) DO UPDATE SET verified_until=excluded.verified_until`, member.OrganizationID, member.CredentialID, until)
	if err != nil {
		return dbError(ctx, err)
	}
	if err = tx.Commit(); err != nil {
		return dbError(ctx, err)
	}
	return nil
}

// Reset removes an enrolled factor and all its users' proofs in one audited
// privileged local operation. Administrative access remains MFA-gated.
func (m *MFA) Reset(ctx context.Context, org, user, actor string) error {
	if org == "" || user == "" || actor == "" || len(actor) > 256 {
		return platform.Validation
	}
	audit, err := randomID()
	if err != nil {
		return platform.Unavailable
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return dbError(ctx, err)
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `DELETE FROM mfa_totp WHERE org_id=$1 AND user_id=$2`, org, user)
	if err != nil {
		return dbError(ctx, err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return dbError(ctx, err)
	}
	if n == 0 {
		return platform.NotFound
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM mfa_evidence WHERE org_id=$1 AND credential_id IN (SELECT credential_id FROM credentials WHERE org_id=$1 AND user_id=$2)`, org, user)
	if err != nil {
		return dbError(ctx, err)
	}
	// A reset is a recovery: passkeys and sessions from before it end too.
	now := m.now().UTC().UnixMicro()
	for _, query := range []string{
		`UPDATE passkeys SET revoked_at=$1 WHERE org_id=$2 AND user_id=$3 AND revoked_at IS NULL`,
		`UPDATE management_sessions SET revoked_at=$1 WHERE org_id=$2 AND user_id=$3 AND revoked_at IS NULL`,
		`UPDATE credentials SET revoked_at=$1 WHERE org_id=$2 AND user_id=$3 AND kind='user_session' AND revoked_at IS NULL`,
	} {
		if _, err = affected(ctx, tx, query, now, org, user); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) VALUES($1,$2,$3,'mfa.reset','success',$4,$5)`, org, audit, actor, user, m.now().UTC().UnixMicro())
	if err != nil {
		return dbError(ctx, err)
	}
	if err = tx.Commit(); err != nil {
		return dbError(ctx, err)
	}
	return nil
}
