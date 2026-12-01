package grouping

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/supremexxx/argOS/core/internal/platform"
)

type Thread struct {
	Frames []Frame `json:"frames"`
}
type Module struct {
	Name    string `json:"name"`
	BuildID string `json:"build_id"`
}
type CrashPayload struct {
	Category string   `json:"category"`
	Threads  []Thread `json:"threads"`
	Modules  []Module `json:"modules"`
}

// location is a frame known only by where it sits in one build of a module.
type location struct{ Module, Build, Offset string }

var offset = regexp.MustCompile(`^0[xX][0-9a-fA-F]{1,16}$`)

// locations returns the frames whose module, build and offset are all known.
// Others, such as unlisted system libraries, are left out so that the same crash
// of one application build is recognized on different system versions.
func locations(frames []Frame, modules []Module) []location {
	builds := map[string]string{}
	ambiguous := map[string]bool{}
	for _, m := range modules {
		if !known(m.Name) || !known(m.BuildID) {
			continue
		}
		build := strings.ToLower(m.BuildID)
		if previous, seen := builds[m.Name]; seen && previous != build {
			ambiguous[m.Name] = true
		}
		builds[m.Name] = build
	}
	var out []location
	for _, f := range frames {
		build, found := builds[f.Module]
		if found && !ambiguous[f.Module] && offset.MatchString(f.Address) {
			out = append(out, location{f.Module, build, strings.ToLower(f.Address)})
		}
	}
	return out
}

// redacted is the marker the privacy policy stores instead of a filtered label.
const redacted = "[redacted]"

// CrashFingerprint returns a versioned signature over a filtered crash report.
// The first listed thread is taken as the faulting or blocked one. Named frames
// make the signature, without line numbers and addresses. A thread that names no
// function or file is signed by the offsets of the frames whose module has a
// known build identifier. Without those either, the report gets a signature of
// its own, because merging it with other reports would be a guess. Thread names,
// other threads, diagnostic source and confidence are excluded.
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
	named := false
	for _, f := range frames {
		if known(f.Function) || known(f.File) {
			named = true
			break
		}
	}
	canonical := struct {
		Category, Kind, Crash string
		Frames                []Frame
		Event                 string
		Located               []location `json:",omitempty"`
	}{Category: "crash", Kind: kind, Crash: normalize(c.Category)}
	switch {
	case named:
		canonical.Frames = normalizeFrames(frames)
	default:
		if canonical.Located = locations(frames, c.Modules); canonical.Located == nil {
			canonical.Frames = normalizeFrames(frames)
			canonical.Event = eventID
		}
	}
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
