//go:build integration

package sqlstore_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/jobs"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/privacy"
	"github.com/supremexxx/argOS/core/internal/storage/processing"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/internal/storage/worker"
	"github.com/supremexxx/argOS/core/migrations"
)

// A new instance must reach an authorized incident without any manual SQL.
func TestInstanceInitializationToIncident(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db, _ := blankDatabase(t, engine)
			if err := migrations.Apply(ctx, db, engine); err != nil {
				t.Fatal(err)
			}
			m := modelTest{t, db, engine}
			provisioner, err := sqlstore.NewProvisioner(db, engine)
			if err != nil {
				t.Fatal(err)
			}
			spec := sqlstore.InstanceSpec{Organization: "Example", Project: "mobile", Environment: "production", Owner: "owner@example.test"}
			for _, mutate := range []func(*sqlstore.InstanceSpec){
				func(s *sqlstore.InstanceSpec) { s.Organization = "" },
				func(s *sqlstore.InstanceSpec) { s.Project = " mobile" },
				func(s *sqlstore.InstanceSpec) { s.Environment = "pro\nd" },
				func(s *sqlstore.InstanceSpec) { s.Owner = "Owner@example.test" },
			} {
				bad := spec
				mutate(&bad)
				if _, err = provisioner.Initialize(ctx, bad, "local-uid:1"); !errors.Is(err, platform.Validation) {
					t.Fatal("invalid specification", bad, err)
				}
			}
			type outcome struct {
				instance sqlstore.Instance
				err      error
			}
			outcomes := make(chan outcome, 2)
			var wg sync.WaitGroup
			for i := 0; i < 2; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					instance, err := provisioner.Initialize(ctx, spec, "local-uid:1")
					outcomes <- outcome{instance, err}
				}()
			}
			wg.Wait()
			close(outcomes)
			var instance sqlstore.Instance
			created, refused := 0, 0
			for o := range outcomes {
				switch {
				case o.err == nil:
					created++
					instance = o.instance
				case errors.Is(o.err, platform.Conflict):
					refused++
				default:
					t.Fatal(o.err)
				}
			}
			if created != 1 || refused != 1 {
				t.Fatal("concurrent initialization", created, refused)
			}
			for table, want := range map[string]int64{"organizations": 1, "projects": 1, "environments": 1, "users": 1, "memberships": 1, "roles": 1, "grants": 6, "audit_logs": 1, "credentials": 0, "user_passwords": 0} {
				if got := m.number("SELECT COUNT(*) FROM " + table); got != want {
					t.Fatal(table, got, want)
				}
			}

			hasher, err := identity.NewPasswordHasher(2)
			if err != nil {
				t.Fatal(err)
			}
			passwords, err := sqlstore.NewPasswords(db, hasher)
			if err != nil {
				t.Fatal(err)
			}
			password := "a suitably unique passphrase 42"
			if err = passwords.Set(ctx, instance.Owner, "local-uid:1", password); err != nil {
				t.Fatal(err)
			}
			mfa, err := sqlstore.NewMFA(db, bytes.Repeat([]byte{7}, 32))
			if err != nil {
				t.Fatal(err)
			}
			secret, err := mfa.Enroll(ctx, instance.Organization, instance.Owner, "local-uid:1")
			if err != nil {
				t.Fatal(err)
			}
			sessions, err := sqlstore.NewSessionStore(db)
			if err != nil {
				t.Fatal(err)
			}
			login, err := sqlstore.NewLogin(db, passwords, sessions, mfa)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = login.Authenticate(ctx, spec.Owner, password, instance.Project, ""); !errors.Is(err, platform.Unauthorized) {
				t.Fatal("owner login without MFA", err)
			}
			step := time.Now().Unix() / 30
			session, err := login.Authenticate(ctx, spec.Owner, password, instance.Project, testOTP(secret, step))
			if err != nil || session.Session == "" {
				t.Fatal("owner login", err)
			}

			keys, err := sqlstore.NewCollectionKeys(db)
			if err != nil {
				t.Fatal(err)
			}
			collectionKey, err := keys.Create(ctx, instance.Project, instance.Environment, "local-uid:1", time.Now().Add(time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			collector, err := keys.Resolve(ctx, collectionKey.Secret)
			if err != nil {
				t.Fatal(err)
			}
			store, err := sqlstore.New(db, fixedClock{}, bytes.Repeat([]byte{1}, 32))
			if err != nil {
				t.Fatal(err)
			}
			id := key("first-error")
			first := privacy.Canonical{ID: id, Kind: "error.exception", JSON: fmt.Sprintf(`{"event_id":%q,"event_type":"error.exception","schema_version":"1.0","sdk":{"name":"test"},"timestamp":"2026-11-29T00:00:00Z","payload":{"type":"ExampleError","message":"[redacted]","handled":false,"frames":[{"function":"loadItems"}],"causes":[]}}`, id)}
			if _, err = store.StoreAndEnqueueScoped(ctx, collector, first); err != nil {
				t.Fatal(err)
			}
			queue, err := sqlstore.NewEventJobStore(db, engine, "error.exception")
			if err != nil {
				t.Fatal(err)
			}
			w := worker.Worker{Store: queue, Project: instance.Project, Kind: "process_event", Owner: "first-worker", LeaseDuration: 5 * time.Second, RenewInterval: time.Second, PollInterval: time.Second, Policy: jobs.DefaultRetryPolicy, RecoveryLimit: 10, Random: jobs.RandomJitter, Handle: processing.Error}
			if ok, err := w.RunOnce(ctx); !ok || err != nil {
				t.Fatal(ok, err)
			}
			var issueID string
			if err = db.QueryRow("SELECT issue_id FROM issue_occurrences WHERE project_id=$1 AND event_id=$2", instance.Project, id).Scan(&issueID); err != nil {
				t.Fatal(err)
			}

			admin, err := sqlstore.NewTokenAdmin(db)
			if err != nil {
				t.Fatal(err)
			}
			token, err := admin.Create(ctx, instance.Project, instance.Owner, "local-uid:1", time.Now().Add(time.Hour), instance.Permissions)
			if err != nil {
				t.Fatal(err)
			}
			access, err := sqlstore.NewManagementAccess(db)
			if err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest("GET", "https://localhost/", nil)
			request.Header.Set("Authorization", "Bearer "+token.Secret)
			principal, err := access.Authenticate(request)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = access.ReadIssue(ctx, principal, instance.Project, issueID); !errors.Is(err, platform.NotFound) {
				t.Fatal("owner read without MFA", err)
			}
			// The next time step is still unused and inside the accepted window.
			if err = mfa.Verify(ctx, principal, testOTP(secret, step+1)); err != nil {
				t.Fatal(err)
			}
			issue, err := access.ReadIssue(ctx, principal, instance.Project, issueID)
			if err != nil || issue.ID != issueID || issue.Status != "new" {
				t.Fatal(issue, err)
			}
		})
	}
}
