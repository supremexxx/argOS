package processing

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/supremexxx/argOS/core/internal/jobs"
	"github.com/supremexxx/argOS/core/internal/normalize"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
)

// A reported event time outside this range of the receipt is not trusted for
// aggregation.
const (
	maxLate  = 7 * 24 * time.Hour
	maxEarly = time.Hour
)

// measure adds the normalized measurements of the leased event to the minute,
// hour and day aggregates, then marks the event processed.
func measure(ctx context.Context, tx *sql.Tx, lease jobs.Lease) error {
	var body string
	var occurred, received int64
	if err := tx.QueryRowContext(ctx, `SELECT p.body,e.occurred_at,e.received_at FROM events e JOIN event_payloads p ON e.project_id=p.project_id AND e.event_id=p.event_id WHERE e.project_id=$1 AND e.event_id=$2`, lease.Project, lease.JobID).Scan(&body, &occurred, &received); err != nil {
		return err
	}
	if occurred < received-maxLate.Microseconds() || occurred > received+maxEarly.Microseconds() || occurred < 0 {
		occurred = received
	}
	measures, err := normalize.Measures([]byte(body))
	if err != nil {
		return err
	}
	for _, m := range measures {
		// encoding/json writes map keys sorted, so equal sets compare equal.
		dimensions, err := json.Marshal(m.Dimensions)
		if err != nil {
			return err
		}
		identity := m.Metric + "\x00" + m.Unit + "\x00"
		series, err := sqlstore.EnsureSeries(ctx, tx, lease.Project,
			stableID("series", string(lease.Project), identity+string(dimensions)),
			stableID("series-overflow", string(lease.Project), identity), m.Metric, m.Unit, string(dimensions))
		if err != nil {
			return err
		}
		if err = sqlstore.AddSample(ctx, tx, lease.Project, series, lease.JobID, occurred, m.Value, sqlstore.Minute, sqlstore.Hour, sqlstore.Day); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE events SET processed_at=COALESCE(processed_at,$1) WHERE project_id=$2 AND event_id=$3`, time.Now().UTC().UnixMicro(), lease.Project, lease.JobID)
	return err
}
