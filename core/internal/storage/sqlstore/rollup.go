package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"math"

	"github.com/supremexxx/argOS/core/internal/platform"
)

// Aggregate resolutions, in microseconds.
const (
	Minute int64 = 60_000_000
	Hour         = 60 * Minute
	Day          = 24 * Hour
)

// maxSeries bounds the distinct dimension sets of one project. Further ones are
// merged into one series per metric.
const maxSeries = 2000

const overflowDimensions = `{"overflow":"true"}`

// EnsureSeries returns the series of a metric and canonical dimensions, creating
// it under candidate. Past the project's limit the overflow series is used,
// identified by fallback.
func EnsureSeries(ctx context.Context, tx *sql.Tx, project platform.Project, candidate, fallback, metric, unit, dimensions string) (string, error) {
	find := func(dimensions string) (string, error) {
		var id string
		err := tx.QueryRowContext(ctx, `SELECT series_id FROM metric_series WHERE project_id=$1 AND metric=$2 AND dimensions=$3 AND unit=$4`, project, metric, dimensions, unit).Scan(&id)
		return id, err
	}
	id, err := find(dimensions)
	if !errors.Is(err, sql.ErrNoRows) {
		return id, err
	}
	var count int
	if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM metric_series WHERE project_id=$1`, project).Scan(&count); err != nil {
		return "", err
	}
	if count >= maxSeries {
		candidate, dimensions = fallback, overflowDimensions
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO metric_series(project_id,series_id,metric,dimensions,unit) VALUES($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`, project, candidate, metric, dimensions, unit); err != nil {
		return "", err
	}
	return find(dimensions)
}

// AddSample records one observation and merges it into the aggregate of each
// window, in the caller's transaction. An identical retry changes nothing.
func AddSample(ctx context.Context, tx *sql.Tx, project platform.Project, series, key string, observed int64, value float64, windows ...int64) error {
	if project == "" || series == "" || key == "" || observed < 0 || math.IsInf(value, 0) || math.IsNaN(value) {
		return platform.Validation
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO metric_samples(project_id,series_id,sample_key,observed_at,value,population)
 VALUES($1,$2,$3,$4,$5,1) ON CONFLICT(project_id,series_id,sample_key) DO NOTHING`, project, series, key, observed, value)
	if err != nil {
		return dbError(ctx, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return dbError(ctx, err)
	}
	if n == 0 {
		var stamp int64
		var previous float64
		if err := tx.QueryRowContext(ctx, "SELECT observed_at,value FROM metric_samples WHERE project_id=$1 AND series_id=$2 AND sample_key=$3", project, series, key).Scan(&stamp, &previous); err != nil {
			return dbError(ctx, err)
		}
		if stamp != observed || previous != value {
			return platform.Conflict
		}
		return nil
	}
	bin := bucketOf(value)
	for _, window := range windows {
		start := observed - observed%window
		_, err = tx.ExecContext(ctx, `INSERT INTO metric_rollups(project_id,series_id,window_start,window_us,population,total,minimum,maximum)
 VALUES($1,$2,$3,$4,1,$5,$5,$5) ON CONFLICT(project_id,series_id,window_us,window_start)
 DO UPDATE SET population=metric_rollups.population+1,total=metric_rollups.total+excluded.total,
 minimum=CASE WHEN metric_rollups.minimum<=excluded.minimum THEN metric_rollups.minimum ELSE excluded.minimum END,
 maximum=CASE WHEN metric_rollups.maximum>=excluded.maximum THEN metric_rollups.maximum ELSE excluded.maximum END`, project, series, start, window, value)
		if err != nil {
			return dbError(ctx, err)
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO metric_buckets(project_id,series_id,window_start,window_us,bin,population)
 VALUES($1,$2,$3,$4,$5,1) ON CONFLICT(project_id,series_id,window_us,window_start,bin)
 DO UPDATE SET population=metric_buckets.population+1`, project, series, start, window, bin)
		if err != nil {
			return dbError(ctx, err)
		}
	}
	return nil
}

// bucketOf places a value in a power-of-two histogram bin, mirrored for
// negative values; bins merge by adding their populations.
func bucketOf(value float64) int {
	if value == 0 {
		return 0
	}
	_, exp := math.Frexp(math.Abs(value))
	if value < 0 {
		return -(exp + 1074)
	}
	return exp + 1074
}

// RecordMinute records a single observed measurement and its UTC minute
// aggregate atomically. An identical retry never increments the histogram.
func (s *Store) RecordMinute(ctx context.Context, p platform.Project, series, key string, observed int64, value float64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return dbError(ctx, err)
	}
	defer tx.Rollback()
	if err = AddSample(ctx, tx, p, series, key, observed, value, Minute); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return dbError(ctx, err)
	}
	return nil
}
