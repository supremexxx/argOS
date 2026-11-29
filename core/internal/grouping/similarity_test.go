package grouping

import "testing"

func TestCompare(t *testing.T) {
	yes := true
	a := ErrorPayload{Type: "Error", Message: "Account 12345 HTTP 401", Handled: &yes, Frames: []Frame{{Function: "load"}}, Causes: []Cause{}}
	b := a
	b.Message = "Account 54321 HTTP 401"
	result, ok := Compare(a, b)
	if !ok || result.Classification != "possible_match" || result.Score != 100 || result.Coverage < 0.94 {
		t.Fatal(result, ok)
	}
	b.Message = "Account 54321 HTTP 500"
	if _, ok = Compare(a, b); ok {
		t.Fatal("HTTP incompatibility")
	}
	b = a
	b.Type = "Other"
	if _, ok = Compare(a, b); ok {
		t.Fatal("type incompatibility")
	}
	b = a
	b.Frames = nil
	result, ok = Compare(a, b)
	if !ok || result.Classification == "possible_match" || result.Coverage >= 0.8 {
		t.Fatal(result, ok)
	}
	b = a
	b.Frames = []Frame{{Function: "different"}}
	result, ok = Compare(a, b)
	if !ok || result.Classification != "distinct" {
		t.Fatal(result, ok)
	}
}

func TestTechnicalContext(t *testing.T) {
	yes := true
	a := ErrorPayload{Type: "Error", Message: "failed", Handled: &yes, Frames: []Frame{{Function: "load"}}, Causes: []Cause{}}
	both := TechnicalContext{Platform: "Android", SDK: "Kotlin"}
	result, ok := CompareWithContext(a, a, both, TechnicalContext{Platform: " android ", SDK: "kotlin"})
	if !ok || result.Technical != 1 || result.TechnicalCoverage != 1 || result.Coverage < 0.999 || result.Score != 100 {
		t.Fatal("matching", result, ok)
	}
	result, ok = CompareWithContext(a, a, both, TechnicalContext{Platform: "android", SDK: "other"})
	if !ok || result.Technical != 0.5 || result.TechnicalCoverage != 1 || result.Score != 97.5 {
		t.Fatal("different SDK", result, ok)
	}
	result, ok = CompareWithContext(a, a, both, TechnicalContext{Platform: "android"})
	if !ok || result.Technical != 1 || result.TechnicalCoverage != 0.5 || result.Coverage < 0.974 || result.Coverage > 0.976 {
		t.Fatal("partial", result, ok)
	}
	result, ok = CompareWithContext(a, a, both, TechnicalContext{})
	if !ok || result.TechnicalCoverage != 0 || result.Coverage < 0.949 || result.Coverage > 0.951 {
		t.Fatal("missing", result, ok)
	}
	if _, ok = CompareWithContext(a, a, both, TechnicalContext{Platform: "ios", SDK: "Kotlin"}); ok {
		t.Fatal("incompatible platforms")
	}
}
