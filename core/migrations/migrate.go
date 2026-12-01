// Package migrations installs the versioned argOS schema on a dedicated database.
package migrations

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"errors"
	"fmt"
)

// Latest is the schema version installed by Apply.
const Latest = 21

//go:embed sqlite/*.sql postgres/*.sql
var scripts embed.FS

// Apply is transactional and repeatable. SQLite connections must use
// _foreign_keys=on in their DSN so the same guarantee holds across the pool.
func Apply(ctx context.Context, db *sql.DB, engine string) error {
	dialect := engine
	if engine == "sqlite3" {
		dialect = "sqlite"
	} else if engine != "postgres" {
		return errors.New("unsupported migration engine")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if dialect == "sqlite" {
		var enabled int
		if err = tx.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&enabled); err != nil {
			return err
		}
		if enabled != 1 {
			return errors.New("SQLite foreign keys must be enabled")
		}
	} else {
		if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(18422007)"); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY, checksum TEXT NOT NULL)"); err != nil {
		return err
	}
	for version, name := range []string{"001_foundation.sql", "002_job_attempts.sql", "003_log_retention.sql", "004_log_trace.sql", "005_span_sources.sql", "006_log_span.sql", "007_error_similarity.sql", "008_token_permissions.sql", "009_job_priority.sql", "010_job_diagnostic.sql", "011_mfa.sql", "012_job_permissions.sql", "013_management_sessions.sql", "014_passwords.sql", "015_collection_scope.sql", "016_management_permissions.sql", "017_grant_history.sql", "018_account_recovery.sql", "019_aggregate_bounds.sql", "020_shared_limits.sql", "021_password_failures.sql"} {
		body, err := scripts.ReadFile(dialect + "/" + name)
		if err != nil {
			return err
		}
		digest := fmt.Sprintf("%x", sha256.Sum256(body))
		var previous string
		err = tx.QueryRowContext(ctx, "SELECT checksum FROM schema_migrations WHERE version=$1", version+1).Scan(&previous)
		if err == nil {
			if previous != digest {
				return errors.New("migration checksum mismatch")
			}
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if _, err = tx.ExecContext(ctx, string(body)); err != nil {
			return fmt.Errorf("apply migration %d: %w", version+1, err)
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO schema_migrations(version,checksum) VALUES($1,$2)", version+1, digest); err != nil {
			return err
		}
	}
	var highest int
	if err = tx.QueryRowContext(ctx, "SELECT MAX(version) FROM schema_migrations").Scan(&highest); err != nil {
		return err
	}
	if highest != Latest {
		return errors.New("unknown migration version")
	}
	return tx.Commit()
}
