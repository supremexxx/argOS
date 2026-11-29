package processing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"time"

	"github.com/supremexxx/argOS/core/internal/jobs"
	"github.com/supremexxx/argOS/core/internal/platform"
)

var tracePattern = regexp.MustCompile(`^[0-9a-f]{32}$`)
var spanPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)

// Span projects one validated trace.span event into its project-scoped trace.
// The source payload remains available for details not modeled in spans.
func Span(ctx context.Context, lease jobs.Lease) (func(context.Context, *sql.Tx) error, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	return func(ctx context.Context, tx *sql.Tx) error {
		var kind, body string
		var occurred int64
		err := tx.QueryRowContext(ctx, `SELECT e.event_type,p.body,e.occurred_at FROM events e JOIN event_payloads p ON e.project_id=p.project_id AND e.event_id=p.event_id WHERE e.project_id=$1 AND e.event_id=$2`, lease.Project, lease.JobID).Scan(&kind, &body, &occurred)
		if errors.Is(err, sql.ErrNoRows) {
			return platform.NotFound
		}
		if err != nil {
			return err
		}
		var e struct {
			Trace   string `json:"trace_id"`
			Span    string `json:"span_id"`
			Payload struct {
				Name     string   `json:"name"`
				Duration *float64 `json:"duration_ms"`
				Status   string   `json:"status"`
				Parent   *string  `json:"parent_span_id"`
			} `json:"payload"`
		}
		if json.Unmarshal([]byte(body), &e) != nil || kind != "trace.span" || !tracePattern.MatchString(e.Trace) || e.Trace == "00000000000000000000000000000000" || !spanPattern.MatchString(e.Span) || e.Span == "0000000000000000" || e.Payload.Name == "" || len(e.Payload.Name) > 128 || e.Payload.Duration == nil || *e.Payload.Duration < 0 || math.IsInf(*e.Payload.Duration, 0) || *e.Payload.Duration >= float64(math.MaxInt64)/1000 {
			return platform.Validation
		}
		if e.Payload.Status != "unset" && e.Payload.Status != "ok" && e.Payload.Status != "error" {
			return platform.Validation
		}
		if e.Payload.Parent != nil && (!spanPattern.MatchString(*e.Payload.Parent) || *e.Payload.Parent == "0000000000000000" || *e.Payload.Parent == e.Span) {
			return platform.Validation
		}
		micros := int64(math.Round(*e.Payload.Duration * 1000))
		traceKey := fmt.Sprintf("%s-%s-%s-%s-%s", e.Trace[:8], e.Trace[8:12], e.Trace[12:16], e.Trace[16:20], e.Trace[20:])
		_, err = tx.ExecContext(ctx, `INSERT INTO traces(project_id,trace_key,trace_id,started_at) VALUES($1,$2,$3,$4) ON CONFLICT(project_id,trace_id) DO UPDATE SET started_at=CASE WHEN excluded.started_at<traces.started_at THEN excluded.started_at ELSE traces.started_at END`, lease.Project, traceKey, e.Trace, occurred)
		if err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO spans(project_id,trace_id,span_id,started_at,duration_us,reported_parent) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(project_id,trace_id,span_id) DO NOTHING`, lease.Project, e.Trace, e.Span, occurred, micros, e.Payload.Parent)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			var start, duration int64
			var parent sql.NullString
			if err = tx.QueryRowContext(ctx, `SELECT started_at,duration_us,reported_parent FROM spans WHERE project_id=$1 AND trace_id=$2 AND span_id=$3`, lease.Project, e.Trace, e.Span).Scan(&start, &duration, &parent); err != nil {
				return err
			}
			if start != occurred || duration != micros || parent.Valid != (e.Payload.Parent != nil) || (parent.Valid && parent.String != *e.Payload.Parent) {
				return platform.Conflict
			}
		}
		result, err = tx.ExecContext(ctx, `INSERT INTO span_sources(project_id,event_id,trace_id,span_id) VALUES($1,$2,$3,$4) ON CONFLICT(project_id,event_id) DO NOTHING`, lease.Project, lease.JobID, e.Trace, e.Span)
		if err != nil {
			return err
		}
		n, err = result.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			var trace, span string
			if err = tx.QueryRowContext(ctx, `SELECT trace_id,span_id FROM span_sources WHERE project_id=$1 AND event_id=$2`, lease.Project, lease.JobID).Scan(&trace, &span); err != nil {
				return err
			}
			if trace != e.Trace || span != e.Span {
				return platform.Conflict
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE events SET processed_at=COALESCE(processed_at,$1) WHERE project_id=$2 AND event_id=$3`, time.Now().UTC().UnixMicro(), lease.Project, lease.JobID)
		return err
	}, false, nil
}
