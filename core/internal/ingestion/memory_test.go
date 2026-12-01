package ingestion_test

import (
	"runtime"
	"strings"
	"testing"

	"github.com/supremexxx/argOS/core/internal/contract"
	"github.com/supremexxx/argOS/core/internal/ingestion"
)

// Decoding a hostile envelope must cost memory in proportion to one event, with
// no diagnostics collected per invalid element.
func TestHostileEnvelopeMemory(t *testing.T) {
	validator, err := contract.New()
	if err != nil {
		t.Fatal(err)
	}
	zeros := "[" + strings.Repeat("0,", 120000) + "0]"
	event := `{"schema_version":"1.0","event_id":"8c7747e6-25a6-453a-ab31-b83d4287a422","event_type":"error.exception","timestamp":"2026-11-29T13:00:00Z","application":{"id":"a","release":"1","build":"1","platform":"web","environment":"test"},"sdk":{"name":"n","version":"1"},"payload":{"type":"E","message":"m","handled":false,"causes":` + zeros + `,"frames":[]}}`
	head := `{"schema_version":"1.0","envelope_id":"315c15cb-7421-430f-8d2f-cb94cd38f89c",`
	for name, body := range map[string]string{
		"invalid elements": head + `"events":[` + strings.Repeat(event+",", 19) + event + `]}`,
		"unused member":    head + `"filler":[` + strings.Repeat(zeros+",", 19) + zeros + `],"events":[` + event + `]}`,
		"events object":    head + `"events":{"a":[` + strings.Repeat(zeros+",", 19) + zeros + `]}}`,
	} {
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		envelope, err := ingestion.Decode(strings.NewReader(body), "identity", validator)
		runtime.ReadMemStats(&after)
		for _, decoded := range envelope.Events {
			if decoded.Rejection == "" {
				t.Fatal(name, "accepted")
			}
		}
		if (name == "events object") != (err != nil) {
			t.Fatal(name, err)
		}
		// Cumulative, not peak. The former validator allocated over 2 GiB here.
		if total := after.TotalAlloc - before.TotalAlloc; total > 400<<20 {
			t.Errorf("%s: %d MiB allocated for %d MiB", name, total>>20, len(body)>>20)
		} else {
			t.Logf("%s: %d MiB allocated for %d MiB", name, total>>20, len(body)>>20)
		}
	}
}
