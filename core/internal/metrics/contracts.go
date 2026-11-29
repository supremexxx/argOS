package metrics

import (
	"context"
	"github.com/supremexxx/argOS/core/internal/platform"
	"math"
)

type Sample struct {
	Project                      platform.Project
	IdempotencyKey, Series, Unit string
	Value, Coverage              float64
	Observed                     uint64
}

// PopulationCount is measured before detail sampling. Partial collection is
// explicit; the aggregator must never infer this count from Sample records.
type PopulationCount struct {
	Project                      platform.Project
	IdempotencyKey, Series, Unit string
	Count                        uint64
	Coverage                     float64
}

func (c PopulationCount) Validate() error {
	if c.Project == "" || c.IdempotencyKey == "" || c.Series == "" || c.Unit == "" || math.IsNaN(c.Coverage) || c.Coverage < 0 || c.Coverage > 1 {
		return platform.Validation
	}
	return nil
}

func (s Sample) Validate() error {
	if s.Project == "" || s.IdempotencyKey == "" || s.Series == "" || s.Unit == "" || math.IsNaN(s.Coverage) || s.Coverage < 0 || s.Coverage > 1 || math.IsNaN(s.Value) || math.IsInf(s.Value, 0) {
		return platform.Validation
	}
	return nil
}

// Record applies one effect per project/idempotency key and separates counts from sampled detail.
type Service interface {
	Record(context.Context, Sample) error
	RecordPopulation(context.Context, PopulationCount) error
}
