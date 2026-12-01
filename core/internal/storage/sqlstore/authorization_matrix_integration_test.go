//go:build integration

package sqlstore_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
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
	"github.com/supremexxx/argOS/core/migrations"
)

// Every resource operation of the management API is called by every role, with
// and without MFA proof, inside and outside the assigned project.
func TestAuthorizationMatrix(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db, _ := blankDatabase(t, engine)
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			must(migrations.Apply(ctx, db, engine))
			m := modelTest{t, db, engine}
			provisioner, err := sqlstore.NewProvisioner(db, engine)
			must(err)
			instance, err := provisioner.Initialize(ctx, sqlstore.InstanceSpec{Organization: "Example", Project: "mobile", Environment: "production", Owner: "organization_owner@example.test"}, "local-uid:1")
			must(err)
			tenancy, err := sqlstore.NewTenancy(db)
			must(err)
			second, err := tenancy.CreateProject(ctx, instance.Organization, instance.Owner, "web", "production", "local-uid:1")
			must(err)
			own, foreign := instance.Project, second.Project
			keys, err := sqlstore.NewCollectionKeys(db)
			must(err)
			environments, err := tenancy.ListEnvironments(ctx, foreign, 1)
			must(err)
			for range 4 {
				_, err = keys.Create(ctx, own, instance.Environment, "local-uid:1", time.Now().Add(time.Hour))
				must(err)
			}
			_, err = keys.Create(ctx, foreign, environments[0].ID, "local-uid:1", time.Now().Add(time.Hour))
			must(err)

			store, err := sqlstore.New(db, fixedClock{}, bytes.Repeat([]byte{1}, 32))
			must(err)
			ids := map[string]map[string]string{}
			for _, scope := range []struct {
				name    string
				project string
			}{{"own", string(own)}, {"foreign", string(foreign)}} {
				event := func(name string) string {
					id := key(scope.name + name)
					_, err := store.StoreAndEnqueue(ctx, platform.Project(scope.project), privacy.Canonical{ID: id, Kind: "error.exception", JSON: fmt.Sprintf(`{"event_id":%q,"event_type":"error.exception","schema_version":"1.0","sdk":{"name":"test"},"timestamp":"2026-11-29T00:00:00Z","payload":{"type":"ExampleError","message":"filtered","handled":false,"frames":[],"causes":[]}}`, id)})
					must(err)
					return id
				}
				grouped := event("grouped")
				queue, err := sqlstore.NewEventJobStore(db, engine, "error.exception")
				must(err)
				w := worker.Worker{Store: queue, Project: platform.Project(scope.project), Kind: "process_event", Owner: "matrix", LeaseDuration: 5 * time.Second, RenewInterval: time.Second, PollInterval: time.Second, Policy: jobs.DefaultRetryPolicy, RecoveryLimit: 10, Random: jobs.RandomJitter, Handle: processing.Event}
				if ok, err := w.RunOnce(ctx); !ok || err != nil {
					t.Fatal(ok, err)
				}
				var issue string
				must(db.QueryRow("SELECT issue_id FROM issue_occurrences WHERE event_id=$1", grouped).Scan(&issue))
				ids[scope.name] = map[string]string{"event": grouped, "issue": issue, "cancel": event("cancel"), "replay": event("replay")}
			}

			mfaKey := bytes.Repeat([]byte{7}, 32)
			mfa, err := sqlstore.NewMFA(db, mfaKey)
			must(err)
			hasher, err := identity.NewPasswordHasher(2)
			must(err)
			passwords, err := sqlstore.NewPasswords(db, hasher)
			must(err)
			members, err := sqlstore.NewMembers(db)
			must(err)
			admin, err := sqlstore.NewTokenAdmin(db)
			must(err)
			sessions, err := sqlstore.NewSessionStore(db)
			must(err)
			login, err := sqlstore.NewLogin(db, passwords, sessions, mfa)
			must(err)
			origin := "https://localhost"
			handler, err := bootstrap.ManagementHandlerWithCursorKey(db, engine, mfaKey, origin, nil)
			must(err)

			password := "a suitably unique passphrase 42"
			reads := []string{"listEvents", "getEvent", "similar", "listIssues", "getIssue"}
			// ADR 0002.
			permitted := map[authorization.Role][]string{
				authorization.Viewer:            reads,
				authorization.Developer:         append([]string{"triage"}, reads...),
				authorization.ProjectAdmin:      append([]string{"triage", "cancel", "replay"}, reads...),
				authorization.OrganizationOwner: append([]string{"triage", "cancel", "replay", "export"}, reads...),
			}
			operations := append([]string{"triage", "cancel", "replay", "export"}, reads...)
			triageStatus := 0
			call := func(operation, scope, into string, prepare func(*http.Request)) int {
				resource := ids[scope]
				target := map[string]string{"own": string(own), "foreign": string(foreign)}[into]
				base := origin + "/api/v1/projects/" + target
				method, path, body := "GET", "", ""
				switch operation {
				case "listEvents":
					path = "/events?limit=1"
				case "getEvent":
					path = "/events/" + resource["event"]
				case "similar":
					path = "/events/" + resource["event"] + "/similar-issues?limit=1"
				case "listIssues":
					path = "/issues?limit=1"
				case "getIssue":
					path = "/issues/" + resource["issue"]
				case "triage":
					triageStatus++
					method, path, body = "POST", "/issues/"+resource["issue"]+"/status", `{"status":"`+[]string{"investigating", "resolved"}[triageStatus%2]+`"}`
				case "cancel":
					m.ok("UPDATE jobs SET state='pending',attempt=0 WHERE job_id=$1", resource["cancel"])
					method, path = "POST", "/jobs/"+resource["cancel"]+"/cancel"
				case "replay":
					m.ok("UPDATE jobs SET state='dead_letter' WHERE job_id=$1", resource["replay"])
					method, path = "POST", "/jobs/"+resource["replay"]+"/replay"
				}
				request := httptest.NewRequest(method, base+path, strings.NewReader(body))
				prepare(request)
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, request)
				return response.Code
			}
			refused := func(status int) bool { return status == 401 || status == 403 || status == 404 }

			for _, role := range []authorization.Role{authorization.Viewer, authorization.Developer, authorization.ProjectAdmin, authorization.OrganizationOwner} {
				name := string(role) + "@example.test"
				user := instance.Owner
				if role != authorization.OrganizationOwner {
					member, err := members.Assign(ctx, own, name, role, "local-uid:1")
					must(err)
					user = member.User
				}
				must(passwords.Set(ctx, user, "local-uid:1", password))
				administrative := role == authorization.ProjectAdmin || role == authorization.OrganizationOwner
				var secret string
				if administrative {
					secret, err = mfa.Enroll(ctx, instance.Organization, user, "local-uid:1")
					must(err)
				}
				code := func() string {
					if !administrative {
						return ""
					}
					m.ok("UPDATE mfa_totp SET last_step=-1")
					return testOTP(secret, time.Now().Unix()/30)
				}
				var permissions []string
				for permission, operation := range map[string]string{"events.read": "listEvents", "issues.read": "listIssues", "issues.triage": "triage", "jobs.cancel": "cancel", "jobs.replay": "replay", "events.export": "export"} {
					if slices.Contains(permitted[role], operation) {
						permissions = append(permissions, permission)
					} else if _, err = admin.Create(ctx, own, user, "local-uid:1", time.Now().Add(time.Hour), []string{permission}); err == nil {
						t.Fatal(role, "obtained", permission)
					}
				}
				token, err := admin.Create(ctx, own, user, "local-uid:1", time.Now().Add(time.Hour), permissions)
				must(err)
				bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token.Secret) }
				if administrative {
					for _, operation := range operations {
						if status := call(operation, "own", "own", bearer); !refused(status) {
							t.Fatal(role, operation, "without MFA", status)
						}
					}
					request := httptest.NewRequest("POST", origin+"/api/v1/mfa/verify", strings.NewReader(`{"code":"`+code()+`"}`))
					bearer(request)
					response := httptest.NewRecorder()
					handler.ServeHTTP(response, request)
					if response.Code != http.StatusNoContent {
						t.Fatal(role, "MFA", response.Code)
					}
				}
				session, err := login.Authenticate(ctx, name, password, own, code())
				must(err)
				cookie := func(r *http.Request) {
					r.AddCookie(&http.Cookie{Name: "__Host-argos_session", Value: session.Session})
					r.Header.Set("Origin", origin)
					r.Header.Set("X-CSRF-Token", session.CSRF)
				}
				for _, credential := range []struct {
					name    string
					prepare func(*http.Request)
				}{{"token", bearer}, {"session", cookie}} {
					for _, operation := range operations {
						if operation == "export" {
							continue
						}
						status := call(operation, "own", "own", credential.prepare)
						if allowed := slices.Contains(permitted[role], operation); allowed != (status < 300) || (!allowed && !refused(status)) {
							t.Fatal(role, credential.name, operation, status)
						}
						// Outside the project, through either path.
						if status = call(operation, "foreign", "foreign", credential.prepare); !refused(status) {
							t.Fatal(role, credential.name, operation, "in another project", status)
						}
						if operation != "listEvents" && operation != "listIssues" {
							if status = call(operation, "foreign", "own", credential.prepare); !refused(status) {
								t.Fatal(role, credential.name, operation, "foreign resource", status)
							}
						}
					}
				}
				// Export takes a session and the password again.
				export := func(scope, into string, credential func(*http.Request)) int {
					target := map[string]string{"own": string(own), "foreign": string(foreign)}[into]
					body, err := json.Marshal(map[string]string{"login": name, "password": password})
					must(err)
					request := httptest.NewRequest("POST", origin+"/api/v1/projects/"+target+"/events/"+ids[scope]["event"]+"/export", bytes.NewReader(body))
					credential(request)
					response := httptest.NewRecorder()
					handler.ServeHTTP(response, request)
					return response.Code
				}
				if status := export("own", "own", cookie); slices.Contains(permitted[role], "export") != (status < 300) {
					t.Fatal(role, "export", status)
				}
				for what, status := range map[string]int{"token": export("own", "own", bearer), "other project": export("foreign", "foreign", cookie), "foreign event": export("foreign", "own", cookie)} {
					if !refused(status) {
						t.Fatal(role, "export", what, status)
					}
				}
				// Administration follows the same roles, for sessions only.
				admin2 := func(method, path, body string, credential func(*http.Request)) (int, string) {
					request := httptest.NewRequest(method, origin+path, strings.NewReader(body))
					credential(request)
					response := httptest.NewRecorder()
					handler.ServeHTTP(response, request)
					return response.Code, response.Body.String()
				}
				suffix := string(role)
				mine, theirs := "/api/v1/projects/"+string(own), "/api/v1/projects/"+string(foreign)
				later := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
				configure := []authorization.Role{authorization.ProjectAdmin, authorization.OrganizationOwner}
				manage := []authorization.Role{authorization.OrganizationOwner}
				var keyID string
				must(db.QueryRow("SELECT credential_id FROM credentials WHERE kind='ingestion' AND project_id=$1 AND revoked_at IS NULL LIMIT 1", own).Scan(&keyID))
				var foreignKey string
				must(db.QueryRow("SELECT credential_id FROM credentials WHERE kind='ingestion' AND project_id=$1 LIMIT 1", foreign).Scan(&foreignKey))
				administration := []struct {
					method, path, body string
					roles              []authorization.Role
					scoped             bool
				}{
					{"GET", "/members", "", manage, true},
					{"POST", "/members", `{"login":"guest-` + suffix + `@example.test","role":"viewer"}`, manage, true},
					{"POST", "/members/remove", `{"login":"guest-` + suffix + `@example.test"}`, manage, true},
					{"GET", "/environments", "", configure, true},
					{"POST", "/environments", `{"environment_name":"env-` + suffix + `"}`, configure, true},
					{"GET", "/collection-keys", "", configure, true},
					{"POST", "/collection-keys", `{"environment_id":"` + instance.Environment + `","expires_at":"` + later + `"}`, configure, true},
					// No overlap given: the default keeps the replaced key working.
					{"POST", "/collection-keys/" + keyID + "/rotate", `{"expires_at":"` + later + `"}`, configure, true},
					{"POST", "/collection-keys/" + keyID + "/revoke", `{}`, configure, true},
					{"GET", "/api/v1/organization/projects", "", manage, false},
					{"POST", "/api/v1/organization/projects", `{"project_slug":"p-` + suffix + `","environment_name":"production"}`, manage, false},
					{"GET", "/api/v1/organization/audit?limit=5", "", manage, false},
				}
				for _, entry := range administration {
					path := entry.path
					if entry.scoped {
						path = mine + path
					}
					allowed := slices.Contains(entry.roles, role)
					if status, _ := admin2(entry.method, path, entry.body, bearer); !refused(status) {
						t.Fatal(role, entry.path, "with a token", status)
					}
					if entry.scoped {
						if status, _ := admin2(entry.method, theirs+entry.path, entry.body, cookie); !refused(status) {
							t.Fatal(role, entry.path, "in another project", status)
						}
					}
					if entry.method == "POST" {
						if status, _ := admin2(entry.method, path, entry.body, func(r *http.Request) {
							r.AddCookie(&http.Cookie{Name: "__Host-argos_session", Value: session.Session})
							r.Header.Set("Origin", origin)
						}); !refused(status) {
							t.Fatal(role, entry.path, "without CSRF", status)
						}
					}
					// Without a current second factor nothing is administered.
					m.ok("UPDATE mfa_evidence SET verified_until=verified_until-86400000000")
					if status, _ := admin2(entry.method, path, entry.body, cookie); !refused(status) {
						t.Fatal(role, entry.path, "without MFA", status)
					}
					m.ok("UPDATE mfa_evidence SET verified_until=verified_until+86400000000")
					status, body := admin2(entry.method, path, entry.body, cookie)
					if allowed && strings.HasSuffix(entry.path, "/rotate") && m.number("SELECT COUNT(*) FROM credentials WHERE credential_id=$1 AND expires_at>$2", keyID, time.Now().Add(30*time.Minute).UnixMicro()) != 1 {
						t.Fatal(role, "rotation ended the replaced key at once", body)
					}
					if allowed != (status < 300) || (!allowed && !refused(status)) {
						t.Fatal(role, entry.method, entry.path, status, body)
					}
				}
				// A key of another project is out of reach through one's own.
				if status, _ := admin2("POST", mine+"/collection-keys/"+foreignKey+"/revoke", `{}`, cookie); !refused(status) {
					t.Fatal(role, "foreign key", status)
				}
				// A session without its CSRF secret changes nothing.
				if status := call("triage", "own", "own", func(r *http.Request) {
					r.AddCookie(&http.Cookie{Name: "__Host-argos_session", Value: session.Session})
					r.Header.Set("Origin", origin)
				}); !refused(status) {
					t.Fatal(role, "missing CSRF", status)
				}
				must(admin.Revoke(ctx, own, token.ID, "local-uid:1"))
				for _, operation := range operations {
					if status := call(operation, "own", "own", bearer); status != http.StatusUnauthorized && status != http.StatusNotFound {
						t.Fatal(role, operation, "revoked token", status)
					}
					for what, prepare := range map[string]func(*http.Request){
						"anonymous":      func(*http.Request) {},
						"collection key": func(r *http.Request) { r.Header.Set("Authorization", "Bearer argos_ingest_"+strings.Repeat("A", 43)) },
					} {
						if status := call(operation, "own", "own", prepare); !refused(status) {
							t.Fatal(operation, what, status)
						}
					}
				}
			}
		})
	}
}
