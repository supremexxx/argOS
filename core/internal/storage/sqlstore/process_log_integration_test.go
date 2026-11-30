//go:build integration

package sqlstore_test

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/supremexxx/argOS/core/internal/bootstrap"
	"github.com/supremexxx/argOS/core/internal/jobs"
	"github.com/supremexxx/argOS/core/internal/privacy"
	"github.com/supremexxx/argOS/core/internal/storage/processing"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/internal/storage/worker"
	"github.com/supremexxx/argOS/core/migrations"
)

func TestLogProcessing(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			db := database(t, engine)
			m := modelTest{t, db, engine}
			ctx := context.Background()
			store, err := sqlstore.New(db, fixedClock{}, bytes.Repeat([]byte{1}, 32))
			if err != nil {
				t.Fatal(err)
			}
			log := privacy.Canonical{ID: key("log"), Kind: "log.entry", JSON: fmt.Sprintf(`{"event_id":%q,"event_type":"log.entry","schema_version":"1.0","sdk":{"name":"test"},"timestamp":"2026-11-29T00:00:00Z","severity":"info","payload":{"message":"filtered"}}`, key("log"))}
			other := event("other", "error.exception")
			for _, e := range []privacy.Canonical{log, other} {
				if _, err = store.StoreAndEnqueue(ctx, project("alpha"), e); err != nil {
					t.Fatal(err)
				}
			}
			cfg := bootstrap.Config{Database: db, Engine: engine, Project: project("alpha"), Kind: "process_event", EventTypes: []string{"log.entry"}, Owner: "worker", LeaseDuration: time.Second, RenewInterval: 100 * time.Millisecond, PollInterval: 10 * time.Millisecond, Retry: jobs.DefaultRetryPolicy, RecoveryLimit: 10, Random: jobs.RandomJitter, Handler: processing.Log}
			runctx, cancel := context.WithCancel(ctx)
			done := make(chan error, 1)
			go func() { done <- bootstrap.Run(runctx, cfg) }()
			deadline := time.After(10 * time.Second)
			for m.number("SELECT COUNT(*) FROM jobs WHERE project_id=$1 AND job_id=$2 AND state='succeeded'", project("alpha"), log.ID) != 1 {
				select {
				case err := <-done:
					t.Fatal("runtime exited", err)
				case <-deadline:
					t.Fatal("log not processed")
				case <-time.After(10 * time.Millisecond):
				}
			}
			cancel()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if m.number("SELECT COUNT(*) FROM logs WHERE project_id=$1 AND log_id=$2 AND severity='info'", project("alpha"), log.ID) != 1 {
				t.Fatal("missing log")
			}
			if m.number("SELECT COUNT(*) FROM events WHERE event_id=$1 AND processed_at IS NOT NULL", log.ID) != 1 {
				t.Fatal("missing processing time")
			}
			if m.number("SELECT COUNT(*) FROM jobs WHERE job_id=$1 AND state='pending' AND attempt=0", other.ID) != 1 {
				t.Fatal("unsupported job claimed")
			}
			m.ok("UPDATE jobs SET state='pending',attempt=0 WHERE project_id=$1 AND job_id=$2", project("alpha"), log.ID)
			runctx, cancel = context.WithCancel(ctx)
			done = make(chan error, 1)
			go func() { done <- bootstrap.Run(runctx, cfg) }()
			deadline = time.After(10 * time.Second)
			for m.number("SELECT COUNT(*) FROM jobs WHERE project_id=$1 AND job_id=$2 AND state='succeeded'", project("alpha"), log.ID) != 1 {
				select {
				case err := <-done:
					t.Fatal(err)
				case <-deadline:
					t.Fatal("replay failed")
				case <-time.After(10 * time.Millisecond):
				}
			}
			cancel()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if m.number("SELECT COUNT(*) FROM logs WHERE project_id=$1 AND log_id=$2", project("alpha"), log.ID) != 1 {
				t.Fatal("replay duplicated log")
			}
			m.ok("DELETE FROM events WHERE project_id=$1 AND event_id=$2", project("alpha"), log.ID)
			if m.number("SELECT COUNT(*) FROM logs WHERE project_id=$1 AND log_id=$2", project("alpha"), log.ID) != 0 {
				t.Fatal("derived log survived source deletion")
			}

		})
	}
}

