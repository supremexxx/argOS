package sqlstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/supremexxx/argOS/core/internal/authorization"
	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
)

type EventExporter struct {
	store     *JobStore
	passwords *Passwords
}

func NewEventExporter(store *JobStore, passwords *Passwords) (*EventExporter, error) {
	if store == nil || passwords == nil {
		return nil, platform.Validation
	}
	return &EventExporter{store: store, passwords: passwords}, nil
}

// ExportEvent requires a fresh password for the session owner, an explicit
// export scope and grant, owner role, current MFA, and a durable audit entry.
func (x *EventExporter) ExportEvent(ctx context.Context, principal identity.Principal, project platform.Project, id, login, password string) (string, error) {
	member, ok := principal.(identity.Member)
	if !ok || member.UserID == "" || member.OrganizationID == "" || member.CredentialID == "" || member.SessionID == "" || project == "" || id == "" {
		return "", platform.Forbidden
	}
	var sessionLogin string
	if err := x.store.db.QueryRowContext(ctx, x.store.query(`SELECT identity_key FROM users WHERE user_id=$1`), member.UserID).Scan(&sessionLogin); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", platform.Unauthorized
		}
		return "", dbError(ctx, err)
	}
	if sessionLogin != login {
		return "", platform.Unauthorized
	}
	user, version, err := x.passwords.VerifySnapshot(ctx, login, password)
	if err != nil {
		return "", err
	}
	if user != member.UserID {
		return "", platform.Unauthorized
	}
	audit, err := randomID()
	if err != nil {
		return "", platform.Unavailable
	}
	tx, err := x.store.db.BeginTx(ctx, nil)
	if err != nil {
		return "", dbError(ctx, err)
	}
	defer tx.Rollback()
	// Lock the password before credentials, matching the password-reset order.
	result, err := tx.ExecContext(ctx, x.store.query(`UPDATE user_passwords SET failures=failures WHERE user_id=$1 AND password_hash=$2`), user, version)
	if err != nil {
		return "", dbError(ctx, err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return "", dbError(ctx, err)
	}
	if n != 1 {
		return "", platform.Unauthorized
	}
	if err = x.store.authorizeMutation(ctx, tx, member, project, "events.export", authorization.ExportData, true); err != nil {
		return "", err
	}
	var body string
	err = tx.QueryRowContext(ctx, x.store.query(`SELECT p.body FROM event_payloads p JOIN events e ON e.project_id=p.project_id AND e.event_id=p.event_id WHERE e.project_id=$1 AND e.event_id=$2`), project, id).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return "", platform.NotFound
	}
	if err != nil {
		return "", dbError(ctx, err)
	}
	if !json.Valid([]byte(body)) {
		return "", platform.Internal
	}
	q := `INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) VALUES($1,$2,$3,'event.export','success',$4,(` + x.store.now + `))`
	if _, err = tx.ExecContext(ctx, x.store.query(q), member.OrganizationID, audit, "session:"+member.SessionID, id); err != nil {
		return "", dbError(ctx, err)
	}
	if err = tx.Commit(); err != nil {
		return "", dbError(ctx, err)
	}
	return body, nil
}
