package transport

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
)

type AuthorizedEventExporter interface {
	ExportEvent(context.Context, identity.Principal, platform.Project, string, string, string) (string, error)
}
type EventExportHandler struct {
	Auth     Authenticator
	Exporter AuthorizedEventExporter
}

func (h EventExportHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeError(w, http.StatusMethodNotAllowed)
		return
	}
	if h.Auth == nil || h.Exporter == nil {
		writeError(w, http.StatusServiceUnavailable)
		return
	}
	principal, err := h.Auth.Authenticate(r)
	if err != nil {
		writeAccessError(w, err)
		return
	}
	if len(r.Header.Values("Authorization")) != 0 {
		writeError(w, http.StatusUnauthorized)
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) != 7 || parts[0] != "api" || parts[1] != "v1" || parts[2] != "projects" || parts[4] != "events" || parts[6] != "export" || !uuidPattern.MatchString(parts[3]) || !uuidPattern.MatchString(parts[5]) || r.URL.RawQuery != "" {
		writeError(w, http.StatusNotFound)
		return
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	opening, err := d.Token()
	if err != nil || opening != json.Delim('{') {
		writeError(w, http.StatusBadRequest)
		return
	}
	var login, password string
	seen := map[string]bool{}
	for d.More() {
		token, e := d.Token()
		key, ok := token.(string)
		if e != nil || !ok || (key != "login" && key != "password") || seen[key] {
			writeError(w, http.StatusBadRequest)
			return
		}
		seen[key] = true
		var value string
		if err = d.Decode(&value); err != nil {
			writeError(w, http.StatusBadRequest)
			return
		}
		if key == "login" {
			login = value
		} else {
			password = value
		}
	}
	closing, err := d.Token()
	if err != nil || closing != json.Delim('}') || !seen["login"] || !seen["password"] {
		writeError(w, http.StatusBadRequest)
		return
	}
	var extra any
	if err = d.Decode(&extra); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest)
		return
	}
	body, err := h.Exporter.ExportEvent(r.Context(), principal, platform.Project(parts[3]), parts[5], login, password)
	if err != nil {
		writeAccessError(w, err)
		return
	}
	if !json.Valid([]byte(body)) {
		writeError(w, http.StatusInternalServerError)
		return
	}
	_, _ = w.Write([]byte(body))
}
