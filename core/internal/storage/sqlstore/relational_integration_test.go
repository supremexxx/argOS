//go:build integration

package sqlstore_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"github.com/lib/pq"
	sqlite "github.com/mattn/go-sqlite3"
	"github.com/supremexxx/argOS/core/internal/ingestion"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/migrations"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type modelTest struct {
	t      *testing.T
	db     *sql.DB
	engine string
}

func (m modelTest) ok(q string, args ...any) {
	m.t.Helper()
	if _, err := m.db.Exec(q, args...); err != nil {
		m.t.Fatalf("%s: %v", q, err)
	}
}
func (m modelTest) reject(q string, args ...any) {
	m.t.Helper()
	_, err := m.db.Exec(q, args...)
	var se sqlite.Error
	var pe *pq.Error
	if errors.As(err, &se) && se.Code == sqlite.ErrConstraint {
		return
	}
	if errors.As(err, &pe) && (pe.Code.Class() == "23" || pe.Code.Class() == "22" || pe.Code == "P0001") {
		return
	}
	m.t.Fatalf("expected constraint error for %s, got %v", q, err)
}

func TestMigrationRestoreAndPlan(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db, dsn := blankDatabase(t, engine)
			m := modelTest{t, db, engine}
			// An unversioned collision must roll back even the earlier CREATEs.
			m.ok("CREATE TABLE projects(legacy_marker INTEGER)")
			if err := migrations.Apply(ctx, db, engine); err == nil {
				t.Fatal("migration overwrote an unversioned table")
			}
			inventory := "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name IN ('organizations','schema_migrations')"
			if engine == "postgres" {
				inventory = "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=current_schema() AND table_name IN ('organizations','schema_migrations')"
			}
			if m.number(inventory) != 0 {
				t.Fatal("partially applied migration")
			}
			m.ok("DROP TABLE projects")
			for i := 0; i < 2; i++ {
				if err := migrations.Apply(ctx, db, engine); err != nil {
					t.Fatal(err)
				}
			}
			if m.number("SELECT COUNT(*) FROM schema_migrations") != migrations.Latest {
				t.Fatal("replay")
			}
			m.ok("INSERT INTO organizations VALUES($1,'restore')", key("org"))
			m.ok("INSERT INTO projects VALUES($1,$2,'alpha')", key("alpha"), key("org"))
			s, err := sqlstore.New(db, fixedClock{}, bytes.Repeat([]byte{1}, 32))
			if err != nil {
				t.Fatal(err)
			}
			e := event("restore", "log")
			if _, err = s.StoreAndEnqueue(ctx, project("alpha"), e); err != nil {
				t.Fatal(err)
			}
			snap := filepath.Join(t.TempDir(), "snapshot")
			var restored *sql.DB
			if engine == "sqlite3" {
				m.ok("VACUUM INTO $1", snap)
				restored, err = sql.Open(engine, snap+"?_foreign_keys=on")
				if err != nil {
					t.Fatal(err)
				}
				defer restored.Close()
				var integrity string
				if err := restored.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
					t.Fatal(integrity, err)
				}
				if (modelTest{t, restored, engine}).number("SELECT COUNT(*) FROM pragma_foreign_key_check") != 0 {
					t.Fatal("invalid restored references")
				}
			} else {
				bin := run(t, "pg_config", "--bindir")
				run(t, filepath.Join(bin, "pg_dump"), "-Fc", "-f", snap, "--dbname", dsn)
				var target string
				restored, target = blankDatabase(t, engine)
				run(t, filepath.Join(bin, "pg_restore"), "--exit-on-error", "--dbname", target, snap)
			}
			if err = migrations.Apply(ctx, restored, engine); err != nil {
				t.Fatal(err)
			}
			reader, err := sqlstore.New(restored, fixedClock{}, bytes.Repeat([]byte{1}, 32))
			if err != nil {
				t.Fatal(err)
			}
			if got, err := reader.Get(ctx, project("alpha"), e.ID); err != nil || got != e {
				t.Fatal(got, err)
			}
			if got, err := reader.StoreAndEnqueue(ctx, project("alpha"), e); err != nil || got != ingestion.PreviouslyCommitted {
				t.Fatal(got, err)
			}
			if (modelTest{t, restored, engine}).number("SELECT COUNT(*) FROM jobs") != 1 {
				t.Fatal("restored job count")
			}
			tx, err := db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			explain := "EXPLAIN QUERY PLAN "
			if engine == "postgres" {
				explain = "EXPLAIN "
				if _, err = tx.Exec("SET LOCAL enable_seqscan=off"); err != nil {
					t.Fatal(err)
				}
			}
			rows, err := tx.Query(explain+"SELECT event_id FROM events WHERE project_id=$1 ORDER BY received_at,event_id LIMIT 10", key("alpha"))
			if err != nil {
				t.Fatal(err)
			}
			var lines []string
			for rows.Next() {
				var line string
				if engine == "sqlite3" {
					var i, j, k int
					err = rows.Scan(&i, &j, &k, &line)
				} else {
					err = rows.Scan(&line)
				}
				if err != nil {
					t.Fatal(err)
				}
				lines = append(lines, line)
			}
			rows.Close()
			if !strings.Contains(strings.Join(lines, " "), "events_received") {
				t.Fatal(lines)
			}
			tx.Rollback()
			m.ok("UPDATE schema_migrations SET checksum='modified'")
			if migrations.Apply(ctx, db, engine) == nil {
				t.Fatal("accepted altered ledger")
			}
		})
	}
}
func (m modelTest) number(q string, args ...any) int64 {
	m.t.Helper()
	var n int64
	if err := m.db.QueryRow(q, args...).Scan(&n); err != nil {
		m.t.Fatal(err)
	}
	return n
}

