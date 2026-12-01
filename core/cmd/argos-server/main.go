// argos-server runs the management API, the ingestion gateway, event processing
// and retention in one process.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	_ "github.com/lib/pq"
	_ "github.com/mattn/go-sqlite3"
	"github.com/supremexxx/argOS/core/internal/bootstrap"
	"github.com/supremexxx/argOS/core/internal/config"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/migrations"
)

func run(ctx context.Context, args []string, getenv func(string) string, output, diagnostics io.Writer) error {
	getenv, err := platform.ResolveSecrets(getenv)
	if err != nil {
		return errors.New("invalid secret setting")
	}
	settings, err := config.Load(args, getenv)
	if err != nil {
		return err
	}
	prepared, err := bootstrap.Prepare(settings, getenv)
	if err != nil {
		return err
	}
	if settings.Check {
		_, err = fmt.Fprintln(output, "configuration ok")
		return err
	}
	dsn := getenv("ARGOS_DATABASE_URL")
	if settings.Engine == "sqlite3" {
		path, err := filepath.Abs(settings.SQLitePath)
		if err != nil {
			return errors.New("invalid sqlite-path")
		}
		// A new database is readable by its owner only.
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE, 0o600)
		if err != nil {
			return errors.New("database file unavailable")
		}
		if err = file.Close(); err != nil {
			return errors.New("database file unavailable")
		}
		u := url.URL{Scheme: "file", Path: path}
		q := u.Query()
		q.Set("mode", "rw")
		q.Set("_foreign_keys", "on")
		q.Set("_journal_mode", "WAL")
		q.Set("_synchronous", "FULL")
		q.Set("_busy_timeout", "5000")
		u.RawQuery = q.Encode()
		dsn = u.String()
	}
	db, err := sql.Open(settings.Engine, dsn)
	if err != nil {
		return errors.New("database configuration invalid")
	}
	defer db.Close()
	if settings.Engine == "sqlite3" {
		db.SetMaxOpenConns(1)
	} else {
		db.SetMaxOpenConns(20)
	}
	if err = db.PingContext(ctx); err != nil {
		return errors.New("database unavailable")
	}
	if err = migrations.Apply(ctx, db, settings.Engine); err != nil {
		return errors.New("migration failed")
	}
	return bootstrap.Serve(ctx, db, prepared, diagnostics, func(addresses bootstrap.Addresses) {
		_ = json.NewEncoder(output).Encode(addresses)
	})
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
