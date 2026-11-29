package privacy

import (
	"context"
	"github.com/supremexxx/argOS/core/internal/platform"
)

// Validated is produced after FND-004 wire and schema checks. JSON can contain sensitive fields.
type Validated struct{ ID, Kind, JSON string }

// Canonical is filtered, deterministic JSON. Value strings make copies immutable.
type Canonical struct{ ID, Kind, JSON string }
type Policy interface {
	Filter(context.Context, platform.Project, Validated) (Canonical, error)
}
