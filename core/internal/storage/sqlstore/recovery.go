package sqlstore

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base32"
	"strings"

	"github.com/supremexxx/argOS/core/internal/platform"
)

const recoveryCodeCount = 10

func recoveryDigest(code string) []byte {
	digest := sha256.Sum256([]byte(code))
	return digest[:]
}

// replaceRecoveryCodes issues a new set of 80-bit single-use codes for an
// enrolled factor. Only their hashes are stored.
func replaceRecoveryCodes(ctx context.Context, tx *sql.Tx, org, user string) ([]string, error) {
	if _, err := affected(ctx, tx, `DELETE FROM mfa_recovery_codes WHERE org_id=$1 AND user_id=$2`, org, user); err != nil {
		return nil, err
	}
	codes := make([]string, 0, recoveryCodeCount)
	for range recoveryCodeCount {
		var raw [10]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return nil, platform.Unavailable
		}
		text := strings.ToLower(base32.StdEncoding.EncodeToString(raw[:]))
		code := text[:4] + "-" + text[4:8] + "-" + text[8:12] + "-" + text[12:]
		if _, err := affected(ctx, tx, `INSERT INTO mfa_recovery_codes(org_id,user_id,digest) VALUES($1,$2,$3)`, org, user, recoveryDigest(code)); err != nil {
			return nil, err
		}
		codes = append(codes, code)
	}
	return codes, nil
}

// RecoveryCodes is a privileged local operation. It replaces every earlier code
// of an enrolled member and returns the new ones once.
func (m *MFA) RecoveryCodes(ctx context.Context, org, user, actor string) ([]string, error) {
	if org == "" || user == "" || actor == "" || len(actor) > 256 {
		return nil, platform.Validation
	}
	audit, err := randomID()
	if err != nil {
		return nil, platform.Unavailable
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, dbError(ctx, err)
	}
	defer tx.Rollback()
	n, err := affected(ctx, tx, `UPDATE mfa_totp SET failures=failures WHERE org_id=$1 AND user_id=$2`, org, user)
	if err != nil {
		return nil, err
	}
	if n != 1 {
		return nil, platform.NotFound
	}
	codes, err := replaceRecoveryCodes(ctx, tx, org, user)
	if err != nil {
		return nil, err
	}
	if _, err = affected(ctx, tx, `INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) VALUES($1,$2,$3,'mfa.recovery_codes','success',$4,$5)`, org, audit, actor, user, m.now().UTC().UnixMicro()); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, dbError(ctx, err)
	}
	return codes, nil
}
