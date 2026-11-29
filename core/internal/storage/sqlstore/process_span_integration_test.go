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

func TestSpanProcessing(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			m := modelTest{t, db, engine}
			events, err := sqlstore.New(db, fixedClock{}, bytes.Repeat([]byte{1}, 32))
			if err != nil {
				t.Fatal(err)
			}
			logStore, err := sqlstore.NewEventJobStore(db, engine, "log.entry")
			if err != nil {
				t.Fatal(err)
			}
			spanStore, err := sqlstore.NewEventJobStore(db, engine, "trace.span")
			if err != nil {
				t.Fatal(err)
			}
			w := worker.Worker{Store: spanStore, Project: project("alpha"), Kind: "process_event", Owner: "test", LeaseDuration: time.Second, RenewInterval: 100 * time.Millisecond, PollInterval: time.Second, Policy: jobs.DefaultRetryPolicy, RecoveryLimit: 10, Random: jobs.RandomJitter, Handle: processing.Span}
			const trace = "abcdefffabcdefffabcdefffabcdefff"
			const parent = "1111111111111111"
			const child = "2222222222222222"
			id := key("trace-log")
			log := privacy.Canonical{ID: id, Kind: "log.entry", JSON: fmt.Sprintf(`{"event_id":%q,"event_type":"log.entry","schema_version":"1.0","sdk":{"name":"test"},"timestamp":"2026-11-29T00:00:00Z","severity":"info","trace_id":%q,"span_id":%q,"payload":{"message":"filtered"}}`, id, trace, child)}
			if _, err = events.StoreAndEnqueue(ctx, project("alpha"), log); err != nil {
				t.Fatal(err)
			}
			lw := w
			lw.Store = logStore
			lw.Handle = processing.Log
			if ok, err := lw.RunOnce(ctx); !ok || err != nil {
				t.Fatal(ok, err)
			}
			if m.number("SELECT COUNT(*) FROM logs WHERE log_id=$1 AND trace_id IS NULL AND reported_trace_id=$2", id, trace) != 1 {
				t.Fatal("log should await trace")
			}
			add := func(name, span, parentID string) {
				eventID := key(name)
				p := ""
				if parentID != "" {
					p = fmt.Sprintf(`,"parent_span_id":%q`, parentID)
				}
				body := fmt.Sprintf(`{"event_id":%q,"event_type":"trace.span","schema_version":"1.0","sdk":{"name":"test"},"timestamp":"2026-11-29T00:00:00Z","trace_id":%q,"span_id":%q,"payload":{"name":"operation","duration_ms":1.25,"status":"ok"%s}}`, eventID, trace, span, p)
				if _, err := events.StoreAndEnqueue(ctx, project("alpha"), privacy.Canonical{ID: eventID, Kind: "trace.span", JSON: body}); err != nil {
					t.Fatal(err)
				}
				if ok, err := w.RunOnce(ctx); !ok || err != nil {
					t.Fatal(ok, err)
				}
			}
			if m.number("SELECT COUNT(*) FROM logs_with_span WHERE log_id=$1 AND reported_span_id=$2 AND span_id IS NULL", id, child) != 1 {
				t.Fatal("pending span missing")
			}
			add("child-span", child, parent)
			if m.number("SELECT COUNT(*) FROM logs_with_span WHERE project_id=$1 AND log_id=$2 AND span_id=$3", project("alpha"), id, child) != 1 {
				t.Fatal("log span correlation missing")
			}
			if m.number("SELECT COUNT(*) FROM logs WHERE log_id=$1 AND trace_id=$2", id, trace) != 1 {
				t.Fatal("trace did not correlate log")
			}
			if m.number("SELECT COUNT(*) FROM spans WHERE project_id=$1 AND trace_id=$2 AND span_id=$3 AND parent_span_id IS NULL AND reported_parent=$4 AND duration_us=1250", project("alpha"), trace, child, parent) != 1 {
				t.Fatal("child projection")
			}
			add("parent-span", parent, "")
			if n, err := spanStore.ReconcileSpanParents(ctx, project("alpha"), 10); err != nil || n != 1 {
				t.Fatal("resolve", n, err)
			}
			if m.number("SELECT COUNT(*) FROM spans WHERE project_id=$1 AND trace_id=$2 AND span_id=$3 AND parent_span_id=$4", project("alpha"), trace, child, parent) != 1 {
				t.Fatal("parent unresolved")
			}
			m.ok("UPDATE jobs SET state='pending',attempt=0 WHERE project_id=$1 AND job_id=$2", project("alpha"), key("child-span"))
			if ok, err := w.RunOnce(ctx); !ok || err != nil {
				t.Fatal("replay", ok, err)
			}
			if m.number("SELECT COUNT(*) FROM spans WHERE project_id=$1 AND trace_id=$2", project("alpha"), trace) != 2 {
				t.Fatal("duplicate span")
			}
			m.ok("DELETE FROM events WHERE project_id=$1 AND event_id=$2", project("alpha"), key("parent-span"))
			if m.number("SELECT COUNT(*) FROM spans WHERE project_id=$1 AND trace_id=$2 AND span_id=$3", project("alpha"), trace, parent) != 0 {
				t.Fatal("parent not deleted")
			}
			if m.number("SELECT COUNT(*) FROM spans WHERE project_id=$1 AND trace_id=$2 AND span_id=$3 AND parent_span_id IS NULL AND reported_parent=$4", project("alpha"), trace, child, parent) != 1 {
				t.Fatal("child not detached")
			}
		})
	}
}

