package identity_test

import (
	"context"
	"crypto/sha256"
	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
	"testing"
	"time"
)

type clock struct{ platform.SystemClock }

func (clock) Now() time.Time { return time.Unix(100, 0) }

type lookup func([32]byte) (identity.KeyRecord, error)

func (f lookup) Lookup(_ context.Context, k [32]byte) (identity.KeyRecord, error) { return f(k) }
func TestTrustedResolution(t *testing.T) {
	secret := []byte("synthetic-high-entropy-key")
	principal := identity.Collector{Project: "trusted", KeyID: "k"}
	for _, tc := range []struct {
		name            string
		until           int64
		revoked         bool
		lookupErr, want error
	}{
		{"valid", 101, false, nil, nil}, {"expired", 100, false, nil, platform.Unauthorized}, {"revoked", 101, true, nil, platform.Unauthorized}, {"missing", 101, false, platform.NotFound, platform.Unauthorized}, {"offline", 101, false, platform.Unavailable, platform.Unavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := identity.Resolver{Clock: clock{}, Index: lookup(func(hash [32]byte) (identity.KeyRecord, error) {
				if hash != sha256.Sum256(secret) {
					t.Fatal("lookup fingerprint mismatch")
				}
				return identity.KeyRecord{Collector: principal, Revoked: tc.revoked, Expires: time.Unix(tc.until, 0)}, tc.lookupErr
			})}
			got, err := r.Resolve(context.Background(), secret)
			if err != tc.want || got.Valid() != (err == nil) || (err == nil && got != principal) {
				t.Fatal(got, err)
			}
		})
	}
}
