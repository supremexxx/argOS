//go:build integration

package sqlstore_test

import (
	"context"
	"database/sql"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/supremexxx/argOS/core/internal/jobs"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/internal/storage/worker"
)

func TestWorkerIntegration(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			m := modelTest{t, db, engine}
			store, err := sqlstore.NewJobStore(db, engine)
			if err != nil {
				t.Fatal(err)
			}
			m.ok("CREATE TABLE worker_effects (id TEXT PRIMARY KEY)")
			add := func(name string) {
				m.ok("INSERT INTO jobs(project_id,job_id,job_type,idempotency_key,state,fencing_token,next_attempt_at) VALUES($1,$2,'work',$3,'pending',0,0)", project("alpha"), key(name), name)
			}
			w := worker.Worker{Store: store, Project: project("alpha"), Kind: "work", Owner: "worker", LeaseDuration: time.Second, RenewInterval: 50 * time.Millisecond, PollInterval: 10 * time.Millisecond, Policy: jobs.RetryPolicy{Base: time.Second, Max: time.Second, MaxAttempts: 3}, RecoveryLimit: 10, Random: func(int64) (int64, error) { return 0, nil }}
			add("success")
			w.Handle = func(ctx context.Context, l jobs.Lease) (func(context.Context, *sql.Tx) error, bool, error) {
				return func(ctx context.Context, tx *sql.Tx) error {
					_, err := tx.ExecContext(ctx, "INSERT INTO worker_effects(id) VALUES($1)", l.JobID)
					return err
				}, false, nil
			}
			if ok, err := w.RunOnce(ctx); !ok || err != nil {
				t.Fatal(ok, err)
			}
			if m.number("SELECT COUNT(*) FROM jobs WHERE job_id=$1 AND state='succeeded'", key("success")) != 1 || m.number("SELECT COUNT(*) FROM worker_effects") != 1 {
				t.Fatal("missing successful commit")
			}
			add("failure")
			w.Handle = func(context.Context, jobs.Lease) (func(context.Context, *sql.Tx) error, bool, error) {
				return nil, false, errors.New("temporary")
			}
			if ok, err := w.RunOnce(ctx); !ok || err != nil {
				t.Fatal(ok, err)
			}
			if m.number("SELECT COUNT(*) FROM jobs WHERE job_id=$1 AND state='retry_wait' AND attempt=1", key("failure")) != 1 {
				t.Fatal("missing retry")
			}
			if m.number("SELECT COUNT(*) FROM jobs WHERE job_id=$1 AND last_error='internal'", key("failure")) != 1 {
				t.Fatal("filtered diagnostic missing")
			}
			add("invalid")
			w.Handle = func(context.Context, jobs.Lease) (func(context.Context, *sql.Tx) error, bool, error) {
				return nil, false, platform.Validation
			}
			if ok, err := w.RunOnce(ctx); !ok || err != nil {
				t.Fatal(ok, err)
			}
			if m.number("SELECT COUNT(*) FROM jobs WHERE job_id=$1 AND state='dead_letter' AND last_error='validation'", key("invalid")) != 1 {
				t.Fatal("permanent validation error not recorded")
			}
			add("rollback")
			w.Handle = func(context.Context, jobs.Lease) (func(context.Context, *sql.Tx) error, bool, error) {
				return func(ctx context.Context, tx *sql.Tx) error {
					if _, err := tx.ExecContext(ctx, "INSERT INTO worker_effects(id) VALUES('rollback')"); err != nil {
						return err
					}
					return errors.New("effect failed")
				}, false, nil
			}
			if ok, err := w.RunOnce(ctx); !ok || err != nil {
				t.Fatal(ok, err)
			}
			if m.number("SELECT COUNT(*) FROM worker_effects WHERE id='rollback'") != 0 || m.number("SELECT COUNT(*) FROM jobs WHERE job_id=$1 AND state='retry_wait'", key("rollback")) != 1 {
				t.Fatal("effect failure was not rolled back and retried")
			}
			add("cancel")
			started := make(chan jobs.Lease, 1)
			finished := make(chan error, 1)
			w.Handle = func(ctx context.Context, l jobs.Lease) (func(context.Context, *sql.Tx) error, bool, error) {
				started <- l
				<-ctx.Done()
				return nil, false, ctx.Err()
			}
			go func() { _, err := w.RunOnce(ctx); finished <- err }()
			l := <-started
			if err := store.ChangeJobState(ctx, project("alpha"), l.JobID, key("worker-audit"), "operator", jobs.Cancel); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-finished:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("cancellation not observed")
			}
			if m.number("SELECT COUNT(*) FROM jobs WHERE job_id=$1 AND state='cancelled'", l.JobID) != 1 {
				t.Fatal("not cancelled")
			}
			add("shutdown")
			runCtx, cancel := context.WithCancel(ctx)
			started2 := make(chan struct{})
			var called atomic.Int32
			w.Handle = func(ctx context.Context, l jobs.Lease) (func(context.Context, *sql.Tx) error, bool, error) {
				called.Add(1)
				close(started2)
				<-ctx.Done()
				return nil, false, ctx.Err()
			}
			go func() { finished <- w.Run(runCtx) }()
			<-started2
			cancel()
			select {
			case err := <-finished:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("shutdown blocked")
			}
			if called.Load() != 1 || m.number("SELECT COUNT(*) FROM jobs WHERE job_id=$1 AND state='running'", key("shutdown")) != 1 {
				t.Fatal("shutdown changed durable state")
			}
		})
	}
}

