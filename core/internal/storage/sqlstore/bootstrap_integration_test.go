//go:build integration

package sqlstore_test

import (
	"context"
	"database/sql"
	"errors"
	"github.com/supremexxx/argOS/core/migrations"
	"testing"
	"time"

	"github.com/supremexxx/argOS/core/internal/bootstrap"
	"github.com/supremexxx/argOS/core/internal/jobs"
	"github.com/supremexxx/argOS/core/internal/platform"
)

func TestRuntimeWorkerStartup(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			db := database(t, engine)
			m := modelTest{t, db, engine}
			m.ok("INSERT INTO jobs(project_id,job_id,job_type,idempotency_key,state,fencing_token,next_attempt_at) VALUES($1,$2,'work','startup','pending',0,0)", project("alpha"), key("startup"))
			handled := make(chan struct{}, 1)
			cfg := bootstrap.Config{Database: db, Engine: engine, Project: project("alpha"), Kind: "work", Owner: "startup-worker", LeaseDuration: time.Second, RenewInterval: 100 * time.Millisecond, PollInterval: 10 * time.Millisecond, Retry: jobs.DefaultRetryPolicy, RecoveryLimit: 10, Random: jobs.RandomJitter, Handler: func(ctx context.Context, l jobs.Lease) (func(context.Context, *sql.Tx) error, bool, error) {
				return func(ctx context.Context, tx *sql.Tx) error {
					_, err := tx.ExecContext(ctx, "UPDATE projects SET slug='processed' WHERE project_id=$1", l.Project)
					if err == nil {
						handled <- struct{}{}
					}
					return err
				}, false, nil
			}}
			invalid := cfg
			invalid.Handler = nil
			if err := bootstrap.Run(context.Background(), invalid); !errors.Is(err, platform.Validation) {
				t.Fatal("missing handler", err)
			}
			if m.number("SELECT COUNT(*) FROM jobs WHERE state='pending'") != 1 {
				t.Fatal("invalid startup claimed work")
			}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- bootstrap.Run(ctx, cfg) }()
			select {
			case <-handled:
			case err := <-done:
				t.Fatal("runtime exited", err)
			case <-time.After(10 * time.Second):
				t.Fatal("job not processed")
			}
			// The callback runs before commit; wait until the committed state is visible.
			deadline := time.After(5 * time.Second)
			for m.number("SELECT COUNT(*) FROM jobs WHERE job_id=$1 AND state='succeeded'", key("startup")) != 1 {
				select {
				case <-deadline:
					t.Fatal("completion not committed")
				case <-time.After(10 * time.Millisecond):
				}
			}
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("runtime did not stop")
			}
			if m.number("SELECT COUNT(*) FROM projects WHERE project_id=$1 AND slug='processed'", project("alpha")) != 1 {
				t.Fatal("effect missing")
			}
			if err := db.Ping(); err != nil {
				t.Fatal("runtime closed caller database", err)
			}
			stopped, cancelled := context.WithCancel(context.Background())
			cancelled()
			if err := bootstrap.Run(stopped, cfg); !errors.Is(err, context.Canceled) {
				t.Fatal("cancelled startup", err)
			}
		})
	}
}

func TestRuntimeMigratesNewDatabase(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			db, _ := blankDatabase(t, engine)
			db.SetMaxOpenConns(1)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			cfg := bootstrap.Config{Database: db, Engine: engine, Project: project("alpha"), Kind: "work", Owner: "worker", LeaseDuration: time.Second, RenewInterval: 100 * time.Millisecond, PollInterval: 10 * time.Millisecond, Retry: jobs.DefaultRetryPolicy, RecoveryLimit: 10, Random: jobs.RandomJitter, Handler: func(context.Context, jobs.Lease) (func(context.Context, *sql.Tx) error, bool, error) {
				t.Error("unexpected task")
				return nil, false, nil
			}}
			done := make(chan error, 1)
			go func() { done <- bootstrap.Run(ctx, cfg) }()
			deadline := time.After(10 * time.Second)
			for {
				var count int
				err := db.QueryRow("SELECT COUNT(*) FROM schema_migrations").Scan(&count)
				if err == nil && count == migrations.Latest {
					break
				}
				select {
				case err := <-done:
					t.Fatal("runtime exited", err)
				case <-deadline:
					t.Fatal("migrations not installed", err)
				case <-time.After(20 * time.Millisecond):
				}
			}
			cancel()
			select {
			case err := <-done:
				if err != nil && !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("runtime did not stop")
			}
		})
	}
}
