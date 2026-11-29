//go:build integration

package sqlstore_test

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/supremexxx/argOS/core/internal/jobs"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
)

func TestJobLeases(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			m := modelTest{t, db, engine}
			m.ok("INSERT INTO jobs(project_id,job_id,job_type,idempotency_key,state,fencing_token,next_attempt_at) VALUES($1,$2,'test','key','pending',0,0)", project("alpha"), key("job"))
			s, err := sqlstore.NewJobStore(db, engine)
			if err != nil {
				t.Fatal(err)
			}
			var wg sync.WaitGroup
			results := make(chan jobs.Lease, 2)
			errs := make(chan error, 2)
			for _, owner := range []string{"one", "two"} {
				wg.Add(1)
				go func(owner string) {
					defer wg.Done()
					l, e := s.Claim(ctx, project("alpha"), "test", owner, time.Minute)
					results <- l
					errs <- e
				}(owner)
			}
			wg.Wait()
			close(results)
			close(errs)
			var lease jobs.Lease
			successes := 0
			for l := range results {
				if l.Fence > 0 {
					lease = l
					successes++
				}
			}
			if successes != 1 {
				t.Fatalf("claims: %d", successes)
			}
			for e := range errs {
				if e != nil && !errors.Is(e, platform.NotFound) {
					t.Fatal(e)
				}
			}
			renewed, err := s.Renew(ctx, lease, time.Minute)
			if err != nil || renewed.Fence != lease.Fence {
				t.Fatal(renewed, err)
			}
			if got := m.number("SELECT attempt FROM jobs WHERE project_id=$1 AND job_id=$2", project("alpha"), key("job")); got != 1 {
				t.Fatal(got)
			}
			m.ok("UPDATE jobs SET lease_until=0 WHERE project_id=$1 AND job_id=$2", project("alpha"), key("job"))
			if _, err = s.Renew(ctx, lease, time.Minute); !errors.Is(err, platform.Conflict) {
				t.Fatal(err)
			}
			if n, err := s.RecoverExpiredWithRetry(ctx, project("alpha"), "test", jobs.RetryPolicy{Base: time.Microsecond, Max: time.Microsecond, MaxAttempts: 10}, 10, func(int64) (int64, error) { return 0, nil }); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			m.ok("UPDATE jobs SET next_attempt_at=0 WHERE project_id=$1 AND job_id=$2", project("alpha"), key("job"))
			if got := m.number("SELECT COUNT(*) FROM jobs WHERE project_id=$1 AND job_id=$2 AND last_error='deadline'", project("alpha"), key("job")); got != 1 {
				t.Fatal("expired lease diagnostic", got)
			}
			if n, err := s.ReleaseDue(ctx, project("alpha")); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			next, err := s.Claim(ctx, project("alpha"), "test", "new", time.Minute)
			if err != nil || next.Fence <= lease.Fence {
				t.Fatal(next, err)
			}
			if err = s.Fail(ctx, lease, false, 0, 10); !errors.Is(err, platform.Conflict) {
				t.Fatal(err)
			}
			if err = s.Complete(ctx, next, func(context.Context, *sql.Tx) error { return errors.New("rollback") }); err == nil {
				t.Fatal("effect error ignored")
			}
			if got := m.number("SELECT COUNT(*) FROM jobs WHERE state='running' AND project_id=$1", project("alpha")); got != 1 {
				t.Fatal("completion failed to roll back", got)
			}
			bad := next
			bad.Attempt++
			policy := jobs.RetryPolicy{Base: time.Second, Max: time.Second, MaxAttempts: 3}
			minJitter := func(int64) (int64, error) { return 0, nil }
			if err = s.FailWithRetry(ctx, bad, false, policy, 0, minJitter); !errors.Is(err, platform.Conflict) {
				t.Fatal("altered attempt", err)
			}
			if err = s.FailWithRetry(ctx, next, false, policy, 5*time.Second, minJitter); err != nil {
				t.Fatal(err)
			}
			if n, err := s.ReleaseDue(ctx, project("alpha")); err != nil || n != 0 {
				t.Fatal("retry released early", n, err)
			}
			m.ok("UPDATE jobs SET next_attempt_at=0 WHERE project_id=$1 AND job_id=$2", project("alpha"), key("job"))
			if n, err := s.ReleaseDue(ctx, project("alpha")); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			next, err = s.Claim(ctx, project("alpha"), "test", "last", time.Minute)
			if err != nil || next.Attempt != 3 {
				t.Fatal(next, err)
			}
			if err = s.FailWithRetry(ctx, next, false, policy, 0, minJitter); err != nil {
				t.Fatal(err)
			}
			var state string
			if err = db.QueryRow("SELECT state FROM jobs WHERE project_id=$1 AND job_id=$2", project("alpha"), key("job")).Scan(&state); err != nil || state != "dead_letter" {
				t.Fatal(state, err)
			}
		})
	}
}

