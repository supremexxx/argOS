//go:build integration

package sqlstore_test

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/supremexxx/argOS/core/internal/jobs"
	"github.com/supremexxx/argOS/core/internal/privacy"
	"github.com/supremexxx/argOS/core/internal/storage/processing"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/internal/storage/worker"
)

func TestCrashGrouping(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			m := modelTest{t, db, engine}
			events, err := sqlstore.New(db, fixedClock{}, bytes.Repeat([]byte{1}, 32))
			if err != nil {
				t.Fatal(err)
			}
			crash := func(name, kind, function string) privacy.Canonical {
				id := key(name)
				return privacy.Canonical{ID: id, Kind: kind, JSON: fmt.Sprintf(`{"event_id":%q,"event_type":%q,"schema_version":"1.0","sdk":{"name":"test"},"timestamp":"2026-11-29T00:00:00Z","payload":{"category":"fatal","source":"test","confidence":"high","threads":[{"id":"main","frames":[{"function":%q,"address":"0x10"}]}]}}`, id, kind, function)}
			}
			first := crash("crash1", "crash.fatal", "submitOrder")
			same := crash("crash2", "crash.fatal", "submitOrder")
			different := crash("crash3", "crash.fatal", "signIn")
			unknown := crash("crash4", "crash.fatal", "[redacted]")
			otherUnknown := crash("crash5", "crash.fatal", "[redacted]")
			hang := crash("crash6", "crash.hang", "submitOrder")
			for _, e := range []privacy.Canonical{first, same, different, unknown, otherUnknown, hang} {
				if _, err = events.StoreAndEnqueue(ctx, project("alpha"), e); err != nil {
					t.Fatal(err)
				}
			}
			makeWorker := func(kind string) worker.Worker {
				store, err := sqlstore.NewEventJobStore(db, engine, kind)
				if err != nil {
					t.Fatal(err)
				}
				return worker.Worker{Store: store, Project: project("alpha"), Kind: "process_event", Owner: kind, LeaseDuration: 5 * time.Second, RenewInterval: time.Second, PollInterval: time.Second, Policy: jobs.DefaultRetryPolicy, RecoveryLimit: 10, Random: jobs.RandomJitter, Handle: processing.Crash}
			}
			fatal := makeWorker("crash.fatal")
			for i := 0; i < 5; i++ {
				if ok, err := fatal.RunOnce(ctx); !ok || err != nil {
					t.Fatal(ok, err)
				}
			}
			if ok, err := makeWorker("crash.hang").RunOnce(ctx); !ok || err != nil {
				t.Fatal(ok, err)
			}
			if got := m.number("SELECT COUNT(*) FROM issues WHERE project_id=$1", project("alpha")); got != 5 {
				t.Fatal("incident count", got)
			}
			if m.number("SELECT COUNT(*) FROM issue_occurrences a JOIN issue_occurrences b ON a.project_id=b.project_id AND a.issue_id=b.issue_id WHERE a.project_id=$1 AND a.event_id=$2 AND b.event_id=$3", project("alpha"), first.ID, same.ID) != 1 {
				t.Fatal("matching crashes not grouped")
			}
			if m.number("SELECT COUNT(*) FROM issue_fingerprints WHERE project_id=$1 AND strategy='crash'", project("alpha")) != 5 {
				t.Fatal("crash signatures")
			}
			m.ok("UPDATE jobs SET state='pending',attempt=0 WHERE project_id=$1 AND job_id=$2", project("alpha"), unknown.ID)
			if ok, err := fatal.RunOnce(ctx); !ok || err != nil {
				t.Fatal("replay", ok, err)
			}
			if m.number("SELECT COUNT(*) FROM issues WHERE project_id=$1", project("alpha")) != 5 || m.number("SELECT COUNT(*) FROM issue_occurrences WHERE project_id=$1", project("alpha")) != 6 {
				t.Fatal("replay created data")
			}
			if m.number("SELECT COUNT(*) FROM events WHERE project_id=$1 AND processed_at IS NOT NULL", project("alpha")) != 6 {
				t.Fatal("unprocessed crash")
			}
		})
	}
}
