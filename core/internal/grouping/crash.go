package grouping

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/supremexxx/argOS/core/internal/platform"
)

type Thread struct {
	Frames []Frame `json:"frames"`
}
type CrashPayload struct {
	Category string   `json:"category"`
	Threads  []Thread `json:"threads"`
}

// redacted is the marker the privacy policy stores instead of a filtered label.
const redacted = "[redacted]"

// CrashFingerprint returns a versioned signature over a filtered crash report.
// The first listed thread is taken as the faulting or blocked one. A report
// whose thread names no function or file gets a signature of its own, because
// merging it with other reports would be a guess. Thread names, other threads,
// modules, diagnostic source, confidence, line numbers and addresses are
// excluded.
func CrashFingerprint(kind, eventID string, c CrashPayload) (string, error) {
	switch kind {
	case "crash.fatal", "crash.native", "crash.anr", "crash.hang", "crash.termination":
	default:
		return "", platform.Validation
	}
	if eventID == "" || strings.TrimSpace(c.Category) == "" {
		return "", platform.Validation
	}
	var frames []Frame
	if len(c.Threads) > 0 {
		frames = c.Threads[0].Frames
	}
	if len(frames) > 256 {
		return "", platform.Validation
	}
	own := eventID
	for _, f := range frames {
		if known(f.Function) || known(f.File) {
			own = ""
			break
		}
	}
	canonical := struct {
		Category, Kind, Crash string
		Frames                []Frame
		Event                 string
	}{"crash", kind, normalize(c.Category), normalizeFrames(frames), own}
	data, err := json.Marshal(canonical)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func known(value string) bool {
	value = strings.TrimSpace(value)
	return value != "" && value != redacted
}
