package share

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"storage-cf/internal/customcfg"
	"storage-cf/internal/remote"
)

func writeFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func defaultPolicy(t *testing.T) customcfg.SharePolicy {
	t.Helper()
	p, err := customcfg.ResolveShare(&customcfg.File{})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func readObject(t *testing.T, fake *remote.Fake, key string) []byte {
	t.Helper()
	rc, err := fake.Get(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	data, err := io.ReadAll(rc)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func zipEntries(t *testing.T, data []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[string]string)
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = string(b)
	}
	return out
}

func TestShareSingleFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "hello.txt")
	writeFile(t, p, "hello share")

	fake := remote.NewFake()
	svc := &Service{Remote: fake, Policy: defaultPolicy(t)}

	before := time.Now().UTC()
	res, err := svc.Share(context.Background(), p, 24*time.Hour, nil)
	if err != nil {
		t.Fatal(err)
	}
	after := time.Now().UTC()

	if len(res.ID) != 32 {
		t.Errorf("ID = %q, want 32 hex chars", res.ID)
	}
	if !strings.HasPrefix(res.Key, "Share/"+res.ID+"/") {
		t.Errorf("Key = %q, want prefix Share/%s/", res.Key, res.ID)
	}
	if !strings.HasSuffix(res.Key, "/hello.txt") {
		t.Errorf("Key = %q, want suffix /hello.txt", res.Key)
	}
	if want := "fake://presigned/" + res.Key; !strings.HasPrefix(res.URL, want) {
		t.Errorf("URL = %q, want prefix %q", res.URL, want)
	}
	if got := string(readObject(t, fake, res.Key)); got != "hello share" {
		t.Errorf("stored content = %q, want %q", got, "hello share")
	}
	if res.Files != 1 || res.Bytes != int64(len("hello share")) {
		t.Errorf("Files=%d Bytes=%d, want 1/%d", res.Files, res.Bytes, len("hello share"))
	}
	if len(res.Skipped) != 0 {
		t.Errorf("Skipped = %v, want empty", res.Skipped)
	}
	if res.ExpiresAt.Before(before.Add(24*time.Hour)) || res.ExpiresAt.After(after.Add(24*time.Hour)) {
		t.Errorf("ExpiresAt = %v, want ~24h after now", res.ExpiresAt)
	}
}

func TestShareFolderExcludesByDefaultPolicy(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "proj")
	writeFile(t, filepath.Join(root, "a.txt"), "aaa")
	writeFile(t, filepath.Join(root, "sub", "b.txt"), "bbb")
	writeFile(t, filepath.Join(root, "node_modules", "pkg", "index.js"), "nm")
	writeFile(t, filepath.Join(root, "dist", "bundle.js"), "dist")
	writeFile(t, filepath.Join(root, ".env"), "SECRET=1")
	writeFile(t, filepath.Join(root, "x.log"), "log")

	fake := remote.NewFake()
	svc := &Service{Remote: fake, Policy: defaultPolicy(t)}
	res, err := svc.Share(context.Background(), root, time.Hour, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(res.Key, "/proj.zip") {
		t.Errorf("Key = %q, want suffix /proj.zip", res.Key)
	}
	if res.Files != 2 {
		t.Errorf("Files = %d, want 2", res.Files)
	}
	entries := zipEntries(t, readObject(t, fake, res.Key))
	wantEntries := map[string]string{"proj/a.txt": "aaa", "proj/sub/b.txt": "bbb"}
	if len(entries) != len(wantEntries) {
		t.Fatalf("zip entries = %v, want %v", keys(entries), keys(wantEntries))
	}
	for name, content := range wantEntries {
		if entries[name] != content {
			t.Errorf("entry %q = %q, want %q", name, entries[name], content)
		}
	}
	wantSkipped := []string{".env", "dist", "node_modules", "x.log"}
	if strings.Join(res.Skipped, ",") != strings.Join(wantSkipped, ",") {
		t.Errorf("Skipped = %v, want %v", res.Skipped, wantSkipped)
	}
}

