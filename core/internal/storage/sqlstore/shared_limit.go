package sqlstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"time"

	"github.com/supremexxx/argOS/core/internal/platform"
)

// SharedLimiter counts attempts per client and minute in the database, so that
// replicas share one budget. Only a hash of the client key is stored.
type SharedLimiter struct {
	db    *sql.DB
	limit int
	now   func() time.Time
}

func NewSharedLimiter(db *sql.DB, perMinute int) (*SharedLimiter, error) {
	if db == nil || perMinute < 1 {
		return nil, platform.Validation
	}
	return &SharedLimiter{db: db, limit: perMinute, now: time.Now}, nil
}

// Allow refuses when the count cannot be recorded.
func (l *SharedLimiter) Allow(key string) (bool, time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	digest := sha256.Sum256([]byte(key))
	now := l.now().UTC()
	window := now.Truncate(time.Minute)
	var count int
	err := l.db.QueryRowContext(ctx, `INSERT INTO rate_windows(digest,window_start,attempts) VALUES($1,$2,1)
 ON CONFLICT(digest,window_start) DO UPDATE SET attempts=rate_windows.attempts+1 RETURNING attempts`, digest[:], window.UnixMicro()).Scan(&count)
	if err != nil {
		return false, time.Second
	}
	if count == 1 {
		_, _ = l.db.ExecContext(ctx, `DELETE FROM rate_windows WHERE window_start<$1`, window.Add(-time.Minute).UnixMicro())
	}
	if count > l.limit {
		return false, window.Add(time.Minute).Sub(now)
	}
	return true, 0
}
