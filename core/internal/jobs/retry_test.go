package jobs

import (
	"errors"
	"math"
	"testing"
	"time"
)

func TestRetryDelay(t *testing.T) {
	p := DefaultRetryPolicy
	lower := func(int64) (int64, error) { return 0, nil }
	upper := func(n int64) (int64, error) { return n - 1, nil }
	for _, tc := range []struct {
		attempt   int
		low, high time.Duration
	}{
		{1, time.Second, 2 * time.Second}, {2, 2 * time.Second, 4 * time.Second}, {8, 128 * time.Second, 256 * time.Second}, {9, 150 * time.Second, 300 * time.Second}, {math.MaxInt, 150 * time.Second, 300 * time.Second},
	} {
		a, e := p.Delay(tc.attempt, lower)
		if e != nil || a != tc.low {
			t.Errorf("attempt %d minimum %v %v", tc.attempt, a, e)
		}
		b, e := p.Delay(tc.attempt, upper)
		if e != nil || b != tc.high {
			t.Errorf("attempt %d maximum %v %v", tc.attempt, b, e)
		}
	}
	if _, err := p.Delay(0, lower); err == nil {
		t.Error("zero attempt accepted")
	}
	if _, err := (RetryPolicy{Base: time.Second, Max: time.Millisecond, MaxAttempts: 1}).Delay(1, lower); err == nil {
		t.Error("invalid cap accepted")
	}
	if _, err := p.Delay(1, func(n int64) (int64, error) { return n, nil }); err == nil {
		t.Error("invalid random value accepted")
	}
	failure := errors.New("random failed")
	if _, err := p.Delay(1, func(int64) (int64, error) { return 0, failure }); !errors.Is(err, failure) {
		t.Fatal(err)
	}
}
