package grouping

import "testing"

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
