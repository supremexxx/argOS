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

// Every type of the protocol is processed. Types with a nil processor only
// contribute to the aggregates.
var processors = map[string]processor{
	"crash.anr":            Crash,
	"crash.fatal":          Crash,
	"crash.hang":           Crash,
	"crash.native":         Crash,
	"crash.termination":    Crash,
	"custom.event":         nil,
	"error.exception":      Error,
	"error.handled":        Error,
	"flow.abandon":         nil,
	"flow.complete":        nil,
	"flow.start":           nil,
	"flow.step":            nil,
	"lifecycle.background": nil,
	"lifecycle.foreground": nil,
	"log.entry":            Log,
	"navigation.screen":    nil,
	"network.failure":      nil,
	"network.request":      nil,
	"performance.cpu":      nil,
	"performance.memory":   nil,
	"performance.render":   nil,
	"performance.startup":  nil,
	"sdk.diagnostic":       nil,
	"session.end":          nil,
	"session.heartbeat":    nil,
	"session.start":        nil,
	"trace.span":           Span,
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
		if process != nil {
			effect, _, err := process(ctx, lease)
			if err != nil {
				return err
			}
			if err = effect(ctx, tx); err != nil {
				return err
			}
		}
		return measure(ctx, tx, lease)
	}, false, nil
}
