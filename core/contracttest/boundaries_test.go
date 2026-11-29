package contracttest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/supremexxx/argOS/core/internal/jobs"
	"github.com/supremexxx/argOS/core/internal/metrics"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/symbolication"
	"go/parser"
	"go/token"
	"io/fs"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestDomainImports(t *testing.T) {
	// The Go compiler rejects cycles. This check also rejects reverse dependencies
	// that would compile, e.g. a domain reaching around its port into SQL or HTTP.
	root := "../internal"
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if strings.HasPrefix(filepath.ToSlash(rel), "storage/") || strings.HasPrefix(filepath.ToSlash(rel), "bootstrap/") || strings.HasPrefix(filepath.ToSlash(rel), "transport/") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, spec := range file.Imports {
			p, _ := strconv.Unquote(spec.Path.Value)
			if strings.Contains(p, "/internal/storage") || strings.Contains(p, "/internal/bootstrap") || p == "database/sql" || p == "net" || strings.HasPrefix(p, "net/http") || p == "github.com/lib/pq" || p == "github.com/mattn/go-sqlite3" {
				t.Errorf("%s imports %s", rel, p)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
func TestErrorClassificationAndLogs(t *testing.T) {
	for _, want := range []platform.Code{platform.Validation, platform.Unauthorized, platform.Forbidden, platform.NotFound, platform.Conflict, platform.Unavailable, platform.Deadline, platform.Internal} {
		if got := platform.Public(fmt.Errorf("synthetic-private: %w", want)); got != want {
			t.Fatal(got)
		}
	}
	for _, err := range []error{context.Canceled, context.DeadlineExceeded} {
		if platform.Public(err) != platform.Deadline {
			t.Fatal(err)
		}
	}
	if platform.Public(errors.New("synthetic-private")) != platform.Internal {
		t.Fatal("unclassified failure")
	}
	var buf bytes.Buffer
	(platform.SafeLogger{Output: &buf}).Failure(platform.Code("synthetic-private"))
	if buf.String() != "core_failure internal\n" {
		t.Fatal("unsafe diagnostic")
	}
}
func TestFencing(t *testing.T) {
	now := time.Now()
	current := jobs.Lease{Project: "p", JobID: "job", Owner: "w", Fence: 2, Until: now.Add(time.Minute)}
	if err := current.Check(current, now); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*jobs.Lease){func(l *jobs.Lease) { l.Fence-- }, func(l *jobs.Lease) { l.Project = "q" }, func(l *jobs.Lease) { l.Owner = "other" }, func(l *jobs.Lease) { l.JobID = "other" }} {
		old := current
		mutate(&old)
		if current.Check(old, now) != platform.Conflict {
			t.Fatal(old)
		}
	}
	if current.Check(current, current.Until) != platform.Conflict {
		t.Fatal("expired lease accepted")
	}
}
func TestMeasurementsAndBuildProvenance(t *testing.T) {
	s := metrics.Sample{Project: "p", Series: "startup", IdempotencyKey: "e", Unit: "ms", Coverage: .8, Value: 12, Observed: 10}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*metrics.Sample){func(x *metrics.Sample) { x.Coverage = 1.1 }, func(x *metrics.Sample) { x.Value = math.NaN() }, func(x *metrics.Sample) { x.Unit = "" }, func(x *metrics.Sample) { x.IdempotencyKey = "" }} {
		bad := s
		mutate(&bad)
		if bad.Validate() != platform.Validation {
			t.Fatal(bad)
		}
	}
	counter := metrics.PopulationCount{Project: "p", IdempotencyKey: "window-1", Series: "sessions", Unit: "session", Count: 0, Coverage: 1}
	if err := counter.Validate(); err != nil {
		t.Fatal(err)
	}
	counter.Coverage = math.NaN()
	if counter.Validate() != platform.Validation {
		t.Fatal("invalid counter coverage")
	}
	report := symbolication.Report{Project: "p", ReportID: "r", BuildID: "b", RawFrames: "original"}
	r := symbolication.Result{Project: "p", ReportID: "r", BuildID: "b", ResolverVersion: "1"}
	if err := r.ValidateFor(report); err != nil {
		t.Fatal(err)
	}
	r.BuildID = "other"
	if r.ValidateFor(report) != platform.Conflict {
		t.Fatal("mismatched build")
	}
}
