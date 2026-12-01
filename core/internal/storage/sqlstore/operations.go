package sqlstore

import (
	"context"
	"database/sql"

	"github.com/supremexxx/argOS/core/internal/platform"
)

// AllProjects lists every project of the instance, for server-wide processing.
func AllProjects(ctx context.Context, db *sql.DB) ([]platform.Project, error) {
	rows, err := db.QueryContext(ctx, `SELECT project_id FROM projects ORDER BY project_id`)
	if err != nil {
		return nil, dbError(ctx, err)
	}
	defer rows.Close()
	var out []platform.Project
	for rows.Next() {
		var project platform.Project
		if err = rows.Scan(&project); err != nil {
			return nil, dbError(ctx, err)
		}
		out = append(out, project)
	}
	if err = rows.Err(); err != nil {
		return nil, dbError(ctx, err)
	}
	return out, nil
}

// QueueDepth counts the jobs of the instance by state.
func QueueDepth(ctx context.Context, db *sql.DB) (map[string]int64, error) {
	// Absent states report zero, so that a gauge returns to it.
	out := map[string]int64{"pending": 0, "running": 0, "retry_wait": 0, "succeeded": 0, "dead_letter": 0, "cancel_requested": 0, "cancelled": 0}
	rows, err := db.QueryContext(ctx, `SELECT state,COUNT(*) FROM jobs GROUP BY state`)
	if err != nil {
		return nil, dbError(ctx, err)
	}
	defer rows.Close()
	for rows.Next() {
		var state string
		var count int64
		if err = rows.Scan(&state, &count); err != nil {
			return nil, dbError(ctx, err)
		}
		out[state] = count
	}
	if err = rows.Err(); err != nil {
		return nil, dbError(ctx, err)
	}
	return out, nil
}
