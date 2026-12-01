package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
)

type Login struct {
	db        *sql.DB
	passwords *Passwords
	sessions  *SessionStore
	mfa       *MFA
}

func NewLogin(db *sql.DB, passwords *Passwords, sessions *SessionStore, mfa *MFA) (*Login, error) {
	if db == nil || passwords == nil || sessions == nil {
		return nil, platform.Validation
	}
	return &Login{db: db, passwords: passwords, sessions: sessions, mfa: mfa}, nil
}

// Authenticate verifies the password and, for administrative roles, TOTP
// before issuing an independent project-scoped browser session.
func (l *Login) Authenticate(ctx context.Context, username, password string, project platform.Project, code string) (SessionSecrets, error) {
	var empty SessionSecrets
	user, version, err := l.passwords.VerifySnapshot(ctx, username, password)
	if err != nil {
		if errors.Is(err, platform.Unauthorized) {
			l.recordRefusal(ctx, username, "session.password_refused")
		}
		return empty, err
	}
	if project == "" {
		return empty, platform.Unauthorized
	}
	_, fingerprint, err := newSecret()
	if err != nil {
		return empty, platform.Unavailable
	}
	credential, err := randomID()
	if err != nil {
		return empty, platform.Unavailable
	}
	audit, err := randomID()
	if err != nil {
		return empty, platform.Unavailable
	}
	now := time.Now().UTC()
	expires := now.Add(12 * time.Hour).UnixMicro()
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return empty, dbError(ctx, err)
	}
	defer tx.Rollback()
	// Serialize with password changes, and refuse an obsolete verification.
	r, err := tx.ExecContext(ctx, `UPDATE user_passwords SET failures=failures WHERE user_id=$1 AND password_hash=$2`, user, version)
	if err != nil {
		return empty, dbError(ctx, err)
	}
	n, err := r.RowsAffected()
	if err != nil {
		return empty, dbError(ctx, err)
	}
	if n != 1 {
		return empty, platform.Unauthorized
	}
	var org string
	var requiresMFA bool
	err = tx.QueryRowContext(ctx, `SELECT p.org_id,EXISTS (SELECT 1 FROM grants ga JOIN roles ra ON ra.org_id=ga.org_id AND ra.role_id=ga.role_id WHERE ga.org_id=p.org_id AND ga.user_id=m.user_id AND ga.revoked_audit_id IS NULL AND lower(ra.name) NOT IN ('viewer','reader','developer')) FROM projects p JOIN memberships m ON m.org_id=p.org_id WHERE p.project_id=$1 AND m.user_id=$2 AND EXISTS (SELECT 1 FROM grants g WHERE g.project_id=p.project_id AND g.user_id=m.user_id AND g.revoked_audit_id IS NULL AND g.permission IN ('events.read','issues.read','jobs.cancel','jobs.replay','issues.triage','events.export'))`, project, user).Scan(&org, &requiresMFA)
	if errors.Is(err, sql.ErrNoRows) {
		return empty, platform.Unauthorized
	}
	if err != nil {
		return empty, dbError(ctx, err)
	}
	if requiresMFA && (l.mfa == nil || code == "") {
		return empty, platform.Unauthorized
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO credentials(org_id,credential_id,project_id,user_id,kind,fingerprint,expires_at) VALUES($1,$2,$3,$4,'user_session',$5,$6)`, org, credential, project, user, fingerprint[:], expires)
	if err != nil {
		return empty, dbError(ctx, err)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO token_permissions(org_id,credential_id,permission) SELECT DISTINCT g.org_id,c.credential_id,g.permission FROM grants g JOIN credentials c ON c.org_id=g.org_id AND c.user_id=g.user_id AND c.project_id=g.project_id WHERE c.credential_id=$1 AND g.project_id=$2 AND g.user_id=$3 AND g.revoked_audit_id IS NULL AND g.permission IN ('events.read','issues.read','jobs.cancel','jobs.replay','issues.triage','events.export')`, credential, project, user)
	if err != nil {
		return empty, dbError(ctx, err)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) VALUES($1,$2,$3,'session.password_verified','success',$4,$5)`, org, audit, user, credential, now.UnixMicro())
	if err != nil {
		return empty, dbError(ctx, err)
	}
	if err = tx.Commit(); err != nil {
		return empty, dbError(ctx, err)
	}
	principal := identity.Member{UserID: user, OrganizationID: org, CredentialID: credential}
	// Failed or interrupted logins revoke their temporary credential.
	succeeded := false
	defer func() {
		if !succeeded {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = l.db.ExecContext(cleanup, `UPDATE credentials SET revoked_at=$1 WHERE org_id=$2 AND credential_id=$3 AND revoked_at IS NULL`, time.Now().UTC().UnixMicro(), org, credential)
		}
	}()
	if code != "" {
		if l.mfa == nil {
			return empty, platform.Unauthorized
		}
		if err = l.mfa.Verify(ctx, principal, code); err != nil {
			if errors.Is(err, platform.Forbidden) || errors.Is(err, platform.Validation) {
				l.recordRefusal(ctx, username, "session.mfa_refused")
				return empty, platform.Unauthorized
			}
			return empty, err
		}
	}
	session, err := l.sessions.Issue(ctx, principal)
	if err != nil {
		return empty, err
	}
	succeeded = true
	return session, nil
}

// recordRefusal audits a refused sign-in of a known user in each of their
// organizations. Auditing must not change the answer given to the caller.
func (l *Login) recordRefusal(ctx context.Context, username, action string) {
	if username == "" || len(username) > 256 {
		return
	}
	rows, err := l.db.QueryContext(ctx, `SELECT m.org_id,m.user_id FROM memberships m JOIN users u ON u.user_id=m.user_id WHERE u.identity_key=$1`, username)
	if err != nil {
		return
	}
	var found [][2]string
	for rows.Next() {
		var pair [2]string
		if rows.Scan(&pair[0], &pair[1]) == nil {
			found = append(found, pair)
		}
	}
	rows.Close()
	for _, pair := range found {
		audit, err := randomID()
		if err != nil {
			return
		}
		_, _ = l.db.ExecContext(ctx, `INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) VALUES($1,$2,'anonymous',$3,'refused',$4,$5)`, pair[0], audit, action, pair[1], time.Now().UTC().UnixMicro())
	}
}
