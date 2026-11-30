package processing

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/supremexxx/argOS/core/internal/jobs"
	"github.com/supremexxx/argOS/core/internal/platform"
)

func stableID(namespace, project, signature string) string {
	sum := sha256.Sum256([]byte(namespace + "\x00" + project + "\x00" + signature))
	sum[6] = (sum[6] & 0x0f) | 0x50
	sum[8] = (sum[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

// associate links the leased event to the incident that owns a version 1
// signature, creating that incident once, and marks the event processed.
func associate(ctx context.Context, tx *sql.Tx, lease jobs.Lease, strategy, signature string, received int64) error {
	var issueID string
	err := tx.QueryRowContext(ctx, `SELECT issue_id FROM issue_fingerprints WHERE project_id=$1 AND strategy=$2 AND version='1' AND signature=$3`, lease.Project, strategy, signature).Scan(&issueID)
	if errors.Is(err, sql.ErrNoRows) {
		candidate := stableID("issue", string(lease.Project), signature)
		audit := stableID("issue-audit", string(lease.Project), signature)
		_, err = tx.ExecContext(ctx, `INSERT INTO issues(project_id,issue_id,status,updated_at) VALUES($1,$2,'new',$3) ON CONFLICT(project_id,issue_id) DO NOTHING`, lease.Project, candidate, received)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) SELECT org_id,$1,'worker','issue.create','success',$2,$3 FROM projects WHERE project_id=$4 ON CONFLICT(org_id,audit_id) DO NOTHING`, audit, candidate, received, lease.Project)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO issue_fingerprints(project_id,strategy,version,signature,issue_id,org_id,audit_id) SELECT project_id,$1,'1',$2,$3,org_id,$4 FROM projects WHERE project_id=$5 ON CONFLICT(project_id,strategy,version,signature) DO NOTHING`, strategy, signature, candidate, audit, lease.Project)
		if err != nil {
			return err
		}
		err = tx.QueryRowContext(ctx, `SELECT issue_id FROM issue_fingerprints WHERE project_id=$1 AND strategy=$2 AND version='1' AND signature=$3`, lease.Project, strategy, signature).Scan(&issueID)
	}
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO issue_occurrences(project_id,event_id,issue_id) VALUES($1,$2,$3) ON CONFLICT(project_id,event_id) DO NOTHING`, lease.Project, lease.JobID, issueID)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		var old string
		if err = tx.QueryRowContext(ctx, `SELECT issue_id FROM issue_occurrences WHERE project_id=$1 AND event_id=$2`, lease.Project, lease.JobID).Scan(&old); err != nil {
			return err
		}
		if old != issueID {
			return platform.Conflict
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE issues SET updated_at=CASE WHEN updated_at<$1 THEN $1 ELSE updated_at END WHERE project_id=$2 AND issue_id=$3`, received, lease.Project, issueID)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE events SET processed_at=COALESCE(processed_at,$1) WHERE project_id=$2 AND event_id=$3`, time.Now().UTC().UnixMicro(), lease.Project, lease.JobID)
	return err
}
