package ingestion

import (
	"context"
	"github.com/supremexxx/argOS/core/internal/authorization"
	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/privacy"
)

type Commit uint8

const (
	Created Commit = iota + 1
	PreviouslyCommitted
)

// UnitOfWork stores the filtered event, dedup receipt and job in one local transaction.
// A successful return asserts durable commit or a matching prior receipt within the project.
type UnitOfWork interface {
	StoreAndEnqueueScoped(context.Context, identity.Collector, privacy.Canonical) (Commit, error)
}
type Result struct{ EventID, Status, Reason string }
type IngestionService interface {
	Ingest(context.Context, identity.Collector, []privacy.Validated) ([]Result, error)
}
type Service struct {
	Access authorization.Authorizer
	Policy privacy.Policy
	Work   UnitOfWork
}

func (s Service) Ingest(ctx context.Context, c identity.Collector, batch []privacy.Validated) ([]Result, error) {
	if err := s.Access.Check(ctx, c, authorization.Ingest, authorization.Resource{Project: c.Project, Environment: c.Environment, Kind: "events"}); err != nil {
		return nil, platform.Public(err)
	}
	if len(batch) == 0 || len(batch) > 100 {
		return nil, platform.Validation
	}
	counts := map[string]int{}
	for _, e := range batch {
		counts[e.ID]++
	}
	results := make([]Result, 0, len(batch))
	for _, e := range batch {
		if ctx.Err() != nil {
			return results, platform.Deadline
		}
		if e.ID == "" || counts[e.ID] != 1 {
			continue
		}
		r := Result{EventID: e.ID, Status: "retryable"}
		clean, err := s.Policy.Filter(ctx, c.Project, e)
		if err != nil {
			if platform.Public(err) == platform.Validation {
				r.Status = "rejected_permanent"
				r.Reason = "invalid_event"
			}
		} else if clean.ID == e.ID && clean.Kind == e.Kind && ctx.Err() == nil {
			committed, err := s.Work.StoreAndEnqueueScoped(ctx, c, clean)
			switch {
			case err != nil && platform.Public(err) == platform.Conflict:
				r.Status = "rejected_permanent"
				r.Reason = "id_conflict"
			case err == nil && committed == Created:
				r.Status = "accepted"
			case err == nil && committed == PreviouslyCommitted:
				r.Status = "duplicate"
			}
		}
		results = append(results, r)
	}
	if ctx.Err() != nil {
		return results, platform.Deadline
	}
	return results, nil
}
