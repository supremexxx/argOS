package artifacts

import (
	"context"
	"crypto/sha256"
	"github.com/supremexxx/argOS/core/internal/platform"
)

type Digest [sha256.Size]byte
type Reference struct {
	Project platform.Project
	Digest  Digest
	Size    int64
}

// Publish reads an interruptible stream into private staging; verify the complete digest
// before exposing a reference. Release staging resources on mismatch or cancellation.
// Caller owns the source; adapters handling blocking I/O must honor ctx during reads.
type Store interface {
	Publish(context.Context, platform.Project, Digest, Source) (Reference, error)
}

// Read must unblock on cancellation. The caller retains ownership of Source.
type Source interface {
	Read(context.Context, []byte) (int, error)
}
type Staging interface {
	Begin(context.Context, platform.Project) (Stage, error)
}
type Stage interface {
	Write(context.Context, []byte) error
	// Commit atomically makes the staged object visible under this verified reference.
	Commit(context.Context, Reference) error
	// Release frees resources, discarding any unpublished bytes.
	Release()
}
