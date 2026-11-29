// Package platform contains shared value types and injectable runtime primitives.
package platform

import (
	"context"
	"errors"
	"io"
	"time"
)

type Project string
type Code string

const (
	Validation   Code = "validation"
	Unauthorized Code = "unauthorized"
	Forbidden    Code = "forbidden"
	NotFound     Code = "not-found"
	Conflict     Code = "conflict"
	Unavailable  Code = "unavailable"
	Deadline     Code = "deadline"
	Internal     Code = "internal"
)

func (c Code) Error() string { return string(c) }

// Public returns a bounded classification. Detailed causes never enter public errors.
func Public(err error) Code {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return Deadline
	}
	var code Code
	if errors.As(err, &code) {
		switch code {
		case Validation, Unauthorized, Forbidden, NotFound, Conflict, Unavailable, Deadline:
			return code
		}
	}
	return Internal
}

type Clock interface {
	Now() time.Time
	Since(time.Time) time.Duration
}
type SystemClock struct{}

func (SystemClock) Now() time.Time                      { return time.Now() }
func (SystemClock) Since(start time.Time) time.Duration { return time.Since(start) }

type IDSource interface{ NewID() (string, error) }

// Logger takes fixed categories only; no telemetry, raw error, key or format string.
type Logger interface{ Failure(Code) }

type SafeLogger struct{ Output io.Writer }

func (l SafeLogger) Failure(c Code) { io.WriteString(l.Output, "core_failure "+string(Public(c))+"\n") }
