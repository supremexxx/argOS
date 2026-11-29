package artifacts_test

import (
	"context"
	"crypto/sha256"
	"github.com/supremexxx/argOS/core/internal/artifacts"
	"github.com/supremexxx/argOS/core/internal/platform"
	"io"
	"testing"
)

type source func(context.Context, []byte) (int, error)

func (s source) Read(c context.Context, p []byte) (int, error) { return s(c, p) }

type staging struct{ closed, published bool }

func (s *staging) Begin(context.Context, platform.Project) (artifacts.Stage, error) { return s, nil }
func (s *staging) Write(context.Context, []byte) error                              { return nil }
func (s *staging) Commit(context.Context, artifacts.Reference) error                { s.published = true; return nil }
func (s *staging) Release()                                                         { s.closed = true }
func TestVerifiedPublication(t *testing.T) {
	sum := sha256.Sum256([]byte("abc"))
	for _, tc := range []struct {
		name string
		data string
		want error
	}{{"match", "abc", nil}, {"mismatch", "xyz", platform.Validation}, {"oversize", "abcd", platform.Validation}} {
		t.Run(tc.name, func(t *testing.T) {
			s := new(staging)
			p := artifacts.Publisher{Staging: s, MaxBytes: 3}
			ref, err := p.Publish(context.Background(), "tenant", sum, source(func(_ context.Context, b []byte) (int, error) { return copy(b, tc.data), io.EOF }))
			if err != tc.want || !s.closed || s.published != (err == nil) {
				t.Fatal(ref, err, s)
			}
			if err == nil && (ref.Project != "tenant" || ref.Digest != sum || ref.Size != 3) {
				t.Fatal(ref)
			}
		})
	}
}
func TestCancelledArtifactReleasesStage(t *testing.T) {
	s := new(staging)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	entered := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := (artifacts.Publisher{Staging: s, MaxBytes: 3}).Publish(ctx, "tenant", artifacts.Digest{}, source(func(c context.Context, _ []byte) (int, error) {
			close(entered)
			<-c.Done()
			return 0, c.Err()
		}))
		done <- err
	}()
	<-entered
	cancel()
	if err := <-done; err != platform.Deadline || !s.closed || s.published {
		t.Fatal(err, s)
	}
}
