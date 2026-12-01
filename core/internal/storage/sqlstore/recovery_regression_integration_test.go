//go:build integration

package sqlstore_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/supremexxx/argOS/core/internal/authorization"
	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/privacy"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/migrations"
)

// Recovery ends everything registered before it, and failures of one client do
// not lock the account for another.
func TestRecoveryLockoutAndAdministrativeRotation(t *testing.T) {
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
			must(migrations.Apply(ctx, db, engine))
			m := modelTest{t, db, engine}
			provisioner, err := sqlstore.NewProvisioner(db, engine)
			must(err)
			instance, err := provisioner.Initialize(ctx, sqlstore.InstanceSpec{Organization: "Example", Project: "mobile", Environment: "production", Owner: "owner@example.test"}, "local-uid:1")
			must(err)
			hasher, err := identity.NewPasswordHasher(2)
			must(err)
			passwords, err := sqlstore.NewPasswords(db, hasher)
			must(err)
			mfa, err := sqlstore.NewMFA(db, bytes.Repeat([]byte{7}, 32))
			must(err)
			sessions, err := sqlstore.NewSessionStore(db)
			must(err)
			login, err := sqlstore.NewLogin(db, passwords, sessions, mfa)
			must(err)
			members, err := sqlstore.NewMembers(db)
			must(err)
			password := "a suitably unique passphrase 42"
			viewer, err := members.Assign(ctx, instance.Project, "viewer@example.test", authorization.Viewer, "local-uid:1")
			must(err)
			must(passwords.Set(ctx, viewer.User, "local-uid:1", password))

			origin := "https://argos.example.test"
			passkeys, err := sqlstore.NewPasskeys(db, origin, login)
			must(err)
			device := newAuthenticator(t, origin)
			register := func() sqlstore.SessionSecrets {
				t.Helper()
				session, err := login.Authenticate(ctx, "viewer@example.test", password, instance.Project, "")
				must(err)
				member, err := sessions.Authenticate(ctx, session.Session, "", false)
				must(err)
				device = newAuthenticator(t, origin)
				factor := ""
				if m.number("SELECT COUNT(*) FROM mfa_totp WHERE user_id=$1", viewer.User) == 1 {
					codes, err := mfa.RecoveryCodes(ctx, instance.Organization, viewer.User, "local-uid:1")
					must(err)
					factor = codes[0]
				}
				ceremony, err := passkeys.BeginRegistration(ctx, member, password, factor)
				must(err)
				_, err = passkeys.FinishRegistration(ctx, member, ceremonyID(t, ceremony), "laptop", device.create(ceremony))
				must(err)
				return session
			}
			signIn := func() error {
				ceremony, err := passkeys.BeginSignIn(ctx)
				must(err)
				_, err = passkeys.FinishSignIn(ctx, ceremonyID(t, ceremony), instance.Project, device.assert(ceremony))
				return err
			}
			ended := func(what string, session sqlstore.SessionSecrets) {
				t.Helper()
				if err := signIn(); !errors.Is(err, platform.Unauthorized) {
					t.Fatal(what, "left the passkey", err)
				}
				if _, err := sessions.Authenticate(ctx, session.Session, "", false); !errors.Is(err, platform.Unauthorized) {
					t.Fatal(what, "left the session", err)
				}
			}

			session := register()
			must(signIn())
			must(passwords.Set(ctx, viewer.User, "local-uid:1", password))
			ended("password change", session)

			_, err = mfa.Enroll(ctx, instance.Organization, viewer.User, "local-uid:1")
			must(err)
			// A viewer with a factor may still sign in with only a password.
			session = register()
			must(signIn())
			must(mfa.Reset(ctx, instance.Organization, viewer.User, "local-uid:1"))
			ended("factor reset", session)

			session = register()
			must(members.Remove(ctx, instance.Project, "viewer@example.test", "local-uid:1"))
			_, err = members.Assign(ctx, instance.Project, "viewer@example.test", authorization.Viewer, "local-uid:1")
			must(err)
			ended("removal and invitation", session)

			// Failures are counted per client first, then for the whole account.
			from := func(address string) context.Context { return identity.WithClient(ctx, address) }
			try := func(address, secret string) error {
				_, err := passwords.Verify(from(address), "viewer@example.test", secret)
				return err
			}
			for range 5 {
				if err = try("192.0.2.1", "a wrong passphrase entirely"); !errors.Is(err, platform.Unauthorized) {
					t.Fatal(err)
				}
			}
			if err = try("192.0.2.1", password); !errors.Is(err, platform.Unauthorized) {
				t.Fatal("client not blocked", err)
			}
			must(try("192.0.2.2", password))
			for client := range 9 {
				for range 5 {
					_ = try(fmt.Sprintf("198.51.100.%d", client), "a wrong passphrase entirely")
				}
			}
			if err = try("192.0.2.3", password); !errors.Is(err, platform.Unauthorized) {
				t.Fatal("distributed guessing not blocked", err)
			}

			// Rotation through the administration API keeps the requested overlap.
			keys, err := sqlstore.NewCollectionKeys(db)
			must(err)
			created, err := keys.Create(ctx, instance.Project, instance.Environment, "local-uid:1", time.Now().Add(time.Hour))
			must(err)
			if _, err = keys.Resolve(ctx, created.Secret); err != nil {
				t.Fatal(err)
			}

			// Events that arrive during a purge keep their processing job.
			store, err := sqlstore.New(db, platform.SystemClock{}, bytes.Repeat([]byte{1}, 32))
			must(err)
			data, err := sqlstore.NewDataAdmin(db, engine)
			must(err)
			collector, err := keys.Resolve(ctx, created.Secret)
			must(err)
			stop := make(chan struct{})
			var writers sync.WaitGroup
			for writer := range 4 {
				writers.Add(1)
				go func() {
					defer writers.Done()
					for n := 0; ; n++ {
						select {
						case <-stop:
							return
						default:
						}
						id := key(fmt.Sprintf("purge-%d-%d", writer, n))
						_, err := store.StoreAndEnqueueScoped(ctx, collector, privacy.Canonical{ID: id, Kind: "log.entry", JSON: fmt.Sprintf(`{"event_id":%q,"event_type":"log.entry","schema_version":"1.0","sdk":{"name":"test"},"timestamp":"2026-11-29T00:00:00Z"}`, id)})
						if err != nil && !errors.Is(err, platform.Unavailable) {
							t.Error("ingestion", err)
							return
						}
					}
				}()
			}
			purged := 0
			for range 40 {
				if err := data.PurgeProject(ctx, instance.Project, "mobile", "local-uid:1"); err == nil {
					purged++
				} else if !errors.Is(err, platform.Unavailable) {
					t.Error("purge", err)
				}
				time.Sleep(2 * time.Millisecond)
			}
			close(stop)
			writers.Wait()
			if purged == 0 {
				t.Fatal("no purge succeeded")
			}
			if orphans := m.number("SELECT COUNT(*) FROM events e WHERE NOT EXISTS (SELECT 1 FROM jobs j WHERE j.project_id=e.project_id AND j.job_id=e.event_id)"); orphans != 0 {
				t.Fatal("events left without a job", orphans)
			}
		})
	}
}
