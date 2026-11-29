// argos-token administers management tokens through local database access.
package main

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	_ "github.com/lib/pq"
	_ "github.com/mattn/go-sqlite3"
	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/migrations"
)

var uuid = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func run(ctx context.Context, args []string, getenv func(string) string, output io.Writer, input io.Reader, uid int) error {
	if len(args) == 0 {
		return errors.New("expected create, list, revoke, collection-create, collection-list, collection-revoke, mfa-enroll, mfa-reset or password-set")
	}
	operation := args[0]
	if operation != "create" && operation != "list" && operation != "revoke" && operation != "mfa-enroll" && operation != "mfa-reset" && operation != "password-set" && operation != "collection-create" && operation != "collection-list" && operation != "collection-revoke" {
		return errors.New("expected create, list, revoke, collection-create, collection-list, collection-revoke, mfa-enroll, mfa-reset or password-set")
	}
	flags := flag.NewFlagSet("argos-token "+operation, flag.ContinueOnError)
	engine := flags.String("engine", "", "sqlite3 or postgres")
	path := flags.String("sqlite-path", "", "existing SQLite database")
	project := flags.String("project", "", "project UUID")
	org := flags.String("organization", "", "organization UUID")
	environment := flags.String("environment", "", "environment UUID")
	user := flags.String("user", "", "member UUID")
	tokenID := flags.String("token-id", "", "token UUID")
	expiry := flags.String("expires", "", "expiry as RFC3339 timestamp")
	scopes := flags.String("permissions", "", "comma-separated permissions")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 || (operation != "mfa-enroll" && operation != "mfa-reset" && operation != "password-set" && !uuid.MatchString(*project)) || ((operation == "mfa-enroll" || operation == "mfa-reset") && !uuid.MatchString(*org)) || (operation != "revoke" && operation != "collection-create" && operation != "collection-list" && operation != "collection-revoke" && !uuid.MatchString(*user)) || ((operation == "revoke" || operation == "collection-revoke") && !uuid.MatchString(*tokenID)) || (operation == "collection-create" && !uuid.MatchString(*environment)) {
		return errors.New("valid project and member or token UUID required")
	}
	var expires time.Time
	var err error
	if operation == "create" || operation == "collection-create" {
		expires, err = time.Parse(time.RFC3339, *expiry)
		if err != nil {
			return errors.New("valid expiry required")
		}
	}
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
	admin, err := sqlstore.NewTokenAdmin(db)
	if err != nil {
		return err
	}
	actor := fmt.Sprintf("local-uid:%d", uid)
	switch operation {
	case "collection-create":
		keys, err := sqlstore.NewCollectionKeys(db)
		if err != nil {
			return err
		}
		created, err := keys.Create(ctx, platform.Project(*project), *environment, actor, expires)
		if err != nil {
			return fmt.Errorf("collection key creation failed: %s", platform.Public(err))
		}
		if err = json.NewEncoder(output).Encode(created); err != nil {
			return errors.New("collection key created but output failed; revoke it using its metadata")
		}
		return nil
	case "collection-list":
		keys, err := sqlstore.NewCollectionKeys(db)
		if err != nil {
			return err
		}
		list, err := keys.List(ctx, platform.Project(*project), 1000)
		if err != nil {
			return fmt.Errorf("collection key list failed: %s", platform.Public(err))
		}
		return json.NewEncoder(output).Encode(list)
	case "collection-revoke":
		keys, err := sqlstore.NewCollectionKeys(db)
		if err != nil {
			return err
		}
		if err = keys.Revoke(ctx, platform.Project(*project), *tokenID, actor); err != nil {
			return fmt.Errorf("collection key revocation failed: %s", platform.Public(err))
		}
		return json.NewEncoder(output).Encode(map[string]string{"id": *tokenID, "status": "revoked"})
	case "password-set":
		if input == nil {
			return errors.New("password input required")
		}
		data, err := io.ReadAll(io.LimitReader(input, 1027))
		if err != nil || len(data) > 1026 {
			return errors.New("invalid password input")
		}
		password := strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
		hasher, err := identity.NewPasswordHasher(2)
		if err != nil {
			return err
		}
		service, err := sqlstore.NewPasswords(db, hasher)
		if err != nil {
			return err
		}
		if err = service.Set(ctx, *user, actor, password); err != nil {
			return fmt.Errorf("password update failed: %s", platform.Public(err))
		}
		return json.NewEncoder(output).Encode(map[string]string{"user_id": *user, "status": "updated"})
	case "mfa-reset":
		key, err := base64.RawStdEncoding.Strict().DecodeString(getenv("ARGOS_MFA_KEY"))
		if err != nil || len(key) != 32 {
			return errors.New("invalid ARGOS_MFA_KEY")
		}
		service, err := sqlstore.NewMFA(db, key)
		if err != nil {
			return err
		}
		if err = service.Reset(ctx, *org, *user, actor); err != nil {
			return fmt.Errorf("MFA reset failed: %s", platform.Public(err))
		}
		return json.NewEncoder(output).Encode(map[string]string{"organization_id": *org, "user_id": *user, "status": "reset"})
	case "mfa-enroll":
		key, err := base64.RawStdEncoding.Strict().DecodeString(getenv("ARGOS_MFA_KEY"))
		if err != nil || len(key) != 32 {
			return errors.New("invalid ARGOS_MFA_KEY")
		}
		service, err := sqlstore.NewMFA(db, key)
		if err != nil {
			return err
		}
		secret, err := service.Enroll(ctx, *org, *user, actor)
		if err != nil {
			return fmt.Errorf("MFA enrollment failed: %s", platform.Public(err))
		}
		if err = json.NewEncoder(output).Encode(map[string]string{"organization_id": *org, "user_id": *user, "totp_secret": secret}); err != nil {
			return errors.New("MFA enrolled but output failed; local recovery is required")
		}
		return nil
	case "create":
		token, err := admin.Create(ctx, platform.Project(*project), *user, actor, expires, strings.Split(*scopes, ","))
		if err != nil {
			return fmt.Errorf("token creation failed: %s", platform.Public(err))
		}
		if err = json.NewEncoder(output).Encode(token); err != nil {
			return errors.New("token created but output failed; revoke it using its metadata")
		}
		return nil
	case "list":
		list, err := admin.List(ctx, platform.Project(*project), *user, 1000)
		if err != nil {
			return fmt.Errorf("token list failed: %s", platform.Public(err))
		}
		return json.NewEncoder(output).Encode(list)
	default:
		if err = admin.Revoke(ctx, platform.Project(*project), *tokenID, actor); err != nil {
			return fmt.Errorf("token revocation failed: %s", platform.Public(err))
		}
		return json.NewEncoder(output).Encode(map[string]string{"id": *tokenID, "status": "revoked"})
	}
}
func main() {
	if err := run(context.Background(), os.Args[1:], os.Getenv, os.Stdout, os.Stdin, os.Getuid()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
