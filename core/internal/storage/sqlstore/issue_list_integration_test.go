//go:build integration

package sqlstore_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/supremexxx/argOS/core/internal/events"
	"github.com/supremexxx/argOS/core/internal/grouping"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
)

func TestIssueList(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			m := modelTest{t, db, engine}
			store, err := sqlstore.New(db, fixedClock{}, bytes.Repeat([]byte{1}, 32))
			if err != nil {
				t.Fatal(err)
			}
			alpha, beta := project("alpha"), project("beta")
			issue := func(scope platform.Project, name, status string, updated int) {
				m.ok("INSERT INTO issues(project_id,issue_id,status,updated_at) VALUES($1,$2,$3,$4)", scope, key(name), status, updated)
			}
			issue(alpha, "newest", "new", 30)
			issue(alpha, "tied-one", "resolved", 20)
			issue(alpha, "tied-two", "new", 20)
			issue(beta, "foreign", "new", 40)
			// Event metadata is immutable, so each is received by its own clock.
			for index, name := range []string{"first", "second"} {
				receiver, err := sqlstore.New(db, atClock{at: time.Unix(1700000000+int64(index), 0)}, bytes.Repeat([]byte{1}, 32))
				if err != nil {
					t.Fatal(err)
				}
				received := event(name, "error.exception")
				received.JSON = strings.Replace(received.JSON, "{", `{"payload":{"type":"Error`+name+`"},`, 1)
				if _, err = receiver.StoreAndEnqueue(ctx, alpha, received); err != nil {
					t.Fatal(err)
				}
				m.ok("INSERT INTO issue_occurrences(project_id,event_id,issue_id) VALUES($1,$2,$3)", alpha, key(name), key("newest"))
			}
			first, err := store.ListIssues(ctx, grouping.IssueQuery{Project: alpha, Limit: 2})
			if err != nil || len(first.Issues) != 2 || first.Next == "" {
				t.Fatal(first, err)
			}
			top := first.Issues[0]
			if top.ID != key("newest") || top.Occurrences != 2 || top.LatestEvent != key("second") {
				t.Fatal("summary", top)
			}
			if top.Title != "" || top.Type != "" {
				t.Fatal("described without asking", top)
			}
			described, err := store.ListIssues(ctx, grouping.IssueQuery{Project: alpha, Limit: 1, Describe: true})
			if err != nil || described.Issues[0].Title != "Errorsecond" || described.Issues[0].Type != "error.exception" {
				t.Fatal("description", described, err)
			}
			rest, err := store.ListIssues(ctx, grouping.IssueQuery{Project: alpha, Limit: 2, Cursor: first.Next})
			if err != nil || len(rest.Issues) != 1 || rest.Next != "" || rest.Issues[0].ID == first.Issues[1].ID || rest.Issues[0].ID == top.ID || rest.Issues[0].Occurrences != 0 || rest.Issues[0].LatestEvent != "" {
				t.Fatal("second page", rest, err)
			}
			resolved, err := store.ListIssues(ctx, grouping.IssueQuery{Project: alpha, Status: "resolved", Limit: 10})
			if err != nil || len(resolved.Issues) != 1 || resolved.Issues[0].ID != key("tied-one") {
				t.Fatal("status filter", resolved, err)
			}
			for name, query := range map[string]grouping.IssueQuery{
				"other project": {Project: beta, Limit: 2, Cursor: first.Next},
				"other filter":  {Project: alpha, Status: "new", Limit: 2, Cursor: first.Next},
				"tampered":      {Project: alpha, Limit: 2, Cursor: "x" + first.Next},
				"limit":         {Project: alpha, Limit: 101},
			} {
				if _, err = store.ListIssues(ctx, query); !errors.Is(err, platform.Validation) {
					t.Fatal(name, err)
				}
			}
			if _, err = store.List(ctx, events.Query{Project: alpha, Limit: 2, Cursor: first.Next}); !errors.Is(err, platform.Validation) {
				t.Fatal("issue cursor paged events", err)
			}
		})
	}
}
