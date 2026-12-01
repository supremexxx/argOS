package sqlstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
)

const (
	ceremonyLifetime = 5 * time.Minute
	liveCeremonies   = 10000
)

// Passkeys registers and verifies WebAuthn credentials. A passkey belongs to one
// member of one organization and always requires user verification.
type Passkeys struct {
	db    *sql.DB
	web   *webauthn.WebAuthn
	login *Login
	now   func() time.Time
	// capacity bounds the unanswered challenges of one kind.
	capacity int
}

// PasskeysSupported reports whether an origin can be a WebAuthn relying party,
// which needs a host name rather than an IP address.
func PasskeysSupported(origin string) bool {
	u, err := url.Parse(origin)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && net.ParseIP(u.Hostname()) == nil
}

func NewPasskeys(db *sql.DB, origin string, login *Login) (*Passkeys, error) {
	if db == nil || login == nil || !PasskeysSupported(origin) {
		return nil, platform.Validation
	}
	u, _ := url.Parse(origin)
	web, err := webauthn.New(&webauthn.Config{RPID: u.Hostname(), RPDisplayName: "argOS", RPOrigins: []string{origin}})
	if err != nil {
		return nil, platform.Validation
	}
	return &Passkeys{db: db, web: web, login: login, now: time.Now, capacity: liveCeremonies}, nil
}

// Ceremony is one single-use challenge for the browser.
type Ceremony struct {
	ID      string `json:"ceremony_id"`
	Options any    `json:"options"`
}

type passkeyUser struct {
	handle      []byte
	name        string
	credentials []webauthn.Credential
}

func (u passkeyUser) WebAuthnID() []byte                         { return u.handle }
func (u passkeyUser) WebAuthnName() string                       { return u.name }
func (u passkeyUser) WebAuthnDisplayName() string                { return u.name }
func (u passkeyUser) WebAuthnCredentials() []webauthn.Credential { return u.credentials }

// The handle differs per organization, so that an authenticator keeps one
// passkey for each membership.
func userHandle(org, user string) []byte {
	digest := sha256.Sum256([]byte("argos-passkey-v1\x00" + org + "\x00" + user))
	return digest[:]
}

