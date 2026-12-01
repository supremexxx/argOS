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
	// Wire-invalid events are replaced before decoding the whole envelope.
	var clean bytes.Buffer
	last := 0
	for index, at := range found.events {
		if _, bad := found.errors[index]; bad {
			clean.Write(text[last:at.start])
			clean.WriteString("null")
			last = at.end
		}
	}
	clean.Write(text[last:])
	var data any
	if json.Unmarshal(clean.Bytes(), &data) != nil || !structure.Batch(data) {
		return envelope, RefusedMalformed
	}
	object := data.(map[string]any)
	envelope.ID, _ = object["envelope_id"].(string)
	items, _ := object["events"].([]any)
	if len(items) != len(found.events) {
		return Envelope{}, RefusedMalformed
	}
	for index, item := range items {
		raw := text[found.events[index].start:found.events[index].end]
		event := WireEvent{JSON: string(raw), Rejection: found.errors[index]}
		var fields map[string]json.RawMessage
		var id string
		if !found.ambiguous[index] && json.Unmarshal(raw, &fields) == nil && json.Unmarshal(fields["event_id"], &id) == nil && wireUUID.MatchString(id) {
			event.ID = id
		}
		if event.Rejection == "" {
			if !structure.Event(item) {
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