func TestLogTraceCorrelation(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			m := modelTest{t, db, engine}
			store, err := sqlstore.New(db, fixedClock{}, bytes.Repeat([]byte{1}, 32))
			if err != nil {
				t.Fatal(err)
			}
			js, err := sqlstore.NewEventJobStore(db, engine, "log.entry")
			if err != nil {
				t.Fatal(err)
			}
			w := worker.Worker{Store: js, Project: project("alpha"), Kind: "process_event", Owner: "test", LeaseDuration: time.Second, RenewInterval: 100 * time.Millisecond, PollInterval: time.Second, Policy: jobs.DefaultRetryPolicy, RecoveryLimit: 10, Random: jobs.RandomJitter, Handle: processing.Log}
			const traceA = "11111111111111111111111111111111"
			const traceB = "22222222222222222222222222222222"
			const traceC = "33333333333333333333333333333333"
			m.ok("INSERT INTO traces(project_id,trace_key,trace_id,started_at) VALUES($1,$2,$3,1)", project("alpha"), key("trace-a"), traceA)
			m.ok("INSERT INTO traces(project_id,trace_key,trace_id,started_at) VALUES($1,$2,$3,1)", project("beta"), key("trace-b"), traceB)
			add := func(name string, trace string) {
				extra := ""
				if trace != "" {
					extra = fmt.Sprintf(`,"trace_id":%q`, trace)
				}
				id := key(name)
				e := privacy.Canonical{ID: id, Kind: "log.entry", JSON: fmt.Sprintf(`{"event_id":%q,"event_type":"log.entry","schema_version":"1.0","sdk":{"name":"test"},"timestamp":"2026-11-29T00:00:00Z","severity":"info","payload":{"message":"filtered"}%s}`, id, extra)}
				if _, err := store.StoreAndEnqueue(ctx, project("alpha"), e); err != nil {
					t.Fatal(err)
				}
				if ok, err := w.RunOnce(ctx); !ok || err != nil {
					t.Fatal(ok, err)
				}
			}
			add("present", traceA)
			add("late", traceB)
			add("none", "")
			add("concurrent", traceC)
			if m.number("SELECT COUNT(*) FROM logs WHERE log_id=$1 AND trace_id=$2 AND reported_trace_id=$2", key("present"), traceA) != 1 {
				t.Fatal("existing trace unresolved")
			}
			if m.number("SELECT COUNT(*) FROM logs WHERE log_id=$1 AND trace_id IS NULL AND reported_trace_id=$2", key("late"), traceB) != 1 {
				t.Fatal("cross-project trace linked")
			}
			if m.number("SELECT COUNT(*) FROM logs WHERE log_id=$1 AND trace_id IS NULL AND reported_trace_id IS NULL", key("none")) != 1 {
				t.Fatal("missing trace changed")
			}
			m.ok("INSERT INTO traces(project_id,trace_key,trace_id,started_at) VALUES($1,$2,$3,1)", project("alpha"), key("trace-b-alpha"), traceB)
			if m.number("SELECT COUNT(*) FROM logs WHERE log_id=$1 AND trace_id=$2", key("late"), traceB) != 1 {
				t.Fatal("late trace unresolved")
			}
			m.ok("INSERT INTO traces(project_id,trace_key,trace_id,started_at) VALUES($1,$2,$3,1)", project("alpha"), key("trace-c"), traceC)
			m.ok("UPDATE logs SET trace_id=NULL WHERE log_id=$1", key("concurrent"))
			if n, err := js.ReconcileLogTraces(ctx, project("alpha"), 10); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			if m.number("SELECT COUNT(*) FROM logs WHERE log_id=$1 AND trace_id=$2", key("concurrent"), traceC) != 1 {
				t.Fatal("reconciliation failed")
			}
			m.ok("UPDATE jobs SET state='pending',attempt=0 WHERE project_id=$1 AND job_id=$2", project("alpha"), key("late"))
			if ok, err := w.RunOnce(ctx); !ok || err != nil {
				t.Fatal("replay", ok, err)
			}
			if m.number("SELECT COUNT(*) FROM logs WHERE log_id=$1 AND trace_id=$2", key("late"), traceB) != 1 {
				t.Fatal("replay lost correlation")
			}
		})
	}
}

func TestLogTraceMigration(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			m := modelTest{t, db, engine}
			m.ok("DROP VIEW logs_with_span")
			m.ok("DROP INDEX logs_reported_span")
			m.ok("ALTER TABLE logs DROP COLUMN reported_span_id")
			m.ok("DELETE FROM schema_migrations WHERE version=6")
			if engine == "sqlite3" {
				m.ok("DROP TRIGGER resolve_log_traces")
			} else {
				m.ok("DROP TRIGGER resolve_log_traces ON traces")
				m.ok("DROP FUNCTION resolve_log_traces()")
			}
			m.ok("DROP INDEX logs_reported_trace")
			m.ok("ALTER TABLE logs DROP COLUMN reported_trace_id")
			m.ok("DELETE FROM schema_migrations WHERE version=4")
			const trace = "1234567890abcdef1234567890abcdef"
			store, err := sqlstore.New(db, fixedClock{}, bytes.Repeat([]byte{1}, 32))
			if err != nil {
				t.Fatal(err)
			}
			id := key("old-log")
			e := privacy.Canonical{ID: id, Kind: "log.entry", JSON: fmt.Sprintf(`{"event_id":%q,"event_type":"log.entry","schema_version":"1.0","sdk":{"name":"test"},"timestamp":"2026-11-29T00:00:00Z","severity":"info","trace_id":%q,"payload":{"message":"old"}}`, id, trace)}
			if _, err = store.StoreAndEnqueue(ctx, project("alpha"), e); err != nil {
				t.Fatal(err)
			}
			m.ok("INSERT INTO traces(project_id,trace_key,trace_id,started_at) VALUES($1,$2,$3,1)", project("alpha"), key("old-trace"), trace)
			m.ok("INSERT INTO logs(project_id,log_id,occurred_at,severity,body) VALUES($1,$2,1,'info','{}')", project("alpha"), id)
			if err = migrations.Apply(ctx, db, engine); err != nil {
				t.Fatal(err)
			}
			if m.number("SELECT COUNT(*) FROM logs WHERE project_id=$1 AND log_id=$2 AND trace_id=$3 AND reported_trace_id=$3", project("alpha"), id, trace) != 1 {
				t.Fatal("migration did not restore correlation")
			}
		})
	}
}
