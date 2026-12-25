package remote

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
)

// Fake is an in-memory Remote implementation safe for use in tests.
// The zero value is not usable; construct it with NewFake.
type storedObject struct {
	data      []byte
	updatedAt time.Time
}

type Fake struct {
	mu      sync.Mutex
	objects map[string]storedObject
}

// NewFake returns an empty in-memory Remote.
func NewFake() *Fake {
	return &Fake{objects: make(map[string]storedObject)}
}

var _ Remote = (*Fake)(nil)

var _ Presigner = (*Fake)(nil)

var _ Deleter = (*Fake)(nil)

// List returns the objects whose key has prefix, sorted by key.
func (f *Fake) List(ctx context.Context, prefix string) ([]Object, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()

	keys := make([]string, 0, len(f.objects))
	for key := range f.objects {
		if strings.HasPrefix(key, prefix) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)

	objects := make([]Object, 0, len(keys))
	for _, key := range keys {
		stored := f.objects[key]
		objects = append(objects, Object{Key: key, Size: int64(len(stored.data)), UpdatedAt: stored.updatedAt})
	}
	return objects, nil
}

// Get returns an independent copy of the object's bytes. A missing key
// yields an error wrapping ErrNotExist.
func (f *Fake) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()

	stored, ok := f.objects[key]
	if !ok {
		return nil, fmt.Errorf("remote: get %q: %w", key, ErrNotExist)
	}
	data := stored.data
	copied := make([]byte, len(data))
	copy(copied, data)
	return io.NopCloser(bytes.NewReader(copied)), nil
}

// Put consumes body fully and stores a copy under key, overwriting any
// existing object with the same key. The size argument is accepted for
// interface parity with the R2 adapter and is not trusted.
func (f *Fake) Put(ctx context.Context, key string, body io.Reader, size int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if body == nil {
		return fmt.Errorf("remote: put %q: nil body", key)
	}
	data, err := io.ReadAll(body)
	if err != nil {
		return fmt.Errorf("remote: put %q: read body: %w", key, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects[key] = storedObject{data: data, updatedAt: time.Now().UTC()}
	return nil
}

// PresignGet returns a deterministic fake URL for key. Expiry must be
// between 1 second and 7 days, matching the R2 adapter.
func (f *Fake) PresignGet(ctx context.Context, key string, expiry time.Duration) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if expiry < time.Second || expiry > 7*24*time.Hour {
		return "", fmt.Errorf("remote: presign get %q: expiry %s out of range (must be >= %s and <= %s)", key, expiry, time.Second, 7*24*time.Hour)
	}
	return fmt.Sprintf("fake://presigned/%s?expiry=%s", key, expiry.String()), nil
}

// Delete removes key if present. Deleting a missing key returns nil,
// matching S3 RemoveObject idempotency.
func (f *Fake) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.objects, key)
	return nil
}
