package symbolication

import (
	"context"
	"github.com/supremexxx/argOS/core/internal/platform"
)

type Report struct {
	Project                      platform.Project
	ReportID, BuildID, RawFrames string
}
type Result struct {
	Project                                            platform.Project
	ReportID, BuildID, ResolverVersion, ResolvedFrames string
}

func (r Result) ValidateFor(report Report) error {
	if report.Project == "" || report.ReportID == "" || report.BuildID == "" || r.ResolverVersion == "" {
		return platform.Validation
	}
	if r.Project != report.Project || r.ReportID != report.ReportID || r.BuildID != report.BuildID {
		return platform.Conflict
	}
	return nil
}

// Resolve requires matching project/build artifacts and appends a versioned result; raw frames remain immutable.
type Service interface {
	Resolve(context.Context, Report) (Result, error)
}