func TestShareFolderNodeModulesRuleDisabled(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "proj")
	writeFile(t, filepath.Join(root, "a.txt"), "aaa")
	writeFile(t, filepath.Join(root, "node_modules", "pkg", "index.js"), "nm")

	policy, err := customcfg.ResolveShare(&customcfg.File{
		Share: &customcfg.ShareSection{Exclude: map[string]bool{"nodeModules": false}},
	})
	if err != nil {
		t.Fatal(err)
	}
	fake := remote.NewFake()
	svc := &Service{Remote: fake, Policy: policy}
	res, err := svc.Share(context.Background(), root, time.Hour, nil)
	if err != nil {
		t.Fatal(err)
	}
	entries := zipEntries(t, readObject(t, fake, res.Key))
	if entries["proj/node_modules/pkg/index.js"] != "nm" {
		t.Errorf("zip entries = %v, want node_modules file included", keys(entries))
	}
	for _, s := range res.Skipped {
		if s == "node_modules" {
			t.Errorf("Skipped = %v, node_modules must not be skipped when rule off", res.Skipped)
		}
	}
}

func TestShareFolderVCSExactMatchKeepsGitHubAndGitignore(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "proj")
	writeFile(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main\n")
	writeFile(t, filepath.Join(root, ".github", "workflows", "ci.yml"), "name: ci\n")
	writeFile(t, filepath.Join(root, ".gitignore"), "node_modules/\n")
	writeFile(t, filepath.Join(root, "src", "main.txt"), "main")

	fake := remote.NewFake()
	svc := &Service{Remote: fake, Policy: defaultPolicy(t)}
	res, err := svc.Share(context.Background(), root, time.Hour, nil)
	if err != nil {
		t.Fatal(err)
	}
	entries := zipEntries(t, readObject(t, fake, res.Key))
	wantEntries := map[string]string{
		"proj/.github/workflows/ci.yml": "name: ci\n",
		"proj/.gitignore":               "node_modules/\n",
		"proj/src/main.txt":             "main",
	}
	if len(entries) != len(wantEntries) {
		t.Fatalf("zip entries = %v, want %v", keys(entries), keys(wantEntries))
	}
	for name, content := range wantEntries {
		if entries[name] != content {
			t.Errorf("entry %q = %q, want %q", name, entries[name], content)
		}
	}
	for name := range entries {
		if strings.Contains(name, "/.git/") {
			t.Errorf("zip entry %q is under .git/, want none", name)
		}
	}
	foundSkipped := false
	for _, s := range res.Skipped {
		if s == ".git" {
			foundSkipped = true
		}
	}
	if !foundSkipped {
		t.Errorf("Skipped = %v, want it to contain %q", res.Skipped, ".git")
	}
}

func TestShareHardLockEnvAndSecretKeys(t *testing.T) {
	policy := customcfg.SharePolicy{Exclude: map[string]bool{"envFiles": false, "secretKeys": false}}
	cases := []struct {
		name    string
		file    string
		wantErr string
	}{
		{"env", ".env", "envFiles"},
		{"pem", "cert.pem", "secretKeys"},
		{"key", "id.key", "secretKeys"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, tc.file)
			writeFile(t, p, "x")
			fake := remote.NewFake()
			svc := &Service{Remote: fake, Policy: policy}
			_, err := svc.Share(context.Background(), p, time.Hour, nil)
			if err == nil {
				t.Fatalf("Share(%s) succeeded, want error mentioning %s", tc.file, tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error = %v, want mention of %s", err, tc.wantErr)
			}
			objs, lerr := fake.List(context.Background(), "Share/")
			if lerr != nil || len(objs) != 0 {
				t.Errorf("fake objects = %v (err %v), want empty", objs, lerr)
			}
		})
	}
}

func TestShareRootExcludedByRule(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "dist")
	writeFile(t, filepath.Join(root, "bundle.js"), "x")
	fake := remote.NewFake()
	svc := &Service{Remote: fake, Policy: defaultPolicy(t)}
	_, err := svc.Share(context.Background(), root, time.Hour, nil)
	if err == nil {
		t.Fatal("Share(dist folder) succeeded, want rule error")
	}
	if !strings.Contains(err.Error(), "buildOutputs") {
		t.Errorf("error = %v, want mention of buildOutputs", err)
	}
	objs, _ := fake.List(context.Background(), "Share/")
	if len(objs) != 0 {
		t.Errorf("fake objects = %v, want empty (nothing shared)", objs)
	}
}

