package identity

import (
	"context"
	"errors"
	"github.com/supremexxx/argOS/core/internal/platform"
	"strings"
	"testing"
)

func TestPasswords(t *testing.T) {
	h, err := NewPasswordHasher(1)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"short", "passwordpassword", strings.Repeat("x", 1025)} {
		if _, _, err = h.Hash(context.Background(), value); !errors.Is(err, platform.Validation) {
			t.Fatal("accepted", err)
		}
	}
	value := "unique example passphrase 2749"
	a, ha, err := h.Hash(context.Background(), value)
	if err != nil {
		t.Fatal(err)
	}
	b, hb, err := h.Hash(context.Background(), value)
	if err != nil || string(a) == string(b) || string(ha) == string(hb) {
		t.Fatal("salt", err)
	}
	if ok, err := h.Verify(context.Background(), value, a, ha); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := h.Verify(context.Background(), value+"x", a, ha); ok || err != nil {
		t.Fatal(ok, err)
	}
}
