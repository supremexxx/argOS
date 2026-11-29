package grouping

import (
	"math"
	"regexp"
	"strings"
)

// SimilarIssue is one read-only incident suggestion.
type SimilarIssue struct {
	IssueID    string
	Comparison Similarity
}
type SimilarIssues struct {
	Matches   []SimilarIssue
	Truncated bool
}

type Similarity struct {
	Score                  float64
	Coverage               float64
	Stack, Message, Causes float64
	Technical              float64
	TechnicalCoverage      float64
	Classification         string
}

var httpCode = regexp.MustCompile(`(?i)\bHTTP\s+([1-5][0-9]{2})\b`)

func wordSet(value string) map[string]bool {
	result := map[string]bool{}
	for _, word := range strings.Fields(strings.ToLower(normalize(value))) {
		result[word] = true
	}
	return result
}
func similaritySet(a, b map[string]bool) float64 {
	if len(a) == 0 && len(b) == 0 {
		return 1
	}
	same := 0
	for word := range a {
		if b[word] {
			same++
		}
	}
	return float64(same) / float64(len(a)+len(b)-same)
}
func frameSet(frames []Frame) map[string]bool {
	result := map[string]bool{}
	for _, frame := range normalizeFrames(frames) {
		result[frame.Function+"\x00"+frame.File+"\x00"+frame.Module] = true
	}
	return result
}
func causeSet(causes []Cause) map[string]bool {
	result := map[string]bool{}
	for _, c := range causes {
		result[normalize(c.Type)+"\x00"+normalize(c.Message)] = true
	}
	return result
}

// TechnicalContext contains fields shared by the protocol envelopes.
// Version, build and environment are intentionally not included.
type TechnicalContext struct {
	Platform string
	SDK      string
}

// Compare reports experimental similarity. Exact exception types and explicit
// HTTP status codes are compatibility requirements. Missing evidence reduces
// coverage; an absent stack cannot yield the strongest classification.
func Compare(a, b ErrorPayload) (Similarity, bool) {
	return CompareWithContext(a, b, TechnicalContext{}, TechnicalContext{})
}

// CompareWithContext includes available technical fields in the proposed 5% weight.
func CompareWithContext(a, b ErrorPayload, contextA, contextB TechnicalContext) (Similarity, bool) {
	if normalize(a.Type) == "" || normalize(a.Type) != normalize(b.Type) {
		return Similarity{}, false
	}
	codeA, codeB := httpCode.FindStringSubmatch(a.Message), httpCode.FindStringSubmatch(b.Message)
	if len(codeA) > 0 && len(codeB) > 0 && codeA[1] != codeB[1] {
		return Similarity{}, false
	}
	platformA, platformB := strings.ToLower(strings.TrimSpace(contextA.Platform)), strings.ToLower(strings.TrimSpace(contextB.Platform))
	if platformA != "" && platformB != "" && platformA != platformB {
		return Similarity{}, false
	}
	result := Similarity{Coverage: 0.25}
	score := 25.0
	framesA, framesB := frameSet(a.Frames), frameSet(b.Frames)
	if len(framesA) > 0 && len(framesB) > 0 {
		result.Stack = similaritySet(framesA, framesB)
		result.Coverage += 0.40
		score += 40 * result.Stack
	}
	if strings.TrimSpace(a.Message) != "" && strings.TrimSpace(b.Message) != "" {
		result.Message = similaritySet(wordSet(a.Message), wordSet(b.Message))
		result.Coverage += 0.15
		score += 15 * result.Message
	}
	if a.Causes != nil && b.Causes != nil {
		result.Causes = similaritySet(causeSet(a.Causes), causeSet(b.Causes))
		result.Coverage += 0.15
		score += 15 * result.Causes
	}
	sdkA, sdkB := strings.ToLower(strings.TrimSpace(contextA.SDK)), strings.ToLower(strings.TrimSpace(contextB.SDK))
	comparable, matching := 0, 0
	if platformA != "" && platformB != "" {
		comparable++
		matching++
	}
	if sdkA != "" && sdkB != "" {
		comparable++
		if sdkA == sdkB {
			matching++
		}
	}
	if comparable > 0 {
		result.Technical = float64(matching) / float64(comparable)
		result.TechnicalCoverage = float64(comparable) / 2
		weight := 0.05 * result.TechnicalCoverage
		result.Coverage += weight
		score += 100 * weight * result.Technical
	}
	result.Score = math.Round(score/result.Coverage*100) / 100
	if result.Score >= 95 && result.Coverage >= 0.80 && len(framesA) > 0 && len(framesB) > 0 {
		result.Classification = "possible_match"
	} else if result.Score >= 80 {
		result.Classification = "review"
	} else {
		result.Classification = "distinct"
	}
	return result, true
}
