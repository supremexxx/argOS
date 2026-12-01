// argos-management serves the authenticated management API over TLS.
package main

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	_ "github.com/lib/pq"
	_ "github.com/mattn/go-sqlite3"
	"github.com/supremexxx/argOS/core/internal/bootstrap"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/internal/transport"
	"github.com/supremexxx/argOS/core/migrations"
)

func run(ctx context.Context, args []string, getenv func(string) string) error {
	getenv, secretError := platform.ResolveSecrets(getenv)
	if secretError != nil {
		return errors.New("invalid secret setting")
	}
	flags := flag.NewFlagSet("argos-management", flag.ContinueOnError)
	engine := flags.String("engine", "", "sqlite3 or postgres")
	sqlitePath := flags.String("sqlite-path", "", "SQLite database path")
	address := flags.String("listen", "127.0.0.1:8443", "management listen address")
	cert := flags.String("tls-cert", "", "TLS certificate path")
	key := flags.String("tls-key", "", "TLS private key path")
	dashboard := flags.String("dashboard", "", "directory of a built dashboard to serve")
	requestRate := flags.Int("requests-per-second", 20, "API requests per second for one address, 0 to disable")
	signinRate := flags.Int("signins-per-minute", 10, "sign-in and MFA attempts per minute for one address, 0 to disable")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *cert == "" || *key == "" {
		return errors.New("TLS certificate and key are required")
	}
	if _, err := tls.LoadX509KeyPair(*cert, *key); err != nil {
		return errors.New("invalid TLS certificate or key")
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
	if err = db.PingContext(ctx); err != nil {
		return fmt.Errorf("database unavailable: %s", platform.Public(err))
	}
	if err = migrations.Apply(ctx, db, *engine); err != nil {
		return fmt.Errorf("migration failed: %s", platform.Public(err))
	}
	var mfaKey []byte
	if encoded := getenv("ARGOS_MFA_KEY"); encoded != "" {
		mfaKey, err = base64.RawStdEncoding.Strict().DecodeString(encoded)
		if err != nil || len(mfaKey) != 32 {
			return errors.New("invalid ARGOS_MFA_KEY")
		}
	}
	var cursorKey []byte
	if encoded := getenv("ARGOS_CURSOR_KEY"); encoded != "" {
		cursorKey, err = base64.RawStdEncoding.Strict().DecodeString(encoded)
		if err != nil || len(cursorKey) != 32 {
			return errors.New("invalid ARGOS_CURSOR_KEY")
		}
	}
	var previousKeys [][]byte
	if encoded := getenv("ARGOS_CURSOR_KEY_PREVIOUS"); encoded != "" {
		previous, err := base64.RawStdEncoding.Strict().DecodeString(encoded)
		if err != nil || len(previous) != 32 || cursorKey == nil {
			return errors.New("invalid ARGOS_CURSOR_KEY_PREVIOUS, or ARGOS_CURSOR_KEY is missing")
		}
		previousKeys = [][]byte{previous}
	}
	handler, err := bootstrap.ManagementHandlerWithCursorKey(db, *engine, mfaKey, getenv("ARGOS_MANAGEMENT_ORIGIN"), cursorKey, previousKeys...)
	if err != nil {
		return err
	}
	if *dashboard != "" {
		if handler, err = transport.NewDashboard(os.DirFS(*dashboard), handler); err != nil {
			return errors.New("dashboard directory must hold a built index.html")
		}
	}
	var requests, credentials *transport.Limiter
	if *requestRate < 0 || *signinRate < 0 {
		return errors.New("request limits cannot be negative")
	}
	if *requestRate > 0 {
		requests = transport.NewLimiter(float64(*requestRate), 5**requestRate)
	}
	if *signinRate > 0 {
		credentials = transport.NewLimiter(float64(*signinRate)/60, *signinRate)
	}
	var shared []transport.Allower
	if *signinRate > 0 {
		limiter, err := sqlstore.NewSharedLimiter(db, *signinRate)
		if err != nil {
			return err
		}
		shared = []transport.Allower{limiter}
	}
	handler = transport.RateLimit(handler, requests, credentials, shared...)
	listener, err := net.Listen("tcp", *address)
	if err != nil {
		return errors.New("management listener unavailable")
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384, TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12}}
	done := make(chan error, 1)
	go func() { done <- server.ServeTLS(listener, *cert, *key) }()
	select {
	case err = <-done:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return errors.New("management server failed")
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err = server.Shutdown(shutdown); err != nil {
			server.Close()
			<-done
			return errors.New("management shutdown failed")
		}
		err = <-done
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return errors.New("management server failed")
		}
		return nil
	}
}
func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Getenv); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
