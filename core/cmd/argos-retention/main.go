// argos-retention removes the expired raw telemetry of one project.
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
	"regexp"
	"syscall"
	"time"

	_ "github.com/lib/pq"
	_ "github.com/mattn/go-sqlite3"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/migrations"
)

var uuid = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func run(ctx context.Context, args []string, getenv func(string) string, output io.Writer, uid int) error {
	getenv, secretError := platform.ResolveSecrets(getenv)
	if secretError != nil {
		return errors.New("invalid secret setting")
	}
	flags := flag.NewFlagSet("argos-retention", flag.ContinueOnError)
	engine := flags.String("engine", "", "sqlite3 or postgres")
	path := flags.String("sqlite-path", "", "existing SQLite database")
	project := flags.String("project", "", "project UUID")
	errorDays := flags.Int("error-days", int(sqlstore.DefaultRetention.Errors/(24*time.Hour)), "days to keep error and crash events")
	telemetryDays := flags.Int("telemetry-days", int(sqlstore.DefaultRetention.Telemetry/(24*time.Hour)), "days to keep log, network and trace events")
	eventDays := flags.Int("event-days", int(sqlstore.DefaultRetention.Events/(24*time.Hour)), "days to keep other events")
	batch := flags.Int("batch", 500, "rows removed per transaction, up to 1000")
	interval := flags.Duration("interval", time.Hour, "delay between passes, at least one minute")
	once := flags.Bool("once", false, "run a single pass and exit")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || !uuid.MatchString(*project) || *batch < 1 || *batch > 1000 || *interval < time.Minute {
		return errors.New("a lowercase project UUID, a batch of 1 to 1000 and an interval of at least one minute are required")
	}
	for _, days := range []int{*errorDays, *telemetryDays, *eventDays} {
		if days < 1 || days > 3650 {
			return errors.New("retention must be between 1 and 3650 days")
		}
	}
	policy := sqlstore.RetentionPolicy{Errors: time.Duration(*errorDays) * 24 * time.Hour, Telemetry: time.Duration(*telemetryDays) * 24 * time.Hour, Events: time.Duration(*eventDays) * 24 * time.Hour}
	var dsn string
	switch *engine {
	case "sqlite3":
		if *path == "" || *path == ":memory:" {
			return errors.New("existing SQLite path required")
		}
		p, err := filepath.Abs(*path)
		if err != nil {
			return err
		}
		u := url.URL{Scheme: "file", Path: p}
		q := u.Query()
		q.Set("mode", "rw")
		q.Set("_foreign_keys", "on")
		q.Set("_journal_mode", "WAL")
		q.Set("_synchronous", "FULL")
		q.Set("_busy_timeout", "5000")
		u.RawQuery = q.Encode()
		dsn = u.String()
	case "postgres":
		dsn = getenv("ARGOS_DATABASE_URL")
		if dsn == "" || *path != "" {
			return errors.New("ARGOS_DATABASE_URL required")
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
	if err = db.PingContext(ctx); err != nil {
		return errors.New("database unavailable")
	}
	if err = migrations.Apply(ctx, db, *engine); err != nil {
		return errors.New("migration failed")
	}
	retention, err := sqlstore.NewRetention(db, platform.SystemClock{})
	if err != nil {
		return err
	}
	actor := fmt.Sprintf("local-uid:%d", uid)
	for {
		// One pass drains the backlog in short transactions.
		var total sqlstore.Purged
		for {
			purged, err := retention.Purge(ctx, platform.Project(*project), actor, policy, *batch)
			if ctx.Err() != nil {
				return nil
			}
			if err != nil {
				return fmt.Errorf("retention failed: %s", platform.Public(err))
			}
			if purged == (sqlstore.Purged{}) {
				break
			}
			total.Events += purged.Events
			total.Jobs += purged.Jobs
			total.Receipts += purged.Receipts
			total.Samples += purged.Samples
			total.Windows += purged.Windows
		}
		if err = json.NewEncoder(output).Encode(total); err != nil {
			return errors.New("retention output failed")
		}
		if *once {
			return nil
		}
		timer := time.NewTimer(*interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Getuid()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
