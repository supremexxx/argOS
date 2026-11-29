package sqlstore

import (
	"context"
	"github.com/supremexxx/argOS/core/internal/platform"
)

// PurgeEvents deletes one bounded page of expired raw detail. Jobs, independent
// aggregate rows and the retry registry have their own lifetime.
func (s *Store) PurgeEvents(ctx context.Context, project platform.Project, before int64, limit int) (int64, error) {
	if project == "" || limit < 1 || limit > 1000 {
		return 0, platform.Validation
	}
	result, err := s.db.ExecContext(ctx, `DELETE FROM events WHERE project_id=$1 AND event_id IN
 (SELECT e.event_id FROM events e WHERE e.project_id=$1 AND e.received_at<$2
 AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.project_id=e.project_id AND j.job_id=e.event_id
 AND j.state NOT IN ('succeeded','dead_letter','cancelled')) ORDER BY e.received_at,e.event_id LIMIT $3)`, project, before, limit)
	if err != nil {
		return 0, dbError(ctx, err)
	}
	return result.RowsAffected()
}

// PurgeReceipts retains the receipt as long as its event or original job exists.
func (s *Store) PurgeReceipts(ctx context.Context, project platform.Project, limit int) (int64, error) {
	if project == "" || limit < 1 || limit > 1000 {
		return 0, platform.Validation
	}
	result, err := s.db.ExecContext(ctx, `DELETE FROM event_dedup WHERE project_id=$1 AND event_id IN
 (SELECT r.event_id FROM event_dedup r WHERE r.project_id=$1 AND r.expires_at<=$2
 AND NOT EXISTS (SELECT 1 FROM events e WHERE e.project_id=r.project_id AND e.event_id=r.event_id)
 AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.project_id=r.project_id AND j.job_id=r.event_id)
 ORDER BY expires_at,event_id LIMIT $3)`, project, s.clock.Now().UnixMicro(), limit)
	if err != nil {
		return 0, dbError(ctx, err)
	}
	return result.RowsAffected()
}
