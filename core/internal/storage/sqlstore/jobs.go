package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/supremexxx/argOS/core/internal/jobs"
	"github.com/supremexxx/argOS/core/internal/platform"
)

// JobStore uses the database's clock for all lease decisions.
type JobStore struct {
	db         *sql.DB
	now        string
	sqlite     bool
	eventTypes []string
}

func NewJobStore(db *sql.DB, engine string) (*JobStore, error) {
	if db == nil {
		return nil, platform.Validation
	}
	switch engine {
	case "sqlite3":
		return &JobStore{db: db, now: "CAST((julianday('now') - 2440587.5) * 86400000000 AS INTEGER)", sqlite: true}, nil
	case "postgres":
		return &JobStore{db: db, now: "CAST(EXTRACT(EPOCH FROM clock_timestamp()) * 1000000 AS BIGINT)"}, nil
	default:
		return nil, platform.Validation
	}
}

const maxEventTypes = 16

// NewEventJobStore limits process_event claims and expiry recovery to the given
// event types.
func NewEventJobStore(db *sql.DB, engine string, eventTypes ...string) (*JobStore, error) {
	if len(eventTypes) < 1 || len(eventTypes) > maxEventTypes {
		return nil, platform.Validation
	}
	for _, eventType := range eventTypes {
		if eventType == "" {
			return nil, platform.Validation
		}
	}
	store, err := NewJobStore(db, engine)
	if err != nil {
		return nil, err
	}
	store.eventTypes = append([]string(nil), eventTypes...)
	return store, nil
}

// eventFilter is the condition limiting a job query to the store's event types.
// It numbers their parameters from first and appends their values to args.
func (s *JobStore) eventFilter(first int, args []any) (string, []any) {
	marks := make([]string, len(s.eventTypes))
	for i, eventType := range s.eventTypes {
		marks[i] = fmt.Sprintf("$%d", first+i)
		args = append(args, eventType)
	}
	return "AND EXISTS (SELECT 1 FROM events e WHERE e.project_id=jobs.project_id AND e.event_id=jobs.job_id AND e.event_type IN (" + strings.Join(marks, ",") + ")) ", args
}

func (s *JobStore) query(q string) string {
	if s.sqlite {
		// Highest first, so that $1 does not rewrite the start of $10.
		for i := 4 + maxEventTypes; i >= 1; i-- {
			q = strings.ReplaceAll(q, fmt.Sprintf("$%d", i), fmt.Sprintf("?%d", i))
		}
	}
	return q
}

// Claim atomically chooses one due task within a project and job type.
func (s *JobStore) Claim(ctx context.Context, project platform.Project, kind, owner string, duration time.Duration) (jobs.Lease, error) {
	var lease jobs.Lease
	if project == "" || kind == "" || owner == "" || len(owner) > 256 || duration < time.Microsecond || duration > 24*time.Hour {
		return lease, platform.Validation
	}
	q := `UPDATE jobs SET state='running',lease_owner=$3,lease_until=(` + s.now + `)+$4,fencing_token=fencing_token+1,attempt=attempt+1 WHERE project_id=$1 AND job_id=(SELECT job_id FROM jobs WHERE project_id=$1 AND job_type=$2 AND state='pending' AND next_attempt_at<=(` + s.now + `) ORDER BY priority + CASE WHEN next_attempt_at < 0 THEN 1000000000 ELSE CAST(((` + s.now + `)-next_attempt_at)/60000000 AS BIGINT) END DESC,next_attempt_at,job_id LIMIT 1) AND state='pending' RETURNING job_id,fencing_token,lease_until,attempt`
	args := []any{project, kind, owner, duration.Microseconds()}
	if len(s.eventTypes) > 0 {
		if kind != "process_event" {
			return lease, platform.Validation
		}
		var filter string
		filter, args = s.eventFilter(5, args)
		q = strings.Replace(q, "AND next_attempt_at<=", filter+"AND next_attempt_at<=", 1)
	}
	var until int64
	err := s.db.QueryRowContext(ctx, s.query(q), args...).Scan(&lease.JobID, &lease.Fence, &until, &lease.Attempt)
	if err != nil {
		return jobs.Lease{}, dbError(ctx, err)
	}
	lease.Project, lease.Owner, lease.Until = project, owner, time.UnixMicro(until).UTC()
	return lease, nil
}

