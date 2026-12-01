package privacy

import (
	"reflect"
	"strings"
	"testing"

	"github.com/supremexxx/argOS/core/internal/platform"
)

const project = "00000000-0000-4000-8000-000000000002"

func catalogs(t *testing.T, device string) (map[platform.Project]Catalog, error) {
	t.Helper()
	return Catalogs([]byte(`{"` + project + `":{"device":` + device + `}}`))
}

func TestDeviceContextIsOptInAndBounded(t *testing.T) {
	event := func(device any) map[string]any {
		return map[string]any{"event_type": "custom.event", "payload": map[string]any{}, "device": device}
	}
	kept := func(catalog Catalog, device any) any {
		clean, ok := (&projection{catalog: catalog}).event(event(device))
		if !ok {
			t.Fatal("a device value must never reject an event")
		}
		return clean["device"]
	}
	full := map[string]any{"os_name": "Android", "os_version": "6.0", "model": "SM-G991B", "id": "private"}
	if got := kept(Catalog{}, full); got != nil {
		t.Fatalf("removed by default, got %v", got)
	}
	allowed, err := catalogs(t, `["os_name","os_version","model"]`)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"os_name": "Android", "os_version": "6.0", "model": "SM-G991B"}
	if got := kept(allowed[project], full); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
	some, err := catalogs(t, `["os_name"]`)
	if err != nil {
		t.Fatal(err)
	}
	if got := kept(some[project], full); !reflect.DeepEqual(got, map[string]any{"os_name": "Android"}) {
		t.Fatalf("got %v", got)
	}
	for _, device := range []any{
		nil, "x", []any{full},
		map[string]any{"os_name": "android", "os_version": "16\n", "model": strings.Repeat("m", 65)},
		map[string]any{"os_name": 1.0, "os_version": 16.0, "model": []any{"x"}},
	} {
		if got := kept(allowed[project], device); got != nil {
			t.Fatalf("%v kept %v", device, got)
		}
	}
}

func TestDeviceCatalogNamesOnlyKnownFields(t *testing.T) {
	for _, device := range []string{`["name"]`, `["os_name","locale"]`, `[""]`} {
		if _, err := catalogs(t, device); err == nil {
			t.Fatalf("%s accepted", device)
		}
	}
}

func TestBuildIdentifiersAreKeptByFormatOnlyWhenAllowed(t *testing.T) {
	event := func(identifier string) map[string]any {
		return map[string]any{"event_type": "crash.native", "payload": map[string]any{"modules": []any{map[string]any{"name": "app", "build_id": identifier}}}}
	}
	kept := func(catalog Catalog, identifier string) string {
		clean, ok := (&projection{catalog: catalog}).event(event(identifier))
		if !ok {
			t.Fatal("refused", identifier)
		}
		return clean["payload"].(map[string]any)["modules"].([]any)[0].(map[string]any)["build_id"].(string)
	}
	allowed, err := Catalogs([]byte(`{"` + project + `":{"build_ids":["hex"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, identifier := range []string{"0123456789abcdef", "E2C1B7A4-0B1D-3C4E-9F00-0123456789AB", strings.Repeat("a", 64)} {
		if got := kept(allowed[project], identifier); got != identifier {
			t.Fatal("removed", identifier, got)
		}
		if got := kept(Catalog{}, identifier); got != marker {
			t.Fatal("kept by default", got)
		}
	}
	for _, identifier := range []string{"0123456789abcde", strings.Repeat("a", 65), "0123456789abcdeg", "0123456789abcdef\n", "E2C1B7A40B1D-3C4E-9F00-0123456789AB"} {
		if got := kept(allowed[project], identifier); got != marker {
			t.Fatalf("kept %q", identifier)
		}
	}
	for _, values := range []string{`["any"]`, `["hex","uuid"]`} {
		if _, err := Catalogs([]byte(`{"` + project + `":{"build_ids":` + values + `}}`)); err == nil {
			t.Fatal("accepted", values)
		}
	}
}
