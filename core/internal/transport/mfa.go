package transport

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
)

type MFAVerifier interface {
	Verify(context.Context, identity.Principal, string) error
}
type MFAHandler struct {
	Auth     Authenticator
	Verifier MFAVerifier
}

func (h MFAHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path != "/api/v1/mfa/verify" {
		writeError(w, http.StatusNotFound)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeError(w, http.StatusMethodNotAllowed)
		return
	}
	if h.Auth == nil || h.Verifier == nil {
		writeError(w, http.StatusServiceUnavailable)
		return
	}
	principal, err := h.Auth.Authenticate(r)
	if err != nil {
		writeAccessError(w, err)
		return
	}
	if _, ok := principal.(identity.Member); !ok {
		writeError(w, http.StatusUnauthorized)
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
	var trailing any
	if err = decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest)
		return
	}
	if err = h.Verifier.Verify(r.Context(), principal, input.Code); err != nil {
		if errors.Is(err, platform.Forbidden) {
			writeError(w, http.StatusForbidden)
		} else {
			writeAccessError(w, err)
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
