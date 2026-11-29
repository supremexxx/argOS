package sqlstore

import (
	"context"
	"github.com/supremexxx/argOS/core/internal/platform"
	"math"
)

// RecordMinute records a single observed measurement and its UTC minute
// aggregate atomically. An identical retry never increments the histogram.
func (s *Store) RecordMinute(ctx context.Context, p platform.Project, series, key string, observed int64, value float64) error {
	const minute int64 = 60_000_000
	if p == "" || series == "" || key == "" || observed < 0 || math.IsInf(value, 0) || math.IsNaN(value) {
		return platform.Validation
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return dbError(ctx, err)
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO metric_samples(project_id,series_id,sample_key,observed_at,value,population)
 VALUES($1,$2,$3,$4,$5,1) ON CONFLICT(project_id,series_id,sample_key) DO NOTHING`, p, series, key, observed, value)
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
		if err := tx.QueryRowContext(ctx, "SELECT observed_at,value FROM metric_samples WHERE project_id=$1 AND series_id=$2 AND sample_key=$3", p, series, key).Scan(&stamp, &previous); err != nil {
			return dbError(ctx, err)
		}
		if stamp != observed || previous != value {
			return platform.Conflict
		}
	} else {
		start := observed - observed%minute
		_, err = tx.ExecContext(ctx, `INSERT INTO metric_rollups(project_id,series_id,window_start,window_us,population,total)
 VALUES($1,$2,$3,$4,1,$5) ON CONFLICT(project_id,series_id,window_us,window_start)
 DO UPDATE SET population=metric_rollups.population+1,total=metric_rollups.total+excluded.total`, p, series, start, minute, value)
		if err != nil {
			return dbError(ctx, err)
		}
		bin := 0
		if value != 0 {
			_, exp := math.Frexp(math.Abs(value))
			bin = exp + 1074
			if value < 0 {
				bin = -bin
			}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO metric_buckets(project_id,series_id,window_start,window_us,bin,population)
 VALUES($1,$2,$3,$4,$5,1) ON CONFLICT(project_id,series_id,window_us,window_start,bin)
 DO UPDATE SET population=metric_buckets.population+1`, p, series, start, minute, bin)
		if err != nil {
			return dbError(ctx, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return dbError(ctx, err)
	}
	return nil
}