func (s *JobStore) change(ctx context.Context, lease jobs.Lease, set string, args ...any) error {
	if lease.Project == "" || lease.JobID == "" || lease.Owner == "" || lease.Fence == 0 {
		return platform.Validation
	}
	values := []any{lease.Project, lease.JobID, lease.Owner, lease.Fence}
	values = append(values, args...)
	q := `UPDATE jobs SET ` + set + ` WHERE project_id=$1 AND job_id=$2 AND state='running' AND lease_owner=$3 AND fencing_token=$4 AND lease_until>(` + s.now + `)`
	r, err := s.db.ExecContext(ctx, s.query(q), values...)
	if err != nil {
		return dbError(ctx, err)
	}
	n, err := r.RowsAffected()
	if err != nil {
		return dbError(ctx, err)
	}
	if n != 1 {
		return platform.Conflict
	}
	return nil
}

func (s *JobStore) Renew(ctx context.Context, lease jobs.Lease, duration time.Duration) (jobs.Lease, error) {
	if duration < time.Microsecond || duration > 24*time.Hour {
		return jobs.Lease{}, platform.Validation
	}
	var until int64
	q := `UPDATE jobs SET lease_until=MAXIMUM WHERE project_id=$1 AND job_id=$2 AND state='running' AND lease_owner=$3 AND fencing_token=$4 AND lease_until>(` + s.now + `) RETURNING lease_until`
	// CASE prevents a renewal from shortening an existing lease on either engine.
	q = strings.Replace(q, "MAXIMUM", `CASE WHEN lease_until > (`+s.now+`)+$5 THEN lease_until ELSE (`+s.now+`)+$5 END`, 1)
	err := s.db.QueryRowContext(ctx, s.query(q), lease.Project, lease.JobID, lease.Owner, lease.Fence, duration.Microseconds()).Scan(&until)
	if errors.Is(err, sql.ErrNoRows) {
		return jobs.Lease{}, platform.Conflict
	}
	if err != nil {
		return jobs.Lease{}, dbError(ctx, err)
	}
	lease.Until = time.UnixMicro(until).UTC()
	return lease, nil
}

// Fail schedules another attempt or moves the task to dead letter.
func (s *JobStore) Fail(ctx context.Context, lease jobs.Lease, permanent bool, delay time.Duration, maxAttempts int) error {
	if delay < 0 || delay > 30*24*time.Hour || maxAttempts < 1 {
		return platform.Validation
	}
	dead := 0
	if permanent {
		dead = 1
	}
	return s.change(ctx, lease, `state=CASE WHEN $5=1 OR attempt >= $6 THEN 'dead_letter' ELSE 'retry_wait' END, next_attempt_at=(`+s.now+`)+$7,lease_owner=NULL,lease_until=NULL`, dead, maxAttempts, delay.Microseconds())
}

// RecoverExpired invalidates the old token and schedules retry or dead letter.
func (s *JobStore) RecoverExpired(ctx context.Context, project platform.Project, maxAttempts int, delay time.Duration) (int64, error) {
	if project == "" || maxAttempts < 1 || delay < 0 || delay > 30*24*time.Hour {
		return 0, platform.Validation
	}
	q := `UPDATE jobs SET state=CASE WHEN state='cancel_requested' THEN 'cancelled' WHEN attempt >= $2 THEN 'dead_letter' ELSE 'retry_wait' END, fencing_token=fencing_token+1,lease_owner=NULL,lease_until=NULL,last_error=CASE WHEN state='running' THEN 'deadline' ELSE last_error END,next_attempt_at=(` + s.now + `)+$3 WHERE project_id=$1 AND state IN ('running','cancel_requested') AND lease_until<=(` + s.now + `)`
	r, err := s.db.ExecContext(ctx, s.query(q), project, maxAttempts, delay.Microseconds())
	if err != nil {
		return 0, dbError(ctx, err)
	}
	return r.RowsAffected()
}

func (s *JobStore) ReleaseDue(ctx context.Context, project platform.Project) (int64, error) {
	if project == "" {
		return 0, platform.Validation
	}
	r, err := s.db.ExecContext(ctx, s.query(`UPDATE jobs SET state='pending' WHERE project_id=$1 AND state='retry_wait' AND next_attempt_at<=(`+s.now+`)`), project)
	if err != nil {
		return 0, dbError(ctx, err)
	}
	return r.RowsAffected()
}

