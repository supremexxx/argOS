package artifacts

import (
	"context"
	"crypto/sha256"
	"github.com/supremexxx/argOS/core/internal/platform"
	"io"
)

type Publisher struct {
	Staging  Staging
	MaxBytes int64
}

var _ Store = Publisher{}

func (p Publisher) Publish(ctx context.Context, project platform.Project, want Digest, src Source) (Reference, error) {
	var zero Reference
	if project == "" || src == nil || p.MaxBytes <= 0 {
		return zero, platform.Validation
	}
	if ctx.Err() != nil {
		return zero, platform.Deadline
	}
	stage, err := p.Staging.Begin(ctx, project)
	if err != nil {
		return zero, platform.Public(err)
	}
	defer stage.Release()
	h := sha256.New()
	buf := make([]byte, 32*1024)
	var total int64
	for {
		if ctx.Err() != nil {
			return zero, platform.Deadline
		}
		n, err := src.Read(ctx, buf)
		if ctx.Err() != nil {
			return zero, platform.Deadline
		}
		if err != nil && err != io.EOF {
			return zero, platform.Public(err)
		}
		if n < 0 || n > len(buf) || int64(n) > p.MaxBytes-total {
			return zero, platform.Validation
		}
		if n > 0 {
			if e := stage.Write(ctx, buf[:n]); e != nil {
				return zero, platform.Public(e)
			}
			h.Write(buf[:n])
			total += int64(n)
		}
		if err == io.EOF {
			break
		}
		if n == 0 {
			return zero, platform.Unavailable
		}
	}
	if Digest(h.Sum(nil)) != want {
		return zero, platform.Validation
	}
	ref := Reference{project, want, total}
	if ctx.Err() != nil {
		return zero, platform.Deadline
	}
	if err := stage.Commit(ctx, ref); err != nil {
		return zero, platform.Public(err)
	}
	return ref, nil
}
