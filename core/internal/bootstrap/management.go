package bootstrap

import (
	"context"
	"crypto/rand"
	"database/sql"
	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
	"net/http"
	"net/url"
	"strings"

	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/internal/transport"
)

// ManagementHandler mounts the management route with database-backed token
// authentication and per-resource authorization.
func ManagementHandler(db *sql.DB, engine string) (http.Handler, error) {
	return ManagementHandlerWithMFA(db, engine, nil)
}

// ManagementHandlerWithMFA enables TOTP verification when a 32-byte key is supplied.
func ManagementHandlerWithMFA(db *sql.DB, engine string, key []byte) (http.Handler, error) {
	return ManagementHandlerWithSessions(db, engine, key, "")
}

// ManagementHandlerWithSessions enables browser login only for a configured HTTPS origin.
func ManagementHandlerWithSessions(db *sql.DB, engine string, key []byte, origin string) (http.Handler, error) {
	return ManagementHandlerWithCursorKey(db, engine, key, origin, nil)
}

func validOriginSetting(origin string) bool {
	u, err := url.Parse(origin)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil && u.Path == "" && u.RawQuery == "" && u.Fragment == ""
}

// ManagementHandlerWithCursorKey permits stable cursors across restarts and replicas.
func ManagementHandlerWithCursorKey(db *sql.DB, engine string, key []byte, origin string, cursorKey []byte, previousCursorKeys ...[]byte) (http.Handler, error) {
	if (len(cursorKey) != 0 && len(cursorKey) != 32) || (len(cursorKey) == 0 && len(previousCursorKeys) > 0) {
		return nil, platform.Validation
	}
	if origin != "" && !validOriginSetting(origin) {
		return nil, platform.Validation
	}
	access, err := sqlstore.NewManagementAccess(db)
	if err != nil {
		return nil, err
	}
	var auth transport.Authenticator = access
	var sessions *sqlstore.SessionStore
	if origin != "" {
		sessions, err = sqlstore.NewSessionStore(db)
		if err != nil {
			return nil, err
		}
		auth = transport.BrowserAuth{Bearer: access, Sessions: sessions, Origin: origin}
	}
	endpoint, err := SimilarityAPI(db, engine, auth, access)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.Handle("/health/", transport.NewHealthHandler(func(ctx context.Context) error { return sqlstore.CheckSchema(ctx, db) }))
	jobStore, err := sqlstore.NewJobStore(db, engine)
	if err != nil {
		return nil, err
	}
	jobEndpoint := transport.JobsHandler{Auth: auth, Jobs: jobStore}
	eventEndpoint := transport.EventHandler{Auth: auth, Events: access}
	issueEndpoint := transport.IssueHandler{Auth: auth, Issues: access}
	triageEndpoint := transport.IssueTriageHandler{Auth: auth, Issues: jobStore}
	if len(cursorKey) == 0 {
		cursorKey = make([]byte, 32)
		if _, err = rand.Read(cursorKey); err != nil {
			return nil, platform.Unavailable
		}
	}
	eventStore, err := sqlstore.New(db, platform.SystemClock{}, cursorKey)
	if err != nil {
		return nil, err
	}
	if err = eventStore.AcceptPreviousKeys(previousCursorKeys...); err != nil {
		return nil, err
	}
	var administration http.Handler
	if origin != "" {
		service, err := sqlstore.NewAdministration(db)
		if err != nil {
			return nil, err
		}
		administration = transport.AdministrationHandler{Auth: auth, Service: service}
		mux.Handle("/api/v1/organization/", administration)
	}
	listEndpoint := transport.EventListHandler{Auth: auth, Access: access, Events: eventStore}
	var exportEndpoint http.Handler
	if origin != "" {
		hasher, err := identity.NewPasswordHasher(2)
		if err != nil {
			return nil, err
		}
		passwords, err := sqlstore.NewPasswords(db, hasher)
		if err != nil {
			return nil, err
		}
		exporter, err := sqlstore.NewEventExporter(jobStore, passwords)
		if err != nil {
			return nil, err
		}
		exportEndpoint = transport.EventExportHandler{Auth: auth, Exporter: exporter}
	}
	issueListEndpoint := transport.IssueListHandler{Auth: auth, Access: access, Issues: eventStore}
	mux.HandleFunc("/api/v1/projects/", func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if len(parts) > 4 && parts[4] == "jobs" {
			jobEndpoint.ServeHTTP(w, r)
			return
		}
		if len(parts) == 7 && parts[4] == "events" && parts[6] == "export" && exportEndpoint != nil {
			exportEndpoint.ServeHTTP(w, r)
			return
		}
		if len(parts) == 5 && parts[4] == "events" {
			listEndpoint.ServeHTTP(w, r)
			return
		}
		if len(parts) == 5 && parts[4] == "issues" {
			issueListEndpoint.ServeHTTP(w, r)
			return
		}
		if len(parts) == 6 && parts[4] == "events" {
			eventEndpoint.ServeHTTP(w, r)
			return
		}
		if len(parts) == 7 && parts[4] == "issues" && parts[6] == "status" {
			triageEndpoint.ServeHTTP(w, r)
			return
		}
		if len(parts) == 6 && parts[4] == "issues" {
			issueEndpoint.ServeHTTP(w, r)
			return
		}
		if administration != nil && len(parts) > 4 && (parts[4] == "members" || parts[4] == "environments" || parts[4] == "collection-keys") {
			administration.ServeHTTP(w, r)
			return
		}
		endpoint.ServeHTTP(w, r)
	})
	var mfa *sqlstore.MFA
	if len(key) > 0 {
		mfa, err = sqlstore.NewMFA(db, key)
		if err != nil {
			return nil, err
		}
		mux.Handle("/api/v1/mfa/verify", transport.MFAHandler{Auth: access, Verifier: mfa})
	}
	if origin != "" {
		hasher, err := identity.NewPasswordHasher(2)
		if err != nil {
			return nil, err
		}
		passwords, err := sqlstore.NewPasswords(db, hasher)
		if err != nil {
			return nil, err
		}
		login, err := sqlstore.NewLogin(db, passwords, sessions, mfa)
		if err != nil {
			return nil, err
		}
		handler := transport.SessionHandler{Login: login, Auth: auth.(transport.BrowserAuth), Sessions: sessions, Origin: origin, MFA: mfa}
		mux.Handle("/api/v1/session/login", handler)
		mux.Handle("/api/v1/session/logout", handler)
		if mfa != nil {
			mux.Handle("/api/v1/session/mfa", handler)
			first, err := firstRun(db, engine, hasher, mfa, origin)
			if err != nil {
				return nil, err
			}
			mux.Handle("/api/v1/bootstrap", first)
		}
		if sqlstore.PasskeysSupported(origin) {
			passkeys, err := sqlstore.NewPasskeys(db, origin, login)
			if err != nil {
				return nil, err
			}
			endpoint := transport.PasskeyHandler{Passkeys: passkeys, Auth: auth.(transport.BrowserAuth), Sessions: sessions, Origin: origin}
			for _, path := range []string{"/api/v1/session/passkey/options", "/api/v1/session/passkey", "/api/v1/passkeys/options", "/api/v1/passkeys"} {
				mux.Handle(path, endpoint)
			}
		}
	}
	return transport.IdentifyClient(mux), nil
}

// firstRun creates the first instance for the holder of a bootstrap token.
func firstRun(db *sql.DB, engine string, hasher *identity.PasswordHasher, mfa *sqlstore.MFA, origin string) (http.Handler, error) {
	provisioner, err := sqlstore.NewProvisioner(db, engine)
	if err != nil {
		return nil, err
	}
	service, err := sqlstore.NewBootstrap(provisioner, hasher, mfa)
	if err != nil {
		return nil, err
	}
	return transport.BootstrapHandler{Origin: origin, Complete: func(ctx context.Context, r transport.BootstrapRequest) (any, error) {
		return service.Complete(ctx, r.Token, sqlstore.InstanceSpec{Organization: r.Organization, Project: r.Project, Environment: r.Environment, Owner: r.Login}, r.Password)
	}}, nil
}
