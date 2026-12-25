package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"storage-cf/internal/config"
)

// R2 is a Remote adapter backed by Cloudflare R2 over its S3-compatible API.
type R2 struct {
	client *minio.Client
	bucket string
}

var _ Remote = (*R2)(nil)

var _ Presigner = (*R2)(nil)

var _ Deleter = (*R2)(nil)

// NewR2 builds an R2 adapter from cfg. It performs no network I/O: minio.New
// only validates the endpoint and options, so construction is safe in tests
// with dummy credentials. Returned errors never contain credential values.
func NewR2(cfg *config.Config) (*R2, error) {
	if cfg == nil {
		return nil, errors.New("remote: nil config")
	}
	endpoint := strings.TrimPrefix(cfg.Endpoint(), "https://")
	if endpoint == "" {
		return nil, errors.New("remote: empty endpoint (missing account ID)")
	}
	client, err := minio.New(endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(cfg.AccessKeyID, cfg.SecretAccessKey, ""),
		Secure: true,
		Region: "auto",
	})
	if err != nil {
		return nil, fmt.Errorf("remote: create R2 client: %w", err)
	}
	return &R2{client: client, bucket: cfg.BucketName}, nil
}

// List drains the minio listing channel fully and propagates the first
// per-object error, if any.
func (r *R2) List(ctx context.Context, prefix string) ([]Object, error) {
	channel := r.client.ListObjects(ctx, r.bucket, minio.ListObjectsOptions{
		Prefix:    prefix,
		Recursive: true,
	})
	objects := []Object{}
	var firstErr error
	for info := range channel {
		if info.Err != nil {
			if firstErr == nil {
				firstErr = info.Err
			}
			continue
		}
		objects = append(objects, Object{Key: info.Key, Size: info.Size, UpdatedAt: info.LastModified})
	}
	if firstErr != nil {
		return nil, fmt.Errorf("remote: list %q: %w", prefix, firstErr)
	}
	return objects, nil
}

// Get stats the object first so a missing key is reported eagerly as an
// error wrapping ErrNotExist, then returns the object body. minio's
// GetObject is otherwise lazy and would surface the failure only on Read.
func (r *R2) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	if _, err := r.client.StatObject(ctx, r.bucket, key, minio.StatObjectOptions{}); err != nil {
		if isNotExist(err) {
			return nil, fmt.Errorf("remote: get %q: %w", key, ErrNotExist)
		}
		return nil, fmt.Errorf("remote: get %q: %w", key, err)
	}
	object, err := r.client.GetObject(ctx, r.bucket, key, minio.GetObjectOptions{})
	if err != nil {
		if isNotExist(err) {
			return nil, fmt.Errorf("remote: get %q: %w", key, ErrNotExist)
		}
		return nil, fmt.Errorf("remote: get %q: %w", key, err)
	}
	return object, nil
}

// Put uploads body under key with the given size (size is passed through to
// the client; -1 selects a streaming multipart upload there).
func (r *R2) Put(ctx context.Context, key string, body io.Reader, size int64) error {
	if _, err := r.client.PutObject(ctx, r.bucket, key, body, size, minio.PutObjectOptions{}); err != nil {
		return fmt.Errorf("remote: put %q: %w", key, err)
	}
	return nil
}

// PresignGet returns a presigned URL for key valid for expiry.
func (r *R2) PresignGet(ctx context.Context, key string, expiry time.Duration) (string, error) {
	u, err := r.client.PresignedGetObject(ctx, r.bucket, key, expiry, url.Values{})
	if err != nil {
		return "", fmt.Errorf("remote: presign get %q: %w", key, err)
	}
	return u.String(), nil
}

// Delete removes key. A missing key is not an error, matching S3
// RemoveObject semantics.
func (r *R2) Delete(ctx context.Context, key string) error {
	if err := r.client.RemoveObject(ctx, r.bucket, key, minio.RemoveObjectOptions{}); err != nil {
		return fmt.Errorf("remote: delete %q: %w", key, err)
	}
	return nil
}

// isNotExist reports whether err is minio's NoSuchKey response. A bare 404
// status is accepted too, since a HEAD-style Stat may carry no error code.
func isNotExist(err error) bool {
	resp := minio.ToErrorResponse(err)
	return resp.Code == minio.NoSuchKey || resp.StatusCode == http.StatusNotFound
}
