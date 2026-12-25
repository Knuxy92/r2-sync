package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"

	"r2-sync/internal/config"
)

func mustPut(t *testing.T, r Remote, key, body string) {
	t.Helper()
	if err := r.Put(context.Background(), key, strings.NewReader(body), int64(len(body))); err != nil {
		t.Fatalf("Put(%q): %v", key, err)
	}
}

func mustGet(t *testing.T, r Remote, key string) string {
	t.Helper()
	rc, err := r.Get(context.Background(), key)
	if err != nil {
		t.Fatalf("Get(%q): %v", key, err)
	}
	defer rc.Close()
	data, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("read Get(%q): %v", key, err)
	}
	return string(data)
}

func TestFakeRoundTrip(t *testing.T) {
	fake := NewFake()
	mustPut(t, fake, "Skills/hello.txt", "hello, r2")

	if got := mustGet(t, fake, "Skills/hello.txt"); got != "hello, r2" {
		t.Fatalf("round-trip bytes = %q, want %q", got, "hello, r2")
	}
}

// Two Gets must not share state: draining the first must not affect the second.
func TestFakeGetIndependentCopy(t *testing.T) {
	fake := NewFake()
	mustPut(t, fake, "k", "abcdef")

	first := mustGet(t, fake, "k")
	second := mustGet(t, fake, "k")
	if first != "abcdef" || second != "abcdef" {
		t.Fatalf("independent gets = %q, %q; want both %q", first, second, "abcdef")
	}
}

func TestFakeListPrefixFilteringAndSorting(t *testing.T) {
	fake := NewFake()
	mustPut(t, fake, "Skills/b.txt", "bb")
	mustPut(t, fake, "Config/opencode.jsonc", "{}")
	mustPut(t, fake, "Skills/a.txt", "a")
	mustPut(t, fake, "Skills/sub/c.txt", "ccc")

	got, err := fake.List(context.Background(), "Skills/")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	want := []Object{
		{Key: "Skills/a.txt", Size: 1},
		{Key: "Skills/b.txt", Size: 2},
		{Key: "Skills/sub/c.txt", Size: 3},
	}
	if len(got) != len(want) {
		t.Fatalf("List(Skills/) = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i].Key != want[i].Key || got[i].Size != want[i].Size {
			t.Fatalf("List(Skills/)[%d] = %+v, want key=%q size=%d", i, got[i], want[i].Key, want[i].Size)
		}
		if got[i].UpdatedAt.IsZero() {
			t.Errorf("List(Skills/)[%d] UpdatedAt is zero, want Put-stamped time", i)
		}
	}

	all, err := fake.List(context.Background(), "")
	if err != nil {
		t.Fatalf("List(all): %v", err)
	}
	if len(all) != 4 {
		t.Fatalf("List(all) returned %d objects, want 4: %+v", len(all), all)
	}
}

func TestFakeListUpdatedAtStampedOnPut(t *testing.T) {
	fake := NewFake()
	before := time.Now().UTC()
	mustPut(t, fake, "Skills/hello.txt", "hello, r2")

	objects, err := fake.List(context.Background(), "Skills/")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(objects) != 1 {
		t.Fatalf("List returned %d objects, want 1: %+v", len(objects), objects)
	}
	if objects[0].UpdatedAt.IsZero() {
		t.Fatal("UpdatedAt is zero after Put, want stamped time")
	}
	if objects[0].UpdatedAt.Before(before) {
		t.Fatalf("UpdatedAt = %v, want not before Put time %v", objects[0].UpdatedAt, before)
	}
}

func TestFakeGetMissingIsErrNotExist(t *testing.T) {
	fake := NewFake()
	rc, err := fake.Get(context.Background(), "Skills/nope.txt")
	if err == nil {
		t.Fatal("Get(missing) succeeded, want ErrNotExist")
	}
	if !errors.Is(err, ErrNotExist) {
		t.Fatalf("Get(missing) error = %v, want errors.Is(err, ErrNotExist)", err)
	}
	if rc != nil {
		t.Fatal("Get(missing) returned a non-nil reader")
	}
}

func TestFakePutOverwriteSameKey(t *testing.T) {
	fake := NewFake()
	mustPut(t, fake, "k", "first")
	mustPut(t, fake, "k", "second-value")

	if got := mustGet(t, fake, "k"); got != "second-value" {
		t.Fatalf("after overwrite Get = %q, want %q", got, "second-value")
	}
	objects, err := fake.List(context.Background(), "")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	want := []Object{{Key: "k", Size: int64(len("second-value"))}}
	if len(objects) != len(want) {
		t.Fatalf("List after overwrite = %+v, want %+v", objects, want)
	}
	if objects[0].Key != want[0].Key || objects[0].Size != want[0].Size {
		t.Fatalf("List after overwrite = %+v, want %+v", objects, want)
	}
	if objects[0].UpdatedAt.IsZero() {
		t.Errorf("List after overwrite UpdatedAt is zero, want Put-stamped time")
	}
}

