//go:build integration

package sqlstore_test

import (
	"context"
	"testing"
	"time"

	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/migrations"
)

func TestJobPriorityAndAging(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			m := modelTest{t, db, engine}
			s, err := sqlstore.NewJobStore(db, engine)
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now().UnixMicro()
			add := func(p, name string, priority int, when int64) {
				m.ok("INSERT INTO jobs(project_id,job_id,job_type,idempotency_key,state,fencing_token,next_attempt_at,priority) VALUES($1,$2,'priority',$3,'pending',0,$4,$5)", project(p), key(name), name, when, priority)
			}
			add("alpha", "recent-low", 0, now-1000000)
			add("alpha", "recent-high", 10, now-1000000)
			add("beta", "other", 100, now-1000000)
			first, err := s.Claim(ctx, project("alpha"), "priority", "worker", time.Minute)
			if err != nil || first.JobID != key("recent-high") {
				t.Fatal("priority", first, err)
			}
			add("alpha", "old-low", 0, now-int64(102*time.Minute/time.Microsecond))
			add("alpha", "new-high", 100, now-1000000)
			second, err := s.Claim(ctx, project("alpha"), "priority", "worker", time.Minute)
			if err != nil || second.JobID != key("old-low") {
				t.Fatal("aging", second, err)
			}
			add("alpha", "future", 100, now+int64(time.Hour/time.Microsecond))
			third, err := s.Claim(ctx, project("alpha"), "priority", "worker", time.Minute)
			if err != nil || third.JobID != key("new-high") {
				t.Fatal("due or scope", third, err)
			}
			m.reject("UPDATE jobs SET priority=101 WHERE project_id=$1 AND job_id=$2", project("alpha"), key("future"))
		})
	}
}

func TestPriorityMigrationPreservesJobs(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			m := modelTest{t, db, engine}
			m.ok("INSERT INTO jobs(project_id,job_id,job_type,idempotency_key,state,fencing_token,next_attempt_at) VALUES($1,$2,'work','old','pending',0,0)", project("alpha"), key("old-job"))
			m.ok("DROP INDEX jobs_scoped_ready")
			m.ok("ALTER TABLE jobs DROP COLUMN priority")
			m.ok("DELETE FROM schema_migrations WHERE version=9")
			if err := migrations.Apply(ctx, db, engine); err != nil {
				t.Fatal(err)
			}
			if m.number("SELECT COUNT(*) FROM jobs WHERE project_id=$1 AND job_id=$2 AND priority=0 AND state='pending'", project("alpha"), key("old-job")) != 1 {
				t.Fatal("existing job changed")
			}
		})
	}
}