func TestRelationalModel(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			db := database(t, engine)
			m := modelTest{t, db, engine}
			ctx := context.Background()
			a, b := key("alpha"), key("beta")
			s, err := sqlstore.New(db, fixedClock{}, bytes.Repeat([]byte{1}, 32))
			if err != nil {
				t.Fatal(err)
			}
			t.Run("identity and audit", func(t *testing.T) {
				m.t = t
				org, other, u, role := key("org"), key("org2"), key("user"), key("role")
				m.ok("INSERT INTO organizations VALUES($1,'other')", other)
				m.reject("INSERT INTO projects VALUES($1,$2,'alpha')", key("new-project"), org)
				m.ok("INSERT INTO projects VALUES($1,$2,'alpha')", key("outside"), other)
				m.ok("INSERT INTO users VALUES($1,'test-subject')", u)
				m.ok("INSERT INTO memberships VALUES($1,$2)", org, u)
				m.reject("INSERT INTO memberships VALUES($1,$2)", org, u)
				m.ok("INSERT INTO roles VALUES($1,$2,'reader')", org, role)
				insert := "INSERT INTO grants(org_id,project_id,user_id,role_id,permission) VALUES($1,$2,$3,$4,'read')"
				m.reject(insert, org, key("outside"), u, role)
				m.ok(insert, org, a, u, role)
				m.ok("INSERT INTO audit_logs VALUES($1,$2,'system','revoke','success','grant',1)", org, key("audit"))
				m.ok("UPDATE grants SET revoked_audit_id=$1 WHERE org_id=$2", key("audit"), org)
				m.reject("UPDATE grants SET revoked_audit_id=NULL WHERE org_id=$1", org)
				m.reject("DELETE FROM grants WHERE org_id=$1", org)
				m.reject("UPDATE audit_logs SET result='changed'")
				m.reject("DELETE FROM audit_logs")
				m.ok("INSERT INTO security_events VALUES($1,$2,$3,'rotation')", org, key("security"), key("audit"))
				m.reject("DELETE FROM security_events")
				cred := "INSERT INTO credentials VALUES($1,$2,$3,$4,$5,$6,100,NULL)"
				hash := sha256.Sum256([]byte("synthetic"))
				m.ok(cred, org, key("ingest"), a, nil, "ingestion", hash[:])
				m.reject(cred, org, key("token"), nil, u, "token", hash[:])
				m.reject(cred, org, key("short"), a, nil, "ingestion", []byte("short"))
				m.reject(cred, other, key("wrong"), a, nil, "ingestion", bytes.Repeat([]byte{1}, 32))
			})
			t.Run("builds frames and issues", func(t *testing.T) {
				m.t = t
				rel, build, module, art := key("release"), key("build"), key("module"), key("artifact")
				m.ok("INSERT INTO environments VALUES($1,$2,'test')", a, key("env"))
				m.reject("INSERT INTO environments VALUES($1,$2,'test')", a, key("env2"))
				m.ok("INSERT INTO releases VALUES($1,$2,'v1')", a, rel)
				m.ok("INSERT INTO builds VALUES($1,$2,$3,'binary-1')", a, build, rel)
				m.ok("INSERT INTO builds VALUES($1,$2,$3,'binary-2')", a, key("build2"), rel)
				m.reject("INSERT INTO builds VALUES($1,$2,$3,'foreign')", b, build, rel)
				m.ok("INSERT INTO artifacts VALUES($1,$2,$3,24,'staged')", a, art, bytes.Repeat([]byte{1}, 32))
				insert := "INSERT INTO build_modules VALUES($1,$2,$3,'binary-1','arm64',$4,'verified')"
				m.reject(insert, a, build, module, art)
				m.ok("UPDATE artifacts SET status='verified' WHERE project_id=$1", a)
				m.ok(insert, a, build, module, art)
				m.reject("DELETE FROM artifacts WHERE project_id=$1", a)
				e := event("error1", "error")
				if _, err := s.StoreAndEnqueue(ctx, project("alpha"), e); err != nil {
					t.Fatal(err)
				}
				m.ok("INSERT INTO stack_frames VALUES($1,$2,0,$3,$4,'{}')", a, e.ID, build, module)
				m.ok("INSERT INTO symbolication_results VALUES($1,$2,0,$3,$4,$5,'v1','{}')", a, e.ID, build, module, art)
				m.reject("INSERT INTO symbolication_results VALUES($1,$2,0,$3,$4,$5,'v2','{}')", a, e.ID, key("build2"), module, art)
				m.reject("UPDATE stack_frames SET raw_frame='{}'")
				issue := key("issue")
				m.ok("INSERT INTO issues VALUES($1,$2,'open',10)", a, issue)
				m.ok("INSERT INTO audit_logs VALUES($1,$2,'system','associate','success','issue',1)", key("org"), key("group-audit"))
				m.ok("INSERT INTO issue_fingerprints VALUES($1,'stack','v1','sig',$2,$3,$4)", a, issue, key("org"), key("group-audit"))
				m.ok("INSERT INTO issue_occurrences VALUES($1,$2,$3)", a, e.ID, issue)
				m.reject("INSERT INTO issue_occurrences VALUES($1,$2,$3)", a, e.ID, issue)
				m.reject("INSERT INTO issue_occurrences VALUES($1,$2,$3)", b, e.ID, issue)
			})
			t.Run("session flow trace and logs", func(t *testing.T) {
				m.t = t
				sess, def, flow := key("session"), key("definition"), key("flow")
				m.ok("INSERT INTO sessions VALUES($1,$2,10,NULL,'unknown')", a, sess)
				m.reject("UPDATE sessions SET ended_at=9 WHERE project_id=$1", a)
				m.ok("INSERT INTO flow_definitions VALUES($1,$2,'v1')", a, def)
				insert := "INSERT INTO flow_instances VALUES($1,$2,$3,$4,$5,10,NULL)"
				m.ok(insert, a, flow, def, "v1", sess)
				m.reject(insert, a, key("otherflow"), def, "v2", sess)
				m.ok("INSERT INTO flow_steps VALUES($1,$2,0,'start',10)", a, flow)
				m.reject("INSERT INTO flow_steps VALUES($1,$2,0,'again',11)", a, flow)
				trace, span := strings.Repeat("a", 32), strings.Repeat("b", 16)
				m.ok("INSERT INTO traces VALUES($1,$2,$3,10)", a, key("trace"), trace)
				m.ok("INSERT INTO spans VALUES($1,$2,$3,NULL,10,1,NULL)", a, trace, span)
				m.reject("INSERT INTO spans VALUES($1,$2,$3,NULL,10,1,NULL)", b, trace, span)
				m.reject("INSERT INTO spans VALUES($1,$2,$3,$3,10,1,NULL)", a, trace, strings.Repeat("c", 16))
				m.ok("INSERT INTO logs(project_id,log_id,trace_id,occurred_at,severity,body) VALUES($1,$2,$3,10,'info','{}')", a, key("log"), trace)
				m.reject("INSERT INTO logs(project_id,log_id,trace_id,occurred_at,severity,body) VALUES($1,$2,$3,10,'info','{}')", b, key("log"), trace)
			})
			t.Run("receipt lifetime payload and job constraints", func(t *testing.T) {
				m.t = t
				scope := project("race")
				e := event("retained", "log")
				if _, err := s.StoreAndEnqueue(ctx, scope, e); err != nil {
					t.Fatal(err)
				}
				m.reject("DELETE FROM event_payloads WHERE project_id=$1", scope)
				m.reject("UPDATE event_payloads SET body='{}' WHERE project_id=$1", scope)
				m.reject("UPDATE jobs SET state='running' WHERE project_id=$1", scope)
				m.reject("INSERT INTO jobs(project_id,job_id,job_type,idempotency_key,state,lease_until,lease_owner,fencing_token,next_attempt_at) SELECT project_id,$1,job_type,idempotency_key,state,lease_until,lease_owner,fencing_token,next_attempt_at FROM jobs WHERE project_id=$2", key("anotherjob"), scope)
				if n, err := s.PurgeEvents(ctx, scope, time.Now().UnixMicro(), 1); n != 0 || err != nil {
					t.Fatal(n, err)
				}
				m.ok("UPDATE jobs SET state='succeeded' WHERE project_id=$1", scope)
				if n, err := s.PurgeEvents(ctx, scope, time.Now().UnixMicro(), 1); n != 1 || err != nil {
					t.Fatal(n, err)
				}
				if m.number("SELECT COUNT(*) FROM event_payloads WHERE project_id=$1", scope) != 0 {
					t.Fatal("orphan payload")
				}
				m.ok("DELETE FROM jobs WHERE project_id=$1", scope)
				if n, err := s.PurgeReceipts(ctx, scope, 1); err != nil || n != 0 {
					t.Fatal(n, err)
				}
				if outcome, err := s.StoreAndEnqueue(ctx, scope, e); outcome != ingestion.PreviouslyCommitted || err != nil {
					t.Fatal(outcome, err)
				}
				m.ok("UPDATE event_dedup SET received_at=0, expires_at=1 WHERE project_id=$1", scope)
				if n, err := s.PurgeReceipts(ctx, scope, 1); err != nil || n != 1 {
					t.Fatal(n, err)
				}
			})
			t.Run("idempotent aggregate", func(t *testing.T) {
				m.t = t
				series := key("series")
				m.ok(`INSERT INTO metric_series VALUES($1,$2,'latency','{"a":"one","b":"two"}','ms')`, a, series)
				m.reject(`INSERT INTO metric_series VALUES($1,$2,'latency','{"b":"two","a":"one"}','ms')`, a, key("series2"))
				result := make(chan error, 2)
				for i := 0; i < 2; i++ {
					go func() { result <- s.RecordMinute(ctx, project("alpha"), series, "same", 1, 10) }()
				}
				for i := 0; i < 2; i++ {
					if err := <-result; err != nil {
						t.Fatal(err)
					}
				}
				if err := s.RecordMinute(ctx, project("alpha"), series, "next", 2, 14); err != nil {
					t.Fatal(err)
				}
				if err := s.RecordMinute(ctx, project("alpha"), series, "same", 1, 11); err != platform.Conflict {
					t.Fatal(err)
				}
				if m.number("SELECT population FROM metric_rollups") != 2 || m.number("SELECT CAST(total AS BIGINT) FROM metric_rollups") != 24 || m.number("SELECT SUM(population) FROM metric_buckets") != 2 {
					t.Fatal("non-idempotent rollup")
				}
			})
			t.Run("incident transition and outbox", func(t *testing.T) {
				m.t = t
				rule, incident := key("rule"), key("incident")
				m.ok("INSERT INTO alert_rules VALUES($1,$2,'v1','{}')", a, rule)
				open := "INSERT INTO alert_incidents VALUES($1,$2,$3,'v1','threshold',100,NULL)"
				tx, err := db.Begin()
				if err != nil {
					t.Fatal(err)
				}
				if _, err = tx.Exec(open, a, incident, rule); err != nil {
					t.Fatal(err)
				}
				if _, err = tx.Exec("INSERT INTO outbox VALUES($1,$2,$3,'raise',100,'{}')", a, key("out"), incident); err != nil {
					t.Fatal(err)
				}
				if err = tx.Commit(); err != nil {
					t.Fatal(err)
				}
				m.reject(open, a, key("incident2"), rule)
				m.reject("INSERT INTO outbox VALUES($1,$2,$3,'raise',100,'{}')", a, key("out2"), incident)
				tx, err = db.Begin()
				if err != nil {
					t.Fatal(err)
				}
				if _, err = tx.Exec("UPDATE alert_incidents SET closed_at=110 WHERE project_id=$1", a); err != nil {
					t.Fatal(err)
				}
				if _, err = tx.Exec("INSERT INTO outbox VALUES($1,$2,$3,'raise',110,'{}')", a, key("out2"), incident); err == nil {
					t.Fatal("expected duplicate")
				}
				if err = tx.Rollback(); err != nil {
					t.Fatal(err)
				}
				if m.number("SELECT COUNT(*) FROM alert_incidents WHERE closed_at IS NULL") != 1 {
					t.Fatal("transition escaped rollback")
				}
				m.ok("UPDATE alert_incidents SET closed_at=120 WHERE project_id=$1", a)
				m.ok(open, a, key("incident2"), rule)
			})
		})
	}
}