// Complete commits the caller's database effects and completion together. The
// callback must use tx only and must not perform external side effects.
func (s *JobStore) Complete(ctx context.Context, lease jobs.Lease, effect func(context.Context, *sql.Tx) error) error {
	if lease.Project == "" || lease.JobID == "" || lease.Owner == "" || lease.Fence == 0 || effect == nil {
		return platform.Validation
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return dbError(ctx, err)
	}
	defer tx.Rollback()
	q := `UPDATE jobs SET state='succeeded',lease_owner=NULL,lease_until=NULL WHERE project_id=$1 AND job_id=$2 AND state='running' AND lease_owner=$3 AND fencing_token=$4 AND lease_until>(` + s.now + `)`
	r, err := tx.ExecContext(ctx, s.query(q), lease.Project, lease.JobID, lease.Owner, lease.Fence)
	if err != nil {
		return dbError(ctx, err)
	}
	n, err := r.RowsAffected()
	if err != nil {
		return dbError(ctx, err)
	}
	if n != 1 {
		return platform.Conflict
	}
	if err = effect(ctx, tx); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return dbError(ctx, err)
	}
	return nil
}

// FailWithRetry computes a per-attempt delay before the fenced state change.
// Retry-After is a minimum delay supplied by a trusted transport adapter.
func (s *JobStore) FailWithRetry(ctx context.Context, lease jobs.Lease, permanent bool, policy jobs.RetryPolicy, retryAfter time.Duration, random func(int64) (int64, error)) error {
	return s.FailWithReason(ctx, lease, permanent, policy, retryAfter, random, platform.Internal)
}

// FailWithReason stores only a bounded public error classification.
func (s *JobStore) FailWithReason(ctx context.Context, lease jobs.Lease, permanent bool, policy jobs.RetryPolicy, retryAfter time.Duration, random func(int64) (int64, error), reason platform.Code) error {
	reason = platform.Public(reason)
	if retryAfter < 0 || retryAfter > 30*24*time.Hour {
		return platform.Validation
	}
	delay, err := policy.Delay(lease.Attempt, random)
	if err != nil {
		return err
	}
	if retryAfter > delay {
		delay = retryAfter
	}
	if lease.Project == "" || lease.JobID == "" || lease.Owner == "" || lease.Fence == 0 {
		return platform.Validation
	}
	dead := 0
	if permanent {
		dead = 1
	}
	q := `UPDATE jobs SET state=CASE WHEN $5=1 OR attempt >= $6 THEN 'dead_letter' ELSE 'retry_wait' END, next_attempt_at=(` + s.now + `)+$7,lease_owner=NULL,lease_until=NULL,last_error=$9 WHERE project_id=$1 AND job_id=$2 AND state='running' AND lease_owner=$3 AND fencing_token=$4 AND lease_until>(` + s.now + `) AND attempt=$8`
	r, err := s.db.ExecContext(ctx, s.query(q), lease.Project, lease.JobID, lease.Owner, lease.Fence, dead, policy.MaxAttempts, delay.Microseconds(), lease.Attempt, string(reason))
	if err != nil {
		return dbError(ctx, err)
	}
	n, err := r.RowsAffected()
	if err != nil {
		return dbError(ctx, err)
	}
	if n != 1 {
		return platform.Conflict
	}
	return nil
}

