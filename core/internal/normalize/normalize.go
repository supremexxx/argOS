// Package normalize maps filtered events of every family to one versioned model
// of measurements. It never reads unfiltered data.
package normalize

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/supremexxx/argOS/core/internal/platform"
)

// Version of the normalized model.
const Version = 1

const maxValueBytes = 128

// redacted is the marker the privacy policy stores instead of a filtered label.
const redacted = "[redacted]"

// Measure is one value contributed by an event to a series.
type Measure struct {
	Metric, Unit string
	Value        float64
	Dimensions   map[string]string
}

var (
	uuidSegment = regexp.MustCompile(`^[0-9a-fA-F]{8}(?:-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)
	hexSegment  = regexp.MustCompile(`^[0-9a-fA-F]{8,}$`)
)

func identifier(segment string) bool {
	digits := 0
	for _, c := range segment {
		if unicode.IsDigit(c) {
			digits++
		}
	}
	switch {
	case segment == "":
		return false
	case digits == len(segment), uuidSegment.MatchString(segment):
		return true
	case digits > 0 && hexSegment.MatchString(segment):
		return true
	case strings.Contains(segment, "@"), len(segment) > 48:
		return true
	// Short versions such as v2 stay; long mixed tokens are identifiers.
	default:
		return len(segment) >= 8 && digits >= 4
	}
}

// Route replaces the variable segments of a filtered route with {id}.
func Route(path string) string {
	segments := strings.Split(path, "/")
	for i, segment := range segments {
		if identifier(segment) {
			segments[i] = "{id}"
		}
	}
	return strings.Join(segments, "/")
}

func bounded(s string) string {
	if len(s) <= maxValueBytes {
		return s
	}
	cut := maxValueBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

type event struct {
	Type        string `json:"event_type"`
	Application struct {
		Platform    string `json:"platform"`
		Release     string `json:"release"`
		Environment string `json:"environment"`
	} `json:"application"`
	Payload struct {
		Method   string   `json:"method"`
		Route    string   `json:"route"`
		Status   *float64 `json:"status_code"`
		Duration *float64 `json:"duration_ms"`
		Name     string   `json:"name"`
		Outcome  string   `json:"status"`
		Metric   string   `json:"metric"`
		Unit     string   `json:"unit"`
		Value    *float64 `json:"value"`
	} `json:"payload"`
}

// Measures returns the count of one event and the measurements of network,
// span and performance events. Absent fields become no dimension.
func Measures(body []byte) ([]Measure, error) {
	var e event
	// Payload fields vary by family: a field of another shape is ignored.
	if err := json.Unmarshal(body, &e); err != nil {
		if _, typed := err.(*json.UnmarshalTypeError); !typed {
			return nil, platform.Validation
		}
	}
	if e.Type == "" || len(e.Type) > 64 {
		return nil, platform.Validation
	}
	dimensions := func(extra map[string]string) map[string]string {
		out := map[string]string{}
		for key, value := range map[string]string{"platform": e.Application.Platform, "release": e.Application.Release, "environment": e.Application.Environment} {
			if value != "" {
				out[key] = bounded(value)
			}
		}
		for key, value := range extra {
			if value != "" {
				out[key] = bounded(value)
			}
		}
		return out
	}
	measures := []Measure{{Metric: "events", Unit: "1", Value: 1, Dimensions: dimensions(map[string]string{"event_type": e.Type})}}
	family, name, _ := strings.Cut(e.Type, ".")
	switch {
	case family == "network" && e.Payload.Duration != nil:
		outcome := "failure"
		if e.Payload.Status != nil && *e.Payload.Status >= 100 && *e.Payload.Status < 600 {
			outcome = string(rune('0'+int(*e.Payload.Status)/100)) + "xx"
		}
		measures = append(measures, Measure{Metric: "network.duration", Unit: "ms", Value: *e.Payload.Duration, Dimensions: dimensions(map[string]string{"method": e.Payload.Method, "route": Route(e.Payload.Route), "outcome": outcome})})
	case e.Type == "trace.span" && e.Payload.Duration != nil:
		measures = append(measures, Measure{Metric: "span.duration", Unit: "ms", Value: *e.Payload.Duration, Dimensions: dimensions(map[string]string{"name": e.Payload.Name, "status": e.Payload.Outcome})})
	// Without its name and unit a value cannot share a series with others.
	case family == "performance" && e.Payload.Value != nil && e.Payload.Unit != "" && e.Payload.Unit != redacted && e.Payload.Metric != redacted:
		measures = append(measures, Measure{Metric: "performance." + name, Unit: bounded(e.Payload.Unit), Value: *e.Payload.Value, Dimensions: dimensions(map[string]string{"metric": e.Payload.Metric})})
	}
	return measures, nil
}
