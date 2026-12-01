package transport

import (
	"bytes"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/supremexxx/argOS/core/internal/platform"
)

const dashboardBytes = 20 << 20

// The dashboard loads only its own files and calls only its own origin.
const dashboardPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

type dashboard struct {
	api   http.Handler
	files map[string][]byte
}

// NewDashboard serves a built dashboard next to the API. The files are read
// once, so only those present at startup can be served and nothing is listed.
// Paths under /api/ and /health/ always reach the API.
func NewDashboard(files fs.FS, api http.Handler) (http.Handler, error) {
	if files == nil || api == nil {
		return nil, platform.Validation
	}
	loaded := map[string][]byte{}
	total := 0
	err := fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		// Links and other special files could point outside the directory.
		if !entry.Type().IsRegular() || strings.HasPrefix(entry.Name(), ".") {
			return nil
		}
		body, err := fs.ReadFile(files, name)
		if err != nil {
			return err
		}
		if total += len(body); total > dashboardBytes {
			return platform.Validation
		}
		loaded["/"+name] = body
		return nil
	})
	if err != nil || loaded["/index.html"] == nil {
		return nil, platform.Validation
	}
	loaded["/"] = loaded["/index.html"]
	return dashboard{api: api, files: loaded}, nil
}

func (d dashboard) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/health/") {
		d.api.ServeHTTP(w, r)
		return
	}
	header := w.Header()
	header.Set("Content-Security-Policy", dashboardPolicy)
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		header.Set("Allow", "GET, HEAD")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	body, ok := d.files[r.URL.Path]
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	name := r.URL.Path
	if name == "/" {
		name = "/index.html"
	}
	if kind := mime.TypeByExtension(path.Ext(name)); kind != "" {
		header.Set("Content-Type", kind)
	}
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(body))
}
