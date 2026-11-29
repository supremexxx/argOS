package identity

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"strings"
	"unicode/utf8"

	"github.com/supremexxx/argOS/core/internal/platform"
	"golang.org/x/crypto/argon2"
)

// PasswordHasher bounds concurrent memory-intensive Argon2id operations.
type PasswordHasher struct{ slots chan struct{} }

func NewPasswordHasher(concurrency int) (*PasswordHasher, error) {
	if concurrency < 1 || concurrency > 16 {
		return nil, platform.Validation
	}
	return &PasswordHasher{slots: make(chan struct{}, concurrency)}, nil
}

var commonPasswords = map[string]bool{"passwordpassword": true, "password123456789": true, "123456789012345": true, "1234567890123456": true, "qwertyuiopasdfgh": true, "letmeinletmeinletmein": true, "adminadminadmin": true, "correcthorsebatterystaple": true}

func ValidatePassword(password string) error {
	if !utf8.ValidString(password) || utf8.RuneCountInString(password) < 15 || len(password) > 1024 || commonPasswords[strings.ToLower(strings.TrimSpace(password))] {
		return platform.Validation
	}
	return nil
}
func (h *PasswordHasher) derive(ctx context.Context, password string, salt []byte) ([]byte, error) {
	if h == nil || len(salt) != 16 || len(password) > 1024 {
		return nil, platform.Validation
	}
	select {
	case h.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, platform.Deadline
	}
	defer func() { <-h.slots }()
	hash := argon2.IDKey([]byte(password), salt, 2, 19*1024, 1, 32)
	if ctx.Err() != nil {
		return nil, platform.Deadline
	}
	return hash, nil
}
func (h *PasswordHasher) Hash(ctx context.Context, password string) ([]byte, []byte, error) {
	if err := ValidatePassword(password); err != nil {
		return nil, nil, err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, nil, platform.Unavailable
	}
	hash, err := h.derive(ctx, password, salt)
	return salt, hash, err
}
func (h *PasswordHasher) Verify(ctx context.Context, password string, salt, expected []byte) (bool, error) {
	if len(expected) != 32 {
		return false, platform.Validation
	}
	hash, err := h.derive(ctx, password, salt)
	if err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare(hash, expected) == 1, nil
}
