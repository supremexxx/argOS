package grouping

import (
	"strings"
	"testing"
)

func TestCrashFingerprint(t *testing.T) {
	report := func(frames ...Frame) CrashPayload {
		return CrashPayload{Category: "fatal", Threads: []Thread{{Frames: frames}}}
	}
	sign := func(kind, event string, c CrashPayload) string {
		t.Helper()
		signature, err := CrashFingerprint(kind, event, c)
		if err != nil {
			t.Fatal(err)
		}
		return signature
	}
	submit := report(Frame{Function: "submitOrder", File: "[redacted]"})
	base := sign("crash.fatal", "a", submit)
	otherThread := report(Frame{Function: "submitOrder", File: "[redacted]"})
	otherThread.Threads = append(otherThread.Threads, Thread{Frames: []Frame{{Function: "idle"}}})
	if sign("crash.fatal", "b", submit) != base || sign("crash.fatal", "c", otherThread) != base {
		t.Fatal("same crashing stack separated")
	}
	category := submit
	category.Category = "signal"
	for name, signature := range map[string]string{
		"function": sign("crash.fatal", "a", report(Frame{Function: "signIn", File: "[redacted]"})),
		"kind":     sign("crash.anr", "a", submit),
		"category": sign("crash.fatal", "a", category),
	} {
		if signature == base {
			t.Fatal("distinct crashes merged", name)
		}
	}
	for name, unknown := range map[string]CrashPayload{
		"no thread":    {Category: "fatal"},
		"no frame":     report(),
		"address only": report(Frame{}),
		"module only":  report(Frame{Module: "libc"}),
		"redacted":     report(Frame{Function: "[redacted]", File: "[redacted]"}),
	} {
		first := sign("crash.native", "a", unknown)
		if first != sign("crash.native", "a", unknown) {
			t.Fatal("unstable signature", name)
		}
		if first == sign("crash.native", "b", unknown) {
			t.Fatal("unidentified crashes merged", name)
		}
	}
	for name, invalid := range map[string]struct {
		kind, event string
		payload     CrashPayload
	}{
		"kind":     {"error.exception", "a", submit},
		"event":    {"crash.fatal", "", submit},
		"category": {"crash.fatal", "a", CrashPayload{Category: " "}},
		"frames":   {"crash.fatal", "a", report(make([]Frame, 257)...)},
	} {
		if _, err := CrashFingerprint(invalid.kind, invalid.event, invalid.payload); err == nil {
			t.Fatal("invalid crash accepted", name)
		}
	}
}

// Signatures computed before frames without names could be grouped must not
// change, or every stored incident would be split.
func TestCrashSignaturesStayStable(t *testing.T) {
	report := func(frames ...Frame) CrashPayload {
		return CrashPayload{Category: "native", Threads: []Thread{{Frames: frames}}}
	}
	for want, payload := range map[string]CrashPayload{
		"56c79dbca7755d3168a2c2099b7ea43e684ff724f31c40faa02162e5487197b1": report(Frame{Function: "demo", File: "a.c", Module: "app", Address: "0x10"}, Frame{Module: "libc.so", Address: "0x20"}),
		"fdeaf7d36846b1b78f84e543e86468af1b8293502ef0d75a7bf5e938661e3ba1": report(Frame{Module: "app", Address: "0x10"}),
	} {
		got, err := CrashFingerprint("crash.native", "event-1", payload)
		if err != nil || got != want {
			t.Fatal("signature changed", got, err)
		}
	}
}

func TestCrashWithoutNamesGroupsByBuildAndOffset(t *testing.T) {
	const build = "0123456789abcdef0123456789abcdef01234567"
	sign := func(event string, modules []Module, frames ...Frame) string {
		t.Helper()
		signature, err := CrashFingerprint("crash.native", event, CrashPayload{Category: "native", Threads: []Thread{{Frames: frames}}, Modules: modules})
		if err != nil {
			t.Fatal(err)
		}
		return signature
	}
	app := []Module{{Name: "app", BuildID: build}}
	frame := Frame{Module: "app", Address: "0x1a2b"}
	base := sign("a", app, frame)
	// The same place in the same build, whatever surrounds it.
	for name, signature := range map[string]string{
		"again":         sign("b", app, frame),
		"system frames": sign("c", app, Frame{Module: "[redacted]", Address: "0x99"}, frame, Frame{Module: "libc.so", Address: "0x7"}),
		"letter case":   sign("d", []Module{{Name: "app", BuildID: strings.ToUpper(build)}}, Frame{Module: "app", Address: "0x1A2B"}),
		"listed twice":  sign("e", append(app, app...), frame),
	} {
		if signature != base {
			t.Fatal("same crash separated", name)
		}
	}
	for name, signature := range map[string]string{
		"offset": sign("a", app, Frame{Module: "app", Address: "0x1a2c"}),
		"build":  sign("a", []Module{{Name: "app", BuildID: strings.Repeat("f", 40)}}, frame),
		"depth":  sign("a", app, frame, frame),
	} {
		if signature == base {
			t.Fatal("distinct crashes merged", name)
		}
	}
	for name, unknown := range map[string]struct {
		modules []Module
		frame   Frame
	}{
		"no module list":   {nil, frame},
		"unlisted build":   {[]Module{{Name: "app", BuildID: "[redacted]"}}, frame},
		"two builds":       {[]Module{{Name: "app", BuildID: build}, {Name: "app", BuildID: strings.Repeat("f", 40)}}, frame},
		"redacted module":  {[]Module{{Name: "[redacted]", BuildID: build}}, Frame{Module: "[redacted]", Address: "0x1"}},
		"redacted address": {app, Frame{Module: "app", Address: "[redacted]"}},
	} {
		if sign("a", unknown.modules, unknown.frame) == sign("b", unknown.modules, unknown.frame) {
			t.Fatal("unidentified crashes merged", name)
		}
	}
}
