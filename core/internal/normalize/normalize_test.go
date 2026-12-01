package normalize

import "testing"

func TestRoute(t *testing.T) {
	for in, want := range map[string]string{
		"/accounts/82913/orders":                  "/accounts/{id}/orders",
		"/accounts/48291/orders":                  "/accounts/{id}/orders",
		"/u/123e4567-e89b-12d3-a456-426614174000": "/u/{id}",
		"/blob/9f86d081884c7d65":                  "/blob/{id}",
		"/api/v2/health":                          "/api/v2/health",
		"/mail/someone@example.test":              "/mail/{id}",
		"/session/ab12cd34ef":                     "/session/{id}",
		"/facade/decade":                          "/facade/decade",
		"/[redacted]":                             "/[redacted]",
		"/":                                       "/",
	} {
		if got := Route(in); got != want {
			t.Error(in, got)
		}
	}
}

func TestMeasures(t *testing.T) {
	measures, err := Measures([]byte(`{"event_type":"network.request","application":{"platform":"web","release":"1.0"},"payload":{"method":"GET","route":"/a/1","duration_ms":12,"status_code":503}}`))
	if err != nil || len(measures) != 2 || measures[0].Metric != "events" || measures[1].Dimensions["outcome"] != "5xx" || measures[1].Dimensions["route"] != "/a/{id}" || measures[1].Value != 12 {
		t.Fatal(measures, err)
	}
	if measures, err = Measures([]byte(`{"event_type":"network.failure","payload":{"method":"GET","route":"/a","duration_ms":1}}`)); err != nil || measures[1].Dimensions["outcome"] != "failure" {
		t.Fatal(measures, err)
	}
	// A status string belongs to spans and must not break other families.
	if measures, err = Measures([]byte(`{"event_type":"trace.span","payload":{"name":"op","duration_ms":3,"status":"ok"}}`)); err != nil || len(measures) != 2 || measures[1].Dimensions["status"] != "ok" {
		t.Fatal(measures, err)
	}
	if measures, err = Measures([]byte(`{"event_type":"performance.startup","payload":{"metric":"cold","unit":"ms","value":0}}`)); err != nil || measures[1].Metric != "performance.startup" {
		t.Fatal(measures, err)
	}
	for _, payload := range []string{`{"metric":"[redacted]","unit":"ms","value":1}`, `{"metric":"cold","unit":"[redacted]","value":1}`} {
		if measures, err = Measures([]byte(`{"event_type":"performance.render","payload":` + payload + `}`)); err != nil || len(measures) != 1 {
			t.Fatal("redacted measurement", measures, err)
		}
	}
	if _, err = Measures([]byte(`{`)); err == nil {
		t.Fatal("malformed")
	}
}
