package privacy

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"regexp"
	"sort"
	"strings"
	"unicode/utf16"

	"github.com/supremexxx/argOS/core/internal/platform"
)

// Only the paths described here may reach storage. A checked field has a
// constrained type in the event schema, which is applied again to the output.
type kind int

const (
	checked kind = iota
	label
	hidden
	method
	address
	route
)

type object map[string]any
type list struct{ of any }

var (
	frame    = object{"function": label, "file": label, "module": label, "address": address, "raw": hidden, "line": checked, "column": checked}
	frames   = list{frame}
	failure  = object{"type": label, "message": hidden, "handled": checked, "frames": frames, "causes": list{object{"type": label, "message": hidden, "frames": frames}}}
	families = map[string]object{
		"error":       failure,
		"crash":       {"category": label, "source": label, "confidence": checked, "threads": list{object{"id": label, "frames": frames}}, "modules": list{object{"name": label, "build_id": label}}},
		"session":     {"state": checked, "end_reason": label},
		"lifecycle":   {"transition": checked},
		"navigation":  {"screen": label},
		"performance": {"metric": label, "value": checked, "unit": label, "method": label, "period_ms": checked, "coverage": checked},
		"network":     {"method": method, "route": route, "duration_ms": checked, "status_code": checked, "failure_category": label, "request_bytes": checked, "response_bytes": checked},
		"trace":       {"name": label, "duration_ms": checked, "status": checked, "parent_span_id": checked},
		"log":         {"category": label, "message": hidden},
		"flow":        {"instance_id": checked, "definition": label, "version": label, "step": label, "abandon_kind": checked},
		"custom":      {"name": label},
		"sdk":         {"name": label, "value": checked},
	}
	common = object{
		"schema_version": checked, "event_id": checked, "event_type": checked, "timestamp": checked,
		"sequence": checked, "severity": checked, "trace_id": checked, "span_id": checked, "session_id": checked,
		"application": object{"id": label, "release": label, "build": label, "platform": label, "environment": label},
		"sdk":         object{"name": label, "version": label},
	}
	methods       = map[string]bool{"GET": true, "POST": true, "PUT": true, "DELETE": true, "PATCH": true, "HEAD": true, "OPTIONS": true, "TRACE": true, "CONNECT": true}
	attributeKeys = []string{"phase", "source", "reason"}
	hexAddress    = regexp.MustCompile(`^0[xX][0-9a-fA-F]{1,16}$`)
	osVersion     = regexp.MustCompile(`^[0-9]{1,4}(\.[0-9]{1,6}){0,3}$`)
	deviceModel   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ,._()+-]{0,63}$`)
	// A project that lists "hex" under "build_ids" keeps any well formed build
	// identifier: a UUID, or 16 to 64 hexadecimal digits.
	buildID = regexp.MustCompile(`^(?:[0-9A-Fa-f]{8}(?:-[0-9A-Fa-f]{4}){3}-[0-9A-Fa-f]{12}|[0-9A-Fa-f]{16,64})$`)
	osNames = map[string]bool{"Android": true, "iOS": true, "iPadOS": true, "macOS": true, "tvOS": true, "visionOS": true, "watchOS": true}
	// Device context is off unless the catalog lists a field under "device". Its
	// values are open sets, so each one is held to a narrow format instead.
	deviceFields = map[string]func(string) bool{
		"os_name":    func(value string) bool { return osNames[value] },
		"os_version": osVersion.MatchString,
		"model":      deviceModel.MatchString,
	}
)

const (
	marker      = "[redacted]"
	hiddenRoute = "/[redacted]"
	filterLimit = 256 * 1024
	crumbPath   = "breadcrumbs[].name"
	devicePath  = "device"
	buildPath   = "payload.modules[].build_id"
	buildsPath  = "build_ids"
)

// Catalog lists the exact values a project may keep at specific paths. It comes
// from trusted server configuration and is never learned from events.
type Catalog map[string]map[string]bool

func paths(rule any, path string, add func(string)) {
	switch r := rule.(type) {
	case kind:
		if r == label || r == route {
			add(path)
		}
	case list:
		paths(r.of, path+"[]", add)
	case object:
		for key, child := range r {
			next := key
			if path != "" {
				next = path + "." + key
			}
			paths(child, next, add)
		}
	}
}

// CatalogPaths returns every path a catalog can open.
func CatalogPaths() []string {
	found := map[string]bool{crumbPath: true, devicePath: true, buildsPath: true}
	add := func(path string) { found[path] = true }
	paths(common, "", add)
	for _, payload := range families {
		paths(payload, "payload", add)
	}
	for _, key := range attributeKeys {
		add("attributes." + key)
	}
	out := make([]string, 0, len(found))
	for path := range found {
		out = append(out, path)
	}
	sort.Strings(out)
	return out
}

// Catalogs reads one catalog per lowercase project UUID. Unknown paths are
// refused so that a typing mistake cannot go unnoticed.
func Catalogs(data []byte) (map[platform.Project]Catalog, error) {
	var file map[string]map[string][]string
	if json.Unmarshal(data, &file) != nil || file == nil {
		return nil, platform.Validation
	}
	known := map[string]bool{}
	for _, path := range CatalogPaths() {
		known[path] = true
	}
	project := regexp.MustCompile(`^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
	out := map[platform.Project]Catalog{}
	for id, entries := range file {
		if !project.MatchString(id) || entries == nil {
			return nil, platform.Validation
		}
		catalog := Catalog{}
		for path, values := range entries {
			if !known[path] || values == nil || len(values) > 100 {
				return nil, platform.Validation
			}
			catalog[path] = map[string]bool{}
			for _, value := range values {
				if len(value) > 128 || path == devicePath && deviceFields[value] == nil || path == buildsPath && value != "hex" {
					return nil, platform.Validation
				}
				catalog[path][value] = true
			}
		}
		out[platform.Project(id)] = catalog
	}
	return out, nil
}

