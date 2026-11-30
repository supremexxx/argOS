package sqlstore

import (
	"context"
	"database/sql"
	"errors"

	"github.com/supremexxx/argOS/core/internal/authorization"
	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
)

// TriageIssue changes an incident's status with live authorization and an
// audit entry in the same transaction. Repeating a status is idempotent.
func (s *JobStore) TriageIssue(ctx context.Context, principal identity.Principal, project platform.Project, id, status string) error {
	member, ok := principal.(identity.Member)
	if !ok || member.UserID == "" || member.OrganizationID == "" || member.CredentialID == "" || project == "" || id == "" {
		return platform.Forbidden
	}
	switch status {
	case "new", "acknowledged", "investigating", "resolved", "regressed", "ignored", "archived":
	default:
		return platform.Validation
	}
	audit, err := randomID()
	if err != nil {
		return platform.Unavailable
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return dbError(ctx, err)
	}
	defer tx.Rollback()
	if err = s.authorizeMutation(ctx, tx, member, project, "issues.triage", authorization.Triage, false); err != nil {
		return err
	}
	q := `UPDATE issues SET status=$3,updated_at=(` + s.now + `) WHERE project_id=$1 AND issue_id=$2 AND status<>$3`
	result, err := tx.ExecContext(ctx, s.query(q), project, id, status)
	if err != nil {
		return dbError(ctx, err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return dbError(ctx, err)
	}
	if n == 0 {
		var existing string
		lookup := `SELECT status FROM issues WHERE project_id=$1 AND issue_id=$2`
		if !s.sqlite {
			lookup += ` FOR UPDATE`
		}
		err = tx.QueryRowContext(ctx, s.query(lookup), project, id).Scan(&existing)
		if errors.Is(err, sql.ErrNoRows) {
			return platform.NotFound
		}
		if err != nil {
			return dbError(ctx, err)
		}
		if existing != status {
			return platform.Conflict
		}
	} else {
		q = `INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) VALUES($1,$2,$3,$4,'success',$5,(` + s.now + `))`
		if _, err = tx.ExecContext(ctx, s.query(q), member.OrganizationID, audit, "token:"+member.CredentialID, "issue.status."+status, id); err != nil {
			return dbError(ctx, err)
		}
	}
	if err = tx.Commit(); err != nil {
		return dbError(ctx, err)
	}
	return nil
}
