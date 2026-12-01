package transport

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
)

const credentialLimit = 32768

// PasskeyService runs WebAuthn ceremonies. Options are returned to the browser
// unchanged, and its credential response is passed back unchanged.
type PasskeyService interface {
	BeginRegistration(context.Context, identity.Member, string, string) (any, error)
	FinishRegistration(context.Context, identity.Member, string, string, []byte) (string, error)
	BeginSignIn(context.Context) (any, error)
	FinishSignIn(context.Context, string, platform.Project, []byte) (identity.SessionSecrets, error)
}

type PasskeyHandler struct {
	Passkeys PasskeyService
	Auth     BrowserAuth
	Sessions SessionManager
	Origin   string
}

func (h PasskeyHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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
	if len(r.Header.Values("Authorization")) != 0 {
		writeError(w, http.StatusUnauthorized)
		return
	}
	switch r.URL.Path {
	case "/api/v1/session/passkey/options":
		var input struct{}
		if !decodeStrict(w, r, 64, &input) {
			writeError(w, http.StatusBadRequest)
			return
		}
		ceremony, err := h.Passkeys.BeginSignIn(r.Context())
		if err != nil {
			writeAccessError(w, err)
			return
		}
		_ = json.NewEncoder(w).Encode(ceremony)
	case "/api/v1/session/passkey":
		previous := r.CookiesNamed("__Host-argos_session")
		var input struct {
			Ceremony   string          `json:"ceremony_id"`
			Project    string          `json:"project_id"`
			Credential json.RawMessage `json:"credential"`
		}
		if len(previous) > 1 || !decodeStrict(w, r, credentialLimit, &input) {
			writeError(w, http.StatusBadRequest)
			return
		}
		if !uuidPattern.MatchString(input.Project) {
			writeError(w, http.StatusUnauthorized)
			return
		}
		result, err := h.Passkeys.FinishSignIn(r.Context(), input.Ceremony, platform.Project(input.Project), input.Credential)
		if err != nil {
			writeAccessError(w, err)
			return
		}
		if !replaceSession(w, r, h.Sessions, previous, result) {
			return
		}
		writeSession(w, result)
	case "/api/v1/passkeys/options", "/api/v1/passkeys":
		principal, err := h.Auth.Authenticate(r)
		if err != nil {
			writeAccessError(w, err)
			return
		}
		member, ok := principal.(identity.Member)
		if !ok {
			writeError(w, http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/api/v1/passkeys/options" {
			var input struct {
				Password string `json:"password"`
				Code     string `json:"code"`
			}
			if !decodeStrict(w, r, 4096, &input) {
				writeError(w, http.StatusBadRequest)
				return
			}
			ceremony, err := h.Passkeys.BeginRegistration(r.Context(), member, input.Password, input.Code)
			if errors.Is(err, platform.Forbidden) {
				writeError(w, http.StatusForbidden)
				return
			}
			if err != nil {
				writeAccessError(w, err)
				return
			}
			_ = json.NewEncoder(w).Encode(ceremony)
			return
		}
		var input struct {
			Ceremony   string          `json:"ceremony_id"`
			Label      string          `json:"label"`
			Credential json.RawMessage `json:"credential"`
		}
		if !decodeStrict(w, r, credentialLimit, &input) {
			writeError(w, http.StatusBadRequest)
			return
		}
		id, err := h.Passkeys.FinishRegistration(r.Context(), member, input.Ceremony, input.Label, input.Credential)
		if errors.Is(err, platform.Conflict) {
			writeError(w, http.StatusConflict)
			return
		}
		if err != nil {
			writeAccessError(w, err)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]string{"passkey_id": id})
	default:
		writeError(w, http.StatusNotFound)
	}
}
