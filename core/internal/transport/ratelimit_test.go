package transport

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestRateLimit(t *testing.T) {
	now := time.Unix(1800000000, 0)
	requests, credentials := NewLimiter(1, 3), NewLimiter(1.0/6, 1)
	requests.now = func() time.Time { return now }
	credentials.now = requests.now
	handler := RateLimit(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }), requests, credentials)
	call := func(path, address string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "https://localhost"+path, nil)
		request.RemoteAddr = address
		request.Header.Set("X-Forwarded-For", "203.0.113.9")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	if call("/api/v1/session/login", "192.0.2.1:1000").Code != http.StatusNoContent {
		t.Fatal("first sign-in")
	}
	refused := call("/api/v1/session/login", "192.0.2.1:2000")
	if refused.Code != http.StatusTooManyRequests || refused.Header().Get("Retry-After") != "6" {
		t.Fatal("sign-in limit", refused.Code, refused.Header())
	}
	if call("/api/v1/projects/x", "192.0.2.1:1000").Code != http.StatusNoContent {
		t.Fatal("remaining request budget")
	}
	if call("/api/v1/projects/x", "192.0.2.1:1000").Code != http.StatusTooManyRequests {
		t.Fatal("request limit")
	}
	for _, path := range []string{"/health/live", "/", "/assets/app.js"} {
		if call(path, "192.0.2.1:1000").Code != http.StatusNoContent {
			t.Fatal("limited outside the API", path)
		}
	}
	if call("/api/v1/projects/x", "192.0.2.2:1000").Code != http.StatusNoContent {
		t.Fatal("another address shares the budget")
	}
	now = now.Add(time.Second)
	if call("/api/v1/projects/x", "192.0.2.1:1000").Code != http.StatusNoContent {
		t.Fatal("refill")
	}
	for _, address := range []string{"[2001:db8::1]:1", "[2001:db8::2]:1", "[2001:db8::3]:1"} {
		call("/api/v1/projects/x", address)
	}
	if call("/api/v1/projects/x", "[2001:db8::4]:1").Code != http.StatusTooManyRequests {
		t.Fatal("IPv6 network not grouped")
	}
	unlimited := RateLimit(http.NotFoundHandler(), nil, nil)
	response := httptest.NewRecorder()
	unlimited.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "https://localhost/api/v1/x", nil))
	if response.Code != http.StatusNotFound {
		t.Fatal("disabled limits")
	}
	for i := 0; i < trackedClients+10; i++ {
		requests.Allow(fmt.Sprint(i))
	}
	if len(requests.buckets) > trackedClients {
		t.Fatal("unbounded memory", len(requests.buckets))
	}
}