// RecoverExpiredWithRetry recovers at most limit expired jobs of one job type.
// Each update commits independently; count reports completed updates on error.
// Concurrent renewals, claims, and recovery workers are protected by the
// conditional update against the observed fence, attempt, and storage clock.
func (s *JobStore) RecoverExpiredWithRetry(ctx context.Context, project platform.Project, kind string, policy jobs.RetryPolicy, limit int, random func(int64) (int64, error)) (int64, error) {
	if project == "" || kind == "" || limit < 1 || limit > 1000 {
		return 0, platform.Validation
	}
	// Validate the policy even if there are no eligible rows.
	if _, err := policy.Delay(1, func(int64) (int64, error) { return 0, nil }); err != nil || random == nil {
		return 0, platform.Validation
	}
	query := `SELECT job_id,fencing_token,attempt,state FROM jobs WHERE project_id=$1 AND job_type=$2 AND state IN ('running','cancel_requested') AND lease_until<=(` + s.now + `) ORDER BY lease_until,job_id LIMIT $3`
	args := []any{project, kind, limit}
	if len(s.eventTypes) > 0 {
		if kind != "process_event" {
			return 0, platform.Validation
		}
		var filter string
		filter, args = s.eventFilter(4, args)
		query = strings.Replace(query, "AND state IN", filter+"AND state IN", 1)
	}
	rows, err := s.db.QueryContext(ctx, s.query(query), args...)
	if err != nil {
		return 0, dbError(ctx, err)
	}
	type candidate struct {
		id      string
		fence   int64
		attempt int
		state   string
	}
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if err = rows.Scan(&c.id, &c.fence, &c.attempt, &c.state); err != nil {
			rows.Close()
			return 0, dbError(ctx, err)
		}
		candidates = append(candidates, c)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return 0, dbError(ctx, err)
	}
	if err = rows.Close(); err != nil {
		return 0, dbError(ctx, err)
	}
	var recovered int64
	for _, c := range candidates {
		var delay time.Duration
		if c.state == "running" && c.attempt < policy.MaxAttempts {
			attempt := c.attempt
			if attempt == 0 {
				attempt = 1
			} // Legacy running jobs predate attempt tracking.
			delay, err = policy.Delay(attempt, random)
			if err != nil {
				return recovered, err
			}
		}
		query = `UPDATE jobs SET state=CASE WHEN state='cancel_requested' THEN 'cancelled' WHEN attempt >= $4 THEN 'dead_letter' ELSE 'retry_wait' END, fencing_token=fencing_token+1,lease_owner=NULL,lease_until=NULL,last_error=CASE WHEN state='running' THEN 'deadline' ELSE last_error END,next_attempt_at=(` + s.now + `)+$5 WHERE project_id=$1 AND job_id=$2 AND state IN ('running','cancel_requested') AND fencing_token=$3 AND lease_until<=(` + s.now + `) AND attempt=$6`
		result, err := s.db.ExecContext(ctx, s.query(query), project, c.id, c.fence, policy.MaxAttempts, delay.Microseconds(), c.attempt)
		if err != nil {
			return recovered, dbError(ctx, err)
		}
		n, err := result.RowsAffected()
		if err != nil {
			return recovered, dbError(ctx, err)
		}
		recovered += n
	}
	return recovered, nil
}

// ChangeJobState records an authorized cancellation or replay and its audit
// entry atomically. The caller authorizes the actor for this project first.
func (s *JobStore) ChangeJobState(ctx context.Context, project platform.Project, jobID, auditID, actor string, action jobs.Action) error {
	if project == "" || jobID == "" || auditID == "" || actor == "" || len(actor) > 256 || (action != jobs.Cancel && action != jobs.Replay) {
		return platform.Validation
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return dbError(ctx, err)
	}
	defer tx.Rollback()
	var set, allowed string
	if action == jobs.Cancel {
		set = "state=CASE WHEN state='running' THEN 'cancel_requested' ELSE 'cancelled' END"
		allowed = "'pending','retry_wait','running'"
	} else {
		set = "state='pending',attempt=0,next_attempt_at=(" + s.now + ")"
		allowed = "'dead_letter'"
	}
	q := `UPDATE jobs SET ` + set + ` WHERE project_id=$1 AND job_id=$2 AND state IN (` + allowed + `)`
	r, err := tx.ExecContext(ctx, s.query(q), project, jobID)
	if err != nil {
		return dbError(ctx, err)
	}
	n, err := r.RowsAffected()
	if err != nil {
		return dbError(ctx, err)
	}
	if n != 1 {
		return platform.Conflict
	}
	q = `INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) SELECT org_id,$2,$3,$4,'success',$5,(` + s.now + `) FROM projects WHERE project_id=$1`
	_, err = tx.ExecContext(ctx, s.query(q), project, auditID, actor, string(action), jobID)
	if err != nil {
		return dbError(ctx, err)
	}
	if err = tx.Commit(); err != nil {
		return dbError(ctx, err)
	}
	return nil
}

// StopCancelled acknowledges a cooperative cancellation under the current lease.
func (s *JobStore) StopCancelled(ctx context.Context, lease jobs.Lease) error {
	if lease.Project == "" || lease.JobID == "" || lease.Owner == "" || lease.Fence == 0 {
		return platform.Validation
	}
	q := `UPDATE jobs SET state='cancelled',lease_owner=NULL,lease_until=NULL WHERE project_id=$1 AND job_id=$2 AND state='cancel_requested' AND lease_owner=$3 AND fencing_token=$4 AND lease_until>(` + s.now + `)`
	r, err := s.db.ExecContext(ctx, s.query(q), lease.Project, lease.JobID, lease.Owner, lease.Fence)
	if err != nil {
		return dbError(ctx, err)
	}
	n, err := r.RowsAffected()
	if err != nil {
		return dbError(ctx, err)
	}
	if n != 1 {
		return platform.Conflict
	}
	return nil
}

