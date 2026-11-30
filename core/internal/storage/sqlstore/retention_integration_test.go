//go:build integration

package sqlstore_test

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
)

type atClock struct {
	platform.SystemClock
	at time.Time
}

func (c atClock) Now() time.Time { return c.at }

func TestRetentionPurge(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			m := modelTest{t, db, engine}
			now := time.Unix(1800000000, 0)
			const day = 24 * time.Hour
			receive := func(scope platform.Project, name, kind string, age time.Duration) {
				t.Helper()
				store, err := sqlstore.New(db, atClock{at: now.Add(-age)}, bytes.Repeat([]byte{1}, 32))
				if err != nil {
					t.Fatal(err)
				}
				if _, err = store.StoreAndEnqueue(ctx, scope, event(name, kind)); err != nil {
					t.Fatal(err)
				}
			}
			alpha, beta := project("alpha"), project("beta")
			receive(alpha, "old-log", "log.entry", 15*day)
			receive(alpha, "young-log", "log.entry", 13*day)
			receive(alpha, "old-error", "error.exception", 91*day)
			receive(alpha, "young-error", "error.exception", 31*day)
			receive(alpha, "old-session", "session.start", 31*day)
			receive(alpha, "young-session", "session.start", 29*day)
			receive(alpha, "recent-session", "session.start", 2*day)
			receive(alpha, "unfinished", "crash.fatal", 100*day)
			receive(beta, "foreign-log", "log.entry", 15*day)
			m.ok("UPDATE jobs SET state='succeeded' WHERE job_id<>$1", key("unfinished"))

			retention, err := sqlstore.NewRetention(db, atClock{at: now})
			if err != nil {
				t.Fatal(err)
			}
			invalid := sqlstore.DefaultRetention
			invalid.Events = time.Hour
			if _, err = retention.Purge(ctx, alpha, "local-uid:1", invalid, 100); !errors.Is(err, platform.Validation) {
				t.Fatal("short retention", err)
			}
			if _, err = retention.Purge(ctx, alpha, "local-uid:1", sqlstore.DefaultRetention, 0); !errors.Is(err, platform.Validation) {
				t.Fatal("empty batch", err)
			}
			if _, err = retention.Purge(ctx, project("missing"), "local-uid:1", sqlstore.DefaultRetention, 100); !errors.Is(err, platform.NotFound) {
				t.Fatal("unknown project", err)
			}
			purged, err := retention.Purge(ctx, alpha, "local-uid:1", sqlstore.DefaultRetention, 1)
			if err != nil || purged != (sqlstore.Purged{Events: 1, Jobs: 1, Receipts: 1}) {
				t.Fatal("bounded batch", purged, err)
			}
			purged, err = retention.Purge(ctx, alpha, "local-uid:1", sqlstore.DefaultRetention, 100)
			if err != nil || purged != (sqlstore.Purged{Events: 2, Jobs: 2, Receipts: 2}) {
				t.Fatal("default durations", purged, err)
			}
			for _, name := range []string{"young-log", "young-error", "young-session", "recent-session", "unfinished"} {
				if m.number("SELECT COUNT(*) FROM events WHERE project_id=$1 AND event_id=$2", alpha, key(name)) != 1 {
					t.Fatal("event removed too early", name)
				}
			}
			purged, err = retention.Purge(ctx, alpha, "local-uid:1", sqlstore.DefaultRetention, 100)
			if err != nil || purged != (sqlstore.Purged{}) {
				t.Fatal("repeat", purged, err)
			}
			if m.number("SELECT COUNT(*) FROM audit_logs WHERE action='retention.purge'") != 2 {
				t.Fatal("audit entries")
			}
			shortest := sqlstore.RetentionPolicy{Errors: day, Telemetry: day, Events: day}
			purged, err = retention.Purge(ctx, alpha, "local-uid:1", shortest, 100)
			if err != nil || purged != (sqlstore.Purged{Events: 4, Jobs: 3, Receipts: 3}) {
				t.Fatal("live receipt", purged, err)
			}
			// The unfinished event and the receipt that still guards a retry remain.
			for table, want := range map[string]int64{"events": 1, "jobs": 2, "event_dedup": 2} {
				if got := m.number("SELECT COUNT(*) FROM "+table+" WHERE project_id=$1", alpha); got != want {
					t.Fatal(table, got, want)
				}
				if got := m.number("SELECT COUNT(*) FROM "+table+" WHERE project_id=$1", beta); got != 1 {
					t.Fatal("other project", table, got)
				}
			}
		})
	}
}
