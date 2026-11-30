package processing

import (
	"context"
	"database/sql"
	"errors"
	"sort"

	"github.com/supremexxx/argOS/core/internal/jobs"
	"github.com/supremexxx/argOS/core/internal/platform"
)

type processor = func(context.Context, jobs.Lease) (func(context.Context, *sql.Tx) error, bool, error)

var processors = map[string]processor{
	"crash.anr":         Crash,
	"crash.fatal":       Crash,
	"crash.hang":        Crash,
	"crash.native":      Crash,
	"crash.termination": Crash,
	"error.exception":   Error,
	"error.handled":     Error,
	"log.entry":         Log,
	"trace.span":        Span,
}

// Types lists the event types that have a processor, in a stable order.
func Types() []string {
	types := make([]string, 0, len(processors))
	for eventType := range processors {
		types = append(types, eventType)
	}
	sort.Strings(types)
	return types
}

// Supported reports whether an event type has a processor.
func Supported(eventType string) bool {
	_, ok := processors[eventType]
	return ok
}

// Event processes a job with the processor of its stored event type.
func Event(ctx context.Context, lease jobs.Lease) (func(context.Context, *sql.Tx) error, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	return func(ctx context.Context, tx *sql.Tx) error {
		var eventType string
		err := tx.QueryRowContext(ctx, `SELECT event_type FROM events WHERE project_id=$1 AND event_id=$2`, lease.Project, lease.JobID).Scan(&eventType)
		if errors.Is(err, sql.ErrNoRows) {
			return platform.NotFound
		}
		if err != nil {
			return err
		}
		process, ok := processors[eventType]
		if !ok {
			return platform.Validation
		}
		effect, _, err := process(ctx, lease)
		if err != nil {
			return err
		}
		return effect(ctx, tx)
	}, false, nil
}
