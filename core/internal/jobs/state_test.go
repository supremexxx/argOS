package jobs

import "testing"

func TestTransitions(t *testing.T) {
	allowed := map[State]map[Action]State{
		Pending:         {Claim: Running, Cancel: Cancelled},
		Running:         {Renew: Running, Complete: Succeeded, Retry: RetryWait, Expire: RetryWait, Reject: DeadLetter, Cancel: CancelRequested},
		RetryWait:       {Due: Pending, Cancel: Cancelled},
		CancelRequested: {Stop: Cancelled},
		DeadLetter:      {Replay: Pending},
	}
	states := []State{Pending, Running, RetryWait, Succeeded, DeadLetter, Cancelled, CancelRequested, "unknown"}
	actions := []Action{Claim, Renew, Complete, Retry, Due, Expire, Reject, Cancel, Stop, Replay, "unknown"}
	for _, state := range states {
		for _, action := range actions {
			got, err := Transition(state, action)
			want, ok := allowed[state][action]
			if ok && (err != nil || got != want) {
				t.Errorf("%s / %s: got %s, %v", state, action, got, err)
			}
			if !ok && (err == nil || got != state) {
				t.Errorf("%s / %s: unexpected transition to %s", state, action, got)
			}
		}
	}
}
