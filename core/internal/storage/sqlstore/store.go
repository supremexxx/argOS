// Package sqlstore exercises the common repository and unit-of-work contracts.
// Bootstrap owns driver selection, schema installation and connection lifetime.
package sqlstore

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/supremexxx/argOS/core/internal/events"
	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/ingestion"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/privacy"
	"strings"
	"time"
)

type Store struct {
	db         *sql.DB
	clock      platform.Clock
	signingKey []byte
	// previousKeys still verify cursors issued before a key change.
	previousKeys [][]byte
}

func New(db *sql.DB, clock platform.Clock, key []byte) (*Store, error) {
	if db == nil || clock == nil || len(key) < 32 {
		return nil, platform.Validation
	}
	return &Store{db: db, clock: clock, signingKey: append([]byte(nil), key...)}, nil
}

var _ ingestion.UnitOfWork = (*Store)(nil)
var _ events.Repository = (*Store)(nil)

func dbError(ctx context.Context, err error) error {
	if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return platform.Deadline
	}
	if errors.Is(err, sql.ErrNoRows) {
		return platform.NotFound
	}
	return platform.Unavailable
}
func (s *Store) StoreAndEnqueue(ctx context.Context, project platform.Project, e privacy.Canonical) (ingestion.Commit, error) {
	return s.storeAndEnqueue(ctx, project, "", "", e)
}

// StoreAndEnqueueScoped binds persistence to a live collection credential.
func (s *Store) StoreAndEnqueueScoped(ctx context.Context, collector identity.Collector, e privacy.Canonical) (ingestion.Commit, error) {
	if !collector.Valid() || collector.Environment == "" {
		return 0, platform.Unauthorized
	}
	return s.storeAndEnqueue(ctx, collector.Project, collector.Environment, collector.KeyID, e)
}

