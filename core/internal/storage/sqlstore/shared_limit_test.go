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

// The statement itself runs on PostgreSQL in TestSharedLimitAndCursorKeys.
func TestSharedLimitWindows(t *testing.T) {
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "limits.db")+"?_foreign_keys=on")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = migrations.Apply(context.Background(), db, "sqlite3"); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1800000030, 0)
	var replicas [2]*SharedLimiter
	for i := range replicas {
		if replicas[i], err = NewSharedLimiter(db, 3); err != nil {
			t.Fatal(err)
		}
		replicas[i].now = func() time.Time { return now }
	}
	for i := range 3 {
		if ok, _ := replicas[i%2].Allow("192.0.2.1"); !ok {
			t.Fatal("refused within the limit", i)
		}
	}
	if ok, wait := replicas[1].Allow("192.0.2.1"); ok || wait != 30*time.Second {
		t.Fatal("replicas did not share the budget", ok, wait)
	}
	if ok, _ := replicas[0].Allow("192.0.2.2"); !ok {
		t.Fatal("another client was refused")
	}
	now = now.Add(2 * time.Minute)
	if ok, _ := replicas[0].Allow("192.0.2.1"); !ok {
		t.Fatal("window did not reset")
	}
	var rows int
	if err = db.QueryRow("SELECT COUNT(*) FROM rate_windows").Scan(&rows); err != nil || rows != 1 {
		t.Fatal("old windows kept", rows, err)
	}
	db.Close()
	if ok, wait := replicas[0].Allow("192.0.2.1"); ok || wait <= 0 {
		t.Fatal("allowed without storage")
	}
}
