package bootstrap

import (
	"context"
	"crypto/rand"
	"database/sql"
	"net/http"

	"github.com/supremexxx/argOS/core/internal/authorization"
	"github.com/supremexxx/argOS/core/internal/contract"
	"github.com/supremexxx/argOS/core/internal/ingestion"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/privacy"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/internal/transport"
)

// IngestionOptions configures the collection gateway. KeyRate is the requests
// per second allowed to one key; zero disables both limits.
type IngestionOptions struct {
	Catalogs map[platform.Project]privacy.Catalog
	// Remote holds the body of the configuration route of each project.
	Remote  map[platform.Project][]byte
	Origins string
	KeyRate int
	Observe func(status string)
}

// IngestionHandler serves health probes and the native ingestion route.
func IngestionHandler(db *sql.DB, options IngestionOptions) (http.Handler, error) {
	if options.KeyRate < 0 || options.KeyRate > 100000 {
		return nil, platform.Validation
	}
	origins, err := transport.Origins(options.Origins)
	if err != nil {
		return nil, err
	}
	validator, err := contract.New()
	if err != nil {
		return nil, platform.Internal
	}
	// The ingestion store issues no cursor, but its constructor requires a key.
	unused := make([]byte, 32)
	if _, err = rand.Read(unused); err != nil {
		return nil, platform.Unavailable
	}
	store, err := sqlstore.New(db, platform.SystemClock{}, unused)
	if err != nil {
		return nil, err
	}
	keys, err := sqlstore.NewCollectionKeys(db)
	if err != nil {
		return nil, err
	}
	config := transport.IngestHandler{
		Keys: keys.Resolve, Format: validator, Origins: origins, Observe: options.Observe, Remote: options.Remote,
		Service: ingestion.Service{Access: authorization.CollectionAccess{}, Policy: privacy.Filtering{Catalogs: options.Catalogs, Check: validator.Event}, Work: store},
	}
	if options.KeyRate > 0 {
		config.PerKey = transport.NewLimiter(float64(options.KeyRate), 2*options.KeyRate)
		config.Rejected = transport.NewLimiter(1, 30)
	}
	endpoint, err := transport.NewIngestHandler(config)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	health := transport.NewHealthHandler(func(ctx context.Context) error { return sqlstore.CheckSchema(ctx, db) })
	mux.Handle("/health/", health)
	mux.Handle("/", endpoint)
	return mux, nil
}