func TestSpanParentCyclesAndIsolation(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			m := modelTest{t, db, engine}
			store, err := sqlstore.NewJobStore(db, engine)
			if err != nil {
				t.Fatal(err)
			}
			trace := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
			a := "1111111111111111"
			b := "2222222222222222"
			c := "3333333333333333"
			d := "4444444444444444"
			for _, p := range []string{"alpha", "beta"} {
				m.ok("INSERT INTO traces(project_id,trace_key,trace_id,started_at) VALUES($1,$2,$3,1)", project(p), key("trace"), trace)
			}
			m.ok("INSERT INTO spans(project_id,trace_id,span_id,started_at,duration_us,reported_parent) VALUES($1,$2,$3,1,1,$4)", project("alpha"), trace, a, b)
			m.ok("INSERT INTO spans(project_id,trace_id,span_id,started_at,duration_us,reported_parent) VALUES($1,$2,$3,1,1,$4)", project("alpha"), trace, b, a)
			m.ok("INSERT INTO spans(project_id,trace_id,span_id,started_at,duration_us,reported_parent) VALUES($1,$2,$3,1,1,$4)", project("alpha"), trace, c, d)
			m.ok("INSERT INTO spans(project_id,trace_id,span_id,started_at,duration_us) VALUES($1,$2,$3,1,1)", project("beta"), trace, d)
			if n, err := store.ReconcileSpanParents(ctx, project("alpha"), 10); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			if m.number("SELECT COUNT(*) FROM spans WHERE project_id=$1 AND span_id=$2 AND parent_span_id IS NULL", project("alpha"), c) != 1 {
				t.Fatal("cross-project parent linked")
			}
			m.ok("INSERT INTO spans(project_id,trace_id,span_id,started_at,duration_us) VALUES($1,$2,$3,1,1)", project("alpha"), trace, d)
			if n, err := store.ReconcileSpanParents(ctx, project("alpha"), 1); err != nil || n != 1 {
				t.Fatal("cycle blocked later span", n, err)
			}
			if m.number("SELECT COUNT(*) FROM spans WHERE project_id=$1 AND span_id=$2 AND parent_span_id=$3", project("alpha"), c, d) != 1 {
				t.Fatal("valid parent unresolved")
			}
			if m.number("SELECT COUNT(*) FROM spans WHERE project_id=$1 AND span_id IN ($2,$3) AND parent_span_id IS NOT NULL", project("alpha"), a, b) != 1 {
				t.Fatal("cycle accepted")
			}
		})
	}
}
