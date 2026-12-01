// argos-token initializes and administers an instance through local database access.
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
	"sort"
	"strings"
	"time"

	_ "github.com/lib/pq"
	_ "github.com/mattn/go-sqlite3"
	"github.com/supremexxx/argOS/core/internal/authorization"
	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/migrations"
)

var uuid = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// required lists, per operation, the flags that must be present and well formed.
var required = map[string][]string{
	"init":                {"organization-name", "project-slug", "environment-name", "login"},
	"organization-create": {"organization-name", "project-slug", "environment-name", "login"},
	"token-rotate":        {"project", "token-id"},
	"collection-rotate":   {"project", "token-id"},
	"mfa-rekey":           {},
	"mfa-recovery-codes":  {"organization", "user"},
	"bootstrap-token":     {},
	"passkey-list":        {"organization", "user"},
	"passkey-revoke":      {"organization", "user", "token-id"},
	"audit-list":          {"organization"},
	"project-export":      {"project"},
	"event-delete":        {"project", "event"},
	"project-purge":       {"project", "confirm"},
	"project-create":      {"organization", "user", "project-slug", "environment-name"},
	"project-list":        {"organization"},
	"environment-create":  {"project", "environment-name"},
	"environment-list":    {"project"},
	"member-assign":       {"project", "login", "role"},
	"member-remove":       {"project", "login"},
	"member-list":         {"project"},
	"create":              {"project", "user"},
	"list":                {"project", "user"},
	"revoke":              {"project", "token-id"},
	"mfa-enroll":          {"organization", "user"},
	"mfa-reset":           {"organization", "user"},
	"password-set":        {"user"},
	"collection-create":   {"project", "environment"},
	"collection-list":     {"project"},
	"collection-revoke":   {"project", "token-id"},
}

func usage() error {
	operations := make([]string, 0, len(required))
	for operation := range required {
		operations = append(operations, operation)
	}
	sort.Strings(operations)
	return errors.New("expected one of " + strings.Join(operations, ", "))
}

func validFlag(name, value string) bool {
	switch name {
	case "organization-name", "project-slug", "environment-name", "role", "confirm":
		return sqlstore.ValidLabel(value)
	case "login":
		return sqlstore.ValidLogin(value)
	default:
		return uuid.MatchString(value)
	}
}

