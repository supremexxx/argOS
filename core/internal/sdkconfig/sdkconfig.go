// Package sdkconfig holds the remote configuration the ingestion server hands to
// the SDKs of each project. It can only switch modules off and lower limits: an
// SDK ignores whatever would widen what its application configured.
package sdkconfig

import (
	"bytes"
	"encoding/json"
	"regexp"

	"github.com/supremexxx/argOS/core/internal/platform"
)

// maxBytes bounds the file, and each document, as SDKs read at most 16 KiB.
const (
	maxFileBytes     = 1 << 20
	maxDocumentBytes = 16 * 1024
	maxProjects      = 10000
)

// Modules lists what a document may switch off, as the SDKs know them.
var Modules = []string{"network", "performance", "traces", "flows", "hangs", "diagnostics"}

type entry struct {
	Version                int              `json:"version"`
	Modules                map[string]*bool `json:"modules"`
	TraceSampleRate        *float64         `json:"trace_sample_rate"`
	NetworkEventsPerMinute *int             `json:"network_events_per_minute"`
}

var project = regexp.MustCompile(`^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// Parse reads a file that maps a lowercase project UUID to its document, and
// returns the body served to each project. Unknown fields, modules that are not
// switched off, versions and limits out of range are refused, so that a typo
// cannot pass for a setting.
func Parse(data []byte) (map[platform.Project][]byte, error) {
	if len(data) > maxFileBytes {
		return nil, platform.Validation
	}
	var file map[string]json.RawMessage
	if json.Unmarshal(data, &file) != nil || file == nil || len(file) > maxProjects {
		return nil, platform.Validation
	}
	known := map[string]bool{}
	for _, name := range Modules {
		known[name] = true
	}
	out := map[platform.Project][]byte{}
	for id, raw := range file {
		if !project.MatchString(id) {
			return nil, platform.Validation
		}
		var e entry
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&e) != nil || decoder.More() || e.Version < 1 || e.Version > 1<<31-1 {
			return nil, platform.Validation
		}
		if e.TraceSampleRate != nil && !(*e.TraceSampleRate >= 0 && *e.TraceSampleRate <= 1) {
			return nil, platform.Validation
		}
		if e.NetworkEventsPerMinute != nil && (*e.NetworkEventsPerMinute < 1 || *e.NetworkEventsPerMinute > 6000) {
			return nil, platform.Validation
		}
		for name, on := range e.Modules {
			// Only an explicit false switches a module off.
			if !known[name] || on == nil || *on {
				return nil, platform.Validation
			}
		}
		body, err := render(e)
		if err != nil || len(body) > maxDocumentBytes {
			return nil, platform.Validation
		}
		out[platform.Project(id)] = body
	}
	return out, nil
}

// render writes the document an SDK reads, with its schema version. The encoder
// orders keys, so that equal settings give equal bytes.
func render(e entry) ([]byte, error) {
	document := map[string]any{"schema_version": "1.0", "version": e.Version}
	if len(e.Modules) > 0 {
		off := map[string]bool{}
		for name := range e.Modules {
			off[name] = false
		}
		document["modules"] = off
	}
	if e.TraceSampleRate != nil {
		document["trace_sample_rate"] = *e.TraceSampleRate
	}
	if e.NetworkEventsPerMinute != nil {
		document["network_events_per_minute"] = *e.NetworkEventsPerMinute
	}
	return json.Marshal(document)
}