func TestShareValidationErrors(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.txt")
	writeFile(t, p, "aaa")
	emptyDir := filepath.Join(dir, "empty")
	if err := os.Mkdir(emptyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "nope.txt")

	t.Run("empty folder", func(t *testing.T) {
		fake := remote.NewFake()
		svc := &Service{Remote: fake, Policy: defaultPolicy(t)}
		_, err := svc.Share(context.Background(), emptyDir, time.Hour, nil)
		if err == nil || !strings.Contains(err.Error(), "nothing to share") {
			t.Errorf("error = %v, want nothing to share", err)
		}
	})
	t.Run("path missing", func(t *testing.T) {
		fake := remote.NewFake()
		svc := &Service{Remote: fake, Policy: defaultPolicy(t)}
		_, err := svc.Share(context.Background(), missing, time.Hour, nil)
		if err == nil || !strings.Contains(err.Error(), missing) {
			t.Errorf("error = %v, want mention of %q", err, missing)
		}
	})
	for _, exp := range []time.Duration{0, -time.Hour, 8 * 24 * time.Hour} {
		t.Run("expiry "+exp.String(), func(t *testing.T) {
			fake := remote.NewFake()
			svc := &Service{Remote: fake, Policy: defaultPolicy(t)}
			_, err := svc.Share(context.Background(), p, exp, nil)
			if err == nil {
				t.Errorf("Share(expiry=%s) succeeded, want error", exp)
			}
		})
	}
	t.Run("remote not presigner", func(t *testing.T) {
		svc := &Service{Remote: noPresignRemote{}, Policy: defaultPolicy(t)}
		_, err := svc.Share(context.Background(), p, time.Hour, nil)
		if err == nil || !strings.Contains(err.Error(), "presign") {
			t.Errorf("error = %v, want presign error", err)
		}
	})
}

func TestShareFolderAllExcludedIsNothingToShare(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "proj")
	writeFile(t, filepath.Join(root, ".env"), "SECRET=1")
	fake := remote.NewFake()
	svc := &Service{Remote: fake, Policy: defaultPolicy(t)}
	_, err := svc.Share(context.Background(), root, time.Hour, nil)
	if err == nil || !strings.Contains(err.Error(), "nothing to share") {
		t.Errorf("error = %v, want nothing to share", err)
	}
}

func TestShareFolderCancelDuringZipLeavesNoObject(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "proj")
	writeFile(t, filepath.Join(root, "a.txt"), "aaa")
	writeFile(t, filepath.Join(root, "b.txt"), "bbb")
	writeFile(t, filepath.Join(root, "c.txt"), "ccc")

	fake := remote.NewFake()
	svc := &Service{Remote: fake, Policy: defaultPolicy(t)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := svc.Share(ctx, root, time.Hour, func(ev ProgressEvent) {
		if ev.Done == 1 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	objs, lerr := fake.List(context.Background(), "Share/")
	if lerr != nil {
		t.Fatal(lerr)
	}
	if len(objs) != 0 {
		t.Errorf("fake objects = %v, want none after cancel", objs)
	}
}

func TestShareFolderProgressEvents(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "proj")
	writeFile(t, filepath.Join(root, "a.txt"), "aaa")
	writeFile(t, filepath.Join(root, "b.txt"), "bbb")
	writeFile(t, filepath.Join(root, "sub", "c.txt"), "ccc")

	fake := remote.NewFake()
	svc := &Service{Remote: fake, Policy: defaultPolicy(t)}
	var events []ProgressEvent
	res, err := svc.Share(context.Background(), root, time.Hour, func(ev ProgressEvent) {
		events = append(events, ev)
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Files != 3 {
		t.Fatalf("Files = %d, want 3", res.Files)
	}
	if len(events) != res.Files {
		t.Fatalf("progress events = %d, want %d (%v)", len(events), res.Files, events)
	}
	last := events[len(events)-1]
	if last.Done != last.Total || last.Total != res.Files {
		t.Errorf("last event = %+v, want Done==Total==%d", last, res.Files)
	}
	for i, ev := range events {
		if ev.Done != i+1 {
			t.Errorf("event %d Done=%d, want %d", i, ev.Done, i+1)
		}
	}
}

func TestShareSingleFileProgressOnce(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "one.txt")
	writeFile(t, p, "one")
	fake := remote.NewFake()
	svc := &Service{Remote: fake, Policy: defaultPolicy(t)}
	var events []ProgressEvent
	_, err := svc.Share(context.Background(), p, time.Hour, func(ev ProgressEvent) {
		events = append(events, ev)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Done != 1 || events[0].Total != 1 {
		t.Errorf("events = %v, want exactly one Done=Total=1", events)
	}
}

type noPresignRemote struct{}

func (noPresignRemote) List(ctx context.Context, prefix string) ([]remote.Object, error) {
	return nil, nil
}

func (noPresignRemote) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	return nil, errors.New("not implemented")
}

func (noPresignRemote) Put(ctx context.Context, key string, body io.Reader, size int64) error {
	return nil
}

func keys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
