package bootstrap

import (
	"database/sql"
	"net/http"

	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
)

// ManagementHandler mounts the management route with database-backed token
// authentication and per-resource authorization.
func ManagementHandler(db *sql.DB, engine string) (http.Handler, error) {
	access, err := sqlstore.NewManagementAccess(db)
	if err != nil {
		return nil, err
	}
	endpoint, err := SimilarityAPI(db, engine, access, access)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.Handle("/api/v1/projects/", endpoint)
	return mux, nil
}
