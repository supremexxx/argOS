package ingestion

import (
	"bytes"
	"encoding/json"
	"math"
	"strconv"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	maxEventBytes = 256 * 1024
	maxDepth      = 10
	maxEvents     = 100
)

// wireError is a fixed public code that rejects the whole envelope.
type wireError string

func (e wireError) Error() string { return string(e) }

// primitive returns the length of the literal or number starting text, or zero.
// It runs for every element, so it allocates nothing.
func primitive(text []byte) int {
	for _, literal := range []string{"true", "false", "null"} {
		if len(text) >= len(literal) && string(text[:len(literal)]) == literal {
			return len(literal)
		}
	}
	i := 0
	digits := func(from int) int {
		for from < len(text) && text[from] >= '0' && text[from] <= '9' {
			from++
		}
		return from
	}
	if i < len(text) && text[i] == '-' {
		i++
	}
	switch {
	case i < len(text) && text[i] == '0':
		i++
	case i < len(text) && text[i] >= '1' && text[i] <= '9':
		i = digits(i)
	default:
		return 0
	}
	if i+1 < len(text) && text[i] == '.' {
		if end := digits(i + 1); end > i+1 {
			i = end
		}
	}
	if i < len(text) && (text[i] == 'e' || text[i] == 'E') {
		from := i + 1
		if from < len(text) && (text[from] == '+' || text[from] == '-') {
			from++
		}
		if end := digits(from); end > from {
			i = end
		}
	}
	return i
}

type span struct{ start, end int }

// scanner inspects the original spelling before decoding discards repeated keys
// and out-of-range numbers. encoding/json stays the syntax authority.
type scanner struct {
	text      []byte
	pos       int
	events    []span
	errors    map[int]string
	ambiguous map[int]bool
}

const noItem = -1

func (s *scanner) space() {
	for s.pos < len(s.text) {
		switch s.text[s.pos] {
		case ' ', '\t', '\r', '\n':
			s.pos++
		default:
			return
		}
	}
}

func (s *scanner) consume(c byte) bool {
	if s.pos < len(s.text) && s.text[s.pos] == c {
		s.pos++
		return true
	}
	return false
}

func (s *scanner) stringToken() ([]byte, error) {
	start := s.pos
	if !s.consume('"') {
		return nil, wireError("invalid_json")
	}
	for s.pos < len(s.text) {
		c := s.text[s.pos]
		s.pos++
		if c == '"' {
			return s.text[start:s.pos], nil
		}
		if c == '\\' {
			s.pos++
		}
	}
	return nil, wireError("invalid_json")
}

// keyUnits decodes a key into UTF-16 code units, so that keys differing only by
// unpaired surrogates stay distinct.
func keyUnits(token []byte) (string, error) {
	invalid := wireError("invalid_json")
	body := token[1 : len(token)-1]
	var out []byte
	add := func(units ...uint16) {
		for _, u := range units {
			out = append(out, byte(u>>8), byte(u))
		}
	}
	for i := 0; i < len(body); {
		if body[i] < 0x20 {
			return "", invalid
		}
		if body[i] != '\\' {
			r, size := utf8.DecodeRune(body[i:])
			add(utf16.Encode([]rune{r})...)
			i += size
			continue
		}
		if i+1 >= len(body) {
			return "", invalid
		}
		escape := body[i+1]
		i += 2
		switch escape {
		case '"', '\\', '/':
			add(uint16(escape))
		case 'b':
			add('\b')
		case 'f':
			add('\f')
		case 'n':
			add('\n')
		case 'r':
			add('\r')
		case 't':
			add('\t')
		case 'u':
			if i+4 > len(body) {
				return "", invalid
			}
			u, err := strconv.ParseUint(string(body[i:i+4]), 16, 16)
			if err != nil {
				return "", invalid
			}
			add(uint16(u))
			i += 4
		default:
			return "", invalid
		}
	}
	return string(out), nil
}

