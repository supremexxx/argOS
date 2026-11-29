package identity

import (
	"context"
	"crypto/sha256"
	"github.com/supremexxx/argOS/core/internal/platform"
	"time"
)

// Collector is built by the trusted key resolver, never decoded from client telemetry.
type Collector struct {
	Project     platform.Project
	KeyID       string
	Environment string
}

func (c Collector) Valid() bool { return c.Project != "" && c.KeyID != "" }

// Resolve must reject expired or revoked keys; discard the presented secret after lookup.
type KeyResolver interface {
	Resolve(context.Context, []byte) (Collector, error)
}

// Principals come only from server-side identity resolution. Collection keys
// carry no management permissions.
type Principal interface{ serverPrincipal() }

func (Collector) serverPrincipal() {}

type Member struct {
	UserID         string
	CredentialID   string
	OrganizationID string
	SessionID      string
}

func (Member) serverPrincipal() {}

type KeyRecord struct {
	Collector Collector
	Expires   time.Time
	Revoked   bool
}
type KeyIndex interface {
	Lookup(context.Context, [32]byte) (KeyRecord, error)
}
type Resolver struct {
	Index KeyIndex
	Clock platform.Clock
}

func (r Resolver) Resolve(ctx context.Context, secret []byte) (Collector, error) {
	var zero Collector
	if ctx.Err() != nil {
		return zero, platform.Deadline
	}
	if len(secret) == 0 {
		return zero, platform.Unauthorized
	}
	row, err := r.Index.Lookup(ctx, sha256.Sum256(secret))
	if ctx.Err() != nil {
		return zero, platform.Deadline
	}
	if err != nil {
		code := platform.Public(err)
		if code == platform.NotFound {
			return zero, platform.Unauthorized
		}
		return zero, code
	}
	if !row.Collector.Valid() || row.Revoked || (!row.Expires.IsZero() && !r.Clock.Now().Before(row.Expires)) {
		return zero, platform.Unauthorized
	}
	return row.Collector, nil
}

// SessionSecrets are returned once to the authenticated session client.
type SessionSecrets struct {
	Session, CSRF string
	ExpiresAt     time.Time
}
