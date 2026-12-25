// Package remote defines the storage seam used by the sync engine: a small
// List/Get/Put interface with an in-memory fake for tests and an R2 adapter
// backed by an S3-compatible client.
package remote

import (
	"context"
	"errors"
	"io"
	"time"
)

// ErrNotExist is returned (wrapped) when an object key does not exist.
// Callers test for it with errors.Is.
var ErrNotExist = errors.New("remote: object does not exist")

// Object is one remote object as seen through List.
type Object struct {
	Key  string
	Size int64
	// UpdatedAt is when the object was last modified remotely. It is the
	// zero time when the adapter cannot supply a modification time.
	UpdatedAt time.Time
}

// Remote is the storage interface the sync engine depends on.
// Implementations must never include credential values in returned errors.
type Remote interface {
	List(ctx context.Context, prefix string) ([]Object, error)
	Get(ctx context.Context, key string) (io.ReadCloser, error)
	Put(ctx context.Context, key string, body io.Reader, size int64) error
}

// Presigner is an optional capability, separate from Remote, for adapters
// that can mint expiring download URLs (used by the Share Service).
type Presigner interface {
	PresignGet(ctx context.Context, key string, expiry time.Duration) (string, error)
}

// Deleter is an optional capability, separate from Remote, for adapters
// that can delete objects (used by the Share Service).
type Deleter interface {
	Delete(ctx context.Context, key string) error
}
