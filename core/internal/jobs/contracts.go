package jobs

import (
	"context"
	"github.com/supremexxx/argOS/core/internal/platform"
	"time"
)

type Lease struct {
	Project      platform.Project
	JobID, Owner string
	Fence        uint64
	Attempt      int
	Until        time.Time
}

// Check must run against the stored lease and the storage clock within the same
// transaction as any effect. Expired or superseded leases cannot publish.
func (current Lease) Check(claim Lease, now time.Time) error {
	if current.Project == "" || current.JobID == "" || current.Owner == "" || current.Fence == 0 || claim.Project != current.Project || claim.JobID != current.JobID || claim.Owner != current.Owner || claim.Fence != current.Fence || !now.Before(current.Until) {
		return platform.Conflict
	}
	return nil
}

type Effect struct{ Key, FilteredJSON string }
type Repository interface {
	Claim(context.Context, platform.Project, string, time.Duration) (Lease, error)
	Renew(context.Context, Lease, time.Duration) (Lease, error)
	Complete(context.Context, Lease, Effect) error
	Fail(context.Context, Lease, platform.Code) error
}
