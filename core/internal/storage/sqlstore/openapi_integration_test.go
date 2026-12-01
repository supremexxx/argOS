//go:build integration

package sqlstore_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/supremexxx/argOS/core/internal/bootstrap"
	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/jobs"
	"github.com/supremexxx/argOS/core/internal/privacy"
	"github.com/supremexxx/argOS/core/internal/storage/processing"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/internal/storage/worker"
	"github.com/supremexxx/argOS/core/migrations"
)

type apiOperation struct {
	ID        string                `json:"operationId"`
	Security  []map[string][]string `json:"security"`
	Responses map[string]struct {
		Content map[string]struct {
			Schema struct {
				Ref string `json:"$ref"`
			} `json:"schema"`
		} `json:"content"`
	} `json:"responses"`
	method, path string
}

// Every operation of the published description is called on the real handler.
func TestManagementContract(t *testing.T) {
	raw, err := os.ReadFile("../../../../protocol/openapi/management.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths      map[string]map[string]apiOperation `json:"paths"`
		Components struct {
			Schemas map[string]struct {
				Required []string `json:"required"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err = json.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	operations := map[string]apiOperation{}
	for path, methods := range spec.Paths {
		for method, operation := range methods {
			operation.method, operation.path = strings.ToUpper(method), path
			if _, repeated := operations[operation.ID]; operation.ID == "" || repeated {
				t.Fatal("operation identifier", path, method)
			}
			operations[operation.ID] = operation
		}
	}
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db, _ := blankDatabase(t, engine)
			if err := migrations.Apply(ctx, db, engine); err != nil {
				t.Fatal(err)
			}
			m := modelTest{t, db, engine}
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			provisioner, err := sqlstore.NewProvisioner(db, engine)
			must(err)
			instance, err := provisioner.Initialize(ctx, sqlstore.InstanceSpec{Organization: "Example", Project: "mobile", Environment: "production", Owner: "owner@example.test"}, "local-uid:1")
			must(err)
			hasher, err := identity.NewPasswordHasher(2)
			must(err)
			passwords, err := sqlstore.NewPasswords(db, hasher)
			must(err)
			password := "a suitably unique passphrase 42"
			must(passwords.Set(ctx, instance.Owner, "local-uid:1", password))
			mfaKey := bytes.Repeat([]byte{7}, 32)
			mfa, err := sqlstore.NewMFA(db, mfaKey)
			must(err)
			secret, err := mfa.Enroll(ctx, instance.Organization, instance.Owner, "local-uid:1")
			must(err)
			admin, err := sqlstore.NewTokenAdmin(db)
			must(err)
			token, err := admin.Create(ctx, instance.Project, instance.Owner, "local-uid:1", time.Now().Add(time.Hour), instance.Permissions)
			must(err)
			store, err := sqlstore.New(db, fixedClock{}, bytes.Repeat([]byte{1}, 32))
			must(err)
			failure := func(name string) string {
				id := key(name)
				_, err := store.StoreAndEnqueue(ctx, instance.Project, privacy.Canonical{ID: id, Kind: "error.exception", JSON: fmt.Sprintf(`{"event_id":%q,"event_type":"error.exception","schema_version":"1.0","sdk":{"name":"test"},"timestamp":"2026-11-29T00:00:00Z","payload":{"type":"ExampleError","message":"filtered","handled":false,"frames":[],"causes":[]}}`, id)})
				must(err)
				return id
			}
			grouped := failure("contract-grouped")
			queue, err := sqlstore.NewEventJobStore(db, engine, "error.exception")
			must(err)
			w := worker.Worker{Store: queue, Project: instance.Project, Kind: "process_event", Owner: "contract", LeaseDuration: 5 * time.Second, RenewInterval: time.Second, PollInterval: time.Second, Policy: jobs.DefaultRetryPolicy, RecoveryLimit: 10, Random: jobs.RandomJitter, Handle: processing.Error}
			if ok, err := w.RunOnce(ctx); !ok || err != nil {
				t.Fatal(ok, err)
			}
			var issue string
			must(db.QueryRow("SELECT issue_id FROM issue_occurrences WHERE event_id=$1", grouped).Scan(&issue))
			cancellable, dead := failure("contract-cancel"), failure("contract-replay")
			m.ok("UPDATE jobs SET state='dead_letter' WHERE job_id=$1", dead)

			origin := "https://localhost"
			handler, err := bootstrap.ManagementHandlerWithCursorKey(db, engine, mfaKey, origin, nil)
			must(err)
			var cookie *http.Cookie
			csrf := ""
			// A fresh code for the current step; the replay guard is tested elsewhere.
			code := func() string {
				m.ok("UPDATE mfa_totp SET last_step=-1")
				return testOTP(secret, time.Now().Unix()/30)
			}
			send := func(operation apiOperation, ids map[string]string, query, body, credential string) *httptest.ResponseRecorder {
				path := operation.path
				for name, value := range ids {
					path = strings.ReplaceAll(path, "{"+name+"}", value)
				}
				request := httptest.NewRequest(operation.method, origin+path+query, strings.NewReader(body))
				switch credential {
				case "token":
					request.Header.Set("Authorization", "Bearer "+token.Secret)
				case "session":
					request.AddCookie(cookie)
					request.Header.Set("Origin", origin)
					request.Header.Set("X-CSRF-Token", csrf)
				case "origin":
					request.Header.Set("Origin", origin)
				}
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, request)
				return response
			}
			ids := map[string]string{"project_id": string(instance.Project), "event_id": grouped, "issue_id": issue}
			called := map[string]bool{}
			call := func(id, jobID, query, body, credential string) map[string]any {
				t.Helper()
				operation, ok := operations[id]
				if !ok {
					t.Fatal("undocumented operation", id)
				}
				ids["job_id"] = jobID
				response := send(operation, ids, query, body, credential)
				documented, ok := operation.Responses[strconv.Itoa(response.Code)]
				if !ok || response.Code >= 300 {
					t.Fatal(id, response.Code, response.Body.String())
				}
				var fields map[string]any
				if media, ok := documented.Content["application/json"]; ok {
					must(json.Unmarshal(response.Body.Bytes(), &fields))
					name := strings.TrimPrefix(media.Schema.Ref, "#/components/schemas/")
					for _, field := range spec.Components.Schemas[name].Required {
						if _, present := fields[field]; !present {
							t.Fatal(id, "missing field", field)
						}
					}
					if name == "Session" {
						cookies := response.Result().Cookies()
						if len(cookies) != 1 {
							t.Fatal(id, "session cookie")
						}
						cookie, csrf = cookies[0], fields["csrf_token"].(string)
					}
				}
				called[id] = true
				return fields
			}
			call("getLiveness", "", "", "", "")
			call("getReadiness", "", "", "", "")
			call("verifyTokenMFA", "", "", fmt.Sprintf(`{"code":%q}`, code()), "token")
			call("listEvents", "", "?limit=10", "", "token")
			call("getEvent", "", "", "", "token")
			call("listSimilarIssues", "", "?limit=5", "", "token")
			call("listIssues", "", "?limit=10&status=new", "", "token")
			call("getIssue", "", "", "", "token")
			call("setIssueStatus", "", "", `{"status":"investigating"}`, "token")
			call("cancelJob", cancellable, "", "", "token")
			call("replayJob", dead, "", "", "token")
			call("createSession", "", "", fmt.Sprintf(`{"login":"owner@example.test","password":%q,"project_id":%q,"code":%q}`, password, instance.Project, code()), "origin")
			call("renewSessionMFA", "", "", fmt.Sprintf(`{"code":%q}`, code()), "session")
			if response := send(operations["createSession"], ids, "", `{"login":"owner@example.test","password":"wrong passphrase entirely","project_id":"`+string(instance.Project)+`"}`, "origin"); response.Code != http.StatusUnauthorized || m.number("SELECT COUNT(*) FROM audit_logs WHERE action='session.password_refused'") != 1 {
				t.Fatal("refused sign-in not audited", response.Code)
			}
			// Signing in over a session replaces it.
			previous := cookie
			call("createSession", "", "", fmt.Sprintf(`{"login":"owner@example.test","password":%q,"project_id":%q,"code":%q}`, password, instance.Project, code()), "session")
			current := cookie
			cookie = previous
			if response := send(operations["getIssue"], ids, "", "", "session"); response.Code != http.StatusUnauthorized {
				t.Fatal("replaced session still works", response.Code)
			}
			cookie = current
			call("exportEvent", "", "", fmt.Sprintf(`{"login":"owner@example.test","password":%q}`, password), "session")
			later := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
			call("listMembers", "", "", "", "session")
			call("assignMember", "", "", `{"login":"viewer@example.test","role":"viewer"}`, "session")
			call("removeMember", "", "", `{"login":"viewer@example.test"}`, "session")
			call("listEnvironments", "", "", "", "session")
			call("createEnvironment", "", "", `{"environment_name":"staging"}`, "session")
			created := call("createCollectionKey", "", "", fmt.Sprintf(`{"environment_id":%q,"expires_at":%q}`, instance.Environment, later), "session")
			call("listCollectionKeys", "", "", "", "session")
			ids["key_id"] = created["id"].(string)
			rotated := call("rotateCollectionKey", "", "", fmt.Sprintf(`{"expires_at":%q,"overlap_seconds":0}`, later), "session")
			ids["key_id"] = rotated["id"].(string)
			call("revokeCollectionKey", "", "", `{}`, "session")
			call("listProjects", "", "", "", "session")
			call("createProject", "", "", `{"project_slug":"web","environment_name":"production"}`, "session")
			call("listAudit", "", "?limit=5", "", "session")
			device := newAuthenticator(t, origin)
			ceremony := call("beginPasskeyRegistration", "", "", fmt.Sprintf(`{"password":%q,"code":%q}`, password, code()), "session")
			call("registerPasskey", "", "", fmt.Sprintf(`{"ceremony_id":%q,"label":"laptop","credential":%s}`, ceremonyID(t, ceremony), device.create(ceremony)), "session")
			ceremony = call("beginPasskeySignIn", "", "", `{}`, "origin")
			call("createPasskeySession", "", "", fmt.Sprintf(`{"ceremony_id":%q,"project_id":%q,"credential":%s}`, ceremonyID(t, ceremony), instance.Project, device.assert(ceremony)), "session")
			call("deleteSession", "", "", "", "session")
			// Initialization needs its own empty instance.
			empty, _ := blankDatabase(t, engine)
			must(migrations.Apply(ctx, empty, engine))
			first, err := sqlstore.NewProvisioner(empty, engine)
			must(err)
			bootstrapToken, _, err := first.CreateBootstrapToken(ctx, time.Hour)
			must(err)
			initialized := handler
			handler, err = bootstrap.ManagementHandlerWithCursorKey(empty, engine, mfaKey, origin, nil)
			must(err)
			call("bootstrapInstance", "", "", fmt.Sprintf(`{"bootstrap_token":%q,"organization_name":"Example","project_slug":"mobile","environment_name":"production","login":"owner@example.test","password":%q}`, bootstrapToken, password), "origin")
			handler = initialized
			if len(called) != len(operations) {
				t.Fatal("operations not exercised", len(called), len(operations))
			}
			ids["job_id"] = cancellable
			for id, operation := range operations {
				if len(operation.Security) == 0 {
					continue
				}
				response := send(operation, ids, "", "", "")
				if _, ok := operation.Responses[strconv.Itoa(response.Code)]; !ok || (response.Code != http.StatusUnauthorized && response.Code != http.StatusForbidden) {
					t.Fatal("anonymous call", id, response.Code)
				}
			}
		})
	}
}
