//go:build integration

package sqlstore_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/fxamacker/cbor/v2"
	"github.com/supremexxx/argOS/core/internal/authorization"
	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/migrations"
)

// softAuthenticator answers WebAuthn ceremonies like a platform authenticator
// without attestation.
type softAuthenticator struct {
	t        *testing.T
	origin   string
	key      *ecdsa.PrivateKey
	id       []byte
	handle   string
	count    uint32
	verified bool
}

func newAuthenticator(t *testing.T, origin string) *softAuthenticator {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 32)
	if _, err = rand.Read(id); err != nil {
		t.Fatal(err)
	}
	return &softAuthenticator{t: t, origin: origin, key: key, id: id, verified: true}
}

func encoded(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (a *softAuthenticator) options(ceremony any) (challenge, rp, user string) {
	a.t.Helper()
	data, err := json.Marshal(ceremony)
	if err != nil {
		a.t.Fatal(err)
	}
	var parsed struct {
		Options struct {
			PublicKey struct {
				Challenge string `json:"challenge"`
				RPID      string `json:"rpId"`
				RP        struct {
					ID string `json:"id"`
				} `json:"rp"`
				User struct {
					ID string `json:"id"`
				} `json:"user"`
			} `json:"publicKey"`
		} `json:"options"`
	}
	if err = json.Unmarshal(data, &parsed); err != nil {
		a.t.Fatal(err)
	}
	key := parsed.Options.PublicKey
	return key.Challenge, key.RP.ID + key.RPID, key.User.ID
}

func ceremonyID(t *testing.T, ceremony any) string {
	t.Helper()
	data, err := json.Marshal(ceremony)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		ID string `json:"ceremony_id"`
	}
	if err = json.Unmarshal(data, &parsed); err != nil || parsed.ID == "" {
		t.Fatal("ceremony identifier", err)
	}
	return parsed.ID
}

func (a *softAuthenticator) data(rp string, flags byte, attested []byte) []byte {
	if !a.verified {
		flags &^= 0x04
	}
	digest := sha256.Sum256([]byte(rp))
	out := append(append([]byte(nil), digest[:]...), flags)
	out = binary.BigEndian.AppendUint32(out, a.count)
	return append(out, attested...)
}

func (a *softAuthenticator) client(kind, challenge string) []byte {
	data, err := json.Marshal(map[string]any{"type": kind, "challenge": challenge, "origin": a.origin, "crossOrigin": false})
	if err != nil {
		a.t.Fatal(err)
	}
	return data
}

func (a *softAuthenticator) create(ceremony any) []byte {
	a.t.Helper()
	challenge, rp, user := a.options(ceremony)
	a.handle = user
	point, err := a.key.PublicKey.Bytes()
	if err != nil {
		a.t.Fatal(err)
	}
	public, err := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: point[1:33], -3: point[33:]})
	if err != nil {
		a.t.Fatal(err)
	}
	attested := make([]byte, 16)
	attested = binary.BigEndian.AppendUint16(attested, uint16(len(a.id)))
	attested = append(append(attested, a.id...), public...)
	object, err := cbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": a.data(rp, 0x45, attested)})
	if err != nil {
		a.t.Fatal(err)
	}
	response, err := json.Marshal(map[string]any{"id": encoded(a.id), "rawId": encoded(a.id), "type": "public-key", "response": map[string]any{
		"clientDataJSON": encoded(a.client("webauthn.create", challenge)), "attestationObject": encoded(object)}})
	if err != nil {
		a.t.Fatal(err)
	}
	return response
}

func (a *softAuthenticator) assert(ceremony any) []byte {
	a.t.Helper()
	challenge, rp, _ := a.options(ceremony)
	a.count++
	data := a.data(rp, 0x05, nil)
	client := a.client("webauthn.get", challenge)
	clientDigest := sha256.Sum256(client)
	signed := sha256.Sum256(append(append([]byte(nil), data...), clientDigest[:]...))
	signature, err := ecdsa.SignASN1(rand.Reader, a.key, signed[:])
	if err != nil {
		a.t.Fatal(err)
	}
	response, err := json.Marshal(map[string]any{"id": encoded(a.id), "rawId": encoded(a.id), "type": "public-key", "response": map[string]any{
		"clientDataJSON": encoded(client), "authenticatorData": encoded(data), "signature": encoded(signature), "userHandle": a.handle}})
	if err != nil {
		a.t.Fatal(err)
	}
	return response
}

