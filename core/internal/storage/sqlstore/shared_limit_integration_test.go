//go:build integration

package sqlstore_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/supremexxx/argOS/core/internal/events"
	"github.com/supremexxx/argOS/core/internal/grouping"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/privacy"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
)

func TestSharedLimitAndCursorKeys(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			limiter, err := sqlstore.NewSharedLimiter(db, 1000)
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if ok, _ := limiter.Allow("192.0.2.1"); !ok {
					t.Fatal("attempt refused")
				}
			}
			m := modelTest{t, db, engine}
			if m.number("SELECT SUM(attempts) FROM rate_windows") != 2 {
				t.Fatal("attempts not recorded")
			}

			oldKey, newKey := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
			before, err := sqlstore.New(db, fixedClock{}, oldKey)
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"first", "second"} {
				id := key("cursor-" + name)
				if _, err = before.StoreAndEnqueue(ctx, project("alpha"), privacy.Canonical{ID: id, Kind: "log.entry", JSON: fmt.Sprintf(`{"event_id":%q,"event_type":"log.entry","schema_version":"1.0","sdk":{"name":"test"},"timestamp":"2026-11-29T00:00:00Z"}`, id)}); err != nil {
					t.Fatal(err)
				}
			}
			m.ok("INSERT INTO issues(project_id,issue_id,status,updated_at) VALUES($1,$2,'new',2),($1,$3,'new',1)", project("alpha"), key("issue-one"), key("issue-two"))
			page, err := before.List(ctx, events.Query{Project: project("alpha"), Limit: 1})
			if err != nil || page.Next == "" {
				t.Fatal(err)
			}
			incidents, err := before.ListIssues(ctx, grouping.IssueQuery{Project: project("alpha"), Limit: 1})
			if err != nil || incidents.Next == "" {
				t.Fatal(err)
			}
			after, err := sqlstore.New(db, fixedClock{}, newKey)
			if err != nil {
				t.Fatal(err)
			}
			check := func(accepted bool) {
				t.Helper()
				_, eventError := after.List(ctx, events.Query{Project: project("alpha"), Limit: 1, Cursor: page.Next})
				_, issueError := after.ListIssues(ctx, grouping.IssueQuery{Project: project("alpha"), Limit: 1, Cursor: incidents.Next})
				for _, err := range []error{eventError, issueError} {
					if accepted != (err == nil) || (!accepted && !errors.Is(err, platform.Validation)) {
						t.Fatal("cursor", accepted, err)
					}
				}
			}
			check(false)
			if err = after.AcceptPreviousKeys([]byte("short")); !errors.Is(err, platform.Validation) {
				t.Fatal("short key", err)
			}
			if err = after.AcceptPreviousKeys(oldKey); err != nil {
				t.Fatal(err)
			}
			check(true)
		})
	}
}
