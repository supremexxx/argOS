// Package contract validates telemetry against the protocol's JSON Schema.
package contract

import (
	"bytes"
	_ "embed"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// A copy of protocol/schemas/v1; a test keeps the two identical.
//
//go:embed schema/telemetry-envelope.schema.json
var telemetrySchema []byte

const telemetryID = "urn:argos:protocol:v1"

// The schema is written for ECMAScript expressions. Those that RE2 cannot
// express are matched by hand; any other unsupported one stops the build of the
// validator.
var lookaheads = map[string]func(string) bool{
	`^(?!0{32}$)[0-9a-f]{32}$`: func(s string) bool { return nonZeroHex(s, 32) },
	`^(?!0{16}$)[0-9a-f]{16}$`: func(s string) bool { return nonZeroHex(s, 16) },
	`^/(?!/)[^?#\s\\]*$`:       Route,
}

func nonZeroHex(s string, size int) bool {
	if len(s) != size || strings.Count(s, "0") == size {
		return false
	}
	for _, c := range []byte(s) {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Route reports whether a path is an absolute route without query, fragment,
// backslash or ECMAScript whitespace.
func Route(s string) bool {
	if !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") {
		return false
	}
	for _, c := range s {
		switch {
		case c == '?', c == '#', c == '\\', c >= '\t' && c <= '\r', c == ' ', c == 0xa0, c == 0x1680,
			c >= 0x2000 && c <= 0x200a, c == 0x2028, c == 0x2029, c == 0x202f, c == 0x205f, c == 0x3000, c == 0xfeff:
			return false
		}
	}
	return true
}

type handMatched struct {
	pattern string
	match   func(string) bool
}

func (m handMatched) MatchString(s string) bool { return m.match(s) }
func (m handMatched) String() string            { return m.pattern }

func engine(pattern string) (jsonschema.Regexp, error) {
	if match, ok := lookaheads[pattern]; ok {
		return handMatched{pattern, match}, nil
	}
	return regexp.Compile(pattern)
}

var (
	uuidFormat = regexp.MustCompile(`^(?i:urn:uuid:)?[0-9a-fA-F]{8}-(?:[0-9a-fA-F]{4}-){3}[0-9a-fA-F]{12}$`)
	dateTime   = regexp.MustCompile(`^(\d{4})-(\d\d)-(\d\d)[tT](\d\d):(\d\d):(\d\d(?:\.\d+)?)(?:[zZ]|\+00:00)$`)
	decimal    = regexp.MustCompile(`^(0|[1-9][0-9]{0,19})$`)
)

// validDateTime follows the reference validator: a real calendar date, and a
// leap second only at the end of a UTC day.
func validDateTime(s string) bool {
	m := dateTime.FindStringSubmatch(s)
	if m == nil {
		return false
	}
	number := func(i int) int { n, _ := strconv.Atoi(m[i]); return n }
	year, month, day, hour, minute := number(1), number(2), number(3), number(4), number(5)
	second, err := strconv.ParseFloat(m[6], 64)
	days := []int{0, 31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}
	if err != nil || month < 1 || month > 12 || day < 1 {
		return false
	}
	if month == 2 && year%4 == 0 && (year%100 != 0 || year%400 == 0) {
		days[2] = 29
	}
	if day > days[month] {
		return false
	}
	if hour <= 23 && minute <= 59 && second < 60 {
		return true
	}
	return hour == 23 && minute == 59 && second < 61
}

func format(name string, check func(string) bool) *jsonschema.Format {
	return &jsonschema.Format{Name: name, Validate: func(value any) error {
		if s, ok := value.(string); ok && !check(s) {
			return errors.New("invalid " + name)
		}
		return nil
	}}
}

// Validator checks decoded JSON values, with numbers as float64.
type Validator struct{ batch, event *jsonschema.Schema }

// New compiles the validators once per process.
var New = sync.OnceValues(func() (*Validator, error) {
	document, err := jsonschema.UnmarshalJSON(bytes.NewReader(telemetrySchema))
	if err != nil {
		return nil, err
	}
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	compiler.UseRegexpEngine(engine)
	compiler.AssertFormat()
	for _, f := range []*jsonschema.Format{
		format("uuid", uuidFormat.MatchString),
		format("date-time", validDateTime),
		format("name-128-bytes", func(s string) bool { return len(s) <= 128 }),
		format("uint64-decimal", func(s string) bool {
			return decimal.MatchString(s) && (len(s) < 20 || s <= "18446744073709551615")
		}),
	} {
		compiler.RegisterFormat(f)
	}
	if err = compiler.AddResource(telemetryID, document); err != nil {
		return nil, err
	}
	batch, err := compiler.Compile(telemetryID + "#/$defs/batch")
	if err != nil {
		return nil, err
	}
	event, err := compiler.Compile(telemetryID + "#/$defs/event")
	if err != nil {
		return nil, err
	}
	return &Validator{batch: batch, event: event}, nil
})

// Batch checks the envelope without looking into its events.
func (v *Validator) Batch(value any) bool { return v.batch.Validate(value) == nil }

// Event checks one event, including that a span is not its own parent.
func (v *Validator) Event(value any) bool {
	if v.event.Validate(value) != nil {
		return false
	}
	object, _ := value.(map[string]any)
	if object["event_type"] != "trace.span" {
		return true
	}
	payload, _ := object["payload"].(map[string]any)
	parent, present := payload["parent_span_id"]
	return !present || parent != object["span_id"]
}
