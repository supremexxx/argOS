package grouping

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/supremexxx/argOS/core/internal/platform"
)

type Frame struct {
	Function string `json:"function"`
	File     string `json:"file"`
	Module   string `json:"module"`
	// Address locates a frame that has no name. It is cleared before a frame
	// enters a signature of named frames.
	Address string `json:"address,omitempty"`
}
type Cause struct {
	Type    string  `json:"type"`
	Message string  `json:"message"`
	Frames  []Frame `json:"frames"`
}
type ErrorPayload struct {
	Type    string  `json:"type"`
	Message string  `json:"message"`
	Handled *bool   `json:"handled"`
	Frames  []Frame `json:"frames"`
	Causes  []Cause `json:"causes"`
}

var volatile = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`),
	regexp.MustCompile(`\b[0-9]{4}-[0-9]{2}-[0-9]{2}(?:T[0-9:.+-]+Z?)?\b`),
	regexp.MustCompile(`(?i)\b0x[0-9a-f]+\b`),
	regexp.MustCompile(`\b[[:alnum:]._%+\-]+@[[:alnum:].\-]+\.[[:alpha:]]{2,}\b`),
	regexp.MustCompile(`\b[0-9]{1,3}(?:\.[0-9]{1,3}){3}\b`),
	regexp.MustCompile(`\b[0-9]{4,}\b`),
}

func normalize(value string) string {
	for _, pattern := range volatile {
		value = pattern.ReplaceAllString(value, "[value]")
	}
	return strings.Join(strings.Fields(value), " ")
}
func normalizeFrames(frames []Frame) []Frame {
	out := make([]Frame, 0, len(frames))
	for _, f := range frames {
		f.Function = normalize(f.Function)
		f.File = normalize(f.File)
		f.Module = normalize(f.Module)
		f.Address = ""
		if f.Function != "" || f.File != "" || f.Module != "" {
			out = append(out, f)
		}
	}
	return out
}

// Fingerprint returns a versioned exact signature over filtered error data.
// Line numbers, addresses, raw frames, device and release are excluded.
func Fingerprint(kind string, e ErrorPayload) (string, error) {
	if (kind != "error.exception" && kind != "error.handled") || strings.TrimSpace(e.Type) == "" || e.Handled == nil || (kind == "error.handled" && !*e.Handled) || e.Frames == nil || e.Causes == nil || len(e.Frames) > 256 {
		return "", platform.Validation
	}
	causes := make([]Cause, 0, len(e.Causes))
	for _, c := range e.Causes {
		if strings.TrimSpace(c.Type) == "" || len(c.Frames) > 256 {
			return "", platform.Validation
		}
		causes = append(causes, Cause{Type: normalize(c.Type), Message: normalize(c.Message), Frames: normalizeFrames(c.Frames)})
	}
	canonical := struct {
		Category, Type, Message string
		Frames                  []Frame
		Causes                  []Cause
	}{"error", normalize(e.Type), normalize(e.Message), normalizeFrames(e.Frames), causes}
	data, err := json.Marshal(canonical)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}
