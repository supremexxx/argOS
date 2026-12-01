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

func TestSingleWorkerProcessesSupportedTypes(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			m := modelTest{t, db, engine}
			events, err := sqlstore.New(db, fixedClock{}, bytes.Repeat([]byte{1}, 32))
			if err != nil {
				t.Fatal(err)
			}
			build := func(name, kind, fields string) privacy.Canonical {
				id := key(name)
				return privacy.Canonical{ID: id, Kind: kind, JSON: fmt.Sprintf(`{"event_id":%q,"event_type":%q,"schema_version":"1.0","sdk":{"name":"test"},"timestamp":"2026-11-29T00:00:00Z",%s}`, id, kind, fields)}
			}
			log := build("any-log", "log.entry", `"severity":"info","payload":{"message":"filtered"}`)
			span := build("any-span", "trace.span", `"trace_id":"0123456789abcdef0123456789abcdef","span_id":"0123456789abcdef","payload":{"name":"operation","duration_ms":1,"status":"ok"}`)
			failure := build("any-error", "error.exception", `"payload":{"type":"ExampleError","message":"filtered","handled":false,"frames":[],"causes":[]}`)
			crash := build("any-crash", "crash.fatal", `"payload":{"category":"fatal","threads":[{"frames":[{"function":"submitOrder"}]}]}`)
			session := build("any-session", "future.event", `"payload":{"state":"started"}`)
			for _, e := range []privacy.Canonical{log, span, failure, crash, session} {
				if _, err = events.StoreAndEnqueue(ctx, project("alpha"), e); err != nil {
					t.Fatal(err)
				}
			}
			// Both jobs look abandoned. Only the supported one may be recovered.
			m.ok("UPDATE jobs SET state='running',lease_owner='gone',lease_until=1,fencing_token=1,attempt=1 WHERE job_id IN ($1,$2)", log.ID, session.ID)
			store, err := sqlstore.NewEventJobStore(db, engine, processing.Types()...)
			if err != nil {
				t.Fatal(err)
			}
			w := worker.Worker{Store: store, Project: project("alpha"), Kind: "process_event", Owner: "all", LeaseDuration: 5 * time.Second, RenewInterval: time.Second, PollInterval: time.Second, Policy: jobs.DefaultRetryPolicy, RecoveryLimit: 10, Random: jobs.RandomJitter, Handle: processing.Event}
			if ok, err := w.RunOnce(ctx); !ok || err != nil {
				t.Fatal(ok, err)
			}
			if m.number("SELECT COUNT(*) FROM jobs WHERE job_id=$1 AND state='retry_wait'", log.ID) != 1 || m.number("SELECT COUNT(*) FROM jobs WHERE job_id=$1 AND state='running'", session.ID) != 1 {
				t.Fatal("expired job recovery ignored the event types")
			}
			m.ok("UPDATE jobs SET next_attempt_at=0 WHERE state='retry_wait'")
			processed := 1
			for ; processed < 10; processed++ {
				ok, err := w.RunOnce(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if !ok {
					break
				}
			}
			if processed != 4 || m.number("SELECT COUNT(*) FROM jobs WHERE state='succeeded'") != 4 {
				t.Fatal("supported jobs", processed)
			}
			for table, want := range map[string]int64{"logs": 1, "spans": 1, "issues": 2, "issue_occurrences": 2} {
				if got := m.number("SELECT COUNT(*) FROM " + table); got != want {
					t.Fatal(table, got, want)
				}
			}
			if m.number("SELECT COUNT(*) FROM events WHERE processed_at IS NOT NULL") != 4 {
				t.Fatal("processing marks")
			}
			// Four counted events and one span duration, at three resolutions.
			if m.number("SELECT COUNT(*) FROM metric_samples") != 5 || m.number("SELECT SUM(population) FROM metric_rollups WHERE window_us=$1", sqlstore.Day) != 5 || m.number("SELECT COUNT(*) FROM metric_rollups WHERE minimum IS NULL OR maximum IS NULL") != 0 {
				t.Fatal("aggregates")
			}
		})
	}
}
