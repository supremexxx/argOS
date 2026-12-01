// argos-worker processes the queued events of one configured project.
package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	_ "github.com/lib/pq"
	_ "github.com/mattn/go-sqlite3"
	"github.com/supremexxx/argOS/core/internal/bootstrap"
	"github.com/supremexxx/argOS/core/internal/jobs"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/storage/processing"
)

func run(ctx context.Context, args []string, getenv func(string) string) error {
	getenv, secretError := platform.ResolveSecrets(getenv)
	if secretError != nil {
		return errors.New("invalid secret setting")
	}
	flags := flag.NewFlagSet("argos-worker", flag.ContinueOnError)
	engine := flags.String("engine", "", "sqlite3 or postgres")
	sqlitePath := flags.String("sqlite-path", "", "SQLite database path")
	project := flags.String("project", "", "project UUID")
	eventType := flags.String("event-type", "log.entry", "all, or a comma-separated list of "+strings.Join(processing.Types(), ", "))
	owner := flags.String("owner", "", "unique worker owner")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`).MatchString(*project) || *owner == "" || len(*owner) > 256 {
		return errors.New("engine, a lowercase project UUID and an owner of at most 256 bytes are required")
	}
	eventTypes := processing.Types()
	if *eventType != "all" {
		eventTypes = strings.Split(*eventType, ",")
		seen := map[string]bool{}
		for _, name := range eventTypes {
			if !processing.Supported(name) || seen[name] {
				return errors.New("unsupported or repeated event type")
			}
			seen[name] = true
		}
	}
	var dsn string
	switch *engine {
	case "sqlite3":
		if *sqlitePath == "" || *sqlitePath == ":memory:" {
			return errors.New("a persistent SQLite path is required")
		}
		path, err := filepath.Abs(*sqlitePath)
		if err != nil {
			return err
		}
		u := url.URL{Scheme: "file", Path: path}
		q := u.Query()
		q.Set("_foreign_keys", "on")
		q.Set("_journal_mode", "WAL")
		q.Set("_synchronous", "FULL")
		q.Set("_busy_timeout", "5000")
		u.RawQuery = q.Encode()
		dsn = u.String()
	case "postgres":
		dsn = getenv("ARGOS_DATABASE_URL")
		if dsn == "" || *sqlitePath != "" {
			return errors.New("ARGOS_DATABASE_URL is required for PostgreSQL")
		}
	default:
		return errors.New("engine must be sqlite3 or postgres")
	}
	db, err := sql.Open(*engine, dsn)
	if err != nil {
		return errors.New("database configuration invalid")
	}
	defer db.Close()
	if *engine == "sqlite3" {
		db.SetMaxOpenConns(1)
	}
	cfg := bootstrap.Config{Database: db, Engine: *engine, Project: platform.Project(*project), Kind: "process_event", EventTypes: eventTypes, Owner: *owner, LeaseDuration: 60 * time.Second, RenewInterval: 15 * time.Second, PollInterval: time.Second, Retry: jobs.DefaultRetryPolicy, RecoveryLimit: 100, Random: jobs.RandomJitter, Handler: processing.Event}
	if err = bootstrap.Run(ctx, cfg); err != nil {
		return fmt.Errorf("worker stopped: %s", platform.Public(err))
	}
	return nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Getenv); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
