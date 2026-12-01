package main

import (
	"context"
	"database/sql"
	"errors"
	"github.com/supremexxx/argOS/core/migrations"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestConfigRejectsMissingInputs(t *testing.T) {
	for _, args := range [][]string{nil, {"-engine", "sqlite3", "-project", "p", "-owner", "o"}, {"-engine", "postgres", "-project", "p", "-owner", "o"}, {"-engine", "unknown", "-project", "p", "-owner", "o"}} {
		if err := run(context.Background(), args, func(string) string { return "" }); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}

func TestConfigRejectsEventTypes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "argos.db")
	for _, eventType := range []string{"", "session.start", "log.entry,unknown", "log.entry,log.entry", "all,log.entry", "log.entry, trace.span"} {
		args := []string{"-engine", "sqlite3", "-sqlite-path", path, "-project", "00000000-0000-4000-8000-000000000001", "-owner", "test", "-event-type", eventType}
		if err := run(context.Background(), args, func(string) string { return "" }); err == nil {
			t.Fatal("accepted", eventType)
		}
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("rejected input created a database", err)
	}
}

func TestSQLiteExecutableStartup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "argos.db")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, []string{"-engine", "sqlite3", "-sqlite-path", path, "-project", "00000000-0000-4000-8000-000000000001", "-owner", "test"}, func(string) string { return "" })
	}()
	db, err := sql.Open("sqlite3", "file:"+path+"?_foreign_keys=on&_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	deadline := time.After(10 * time.Second)
	for {
		var count int
		err = db.QueryRow("SELECT COUNT(*) FROM schema_migrations").Scan(&count)
		if err == nil && count == migrations.Latest {
			break
		}
		select {
		case err := <-done:
			t.Fatal("early exit", err)
		case <-deadline:
			t.Fatal("startup timeout", err)
		case <-time.After(25 * time.Millisecond):
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown timeout")
	}
}
