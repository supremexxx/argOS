package contract

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
	"unicode/utf8"
)

// node is one compiled subschema. Evaluation answers yes or no and stops at the
// first violation, so that a hostile instance cannot accumulate diagnostics.
type node struct {
	never                bool
	ref                  *node
	kind                 string
	pattern              func(string) bool
	format               func(string) bool
	minLength, maxLength int
	minimum, maximum     float64
	minItems, maxItems   int
	maxProperties        int
	required             []string
	properties           map[string]*node
	additional, items    *node
	allOf, anyOf         []*node
	condition, then      *node
	enum                 []any
}

type compiler struct {
	document any
	refs     map[string]*node
	patterns func(string) (func(string) bool, error)
	formats  map[string]func(string) bool
}

func unconstrained() *node {
	return &node{minLength: -1, maxLength: -1, minimum: math.Inf(-1), maximum: math.Inf(1), minItems: -1, maxItems: -1, maxProperties: -1}
}

// resolve compiles the subschema named by a local JSON pointer, once.
func (c *compiler) resolve(pointer string) (*node, error) {
	if found, ok := c.refs[pointer]; ok {
		return found, nil
	}
	path, local := strings.CutPrefix(pointer, "#/")
	if !local {
		return nil, errors.New("unsupported reference " + pointer)
	}
	current := c.document
	for _, part := range strings.Split(path, "/") {
		object, ok := current.(map[string]any)
		if !ok || object[part] == nil {
			return nil, errors.New("unresolved reference " + pointer)
		}
		current = object[part]
	}
	target := unconstrained()
	c.refs[pointer] = target
	return target, c.fill(target, current)
}

func (c *compiler) compile(schema any) (*node, error) {
	n := unconstrained()
	return n, c.fill(n, schema)
}

func (c *compiler) many(value any) ([]*node, error) {
	list, ok := value.([]any)
	if !ok || len(list) == 0 {
		return nil, errors.New("expected subschemas")
	}
	out := make([]*node, len(list))
	for i, item := range list {
		var err error
		if out[i], err = c.compile(item); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// fill refuses every keyword it does not evaluate, so that a schema change cannot
// be silently ignored.
func (c *compiler) fill(n *node, schema any) error {
	if allowed, boolean := schema.(bool); boolean {
		n.never = !allowed
		return nil
	}
	object, ok := schema.(map[string]any)
	if !ok {
		return errors.New("invalid schema")
	}
	for keyword, value := range object {
		text, isText := value.(string)
		number, isNumber := value.(float64)
		count := func(target *int) error {
			if !isNumber || number < 0 || number != math.Trunc(number) {
				return errors.New("invalid " + keyword)
			}
			*target = int(number)
			return nil
		}
		var err error
		switch keyword {
		case "$schema", "$id", "title", "$defs":
		case "$ref":
			n.ref, err = c.resolve(text)
		case "type":
			switch text {
			case "string", "number", "integer", "boolean", "object", "array":
				n.kind = text
			default:
				err = errors.New("unsupported type")
			}
		case "pattern":
			n.pattern, err = c.patterns(text)
		case "format":
			if n.format = c.formats[text]; n.format == nil || !isText {
				err = errors.New("unsupported format " + text)
			}
		case "minLength":
			err = count(&n.minLength)
		case "maxLength":
			err = count(&n.maxLength)
		case "minItems":
			err = count(&n.minItems)
		case "maxItems":
			err = count(&n.maxItems)
		case "maxProperties":
			err = count(&n.maxProperties)
		case "minimum", "maximum":
			if !isNumber {
				err = errors.New("invalid " + keyword)
			} else if keyword == "minimum" {
				n.minimum = number
			} else {
				n.maximum = number
			}
		case "required":
			list, ok := value.([]any)
			if !ok {
				return errors.New("invalid required")
			}
			for _, item := range list {
				name, ok := item.(string)
				if !ok {
					return errors.New("invalid required")
				}
				n.required = append(n.required, name)
			}
		case "properties":
			entries, ok := value.(map[string]any)
			if !ok {
				return errors.New("invalid properties")
			}
			n.properties = map[string]*node{}
			for name, sub := range entries {
				if n.properties[name], err = c.compile(sub); err != nil {
					return err
				}
			}
		case "additionalProperties":
			n.additional, err = c.compile(value)
		case "items":
			n.items, err = c.compile(value)
		case "allOf":
			n.allOf, err = c.many(value)
		case "anyOf":
			n.anyOf, err = c.many(value)
		case "if":
			n.condition, err = c.compile(value)
		case "then":
			n.then, err = c.compile(value)
		case "enum":
			list, ok := value.([]any)
			if !ok || len(list) == 0 {
				err = errors.New("invalid enum")
			}
			n.enum = list
		case "const":
			n.enum = []any{value}
		default:
			err = errors.New("unsupported schema keyword " + keyword)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func kindMatches(kind string, value any) bool {
	switch v := value.(type) {
	case string:
		return kind == "string"
	case bool:
		return kind == "boolean"
	case float64:
		return kind == "number" || (kind == "integer" && v == math.Trunc(v) && !math.IsInf(v, 0))
	case json.Number:
		return false
	case map[string]any:
		return kind == "object"
	case []any:
		return kind == "array"
	}
	return false
}

func (n *node) valid(value any) bool {
	if n.never || (n.kind != "" && !kindMatches(n.kind, value)) {
		return false
	}
	if n.enum != nil {
		found := false
		for _, allowed := range n.enum {
			if reflect.DeepEqual(allowed, value) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	switch v := value.(type) {
	case string:
		if n.minLength >= 0 || n.maxLength >= 0 {
			length := utf8.RuneCountInString(v)
			if length < n.minLength || (n.maxLength >= 0 && length > n.maxLength) {
				return false
			}
		}
		if (n.pattern != nil && !n.pattern(v)) || (n.format != nil && !n.format(v)) {
			return false
		}
	case float64:
		if v < n.minimum || v > n.maximum {
			return false
		}
	case []any:
		// Bounds come first: they are cheap and spare the elements.
		if len(v) < n.minItems || (n.maxItems >= 0 && len(v) > n.maxItems) {
			return false
		}
		if n.items != nil {
			for _, item := range v {
				if !n.items.valid(item) {
					return false
				}
			}
		}
	case map[string]any:
		if n.maxProperties >= 0 && len(v) > n.maxProperties {
			return false
		}
		for _, name := range n.required {
			if _, present := v[name]; !present {
				return false
			}
		}
		for name, sub := range n.properties {
			if field, present := v[name]; present && !sub.valid(field) {
				return false
			}
		}
		if n.additional != nil {
			for name, field := range v {
				if _, known := n.properties[name]; !known && !n.additional.valid(field) {
					return false
				}
			}
		}
	}
	if n.ref != nil && !n.ref.valid(value) {
		return false
	}
	for _, sub := range n.allOf {
		if !sub.valid(value) {
			return false
		}
	}
	if n.anyOf != nil {
		matched := false
		for _, sub := range n.anyOf {
			if sub.valid(value) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return n.condition == nil || n.then == nil || !n.condition.valid(value) || n.then.valid(value)
}
