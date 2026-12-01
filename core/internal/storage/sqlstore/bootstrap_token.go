package sqlstore

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"errors"
	"time"

	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
)

// CreateBootstrapToken is a privileged local operation on an empty instance. The
// returned single-use secret lets one browser create the first owner. It
// replaces any earlier token.
func (p *Provisioner) CreateBootstrapToken(ctx context.Context, lifetime time.Duration) (string, time.Time, error) {
	if lifetime < time.Minute || lifetime > 24*time.Hour {
		return "", time.Time{}, platform.Validation
	}
	secret, digest, err := newSecret()
	if err != nil {
		return "", time.Time{}, platform.Unavailable
	}
	expires := time.Now().UTC().Add(lifetime)
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return "", time.Time{}, dbError(ctx, err)
	}
	defer tx.Rollback()
	if _, err = affected(ctx, tx, p.lock); err != nil {
		return "", time.Time{}, err
	}
	var existing int
	if err = tx.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM organizations)+(SELECT COUNT(*) FROM users)`).Scan(&existing); err != nil {
		return "", time.Time{}, dbError(ctx, err)
	}
	if existing != 0 {
		return "", time.Time{}, platform.Conflict
	}
	if _, err = affected(ctx, tx, `DELETE FROM bootstrap_tokens`); err != nil {
		return "", time.Time{}, err
	}
	if _, err = affected(ctx, tx, `INSERT INTO bootstrap_tokens(digest,expires_at) VALUES($1,$2)`, digest[:], expires.UnixMicro()); err != nil {
		return "", time.Time{}, err
	}
	if err = tx.Commit(); err != nil {
		return "", time.Time{}, dbError(ctx, err)
	}
	return secret, expires, nil
}

// Bootstrapped is the first instance with the owner's second factor, shown once.
type Bootstrapped struct {
	Instance
	TOTPSecret    string   `json:"totp_secret"`
	RecoveryCodes []string `json:"recovery_codes"`
}

// Bootstrap consumes a bootstrap token and creates the first instance with the
// owner's password, TOTP factor and recovery codes in one transaction.
type Bootstrap struct {
	provisioner *Provisioner
	hasher      *identity.PasswordHasher
	mfa         *MFA
}

func NewBootstrap(provisioner *Provisioner, hasher *identity.PasswordHasher, mfa *MFA) (*Bootstrap, error) {
	if provisioner == nil || hasher == nil || mfa == nil {
		return nil, platform.Validation
	}
	return &Bootstrap{provisioner: provisioner, hasher: hasher, mfa: mfa}, nil
}

func (b *Bootstrap) Complete(ctx context.Context, token string, spec InstanceSpec, password string) (Bootstrapped, error) {
	var empty, out Bootstrapped
	digest, err := secretDigest(token)
	if err != nil {
		return empty, err
	}
	// Check the token before the memory-intensive password derivation.
	var live int
	err = b.provisioner.db.QueryRowContext(ctx, `SELECT 1 FROM bootstrap_tokens WHERE digest=$1 AND used_at IS NULL AND expires_at>$2`, digest[:], time.Now().UTC().UnixMicro()).Scan(&live)
	if errors.Is(err, sql.ErrNoRows) {
		return empty, platform.Unauthorized
	}
	if err != nil {
		return empty, dbError(ctx, err)
	}
	if err = spec.Validate(); err != nil {
		return empty, err
	}
	salt, hash, err := b.hasher.Hash(ctx, password)
	if err != nil {
		return empty, err
	}
	factor := make([]byte, 20)
	nonce := make([]byte, b.mfa.aead.NonceSize())
	for _, random := range [][]byte{factor, nonce} {
		if _, err = rand.Read(random); err != nil {
			return empty, platform.Unavailable
		}
	}
	consume := func(tx *sql.Tx) error {
		now := time.Now().UTC().UnixMicro()
		n, err := affected(ctx, tx, `UPDATE bootstrap_tokens SET used_at=$1 WHERE digest=$2 AND used_at IS NULL AND expires_at>$1`, now, digest[:])
		if err == nil && n != 1 {
			err = platform.Unauthorized
		}
		return err
	}
	enroll := func(tx *sql.Tx, instance Instance) error {
		org, user := instance.Organization, instance.Owner
		if _, err := affected(ctx, tx, `INSERT INTO user_passwords(user_id,salt,password_hash,changed_at) VALUES($1,$2,$3,$4)`, user, salt, hash, time.Now().UTC().UnixMicro()); err != nil {
			return err
		}
		sealed := b.mfa.aead.Seal(append([]byte(nil), nonce...), nonce, factor, mfaAAD(org, user))
		if _, err := affected(ctx, tx, `INSERT INTO mfa_totp(org_id,user_id,encrypted_secret) VALUES($1,$2,$3)`, org, user, sealed); err != nil {
			return err
		}
		codes, err := replaceRecoveryCodes(ctx, tx, org, user)
		out.RecoveryCodes = codes
		return err
	}
	out.Instance, err = b.provisioner.create(ctx, spec, "bootstrap-token", true, consume, enroll)
	if err != nil {
		return empty, err
	}
	out.TOTPSecret = base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(factor)
	return out, nil
}