func TestBootstrapRecoveryAndPasskeys(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db, _ := blankDatabase(t, engine)
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			refused := func(what string, err error, want platform.Code) {
				t.Helper()
				if !errors.Is(err, want) {
					t.Fatal(what, err)
				}
			}
			must(migrations.Apply(ctx, db, engine))
			m := modelTest{t, db, engine}
			provisioner, err := sqlstore.NewProvisioner(db, engine)
			must(err)
			hasher, err := identity.NewPasswordHasher(2)
			must(err)
			mfa, err := sqlstore.NewMFA(db, bytes.Repeat([]byte{7}, 32))
			must(err)
			first, err := sqlstore.NewBootstrap(provisioner, hasher, mfa)
			must(err)
			spec := sqlstore.InstanceSpec{Organization: "Example", Project: "mobile", Environment: "production", Owner: "owner@example.test"}
			password := "a suitably unique passphrase 42"

			replaced, _, err := provisioner.CreateBootstrapToken(ctx, time.Hour)
			must(err)
			token, _, err := provisioner.CreateBootstrapToken(ctx, time.Hour)
			must(err)
			_, err = first.Complete(ctx, replaced, spec, password)
			refused("replaced token", err, platform.Unauthorized)
			_, err = first.Complete(ctx, token, spec, "too short")
			refused("weak password", err, platform.Validation)
			m.ok("UPDATE bootstrap_tokens SET expires_at=1")
			_, err = first.Complete(ctx, token, spec, password)
			refused("expired token", err, platform.Unauthorized)
			token, _, err = provisioner.CreateBootstrapToken(ctx, time.Hour)
			must(err)
			instance, err := first.Complete(ctx, token, spec, password)
			must(err)
			if len(instance.RecoveryCodes) != 10 || instance.TOTPSecret == "" || m.number("SELECT COUNT(*) FROM mfa_recovery_codes") != 10 {
				t.Fatal("incomplete first owner")
			}
			_, err = first.Complete(ctx, token, spec, password)
			refused("token reused", err, platform.Unauthorized)
			_, _, err = provisioner.CreateBootstrapToken(ctx, time.Hour)
			refused("token after initialization", err, platform.Conflict)

			passwords, err := sqlstore.NewPasswords(db, hasher)
			must(err)
			sessions, err := sqlstore.NewSessionStore(db)
			must(err)
			login, err := sqlstore.NewLogin(db, passwords, sessions, mfa)
			must(err)
			// A recovery code replaces TOTP once.
			recovered, err := login.Authenticate(ctx, spec.Owner, password, instance.Project, instance.RecoveryCodes[0])
			must(err)
			_, err = login.Authenticate(ctx, spec.Owner, password, instance.Project, instance.RecoveryCodes[0])
			refused("recovery code reused", err, platform.Unauthorized)
			if m.number("SELECT COUNT(*) FROM audit_logs WHERE action='mfa.recovery_used'") != 1 {
				t.Fatal("recovery use not audited")
			}
			fresh, err := mfa.RecoveryCodes(ctx, instance.Organization, instance.Owner, "local-uid:1")
			must(err)
			_, err = login.Authenticate(ctx, spec.Owner, password, instance.Project, instance.RecoveryCodes[1])
			refused("replaced recovery code", err, platform.Unauthorized)

			_, err = sqlstore.NewPasskeys(db, "https://127.0.0.1:8443", login)
			refused("address as relying party", err, platform.Validation)
			origin := "https://argos.example.test"
			passkeys, err := sqlstore.NewPasskeys(db, origin, login)
			must(err)
			member, err := sessions.Authenticate(ctx, recovered.Session, "", false)
			must(err)
			_, err = passkeys.BeginRegistration(ctx, member, "wrong passphrase entirely", fresh[0])
			refused("wrong password", err, platform.Forbidden)
			_, err = passkeys.BeginRegistration(ctx, member, password, "")
			refused("owner without second factor", err, platform.Forbidden)
			proofs := m.number("SELECT COUNT(*) FROM mfa_evidence")
			key1 := newAuthenticator(t, origin)
			register := func(device *softAuthenticator, member identity.Member, code string) (string, error) {
				ceremony, err := passkeys.BeginRegistration(ctx, member, password, code)
				must(err)
				return passkeys.FinishRegistration(ctx, member, ceremonyID(t, ceremony), "laptop", device.create(ceremony))
			}
			ceremony, err := passkeys.BeginRegistration(ctx, member, password, fresh[0])
			must(err)
			response := key1.create(ceremony)
			other := member
			other.CredentialID = key("another-session")
			_, err = passkeys.FinishRegistration(ctx, other, ceremonyID(t, ceremony), "laptop", response)
			refused("another session", err, platform.Unauthorized)
			id, err := passkeys.FinishRegistration(ctx, member, ceremonyID(t, ceremony), "laptop", response)
			must(err)
			_, err = passkeys.FinishRegistration(ctx, member, ceremonyID(t, ceremony), "laptop", response)
			refused("ceremony replay", err, platform.Unauthorized)
			if m.number("SELECT COUNT(*) FROM mfa_evidence") != proofs {
				t.Fatal("registration granted proof")
			}
			unverified := newAuthenticator(t, origin)
			unverified.verified = false
			_, err = register(unverified, member, fresh[1])
			refused("no user verification", err, platform.Validation)
			phishing := newAuthenticator(t, "https://argos.example.invalid")
			_, err = register(phishing, member, fresh[2])
			refused("foreign origin", err, platform.Validation)

			signIn := func(device *softAuthenticator, project platform.Project) (sqlstore.SessionSecrets, error) {
				ceremony, err := passkeys.BeginSignIn(ctx)
				must(err)
				return passkeys.FinishSignIn(ctx, ceremonyID(t, ceremony), project, device.assert(ceremony))
			}
			session, err := signIn(key1, instance.Project)
			must(err)
			signedIn, err := sessions.Authenticate(ctx, session.Session, "", false)
			must(err)
			if signedIn.UserID != instance.Owner || m.number("SELECT COUNT(*) FROM mfa_evidence WHERE credential_id=$1", signedIn.CredentialID) != 1 {
				t.Fatal("passkey session without proof")
			}
			again, err := passkeys.BeginSignIn(ctx)
			must(err)
			assertion := key1.assert(again)
			_, err = passkeys.FinishSignIn(ctx, ceremonyID(t, again), instance.Project, assertion)
			must(err)
			_, err = passkeys.FinishSignIn(ctx, ceremonyID(t, again), instance.Project, assertion)
			refused("assertion replay", err, platform.Unauthorized)
			forged := newAuthenticator(t, origin)
			forged.id, forged.handle = key1.id, key1.handle
			forged.count = 100
			_, err = signIn(forged, instance.Project)
			refused("wrong key", err, platform.Unauthorized)
			key1.count = 0
			_, err = signIn(key1, instance.Project)
			refused("counter going backwards", err, platform.Unauthorized)
			key1.count = 10

			// A passkey stays inside its organization.
			spec.Organization = "Second"
			second, err := provisioner.AddOrganization(ctx, spec, "local-uid:1")
			must(err)
			_, err = signIn(key1, second.Project)
			refused("passkey across organizations", err, platform.Unauthorized)

			// A passkey added with only a password does not survive a promotion.
			members, err := sqlstore.NewMembers(db)
			must(err)
			added, err := members.Assign(ctx, instance.Project, "viewer@example.test", authorization.Viewer, "local-uid:1")
			must(err)
			must(passwords.Set(ctx, added.User, "local-uid:1", password))
			viewerSession, err := login.Authenticate(ctx, "viewer@example.test", password, instance.Project, "")
			must(err)
			viewer, err := sessions.Authenticate(ctx, viewerSession.Session, "", false)
			must(err)
			key2 := newAuthenticator(t, origin)
			ceremony, err = passkeys.BeginRegistration(ctx, viewer, password, "")
			must(err)
			_, err = passkeys.FinishRegistration(ctx, viewer, ceremonyID(t, ceremony), "phone", key2.create(ceremony))
			must(err)
			_, err = signIn(key2, instance.Project)
			must(err)
			_, err = members.Assign(ctx, instance.Project, "viewer@example.test", authorization.ProjectAdmin, "local-uid:1")
			must(err)
			_, err = signIn(key2, instance.Project)
			refused("password-only passkey after promotion", err, platform.Unauthorized)

			admin, err := sqlstore.NewPasskeyAdmin(db)
			must(err)
			list, err := admin.List(ctx, instance.Organization, instance.Owner)
			must(err)
			if len(list) != 1 || list[0].ID != id || list[0].UsedAt == nil {
				t.Fatal(list)
			}
			must(admin.Revoke(ctx, instance.Organization, instance.Owner, id, "local-uid:1"))
			_, err = signIn(key1, instance.Project)
			refused("revoked passkey", err, platform.Unauthorized)
			_, err = sessions.Authenticate(ctx, session.Session, "", false)
			refused("session after revocation", err, platform.Unauthorized)
			must(mfa.Reset(ctx, instance.Organization, instance.Owner, "local-uid:1"))
			if m.number("SELECT COUNT(*) FROM mfa_recovery_codes") != 0 {
				t.Fatal("recovery codes survived factor reset")
			}
		})
	}
}
