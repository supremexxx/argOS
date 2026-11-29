//go:build integration

package sqlstore_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/supremexxx/argOS/core/internal/authorization"
	"github.com/supremexxx/argOS/core/internal/bootstrap"
	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
)

func testOTP(secret string, step int64) string {
	b, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		panic(err)
	}
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(step))
	mac := hmac.New(sha1.New, b)
	mac.Write(counter[:])
	sum := mac.Sum(nil)
	i := sum[len(sum)-1] & 15
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(sum[i:i+4])&0x7fffffff)%1000000)
}

func TestMFAIdentityPolicy(t *testing.T) {
	for _, engine := range []string{"sqlite3", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			db := database(t, engine)
			m := modelTest{t, db, engine}
			org, user, role, cred := key("org"), key("mfa-user"), key("mfa-role"), key("mfa-credential")
			m.ok("INSERT INTO users(user_id,identity_key) VALUES($1,'mfa-user')", user)
			m.ok("INSERT INTO memberships(org_id,user_id) VALUES($1,$2)", org, user)
			m.ok("INSERT INTO roles(org_id,role_id,name) VALUES($1,$2,'project_admin')", org, role)
			m.ok("INSERT INTO grants(org_id,project_id,user_id,role_id,permission) VALUES($1,$2,$3,$4,'events.read')", org, project("alpha"), user, role)
			m.ok("INSERT INTO roles(org_id,role_id,name) VALUES($1,$2,'viewer')", org, key("mfa-viewer"))
			m.ok("INSERT INTO grants(org_id,project_id,user_id,role_id,permission) VALUES($1,$2,$3,$4,'events.read')", org, project("alpha"), user, key("mfa-viewer"))
			raw := bytes.Repeat([]byte{42}, 32)
			hash := sha256.Sum256(raw)
			bearer := "argos_" + base64.RawURLEncoding.EncodeToString(raw)
			m.ok("INSERT INTO credentials(org_id,credential_id,project_id,user_id,kind,fingerprint,expires_at) VALUES($1,$2,$3,$4,'token',$5,$6)", org, cred, project("alpha"), user, hash[:], time.Now().Add(time.Hour).UnixMicro())
			m.ok("INSERT INTO token_permissions VALUES($1,$2,'events.read')", org, cred)
			events, err := sqlstore.New(db, fixedClock{}, bytes.Repeat([]byte{1}, 32))
			if err != nil {
				t.Fatal(err)
			}
			if _, err = events.StoreAndEnqueue(ctx, project("alpha"), event("mfa-event", "log")); err != nil {
				t.Fatal(err)
			}
			service, err := sqlstore.NewMFA(db, bytes.Repeat([]byte{7}, 32))
			if err != nil {
				t.Fatal(err)
			}
			secret, err := service.Enroll(ctx, org, user, "local-uid:1")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = service.Enroll(ctx, org, user, "local-uid:1"); !errors.Is(err, platform.Conflict) {
				t.Fatal("re-enroll", err)
			}
			var encrypted []byte
			if err = db.QueryRow("SELECT encrypted_secret FROM mfa_totp WHERE org_id=$1 AND user_id=$2", org, user).Scan(&encrypted); err != nil || bytes.Contains(encrypted, []byte(secret)) {
				t.Fatal("secret storage", err)
			}
			auth, err := sqlstore.NewManagementAccess(db)
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest("GET", "https://localhost/", nil)
			req.Header.Set("Authorization", "Bearer "+bearer)
			principal, err := auth.Authenticate(req)
			if err != nil {
				t.Fatal(err)
			}
			resource := authorization.Resource{Project: project("alpha"), Kind: "events", ID: key("mfa-event")}
			if err = auth.Check(ctx, principal, authorization.Read, resource); !errors.Is(err, platform.Forbidden) {
				t.Fatal("MFA bypass", err)
			}
			handler, err := bootstrap.ManagementHandlerWithMFA(db, engine, bytes.Repeat([]byte{7}, 32))
			if err != nil {
				t.Fatal(err)
			}
			server := httptest.NewTLSServer(handler)
			defer server.Close()
			code := testOTP(secret, time.Now().Unix()/30)
			request, err := http.NewRequest("POST", server.URL+"/api/v1/mfa/verify", bytes.NewBufferString(fmt.Sprintf(`{"code":%q}`, code)))
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Authorization", "Bearer "+bearer)
			response, err := server.Client().Do(request)
			if err != nil {
				t.Fatal(err)
			}
			response.Body.Close()
			if response.StatusCode != 204 {
				t.Fatal("verify", response.StatusCode)
			}
			if err = auth.Check(ctx, principal, authorization.Read, resource); err != nil {
				t.Fatal("policy with MFA", err)
			}
			secondRaw := bytes.Repeat([]byte{44}, 32)
			secondHash := sha256.Sum256(secondRaw)
			secondID := key("mfa-second")
			m.ok("INSERT INTO credentials(org_id,credential_id,project_id,user_id,kind,fingerprint,expires_at) VALUES($1,$2,$3,$4,'token',$5,$6)", org, secondID, project("alpha"), user, secondHash[:], time.Now().Add(time.Hour).UnixMicro())
			m.ok("INSERT INTO token_permissions VALUES($1,$2,'events.read')", org, secondID)
			secondRequest := httptest.NewRequest("GET", "https://localhost/", nil)
			secondRequest.Header.Set("Authorization", "Bearer argos_"+base64.RawURLEncoding.EncodeToString(secondRaw))
			secondPrincipal, err := auth.Authenticate(secondRequest)
			if err != nil {
				t.Fatal(err)
			}
			if err = auth.Check(ctx, secondPrincipal, authorization.Read, resource); !errors.Is(err, platform.Forbidden) {
				t.Fatal("proof reused for another token", err)
			}
			if err = service.Verify(ctx, principal, code); !errors.Is(err, platform.Forbidden) {
				t.Fatal("replayed OTP", err)
			}
			m.ok("UPDATE mfa_evidence SET verified_until=0 WHERE org_id=$1 AND credential_id=$2", org, cred)
			if err = auth.Check(ctx, principal, authorization.Read, resource); !errors.Is(err, platform.Forbidden) {
				t.Fatal("expired proof", err)
			}
			// A single counter can succeed once even when two verification requests race.
			m.ok("UPDATE mfa_totp SET last_step=-1,failures=0,blocked_until=0 WHERE org_id=$1 AND user_id=$2", org, user)
			outcomes := make(chan error, 2)
			var wg sync.WaitGroup
			for i := 0; i < 2; i++ {
				wg.Add(1)
				go func() { defer wg.Done(); outcomes <- service.Verify(ctx, principal, code) }()
			}
			wg.Wait()
			close(outcomes)
			success := 0
			for err := range outcomes {
				if err == nil {
					success++
				} else if !errors.Is(err, platform.Forbidden) {
					t.Fatal(err)
				}
			}
			if success != 1 {
				t.Fatal("replay race", success)
			}
			wrong := "000000"
			for _, step := range []int64{time.Now().Unix()/30 - 1, time.Now().Unix() / 30, time.Now().Unix()/30 + 1} {
				if testOTP(secret, step) == wrong {
					wrong = "999999"
					break
				}
			}
			for i := 0; i < 5; i++ {
				if err = service.Verify(ctx, principal, wrong); !errors.Is(err, platform.Forbidden) {
					t.Fatal("failure", err)
				}
			}
			if m.number("SELECT COUNT(*) FROM mfa_totp WHERE org_id=$1 AND user_id=$2 AND blocked_until>$3", org, user, time.Now().UnixMicro()) != 1 {
				t.Fatal("rate limit")
			}
			if err = service.Verify(ctx, principal, code); !errors.Is(err, platform.Forbidden) {
				t.Fatal("blocked factor accepted", err)
			}
			if err = service.Reset(ctx, org, user, "local-uid:1"); err != nil {
				t.Fatal("reset", err)
			}
			if m.number("SELECT COUNT(*) FROM mfa_evidence WHERE org_id=$1 AND credential_id=$2", org, cred) != 0 {
				t.Fatal("proof survived reset")
			}
			if m.number("SELECT COUNT(*) FROM audit_logs WHERE org_id=$1 AND action='mfa.reset'", org) != 1 {
				t.Fatal("missing reset audit")
			}
			if err = auth.Check(ctx, principal, authorization.Read, resource); !errors.Is(err, platform.Forbidden) {
				t.Fatal("reset bypass", err)
			}
			m.ok("INSERT INTO roles(org_id,role_id,name) VALUES($1,$2,'custom-admin')", org, key("custom-admin"))
			m.ok("INSERT INTO grants(org_id,project_id,user_id,role_id,permission) VALUES($1,$2,$3,$4,'issues.read')", org, project("alpha"), user, key("custom-admin"))
			m.ok("INSERT INTO audit_logs(org_id,audit_id,actor,action,result,resource,recorded_at) VALUES($1,$2,'test','revoke','success','grant',1)", org, key("admin-revoke"))
			m.ok("UPDATE grants SET revoked_audit_id=$1 WHERE project_id=$2 AND user_id=$3 AND role_id=$4", key("admin-revoke"), project("alpha"), user, role)
			if err = auth.Check(ctx, principal, authorization.Read, resource); !errors.Is(err, platform.Forbidden) {
				t.Fatal("unknown privileged role bypass", err)
			}

			m.ok("UPDATE credentials SET revoked_at=$1 WHERE org_id=$2 AND credential_id=$3", time.Now().UnixMicro(), org, cred)
			if err = auth.Check(ctx, principal, authorization.Read, resource); !errors.Is(err, platform.Forbidden) {
				t.Fatal("revoked credential", err)
			}
			if _, ok := principal.(identity.Member); !ok {
				t.Fatal("principal")
			}
		})
	}
}
