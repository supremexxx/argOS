//go:build integration

package sqlstore_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/supremexxx/argOS/core/internal/authorization"
	"github.com/supremexxx/argOS/core/internal/bootstrap"
	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/jobs"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/privacy"
	"github.com/supremexxx/argOS/core/internal/storage/processing"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/internal/storage/worker"
)

type apiAuth struct {
	principal identity.Principal
	err       error
}

func (a apiAuth) Authenticate(*http.Request) (identity.Principal, error) { return a.principal, a.err }

type apiAccess struct {
	project     platform.Project
	deniedIssue bool
}

func (a apiAccess) Check(_ context.Context, _ identity.Principal, action authorization.Action, r authorization.Resource) error {
	if action != authorization.Read || r.Project != a.project || (a.deniedIssue && r.Kind == "issues") {
		return platform.Forbidden
	}
	return nil
}

func TestSimilarityAPI(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			m := modelTest{t, db, engine}
			events, err := sqlstore.New(db, fixedClock{}, bytes.Repeat([]byte{1}, 32))
			if err != nil {
				t.Fatal(err)
			}
			jobsStore, err := sqlstore.NewEventJobStore(db, engine, "error.exception")
			if err != nil {
				t.Fatal(err)
			}
			w := worker.Worker{Store: jobsStore, Project: project("alpha"), Kind: "process_event", Owner: "test", LeaseDuration: time.Second, RenewInterval: 100 * time.Millisecond, PollInterval: time.Second, Policy: jobs.DefaultRetryPolicy, RecoveryLimit: 10, Random: jobs.RandomJitter, Handle: processing.Error}
			for _, item := range []struct{ name, msg string }{{"api-source", "request failed"}, {"api-candidate", "request failed temporarily"}} {
				id := key(item.name)
				e := privacy.Canonical{ID: id, Kind: "error.exception", JSON: fmt.Sprintf(`{"event_id":%q,"event_type":"error.exception","schema_version":"1.0","sdk":{"name":"test"},"timestamp":"2026-11-29T00:00:00Z","payload":{"type":"Error","message":%q,"handled":false,"frames":[{"function":"load"}],"causes":[]}}`, id, item.msg)}
				if _, err = events.StoreAndEnqueue(ctx, project("alpha"), e); err != nil {
					t.Fatal(err)
				}
				if ok, err := w.RunOnce(ctx); !ok || err != nil {
					t.Fatal(ok, err)
				}
			}
			auth := apiAuth{principal: identity.Member{UserID: "member"}}
			access := apiAccess{project: project("alpha")}
			h, err := bootstrap.SimilarityAPI(db, engine, auth, access)
			if err != nil {
				t.Fatal(err)
			}
			path := fmt.Sprintf("/api/v1/projects/%s/events/%s/similar-issues", project("alpha"), key("api-source"))
			call := func(handler http.Handler, method, path string) *httptest.ResponseRecorder {
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
				return rec
			}
			res := call(h, "GET", path+"?limit=10")
			if res.Code != 200 || res.Header().Get("Cache-Control") != "no-store" {
				t.Fatal(res.Code, res.Body)
			}
			var body struct {
				Suggestions []struct {
					IssueID  string  `json:"issue_id"`
					Score    float64 `json:"score"`
					Coverage float64 `json:"coverage"`
				} `json:"suggestions"`
			}
			if err = json.Unmarshal(res.Body.Bytes(), &body); err != nil || len(body.Suggestions) != 1 || body.Suggestions[0].Score < 80 {
				t.Fatal(body, err)
			}
			if m.number("SELECT COUNT(*) FROM issue_occurrences WHERE project_id=$1", project("alpha")) != 2 {
				t.Fatal("endpoint changed associations")
			}
			for _, bad := range []string{path + "?limit=0", path + "?limit=1&limit=2", path + "?unknown=x", path + "?limit=%zz"} {
				if got := call(h, "GET", bad).Code; got != 400 {
					t.Fatal(bad, got)
				}
			}
			if got := call(h, "POST", path).Code; got != 405 {
				t.Fatal(got)
			}
			forbidden, _ := bootstrap.SimilarityAPI(db, engine, auth, apiAccess{project: project("beta")})
			if got := call(forbidden, "GET", path).Code; got != 404 {
				t.Fatal("cross project", got)
			}
			hidden, _ := bootstrap.SimilarityAPI(db, engine, auth, apiAccess{project: project("alpha"), deniedIssue: true})
			rec := call(hidden, "GET", path)
			if rec.Code != 200 || !bytes.Contains(rec.Body.Bytes(), []byte(`"suggestions":[]`)) {
				t.Fatal("hidden issue", rec.Code, rec.Body)
			}
			noauth, _ := bootstrap.SimilarityAPI(db, engine, apiAuth{err: platform.Unauthorized}, access)
			if got := call(noauth, "GET", path).Code; got != 401 {
				t.Fatal(got)
			}
			collector, _ := bootstrap.SimilarityAPI(db, engine, apiAuth{principal: identity.Collector{Project: project("alpha"), KeyID: "key"}}, access)
			if got := call(collector, "GET", path).Code; got != 403 {
				t.Fatal(got)
			}
			if _, err = bootstrap.SimilarityAPI(db, engine, nil, access); err == nil {
				t.Fatal("missing authenticator")
			}
		})
	}
}
