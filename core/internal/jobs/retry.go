package jobs

import (
	"crypto/rand"
	"math/big"
	"time"

	"github.com/supremexxx/argOS/core/internal/platform"
)

// RetryPolicy uses equal jitter: half of the capped exponential delay plus a
// uniform random value in the remaining half. Durations have microsecond precision.
type RetryPolicy struct {
	Base        time.Duration
	Max         time.Duration
	MaxAttempts int
}

var DefaultRetryPolicy = RetryPolicy{Base: 2 * time.Second, Max: 300 * time.Second, MaxAttempts: 10}

// Delay returns a delay following the completed, one-based attempt. random
// returns an unbiased integer in [0, upper); it can be injected for tests.
func (p RetryPolicy) Delay(attempt int, random func(int64) (int64, error)) (time.Duration, error) {
	if attempt < 1 || p.MaxAttempts < 1 || p.Base < time.Microsecond || p.Max < p.Base || p.Max > 30*24*time.Hour || p.Base%time.Microsecond != 0 || p.Max%time.Microsecond != 0 || random == nil {
		return 0, platform.Validation
	}
	capMicros := p.Max.Microseconds()
	limit := p.Base.Microseconds()
	for i := 1; i < attempt && limit < capMicros; i++ {
		if limit > capMicros/2 {
			limit = capMicros
		} else {
			limit *= 2
		}
	}
	if limit > capMicros {
		limit = capMicros
	}
	floor := (limit + 1) / 2
	n, err := random(limit - floor + 1)
	if err != nil {
		return 0, err
	}
	if n < 0 || n >= limit-floor+1 {
		return 0, platform.Validation
	}
	return time.Duration(floor+n) * time.Microsecond, nil
}

// RandomJitter draws from the system random source.
func RandomJitter(upper int64) (int64, error) {
	if upper < 1 {
		return 0, platform.Validation
	}
	n, err := rand.Int(rand.Reader, big.NewInt(upper))
	if err != nil {
		return 0, err
	}
	return n.Int64(), nil
}
