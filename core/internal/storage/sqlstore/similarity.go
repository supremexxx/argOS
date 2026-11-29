package sqlstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"sort"

	"github.com/supremexxx/argOS/core/internal/grouping"
	"github.com/supremexxx/argOS/core/internal/platform"
)

type similarityEvent struct {
	Payload     grouping.ErrorPayload `json:"payload"`
	Application struct {
		Platform string `json:"platform"`
	} `json:"application"`
	SDK struct {
		Name string `json:"name"`
	} `json:"sdk"`
}

func (e similarityEvent) context() grouping.TechnicalContext {
	return grouping.TechnicalContext{Platform: e.Application.Platform, SDK: e.SDK.Name}
}

type SimilaritySearch struct {
	db             *sql.DB
	store          *JobStore
	typeExpression string
}
type SimilarIssue = grouping.SimilarIssue
type SimilarIssues = grouping.SimilarIssues

func NewSimilaritySearch(db *sql.DB, engine string) (*SimilaritySearch, error) {
	store, err := NewJobStore(db, engine)
	if err != nil {
		return nil, err
	}
	expr := "json_extract(p.body,'$.payload.type')"
	if engine == "postgres" {
		expr = "(p.body::jsonb #>> '{payload,type}')"
	}
	return &SimilaritySearch{db: db, store: store, typeExpression: expr}, nil
}

// Find returns ranked suggestions for an already grouped event. The caller must
// authorize access to project. It examines at most 500 candidate incidents and
// reports truncation. No issue associations are changed.
func (s *SimilaritySearch) Find(ctx context.Context, project platform.Project, eventID string, limit int) (SimilarIssues, error) {
	var output SimilarIssues
	if project == "" || eventID == "" || limit < 1 || limit > 50 {
		return output, platform.Validation
	}
	var source, sourceIssue string
	err := s.db.QueryRowContext(ctx, `SELECT p.body,o.issue_id FROM event_payloads p JOIN issue_occurrences o ON o.project_id=p.project_id AND o.event_id=p.event_id JOIN events e ON e.project_id=p.project_id AND e.event_id=p.event_id WHERE p.project_id=$1 AND p.event_id=$2 AND e.event_type IN ('error.exception','error.handled')`, project, eventID).Scan(&source, &sourceIssue)
	if err != nil {
		return output, dbError(ctx, err)
	}
	var target similarityEvent
	if json.Unmarshal([]byte(source), &target) != nil || target.Payload.Type == "" {
		return output, platform.Validation
	}
	q := `SELECT issue_id,body FROM (SELECT o.issue_id,p.body,ROW_NUMBER() OVER (PARTITION BY o.issue_id ORDER BY e.received_at DESC,e.event_id) AS rank FROM event_payloads p JOIN issue_occurrences o ON o.project_id=p.project_id AND o.event_id=p.event_id JOIN events e ON e.project_id=p.project_id AND e.event_id=p.event_id WHERE p.project_id=$1 AND ` + s.typeExpression + `=$2 AND o.issue_id<>$3 AND e.event_type IN ('error.exception','error.handled')) candidates WHERE rank=1 ORDER BY issue_id LIMIT 501`
	rows, err := s.db.QueryContext(ctx, s.store.query(q), project, target.Payload.Type, sourceIssue)
	if err != nil {
		return output, dbError(ctx, err)
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var id, body string
		if err = rows.Scan(&id, &body); err != nil {
			return SimilarIssues{}, dbError(ctx, err)
		}
		count++
		if count > 500 {
			output.Truncated = true
			break
		}
		var candidate similarityEvent
		if json.Unmarshal([]byte(body), &candidate) != nil {
			return SimilarIssues{}, platform.Internal
		}
		comparison, compatible := grouping.CompareWithContext(target.Payload, candidate.Payload, target.context(), candidate.context())
		if compatible && comparison.Classification != "distinct" {
			output.Matches = append(output.Matches, SimilarIssue{IssueID: id, Comparison: comparison})
		}
	}
	if err = rows.Err(); err != nil {
		return SimilarIssues{}, dbError(ctx, err)
	}
	if err = ctx.Err(); err != nil {
		return SimilarIssues{}, platform.Deadline
	}
	sort.Slice(output.Matches, func(i, j int) bool {
		if output.Matches[i].Comparison.Score == output.Matches[j].Comparison.Score {
			return output.Matches[i].IssueID < output.Matches[j].IssueID
		}
		return output.Matches[i].Comparison.Score > output.Matches[j].Comparison.Score
	})
	if len(output.Matches) > limit {
		output.Matches = output.Matches[:limit]
		output.Truncated = true
	}
	return output, nil
}