// Construction must succeed with dummy credentials and must not dial:
// NewR2 only builds the client, it performs no network I/O.
func TestNewR2WithDummyConfigDoesNotDial(t *testing.T) {
	cfg := &config.Config{
		AccessKeyID:     "dummy-access-key-id",
		SecretAccessKey: "dummy-secret-access-key",
		BucketName:      "dummy-bucket",
		AccountID:       "dummy-account-id",
	}
	r, err := NewR2(cfg)
	if err != nil {
		t.Fatalf("NewR2(dummy): %v", err)
	}
	if r == nil {
		t.Fatal("NewR2(dummy) returned nil adapter")
	}
	if r.bucket != "dummy-bucket" {
		t.Fatalf("adapter bucket = %q, want %q", r.bucket, "dummy-bucket")
	}
	var _ Remote = r
}

func TestNewR2ErrorsNeverContainSecret(t *testing.T) {
	const dummySecret = "dummy-secret-access-key"

	if _, err := NewR2(nil); err == nil {
		t.Fatal("NewR2(nil) succeeded, want error")
	} else if strings.Contains(err.Error(), dummySecret) {
		t.Fatalf("NewR2(nil) error leaks secret: %v", err)
	}

	cfg := &config.Config{
		AccessKeyID:     "dummy-access-key-id",
		SecretAccessKey: dummySecret,
		BucketName:      "dummy-bucket",
		// AccountID left empty so Endpoint() is empty and construction fails.
	}
	_, err := NewR2(cfg)
	if err == nil {
		t.Fatal("NewR2(empty account) succeeded, want error")
	}
	if strings.Contains(err.Error(), dummySecret) || strings.Contains(err.Error(), "dummy-access-key-id") {
		t.Fatalf("NewR2 error leaks credential value: %v", err)
	}
}