// Filter applies each project's catalog. A project without one keeps nothing
// but structural fields. Check validates the filtered event again.
type Filtering struct {
	Catalogs map[platform.Project]Catalog
	Check    func(any) bool
}

var _ Policy = Filtering{}

type projection struct {
	catalog Catalog
	nodes   int
}

func units(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

func (p *projection) project(input, rule any, path string) (any, bool) {
	p.nodes++
	if p.nodes > filterLimit || input == nil {
		return nil, false
	}
	switch r := rule.(type) {
	case list:
		items, ok := input.([]any)
		if !ok || len(items) > filterLimit/2 {
			return nil, false
		}
		out := make([]any, 0, len(items))
		for _, item := range items {
			value, ok := p.project(item, r.of, path+"[]")
			if !ok {
				return nil, false
			}
			out = append(out, value)
		}
		return out, true
	case object:
		fields, ok := input.(map[string]any)
		if !ok {
			return nil, false
		}
		out := map[string]any{}
		for key, child := range r {
			value, present := fields[key]
			if !present {
				continue
			}
			next := key
			if path != "" {
				next = path + "." + key
			}
			clean, ok := p.project(value, child, next)
			if !ok {
				return nil, false
			}
			out[key] = clean
		}
		return out, true
	}
	if rule == checked {
		switch value := input.(type) {
		case bool:
			return value, true
		case float64:
			return value, !math.IsInf(value, 0) && !math.IsNaN(value)
		case string:
			return value, units(value) <= filterLimit
		}
		return nil, false
	}
	text, ok := input.(string)
	if !ok {
		return nil, false
	}
	switch rule {
	case hidden:
		return marker, true
	case method:
		if methods[text] {
			return text, true
		}
		return "OTHER", true
	case address:
		if hexAddress.MatchString(text) {
			return text, true
		}
		return marker, true
	case route:
		if cut := strings.IndexAny(text, "?#"); cut >= 0 {
			text = text[:cut]
		}
		if isRoute(text) && p.catalog[path][text] {
			return text, true
		}
		return hiddenRoute, true
	}
	if p.catalog[path][text] || path == buildPath && p.catalog[buildsPath]["hex"] && buildID.MatchString(text) {
		return text, true
	}
	return marker, true
}

func isRoute(s string) bool {
	return strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "//") && !strings.ContainsFunc(s, func(c rune) bool {
		return c == '?' || c == '#' || c == '\\' || (c >= '\t' && c <= '\r') || c == ' ' || c == 0xa0 || c == 0x1680 ||
			(c >= 0x2000 && c <= 0x200a) || c == 0x2028 || c == 0x2029 || c == 0x202f || c == 0x205f || c == 0x3000 || c == 0xfeff
	})
}