// ReconcileLogTraces resolves a bounded set of reported trace IDs that arrived
// concurrently with their trace. The project scope is mandatory.
func (s *JobStore) ReconcileLogTraces(ctx context.Context, project platform.Project, limit int) (int64, error) {
	if project == "" || limit < 1 || limit > 1000 {
		return 0, platform.Validation
	}
	q := `UPDATE logs SET trace_id=reported_trace_id WHERE project_id=$1 AND trace_id IS NULL AND log_id IN (SELECT l.log_id FROM logs l JOIN traces t ON t.project_id=l.project_id AND t.trace_id=l.reported_trace_id WHERE l.project_id=$1 AND l.trace_id IS NULL ORDER BY l.log_id LIMIT $2)`
	result, err := s.db.ExecContext(ctx, s.query(q), project, limit)
	if err != nil {
		return 0, dbError(ctx, err)
	}
	return result.RowsAffected()
}

// ReconcileSpanParents links reported parents within a trace. A row lock on
// the trace serializes cycle checks with other reconciliation workers.
func (s *JobStore) ReconcileSpanParents(ctx context.Context, project platform.Project, limit int) (int64, error) {
	if project == "" || limit < 1 || limit > 1000 {
		return 0, platform.Validation
	}
	q := `SELECT s.trace_id,s.span_id FROM spans s JOIN spans p ON p.project_id=s.project_id AND p.trace_id=s.trace_id AND p.span_id=s.reported_parent WHERE s.project_id=$1 AND s.parent_span_id IS NULL AND s.reported_parent IS NOT NULL AND NOT EXISTS (WITH RECURSIVE ancestors(span_id,parent_span_id) AS (SELECT p.span_id,p.parent_span_id FROM spans p WHERE p.project_id=s.project_id AND p.trace_id=s.trace_id AND p.span_id=s.reported_parent UNION SELECT p.span_id,p.parent_span_id FROM spans p JOIN ancestors a ON p.span_id=a.parent_span_id WHERE p.project_id=s.project_id AND p.trace_id=s.trace_id) SELECT 1 FROM ancestors WHERE span_id=s.span_id) ORDER BY s.trace_id,s.span_id LIMIT $2`
	rows, err := s.db.QueryContext(ctx, s.query(q), project, limit)
	if err != nil {
		return 0, dbError(ctx, err)
	}
	type candidate struct{ trace, span string }
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if err = rows.Scan(&c.trace, &c.span); err != nil {
			rows.Close()
			return 0, dbError(ctx, err)
		}
		candidates = append(candidates, c)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return 0, dbError(ctx, err)
	}
	if err = rows.Close(); err != nil {
		return 0, dbError(ctx, err)
	}
	var total int64
	for _, c := range candidates {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return total, dbError(ctx, err)
		}
		_, err = tx.ExecContext(ctx, s.query(`UPDATE traces SET started_at=started_at WHERE project_id=$1 AND trace_id=$2`), project, c.trace)
		if err != nil {
			tx.Rollback()
			return total, dbError(ctx, err)
		}
		q = `UPDATE spans SET parent_span_id=reported_parent WHERE project_id=$1 AND trace_id=$2 AND span_id=$3 AND parent_span_id IS NULL AND reported_parent IS NOT NULL AND EXISTS (SELECT 1 FROM spans p WHERE p.project_id=spans.project_id AND p.trace_id=spans.trace_id AND p.span_id=spans.reported_parent) AND NOT EXISTS (WITH RECURSIVE ancestors(span_id,parent_span_id) AS (SELECT p.span_id,p.parent_span_id FROM spans p WHERE p.project_id=spans.project_id AND p.trace_id=spans.trace_id AND p.span_id=spans.reported_parent UNION SELECT p.span_id,p.parent_span_id FROM spans p JOIN ancestors a ON p.span_id=a.parent_span_id WHERE p.project_id=spans.project_id AND p.trace_id=spans.trace_id) SELECT 1 FROM ancestors WHERE span_id=spans.span_id)`
		r, err := tx.ExecContext(ctx, s.query(q), project, c.trace, c.span)
		if err != nil {
			tx.Rollback()
			return total, dbError(ctx, err)
		}
		n, err := r.RowsAffected()
		if err != nil {
			tx.Rollback()
			return total, dbError(ctx, err)
		}
		if err = tx.Commit(); err != nil {
			return total, dbError(ctx, err)
		}
		total += n
	}
	return total, nil
}
