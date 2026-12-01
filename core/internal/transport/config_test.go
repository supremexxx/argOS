package transport

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
)

func TestConfigurationIsServedToTheCollectionKeyOfItsProject(t *testing.T) {
	const configured, bare = platform.Project("00000000-0000-4000-8000-000000000002"), platform.Project("00000000-0000-4000-8000-000000000003")
	body := `{"schema_version":"1.0","version":3}`
	handler := &IngestHandler{
		Keys: func(_ context.Context, secret string) (identity.Collector, error) {
			switch secret {
			case "argos_ingest_configured":
				return identity.Collector{Project: configured, KeyID: "a"}, nil
			case "argos_ingest_bare":
				return identity.Collector{Project: bare, KeyID: "b"}, nil
			}
			return identity.Collector{}, platform.Unauthorized
		},
		Remote:   map[platform.Project][]byte{configured: []byte(body)},
		Rejected: NewLimiter(1, 3),
		slots:    make(chan struct{}, 1),
	}
	server := httptest.NewTLSServer(handler)
	defer server.Close()
	client := server.Client()
	ask := func(method, path, secret string) (*http.Response, string) {
		request, _ := http.NewRequest(method, server.URL+path, nil)
		if secret != "" {
			request.Header.Set("Authorization", "Bearer "+secret)
		}
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		text, _ := io.ReadAll(response.Body)
		return response, string(text)
	}

	response, text := ask("GET", configPath, "argos_ingest_configured")
	if response.StatusCode != 200 || text != body || response.Header.Get("Cache-Control") != "no-store" ||
		response.Header.Get("Content-Type") != "application/json" || response.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal(response.StatusCode, text, response.Header)
	}
	// A project that has no document is told so, and nothing else.
	if response, text = ask("GET", configPath, "argos_ingest_bare"); response.StatusCode != 404 || strings.Contains(text, "schema_version") {
		t.Fatal(response.StatusCode, text)
	}
	for name, status := range map[string]int{"POST": 405, "PUT": 405, "DELETE": 405} {
		if response, _ = ask(name, configPath, "argos_ingest_configured"); response.StatusCode != status || response.Header.Get("Allow") != "GET" {
			t.Fatal(name, response.StatusCode)
		}
	}
	if response, _ = ask("GET", configPath, ""); response.StatusCode != 401 {
		t.Fatal("no key", response.StatusCode)
	}
	if response, _ = ask("GET", configPath+"?version=1", "argos_ingest_configured"); response.StatusCode != 404 {
		t.Fatal("query", response.StatusCode)
	}
	if response, _ = ask("GET", configPath+"/", "argos_ingest_configured"); response.StatusCode != 404 {
		t.Fatal("path", response.StatusCode)
	}
	// Wrong keys are refused, and an address that keeps trying is slowed down.
	var last int
	for range 6 {
		response, _ = ask("GET", configPath, "argos_ingest_wrong")
		last = response.StatusCode
	}
	if last != http.StatusTooManyRequests || response.Header.Get("Retry-After") == "" {
		t.Fatal("repeated wrong keys", last)
	}
}

func TestConfigurationIsNeverServedInTheClear(t *testing.T) {
	handler := &IngestHandler{
		Keys: func(context.Context, string) (identity.Collector, error) {
			return identity.Collector{Project: "p", KeyID: "k"}, nil
		},
		Remote: map[platform.Project][]byte{"p": []byte("{}")},
		slots:  make(chan struct{}, 1),
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	request, _ := http.NewRequest("GET", server.URL+configPath, nil)
	request.Header.Set("Authorization", "Bearer argos_ingest_x")
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusForbidden {
		t.Fatal(response.StatusCode)
	}
}
