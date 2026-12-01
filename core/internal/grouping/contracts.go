package grouping

import (
	"context"
	"github.com/supremexxx/argOS/core/internal/platform"
)

type Occurrence struct {
	Project              platform.Project
	EventID, RuleVersion string
}
type Association struct {
	Occurrence
	IssueID, AuditID string
}

// Reconcile produces the one active association and whether it needs an
// audited write. The adapter locks the existing association and persists both
// the replacement and audit entry atomically.
func Reconcile(old *Association, next Association) (Association, bool, error) {
	if next.Project == "" || next.EventID == "" || next.RuleVersion == "" || next.IssueID == "" || next.AuditID == "" {
		return Association{}, false, platform.Validation
	}
	if old != nil {
		if old.Project != next.Project || old.EventID != next.EventID {
			return Association{}, false, platform.Conflict
		}
		if old.RuleVersion == next.RuleVersion && old.IssueID == next.IssueID {
			return *old, false, nil
		}
		if old.AuditID == next.AuditID {
			return Association{}, false, platform.Conflict
		}
	}
	return next, true, nil
}

// Associate enforces one active association per occurrence and audits any reconciliation atomically.
type Service interface {
	Associate(context.Context, Occurrence) (Association, error)
}

// Issue is the project-scoped incident metadata returned after authorization.
type Issue struct {
	ID        string `json:"issue_id"`
	Status    string `json:"status"`
	UpdatedAt int64  `json:"updated_at"`
}

// IssueSummary is one row of an incident list. An incident whose events have
// expired has no latest event.
type IssueSummary struct {
	ID          string `json:"issue_id"`
	Status      string `json:"status"`
	UpdatedAt   int64  `json:"updated_at"`
	Occurrences int64  `json:"occurrences"`
	LatestEvent string `json:"latest_event_id,omitempty"`
	// Type and Title describe the latest event, for callers who may read events.
	Type  string `json:"event_type,omitempty"`
	Title string `json:"title,omitempty"`
}
type IssueQuery struct {
	Project        platform.Project
	Status, Cursor string
	Limit          int
	Describe       bool
}
type IssuePage struct {
	Issues []IssueSummary `json:"issues"`
	Next   string         `json:"next_cursor,omitempty"`
}
