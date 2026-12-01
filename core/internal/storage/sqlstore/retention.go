package sqlstore

import (
	"context"
	"database/sql"
	"time"

	"github.com/supremexxx/argOS/core/internal/platform"
)

const day = 24 * time.Hour

// RetentionPolicy is the maximum age of raw events, measured from receipt.
type RetentionPolicy struct {
	Errors    time.Duration // error.* and crash.*
	Telemetry time.Duration // log.*, network.* and trace.*
	Events    time.Duration // every other family
}

// DefaultRetention follows the durations proposed by DSS-001.
var DefaultRetention = RetentionPolicy{Errors: 90 * day, Telemetry: 14 * day, Events: 30 * day}

// Validate bounds every age between one day and ten years.
func (p RetentionPolicy) Validate() error {
	for _, age := range []time.Duration{p.Errors, p.Telemetry, p.Events} {
		if age < day || age > 3650*day {
			return platform.Validation
		}
	}
	return nil
}

// Aggregates keep their own durations, proposed by the design baseline.
const (
	sampleRetention = 7 * day
	minuteRetention = 30 * day
	hourRetention   = 180 * day
	dayRetention    = 730 * day
)

// Purged counts the rows removed by one retention batch.
type Purged struct {
	Events   int64 `json:"events"`
	Jobs     int64 `json:"jobs"`
	Receipts int64 `json:"receipts"`
	Samples  int64 `json:"metric_samples"`
	Windows  int64 `json:"metric_windows"`
}

// Retention removes expired raw detail, one project at a time.
type Retention struct {
	db    *sql.DB
	clock platform.Clock
}

func NewRetention(db *sql.DB, clock platform.Clock) (*Retention, error) {
	if db == nil || clock == nil {
		return nil, platform.Validation
	}
	return &Retention{db: db, clock: clock}, nil
}

