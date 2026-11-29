package sqlstore

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"time"

	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
)

// SessionStore owns server-side session lifecycle. Secrets are returned only
// on issuance and rotation; only their hashes are stored.
type SessionStore struct {
	db  *sql.DB
	now func() time.Time
}
type SessionSecrets = identity.SessionSecrets

func NewSessionStore(db *sql.DB) (*SessionStore, error) {
	if db == nil {
		return nil, platform.Validation
	}
	return &SessionStore{db: db, now: time.Now}, nil
}
func newSecret() (string, [32]byte, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", [32]byte{}, err
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), sha256.Sum256(raw[:]), nil
}
func secretDigest(value string) ([32]byte, error) {
	var zero [32]byte
	b, err := base64.RawURLEncoding.Strict().DecodeString(value)
	if err != nil || len(b) != 32 {
		return zero, platform.Unauthorized
	}
	return sha256.Sum256(b), nil
}

// Issue exchanges a server-validated credential for a scoped session.
// Authorization and MFA requirements must be checked before exposing it.
func (s *SessionStore) Issue(ctx context.Context, principal identity.Principal) (SessionSecrets, error) {
	var empty SessionSecrets
	member, ok := principal.(identity.Member)
	if !ok || member.OrganizationID == "" || member.UserID == "" || member.CredentialID == "" {
		return empty, platform.Unauthorized
	}
	secret, digest, err := newSecret()
	if err != nil {
		return empty, platform.Unavailable
	}
	csrf, csrfDigest, err := newSecret()
	if err != nil {
		return empty, platform.Unavailable
	}
	id, err := randomID()
	if err != nil {
		return empty, platform.Unavailable
	}
	now := s.now().UTC()
	expires := now.Add(12 * time.Hour)
	idle := now.Add(30 * time.Minute)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return empty, dbError(ctx, err)
	}
	defer tx.Rollback()
	// Lock the source credential until the new session is committed.
	result, err := tx.ExecContext(ctx, `UPDATE credentials SET expires_at=expires_at WHERE org_id=$1 AND credential_id=$2 AND user_id=$3 AND kind IN ('token','user_session') AND project_id IS NOT NULL AND revoked_at IS NULL AND expires_at>$4`, member.OrganizationID, member.CredentialID, member.UserID, now.UnixMicro())
	if err != nil {
		return empty, dbError(ctx, err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return empty, dbError(ctx, err)
	}
	if n != 1 {
		return empty, platform.Unauthorized
	}
	now = s.now().UTC()
	expires = now.Add(12 * time.Hour)
	idle = now.Add(30 * time.Minute)
	var project string
	var sourceExpiry int64
	err = tx.QueryRowContext(ctx, `SELECT project_id,expires_at FROM credentials WHERE org_id=$1 AND credential_id=$2 AND user_id=$3`, member.OrganizationID, member.CredentialID, member.UserID).Scan(&project, &sourceExpiry)
	if err != nil {
		return empty, dbError(ctx, err)
	}
	if sourceExpiry <= now.UnixMicro() {
		return empty, platform.Unauthorized
	}
	if sourceExpiry < expires.UnixMicro() {
		expires = time.UnixMicro(sourceExpiry).UTC()
	}
	if idle.After(expires) {
		idle = expires
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO management_sessions(org_id,session_id,user_id,project_id,source_credential_id,fingerprint,csrf_digest,created_at,idle_until,expires_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, member.OrganizationID, id, member.UserID, project, member.CredentialID, digest[:], csrfDigest[:], now.UnixMicro(), idle.UnixMicro(), expires.UnixMicro())
	if err != nil {
		return empty, dbError(ctx, err)
	}
	if err = tx.Commit(); err != nil {
		return empty, dbError(ctx, err)
	}
	return SessionSecrets{Session: secret, CSRF: csrf, ExpiresAt: expires}, nil
}

// Authenticate checks inactivity, absolute expiry, source revocation and CSRF
// for unsafe requests. It extends inactivity without exceeding absolute expiry.
func (s *SessionStore) Authenticate(ctx context.Context, secret, csrf string, unsafe bool) (identity.Member, error) {
	var member identity.Member
	digest, err := secretDigest(secret)
	if err != nil {
		return member, err
	}
	var csrfDigest [32]byte
	if unsafe {
		csrfDigest, err = secretDigest(csrf)
		if err != nil {
			return member, platform.Forbidden
		}
	}
	now := s.now().UTC().UnixMicro()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return member, dbError(ctx, err)
	}
	defer tx.Rollback()
	// Updating first serializes idle expiry and session revocation on both engines.
	result, err := tx.ExecContext(ctx, `UPDATE management_sessions SET idle_until=idle_until WHERE fingerprint=$1 AND revoked_at IS NULL AND idle_until>$2 AND expires_at>$2`, digest[:], now)
	if err != nil {
		return member, dbError(ctx, err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return member, dbError(ctx, err)
	}
	if n != 1 {
		return member, platform.Unauthorized
	}
	now = s.now().UTC().UnixMicro()
	var stored []byte
	var expires int64
	err = tx.QueryRowContext(ctx, `SELECT s.org_id,s.user_id,s.source_credential_id,s.session_id,s.csrf_digest,s.expires_at FROM management_sessions s JOIN credentials c ON c.org_id=s.org_id AND c.credential_id=s.source_credential_id AND c.user_id=s.user_id AND c.project_id=s.project_id JOIN memberships m ON m.org_id=s.org_id AND m.user_id=s.user_id WHERE s.fingerprint=$1 AND s.idle_until>$2 AND s.expires_at>$2 AND c.kind IN ('token','user_session') AND c.revoked_at IS NULL AND c.expires_at>$2`, digest[:], now).Scan(&member.OrganizationID, &member.UserID, &member.CredentialID, &member.SessionID, &stored, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return identity.Member{}, platform.Unauthorized
	}
	if err != nil {
		return identity.Member{}, dbError(ctx, err)
	}
	if unsafe && subtle.ConstantTimeCompare(stored, csrfDigest[:]) != 1 {
		return identity.Member{}, platform.Forbidden
	}
	next := now + int64((30*time.Minute)/time.Microsecond)
	if next > expires {
		next = expires
	}
	_, err = tx.ExecContext(ctx, `UPDATE management_sessions SET idle_until=$1 WHERE fingerprint=$2`, next, digest[:])
	if err != nil {
		return identity.Member{}, dbError(ctx, err)
	}
	if err = tx.Commit(); err != nil {
		return identity.Member{}, dbError(ctx, err)
	}
	return member, nil
}

// Revoke invalidates a session. Repeating logout is safe.
func (s *SessionStore) Revoke(ctx context.Context, secret string) error {
	digest, err := secretDigest(secret)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE management_sessions SET revoked_at=$1 WHERE fingerprint=$2 AND revoked_at IS NULL`, s.now().UTC().UnixMicro(), digest[:])
	if err != nil {
		return dbError(ctx, err)
	}
	return nil
}

// Rotate atomically replaces a session after proof of its CSRF secret. The
// absolute expiry is inherited, so rotation cannot extend the lifetime.
func (s *SessionStore) Rotate(ctx context.Context, secret, csrf string) (SessionSecrets, error) {
	var empty SessionSecrets
	oldDigest, err := secretDigest(secret)
	if err != nil {
		return empty, err
	}
	csrfOld, err := secretDigest(csrf)
	if err != nil {
		return empty, platform.Forbidden
	}
	nextSecret, nextDigest, err := newSecret()
	if err != nil {
		return empty, platform.Unavailable
	}
	nextCSRF, nextCSRFHash, err := newSecret()
	if err != nil {
		return empty, platform.Unavailable
	}
	id, err := randomID()
	if err != nil {
		return empty, platform.Unavailable
	}
	now := s.now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return empty, dbError(ctx, err)
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE management_sessions SET revoked_at=revoked_at WHERE fingerprint=$1 AND revoked_at IS NULL AND idle_until>$2 AND expires_at>$2`, oldDigest[:], now.UnixMicro())
	if err != nil {
		return empty, dbError(ctx, err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return empty, dbError(ctx, err)
	}
	if n != 1 {
		return empty, platform.Unauthorized
	}
	now = s.now().UTC()
	var org, user, project, source string
	var stored []byte
	var expires int64
	err = tx.QueryRowContext(ctx, `SELECT s.org_id,s.user_id,s.project_id,s.source_credential_id,s.csrf_digest,s.expires_at FROM management_sessions s JOIN credentials c ON c.org_id=s.org_id AND c.credential_id=s.source_credential_id AND c.user_id=s.user_id AND c.project_id=s.project_id JOIN memberships m ON m.org_id=s.org_id AND m.user_id=s.user_id WHERE s.fingerprint=$1 AND s.idle_until>$2 AND s.expires_at>$2 AND c.kind IN ('token','user_session') AND c.revoked_at IS NULL AND c.expires_at>$2`, oldDigest[:], now.UnixMicro()).Scan(&org, &user, &project, &source, &stored, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return empty, platform.Unauthorized
	}
	if err != nil {
		return empty, dbError(ctx, err)
	}
	if subtle.ConstantTimeCompare(stored, csrfOld[:]) != 1 {
		return empty, platform.Forbidden
	}
	_, err = tx.ExecContext(ctx, `UPDATE management_sessions SET revoked_at=$1 WHERE fingerprint=$2`, now.UnixMicro(), oldDigest[:])
	if err != nil {
		return empty, dbError(ctx, err)
	}
	idle := now.Add(30 * time.Minute).UnixMicro()
	if idle > expires {
		idle = expires
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO management_sessions(org_id,session_id,user_id,project_id,source_credential_id,fingerprint,csrf_digest,created_at,idle_until,expires_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, org, id, user, project, source, nextDigest[:], nextCSRFHash[:], now.UnixMicro(), idle, expires)
	if err != nil {
		return empty, dbError(ctx, err)
	}
	if err = tx.Commit(); err != nil {
		return empty, dbError(ctx, err)
	}
	return SessionSecrets{Session: nextSecret, CSRF: nextCSRF, ExpiresAt: time.UnixMicro(expires).UTC()}, nil
}
