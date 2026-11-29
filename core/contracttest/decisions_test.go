package contracttest

import (
	"github.com/supremexxx/argOS/core/internal/alerting"
	"github.com/supremexxx/argOS/core/internal/grouping"
	"github.com/supremexxx/argOS/core/internal/platform"
	"testing"
	"time"
)

func TestAuditedOccurrence(t *testing.T) {
	next := grouping.Association{Occurrence: grouping.Occurrence{Project: "a", EventID: "e", RuleVersion: "v1"}, IssueID: "i", AuditID: "audit"}
	old, changed, err := grouping.Reconcile(nil, next)
	if err != nil || !changed {
		t.Fatal(old, changed, err)
	}
	next.AuditID = "new"
	same, changed, err := grouping.Reconcile(&old, next)
	if err != nil || changed || same != old {
		t.Fatal(same, err)
	}
	next.IssueID = "other"
	replaced, changed, err := grouping.Reconcile(&old, next)
	if err != nil || !changed || replaced != next {
		t.Fatal(replaced, err)
	}
	next.Project = "b"
	if _, _, err := grouping.Reconcile(&old, next); err != platform.Conflict {
		t.Fatal(err)
	}
}
func TestDeterministicOutboxKey(t *testing.T) {
	w := alerting.Window{Project: "p", RuleID: "latency", Version: "v1", PreviousState: "ok", Start: time.Unix(0, 0), End: time.Unix(10, 0)}
	a, err := w.TransitionTo("firing")
	if err != nil || a.OutboxKey == "" {
		t.Fatal(a, err)
	}
	w.Start = w.Start.In(time.FixedZone("offset", 3600))
	b, err := w.TransitionTo("firing")
	if err != nil || a != b {
		t.Fatal(b, err)
	}
	noop, err := w.TransitionTo("ok")
	if err != nil || noop.OutboxKey != "" {
		t.Fatal(noop, err)
	}
	w.Version = "v2"
	other, err := w.TransitionTo("firing")
	if err != nil || other.OutboxKey == a.OutboxKey {
		t.Fatal(other, err)
	}
}
