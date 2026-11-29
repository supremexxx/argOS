package bootstrap

import (
	"database/sql"
	"net/http"

	"github.com/supremexxx/argOS/core/internal/authorization"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/internal/transport"
)

// SimilarityAPI assembles an endpoint only when management identity and
// authorization adapters are explicitly supplied by the application.
func SimilarityAPI(db *sql.DB, engine string, auth transport.Authenticator, access authorization.Authorizer) (http.Handler, error) {
	if auth == nil || access == nil {
		return nil, platform.Validation
	}
	search, err := sqlstore.NewSimilaritySearch(db, engine)
	if err != nil {
		return nil, err
	}
	return transport.SimilarityHandler{Auth: auth, Access: access, Search: search}, nil
}
