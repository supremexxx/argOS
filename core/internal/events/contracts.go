package events

import (
	"context"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/privacy"
)

type Query struct {
	Project      platform.Project
	Kind, Cursor string
	Limit        int
}
type Page struct {
	Events []privacy.Canonical
	Next   string
}

// Repository reads filtered events in stable (received time, event ID) order after authorization.
type Repository interface {
	Get(context.Context, platform.Project, string) (privacy.Canonical, error)
	List(context.Context, Query) (Page, error)
}
