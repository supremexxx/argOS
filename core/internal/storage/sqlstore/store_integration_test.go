//go:build integration

package sqlstore_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	_ "github.com/lib/pq"
	_ "github.com/mattn/go-sqlite3"
	"github.com/supremexxx/argOS/core/internal/events"
	"github.com/supremexxx/argOS/core/internal/ingestion"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/privacy"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/migrations"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fixedClock struct{ platform.SystemClock }

func (fixedClock) Now() time.Time { return time.Unix(1700000000, 0) }

func run(t *testing.T, name string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v: %s", name, err, out)
	}
	return strings.TrimSpace(string(out))
}
func blankDatabase(t *testing.T, engine string) (*sql.DB, string) {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "events.db") + "?_journal_mode=WAL&_synchronous=FULL&_foreign_keys=on&_busy_timeout=3000"
	if engine == "postgres" {
		bin := run(t, "pg_config", "--bindir")
		dir, err := os.MkdirTemp("/tmp", "argos-core-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.RemoveAll(dir); err != nil {
				t.Error(err)
			}
		})
		cluster := filepath.Join(dir, "data")
		run(t, filepath.Join(bin, "initdb"), "-D", cluster, "-U", "argos_test", "-A", "trust", "--no-locale", "-E", "UTF8")
		ctl := filepath.Join(bin, "pg_ctl")
		run(t, ctl, "-D", cluster, "-l", filepath.Join(dir, "postgres.log"), "-w", "start", "-o", "-h '' -k "+dir+" -p 15432 -c fsync=on -c synchronous_commit=on")
		t.Cleanup(func() { run(t, ctl, "-D", cluster, "-w", "stop", "-m", "fast") })
		dsn = "host=" + dir + " port=15432 user=argos_test dbname=postgres sslmode=disable"
	}
	db, err := sql.Open(engine, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db, dsn
}
func key(name string) string {
	if strings.Contains("|a|b|c|", "|"+strings.ToLower(name)+"|") {
		return "00000000-0000-4000-8000-00000000000" + strings.ToLower(name)
	}
	h := sha256.Sum256([]byte(strings.ToLower(name)))
	return fmt.Sprintf("%x-%x-%x-%x-%x", h[:4], h[4:6], h[6:8], h[8:10], h[10:16])
}
func project(name string) platform.Project { return platform.Project(key(name)) }
func database(t *testing.T, engine string) *sql.DB {
	db, _ := blankDatabase(t, engine)
	if err := migrations.Apply(context.Background(), db, engine); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO organizations(org_id,name) VALUES($1,'test')", key("org")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"alpha", "beta", "race"} {
		if _, err := db.Exec("INSERT INTO projects(project_id,org_id,slug) VALUES($1,$2,$3)", key(p), key("org"), p); err != nil {
			t.Fatal(err)
		}
	}
	return db
}
func event(id, kind string) privacy.Canonical {
	upper := id == "A"
	id = key(id)
	if upper {
		id = strings.ToUpper(id)
	}
	return privacy.Canonical{ID: id, Kind: kind, JSON: fmt.Sprintf(`{"event_id":%q,"event_type":%q,"sdk":{"name":"test"},"schema_version":"1.0","timestamp":"2026-11-29T00:00:00Z"}`, id, kind)}
}
func TestRepositoryContract(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			s, err := sqlstore.New(db, fixedClock{}, []byte(strings.Repeat("k", 32)))
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range []privacy.Canonical{event("c", "log"), event("b", "trace"), event("a", "log")} {
				if got, err := s.StoreAndEnqueue(ctx, project("alpha"), e); err != nil || got != ingestion.Created {
					t.Fatal(got, err)
				}
			}
			original := event("a", "log")
			if _, err := s.StoreAndEnqueue(ctx, project("alpha"), event("A", "log")); err != platform.Conflict {
				t.Fatal("case-variant UUID key", err)
			}
			outcomes := make(chan ingestion.Commit, 2)
			for i := 0; i < 2; i++ {
				go func() {
					got, err := s.StoreAndEnqueue(ctx, project("race"), original)
					if err != nil {
						t.Error(err)
					}
					outcomes <- got
				}()
			}
			one, two := <-outcomes, <-outcomes
			if !(one == ingestion.Created && two == ingestion.PreviouslyCommitted || two == ingestion.Created && one == ingestion.PreviouslyCommitted) {
				t.Fatal(one, two)
			}
			if got, err := s.StoreAndEnqueue(ctx, project("alpha"), original); got != ingestion.PreviouslyCommitted || err != nil {
				t.Fatal(got, err)
			}
			if _, err := s.StoreAndEnqueue(ctx, project("alpha"), event("a", "changed")); !errors.Is(err, platform.Conflict) {
				t.Fatal(err)
			}
			if got, err := s.Get(ctx, project("alpha"), key("a")); got != original || err != nil {
				t.Fatal(got, err)
			}
			if _, err := s.Get(ctx, project("beta"), key("a")); !errors.Is(err, platform.NotFound) {
				t.Fatal(err)
			}
			if _, err := s.StoreAndEnqueue(ctx, project("beta"), event("a", "private")); err != nil {
				t.Fatal(err)
			}
			q := events.Query{Project: project("alpha"), Kind: "log", Limit: 1}
			page, err := s.List(ctx, q)
			if err != nil || len(page.Events) != 1 || page.Events[0] != original || page.Next == "" {
				t.Fatal(page, err)
			}
			q.Cursor = page.Next
			for _, bad := range []events.Query{{Project: project("beta"), Kind: q.Kind, Cursor: q.Cursor, Limit: 1}, {Project: q.Project, Kind: "trace", Cursor: q.Cursor, Limit: 1}, {Project: q.Project, Kind: q.Kind, Cursor: q.Cursor + "x", Limit: 1}} {
				if p, err := s.List(ctx, bad); !errors.Is(err, platform.Validation) || len(p.Events) != 0 {
					t.Fatal(p, err)
				}
			}
			page, err = s.List(ctx, q)
			if err != nil || len(page.Events) != 1 || page.Events[0].ID != key("c") || page.Next != "" {
				t.Fatal(page, err)
			}

			// Force the last insert to fail; neither the receipt nor the event may survive.
			trigger := "CREATE TRIGGER stop_job BEFORE INSERT ON jobs WHEN NEW.job_id='" + key("rollback") + "' BEGIN SELECT RAISE(ABORT,'synthetic-private'); END"
			if engine == "postgres" {
				trigger = "CREATE FUNCTION stop_job() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.job_id='" + key("rollback") + "' THEN RAISE EXCEPTION 'synthetic-private'; END IF; RETURN NEW; END $$; CREATE TRIGGER stop_job BEFORE INSERT ON jobs FOR EACH ROW EXECUTE FUNCTION stop_job()"
			}
			if _, err = db.Exec(trigger); err != nil {
				t.Fatal(err)
			}
			if _, err = s.StoreAndEnqueue(ctx, project("alpha"), event("rollback", "log")); err != platform.Unavailable {
				t.Fatal(err)
			}
			// Cancellation while the caller is waiting for a pooled resource.
			db.SetMaxOpenConns(1)
			conn, err := db.Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			wait, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
			_, err = s.StoreAndEnqueue(wait, project("alpha"), event("cancel", "log"))
			cancel()
			conn.Close()
			if err != platform.Deadline {
				t.Fatal(err)
			}

			// Cancel a live, uncommitted write while the engine executes its last insert.
			slow := "CREATE TRIGGER slow_job BEFORE INSERT ON jobs WHEN NEW.job_id='" + key("slow") + "' BEGIN SELECT (WITH RECURSIVE n(x) AS (VALUES(0) UNION ALL SELECT x+1 FROM n WHERE x<1000000000) SELECT sum(x) FROM n); END"
			if engine == "postgres" {
				slow = "CREATE FUNCTION slow_job() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.job_id='" + key("slow") + "' THEN PERFORM pg_sleep(10); END IF; RETURN NEW; END $$; CREATE TRIGGER slow_job BEFORE INSERT ON jobs FOR EACH ROW EXECUTE FUNCTION slow_job()"
			}
			if _, err = db.Exec(slow); err != nil {
				t.Fatal(err)
			}
			wait, cancel = context.WithTimeout(ctx, 100*time.Millisecond)
			_, err = s.StoreAndEnqueue(wait, project("alpha"), event("slow", "log"))
			cancel()
			if err != platform.Deadline {
				t.Fatal(err)
			}
			for _, table := range []string{"events", "event_payloads", "jobs", "event_dedup"} {
				var count int
				id := "event_id"
				if table == "jobs" {
					id = "job_id"
				}
				if err := db.QueryRow("SELECT COUNT(*) FROM "+table+" WHERE "+id+" IN ($1,$2,$3)", key("rollback"), key("cancel"), key("slow")).Scan(&count); err != nil || count != 0 {
					t.Fatal(table, count, err)
				}
			}
			// Same pool works after failures, with every connection returned.
			if _, err = s.StoreAndEnqueue(ctx, project("alpha"), event("next", "log")); err != nil || db.Stats().InUse != 0 {
				t.Fatal(err, db.Stats())
			}
		})
	}
}
