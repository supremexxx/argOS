package sqlstore

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/supremexxx/argOS/core/internal/grouping"
	"github.com/supremexxx/argOS/core/internal/platform"
)

type issuePosition struct {
	Project platform.Project
	Status  string
	Updated int64
	ID      string
}

// Issue cursors are signed in their own domain, so they cannot page events.
func issueDomain(data []byte) []byte { return append([]byte("issues\x00"), data...) }

func (s *Store) issueMAC(data []byte) []byte { return s.mac(issueDomain(data)) }

// ListIssues returns incidents of a project, most recently updated first. The
// caller authorizes the project. An incident updated between two pages can
// appear again or be skipped.
func (s *Store) ListIssues(ctx context.Context, q grouping.IssueQuery) (grouping.IssuePage, error) {
	page := grouping.IssuePage{Issues: []grouping.IssueSummary{}}
	if q.Project == "" || q.Limit < 1 || q.Limit > 100 || len(q.Cursor) > 4096 {
		return page, platform.Validation
	}
	var after issuePosition
	if q.Cursor != "" {
		a, b, ok := strings.Cut(q.Cursor, ".")
		data, err := encoding.Strict().DecodeString(a)
		signature, e := encoding.Strict().DecodeString(b)
		if !ok || err != nil || e != nil || !s.signed(issueDomain(data), signature) || json.Unmarshal(data, &after) != nil || after.Project != q.Project || after.Status != q.Status || after.ID == "" {
			return page, platform.Validation
		}
	}
	rows, err := s.db.QueryContext(ctx, `SELECT issue_id,status,updated_at FROM issues WHERE project_id=$1 AND (status=$2 OR $2='')
 AND ($3=0 OR updated_at<$4 OR (updated_at=$4 AND issue_id>$5)) ORDER BY updated_at DESC,issue_id LIMIT $6`, q.Project, q.Status, boolInt(q.Cursor != ""), after.Updated, afterID(after.ID), q.Limit+1)
	if err != nil {
		return page, dbError(ctx, err)
	}
	defer rows.Close()
	more := false
	for rows.Next() {
		if len(page.Issues) == q.Limit {
			more = true
			break
		}
		var item grouping.IssueSummary
		if err = rows.Scan(&item.ID, &item.Status, &item.UpdatedAt); err != nil {
			return grouping.IssuePage{}, dbError(ctx, err)
		}
		page.Issues = append(page.Issues, item)
	}
	if err = rows.Err(); err != nil {
		return grouping.IssuePage{}, dbError(ctx, err)
	}
	if err = rows.Close(); err != nil {
		return grouping.IssuePage{}, dbError(ctx, err)
	}
	if more {
		last := page.Issues[len(page.Issues)-1]
		data, _ := json.Marshal(issuePosition{Project: q.Project, Status: q.Status, Updated: last.UpdatedAt, ID: last.ID})
		page.Next = encoding.EncodeToString(data) + "." + encoding.EncodeToString(s.issueMAC(data))
	}
	if len(page.Issues) == 0 {
		return page, nil
	}
	// One pass over the page's occurrences gives their count and latest event.
	args := []any{q.Project}
	marks := make([]string, len(page.Issues))
	index := map[string]int{}
	for i, item := range page.Issues {
		marks[i] = fmt.Sprintf("$%d", i+2)
		args = append(args, item.ID)
		index[item.ID] = i
	}
	occurrences, err := s.db.QueryContext(ctx, `SELECT ranked.issue_id,ranked.event_id,ranked.total,ranked.event_type,p.body FROM (SELECT o.project_id,o.issue_id,o.event_id,e.event_type,COUNT(*) OVER (PARTITION BY o.issue_id) AS total,
 ROW_NUMBER() OVER (PARTITION BY o.issue_id ORDER BY e.received_at DESC,e.event_id) AS position
 FROM issue_occurrences o JOIN events e ON e.project_id=o.project_id AND e.event_id=o.event_id
 WHERE o.project_id=$1 AND o.issue_id IN (`+strings.Join(marks, ",")+`)) ranked JOIN event_payloads p ON p.project_id=ranked.project_id AND p.event_id=ranked.event_id WHERE ranked.position=1`, args...)
	if err != nil {
		return grouping.IssuePage{}, dbError(ctx, err)
	}
	defer occurrences.Close()
	for occurrences.Next() {
		var id, event, kind, body string
		var total int64
		if err = occurrences.Scan(&id, &event, &total, &kind, &body); err != nil {
			return grouping.IssuePage{}, dbError(ctx, err)
		}
		i, known := index[id]
		if !known {
			return grouping.IssuePage{}, platform.Internal
		}
		page.Issues[i].LatestEvent, page.Issues[i].Occurrences = event, total
		if q.Describe {
			page.Issues[i].Type, page.Issues[i].Title = kind, title(body)
		}
	}
	if err = occurrences.Err(); err != nil {
		return grouping.IssuePage{}, dbError(ctx, err)
	}
	return page, nil
}

// title is the filtered error type of an event, or its crash category.
func title(body string) string {
	var event struct {
		Payload struct {
			Type     string `json:"type"`
			Category string `json:"category"`
		} `json:"payload"`
	}
	if json.Unmarshal([]byte(body), &event) != nil {
		return ""
	}
	if event.Payload.Type != "" {
		return event.Payload.Type
	}
	return event.Payload.Category
}