// Purge removes one bounded batch of expired events, then the finished jobs and
// receipts that are no longer needed and the expired aggregates, with an audit
// entry, in one transaction. Events with an unfinished job are kept whatever
// their age.
func (r *Retention) Purge(ctx context.Context, project platform.Project, actor string, policy RetentionPolicy, limit int) (Purged, error) {
	var empty, out Purged
	if err := policy.Validate(); err != nil {
		return empty, err
	}
	if project == "" || actor == "" || len(actor) > 256 || limit < 1 || limit > 1000 {
		return empty, platform.Validation
	}
	var org string
	if err := r.db.QueryRowContext(ctx, `SELECT org_id FROM projects WHERE project_id=$1`, project).Scan(&org); err != nil {
		return empty, dbError(ctx, err)
	}
	audit, err := randomID()
	if err != nil {
		return empty, platform.Unavailable
	}
	now := r.clock.Now().UTC()
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return empty, dbError(ctx, err)
	}
	defer tx.Rollback()
	out.Events, err = purgeEvents(ctx, tx, project, now.Add(-policy.Errors).UnixMicro(), now.Add(-policy.Telemetry).UnixMicro(), now.Add(-policy.Events).UnixMicro(), limit)
	if err != nil {
		return empty, err
	}
	out.Jobs, err = purgeFinishedJobs(ctx, tx, project, now.UnixMicro(), limit)
	if err != nil {
		return empty, err
	}
	out.Receipts, err = purgeReceipts(ctx, tx, project, now.UnixMicro(), limit)
	if err != nil {
		return empty, err
	}
	out.Samples, out.Windows, err = purgeAggregates(ctx, tx, project, now, limit)
	if err != nil {
		return empty, err
	}
	if out != empty {
		_, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) VALUES($1,$2,$3,'retention.purge','success',$4,$5)`, org, audit, actor, project, now.UnixMicro())
		if err != nil {
			return empty, dbError(ctx, err)
		}
	}
	if err = tx.Commit(); err != nil {
		return empty, dbError(ctx, err)
	}
	return out, nil
}

// PurgeEvents deletes one bounded page of expired raw detail. Jobs, independent
// aggregate rows and the retry registry have their own lifetime.
func (s *Store) PurgeEvents(ctx context.Context, project platform.Project, before int64, limit int) (int64, error) {
	if project == "" || limit < 1 || limit > 1000 {
		return 0, platform.Validation
	}
	return purgeEvents(ctx, s.db, project, before, before, before, limit)
}

// PurgeReceipts retains the receipt as long as its event or original job exists.
func (s *Store) PurgeReceipts(ctx context.Context, project platform.Project, limit int) (int64, error) {
	if project == "" || limit < 1 || limit > 1000 {
		return 0, platform.Validation
	}
	return purgeReceipts(ctx, s.db, project, s.clock.Now().UnixMicro(), limit)
}

// executor is satisfied by a database and by a transaction.
type executor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func affected(ctx context.Context, db executor, query string, args ...any) (int64, error) {
	result, err := db.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, dbError(ctx, err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return 0, dbError(ctx, err)
	}
	return n, nil
}

// The casts give PostgreSQL the type of parameters used only inside CASE.
func purgeEvents(ctx context.Context, db executor, project platform.Project, errorsBefore, telemetryBefore, eventsBefore int64, limit int) (int64, error) {
	return affected(ctx, db, `DELETE FROM events WHERE project_id=$1 AND event_id IN
 (SELECT e.event_id FROM events e WHERE e.project_id=$1 AND e.received_at<CASE
 WHEN e.event_type LIKE 'error.%' OR e.event_type LIKE 'crash.%' THEN CAST($2 AS BIGINT)
 WHEN e.event_type LIKE 'log.%' OR e.event_type LIKE 'network.%' OR e.event_type LIKE 'trace.%' THEN CAST($3 AS BIGINT)
 ELSE CAST($4 AS BIGINT) END
 AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.project_id=e.project_id AND j.job_id=e.event_id
 AND j.state NOT IN ('succeeded','dead_letter','cancelled')) ORDER BY e.received_at,e.event_id LIMIT $5)`, project, errorsBefore, telemetryBefore, eventsBefore, limit)
}

// A finished processing job is useless once its event is gone, but stays until
// its receipt expires. The outer state check covers a concurrent replay.
func purgeFinishedJobs(ctx context.Context, db executor, project platform.Project, now int64, limit int) (int64, error) {
	return affected(ctx, db, `DELETE FROM jobs WHERE project_id=$1 AND state IN ('succeeded','dead_letter','cancelled') AND job_id IN
 (SELECT j.job_id FROM jobs j WHERE j.project_id=$1 AND j.job_type='process_event'
 AND j.state IN ('succeeded','dead_letter','cancelled')
 AND NOT EXISTS (SELECT 1 FROM events e WHERE e.project_id=j.project_id AND e.event_id=j.job_id)
 AND EXISTS (SELECT 1 FROM event_dedup r WHERE r.project_id=j.project_id AND r.event_id=j.job_id AND r.expires_at<=$2)
 ORDER BY j.job_id LIMIT $3)`, project, now, limit)
}

func purgeReceipts(ctx context.Context, db executor, project platform.Project, now int64, limit int) (int64, error) {
	return affected(ctx, db, `DELETE FROM event_dedup WHERE project_id=$1 AND event_id IN
 (SELECT r.event_id FROM event_dedup r WHERE r.project_id=$1 AND r.expires_at<=$2
 AND NOT EXISTS (SELECT 1 FROM events e WHERE e.project_id=r.project_id AND e.event_id=r.event_id)
 AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.project_id=r.project_id AND j.job_id=r.event_id)
 ORDER BY expires_at,event_id LIMIT $3)`, project, now, limit)
}

func purgeAggregates(ctx context.Context, db executor, project platform.Project, now time.Time, limit int) (samples, windows int64, err error) {
	samples, err = affected(ctx, db, `DELETE FROM metric_samples WHERE project_id=$1 AND (series_id,sample_key) IN
 (SELECT series_id,sample_key FROM metric_samples WHERE project_id=$1 AND observed_at<$2 ORDER BY observed_at LIMIT $3)`, project, now.Add(-sampleRetention).UnixMicro(), limit)
	if err != nil {
		return 0, 0, err
	}
	for _, resolution := range []struct {
		window int64
		age    time.Duration
	}{{Minute, minuteRetention}, {Hour, hourRetention}, {Day, dayRetention}} {
		// Histogram bins are removed with their window.
		n, err := affected(ctx, db, `DELETE FROM metric_rollups WHERE project_id=$1 AND (series_id,window_us,window_start) IN
 (SELECT series_id,window_us,window_start FROM metric_rollups WHERE project_id=$1 AND window_us=$2 AND window_start<$3 ORDER BY window_start LIMIT $4)`, project, resolution.window, now.Add(-resolution.age).UnixMicro(), limit)
		if err != nil {
			return 0, 0, err
		}
		windows += n
	}
	if samples == 0 && windows == 0 {
		return 0, 0, nil
	}
	_, err = affected(ctx, db, `DELETE FROM metric_series WHERE project_id=$1
 AND NOT EXISTS (SELECT 1 FROM metric_samples s WHERE s.project_id=metric_series.project_id AND s.series_id=metric_series.series_id)
 AND NOT EXISTS (SELECT 1 FROM metric_rollups r WHERE r.project_id=metric_series.project_id AND r.series_id=metric_series.series_id)`, project)
	return samples, windows, err
}
