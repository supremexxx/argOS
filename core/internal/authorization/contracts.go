package authorization

import (
	"context"
	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
)

type Action uint8

const (
	Ingest Action = iota + 1
	Read
)

type Resource struct {
	Project               platform.Project
	Kind, ID, Environment string
}

// Authorizer takes server-resolved principals and resource scopes only.
type Authorizer interface {
	Check(context.Context, identity.Principal, Action, Resource) error
}
type CollectionAccess struct{}

func (CollectionAccess) Check(ctx context.Context, principal identity.Principal, a Action, r Resource) error {
	if err := ctx.Err(); err != nil {
		return platform.Deadline
	}
	c, ok := principal.(identity.Collector)
	if !ok {
		return platform.Forbidden
	}
	if !c.Valid() {
		return platform.Unauthorized
	}
	if a != Ingest || c.Project != r.Project || (c.Environment != "" && c.Environment != r.Environment) || r.Kind != "events" {
		return platform.Forbidden
	}
	return nil
}