func TestWorkerStaleLease(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			m := modelTest{t, db, engine}
			s, _ := sqlstore.NewJobStore(db, engine)
			m.ok("INSERT INTO jobs(project_id,job_id,job_type,idempotency_key,state,fencing_token,next_attempt_at) VALUES($1,$2,'work','stale','pending',0,0)", project("alpha"), key("stale"))
			started := make(chan jobs.Lease, 1)
			done := make(chan error, 1)
			w := worker.Worker{Store: s, Project: project("alpha"), Kind: "work", Owner: "worker", LeaseDuration: time.Second, RenewInterval: 30 * time.Millisecond, PollInterval: time.Second, Policy: jobs.DefaultRetryPolicy, RecoveryLimit: 10, Random: jobs.RandomJitter, Handle: func(ctx context.Context, l jobs.Lease) (func(context.Context, *sql.Tx) error, bool, error) {
				started <- l
				<-ctx.Done()
				return nil, false, ctx.Err()
			}}
			go func() { _, err := w.RunOnce(ctx); done <- err }()
			l := <-started
			m.ok("UPDATE jobs SET lease_until=0 WHERE project_id=$1 AND job_id=$2", project("alpha"), l.JobID)
			select {
			case err := <-done:
				if !errors.Is(err, platform.Conflict) {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("worker did not stop")
			}
		})
	}
}

func TestWorkerRenewsLease(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			m := modelTest{t, db, engine}
			s, _ := sqlstore.NewJobStore(db, engine)
			m.ok("INSERT INTO jobs(project_id,job_id,job_type,idempotency_key,state,fencing_token,next_attempt_at) VALUES($1,$2,'renew','renew','pending',0,0)", project("alpha"), key("renew"))
			w := worker.Worker{Store: s, Project: project("alpha"), Kind: "renew", Owner: "worker", LeaseDuration: 400 * time.Millisecond, RenewInterval: 50 * time.Millisecond, PollInterval: time.Second, Policy: jobs.DefaultRetryPolicy, RecoveryLimit: 10, Random: jobs.RandomJitter, Handle: func(ctx context.Context, l jobs.Lease) (func(context.Context, *sql.Tx) error, bool, error) {
				select {
				case <-time.After(700 * time.Millisecond):
					return func(context.Context, *sql.Tx) error { return nil }, false, nil
				case <-ctx.Done():
					return nil, false, ctx.Err()
				}
			}}
			if ok, err := w.RunOnce(ctx); !ok || err != nil {
				t.Fatal(ok, err)
			}
			if m.number("SELECT COUNT(*) FROM jobs WHERE job_id=$1 AND state='succeeded' AND attempt=1", key("renew")) != 1 {
				t.Fatal("job did not complete on renewed lease")
			}
		})
	}
}
