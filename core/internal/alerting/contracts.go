package alerting

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/supremexxx/argOS/core/internal/platform"
	"time"
)

type Window struct {
	Project                                   platform.Project
	RuleID, Version, PreviousState, Aggregate string
	Start, End                                time.Time
}
type Transition struct{ State, OutboxKey string }

// TransitionTo constructs the outbox identity for the evaluated state, binding
// it to the scoped rule revision and window rather than evaluation wall time.
func (w Window) TransitionTo(state string) (Transition, error) {
	if w.Project == "" || w.RuleID == "" || w.Version == "" || w.Start.IsZero() || !w.End.After(w.Start) || state == "" {
		return Transition{}, platform.Validation
	}
	tr := Transition{State: state}
	if state == w.PreviousState {
		return tr, nil
	}
	payload, _ := json.Marshal([]string{string(w.Project), w.RuleID, w.Version, w.Start.UTC().Format(time.RFC3339Nano), w.End.UTC().Format(time.RFC3339Nano), w.PreviousState, state})
	hash := sha256.Sum256(payload)
	tr.OutboxKey = hex.EncodeToString(hash[:])
	return tr, nil
}

// Decide is deterministic for a closed window and version. Apply commits the
// transition and its uniquely keyed notification outbox record together.
type Evaluator interface {
	Decide(Window) (Transition, error)
	Apply(context.Context, Window, Transition) error
}
