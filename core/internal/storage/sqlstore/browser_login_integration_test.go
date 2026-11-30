//go:build integration

package sqlstore_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/supremexxx/argOS/core/internal/bootstrap"
	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/jobs"
	"github.com/supremexxx/argOS/core/internal/privacy"
	"github.com/supremexxx/argOS/core/internal/storage/processing"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/internal/storage/worker"
)

func TestBrowserPasswordLogin(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			m := modelTest{t, db, engine}
			org, user, role := key("org"), key("browser-user"), key("browser-role")
			m.ok("INSERT INTO users VALUES($1,'browser-login')", user)
			m.ok("INSERT INTO memberships VALUES($1,$2)", org, user)
			m.ok("INSERT INTO roles VALUES($1,$2,'organization_owner')", org, role)
			for _, p := range []string{"events.read", "issues.read", "jobs.cancel", "issues.triage", "events.export"} {
				m.ok("INSERT INTO grants(org_id,project_id,user_id,role_id,permission) VALUES($1,$2,$3,$4,$5)", org, project("alpha"), user, role, p)
			}
			hasher, err := identity.NewPasswordHasher(2)
			if err != nil {
				t.Fatal(err)
			}
			passwords, err := sqlstore.NewPasswords(db, hasher)
			if err != nil {
				t.Fatal(err)
			}
			pass := "a unique browser passphrase 2749"
			if err = passwords.Set(ctx, user, "local", pass); err != nil {
				t.Fatal(err)
			}
			factor, err := sqlstore.NewMFA(db, bytes.Repeat([]byte{7}, 32))
			if err != nil {
				t.Fatal(err)
			}
			secret, err := factor.Enroll(ctx, org, user, "local")
			if err != nil {
				t.Fatal(err)
			}
			events, err := sqlstore.New(db, fixedClock{}, bytes.Repeat([]byte{1}, 32))
			if err != nil {
				t.Fatal(err)
			}
			jobStore, err := sqlstore.NewEventJobStore(db, engine, "error.exception")
			if err != nil {
				t.Fatal(err)
			}
			w := worker.Worker{Store: jobStore, Project: project("alpha"), Kind: "process_event", Owner: "worker", LeaseDuration: time.Second, RenewInterval: 100 * time.Millisecond, PollInterval: time.Second, Policy: jobs.DefaultRetryPolicy, RecoveryLimit: 10, Random: jobs.RandomJitter, Handle: processing.Error}
			for _, item := range []struct{ name, msg string }{{"browser-source", "failed request"}, {"browser-other", "failed request temporarily"}} {
				id := key(item.name)
				e := privacy.Canonical{ID: id, Kind: "error.exception", JSON: fmt.Sprintf(`{"event_id":%q,"event_type":"error.exception","schema_version":"1.0","sdk":{"name":"test"},"timestamp":"2026-11-29T00:00:00Z","payload":{"type":"Error","message":%q,"handled":false,"frames":[{"function":"load"}],"causes":[]}}`, id, item.msg)}
				if _, err = events.StoreAndEnqueue(ctx, project("alpha"), e); err != nil {
					t.Fatal(err)
				}
				if ok, err := w.RunOnce(ctx); !ok || err != nil {
					t.Fatal(ok, err)
				}
			}
			server := httptest.NewUnstartedServer(nil)
			origin := "https://" + server.Listener.Addr().String()
			handler, err := bootstrap.ManagementHandlerWithSessions(db, engine, bytes.Repeat([]byte{7}, 32), origin)
			if err != nil {
				t.Fatal(err)
			}
			server.Config.Handler = handler
			server.StartTLS()
			defer server.Close()
			client := server.Client()
			request := func(method, path, body, requestOrigin, csrf string, cookie *http.Cookie) *http.Response {
				req, err := http.NewRequest(method, server.URL+path, bytes.NewBufferString(body))
				if err != nil {
					t.Fatal(err)
				}
				if requestOrigin != "" {
					req.Header.Set("Origin", requestOrigin)
				}
				if csrf != "" {
					req.Header.Set("X-CSRF-Token", csrf)
				}
				if cookie != nil {
					req.AddCookie(cookie)
				}
				resp, err := client.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				return resp
			}
			login := func(password, code, source string) *http.Response {
				return request("POST", "/api/v1/session/login", fmt.Sprintf(`{"login":"browser-login","password":%q,"project_id":%q,"code":%q}`, password, project("alpha"), code), source, "", nil)
			}
			res := login(pass, "", "https://attacker.invalid")
			res.Body.Close()
			if res.StatusCode != 403 {
				t.Fatal("origin", res.StatusCode)
			}
			res = login("wrong password", "", origin)
			res.Body.Close()
			if res.StatusCode != 401 {
				t.Fatal("wrong password", res.StatusCode)
			}
			res = login(pass, "", origin)
			res.Body.Close()
			if res.StatusCode != 401 {
				t.Fatal("missing MFA", res.StatusCode)
			}
			res = login(pass, testOTP(secret, time.Now().Unix()/30), origin)
			var payload struct {
				CSRF string `json:"csrf_token"`
			}
			err = json.NewDecoder(res.Body).Decode(&payload)
			res.Body.Close()
			if res.StatusCode != 200 || err != nil || payload.CSRF == "" {
				t.Fatal("login", res.StatusCode, err)
			}
			cookies := res.Cookies()
			if len(cookies) != 1 {
				t.Fatal("cookie", cookies)
			}
			cookie := cookies[0]
			if cookie.Name != "__Host-argos_session" || !cookie.Secure || !cookie.HttpOnly || cookie.Path != "/" || cookie.Domain != "" || cookie.SameSite != http.SameSiteLaxMode {
				t.Fatal("cookie attributes", cookie)
			}
			path := fmt.Sprintf("/api/v1/projects/%s/events/%s/similar-issues", project("alpha"), key("browser-source"))
			res = request("GET", path, "", "", "", cookie)
			data, _ := io.ReadAll(res.Body)
			res.Body.Close()
			if res.StatusCode != 200 || !bytes.Contains(data, []byte(`"issue_id"`)) {
				t.Fatal("session access", res.StatusCode, string(data))
			}
			var issueID string
			if err = db.QueryRow("SELECT issue_id FROM issue_occurrences WHERE project_id=$1 AND event_id=$2", project("alpha"), key("browser-source")).Scan(&issueID); err != nil {
				t.Fatal(err)
			}
			issuePath := fmt.Sprintf("/api/v1/projects/%s/issues/%s", project("alpha"), issueID)
			res = request("GET", issuePath, "", "", "", cookie)
			res.Body.Close()
			if res.StatusCode != 200 {
				t.Fatal("browser issue access", res.StatusCode)
			}
			listPath := fmt.Sprintf("/api/v1/projects/%s/events", project("alpha"))
			res = request("GET", listPath, "", "", "", cookie)
			res.Body.Close()
			if res.StatusCode != 200 {
				t.Fatal("browser event list", res.StatusCode)
			}
			eventPath := fmt.Sprintf("/api/v1/projects/%s/events/%s", project("alpha"), key("browser-source"))
			res = request("GET", eventPath, "", "", "", cookie)
			res.Body.Close()
			if res.StatusCode != 200 {
				t.Fatal("browser event access", res.StatusCode)
			}
			exportPath := eventPath + "/export"
			exportBody := fmt.Sprintf(`{"login":"browser-login","password":%q}`, pass)
			foreignExport := fmt.Sprintf("/api/v1/projects/%s/events/%s/export", project("beta"), key("browser-source"))
			res = request("POST", foreignExport, exportBody, origin, payload.CSRF, cookie)
			res.Body.Close()
			if res.StatusCode != 404 {
				t.Fatal("cross-project export", res.StatusCode)
			}
			res = request("POST", exportPath, exportBody, origin, "", cookie)
			res.Body.Close()
			if res.StatusCode == 200 {
				t.Fatal("export without CSRF")
			}
			res = request("POST", exportPath, `{"login":"browser-login","password":"wrong"}`, origin, payload.CSRF, cookie)
			res.Body.Close()
			if res.StatusCode != 401 {
				t.Fatal("export wrong password", res.StatusCode)
			}
			res = request("POST", exportPath, `{"login":"browser-login","password":"wrong","password":"wrong"}`, origin, payload.CSRF, cookie)
			res.Body.Close()
			if res.StatusCode != 400 {
				t.Fatal("duplicate export password", res.StatusCode)
			}
			var sessionCred string
			if err = db.QueryRow("SELECT credential_id FROM credentials WHERE user_id=$1 AND kind='user_session' AND revoked_at IS NULL", user).Scan(&sessionCred); err != nil {
				t.Fatal(err)
			}
			m.ok("DELETE FROM token_permissions WHERE org_id=$1 AND credential_id=$2 AND permission='events.export'", org, sessionCred)
			res = request("POST", exportPath, exportBody, origin, payload.CSRF, cookie)
			res.Body.Close()
			if res.StatusCode != 404 {
				t.Fatal("export missing scope", res.StatusCode)
			}
			m.ok("INSERT INTO token_permissions VALUES($1,$2,'events.export')", org, sessionCred)
			res = request("POST", exportPath, exportBody, origin, payload.CSRF, cookie)
			exported, _ := io.ReadAll(res.Body)
			res.Body.Close()
			if res.StatusCode != 200 || !bytes.Contains(exported, []byte(key("browser-source"))) {
				t.Fatal("authorized export", res.StatusCode, string(exported))
			}
			if n := m.number("SELECT COUNT(*) FROM audit_logs WHERE action='event.export' AND resource=$1", key("browser-source")); n != 1 {
				t.Fatal("export audit", n)
			}
			m.ok("UPDATE roles SET name='developer' WHERE org_id=$1 AND role_id=$2", org, role)
			res = request("POST", exportPath, exportBody, origin, payload.CSRF, cookie)
			res.Body.Close()
			if res.StatusCode != 404 {
				t.Fatal("developer export", res.StatusCode)
			}
			m.ok("UPDATE roles SET name='organization_owner' WHERE org_id=$1 AND role_id=$2", org, role)
			if engine == "sqlite3" {
				m.ok(`CREATE TRIGGER deny_export BEFORE INSERT ON audit_logs WHEN NEW.action='event.export' BEGIN SELECT RAISE(ABORT,'test'); END`)
			} else {
				m.ok(`CREATE FUNCTION deny_export() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='event.export' THEN RAISE EXCEPTION 'test'; END IF; RETURN NEW; END $$`)
				m.ok(`CREATE TRIGGER deny_export BEFORE INSERT ON audit_logs FOR EACH ROW EXECUTE FUNCTION deny_export()`)
			}
			res = request("POST", exportPath, exportBody, origin, payload.CSRF, cookie)
			badExport, _ := io.ReadAll(res.Body)
			res.Body.Close()
			if res.StatusCode != 503 || bytes.Contains(badExport, []byte(key("browser-source"))) {
				t.Fatal("export audit failure", res.StatusCode, string(badExport))
			}
			if engine == "sqlite3" {
				m.ok("DROP TRIGGER deny_export")
			} else {
				m.ok("DROP TRIGGER deny_export ON audit_logs")
				m.ok("DROP FUNCTION deny_export()")
			}
			admin, err := sqlstore.NewTokenAdmin(db)
			if err != nil {
				t.Fatal(err)
			}
			pat, err := admin.Create(ctx, project("alpha"), user, "local", time.Now().Add(time.Hour), []string{"events.export"})
			if err != nil {
				t.Fatal(err)
			}
			req, err := http.NewRequest("POST", server.URL+exportPath, bytes.NewBufferString(exportBody))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+pat.Secret)
			req.Header.Set("Origin", origin)
			res, err = client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if res.StatusCode != 401 {
				t.Fatal("bearer export without session reauthentication", res.StatusCode)
			}
			triagePath := issuePath + "/status"
			res = request("POST", triagePath, `{"status":"acknowledged"}`, origin, "", cookie)
			res.Body.Close()
			if res.StatusCode == 204 {
				t.Fatal("triage without CSRF")
			}
			res = request("POST", triagePath, `{"status":"acknowledged"}`, origin, payload.CSRF, cookie)
			res.Body.Close()
			if res.StatusCode != 204 {
				t.Fatal("triage with CSRF", res.StatusCode)
			}
			m.ok("INSERT INTO jobs(project_id,job_id,job_type,idempotency_key,state,fencing_token,next_attempt_at) VALUES($1,$2,'test','browser-cancel','pending',0,0)", project("alpha"), key("browser-cancel"))
			jobPath := fmt.Sprintf("/api/v1/projects/%s/jobs/%s/cancel", project("alpha"), key("browser-cancel"))
			res = request("POST", jobPath, "", origin, "", cookie)
			res.Body.Close()
			if res.StatusCode == 204 {
				t.Fatal("job mutation without csrf")
			}
			res = request("POST", jobPath, "", origin, payload.CSRF, cookie)
			res.Body.Close()
			if res.StatusCode != 204 {
				t.Fatal("job mutation with csrf", res.StatusCode)
			}
			// Renew administrator MFA after its evidence expires. Both the cookie and
			// CSRF secret rotate, and the former cookie can no longer access data.
			m.ok("UPDATE mfa_evidence SET verified_until=0 WHERE org_id=$1", org)
			res = request("GET", path, "", "", "", cookie)
			res.Body.Close()
			if res.StatusCode != 404 {
				t.Fatal("expired MFA", res.StatusCode)
			}
			for _, protected := range []string{eventPath, issuePath, listPath} {
				res = request("GET", protected, "", "", "", cookie)
				res.Body.Close()
				if res.StatusCode != 404 {
					t.Fatal("expired MFA resource", protected, res.StatusCode)
				}
			}
			res = request("POST", exportPath, exportBody, origin, payload.CSRF, cookie)
			res.Body.Close()
			if res.StatusCode != 404 {
				t.Fatal("export expired MFA", res.StatusCode)
			}
			mfaPath := "/api/v1/session/mfa"
			code := testOTP(secret, time.Now().Unix()/30)
			res = request("POST", mfaPath, fmt.Sprintf(`{"code":%q}`, code), origin, "", cookie)
			res.Body.Close()
			if res.StatusCode != 404 {
				t.Fatal("MFA without CSRF", res.StatusCode)
			}
			m.ok("UPDATE mfa_totp SET last_step=-1 WHERE org_id=$1 AND user_id=$2", org, user)
			res = request("POST", mfaPath, fmt.Sprintf(`{"code":%q}`, code), origin, payload.CSRF, cookie)
			var renewal struct {
				CSRF string `json:"csrf_token"`
			}
			err = json.NewDecoder(res.Body).Decode(&renewal)
			res.Body.Close()
			if res.StatusCode != 200 || err != nil || renewal.CSRF == "" || renewal.CSRF == payload.CSRF || len(res.Cookies()) != 1 {
				t.Fatal("MFA renewal", res.StatusCode, err)
			}
			res2 := request("GET", path, "", "", "", cookie)
			res2.Body.Close()
			if res2.StatusCode != 401 {
				t.Fatal("old cookie remained valid", res2.StatusCode)
			}
			cookie = res.Cookies()[0]
			payload.CSRF = renewal.CSRF
			res = request("GET", path, "", "", "", cookie)
			res.Body.Close()
			if res.StatusCode != 200 {
				t.Fatal("renewed session", res.StatusCode)
			}
			for _, protected := range []string{eventPath, issuePath, listPath} {
				res = request("GET", protected, "", "", "", cookie)
				res.Body.Close()
				if res.StatusCode != 200 {
					t.Fatal("renewed MFA resource", protected, res.StatusCode)
				}
			}
			res = request("POST", "/api/v1/session/logout", "", origin, "", cookie)
			res.Body.Close()
			if res.StatusCode == 204 {
				t.Fatal("logout without csrf")
			}
			res = request("POST", "/api/v1/session/logout", "", "https://attacker.invalid", payload.CSRF, cookie)
			res.Body.Close()
			if res.StatusCode != 403 {
				t.Fatal("logout origin", res.StatusCode)
			}
			res = request("POST", "/api/v1/session/logout", "", origin, payload.CSRF, cookie)
			res.Body.Close()
			if res.StatusCode != 204 {
				t.Fatal("logout", res.StatusCode)
			}
			res = request("GET", path, "", "", "", cookie)
			res.Body.Close()
			if res.StatusCode != 401 {
				t.Fatal("logout did not revoke", res.StatusCode)
			}
			for _, protected := range []string{eventPath, issuePath, listPath} {
				res = request("GET", protected, "", "", "", cookie)
				res.Body.Close()
				if res.StatusCode != 401 {
					t.Fatal("logout resource", protected, res.StatusCode)
				}
			}
			// A password reset invalidates a live browser session.
			m.ok("UPDATE mfa_totp SET last_step=-1 WHERE org_id=$1 AND user_id=$2", org, user)
			res = login(pass, testOTP(secret, time.Now().Unix()/30), origin)
			var second struct {
				CSRF string `json:"csrf_token"`
			}
			err = json.NewDecoder(res.Body).Decode(&second)
			res.Body.Close()
			if res.StatusCode != 200 || err != nil {
				t.Fatal("second login", res.StatusCode, err)
			}
			secondCookie := res.Cookies()[0]
			if err = passwords.Set(ctx, user, "local", "another unique browser passphrase 5938"); err != nil {
				t.Fatal(err)
			}
			res = request("GET", path, "", "", "", secondCookie)
			res.Body.Close()
			if res.StatusCode != 401 {
				t.Fatal("password reset left session active", res.StatusCode)
			}

			res = request("POST", exportPath, exportBody, origin, second.CSRF, secondCookie)
			res.Body.Close()
			if res.StatusCode != 401 {
				t.Fatal("export after password change", res.StatusCode)
			}

			// Failed renewal consumes the rotated session and cannot leave the
			// original cookie usable with an elevated credential.
			m.ok("UPDATE mfa_totp SET last_step=-1 WHERE org_id=$1 AND user_id=$2", org, user)
			res = login("another unique browser passphrase 5938", testOTP(secret, time.Now().Unix()/30), origin)
			var third struct {
				CSRF string `json:"csrf_token"`
			}
			err = json.NewDecoder(res.Body).Decode(&third)
			res.Body.Close()
			if res.StatusCode != 200 || err != nil || len(res.Cookies()) != 1 {
				t.Fatal("third login", res.StatusCode, err)
			}
			thirdCookie := res.Cookies()[0]
			validCodes := map[string]bool{}
			for step := time.Now().Unix()/30 - 2; step <= time.Now().Unix()/30+2; step++ {
				validCodes[testOTP(secret, step)] = true
			}
			badCode := ""
			for n := 0; n < 10; n++ {
				candidate := fmt.Sprintf("%06d", n)
				if !validCodes[candidate] {
					badCode = candidate
					break
				}
			}
			res = request("POST", mfaPath, fmt.Sprintf(`{"code":%q}`, badCode), origin, third.CSRF, thirdCookie)
			res.Body.Close()
			if res.StatusCode != 404 {
				t.Fatal("invalid MFA code", res.StatusCode)
			}
			res = request("GET", path, "", "", "", thirdCookie)
			res.Body.Close()
			if res.StatusCode != 401 {
				t.Fatal("failed renewal retained old session", res.StatusCode)
			}

		})
	}
}
