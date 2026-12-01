//go:build integration

package sqlstore_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/supremexxx/argOS/core/internal/jobs"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/privacy"
	"github.com/supremexxx/argOS/core/internal/storage/processing"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/internal/storage/worker"
	"github.com/supremexxx/argOS/core/migrations"
)

func TestCredentialRotationAndDataLifecycle(t *testing.T) {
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
			spec := sqlstore.InstanceSpec{Organization: "Example", Project: "mobile", Environment: "production", Owner: "owner@example.test"}
			if _, err = provisioner.AddOrganization(ctx, spec, "local-uid:1"); !errors.Is(err, platform.Conflict) {
				t.Fatal("organization before initialization", err)
			}
			instance, err := provisioner.Initialize(ctx, spec, "local-uid:1")
			must(err)
			spec.Organization = "Second"
			second, err := provisioner.AddOrganization(ctx, spec, "local-uid:1")
			must(err)
			if second.Owner != instance.Owner || second.Organization == instance.Organization || m.number("SELECT COUNT(*) FROM users") != 1 {
				t.Fatal("existing owner not reused", second)
			}

			keys, err := sqlstore.NewCollectionKeys(db)
			must(err)
			admin, err := sqlstore.NewTokenAdmin(db)
			must(err)
			expires := time.Now().Add(time.Hour)
			key1, err := keys.Create(ctx, instance.Project, instance.Environment, "local-uid:1", expires)
			must(err)
			if _, err = admin.Rotate(ctx, second.Project, key1.ID, "ingestion", "local-uid:1", expires, time.Minute); !errors.Is(err, platform.NotFound) {
				t.Fatal("rotation across projects", err)
			}
			key2, err := admin.Rotate(ctx, instance.Project, key1.ID, "ingestion", "local-uid:1", expires, 10*time.Minute)
			must(err)
			for _, secret := range []string{key1.Secret, key2.Secret} {
				collector, err := keys.Resolve(ctx, secret)
				if err != nil || collector.Environment != instance.Environment {
					t.Fatal("overlap", err)
				}
			}
			if !key2.OldExpires.Before(key1.ExpiresAt) {
				t.Fatal("old key not shortened", key2)
			}
			_, err = admin.Rotate(ctx, instance.Project, key2.ID, "ingestion", "local-uid:1", expires, 0)
			must(err)
			if _, err = keys.Resolve(ctx, key2.Secret); !errors.Is(err, platform.Unauthorized) {
				t.Fatal("key survived immediate rotation", err)
			}
			token, err := admin.Create(ctx, instance.Project, instance.Owner, "local-uid:1", expires, []string{"events.read"})
			must(err)
			rotated, err := admin.Rotate(ctx, instance.Project, token.ID, "token", "local-uid:1", expires, 0)
			must(err)
			if !strings.HasPrefix(rotated.Secret, "argos_") || m.number("SELECT COUNT(*) FROM token_permissions WHERE credential_id=$1", rotated.ID) != 1 {
				t.Fatal("token scope", rotated)
			}

			oldKey, newKey := bytes.Repeat([]byte{7}, 32), bytes.Repeat([]byte{9}, 32)
			current, err := sqlstore.NewMFA(db, oldKey)
			must(err)
			_, err = current.Enroll(ctx, instance.Organization, instance.Owner, "local-uid:1")
			must(err)
			next, err := sqlstore.NewMFA(db, newKey)
			must(err)
			if _, err = next.Rekey(ctx, current, "local-uid:1"); !errors.Is(err, platform.Validation) {
				t.Fatal("rekey with the wrong key", err)
			}
			changed, err := current.Rekey(ctx, next, "local-uid:1")
			must(err)
			if changed != 1 {
				t.Fatal(changed)
			}
			if _, err = next.Rekey(ctx, current, "local-uid:1"); err != nil {
				t.Fatal("new key does not open factors", err)
			}

			store, err := sqlstore.New(db, fixedClock{}, bytes.Repeat([]byte{1}, 32))
			must(err)
			stored := func(scope platform.Project, name, kind, fields string) string {
				id := key(name)
				_, err := store.StoreAndEnqueue(ctx, scope, privacy.Canonical{ID: id, Kind: kind, JSON: `{"event_id":"` + id + `","event_type":"` + kind + `","schema_version":"1.0","sdk":{"name":"test"},"timestamp":"2026-11-29T00:00:00Z",` + fields + `}`})
				must(err)
				return id
			}
			failure := stored(instance.Project, "erase-error", "error.exception", `"payload":{"type":"E","message":"x","handled":false,"frames":[],"causes":[]}`)
			stored(instance.Project, "erase-span", "trace.span", `"trace_id":"0123456789abcdef0123456789abcdef","span_id":"0123456789abcdef","payload":{"name":"op","duration_ms":1,"status":"ok"}`)
			stored(instance.Project, "erase-log", "log.entry", `"severity":"info","trace_id":"0123456789abcdef0123456789abcdef","payload":{"message":"x"}`)
			foreign := stored(second.Project, "keep-error", "error.exception", `"payload":{"type":"E","message":"x","handled":false,"frames":[],"causes":[]}`)
			for _, scope := range []platform.Project{instance.Project, second.Project} {
				queue, err := sqlstore.NewEventJobStore(db, engine, processing.Types()...)
				must(err)
				w := worker.Worker{Store: queue, Project: scope, Kind: "process_event", Owner: "w", LeaseDuration: 5 * time.Second, RenewInterval: time.Second, PollInterval: time.Second, Policy: jobs.DefaultRetryPolicy, RecoveryLimit: 10, Random: jobs.RandomJitter, Handle: processing.Event}
				for {
					ok, err := w.RunOnce(ctx)
					must(err)
					if !ok {
						break
					}
				}
			}
			data, err := sqlstore.NewDataAdmin(db, engine)
			must(err)
			var exported []string
			count, err := data.Export(ctx, instance.Project, "local-uid:1", func(body string) error {
				exported = append(exported, body)
				return nil
			})
			must(err)
			if count != 3 || strings.Contains(strings.Join(exported, ""), foreign) {
				t.Fatal("export", count)
			}
			if err = data.DeleteEvent(ctx, second.Project, failure, "local-uid:1"); !errors.Is(err, platform.NotFound) {
				t.Fatal("deletion across projects", err)
			}
			must(data.DeleteEvent(ctx, instance.Project, failure, "local-uid:1"))
			if m.number("SELECT COUNT(*) FROM event_dedup WHERE event_id=$1", failure) != 1 || m.number("SELECT COUNT(*) FROM jobs WHERE job_id=$1", failure) != 0 {
				t.Fatal("deleted event leftovers")
			}
			if err = data.PurgeProject(ctx, instance.Project, "wrong", "local-uid:1"); !errors.Is(err, platform.Conflict) {
				t.Fatal("unconfirmed purge", err)
			}
			must(data.PurgeProject(ctx, instance.Project, "mobile", "local-uid:1"))
			for _, table := range []string{"events", "jobs", "logs", "spans", "traces", "issues"} {
				if got := m.number("SELECT COUNT(*) FROM "+table+" WHERE project_id=$1", instance.Project); got != 0 {
					t.Fatal("purge left", table, got)
				}
			}
			if m.number("SELECT COUNT(*) FROM issues WHERE project_id=$1", second.Project) != 1 {
				t.Fatal("purge crossed projects")
			}
			history, err := data.Audit(ctx, instance.Organization, 1000)
			must(err)
			actions := map[string]bool{}
			for _, entry := range history {
				actions[entry.Action] = true
			}
			for _, action := range []string{"instance.init", "credential.rotate.ingestion", "credential.rotate.token", "mfa.rekey", "project.export", "data.delete.event", "data.purge.project"} {
				if !actions[action] {
					t.Fatal("missing audit", action)
				}
			}
		})
	}
}