// standing reports whether a member holds an administrative role or has an
// enrolled TOTP factor in the organization.
func standing(ctx context.Context, tx *sql.Tx, org, user string) (administrative, enrolled bool, err error) {
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM grants g JOIN roles r ON r.org_id=g.org_id AND r.role_id=g.role_id WHERE g.org_id=$1 AND g.user_id=$2 AND g.revoked_audit_id IS NULL AND lower(r.name) NOT IN ('viewer','reader','developer')),
 EXISTS (SELECT 1 FROM mfa_totp WHERE org_id=$1 AND user_id=$2)`, org, user).Scan(&administrative, &enrolled)
	if err != nil {
		err = dbError(ctx, err)
	}
	return administrative, enrolled, err
}

func (p *Passkeys) storeCeremony(ctx context.Context, kind string, member identity.Member, secondFactor bool, state *webauthn.SessionData) (string, error) {
	id, digest, err := newSecret()
	if err != nil {
		return "", platform.Unavailable
	}
	data, err := json.Marshal(state)
	if err != nil {
		return "", platform.Internal
	}
	now := p.now().UTC()
	if _, err = affected(ctx, p.db, `DELETE FROM passkey_ceremonies WHERE expires_at<=$1`, now.UnixMicro()); err != nil {
		return "", err
	}
	var org, credential any
	if kind == "register" {
		org, credential = member.OrganizationID, member.CredentialID
	}
	factor := 0
	if secondFactor {
		factor = 1
	}
	// A full table drops its oldest challenges: refusing new ones would let any
	// anonymous caller stop every sign-in.
	if _, err = affected(ctx, p.db, `DELETE FROM passkey_ceremonies WHERE digest IN (SELECT digest FROM passkey_ceremonies WHERE kind=$1 ORDER BY expires_at DESC,digest LIMIT $2 OFFSET $3)`, kind, p.capacity, p.capacity-1); err != nil {
		return "", err
	}
	if _, err = affected(ctx, p.db, `INSERT INTO passkey_ceremonies(digest,kind,org_id,credential_id,second_factor,state,expires_at) VALUES($1,$2,$3,$4,$5,$6,$7)`, digest[:], kind, org, credential, factor, string(data), now.Add(ceremonyLifetime).UnixMicro()); err != nil {
		return "", err
	}
	return id, nil
}

// consumeCeremony removes a challenge before it is checked, so that it can be
// answered only once.
func (p *Passkeys) consumeCeremony(ctx context.Context, id, kind, credential string) (webauthn.SessionData, bool, error) {
	var state webauthn.SessionData
	digest, err := secretDigest(id)
	if err != nil {
		return state, false, err
	}
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return state, false, dbError(ctx, err)
	}
	defer tx.Rollback()
	n, err := affected(ctx, tx, `UPDATE passkey_ceremonies SET expires_at=expires_at WHERE digest=$1 AND kind=$2 AND expires_at>$3`, digest[:], kind, p.now().UTC().UnixMicro())
	if err != nil {
		return state, false, err
	}
	if n != 1 {
		return state, false, platform.Unauthorized
	}
	var data string
	var owner sql.NullString
	var factor int
	if err = tx.QueryRowContext(ctx, `SELECT state,credential_id,second_factor FROM passkey_ceremonies WHERE digest=$1`, digest[:]).Scan(&data, &owner, &factor); err != nil {
		return state, false, dbError(ctx, err)
	}
	if owner.String != credential {
		return state, false, platform.Unauthorized
	}
	if _, err = affected(ctx, tx, `DELETE FROM passkey_ceremonies WHERE digest=$1`, digest[:]); err != nil {
		return state, false, err
	}
	if err = tx.Commit(); err != nil {
		return state, false, dbError(ctx, err)
	}
	if err = json.Unmarshal([]byte(data), &state); err != nil {
		return state, false, platform.Internal
	}
	return state, factor == 1, nil
}

func (p *Passkeys) member(ctx context.Context, member identity.Member) (passkeyUser, error) {
	user := passkeyUser{handle: userHandle(member.OrganizationID, member.UserID)}
	if err := p.db.QueryRowContext(ctx, `SELECT identity_key FROM users WHERE user_id=$1`, member.UserID).Scan(&user.name); err != nil {
		return user, dbError(ctx, err)
	}
	rows, err := p.db.QueryContext(ctx, `SELECT record FROM passkeys WHERE org_id=$1 AND user_id=$2 AND revoked_at IS NULL`, member.OrganizationID, member.UserID)
	if err != nil {
		return user, dbError(ctx, err)
	}
	defer rows.Close()
	for rows.Next() {
		var record string
		var credential webauthn.Credential
		if err = rows.Scan(&record); err != nil {
			return user, dbError(ctx, err)
		}
		if json.Unmarshal([]byte(record), &credential) != nil {
			return user, platform.Internal
		}
		user.credentials = append(user.credentials, credential)
	}
	if err = rows.Err(); err != nil {
		return user, dbError(ctx, err)
	}
	return user, nil
}

// BeginRegistration re-authenticates the signed-in member before issuing a
// challenge. A member with an administrative role or an enrolled factor must
// also present a TOTP or recovery code.
func (p *Passkeys) BeginRegistration(ctx context.Context, member identity.Member, password, code string) (any, error) {
	var empty Ceremony
	if member.UserID == "" || member.SessionID == "" {
		return empty, platform.Unauthorized
	}
	user, err := p.member(ctx, member)
	if err != nil {
		return empty, err
	}
	verified, err := p.login.passwords.Verify(ctx, user.name, password)
	if errors.Is(err, platform.Unauthorized) || (err == nil && verified != member.UserID) {
		p.login.recordRefusal(ctx, user.name, "passkey.password_refused")
		return empty, platform.Forbidden
	}
	if err != nil {
		return empty, err
	}
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return empty, dbError(ctx, err)
	}
	administrative, enrolled, err := standing(ctx, tx, member.OrganizationID, member.UserID)
	tx.Rollback()
	if err != nil {
		return empty, err
	}
	secondFactor := administrative || enrolled
	if secondFactor {
		if !enrolled || p.login.mfa == nil || code == "" {
			return empty, platform.Forbidden
		}
		// The code proves possession here; it grants the session no new right.
		if err = p.login.mfa.check(ctx, member, code, false); err != nil {
			if errors.Is(err, platform.Validation) {
				return empty, platform.Forbidden
			}
			return empty, err
		}
	}
	exclude := make([]protocol.CredentialDescriptor, 0, len(user.credentials))
	for _, credential := range user.credentials {
		exclude = append(exclude, credential.Descriptor())
	}
	options, state, err := p.web.BeginRegistration(user,
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{ResidentKey: protocol.ResidentKeyRequirementRequired, RequireResidentKey: protocol.ResidentKeyRequired(), UserVerification: protocol.VerificationRequired}),
		webauthn.WithExclusions(exclude))
	if err != nil {
		return empty, platform.Internal
	}
	id, err := p.storeCeremony(ctx, "register", member, secondFactor, state)
	if err != nil {
		return empty, err
	}
	return Ceremony{ID: id, Options: options}, nil
}

// FinishRegistration stores the new passkey of the session that began it.
func (p *Passkeys) FinishRegistration(ctx context.Context, member identity.Member, ceremony, label string, response []byte) (string, error) {
	if member.UserID == "" || member.SessionID == "" {
		return "", platform.Unauthorized
	}
	if !ValidLabel(label) {
		return "", platform.Validation
	}
	state, secondFactor, err := p.consumeCeremony(ctx, ceremony, "register", member.CredentialID)
	if err != nil {
		return "", err
	}
	user, err := p.member(ctx, member)
	if err != nil {
		return "", err
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(response)
	if err != nil {
		return "", platform.Validation
	}
	credential, err := p.web.CreateCredential(user, state, parsed)
	if err != nil || !credential.Flags.UserVerified {
		return "", platform.Validation
	}
	record, err := json.Marshal(credential)
	if err != nil {
		return "", platform.Internal
	}
	id, err := randomID()
	if err != nil {
		return "", platform.Unavailable
	}
	audit, err := randomID()
	if err != nil {
		return "", platform.Unavailable
	}
	factor := 0
	if secondFactor {
		factor = 1
	}
	now := p.now().UTC().UnixMicro()
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return "", dbError(ctx, err)
	}
	defer tx.Rollback()
	n, err := affected(ctx, tx, `INSERT INTO passkeys(org_id,passkey_id,user_id,handle,record,label,second_factor,created_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT(handle) DO NOTHING`, member.OrganizationID, id, member.UserID, credential.ID, string(record), label, factor, now)
	if err != nil {
		return "", err
	}
	if n != 1 {
		return "", platform.Conflict
	}
	if _, err = affected(ctx, tx, `INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) VALUES($1,$2,$3,'passkey.register','success',$4,$5)`, member.OrganizationID, audit, member.UserID, id, now); err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", dbError(ctx, err)
	}
	return id, nil
}

// BeginSignIn issues a challenge that any registered passkey may answer.
func (p *Passkeys) BeginSignIn(ctx context.Context) (any, error) {
	options, state, err := p.web.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return Ceremony{}, platform.Internal
	}
	id, err := p.storeCeremony(ctx, "sign_in", identity.Member{}, false, state)
	if err != nil {
		return Ceremony{}, err
	}
	return Ceremony{ID: id, Options: options}, nil
}

// FinishSignIn verifies an assertion and opens a project-scoped session. A
// passkey with user verification counts as multi-factor proof.
func (p *Passkeys) FinishSignIn(ctx context.Context, ceremony string, project platform.Project, response []byte) (SessionSecrets, error) {
	var empty SessionSecrets
	state, _, err := p.consumeCeremony(ctx, ceremony, "sign_in", "")
	if err != nil {
		return empty, err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(response)
	if err != nil || project == "" {
		return empty, platform.Unauthorized
	}
	var org, user, passkey, previous string
	var secondFactor int
	var lookupFailure error
	_, credential, err := p.web.ValidatePasskeyLogin(func(rawID, handle []byte) (webauthn.User, error) {
		lookupFailure = p.db.QueryRowContext(ctx, `SELECT org_id,user_id,passkey_id,record,second_factor FROM passkeys WHERE handle=$1 AND revoked_at IS NULL`, rawID).Scan(&org, &user, &passkey, &previous, &secondFactor)
		if lookupFailure != nil {
			return nil, lookupFailure
		}
		var stored webauthn.Credential
		if json.Unmarshal([]byte(previous), &stored) != nil || !bytes.Equal(handle, userHandle(org, user)) {
			return nil, platform.Unauthorized
		}
		return passkeyUser{handle: handle, credentials: []webauthn.Credential{stored}}, nil
	}, state, parsed)
	if lookupFailure != nil && !errors.Is(lookupFailure, sql.ErrNoRows) {
		return empty, dbError(ctx, lookupFailure)
	}
	if err != nil || !credential.Flags.UserVerified {
		return empty, platform.Unauthorized
	}
	if credential.Authenticator.CloneWarning {
		// The signature counter went backwards: a copy of the key may exist.
		if audit, err := randomID(); err == nil {
			_, _ = p.db.ExecContext(ctx, `INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) VALUES($1,$2,'anonymous','passkey.clone_warning','refused',$3,$4)`, org, audit, passkey, p.now().UTC().UnixMicro())
		}
		return empty, platform.Unauthorized
	}
	record, err := json.Marshal(credential)
	if err != nil {
		return empty, platform.Internal
	}
	return p.login.open(ctx, project, user, "session.passkey_verified", func(tx *sql.Tx, projectOrg, session string, now time.Time) error {
		if projectOrg != org {
			return platform.Unauthorized
		}
		// The unchanged record serializes concurrent uses of one passkey.
		n, err := affected(ctx, tx, `UPDATE passkeys SET record=$1,used_at=$2 WHERE org_id=$3 AND passkey_id=$4 AND revoked_at IS NULL AND record=$5`, string(record), now.UnixMicro(), org, passkey, previous)
		if err != nil {
			return err
		}
		if n != 1 {
			return platform.Unauthorized
		}
		administrative, _, err := standing(ctx, tx, org, user)
		if err != nil {
			return err
		}
		// Rights gained after a password-only registration need a new passkey.
		if administrative && secondFactor != 1 {
			return platform.Unauthorized
		}
		_, err = affected(ctx, tx, `INSERT INTO mfa_evidence(org_id,credential_id,verified_until) VALUES($1,$2,$3)`, org, session, now.Add(5*time.Minute).UnixMicro())
		return err
	}, nil)
}

// Passkey is the public description of a registered passkey.
type Passkey struct {
	ID        string     `json:"passkey_id"`
	Label     string     `json:"label"`
	CreatedAt time.Time  `json:"created_at"`
	UsedAt    *time.Time `json:"used_at,omitempty"`
	Revoked   bool       `json:"revoked"`
}

// PasskeyAdmin lists and revokes passkeys through local database access.
type PasskeyAdmin struct{ db *sql.DB }

func NewPasskeyAdmin(db *sql.DB) (*PasskeyAdmin, error) {
	if db == nil {
		return nil, platform.Validation
	}
	return &PasskeyAdmin{db: db}, nil
}

func (a *PasskeyAdmin) List(ctx context.Context, org, user string) ([]Passkey, error) {
	if org == "" || user == "" {
		return nil, platform.Validation
	}
	rows, err := a.db.QueryContext(ctx, `SELECT passkey_id,label,created_at,used_at,revoked_at IS NOT NULL FROM passkeys WHERE org_id=$1 AND user_id=$2 ORDER BY created_at,passkey_id LIMIT 1000`, org, user)
	if err != nil {
		return nil, dbError(ctx, err)
	}
	defer rows.Close()
	out := []Passkey{}
	for rows.Next() {
		var entry Passkey
		var created int64
		var used sql.NullInt64
		if err = rows.Scan(&entry.ID, &entry.Label, &created, &used, &entry.Revoked); err != nil {
			return nil, dbError(ctx, err)
		}
		entry.CreatedAt = time.UnixMicro(created).UTC()
		if used.Valid {
			at := time.UnixMicro(used.Int64).UTC()
			entry.UsedAt = &at
		}
		out = append(out, entry)
	}
	if err = rows.Err(); err != nil {
		return nil, dbError(ctx, err)
	}
	return out, nil
}

// Revoke disables a passkey and ends the member's browser sessions in the
// organization.
func (a *PasskeyAdmin) Revoke(ctx context.Context, org, user, passkey, actor string) error {
	if org == "" || user == "" || passkey == "" || actor == "" || len(actor) > 256 {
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
	n, err := affected(ctx, tx, `UPDATE passkeys SET revoked_at=$1 WHERE org_id=$2 AND user_id=$3 AND passkey_id=$4 AND revoked_at IS NULL`, now, org, user, passkey)
	if err != nil {
		return err
	}
	if n != 1 {
		return platform.NotFound
	}
	for _, query := range []string{
		`UPDATE credentials SET revoked_at=$1 WHERE org_id=$2 AND user_id=$3 AND kind='user_session' AND revoked_at IS NULL`,
		`UPDATE management_sessions SET revoked_at=$1 WHERE org_id=$2 AND user_id=$3 AND revoked_at IS NULL`,
	} {
		if _, err = affected(ctx, tx, query, now, org, user); err != nil {
			return err
		}
	}
	if _, err = affected(ctx, tx, `INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) VALUES($1,$2,$3,'passkey.revoke','success',$4,$5)`, org, audit, actor, passkey, now); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return dbError(ctx, err)
	}
	return nil
}
