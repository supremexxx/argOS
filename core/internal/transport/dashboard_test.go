package transport

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestDashboardFiles(t *testing.T) {
	api := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	files := fstest.MapFS{
		"index.html":    {Data: []byte("<title>argOS</title>")},
		"assets/app.js": {Data: []byte("export {}")},
		".env":          {Data: []byte("private")},
	}
	handler, err := NewDashboard(files, api)
	if err != nil {
		t.Fatal(err)
	}
	get := func(method, path string) *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(method, "https://localhost"+path, nil))
		return response
	}
	page := get(http.MethodGet, "/")
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "argOS") || !strings.HasPrefix(page.Header().Get("Content-Type"), "text/html") || !strings.Contains(page.Header().Get("Content-Security-Policy"), "script-src 'self'") {
		t.Fatal("page", page.Code, page.Header())
	}
	if script := get(http.MethodGet, "/assets/app.js"); script.Code != http.StatusOK || !strings.Contains(script.Header().Get("Content-Type"), "javascript") {
		t.Fatal("asset", script.Code, script.Header())
	}
	for _, path := range []string{"/assets/", "/assets", "/.env", "/missing", "/../index.html", "/api"} {
		if response := get(http.MethodGet, path); response.Code != http.StatusNotFound {
			t.Fatal("served", path, response.Code)
		}
	}
	if get(http.MethodPost, "/").Code != http.StatusMethodNotAllowed {
		t.Fatal("method")
	}
	for _, path := range []string{"/api/v1/projects/x", "/health/live"} {
		if get(http.MethodPost, path).Code != http.StatusTeapot {
			t.Fatal("api path", path)
		}
	}
	if _, err = NewDashboard(fstest.MapFS{"other.html": {Data: []byte("x")}}, api); err == nil {
		t.Fatal("directory without a page accepted")
	}
}