func TestExpiredRetryPolicy(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			m := modelTest{t, db, engine}
			s, err := sqlstore.NewJobStore(db, engine)
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"first", "second", "exhausted"} {
				m.ok("INSERT INTO jobs(project_id,job_id,job_type,idempotency_key,state,lease_owner,lease_until,fencing_token,next_attempt_at,attempt) VALUES($1,$2,'work',$3,'running','worker',0,1,0,$4)", project("alpha"), key(name), name, map[string]int{"first": 1, "second": 2, "exhausted": 3}[name])
			}
			m.ok("INSERT INTO jobs(project_id,job_id,job_type,idempotency_key,state,lease_owner,lease_until,fencing_token,next_attempt_at,attempt) VALUES($1,$2,'other','other','running','worker',0,1,0,1)", project("alpha"), key("other"))
			policy := jobs.RetryPolicy{Base: 10 * time.Second, Max: 20 * time.Second, MaxAttempts: 3}
			minimum := func(int64) (int64, error) { return 0, nil }
			var wg sync.WaitGroup
			counts := make(chan int64, 2)
			errs := make(chan error, 2)
			for i := 0; i < 2; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					n, e := s.RecoverExpiredWithRetry(ctx, project("alpha"), "work", policy, 10, minimum)
					counts <- n
					errs <- e
				}()
			}
			wg.Wait()
			close(counts)
			close(errs)
			var total int64
			for n := range counts {
				total += n
			}
			for e := range errs {
				if e != nil {
					t.Fatal(e)
				}
			}
			if total != 3 {
				t.Fatal("recovery count", total)
			}
			for _, tc := range []struct {
				name, state string
				min         int64
			}{{"first", "retry_wait", 4}, {"second", "retry_wait", 9}, {"exhausted", "dead_letter", 0}} {
				var state string
				var fence, remaining int64
				clock := "CAST((julianday('now')-2440587.5)*86400000000 AS INTEGER)"
				if engine == "postgres" {
					clock = "CAST(EXTRACT(EPOCH FROM clock_timestamp())*1000000 AS BIGINT)"
				}
				err := db.QueryRow("SELECT state,fencing_token,(next_attempt_at-("+clock+"))/1000000 FROM jobs WHERE project_id=$1 AND job_id=$2", project("alpha"), key(tc.name)).Scan(&state, &fence, &remaining)
				if err != nil || state != tc.state || fence != 2 || remaining < tc.min {
					t.Fatal(tc.name, state, fence, remaining, err)
				}
			}
			if m.number("SELECT COUNT(*) FROM jobs WHERE job_type='other' AND state='running'") != 1 {
				t.Fatal("other type changed")
			}
			if n, err := s.ReleaseDue(ctx, project("alpha")); err != nil || n != 0 {
				t.Fatal("released early", n, err)
			}
			old := jobs.Lease{Project: project("alpha"), JobID: key("first"), Owner: "worker", Fence: 1, Attempt: 1}
			if _, err := s.Renew(ctx, old, time.Minute); !errors.Is(err, platform.Conflict) {
				t.Fatal(err)
			}
			failure := errors.New("random unavailable")
			if _, err := s.RecoverExpiredWithRetry(ctx, project("alpha"), "other", policy, 1, func(int64) (int64, error) { return 0, failure }); !errors.Is(err, failure) {
				t.Fatal(err)
			}
			if m.number("SELECT COUNT(*) FROM jobs WHERE job_type='other' AND state='running' AND fencing_token=1") != 1 {
				t.Fatal("random failure modified task")
			}
		})
	}
}

func TestAuditedJobTransitions(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			m := modelTest{t, db, engine}
			s, err := sqlstore.NewJobStore(db, engine)
			if err != nil {
				t.Fatal(err)
			}
			m.ok("INSERT INTO jobs(project_id,job_id,job_type,idempotency_key,state,fencing_token,next_attempt_at) VALUES($1,$2,'work','x','pending',0,0)", project("alpha"), key("cancel-job"))
			lease, err := s.Claim(ctx, project("alpha"), "work", "worker", time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			if err = s.ChangeJobState(ctx, project("beta"), lease.JobID, key("audit1"), "operator", jobs.Cancel); !errors.Is(err, platform.Conflict) {
				t.Fatal(err)
			}
			if err = s.ChangeJobState(ctx, project("alpha"), lease.JobID, key("audit1"), "operator", jobs.Cancel); err != nil {
				t.Fatal(err)
			}
			if err = s.StopCancelled(ctx, lease); err != nil {
				t.Fatal(err)
			}
			m.ok("INSERT INTO jobs(project_id,job_id,job_type,idempotency_key,state,lease_owner,lease_until,fencing_token,next_attempt_at,attempt) VALUES($1,$2,'work','expired-cancel','cancel_requested','worker',0,1,0,1)", project("alpha"), key("expired-cancel"))
			if n, err := s.RecoverExpiredWithRetry(ctx, project("alpha"), "work", jobs.DefaultRetryPolicy, 10, func(int64) (int64, error) { return 0, nil }); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			if m.number("SELECT COUNT(*) FROM jobs WHERE job_id=$1 AND state='cancelled' AND fencing_token=2", key("expired-cancel")) != 1 {
				t.Fatal("expired cancellation stranded")
			}
			if m.number("SELECT COUNT(*) FROM audit_logs WHERE audit_id=$1 AND action='cancel'", key("audit1")) != 1 {
				t.Fatal("missing audit")
			}
			m.ok("INSERT INTO jobs(project_id,job_id,job_type,idempotency_key,state,fencing_token,next_attempt_at,attempt) VALUES($1,$2,'work','y','dead_letter',5,0,10)", project("alpha"), key("replay-job"))
			if err = s.ChangeJobState(ctx, project("alpha"), key("replay-job"), key("audit1"), "operator", jobs.Replay); err == nil {
				t.Fatal("duplicate audit accepted")
			}
			if m.number("SELECT COUNT(*) FROM jobs WHERE job_id=$1 AND state='dead_letter' AND attempt=10", key("replay-job")) != 1 {
				t.Fatal("audit failure did not roll back")
			}
			if err = s.ChangeJobState(ctx, project("alpha"), key("replay-job"), key("audit2"), "operator", jobs.Replay); err != nil {
				t.Fatal(err)
			}
			if m.number("SELECT COUNT(*) FROM jobs WHERE job_id=$1 AND state='pending' AND attempt=0 AND fencing_token=5 AND idempotency_key='y'", key("replay-job")) != 1 {
				t.Fatal("replay state")
			}
		})
	}
}
