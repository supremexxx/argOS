package sqlstore

import "testing"

func TestTOTPVector(t *testing.T) {
	if got := totp([]byte("12345678901234567890"), 59/30); got != "287082" {
		t.Fatal(got)
	}
}
