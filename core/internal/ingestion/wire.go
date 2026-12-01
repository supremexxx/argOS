package ingestion

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"regexp"
	"unicode/utf8"

	"github.com/supremexxx/argOS/core/internal/platform"
)

const (
	maxEnvelopeBytes = 5 * 1024 * 1024
	maxGzipBytes     = maxEnvelopeBytes + 64*1024
)

var wireUUID = regexp.MustCompile(`^[0-9a-fA-F]{8}(?:-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

// Structure validates decoded envelopes and events against the protocol schema.
type Structure interface {
	Batch(any) bool
	Event(any) bool
}

// WireEvent is one element of an envelope. ID is empty when it cannot be
// acknowledged. Rejection is empty for an event that may be filtered and stored.
type WireEvent struct {
	ID, Kind, JSON, Rejection string
}

type Envelope struct {
	ID     string
	Events []WireEvent
}

// Refusal explains why a whole envelope was rejected, with a fixed code.
type Refusal string

func (r Refusal) Error() string { return string(r) }

const (
	RefusedEncoding  Refusal = "unsupported_encoding"
	RefusedTooLarge  Refusal = "envelope_too_large"
	RefusedMalformed Refusal = "invalid_envelope"
)

func bounded(source io.Reader, limit int) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(source, int64(limit)+1))
	if err != nil {
		return nil, platform.Unavailable
	}
	if len(data) > limit {
		return nil, RefusedTooLarge
	}
	return data, nil
}

func body(source io.Reader, encoding string) ([]byte, error) {
	switch encoding {
	case "identity":
		return bounded(source, maxEnvelopeBytes)
	case "gzip":
		compressed, err := bounded(source, maxGzipBytes)
		if err != nil {
			return nil, err
		}
		// The reader accepts concatenated members and rejects trailing bytes.
		reader, err := gzip.NewReader(bytes.NewReader(compressed))
		if err != nil {
			return nil, RefusedMalformed
		}
		data, err := io.ReadAll(io.LimitReader(reader, maxEnvelopeBytes+1))
		if len(data) > maxEnvelopeBytes {
			return nil, RefusedTooLarge
		}
		if err != nil {
			return nil, RefusedMalformed
		}
		return data, nil
	default:
		return nil, RefusedEncoding
	}
}

// header decodes only the fields the envelope schema constrains, with each
// event replaced by null. Other members are never expanded.
func header(text []byte, found *scanner) (map[string]any, bool) {
	var skeleton bytes.Buffer
	last := 0
	for _, at := range found.events {
		skeleton.Write(text[last:at.start])
		skeleton.WriteString("null")
		last = at.end
	}
	skeleton.Write(text[last:])
	var root map[string]json.RawMessage
	if json.Unmarshal(skeleton.Bytes(), &root) != nil || root == nil {
		return nil, false
	}
	data := map[string]any{}
	for _, name := range []string{"schema_version", "envelope_id", "sent_at"} {
		if raw, present := root[name]; present {
			var value string
			if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &value) != nil {
				return nil, false
			}
			data[name] = value
		}
	}
	if raw, present := root["events"]; present {
		if len(raw) == 0 || raw[0] != '[' {
			return nil, false
		}
		data["events"] = make([]any, len(found.events))
	}
	return data, true
}

// Decode reads one bounded envelope. It returns a Refusal for an envelope that
// is rejected as a whole.
func Decode(source io.Reader, encoding string, structure Structure) (Envelope, error) {
	var envelope Envelope
	text, err := body(source, encoding)
	if err != nil {
		return envelope, err
	}
	if !utf8.Valid(text) {
		return envelope, RefusedMalformed
	}
	found, err := scan(text)
	if err != nil {
		if err == wireError("too_many_events") {
			return envelope, RefusedTooLarge
		}
		return envelope, RefusedMalformed
	}
	data, ok := header(text, found)
	if !ok || !structure.Batch(data) {
		return envelope, RefusedMalformed
	}
	envelope.ID, _ = data["envelope_id"].(string)
	// One event is decoded at a time, so that memory follows the event limit and
	// not the envelope limit.
	for index, at := range found.events {
		raw := text[at.start:at.end]
		event := WireEvent{JSON: string(raw), Rejection: found.errors[index]}
		var fields map[string]json.RawMessage
		var id string
		if !found.ambiguous[index] && json.Unmarshal(raw, &fields) == nil && json.Unmarshal(fields["event_id"], &id) == nil && wireUUID.MatchString(id) {
			event.ID = id
		}
		if event.Rejection == "" {
			var item any
			if json.Unmarshal(raw, &item) != nil || !structure.Event(item) {
				event.Rejection = "invalid_event"
			} else {
				event.Kind, _ = item.(map[string]any)["event_type"].(string)
			}
		}
		envelope.Events = append(envelope.Events, event)
	}
	if len(envelope.Events) == 1 && envelope.Events[0].Rejection == "event_too_large" {
		return Envelope{}, RefusedTooLarge
	}
	return envelope, nil
}

// Row acknowledges one event.
type Row struct {
	EventID string `json:"event_id"`
	Status  string `json:"status"`
	Durable bool   `json:"durable,omitempty"`
	Code    string `json:"code,omitempty"`
}

// Ack is the body of a successful response, defined by the protocol.
type Ack struct {
	EnvelopeID string `json:"envelope_id"`
	Results    []Row  `json:"results"`
}
