package sqlstore

import (
	"context"
	"database/sql"

	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/migrations"
)

// CheckSchema reports whether the database answers and holds exactly the schema
// this build expects. It does not prove that further writes will succeed.
func CheckSchema(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return platform.Validation
	}
	var version int
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version),0) FROM schema_migrations`).Scan(&version); err != nil {
		return dbError(ctx, err)
	}
	if version != migrations.Latest {
		return platform.Unavailable
	}
	return nil
}
