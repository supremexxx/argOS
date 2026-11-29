package grouping

import "testing"

func TestFingerprint(t *testing.T) {
	handled := true
	a := ErrorPayload{Type: "AccountError", Message: "Account 82913 not found HTTP 401", Handled: &handled, Frames: []Frame{{Function: "load", File: "app.go"}}, Causes: []Cause{}}
	b := a
	b.Message = "Account 48291 not found HTTP 401"
	x, err := Fingerprint("error.handled", a)
	if err != nil {
		t.Fatal(err)
	}
	y, err := Fingerprint("error.exception", b)
	if err != nil || x != y {
		t.Fatal(x, y, err)
	}
	b.Message = "Account 48291 not found HTTP 500"
	y, _ = Fingerprint("error.handled", b)
	if x == y {
		t.Fatal("distinct HTTP status merged")
	}
	b = a
	b.Frames = []Frame{{Function: "save", File: "app.go"}}
	y, _ = Fingerprint("error.handled", b)
	if x == y {
		t.Fatal("different function merged")
	}
	b = a
	b.Type = ""
	if _, err = Fingerprint("error.handled", b); err == nil {
		t.Fatal("invalid error accepted")
	}
}
