// Package bootstrap assembles and runs the SQL worker runtime.
package bootstrap

import (
	"context"
	"database/sql"
	"time"

	"github.com/supremexxx/argOS/core/internal/jobs"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/internal/storage/worker"
	"github.com/supremexxx/argOS/core/migrations"
)

// Config identifies a single scoped worker. Database ownership remains with the caller.
type Config struct {
	Database                                   *sql.DB
	Engine                                     string
	Project                                    platform.Project
	Kind, Owner                                string
	EventTypes                                 []string
	LeaseDuration, RenewInterval, PollInterval time.Duration
	Retry                                      jobs.RetryPolicy
	RecoveryLimit                              int
	Random                                     func(int64) (int64, error)
	Handler                                    worker.Handler
}

// Run validates the configuration, verifies database connectivity and installs
// migrations before starting the worker. It returns worker and startup failures.
// Cancellation stops the worker and does not close the caller-owned database.
func Run(ctx context.Context, cfg Config) error {
	store, err := sqlstore.NewJobStore(cfg.Database, cfg.Engine)
	if err != nil {
		return err
	}
	if len(cfg.EventTypes) > 0 {
		store, err = sqlstore.NewEventJobStore(cfg.Database, cfg.Engine, cfg.EventTypes...)
		if err != nil {
			return err
		}
	}
	w := worker.Worker{Store: store, Project: cfg.Project, Kind: cfg.Kind, Owner: cfg.Owner, LeaseDuration: cfg.LeaseDuration, RenewInterval: cfg.RenewInterval, PollInterval: cfg.PollInterval, Policy: cfg.Retry, RecoveryLimit: cfg.RecoveryLimit, Random: cfg.Random, Handle: cfg.Handler}
	if err = w.Validate(); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = cfg.Database.PingContext(ctx); err != nil {
		return err
	}
	if err = migrations.Apply(ctx, cfg.Database, cfg.Engine); err != nil {
		return err
	}
	return w.Run(ctx)
}
