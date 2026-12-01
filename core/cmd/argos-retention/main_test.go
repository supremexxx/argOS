package main

import (
	"bytes"
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/privacy"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/migrations"
)

type pastClock struct{ platform.SystemClock }

func (pastClock) Now() time.Time { return time.Now().Add(-100 * 24 * time.Hour) }

func TestRetentionCommand(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "test.db")
	db, err := sql.Open("sqlite3", "file:"+path+"?_foreign_keys=on&_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = migrations.Apply(ctx, db, "sqlite3"); err != nil {
		t.Fatal(err)
	}
	org := "00000000-0000-4000-8000-000000000001"
	project := "00000000-0000-4000-8000-000000000002"
	id := "00000000-0000-4000-8000-000000000003"
	if _, err = db.Exec("INSERT INTO organizations VALUES($1,'org')", org); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO projects VALUES($1,$2,'project')", project, org); err != nil {
		t.Fatal(err)
	}
	store, err := sqlstore.New(db, pastClock{}, bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	old := privacy.Canonical{ID: id, Kind: "log.entry", JSON: `{"event_id":"` + id + `","event_type":"log.entry","schema_version":"1.0","sdk":{"name":"test"},"timestamp":"2026-01-01T00:00:00Z"}`}
	if _, err = store.StoreAndEnqueue(ctx, platform.Project(project), old); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("UPDATE jobs SET state='succeeded'"); err != nil {
		t.Fatal(err)
	}
	noEnv := func(string) string { return "" }
	args := func(project string, extra ...string) []string {
		return append([]string{"-engine", "sqlite3", "-sqlite-path", path, "-project", project, "-once"}, extra...)
	}
	var out bytes.Buffer
	for _, invalid := range [][]string{args("invalid"), args(project, "-batch", "0"), args(project, "-error-days", "0"), args(project, "-interval", "1s"), args(project, "extra")} {
		if err = run(ctx, invalid, noEnv, &out, 42); err == nil {
			t.Fatal("invalid arguments accepted", invalid)
		}
	}
	if err = run(ctx, args("00000000-0000-4000-8000-000000000009"), noEnv, &out, 42); err == nil || !strings.Contains(err.Error(), "not-found") {
		t.Fatal("unknown project", err)
	}
	if err = run(ctx, args(project), noEnv, &out, 42); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != `{"events":1,"jobs":1,"receipts":1,"metric_samples":0,"metric_windows":0}` {
		t.Fatal("summary", out.String())
	}
}
