//go:build integration

package sqlstore_test

import (
	"bytes"
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/supremexxx/argOS/core/internal/jobs"
	"github.com/supremexxx/argOS/core/internal/privacy"
	"github.com/supremexxx/argOS/core/internal/storage/processing"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/internal/storage/worker"
)

func TestErrorGrouping(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			m := modelTest{t, db, engine}
			events, err := sqlstore.New(db, fixedClock{}, bytes.Repeat([]byte{1}, 32))
			if err != nil {
				t.Fatal(err)
			}
			makeEvent := func(name, kind, message string) privacy.Canonical {
				id := key(name)
				return privacy.Canonical{ID: id, Kind: kind, JSON: fmt.Sprintf(`{"event_id":%q,"event_type":%q,"schema_version":"1.0","sdk":{"name":"test"},"timestamp":"2026-11-29T00:00:00Z","payload":{"type":"AccountError","message":%q,"handled":true,"frames":[{"function":"load","file":"app.go","line":10}],"causes":[]}}`, id, kind, message)}
			}
			e1 := makeEvent("error1", "error.exception", "Account 82913 HTTP 401")
			e2 := makeEvent("error2", "error.handled", "Account 48291 HTTP 401")
			e3 := makeEvent("error3", "error.exception", "Account 48291 HTTP 500")
			for _, e := range []privacy.Canonical{e1, e2, e3} {
				if _, err = events.StoreAndEnqueue(ctx, project("alpha"), e); err != nil {
					t.Fatal(err)
				}
			}
			if _, err = events.StoreAndEnqueue(ctx, project("beta"), e1); err != nil {
				t.Fatal(err)
			}
			makeWorker := func(p, name, kind string) worker.Worker {
				store, err := sqlstore.NewEventJobStore(db, engine, kind)
				if err != nil {
					t.Fatal(err)
				}
				return worker.Worker{Store: store, Project: project(p), Kind: "process_event", Owner: name, LeaseDuration: 5 * time.Second, RenewInterval: time.Second, PollInterval: time.Second, Policy: jobs.DefaultRetryPolicy, RecoveryLimit: 10, Random: jobs.RandomJitter, Handle: processing.Error}
			}
			w1 := makeWorker("alpha", "one", "error.exception")
			w2 := makeWorker("alpha", "two", "error.handled")
			var wg sync.WaitGroup
			errs := make(chan error, 2)
			for _, w := range []worker.Worker{w1, w2} {
				wg.Add(1)
				go func(w worker.Worker) { defer wg.Done(); _, err := w.RunOnce(ctx); errs <- err }(w)
			}
			wg.Wait()
			close(errs)
			for err := range errs {
				if err != nil {
					t.Fatal(err)
				}
			}
			// Drain the remaining exception, regardless of which one the first worker chose.
			if ok, err := w1.RunOnce(ctx); !ok || err != nil {
				t.Fatal(ok, err)
			}
			wb := makeWorker("beta", "beta", "error.exception")
			if ok, err := wb.RunOnce(ctx); !ok || err != nil {
				t.Fatal(ok, err)
			}
			if m.number("SELECT COUNT(*) FROM issues WHERE project_id=$1", project("alpha")) != 2 {
				t.Fatal("incorrect incident count")
			}
			if m.number("SELECT COUNT(*) FROM issue_occurrences a JOIN issue_occurrences b ON a.project_id=b.project_id AND a.issue_id=b.issue_id WHERE a.project_id=$1 AND a.event_id=$2 AND b.event_id=$3", project("alpha"), e1.ID, e2.ID) != 1 {
				t.Fatal("matching errors not grouped")
			}
			if m.number("SELECT COUNT(*) FROM issue_occurrences a JOIN issue_occurrences b ON a.issue_id=b.issue_id WHERE a.project_id=$1 AND b.project_id=$2", project("alpha"), project("beta")) != 0 {
				t.Fatal("cross-project incident")
			}
			if m.number("SELECT COUNT(*) FROM audit_logs WHERE action='issue.create'") != 3 {
				t.Fatal("missing or duplicate audit")
			}
			m.ok("UPDATE jobs SET state='pending',attempt=0 WHERE project_id=$1 AND job_id=$2", project("alpha"), e2.ID)
			if ok, err := w2.RunOnce(ctx); !ok || err != nil {
				t.Fatal("replay", ok, err)
			}
			if m.number("SELECT COUNT(*) FROM issue_occurrences WHERE project_id=$1", project("alpha")) != 3 {
				t.Fatal("duplicate occurrence")
			}
			m.ok("DELETE FROM events WHERE project_id=$1 AND event_id=$2", project("alpha"), e2.ID)
			if m.number("SELECT COUNT(*) FROM issue_occurrences WHERE project_id=$1 AND event_id=$2", project("alpha"), e2.ID) != 0 {
				t.Fatal("occurrence survived deletion")
			}
		})
	}
}
