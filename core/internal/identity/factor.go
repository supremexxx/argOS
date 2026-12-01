package identity

import "regexp"

var (
	totpCode     = regexp.MustCompile(`^[0-9]{6}$`)
	recoveryCode = regexp.MustCompile(`^[a-z2-7]{4}(-[a-z2-7]{4}){3}$`)
)

// IsRecoveryCode recognizes a single-use recovery code.
func IsRecoveryCode(code string) bool { return recoveryCode.MatchString(code) }

// ValidSecondFactor accepts a TOTP code or a recovery code.
func ValidSecondFactor(code string) bool {
	return totpCode.MatchString(code) || IsRecoveryCode(code)
}
