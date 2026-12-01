package sqlstore

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"github.com/supremexxx/argOS/core/migrations"
)

// Anonymous challenges beyond the bound replace the oldest ones.
func TestCeremonyCapacityEvictsOldest(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "ceremonies.db")+"?_foreign_keys=on")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = migrations.Apply(ctx, db, "sqlite3"); err != nil {
		t.Fatal(err)
	}
	sessions, err := NewSessionStore(db)
	if err != nil {
		t.Fatal(err)
	}
	passkeys, err := NewPasskeys(db, "https://localhost", &Login{db: db, sessions: sessions})
	if err != nil {
		t.Fatal(err)
	}
	passkeys.capacity = 3
	now := time.Now()
	passkeys.now = func() time.Time { now = now.Add(time.Second); return now }
	var ids []string
	for range 6 {
		ceremony, err := passkeys.BeginSignIn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, ceremony.(Ceremony).ID)
	}
	var live int
	if err = db.QueryRow("SELECT COUNT(*) FROM passkey_ceremonies").Scan(&live); err != nil || live != 3 {
		t.Fatal(live, err)
	}
	if _, _, err = passkeys.consumeCeremony(ctx, ids[2], "sign_in", ""); err == nil {
		t.Fatal("evicted challenge accepted")
	}
	for _, id := range ids[3:] {
		if _, _, err = passkeys.consumeCeremony(ctx, id, "sign_in", ""); err != nil {
			t.Fatal("recent challenge lost", err)
		}
	}
}
