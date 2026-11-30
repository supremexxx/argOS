package processing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/supremexxx/argOS/core/internal/grouping"
	"github.com/supremexxx/argOS/core/internal/jobs"
	"github.com/supremexxx/argOS/core/internal/platform"
)

// Crash groups filtered crash reports by a versioned, project-scoped signature.
func Crash(ctx context.Context, lease jobs.Lease) (func(context.Context, *sql.Tx) error, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	return func(ctx context.Context, tx *sql.Tx) error {
		var kind, body string
		var received int64
		err := tx.QueryRowContext(ctx, `SELECT e.event_type,p.body,e.received_at FROM events e JOIN event_payloads p ON e.project_id=p.project_id AND e.event_id=p.event_id WHERE e.project_id=$1 AND e.event_id=$2`, lease.Project, lease.JobID).Scan(&kind, &body, &received)
		if errors.Is(err, sql.ErrNoRows) {
			return platform.NotFound
		}
		if err != nil {
			return err
		}
		var event struct {
			Payload grouping.CrashPayload `json:"payload"`
		}
		if json.Unmarshal([]byte(body), &event) != nil {
			return platform.Validation
		}
		signature, err := grouping.CrashFingerprint(kind, lease.JobID, event.Payload)
		if err != nil {
			return err
		}
		return associate(ctx, tx, lease, "crash", signature, received)
	}, false, nil
}
