//go:build integration

package sqlstore_test

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/supremexxx/argOS/core/internal/jobs"
	"github.com/supremexxx/argOS/core/internal/privacy"
	"github.com/supremexxx/argOS/core/internal/storage/processing"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/internal/storage/worker"
)

func TestSimilaritySearch(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			m := modelTest{t, db, engine}
			events, err := sqlstore.New(db, fixedClock{}, bytes.Repeat([]byte{1}, 32))
			if err != nil {
				t.Fatal(err)
			}
			add := func(p, name, typ, msg string) {
				id := key(name)
				e := privacy.Canonical{ID: id, Kind: "error.exception", JSON: fmt.Sprintf(`{"event_id":%q,"event_type":"error.exception","schema_version":"1.0","sdk":{"name":"test"},"timestamp":"2026-11-29T00:00:00Z","payload":{"type":%q,"message":%q,"handled":false,"frames":[{"function":"load"}],"causes":[]}}`, id, typ, msg)}
				if _, err := events.StoreAndEnqueue(ctx, project(p), e); err != nil {
					t.Fatal(err)
				}
				store, err := sqlstore.NewEventJobStore(db, engine, "error.exception")
				if err != nil {
					t.Fatal(err)
				}
				w := worker.Worker{Store: store, Project: project(p), Kind: "process_event", Owner: "test", LeaseDuration: time.Second, RenewInterval: 100 * time.Millisecond, PollInterval: time.Second, Policy: jobs.DefaultRetryPolicy, RecoveryLimit: 10, Random: jobs.RandomJitter, Handle: processing.Error}
				if ok, err := w.RunOnce(ctx); !ok || err != nil {
					t.Fatal(ok, err)
				}
			}
			add("alpha", "target", "AccountError", "request failed HTTP 401")
			add("alpha", "candidate", "AccountError", "request failed temporarily HTTP 401")
			add("alpha", "candidate2", "AccountError", "request failed repeatedly HTTP 401")
			add("alpha", "wrongstatus", "AccountError", "request failed HTTP 500")
			add("alpha", "wrongtype", "OtherError", "request failed temporarily HTTP 401")
			add("beta", "otherproject", "AccountError", "request failed temporarily HTTP 401")
			s, err := sqlstore.NewSimilaritySearch(db, engine)
			if err != nil {
				t.Fatal(err)
			}
			result, err := s.Find(ctx, project("alpha"), key("target"), 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Matches) != 2 || result.Matches[0].Comparison.Classification != "possible_match" || result.Truncated {
				t.Fatal(result)
			}
			if m.number("SELECT COUNT(*) FROM issue_occurrences WHERE project_id=$1", project("alpha")) != 5 || m.number("SELECT COUNT(*) FROM issues WHERE project_id=$1", project("alpha")) != 5 {
				t.Fatal("search changed associations")
			}
			limited, err := s.Find(ctx, project("alpha"), key("target"), 1)
			if err != nil || len(limited.Matches) != 1 || !limited.Truncated {
				t.Fatal("limit", limited, err)
			}
			if _, err = s.Find(ctx, project("beta"), key("target"), 10); err == nil {
				t.Fatal("cross-project source accepted")
			}
			if _, err = s.Find(ctx, project("alpha"), key("target"), 0); err == nil {
				t.Fatal("invalid limit")
			}
		})
	}
}

func TestSimilarityTechnicalContext(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			m := modelTest{t, db, engine}
			events, err := sqlstore.New(db, fixedClock{}, bytes.Repeat([]byte{1}, 32))
			if err != nil {
				t.Fatal(err)
			}
			store, err := sqlstore.NewEventJobStore(db, engine, "error.exception")
			if err != nil {
				t.Fatal(err)
			}
			w := worker.Worker{Store: store, Project: project("alpha"), Kind: "process_event", Owner: "test", LeaseDuration: time.Second, RenewInterval: 100 * time.Millisecond, PollInterval: time.Second, Policy: jobs.DefaultRetryPolicy, RecoveryLimit: 10, Random: jobs.RandomJitter, Handle: processing.Error}
			add := func(name, message, platformName, sdk string) {
				id := key(name)
				platformField := ""
				if platformName != "" {
					platformField = fmt.Sprintf(`,"application":{"platform":%q}`, platformName)
				}
				e := privacy.Canonical{ID: id, Kind: "error.exception", JSON: fmt.Sprintf(`{"event_id":%q,"event_type":"error.exception","schema_version":"1.0","sdk":{"name":%q},"timestamp":"2026-11-29T00:00:00Z"%s,"payload":{"type":"Error","message":%q,"handled":false,"frames":[{"function":"load"}],"causes":[]}}`, id, sdk, platformField, message)}
				if _, err := events.StoreAndEnqueue(ctx, project("alpha"), e); err != nil {
					t.Fatal(err)
				}
				if ok, err := w.RunOnce(ctx); !ok || err != nil {
					t.Fatal(ok, err)
				}
			}
			add("context-source", "request failed", "android", "sdk")
			add("context-match", "request failed once", "android", "sdk")
			add("context-partial", "request failed twice", "", "sdk")
			add("context-sdk", "request failed thrice", "android", "other")
			add("context-platform", "request failed again", "ios", "sdk")
			search, err := sqlstore.NewSimilaritySearch(db, engine)
			if err != nil {
				t.Fatal(err)
			}
			result, err := search.Find(ctx, project("alpha"), key("context-source"), 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Matches) != 3 {
				t.Fatal("wrong candidate count", result)
			}
			seen := map[string]bool{}
			for _, match := range result.Matches {
				var eventID string
				if err := db.QueryRow("SELECT event_id FROM issue_occurrences WHERE project_id=$1 AND issue_id=$2", project("alpha"), match.IssueID).Scan(&eventID); err != nil {
					t.Fatal(err)
				}
				seen[eventID] = true
				switch eventID {
				case key("context-match"):
					if match.Comparison.TechnicalCoverage != 1 || match.Comparison.Technical != 1 {
						t.Fatal(match)
					}
				case key("context-partial"):
					if match.Comparison.TechnicalCoverage != 0.5 || match.Comparison.Technical != 1 {
						t.Fatal(match)
					}
				case key("context-sdk"):
					if match.Comparison.TechnicalCoverage != 1 || match.Comparison.Technical != 0.5 {
						t.Fatal(match)
					}
				default:
					t.Fatal("unexpected candidate", eventID)
				}
			}
			if seen[key("context-platform")] || m.number("SELECT COUNT(*) FROM issue_occurrences WHERE project_id=$1", project("alpha")) != 5 {
				t.Fatal("platform isolation or mutation")
			}
		})
	}
}