func (s *Store) storeAndEnqueue(ctx context.Context, project platform.Project, environment, credential string, e privacy.Canonical) (ingestion.Commit, error) {
	if project == "" || e.ID == "" || e.Kind == "" {
		return 0, platform.Validation
	}
	var identity struct {
		ID        string    `json:"event_id"`
		Kind      string    `json:"event_type"`
		Version   string    `json:"schema_version"`
		Timestamp time.Time `json:"timestamp"`
		SDK       struct {
			Name string `json:"name"`
		} `json:"sdk"`
	}
	if json.Unmarshal([]byte(e.JSON), &identity) != nil || identity.ID != e.ID || identity.Kind != e.Kind || identity.Version == "" || identity.Timestamp.IsZero() || identity.SDK.Name == "" || len(e.JSON) > 256*1024 {
		return 0, platform.Validation
	}
	storageID := strings.ToLower(e.ID)
	digest := sha256.Sum256([]byte(e.JSON))
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, dbError(ctx, err)
	}
	defer tx.Rollback()
	if credential != "" {
		// Serialize against revocation; PostgreSQL rechecks the predicate after
		// acquiring the row lock and SQLite serializes writers.
		result, err := tx.ExecContext(ctx, `UPDATE credentials SET revoked_at=revoked_at WHERE project_id=$1 AND credential_id=$2 AND kind='ingestion' AND revoked_at IS NULL AND expires_at>$3 AND EXISTS (SELECT 1 FROM collection_key_scopes sc WHERE sc.org_id=credentials.org_id AND sc.credential_id=credentials.credential_id AND sc.project_id=credentials.project_id AND sc.environment_id=$4)`, project, credential, time.Now().UTC().UnixMicro(), environment)
		if err != nil {
			return 0, dbError(ctx, err)
		}
		n, err := result.RowsAffected()
		if err != nil {
			return 0, dbError(ctx, err)
		}
		if n != 1 {
			return 0, platform.Unauthorized
		}
		// The lock may have waited; check expiry again after acquiring it.
		var current int
		err = tx.QueryRowContext(ctx, `SELECT 1 FROM credentials WHERE project_id=$1 AND credential_id=$2 AND revoked_at IS NULL AND expires_at>$3`, project, credential, time.Now().UTC().UnixMicro()).Scan(&current)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, platform.Unauthorized
		}
		if err != nil {
			return 0, dbError(ctx, err)
		}
	}
	received := s.clock.Now().UTC()
	insert, err := tx.ExecContext(ctx, "INSERT INTO event_dedup(project_id,event_id,digest,received_at,expires_at,environment_id) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(project_id,event_id) DO NOTHING", project, storageID, digest[:], received.UnixMicro(), received.Add(8*24*time.Hour).UnixMicro(), nullableEnvironment(environment))
	if err != nil {
		return 0, dbError(ctx, err)
	}
	n, err := insert.RowsAffected()
	if err != nil {
		return 0, dbError(ctx, err)
	}
	outcome := ingestion.Created
	if n == 0 {
		var old []byte
		err = tx.QueryRowContext(ctx, "SELECT digest FROM event_dedup WHERE project_id=$1 AND event_id=$2", project, storageID).Scan(&old)
		if err != nil {
			return 0, dbError(ctx, err)
		}
		if !hmac.Equal(old, digest[:]) {
			return 0, platform.Conflict
		}
		if credential != "" {
			var stored sql.NullString
			err = tx.QueryRowContext(ctx, "SELECT environment_id FROM event_dedup WHERE project_id=$1 AND event_id=$2", project, storageID).Scan(&stored)
			if errors.Is(err, sql.ErrNoRows) || (err == nil && (!stored.Valid || stored.String != environment)) {
				return 0, platform.Conflict
			}
			if err != nil {
				return 0, dbError(ctx, err)
			}
		}
		outcome = ingestion.PreviouslyCommitted
	} else {
		var env any
		if environment != "" {
			env = environment
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO events(project_id,event_id,wire_id,event_type,schema_version,sdk_name,occurred_at,received_at,environment_id) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)", project, storageID, e.ID, e.Kind, identity.Version, identity.SDK.Name, identity.Timestamp.UnixMicro(), received.UnixMicro(), env)
		if err != nil {
			return 0, dbError(ctx, err)
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO event_payloads(project_id,event_id,body) VALUES($1,$2,$3)", project, storageID, e.JSON)
		if err != nil {
			return 0, dbError(ctx, err)
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO jobs(project_id,job_id,job_type,idempotency_key,state,fencing_token,next_attempt_at) VALUES($1,$2,'process_event',$3,'pending',0,$4)", project, storageID, storageID, received.UnixMicro())
		if err != nil {
			return 0, dbError(ctx, err)
		}
	}
	if err = tx.Commit(); err != nil {
		return 0, dbError(ctx, err)
	}
	return outcome, nil
}
func (s *Store) Get(ctx context.Context, project platform.Project, id string) (privacy.Canonical, error) {
	var e privacy.Canonical
	if project == "" || id == "" {
		return e, platform.Validation
	}
	err := s.db.QueryRowContext(ctx, "SELECT wire_id,event_type,body FROM events JOIN event_payloads USING(project_id,event_id) WHERE project_id=$1 AND event_id=$2", project, strings.ToLower(id)).Scan(&e.ID, &e.Kind, &e.JSON)
	if err != nil {
		return privacy.Canonical{}, dbError(ctx, err)
	}
	return e, nil
}

type position struct {
	Project  platform.Project
	Kind     string
	Received int64
	ID       string
}

var encoding = base64.RawURLEncoding

func sign(key, data []byte) []byte {
	h := hmac.New(sha256.New, key)
	h.Write(data)
	return h.Sum(nil)
}
func (s *Store) mac(data []byte) []byte { return sign(s.signingKey, data) }

// AcceptPreviousKeys lets cursors signed with replaced keys be read. New cursors
// use only the current key.
func (s *Store) AcceptPreviousKeys(keys ...[]byte) error {
	for _, key := range keys {
		if len(key) < 32 {
			return platform.Validation
		}
		s.previousKeys = append(s.previousKeys, append([]byte(nil), key...))
	}
	return nil
}

func (s *Store) signed(data, signature []byte) bool {
	valid := hmac.Equal(s.mac(data), signature)
	for _, key := range s.previousKeys {
		valid = hmac.Equal(sign(key, data), signature) || valid
	}
	return valid
}
func (s *Store) cursor(p position) string {
	data, _ := json.Marshal(p)
	return encoding.EncodeToString(data) + "." + encoding.EncodeToString(s.mac(data))
}
func (s *Store) position(q events.Query) (position, error) {
	var p position
	if len(q.Cursor) > 4096 {
		return p, platform.Validation
	}
	a, b, ok := strings.Cut(q.Cursor, ".")
	data, err := encoding.Strict().DecodeString(a)
	sig, e := encoding.Strict().DecodeString(b)
	if !ok || err != nil || e != nil || !s.signed(data, sig) || json.Unmarshal(data, &p) != nil || p.Project != q.Project || p.Kind != q.Kind || p.ID == "" {
		return position{}, platform.Validation
	}
	return p, nil
}
func (s *Store) List(ctx context.Context, q events.Query) (events.Page, error) {
	var page events.Page
	if q.Project == "" || q.Limit < 1 || q.Limit > 100 {
		return page, platform.Validation
	}
	var p position
	if q.Cursor != "" {
		var err error
		p, err = s.position(q)
		if err != nil {
			return page, err
		}
	}
	rows, err := s.db.QueryContext(ctx, `SELECT wire_id,event_type,body,received_at,event_id FROM events JOIN event_payloads USING(project_id,event_id)
 WHERE project_id=$1 AND (event_type=$2 OR $2='') AND ($3=0 OR (received_at,event_id)>($4,$5))
 ORDER BY received_at,event_id LIMIT $6`, q.Project, q.Kind, boolInt(q.Cursor != ""), p.Received, afterID(p.ID), q.Limit+1)
	if err != nil {
		return page, dbError(ctx, err)
	}
	defer rows.Close()
	for rows.Next() {
		if len(page.Events) == q.Limit {
			page.Next = s.cursor(p)
			break
		}
		var e privacy.Canonical
		if err := rows.Scan(&e.ID, &e.Kind, &e.JSON, &p.Received, &p.ID); err != nil {
			return events.Page{}, dbError(ctx, err)
		}
		p.Project, p.Kind = q.Project, q.Kind
		page.Events = append(page.Events, e)
	}
	if err := rows.Err(); err != nil {
		return events.Page{}, dbError(ctx, err)
	}
	if ctx.Err() != nil {
		return events.Page{}, platform.Deadline
	}
	return page, nil
}
func afterID(id string) string {
	if id == "" {
		return "00000000-0000-0000-0000-000000000000"
	}
	return id
}
func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func nullableEnvironment(environment string) any {
	if environment == "" {
		return nil
	}
	return environment
}