// unpaired reports a surrogate code unit without its partner.
func unpaired(units string) bool {
	for i := 0; i+1 < len(units); i += 2 {
		unit := uint16(units[i])<<8 | uint16(units[i+1])
		switch {
		case unit >= 0xd800 && unit < 0xdc00:
			if i+3 >= len(units) || units[i+2] < 0xdc || units[i+2] > 0xdf {
				return true
			}
			i += 2
		case unit >= 0xdc00 && unit < 0xe000:
			return true
		}
	}
	return false
}

func (s *scanner) record(code string, item int) error {
	if item == noItem {
		return wireError(code)
	}
	if code == "duplicate_key" {
		s.ambiguous[item] = true
	}
	if _, seen := s.errors[item]; !seen {
		s.errors[item] = code
	}
	return nil
}

func (s *scanner) value(depth, item int, eventsArray bool) error {
	if s.pos >= len(s.text) {
		return wireError("invalid_json")
	}
	switch s.text[s.pos] {
	case '{', '[':
		if depth > maxDepth {
			return wireError("nesting_too_deep")
		}
		open := s.text[s.pos]
		s.pos++
		if open == '{' {
			return s.object(depth, item)
		}
		return s.array(depth, item, eventsArray)
	case '"':
		_, err := s.stringToken()
		return err
	}
	length := primitive(s.text[s.pos:])
	if length == 0 {
		return wireError("invalid_json")
	}
	token := s.text[s.pos : s.pos+length]
	s.pos += length
	// Only an exponent or hundreds of digits can overflow.
	if (token[0] == '-' || (token[0] >= '0' && token[0] <= '9')) && (len(token) > 300 || bytes.ContainsAny(token, "eE")) {
		if n, _ := strconv.ParseFloat(string(token), 64); math.IsInf(n, 0) {
			return s.record("non_finite_number", item)
		}
	}
	return nil
}

func (s *scanner) object(depth, item int) error {
	keys := map[string]bool{}
	s.space()
	if s.consume('}') {
		return nil
	}
	for {
		s.space()
		token, err := s.stringToken()
		if err != nil {
			return err
		}
		key, err := keyUnits(token)
		if err != nil {
			return err
		}
		if keys[key] {
			if err = s.record("duplicate_key", item); err != nil {
				return err
			}
		}
		// Decoders disagree on unpaired surrogates, which could merge two keys.
		if unpaired(key) {
			if err = s.record("invalid_key", item); err != nil {
				return err
			}
		}
		keys[key] = true
		s.space()
		if !s.consume(':') {
			return wireError("invalid_json")
		}
		s.space()
		events := depth == 1 && item == noItem && key == "\x00e\x00v\x00e\x00n\x00t\x00s"
		if err = s.value(depth+1, item, events); err != nil {
			return err
		}
		s.space()
		if s.consume('}') {
			return nil
		}
		if !s.consume(',') {
			return wireError("invalid_json")
		}
	}
}

func (s *scanner) array(depth, item int, eventsArray bool) error {
	s.space()
	if s.consume(']') {
		return nil
	}
	for index := 0; ; index++ {
		s.space()
		start := s.pos
		if eventsArray {
			if index >= maxEvents {
				return wireError("too_many_events")
			}
			if err := s.value(1, index, false); err != nil {
				return err
			}
			s.events = append(s.events, span{start, s.pos})
			if s.pos-start > maxEventBytes {
				if err := s.record("event_too_large", index); err != nil {
					return err
				}
			}
		} else if err := s.value(depth+1, item, false); err != nil {
			return err
		}
		s.space()
		if s.consume(']') {
			return nil
		}
		if !s.consume(',') {
			return wireError("invalid_json")
		}
	}
}

// scan checks one JSON text and locates the elements of its "events" array.
func scan(text []byte) (*scanner, error) {
	s := &scanner{text: text, errors: map[int]string{}, ambiguous: map[int]bool{}}
	s.space()
	if err := s.value(1, noItem, false); err != nil {
		return nil, err
	}
	s.space()
	if s.pos != len(text) || !json.Valid(text) {
		return nil, wireError("invalid_json")
	}
	return s, nil
}
