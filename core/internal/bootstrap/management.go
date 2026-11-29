package bootstrap

import (
	"database/sql"
	"net/http"
	"strings"

	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/internal/transport"
)

// ManagementHandler mounts the management route with database-backed token
// authentication and per-resource authorization.
func ManagementHandler(db *sql.DB, engine string) (http.Handler, error) {
	return ManagementHandlerWithMFA(db, engine, nil)
}

// ManagementHandlerWithMFA enables TOTP verification when a 32-byte key is supplied.
func ManagementHandlerWithMFA(db *sql.DB, engine string, key []byte) (http.Handler, error) {
	access, err := sqlstore.NewManagementAccess(db)
	if err != nil {
		return nil, err
	}
	endpoint, err := SimilarityAPI(db, engine, access, access)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	jobStore, err := sqlstore.NewJobStore(db, engine)
	if err != nil {
		return nil, err
	}
	jobEndpoint := transport.JobsHandler{Auth: access, Jobs: jobStore}
	mux.HandleFunc("/api/v1/projects/", func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if len(parts) > 4 && parts[4] == "jobs" {
			jobEndpoint.ServeHTTP(w, r)
			return
		}
		endpoint.ServeHTTP(w, r)
	})
	if len(key) > 0 {
		mfa, err := sqlstore.NewMFA(db, key)
		if err != nil {
			return nil, err
		}
		mux.Handle("/api/v1/mfa/verify", transport.MFAHandler{Auth: access, Verifier: mfa})
	}
	return mux, nil
}
