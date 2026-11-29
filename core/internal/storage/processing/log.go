// Package processing holds transaction-safe event projections.
package processing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"time"

	"github.com/supremexxx/argOS/core/internal/jobs"
	"github.com/supremexxx/argOS/core/internal/platform"
)

// Log projects a filtered log event. Missing or malformed input is reported as
// permanent, and the original event remains available for diagnosis.
func Log(ctx context.Context, lease jobs.Lease) (func(context.Context, *sql.Tx) error, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	effect := func(ctx context.Context, tx *sql.Tx) error {
		var kind, body string
		var occurred int64
		err := tx.QueryRowContext(ctx, `SELECT e.event_type,p.body,e.occurred_at FROM events e JOIN event_payloads p ON e.project_id=p.project_id AND e.event_id=p.event_id WHERE e.project_id=$1 AND e.event_id=$2`, lease.Project, lease.JobID).Scan(&kind, &body, &occurred)
		if errors.Is(err, sql.ErrNoRows) {
			return platform.NotFound
		}
		if err != nil {
			return err
		}
		var event struct {
			Severity string          `json:"severity"`
			Payload  json.RawMessage `json:"payload"`
			TraceID  *string         `json:"trace_id"`
			SpanID   *string         `json:"span_id"`
		}
		if kind != "log.entry" || json.Unmarshal([]byte(body), &event) != nil || !json.Valid(event.Payload) || len(event.Payload) == 0 || event.Payload[0] != '{' {
			return platform.Validation
		}
		switch event.Severity {
		case "debug", "info", "warning", "error", "fatal":
		default:
			return platform.Validation
		}
		if event.TraceID != nil && (!regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(*event.TraceID) || *event.TraceID == "00000000000000000000000000000000") {
			return platform.Validation
		}
		if event.SpanID != nil && (!spanPattern.MatchString(*event.SpanID) || *event.SpanID == "0000000000000000") {
			return platform.Validation
		}
		// Log ID is the scoped source event ID, giving retries a stable identity.
		res, err := tx.ExecContext(ctx, `INSERT INTO logs(project_id,log_id,occurred_at,severity,body,reported_trace_id,reported_span_id) VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(project_id,log_id) DO NOTHING`, lease.Project, lease.JobID, occurred, event.Severity, string(event.Payload), event.TraceID, event.SpanID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			var oldTime int64
			var oldSeverity, oldBody string
			var oldTrace, oldSpan sql.NullString
			if err = tx.QueryRowContext(ctx, `SELECT occurred_at,severity,body,reported_trace_id,reported_span_id FROM logs WHERE project_id=$1 AND log_id=$2`, lease.Project, lease.JobID).Scan(&oldTime, &oldSeverity, &oldBody, &oldTrace, &oldSpan); err != nil {
				return err
			}
			if oldTime != occurred || oldSeverity != event.Severity || oldBody != string(event.Payload) || oldTrace.Valid != (event.TraceID != nil) || (oldTrace.Valid && oldTrace.String != *event.TraceID) || oldSpan.Valid != (event.SpanID != nil) || (oldSpan.Valid && oldSpan.String != *event.SpanID) {
				return platform.Conflict
			}
		}
		// Only resolve within this project. An absent trace remains reported.
		_, err = tx.ExecContext(ctx, `UPDATE logs SET trace_id=reported_trace_id WHERE project_id=$1 AND log_id=$2 AND trace_id IS NULL AND reported_trace_id IS NOT NULL AND EXISTS (SELECT 1 FROM traces t WHERE t.project_id=logs.project_id AND t.trace_id=logs.reported_trace_id)`, lease.Project, lease.JobID)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE events SET processed_at=COALESCE(processed_at,$1) WHERE project_id=$2 AND event_id=$3`, time.Now().UTC().UnixMicro(), lease.Project, lease.JobID)
		return err
	}
	return effect, false, nil
}