// Fake must be safe for concurrent Put/List/Get: parallel sync workers
// hammer it from several goroutines at once.
func TestFakeConcurrentPutListGet(t *testing.T) {
	fake := NewFake()
	ctx := context.Background()
	const n = 64
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			key := fmt.Sprintf("k%02d", i)
			body := fmt.Sprintf("value-%d", i)
			if err := fake.Put(ctx, key, strings.NewReader(body), int64(len(body))); err != nil {
				errs <- fmt.Errorf("Put(%q): %w", key, err)
				return
			}
			objs, err := fake.List(ctx, "k")
			if err != nil {
				errs <- fmt.Errorf("List: %w", err)
				return
			}
			if len(objs) == 0 {
				errs <- fmt.Errorf("List(k) empty after Put(%q)", key)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	objs, err := fake.List(ctx, "k")
	if err != nil {
		t.Fatalf("final List: %v", err)
	}
	if len(objs) != n {
		t.Fatalf("final List = %d objects, want %d", len(objs), n)
	}
	for i := 0; i < n; i++ {
		key := fmt.Sprintf("k%02d", i)
		if got := mustGet(t, fake, key); got != fmt.Sprintf("value-%d", i) {
			t.Errorf("Get(%q) = %q, want %q", key, got, fmt.Sprintf("value-%d", i))
		}
	}
}

func TestFakePresignGetDeterministicFormat(t *testing.T) {
	fake := NewFake()
	cases := []struct {
		key    string
		expiry time.Duration
		want   string
	}{
		{"Share/abc123/file.txt", 2 * time.Hour, "fake://presigned/Share/abc123/file.txt?expiry=2h0m0s"},
		{"Share/abc123/archive.zip", 90 * time.Minute, "fake://presigned/Share/abc123/archive.zip?expiry=1h30m0s"},
		{"k", 24 * time.Hour, "fake://presigned/k?expiry=24h0m0s"},
	}
	for _, tc := range cases {
		got, err := fake.PresignGet(context.Background(), tc.key, tc.expiry)
		if err != nil {
			t.Fatalf("PresignGet(%q, %v): %v", tc.key, tc.expiry, err)
		}
		if got != tc.want {
			t.Errorf("PresignGet(%q, %v) = %q, want %q", tc.key, tc.expiry, got, tc.want)
		}
	}
}

func TestFakePresignGetNonPositiveExpiry(t *testing.T) {
	fake := NewFake()
	for _, expiry := range []time.Duration{0, -time.Hour} {
		got, err := fake.PresignGet(context.Background(), "Share/abc/file.txt", expiry)
		if err == nil {
			t.Fatalf("PresignGet(expiry=%v) succeeded with %q, want error", expiry, got)
		}
		if got != "" {
			t.Errorf("PresignGet(expiry=%v) returned %q alongside error, want empty", expiry, got)
		}
		if !strings.Contains(err.Error(), "Share/abc/file.txt") {
			t.Errorf("PresignGet(expiry=%v) error = %v, want it to name the key", expiry, err)
		}
	}
}

func TestFakeDeleteExistingKey(t *testing.T) {
	fake := NewFake()
	mustPut(t, fake, "Share/abc/file.txt", "data")

	if err := fake.Delete(context.Background(), "Share/abc/file.txt"); err != nil {
		t.Fatalf("Delete(existing): %v", err)
	}
	if _, err := fake.Get(context.Background(), "Share/abc/file.txt"); !errors.Is(err, ErrNotExist) {
		t.Fatalf("Get after Delete error = %v, want errors.Is(err, ErrNotExist)", err)
	}
}

func TestFakeDeleteMissingKeyReturnsNil(t *testing.T) {
	fake := NewFake()
	if err := fake.Delete(context.Background(), "no/such/key"); err != nil {
		t.Fatalf("Delete(missing) = %v, want nil (idempotent)", err)
	}
	// Deleting again stays nil.
	mustPut(t, fake, "k", "v")
	if err := fake.Delete(context.Background(), "k"); err != nil {
		t.Fatalf("Delete(k): %v", err)
	}
	if err := fake.Delete(context.Background(), "k"); err != nil {
		t.Fatalf("second Delete(k) = %v, want nil", err)
	}
}

// Offline only: presigning locally must not need access to the real bucket.
// If the client insists on a network round-trip (e.g. bucket-location
// lookup) against the dummy endpoint, skip instead of hanging.
func TestR2PresignGetOfflineDummyConfig(t *testing.T) {
	cfg := &config.Config{
		AccessKeyID:     "dummy-access-key-id",
		SecretAccessKey: "dummy-secret-access-key",
		BucketName:      "dummy-bucket",
		AccountID:       "0123456789abcdef0123456789abcdef",
	}
	r, err := NewR2(cfg)
	if err != nil {
		t.Fatalf("NewR2(dummy): %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	const key = "Share/dummy-id/file.txt"
	u, err := r.PresignGet(ctx, key, time.Hour)
	if err != nil {
		t.Skipf("offline presign unavailable with dummy config (network/location lookup): %v", err)
	}
	for _, want := range []string{"dummy-bucket", key, "X-Amz-Signature="} {
		if !strings.Contains(u, want) {
			t.Fatalf("presigned URL %q missing %q", u, want)
		}
	}
}

func TestIsNotExistNarrowMapping(t *testing.T) {
	cases := []struct {
		name string
		resp minio.ErrorResponse
		want bool
	}{
		{"NoSuchKey 404 maps", minio.ErrorResponse{Code: minio.NoSuchKey, StatusCode: 404}, true},
		{"bare 404 maps", minio.ErrorResponse{Code: "", StatusCode: 404}, true},
		{"NoSuchBucket 404 does not map", minio.ErrorResponse{Code: minio.NoSuchBucket, StatusCode: 404}, false},
		{"AccessDenied 403 does not map", minio.ErrorResponse{Code: "AccessDenied", StatusCode: 403}, false},
		{"bare 403 does not map", minio.ErrorResponse{Code: "", StatusCode: 403}, false},
		{"other error does not map", minio.ErrorResponse{Code: "InternalError", StatusCode: 500}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isNotExist(tc.resp); got != tc.want {
				t.Errorf("isNotExist(%+v) = %v, want %v", tc.resp, got, tc.want)
			}
		})
	}
	if isNotExist(fmt.Errorf("plain unrelated error")) {
		t.Errorf("isNotExist(plain error) = true, want false")
	}
}

func TestR2PresignGetRejectsOutOfRangeExpiry(t *testing.T) {
	cfg := &config.Config{
		AccessKeyID:     "dummy-access-key-id",
		SecretAccessKey: "dummy-secret-access-key",
		BucketName:      "dummy-bucket",
		AccountID:       "0123456789abcdef0123456789abcdef",
	}
	r, err := NewR2(cfg)
	if err != nil {
		t.Fatalf("NewR2(dummy): %v", err)
	}
	for _, exp := range []time.Duration{0, 500 * time.Millisecond, 7*24*time.Hour + time.Second, 8 * 24 * time.Hour} {
		if _, err := r.PresignGet(context.Background(), "Share/x/file.txt", exp); err == nil {
			t.Errorf("PresignGet(expiry=%s) succeeded, want range error", exp)
		}
	}
}

type errReadCloser struct{ err error }

func (e *errReadCloser) Read([]byte) (int, error) { return 0, e.err }
func (e *errReadCloser) Close() error             { return nil }

func TestNotExistReadCloserMapsReadError(t *testing.T) {
	rc := &notExistReadCloser{
		rc:  &errReadCloser{err: minio.ErrorResponse{Code: minio.NoSuchKey, StatusCode: 404}},
		key: "Skills/manifest.json",
	}
	defer rc.Close()
	if _, err := rc.Read(make([]byte, 8)); !errors.Is(err, ErrNotExist) {
		t.Errorf("Read err = %v, want errors.Is ErrNotExist", err)
	}

	other := &notExistReadCloser{
		rc:  &errReadCloser{err: minio.ErrorResponse{Code: minio.NoSuchBucket, StatusCode: 404}},
		key: "Skills/manifest.json",
	}
	defer other.Close()
	if _, err := other.Read(make([]byte, 8)); errors.Is(err, ErrNotExist) {
		t.Errorf("Read NoSuchBucket err = %v, want NOT ErrNotExist", err)
	}
}
