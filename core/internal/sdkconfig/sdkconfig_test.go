package sdkconfig

import (
	"strings"
	"testing"

	"github.com/supremexxx/argOS/core/internal/platform"
)

const id = "00000000-0000-4000-8000-000000000002"

func TestServesTheDocumentOfEachProject(t *testing.T) {
	got, err := Parse([]byte(`{"` + id + `":{"version":3,"modules":{"network":false,"hangs":false},"trace_sample_rate":0.25,"network_events_per_minute":60}}`))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"modules":{"hangs":false,"network":false},"network_events_per_minute":60,"schema_version":"1.0","trace_sample_rate":0.25,"version":3}`
	if string(got[platform.Project(id)]) != want {
		t.Fatalf("%s", got[platform.Project(id)])
	}
	minimal, err := Parse([]byte(`{"` + id + `":{"version":1}}`))
	if err != nil || string(minimal[platform.Project(id)]) != `{"schema_version":"1.0","version":1}` {
		t.Fatalf("%s %v", minimal[platform.Project(id)], err)
	}
	if empty, err := Parse([]byte(`{}`)); err != nil || len(empty) != 0 {
		t.Fatal(empty, err)
	}
}

func TestRefusesWhatCouldPassForASetting(t *testing.T) {
	for name, text := range map[string]string{
		"not an object":           `[]`,
		"null":                    `null`,
		"trailing text":           `{} {}`,
		"an uppercase project":    `{"AAAAAAAA-AAAA-4AAA-8AAA-AAAAAAAAAAAA":{"version":1}}`,
		"a project that is no ID": `{"x":{"version":1}}`,
		"no document":             `{"` + id + `":null}`,
		"no version":              `{"` + id + `":{}}`,
		"version zero":            `{"` + id + `":{"version":0}}`,
		"a huge version":          `{"` + id + `":{"version":2147483648}}`,
		"a fractional version":    `{"` + id + `":{"version":1.5}}`,
		"an unknown field":        `{"` + id + `":{"version":1,"destination":"https://x.test"}}`,
		"a module switched on":    `{"` + id + `":{"version":1,"modules":{"network":true}}}`,
		"an unknown module":       `{"` + id + `":{"version":1,"modules":{"sonar":false}}}`,
		"a module set to null":    `{"` + id + `":{"version":1,"modules":{"network":null}}}`,
		"modules as a list":       `{"` + id + `":{"version":1,"modules":["network"]}}`,
		"a rate above one":        `{"` + id + `":{"version":1,"trace_sample_rate":1.5}}`,
		"a negative rate":         `{"` + id + `":{"version":1,"trace_sample_rate":-0.1}}`,
		"a rate as text":          `{"` + id + `":{"version":1,"trace_sample_rate":"0.1"}}`,
		"no requests allowed":     `{"` + id + `":{"version":1,"network_events_per_minute":0}}`,
		"too many requests":       `{"` + id + `":{"version":1,"network_events_per_minute":6001}}`,
		"a document too large":    `{"` + id + `":{"version":1,"modules":{"` + strings.Repeat("a", 20000) + `":false}}}`,
	} {
		if _, err := Parse([]byte(text)); err == nil {
			t.Error(name)
		}
	}
	if _, err := Parse(make([]byte, maxFileBytes+1)); err == nil {
		t.Error("a file too large")
	}
}

func TestEveryModuleCanBeSwitchedOff(t *testing.T) {
	var members []string
	for _, name := range Modules {
		members = append(members, `"`+name+`":false`)
	}
	if _, err := Parse([]byte(`{"` + id + `":{"version":1,"modules":{` + strings.Join(members, ",") + `}}}`)); err != nil {
		t.Fatal(err)
	}
}
