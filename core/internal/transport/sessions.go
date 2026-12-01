package transport

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
)

type SessionManager interface {
	Authenticate(context.Context, string, string, bool) (identity.Member, error)
	Revoke(context.Context, string) error
	Rotate(context.Context, string, string) (identity.SessionSecrets, error)
}

// BrowserAuth supports either a bearer token or a cookie, never both.
type BrowserAuth struct {
	Bearer   Authenticator
	Sessions SessionManager
	Origin   string
}

func (a BrowserAuth) Authenticate(r *http.Request) (identity.Principal, error) {
	if len(r.Header.Values("Authorization")) > 0 {
		if len(r.CookiesNamed("__Host-argos_session")) > 0 {
			return nil, platform.Unauthorized
		}
		return a.Bearer.Authenticate(r)
	}
	cookies := r.CookiesNamed("__Host-argos_session")
	if len(cookies) != 1 || r.TLS == nil {
		return nil, platform.Unauthorized
	}
	unsafe := r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions
	csrf := ""
	if unsafe {
		if !validOrigin(r, a.Origin) || len(r.Header.Values("X-CSRF-Token")) != 1 {
			return nil, platform.Forbidden
		}
		csrf = r.Header.Get("X-CSRF-Token")
	}
	return a.Sessions.Authenticate(r.Context(), cookies[0].Value, csrf, unsafe)
}
func validOrigin(r *http.Request, origin string) bool {
	return origin != "" && len(r.Header.Values("Origin")) == 1 && r.Header.Get("Origin") == origin && r.TLS != nil
}

type LoginService interface {
	Authenticate(context.Context, string, string, platform.Project, string) (identity.SessionSecrets, error)
}
type SessionHandler struct {
	Login    LoginService
	Auth     BrowserAuth
	Sessions SessionManager
	Origin   string
	MFA      MFAVerifier
}

func (h SessionHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeError(w, http.StatusMethodNotAllowed)
		return
	}
	if !validOrigin(r, h.Origin) {
		writeError(w, http.StatusForbidden)
		return
	}
	switch r.URL.Path {
	case "/api/v1/session/login":
		previous := r.CookiesNamed("__Host-argos_session")
		if len(r.Header.Values("Authorization")) > 0 || len(previous) > 1 {
			writeError(w, http.StatusBadRequest)
			return
		}
		var input struct {
			Login    string `json:"login"`
			Password string `json:"password"`
			Project  string `json:"project_id"`
			Code     string `json:"code"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil {
			writeError(w, http.StatusBadRequest)
			return
		}
		var extra any
		if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest)
			return
		}
		if !uuidPattern.MatchString(input.Project) {
			writeError(w, http.StatusUnauthorized)
			return
		}
		result, err := h.Login.Authenticate(r.Context(), input.Login, input.Password, platform.Project(input.Project), input.Code)
		if err != nil {
			if errors.Is(err, platform.Forbidden) || errors.Is(err, platform.Validation) {
				writeError(w, http.StatusUnauthorized)
			} else {
				writeAccessError(w, err)
			}
			return
		}
		if !replaceSession(w, r, h.Sessions, previous, result) {
			return
		}
		writeSession(w, result)
	case "/api/v1/session/mfa":
		if h.MFA == nil || len(r.Header.Values("Authorization")) != 0 {
			writeError(w, http.StatusUnauthorized)
			return
		}
		principal, err := h.Auth.Authenticate(r)
		if err != nil {
			writeAccessError(w, err)
			return
		}
		var input struct {
			Code string `json:"code"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		decoder.DisallowUnknownFields()
		if err = decoder.Decode(&input); err != nil {
			writeError(w, http.StatusBadRequest)
			return
		}
		var extra any
		if err = decoder.Decode(&extra); !errors.Is(err, io.EOF) || !identity.ValidSecondFactor(input.Code) {
			writeError(w, http.StatusBadRequest)
			return
		}
		cookies := r.CookiesNamed("__Host-argos_session")
		if len(cookies) != 1 {
			writeError(w, http.StatusUnauthorized)
			return
		}
		// Rotate before granting proof: the old session cannot exploit elevated
		// rights, and the new secret remains private until verification succeeds.
		rotated, err := h.Sessions.Rotate(r.Context(), cookies[0].Value, r.Header.Get("X-CSRF-Token"))
		if err != nil {
			writeAccessError(w, err)
			return
		}
		if err = h.MFA.Verify(r.Context(), principal, input.Code); err != nil {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = h.Sessions.Revoke(cleanup, rotated.Session)
			cancel()
			writeAccessError(w, err)
			return
		}
		writeSession(w, rotated)
	case "/api/v1/session/logout":
		if len(r.Header.Values("Authorization")) > 0 {
			writeError(w, http.StatusUnauthorized)
			return
		}
		_, err := h.Auth.Authenticate(r)
		if err != nil {
			writeAccessError(w, err)
			return
		}
		cookies := r.CookiesNamed("__Host-argos_session")
		if len(cookies) != 1 {
			writeError(w, http.StatusUnauthorized)
			return
		}
		if err = h.Sessions.Revoke(r.Context(), cookies[0].Value); err != nil {
			writeAccessError(w, err)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "__Host-argos_session", Value: "", Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: -1})
		w.WriteHeader(http.StatusNoContent)
	default:
		writeError(w, http.StatusNotFound)
	}
}

// replaceSession revokes the browser's earlier session after a new sign-in; a
// failed sign-in leaves it alone. When revocation fails the new session is
// revoked instead and the error is written.
func replaceSession(w http.ResponseWriter, r *http.Request, sessions SessionManager, previous []*http.Cookie, next identity.SessionSecrets) bool {
	if len(previous) != 1 {
		return true
	}
	err := sessions.Revoke(r.Context(), previous[0].Value)
	if err == nil || errors.Is(err, platform.Unauthorized) {
		return true
	}
	cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = sessions.Revoke(cleanup, next.Session)
	writeAccessError(w, err)
	return false
}

// writeSession sets the session cookie and returns the CSRF secret.
func writeSession(w http.ResponseWriter, session identity.SessionSecrets) {
	http.SetCookie(w, &http.Cookie{Name: "__Host-argos_session", Value: session.Session, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, Expires: session.ExpiresAt})
	_ = json.NewEncoder(w).Encode(struct {
		CSRF    string    `json:"csrf_token"`
		Expires time.Time `json:"expires_at"`
	}{session.CSRF, session.ExpiresAt})
}