func (p *projection) event(event map[string]any) (map[string]any, bool) {
	name, ok := event["event_type"].(string)
	if !ok || units(name) > 64 {
		return nil, false
	}
	family, _, _ := strings.Cut(name, ".")
	payload, known := families[family]
	if !known {
		return nil, false
	}
	rules := object{"payload": payload}
	for key, rule := range common {
		rules[key] = rule
	}
	projected, ok := p.project(event, rules, "")
	if !ok {
		return nil, false
	}
	clean := projected.(map[string]any)
	if value, present := event["attributes"]; present {
		attributes, ok := value.(map[string]any)
		if !ok {
			return nil, false
		}
		kept := map[string]any{}
		for _, key := range attributeKeys {
			if text, ok := attributes[key].(string); ok && p.catalog["attributes."+key][text] {
				kept[key] = text
			}
		}
		if len(kept) > 0 {
			clean["attributes"] = kept
		}
	}
	if value, present := event["breadcrumbs"]; present {
		crumbs, ok := value.([]any)
		if !ok || len(crumbs) > 100 {
			return nil, false
		}
		var kept []any
		for _, crumb := range crumbs {
			var name any
			switch fields := crumb.(type) {
			case map[string]any:
				name = fields["name"]
			case []any:
			default:
				return nil, false
			}
			if text, ok := name.(string); ok && p.catalog[crumbPath][text] {
				kept = append(kept, map[string]any{"name": text})
			}
		}
		if len(kept) > 0 {
			clean["breadcrumbs"] = kept
		}
	}
	if device, ok := event[devicePath].(map[string]any); ok {
		kept := map[string]any{}
		for key, valid := range deviceFields {
			// A value outside its format is left out; it never rejects the event.
			if text, ok := device[key].(string); ok && p.catalog[devicePath][key] && valid(text) {
				kept[key] = text
			}
		}
		if len(kept) > 0 {
			clean[devicePath] = kept
		}
	}
	return clean, true
}

// Filter returns the canonical form of an event, or Validation when it cannot be
// stored.
func (f Filtering) Filter(ctx context.Context, project platform.Project, event Validated) (Canonical, error) {
	var empty Canonical
	if ctx.Err() != nil {
		return empty, platform.Deadline
	}
	if f.Check == nil {
		return empty, platform.Internal
	}
	var decoded map[string]any
	if json.Unmarshal([]byte(event.JSON), &decoded) != nil {
		return empty, platform.Validation
	}
	p := &projection{catalog: f.Catalogs[project]}
	clean, ok := p.event(decoded)
	if !ok || !f.Check(clean) {
		return empty, platform.Validation
	}
	var out bytes.Buffer
	if err := canonical(&out, clean); err != nil {
		return empty, err
	}
	if out.Len() > filterLimit {
		return empty, platform.Validation
	}
	id, _ := clean["event_id"].(string)
	name, _ := clean["event_type"].(string)
	return Canonical{ID: id, Kind: name, JSON: out.String()}, nil
}

// canonical writes sorted, compact JSON with the string and number spellings of
// ECMAScript, so that a retried event keeps the same digest whichever server
// received it first.
func canonical(out *bytes.Buffer, value any) error {
	switch v := value.(type) {
	case map[string]any:
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		out.WriteByte('{')
		for i, key := range keys {
			if i > 0 {
				out.WriteByte(',')
			}
			quote(out, key)
			out.WriteByte(':')
			if err := canonical(out, v[key]); err != nil {
				return err
			}
		}
		out.WriteByte('}')
	case []any:
		out.WriteByte('[')
		for i, item := range v {
			if i > 0 {
				out.WriteByte(',')
			}
			if err := canonical(out, item); err != nil {
				return err
			}
		}
		out.WriteByte(']')
	case string:
		quote(out, v)
	case bool:
		if v {
			out.WriteString("true")
		} else {
			out.WriteString("false")
		}
	case float64:
		if v == 0 {
			out.WriteByte('0')
			return nil
		}
		// encoding/json formats floating-point numbers as ECMAScript does.
		number, err := json.Marshal(v)
		if err != nil {
			return platform.Validation
		}
		out.Write(number)
	default:
		return platform.Internal
	}
	return nil
}

func quote(out *bytes.Buffer, s string) {
	const digits = "0123456789abcdef"
	out.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"', '\\':
			out.WriteByte('\\')
			out.WriteRune(r)
		case '\b':
			out.WriteString(`\b`)
		case '\t':
			out.WriteString(`\t`)
		case '\n':
			out.WriteString(`\n`)
		case '\f':
			out.WriteString(`\f`)
		case '\r':
			out.WriteString(`\r`)
		default:
			if r < 0x20 {
				out.WriteString(`\u00`)
				out.WriteByte(digits[r>>4])
				out.WriteByte(digits[r&15])
				continue
			}
			out.WriteRune(r)
		}
	}
	out.WriteByte('"')
}