func run(ctx context.Context, args []string, getenv func(string) string, output io.Writer, input io.Reader, uid int) error {
	getenv, err := platform.ResolveSecrets(getenv)
	if err != nil {
		return errors.New("invalid secret setting")
	}
	if len(args) == 0 {
		return usage()
	}
	operation := args[0]
	if _, ok := required[operation]; !ok {
		return usage()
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
	orgName := flags.String("organization-name", "", "name of the first organization")
	slug := flags.String("project-slug", "", "slug of the new project")
	environmentName := flags.String("environment-name", "", "name of the new environment")
	login := flags.String("login", "", "lowercase login of a member")
	role := flags.String("role", "", "viewer, developer, project_admin or organization_owner")
	event := flags.String("event", "", "event ID")
	confirm := flags.String("confirm", "", "project slug, to confirm erasing its data")
	lifetime := flags.Duration("lifetime", time.Hour, "validity of a bootstrap token, from 1m to 24h")
	overlap := flags.Duration("overlap", 24*time.Hour, "how long a rotated credential keeps working, up to 720h")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected argument")
	}
	for _, name := range required[operation] {
		if !validFlag(name, flags.Lookup(name).Value.String()) {
			return fmt.Errorf("%s requires a valid -%s", operation, strings.Join(required[operation], ", -"))
		}
	}
	spec := sqlstore.InstanceSpec{Organization: *orgName, Project: *slug, Environment: *environmentName, Owner: *login}
	var expires time.Time
	switch operation {
	case "create", "collection-create", "token-rotate", "collection-rotate":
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
		if operation == "init" || operation == "bootstrap-token" {
			// Only initialization may create the database, readable by its owner.
			file, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE, 0o600)
			if err != nil {
				return errors.New("database file unavailable")
			}
			if err = file.Close(); err != nil {
				return errors.New("database file unavailable")
			}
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
	case "bootstrap-token":
		provisioner, err := sqlstore.NewProvisioner(db, *engine)
		if err != nil {
			return err
		}
		secret, until, err := provisioner.CreateBootstrapToken(ctx, *lifetime)
		if err != nil {
			return fmt.Errorf("%s failed: %s", operation, platform.Public(err))
		}
		return json.NewEncoder(output).Encode(map[string]any{"bootstrap_token": secret, "expires_at": until})
	case "mfa-recovery-codes":
		key, err := base64.RawStdEncoding.Strict().DecodeString(getenv("ARGOS_MFA_KEY"))
		if err != nil || len(key) != 32 {
			return errors.New("invalid ARGOS_MFA_KEY")
		}
		service, err := sqlstore.NewMFA(db, key)
		if err != nil {
			return err
		}
		codes, err := service.RecoveryCodes(ctx, *org, *user, actor)
		if err != nil {
			return fmt.Errorf("%s failed: %s", operation, platform.Public(err))
		}
		return json.NewEncoder(output).Encode(map[string]any{"organization_id": *org, "user_id": *user, "recovery_codes": codes})
	case "passkey-list", "passkey-revoke":
		passkeys, err := sqlstore.NewPasskeyAdmin(db)
		if err != nil {
			return err
		}
		var result any
		if operation == "passkey-list" {
			result, err = passkeys.List(ctx, *org, *user)
		} else {
			err = passkeys.Revoke(ctx, *org, *user, *tokenID, actor)
			result = map[string]string{"passkey_id": *tokenID, "status": "revoked"}
		}
		if err != nil {
			return fmt.Errorf("%s failed: %s", operation, platform.Public(err))
		}
		return json.NewEncoder(output).Encode(result)
	case "organization-create":
		provisioner, err := sqlstore.NewProvisioner(db, *engine)
		if err != nil {
			return err
		}
		created, err := provisioner.AddOrganization(ctx, spec, actor)
		if err != nil {
			return fmt.Errorf("%s failed: %s", operation, platform.Public(err))
		}
		return json.NewEncoder(output).Encode(created)
	case "token-rotate", "collection-rotate":
		kind := "token"
		if operation == "collection-rotate" {
			kind = "ingestion"
		}
		rotated, err := admin.Rotate(ctx, platform.Project(*project), *tokenID, kind, actor, expires, *overlap)
		if err != nil {
			return fmt.Errorf("%s failed: %s", operation, platform.Public(err))
		}
		if err = json.NewEncoder(output).Encode(rotated); err != nil {
			return errors.New("credential rotated but output failed; revoke the new credential")
		}
		return nil
	case "mfa-rekey":
		var services [2]*sqlstore.MFA
		for i, name := range []string{"ARGOS_MFA_KEY", "ARGOS_MFA_KEY_NEW"} {
			key, err := base64.RawStdEncoding.Strict().DecodeString(getenv(name))
			if err != nil || len(key) != 32 {
				return fmt.Errorf("invalid %s", name)
			}
			if services[i], err = sqlstore.NewMFA(db, key); err != nil {
				return err
			}
		}
		changed, err := services[0].Rekey(ctx, services[1], actor)
		if err != nil {
			return fmt.Errorf("%s failed: %s", operation, platform.Public(err))
		}
		return json.NewEncoder(output).Encode(map[string]int{"factors": changed})
	case "audit-list", "project-export", "event-delete", "project-purge":
		data, err := sqlstore.NewDataAdmin(db, *engine)
		if err != nil {
			return err
		}
		switch operation {
		case "audit-list":
			var entries []sqlstore.AuditEntry
			if entries, err = data.Audit(ctx, *org, 1000); err == nil {
				err = json.NewEncoder(output).Encode(entries)
			}
		case "project-export":
			_, err = data.Export(ctx, platform.Project(*project), actor, func(body string) error {
				_, err := fmt.Fprintln(output, body)
				return err
			})
		case "event-delete":
			if err = data.DeleteEvent(ctx, platform.Project(*project), *event, actor); err == nil {
				err = json.NewEncoder(output).Encode(map[string]string{"event_id": *event, "status": "deleted"})
			}
		default:
			if err = data.PurgeProject(ctx, platform.Project(*project), *confirm, actor); err == nil {
				err = json.NewEncoder(output).Encode(map[string]string{"project_id": *project, "status": "purged"})
			}
		}
		if err != nil {
			return fmt.Errorf("%s failed: %s", operation, platform.Public(err))
		}
		return nil
	case "init":
		provisioner, err := sqlstore.NewProvisioner(db, *engine)
		if err != nil {
			return err
		}
		instance, err := provisioner.Initialize(ctx, spec, actor)
		if err != nil {
			return fmt.Errorf("initialization failed: %s", platform.Public(err))
		}
		if err = json.NewEncoder(output).Encode(instance); err != nil {
			return errors.New("instance initialized but output failed; read its identifiers from the database")
		}
		return nil
	case "project-create", "project-list", "environment-create", "environment-list":
		tenancy, err := sqlstore.NewTenancy(db)
		if err != nil {
			return err
		}
		var result any
		switch operation {
		case "project-create":
			result, err = tenancy.CreateProject(ctx, *org, *user, *slug, *environmentName, actor)
		case "project-list":
			result, err = tenancy.ListProjects(ctx, *org, 1000)
		case "environment-create":
			result, err = tenancy.CreateEnvironment(ctx, platform.Project(*project), *environmentName, actor)
		default:
			result, err = tenancy.ListEnvironments(ctx, platform.Project(*project), 1000)
		}
		if err != nil {
			return fmt.Errorf("%s failed: %s", operation, platform.Public(err))
		}
		if err = json.NewEncoder(output).Encode(result); err != nil {
			return errors.New("output failed after the operation; list the resources to check it")
		}
		return nil
	case "member-assign", "member-remove", "member-list":
		members, err := sqlstore.NewMembers(db)
		if err != nil {
			return err
		}
		var result any
		switch operation {
		case "member-assign":
			result, err = members.Assign(ctx, platform.Project(*project), *login, authorization.Role(*role), actor)
		case "member-remove":
			err = members.Remove(ctx, platform.Project(*project), *login, actor)
			result = map[string]string{"login": *login, "status": "removed"}
		default:
			result, err = members.List(ctx, platform.Project(*project), 1000)
		}
		if err != nil {
			return fmt.Errorf("%s failed: %s", operation, platform.Public(err))
		}
		if err = json.NewEncoder(output).Encode(result); err != nil {
			return errors.New("output failed after the operation; list the members to check it")
		}
		return nil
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
