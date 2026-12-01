package contract

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
)

func TestSchemaMatchesProtocol(t *testing.T) {
	source, err := os.ReadFile("../../../protocol/schemas/v1/telemetry-envelope.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(source, telemetrySchema) {
		t.Fatal("copy the protocol schema into internal/contract/schema")
	}
}

func TestProtocolFixtures(t *testing.T) {
	validator, err := New()
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"valid-error-envelope.json": true, "invalid-missing-event-id.json": false} {
		data, err := os.ReadFile("../../../protocol/fixtures/v1/" + name)
		if err != nil {
			t.Fatal(err)
		}
		var envelope map[string]any
		if err = json.Unmarshal(data, &envelope); err != nil {
			t.Fatal(err)
		}
		valid := validator.Batch(envelope)
		events, _ := envelope["events"].([]any)
		for _, event := range events {
			valid = valid && validator.Event(event)
		}
		if valid != want {
			t.Fatal(name, valid)
		}
	}
	for value, want := range map[string]bool{
		"2026-02-28T10:00:00Z": true, "2024-02-29T10:00:00.5+00:00": true, "2026-02-29T10:00:00Z": false,
		"2026-12-31T23:59:60Z": true, "2026-12-31T12:00:60Z": false, "2026-13-01T00:00:00Z": false, "2026-01-01T24:00:00Z": false,
	} {
		if validDateTime(value) != want {
			t.Error(value)
		}
	}
	for value, want := range map[string]bool{"/a/b": true, "//a": false, "a": false, "/a b": false, "/a?b": false, "/a b": false, "/é": true} {
		if Route(value) != want {
			t.Error(value)
		}
	}
}

func TestUnknownKeywordsAreRefused(t *testing.T) {
	for _, schema := range []any{map[string]any{"oneOf": []any{true}}, map[string]any{"type": "null"}, map[string]any{"$ref": "urn:x"}, map[string]any{"format": "email"}, "x"} {
		c := &compiler{document: schema, refs: map[string]*node{}, patterns: engine, formats: map[string]func(string) bool{}}
		if _, err := c.compile(schema); err == nil {
			t.Error("accepted", schema)
		}
	}
}
