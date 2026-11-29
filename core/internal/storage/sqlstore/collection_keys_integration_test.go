//go:build integration

package sqlstore_test

import (
	"bytes"
	"context"
	"errors"
	"github.com/supremexxx/argOS/core/internal/authorization"
	"github.com/supremexxx/argOS/core/internal/ingestion"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"net/http/httptest"
	"testing"
	"time"
)

func TestCollectionKeyScopeAndRevocation(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			m := modelTest{t, db, engine}
			env := key("production")
			m.ok("INSERT INTO environments(project_id,environment_id,name) VALUES($1,$2,'production')", project("alpha"), env)
			keys, err := sqlstore.NewCollectionKeys(db)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = keys.Create(ctx, project("beta"), env, "local", time.Now().Add(time.Hour)); !errors.Is(err, platform.NotFound) {
				t.Fatal("cross-project environment", err)
			}
			created, err := keys.Create(ctx, project("alpha"), env, "local", time.Now().Add(time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			collector, err := keys.Resolve(ctx, created.Secret)
			if err != nil || collector.Project != project("alpha") || collector.Environment != env || collector.KeyID != created.ID {
				t.Fatal("resolution", collector, err)
			}
			access := authorization.CollectionAccess{}
			if err = access.Check(ctx, collector, authorization.Ingest, authorization.Resource{Project: project("alpha"), Environment: env, Kind: "events"}); err != nil {
				t.Fatal(err)
			}
			for _, resource := range []authorization.Resource{{Project: project("beta"), Environment: env, Kind: "events"}, {Project: project("alpha"), Environment: key("other"), Kind: "events"}, {Project: project("alpha"), Environment: env, Kind: "issues"}} {
				if err = access.Check(ctx, collector, authorization.Ingest, resource); !errors.Is(err, platform.Forbidden) {
					t.Fatal("scope bypass", resource, err)
				}
			}
			management, _ := sqlstore.NewManagementAccess(db)
			request := httptest.NewRequest("GET", "https://example.test/", nil)
			request.Header.Set("Authorization", "Bearer "+created.Secret)
			if _, err = management.Authenticate(request); !errors.Is(err, platform.Unauthorized) {
				t.Fatal("collection used for management", err)
			}
			for _, secret := range []string{"", created.Secret + "=", "argos_" + created.Secret, "argos_ingest_abc"} {
				if _, err = keys.Resolve(ctx, secret); !errors.Is(err, platform.Unauthorized) {
					t.Fatal("bad key", err)
				}
			}
			store, err := sqlstore.New(db, fixedClock{}, bytes.Repeat([]byte{1}, 32))
			if err != nil {
				t.Fatal(err)
			}
			e := event("collection-event", "log")
			if outcome, err := store.StoreAndEnqueueScoped(ctx, collector, e); err != nil || outcome != ingestion.Created {
				t.Fatal("scoped store", outcome, err)
			}
			if outcome, err := store.StoreAndEnqueueScoped(ctx, collector, e); err != nil || outcome != ingestion.PreviouslyCommitted {
				t.Fatal("scoped duplicate", outcome, err)
			}
			if n := m.number("SELECT COUNT(*) FROM events WHERE project_id=$1 AND event_id=$2 AND environment_id=$3", project("alpha"), e.ID, env); n != 1 {
				t.Fatal("environment not stored", n)
			}
			env2 := key("staging")
			m.ok("INSERT INTO environments(project_id,environment_id,name) VALUES($1,$2,'staging')", project("alpha"), env2)
			second, err := keys.Create(ctx, project("alpha"), env2, "local", time.Now().Add(time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			other, err := keys.Resolve(ctx, second.Secret)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.StoreAndEnqueueScoped(ctx, other, e); !errors.Is(err, platform.Conflict) {
				t.Fatal("cross-environment duplicate", err)
			}
			m.ok("UPDATE jobs SET state='succeeded' WHERE project_id=$1 AND job_id=$2", project("alpha"), e.ID)
			if n, err := store.PurgeEvents(ctx, project("alpha"), fixedClock{}.Now().Add(time.Second).UnixMicro(), 10); err != nil || n != 1 {
				t.Fatal("purge", n, err)
			}
			if outcome, err := store.StoreAndEnqueueScoped(ctx, collector, e); err != nil || outcome != ingestion.PreviouslyCommitted {
				t.Fatal("duplicate after purge", outcome, err)
			}
			if _, err := store.StoreAndEnqueueScoped(ctx, other, e); !errors.Is(err, platform.Conflict) {
				t.Fatal("cross-environment duplicate after purge", err)
			}
			if err = keys.Revoke(ctx, project("beta"), created.ID, "local"); !errors.Is(err, platform.NotFound) {
				t.Fatal("cross-project revoke", err)
			}
			if err = keys.Revoke(ctx, project("alpha"), created.ID, "local"); err != nil {
				t.Fatal(err)
			}
			if _, err = store.StoreAndEnqueueScoped(ctx, collector, event("after-revoke", "log")); !errors.Is(err, platform.Unauthorized) {
				t.Fatal("revoked writer", err)
			}
			if _, err = keys.Resolve(ctx, created.Secret); !errors.Is(err, platform.Unauthorized) {
				t.Fatal("revoked", err)
			}
			if n := m.number("SELECT COUNT(*) FROM audit_logs WHERE action IN ('collection_key.create','collection_key.revoke')"); n != 3 {
				t.Fatal("audit", n)
			}
			expired, err := keys.Create(ctx, project("alpha"), env, "local", time.Now().Add(time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			m.ok("UPDATE credentials SET expires_at=$1 WHERE credential_id=$2", time.Now().Add(-time.Second).UnixMicro(), expired.ID)
			if _, err = keys.Resolve(ctx, expired.Secret); !errors.Is(err, platform.Unauthorized) {
				t.Fatal("expired", err)
			}
		})
	}
}
