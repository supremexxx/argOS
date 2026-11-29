package jobs

import "github.com/supremexxx/argOS/core/internal/platform"

// State is the durable lifecycle of a job.
type State string

const (
	Pending         State = "pending"
	Running         State = "running"
	RetryWait       State = "retry_wait"
	Succeeded       State = "succeeded"
	DeadLetter      State = "dead_letter"
	Cancelled       State = "cancelled"
	CancelRequested State = "cancel_requested"
)

type Action string

const (
	Claim    Action = "claim"
	Renew    Action = "renew"
	Complete Action = "complete"
	Retry    Action = "retry"
	Due      Action = "due"
	Expire   Action = "expire"
	Reject   Action = "reject"
	Cancel   Action = "cancel"
	Stop     Action = "stop"
	Replay   Action = "replay"
)

// Transition validates lifecycle edges. Callers must also enforce the relevant
// deadline, authorization, audit and lease conditions in their transaction.
func Transition(state State, action Action) (State, error) {
	switch state {
	case Pending:
		switch action {
		case Claim:
			return Running, nil
		case Cancel:
			return Cancelled, nil
		}
	case Running:
		switch action {
		case Renew:
			return Running, nil
		case Complete:
			return Succeeded, nil
		case Retry, Expire:
			return RetryWait, nil
		case Reject:
			return DeadLetter, nil
		case Cancel:
			return CancelRequested, nil
		}
	case RetryWait:
		switch action {
		case Due:
			return Pending, nil
		case Cancel:
			return Cancelled, nil
		}
	case CancelRequested:
		if action == Stop {
			return Cancelled, nil
		}
	case DeadLetter:
		if action == Replay {
			return Pending, nil
		}
	}
	return state, platform.Conflict
}
