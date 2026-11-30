package transport

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHealthProbes(t *testing.T) {
	var failure error
	checks := 0
	now := time.Unix(1800000000, 0)
	handler := NewHealthHandler(func(context.Context) error {
		checks++
		return failure
	})
	handler.now = func() time.Time { return now }
	probe := func(method, path string) (int, string) {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(method, "https://localhost"+path, nil))
		return response.Code, response.Body.String()
	}
	if code, _ := probe(http.MethodGet, "/health/ready"); code != http.StatusOK {
		t.Fatal("ready", code)
	}
	failure = errors.New("private database detail")
	if code, _ := probe(http.MethodGet, "/health/ready"); code != http.StatusOK || checks != 1 {
		t.Fatal("recent result not reused", code, checks)
	}
	now = now.Add(time.Second)
	if code, body := probe(http.MethodGet, "/health/ready"); code != http.StatusServiceUnavailable || strings.Contains(body, "private") {
		t.Fatal("unavailable storage", code, body)
	}
	if code, _ := probe(http.MethodHead, "/health/live"); code != http.StatusOK || checks != 2 {
		t.Fatal("liveness depends on storage", code, checks)
	}
	if code, _ := probe(http.MethodPost, "/health/live"); code != http.StatusMethodNotAllowed {
		t.Fatal("method", code)
	}
	if code, _ := probe(http.MethodGet, "/health/other"); code != http.StatusNotFound {
		t.Fatal("path", code)
	}
	handler = NewHealthHandler(nil)
	if code, _ := probe(http.MethodGet, "/health/ready"); code != http.StatusServiceUnavailable {
		t.Fatal("missing check", code)
	}
}
