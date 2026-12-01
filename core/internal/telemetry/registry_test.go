package telemetry

import (
	"strings"
	"testing"
)

func TestTextFormat(t *testing.T) {
	r := New()
	r.Add("argos_events_total", 1, "status", "accepted")
	r.Add("argos_events_total", 2, "status", "accepted")
	r.Add("argos_events_total", 1, "status", "duplicate")
	r.Set("argos_jobs", 4, "state", "pending")
	r.Set("argos_jobs", 3, "state", "pending")
	var out strings.Builder
	if err := r.Write(&out); err != nil {
		t.Fatal(err)
	}
	want := "# TYPE argos_events_total counter\nargos_events_total{status=\"accepted\"} 3\nargos_events_total{status=\"duplicate\"} 1\n# TYPE argos_jobs gauge\nargos_jobs{state=\"pending\"} 3\n"
	if out.String() != want {
		t.Fatal(out.String())
	}
}
