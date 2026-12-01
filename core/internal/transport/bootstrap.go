package transport

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/supremexxx/argOS/core/internal/platform"
)

// decodeStrict reads exactly one JSON object of at most limit bytes without
// unknown fields.
func decodeStrict(w http.ResponseWriter, r *http.Request, limit int64, target any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	decoder.DisallowUnknownFields()
	if decoder.Decode(target) != nil {
		return false
	}
	var extra any
	return errors.Is(decoder.Decode(&extra), io.EOF)
}

// BootstrapRequest creates the first instance with a single-use token.
type BootstrapRequest struct {
	Token        string `json:"bootstrap_token"`
	Organization string `json:"organization_name"`
	Project      string `json:"project_slug"`
	Environment  string `json:"environment_name"`
	Login        string `json:"login"`
	Password     string `json:"password"`
}

type BootstrapHandler struct {
	// Complete returns the response body of a successful initialization.
	Complete func(context.Context, BootstrapRequest) (any, error)
	Origin   string
}

func (h BootstrapHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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
	var input BootstrapRequest
	if len(r.Header.Values("Authorization")) != 0 || !decodeStrict(w, r, 4096, &input) {
		writeError(w, http.StatusBadRequest)
		return
	}
	result, err := h.Complete(r.Context(), input)
	if errors.Is(err, platform.Conflict) {
		writeError(w, http.StatusConflict)
		return
	}
	if err != nil {
		writeAccessError(w, err)
		return
	}
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(result)
}
