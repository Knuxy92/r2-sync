// Tests for Diff/Push/Pull against remote.Fake in temp dirs.
package syncengine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"r2-sync/internal/config"
	"r2-sync/internal/localtree"
	"r2-sync/internal/remote"
)

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir for %s: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
}

func makeRoot(t *testing.T, files map[string]string, prefix string) config.Root {
	t.Helper()
	dir := t.TempDir()
	writeFiles(t, dir, files)
	return config.Root{Name: "root", LocalPath: dir, RemotePrefix: prefix}
}

func scan(t *testing.T, root config.Root) []localtree.Entry {
	t.Helper()
	entries, err := localtree.Scan(root)
	if err != nil {
		t.Fatalf("scan %s: %v", root.LocalPath, err)
	}
	return entries
}

func planEntry(t *testing.T, plan Plan, rel string) PlanEntry {
	t.Helper()
	for _, e := range plan.Entries {
		if e.RelPath == rel {
			return e
		}
	}
	t.Fatalf("plan has no entry %q (entries: %+v)", rel, plan.Entries)
	return PlanEntry{}
}

func objectKeys(t *testing.T, fake *remote.Fake, prefix string) []string {
	t.Helper()
	objs, err := fake.List(context.Background(), prefix)
	if err != nil {
		t.Fatalf("list %q: %v", prefix, err)
	}
	keys := make([]string, 0, len(objs))
	for _, o := range objs {
		keys = append(keys, o.Key)
	}
	sort.Strings(keys)
	return keys
}

func getBytes(t *testing.T, fake *remote.Fake, key string) []byte {
	t.Helper()
	rc, err := fake.Get(context.Background(), key)
	if err != nil {
		t.Fatalf("get %q: %v", key, err)
	}
	defer rc.Close()
	data, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("read %q: %v", key, err)
	}
	return data
}

func readLocal(t *testing.T, root config.Root, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root.LocalPath, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("read local %s: %v", rel, err)
	}
	return string(data)
}

func TestDiffEmptyRemoteAllLocalOnly(t *testing.T) {
	ctx := context.Background()
	root := makeRoot(t, map[string]string{"a.txt": "alpha", "sub/b.txt": "beta"}, "Skills/")
	s := NewSyncer(remote.NewFake())

	plan, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff: %v", err)
	}
	if len(plan.Entries) != 2 {
		t.Fatalf("entries = %d, want 2: %+v", len(plan.Entries), plan.Entries)
	}
	for _, e := range plan.Entries {
		if e.Status != StatusLocalOnly {
			t.Errorf("%s status = %q, want %q", e.RelPath, e.Status, StatusLocalOnly)
		}
		if e.RemoteObjectMissing {
			t.Errorf("%s RemoteObjectMissing = true, want false for local-only", e.RelPath)
		}
	}
	if plan.Entries[0].RelPath != "a.txt" || plan.Entries[1].RelPath != "sub/b.txt" {
		t.Errorf("entries not sorted by RelPath: %+v", plan.Entries)
	}
}

func TestPushThenDiffSynced(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	// Prefix without trailing slash exercises normalization.
	root := makeRoot(t, map[string]string{"a.txt": "alpha", "sub/b.txt": "beta"}, "Skills")
	entries := scan(t, root)

	plan, err := s.Diff(ctx, root, entries)
	if err != nil {
		t.Fatalf("diff: %v", err)
	}
	res, err := s.Push(ctx, plan)
	if err != nil {
		t.Fatalf("push: %v", err)
	}
	if res.Uploaded != 2 {
		t.Errorf("Uploaded = %d, want 2", res.Uploaded)
	}
	if res.Downloaded != 0 {
		t.Errorf("Downloaded = %d, want 0 for Push", res.Downloaded)
	}

	plan2, err := s.Diff(ctx, root, entries)
	if err != nil {
		t.Fatalf("diff after push: %v", err)
	}
	for _, e := range plan2.Entries {
		if e.Status != StatusSynced {
			t.Errorf("%s status = %q, want %q", e.RelPath, e.Status, StatusSynced)
		}
		if e.RemoteObjectMissing {
			t.Errorf("%s RemoteObjectMissing = true after push", e.RelPath)
		}
	}

	keys := objectKeys(t, fake, "Skills/")
	want := map[string]bool{"Skills/manifest.json": true}
	for _, e := range entries {
		want["Skills/objects/"+e.SHA256] = true
	}
	if len(keys) != len(want) {
		t.Fatalf("remote keys = %v, want %v", keys, want)
	}
	manifestCount := 0
	for _, k := range keys {
		if !want[k] {
			t.Errorf("unexpected remote key %q", k)
		}
		if k == "Skills/manifest.json" {
			manifestCount++
		}
	}
	if manifestCount != 1 {
		t.Errorf("manifest objects = %d, want exactly 1", manifestCount)
	}
}

func TestRepushNoChangesZeroUploads(t *testing.T) {
	ctx := context.Background()
	s := NewSyncer(remote.NewFake())
	root := makeRoot(t, map[string]string{"a.txt": "alpha", "b.txt": "beta"}, "Skills/")

	plan, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("first push: %v", err)
	}

	plan2, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("second diff: %v", err)
	}
	res, err := s.Push(ctx, plan2)
	if err != nil {
		t.Fatalf("second push: %v", err)
	}
	if res.Uploaded != 0 {
		t.Errorf("Uploaded = %d, want 0 on unchanged re-push", res.Uploaded)
	}
}

func TestChangedFilePushUploadsOne(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	root := makeRoot(t, map[string]string{"a.txt": "alpha", "b.txt": "beta"}, "Skills/")
	before := scan(t, root)
	hashB := before[1].SHA256

	plan, err := s.Diff(ctx, root, before)
	if err != nil {
		t.Fatalf("diff: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push: %v", err)
	}

	writeFiles(t, root.LocalPath, map[string]string{"a.txt": "alpha-changed"})
	after := scan(t, root)
	plan2, err := s.Diff(ctx, root, after)
	if err != nil {
		t.Fatalf("diff after change: %v", err)
	}
	if e := planEntry(t, plan2, "a.txt"); e.Status != StatusDiffers {
		t.Fatalf("a.txt status = %q, want %q", e.Status, StatusDiffers)
	}
	if e := planEntry(t, plan2, "b.txt"); e.Status != StatusSynced {
		t.Fatalf("b.txt status = %q, want %q", e.Status, StatusSynced)
	}

	res, err := s.Push(ctx, plan2)
	if err != nil {
		t.Fatalf("push changed: %v", err)
	}
	if res.Uploaded != 1 {
		t.Errorf("Uploaded = %d, want 1", res.Uploaded)
	}

	keys := objectKeys(t, fake, "Skills/objects/")
	present := map[string]bool{}
	for _, k := range keys {
		present[k] = true
	}
	if !present["Skills/objects/"+hashB] {
		t.Errorf("unchanged b.txt object %s missing from %v", hashB, keys)
	}
	if !present["Skills/objects/"+after[0].SHA256] {
		t.Errorf("new a.txt object %s missing from %v", after[0].SHA256, keys)
	}
	// Old a.txt object stays (never delete), so 3 objects total.
	if len(keys) != 3 {
		t.Errorf("object count = %d, want 3 (old a, new a, b): %v", len(keys), keys)
	}
}

func TestPullRestoresAndPreservesLocalOnly(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	src := makeRoot(t, map[string]string{"a.txt": "alpha", "sub/b.txt": "beta-content"}, "Skills/")
	srcEntries := scan(t, src)
	plan, err := s.Diff(ctx, src, srcEntries)
	if err != nil {
		t.Fatalf("diff src: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push src: %v", err)
	}

	dstDir := t.TempDir()
	writeFiles(t, dstDir, map[string]string{"unrelated.txt": "keep me"})
	dst := config.Root{Name: "skills", LocalPath: dstDir, RemotePrefix: "Skills/"}
	plan2, err := s.Diff(ctx, dst, scan(t, dst))
	if err != nil {
		t.Fatalf("diff dst: %v", err)
	}
	if e := planEntry(t, plan2, "unrelated.txt"); e.Status != StatusLocalOnly {
		t.Fatalf("unrelated.txt status = %q, want %q", e.Status, StatusLocalOnly)
	}
	res, err := s.Pull(ctx, plan2)
	if err != nil {
		t.Fatalf("pull: %v", err)
	}
	if res.Downloaded != 2 || res.Written != 2 {
		t.Errorf("Result = %+v, want Downloaded=2 Written=2", res)
	}

	if got := readLocal(t, dst, "a.txt"); got != "alpha" {
		t.Errorf("a.txt = %q, want %q", got, "alpha")
	}
	if got := readLocal(t, dst, "sub/b.txt"); got != "beta-content" {
		t.Errorf("sub/b.txt = %q, want %q", got, "beta-content")
	}
	if got := readLocal(t, dst, "unrelated.txt"); got != "keep me" {
		t.Errorf("unrelated.txt = %q, want untouched %q", got, "keep me")
	}

	// Hashes in the restored dir must match the source scan for synced files.
	dstByPath := map[string]localtree.Entry{}
	for _, e := range scan(t, dst) {
		dstByPath[e.RelPath] = e
	}
	for _, want := range srcEntries {
		got, ok := dstByPath[want.RelPath]
		if !ok {
			t.Errorf("pulled file %s missing locally", want.RelPath)
			continue
		}
		if got != want {
			t.Errorf("%s entry = %+v, want %+v", want.RelPath, got, want)
		}
	}
}

func TestRemoteOnlyPreservedOnPush(t *testing.T) {
	ctx := context.Background()
	s := NewSyncer(remote.NewFake())
	root := makeRoot(t, map[string]string{"a.txt": "alpha", "b.txt": "beta"}, "Skills/")
	entries := scan(t, root)
	hashB := entries[1].SHA256

	plan, err := s.Diff(ctx, root, entries)
	if err != nil {
		t.Fatalf("diff: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push: %v", err)
	}

	if err := os.Remove(filepath.Join(root.LocalPath, "b.txt")); err != nil {
		t.Fatalf("remove b.txt: %v", err)
	}
	plan2, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff after delete: %v", err)
	}
	if e := planEntry(t, plan2, "b.txt"); e.Status != StatusRemoteOnly {
		t.Fatalf("b.txt status = %q, want %q", e.Status, StatusRemoteOnly)
	}
	if _, err := s.Push(ctx, plan2); err != nil {
		t.Fatalf("push after delete: %v", err)
	}

	m, err := s.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	foundB := false
	for _, f := range m.Files {
		if f.Path == "b.txt" {
			foundB = true
			if f.SHA256 != hashB {
				t.Errorf("manifest b.txt sha = %s, want %s", f.SHA256, hashB)
			}
		}
	}
	if !foundB {
		t.Errorf("manifest lost remote-only b.txt: %+v", m.Files)
	}

	plan3, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff after preserved push: %v", err)
	}
	if e := planEntry(t, plan3, "b.txt"); e.Status != StatusRemoteOnly {
		t.Errorf("b.txt status after push = %q, want %q", e.Status, StatusRemoteOnly)
	}
}

func TestCorruptManifestDiffErrors(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	root := makeRoot(t, map[string]string{"a.txt": "alpha"}, "Skills/")

	if err := fake.Put(ctx, "Skills/manifest.json", strings.NewReader("not json"), int64(len("not json"))); err != nil {
		t.Fatalf("put corrupt manifest: %v", err)
	}
	if _, err := s.LoadManifest(ctx, "Skills/"); err == nil {
		t.Errorf("LoadManifest with corrupt JSON: want error, got nil")
	}
	if _, err := s.Diff(ctx, root, scan(t, root)); err == nil {
		t.Errorf("Diff with corrupt manifest: want error, got nil")
	}
}

func TestMissingObjectPullAndPushError(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	root := makeRoot(t, map[string]string{"here.txt": "present"}, "Skills/")

	missingHash := strings.Repeat("a", 64)
	m := Manifest{Version: 1, Files: []ManifestEntry{{Path: "gone.txt", SHA256: missingHash, Size: 5}}}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal crafted manifest: %v", err)
	}
	if err := fake.Put(ctx, "Skills/manifest.json", bytes.NewReader(data), int64(len(data))); err != nil {
		t.Fatalf("put crafted manifest: %v", err)
	}
	manifestBefore := getBytes(t, fake, "Skills/manifest.json")

	plan, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff: %v", err)
	}
	if e := planEntry(t, plan, "gone.txt"); e.Status != StatusRemoteOnly || !e.RemoteObjectMissing {
		t.Fatalf("gone.txt entry = %+v, want remote-only with RemoteObjectMissing", e)
	}

	if _, err := s.Pull(ctx, plan); err == nil || !strings.Contains(err.Error(), "gone.txt") {
		t.Errorf("Pull error = %v, want error naming gone.txt", err)
	}
	if _, err := s.Push(ctx, plan); err == nil || !strings.Contains(err.Error(), "gone.txt") {
		t.Errorf("Push error = %v, want error naming gone.txt", err)
	}

	if after := getBytes(t, fake, "Skills/manifest.json"); !bytes.Equal(after, manifestBefore) {
		t.Errorf("Push overwrote manifest despite missing object:\nbefore %s\nafter  %s", manifestBefore, after)
	}
}

func TestPrefixIsolation(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)

	skills := makeRoot(t, map[string]string{"skill1/SKILL.md": "# skill"}, "Skills/")
	skillsEntries := scan(t, skills)
	plan, err := s.Diff(ctx, skills, skillsEntries)
	if err != nil {
		t.Fatalf("diff skills: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push skills: %v", err)
	}
	skillsManifestBefore, err := s.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("load skills manifest: %v", err)
	}

	cfgDir := t.TempDir()
	writeFiles(t, cfgDir, map[string]string{
		"AGENTS.md":      "# agents",
		"opencode.jsonc": "{}",
		"extra.txt":      "exclude me",
	})
	cfg := config.Root{
		Name:         "config",
		LocalPath:    cfgDir,
		RemotePrefix: "Config/",
		Include:      []string{"AGENTS.md", "opencode.jsonc"},
	}
	cfgEntries := scan(t, cfg)
	if len(cfgEntries) != 2 {
		t.Fatalf("config scan = %+v, want exactly 2 included files", cfgEntries)
	}
	plan2, err := s.Diff(ctx, cfg, cfgEntries)
	if err != nil {
		t.Fatalf("diff config: %v", err)
	}
	if _, err := s.Push(ctx, plan2); err != nil {
		t.Fatalf("push config: %v", err)
	}

	cfgManifest, err := s.LoadManifest(ctx, "Config/")
	if err != nil {
		t.Fatalf("load config manifest: %v", err)
	}
	gotPaths := make([]string, 0, len(cfgManifest.Files))
	for _, f := range cfgManifest.Files {
		gotPaths = append(gotPaths, f.Path)
	}
	wantPaths := []string{"AGENTS.md", "opencode.jsonc"}
	if !reflect.DeepEqual(gotPaths, wantPaths) {
		t.Errorf("config manifest paths = %v, want %v", gotPaths, wantPaths)
	}
	for _, k := range objectKeys(t, fake, "Config/") {
		if strings.Contains(k, "extra") {
			t.Errorf("extra.txt leaked into Config prefix: %s", k)
		}
	}

	skillsManifestAfter, err := s.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("reload skills manifest: %v", err)
	}
	if !reflect.DeepEqual(skillsManifestAfter.Files, skillsManifestBefore.Files) {
		t.Errorf("skills manifest changed by config push: before %+v after %+v", skillsManifestBefore.Files, skillsManifestAfter.Files)
	}
	plan3, err := s.Diff(ctx, skills, skillsEntries)
	if err != nil {
		t.Fatalf("diff skills after config push: %v", err)
	}
	for _, e := range plan3.Entries {
		if e.Status != StatusSynced {
			t.Errorf("skills %s status = %q after config push, want %q", e.RelPath, e.Status, StatusSynced)
		}
	}
}

func TestPullDiffersOverwritesLocal(t *testing.T) {
	ctx := context.Background()
	s := NewSyncer(remote.NewFake())
	src := makeRoot(t, map[string]string{"a.txt": "remote-v1"}, "Skills/")
	plan, err := s.Diff(ctx, src, scan(t, src))
	if err != nil {
		t.Fatalf("diff src: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push src: %v", err)
	}

	dst := config.Root{Name: "skills", LocalPath: t.TempDir(), RemotePrefix: "Skills/"}
	plan2, err := s.Diff(ctx, dst, scan(t, dst))
	if err != nil {
		t.Fatalf("diff dst: %v", err)
	}
	if _, err := s.Pull(ctx, plan2); err != nil {
		t.Fatalf("pull dst: %v", err)
	}

	writeFiles(t, dst.LocalPath, map[string]string{"a.txt": "local-edit"})
	plan3, err := s.Diff(ctx, dst, scan(t, dst))
	if err != nil {
		t.Fatalf("diff dst edited: %v", err)
	}
	if e := planEntry(t, plan3, "a.txt"); e.Status != StatusDiffers {
		t.Fatalf("a.txt status = %q, want %q", e.Status, StatusDiffers)
	}
	res, err := s.Pull(ctx, plan3)
	if err != nil {
		t.Fatalf("pull differs: %v", err)
	}
	if res.Downloaded != 1 || res.Written != 1 {
		t.Errorf("Result = %+v, want Downloaded=1 Written=1", res)
	}
	if got := readLocal(t, dst, "a.txt"); got != "remote-v1" {
		t.Errorf("a.txt after pull = %q, want remote version %q", got, "remote-v1")
	}
}

func TestPushChangedSinceScanErrors(t *testing.T) {
	ctx := context.Background()
	s := NewSyncer(remote.NewFake())
	root := makeRoot(t, map[string]string{"a.txt": "one"}, "Skills/")
	stale := scan(t, root)
	writeFiles(t, root.LocalPath, map[string]string{"a.txt": "changed-after-scan"})

	plan, err := s.Diff(ctx, root, stale)
	if err != nil {
		t.Fatalf("diff: %v", err)
	}
	if _, err := s.Push(ctx, plan); err == nil || !strings.Contains(err.Error(), "a.txt") {
		t.Errorf("Push error = %v, want error naming a.txt (changed since scan)", err)
	}
	m, err := s.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	if len(m.Files) != 0 {
		t.Errorf("manifest written despite changed-since-scan abort: %+v", m.Files)
	}
}

// failingRemote wraps a Fake and forces Put/Get failures (or corrupt Get
// bytes) for specific keys, without touching the remote package.
type failingRemote struct {
	*remote.Fake
	failPutKeys    map[string]bool
	failGetKeys    map[string]bool
	corruptGetKeys map[string]bool
}

func (r *failingRemote) Put(ctx context.Context, key string, body io.Reader, size int64) error {
	if r.failPutKeys[key] {
		return fmt.Errorf("test forced put failure for %q", key)
	}
	return r.Fake.Put(ctx, key, body, size)
}

func (r *failingRemote) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	if r.failGetKeys[key] {
		return nil, fmt.Errorf("test forced get failure for %q", key)
	}
	rc, err := r.Fake.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	if r.corruptGetKeys[key] {
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			return nil, err
		}
		return io.NopCloser(bytes.NewReader(append([]byte("corrupt-"), data...))), nil
	}
	return rc, nil
}

func hashByPath(entries []localtree.Entry) map[string]localtree.Entry {
	byPath := make(map[string]localtree.Entry, len(entries))
	for _, e := range entries {
		byPath[e.RelPath] = e
	}
	return byPath
}

func findManifestEntry(m *Manifest, rel string) (ManifestEntry, bool) {
	for _, f := range m.Files {
		if f.Path == rel {
			return f, true
		}
	}
	return ManifestEntry{}, false
}

func assertNoPullTemps(t *testing.T, dir string) {
	t.Helper()
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if strings.Contains(info.Name(), ".r2-sync-pull-") {
			t.Errorf("leftover pull temp file %q", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", dir, err)
	}
}

// eventsByPath indexes parallel-mode progress events by RelPath: event
// completion order across files is not guaranteed, only the cumulative
// Done/Failed counts are.
func eventsByPath(events []ProgressEvent) map[string]ProgressEvent {
	byPath := make(map[string]ProgressEvent, len(events))
	for _, ev := range events {
		byPath[ev.RelPath] = ev
	}
	return byPath
}

func assertEventDoneSet(t *testing.T, events []ProgressEvent, total int) {
	t.Helper()
	seen := make(map[int]bool, len(events))
	for _, ev := range events {
		if ev.Total != total {
			t.Errorf("event %s Total = %d, want %d", ev.RelPath, ev.Total, total)
		}
		if ev.Done < 1 || ev.Done > total {
			t.Errorf("event %s Done = %d, want within 1..%d", ev.RelPath, ev.Done, total)
		}
		if seen[ev.Done] {
			t.Errorf("duplicate Done=%d in events %+v", ev.Done, events)
		}
		seen[ev.Done] = true
		if ev.Failed < 0 || ev.Failed > ev.Done {
			t.Errorf("event %s Failed=%d inconsistent with Done=%d", ev.RelPath, ev.Failed, ev.Done)
		}
	}
}

func TestPushWithProgressSuccessAll(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	root := makeRoot(t, map[string]string{"a.txt": "alpha", "b.txt": "beta", "sub/c.txt": "gamma"}, "Skills/")
	entries := scan(t, root)

	plan, err := s.Diff(ctx, root, entries)
	if err != nil {
		t.Fatalf("diff: %v", err)
	}
	rec := &eventRecorder{}
	res, err := s.PushWithProgressSubset(ctx, plan, nil, rec.record)
	if err != nil {
		t.Fatalf("push with progress: %v", err)
	}
	events := rec.all()
	if res.Uploaded != 3 || res.Failed != 0 || len(res.FailedPaths) != 0 || res.Written != 1 {
		t.Errorf("Result = %+v, want Uploaded=3 Failed=0 Written=1", res)
	}
	if len(events) != 3 {
		t.Fatalf("events = %d, want 3 (one per actionable file): %+v", len(events), events)
	}
	assertEventDoneSet(t, events, 3)
	byRel := eventsByPath(events)
	for _, rel := range []string{"a.txt", "b.txt", "sub/c.txt"} {
		ev, ok := byRel[rel]
		if !ok {
			t.Errorf("no event for %q in %+v", rel, events)
			continue
		}
		if ev.Failed != 0 || ev.Err != nil {
			t.Errorf("event %s Failed/Err = %d/%v, want 0/nil", rel, ev.Failed, ev.Err)
		}
	}

	m, err := s.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	if len(m.Files) != 3 {
		t.Fatalf("manifest files = %+v, want 3 entries", m.Files)
	}
	byPath := hashByPath(entries)
	for _, f := range m.Files {
		want := byPath[f.Path]
		if f.SHA256 != want.SHA256 || f.Size != want.Size {
			t.Errorf("manifest %s = %s/%d, want %s/%d", f.Path, f.SHA256, f.Size, want.SHA256, want.Size)
		}
	}

	plan2, err := s.Diff(ctx, root, entries)
	if err != nil {
		t.Fatalf("diff after push: %v", err)
	}
	for _, e := range plan2.Entries {
		if e.Status != StatusSynced {
			t.Errorf("%s status = %q, want synced after full push", e.RelPath, e.Status)
		}
	}
}

func TestPushWithProgressContinueOnErrorManifestHonest(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	root := makeRoot(t, map[string]string{
		"diff.txt": "diff-v1",
		"keep.txt": "keep",
		"sync.txt": "sync",
	}, "Skills/")
	v1 := hashByPath(scan(t, root))
	oldDiff := v1["diff.txt"]

	plan, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v1: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push v1: %v", err)
	}

	writeFiles(t, root.LocalPath, map[string]string{
		"diff.txt": "diff-v2-longer",
		"bad.txt":  "bad-content",
		"good.txt": "good-content",
	})
	v2 := hashByPath(scan(t, root))

	wrapped := &failingRemote{Fake: fake, failPutKeys: map[string]bool{
		"Skills/objects/" + v2["bad.txt"].SHA256:  true,
		"Skills/objects/" + v2["diff.txt"].SHA256: true,
	}}
	ws := NewSyncer(wrapped)
	plan2, err := ws.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v2: %v", err)
	}
	if e := planEntry(t, plan2, "bad.txt"); e.Status != StatusLocalOnly {
		t.Fatalf("bad.txt status = %q, want local-only", e.Status)
	}
	if e := planEntry(t, plan2, "diff.txt"); e.Status != StatusDiffers {
		t.Fatalf("diff.txt status = %q, want differs", e.Status)
	}

	rec := &eventRecorder{}
	res, err := ws.PushWithProgressSubset(ctx, plan2, nil, rec.record)
	if err != nil {
		t.Fatalf("push with progress err = %v, want nil (continue-on-error completes every file)", err)
	}
	events := rec.all()
	if res.Uploaded != 1 || res.Written != 1 {
		t.Errorf("Result Uploaded/Written = %d/%d, want 1/1 (only good.txt)", res.Uploaded, res.Written)
	}
	if res.Failed != 2 || !reflect.DeepEqual(res.FailedPaths, []string{"bad.txt", "diff.txt"}) {
		t.Errorf("Failed/FailedPaths = %d/%v, want 2/[bad.txt diff.txt] in plan order", res.Failed, res.FailedPaths)
	}
	if len(events) != 3 {
		t.Fatalf("events = %+v, want exactly the 3 actionable files", events)
	}
	assertEventDoneSet(t, events, 3)
	byRel := eventsByPath(events)
	for rel, wantErr := range map[string]bool{"bad.txt": true, "diff.txt": true, "good.txt": false} {
		ev, ok := byRel[rel]
		if !ok {
			t.Errorf("no event for %q in %+v", rel, events)
			continue
		}
		if (ev.Err != nil) != wantErr {
			t.Errorf("event %s Err = %v, want hasErr=%v", rel, ev.Err, wantErr)
		}
	}
	for _, ev := range events {
		if ev.Done == 3 && ev.Failed != 2 {
			t.Errorf("final event = %+v, want Failed=2 cumulative", ev)
		}
	}

	m, err := ws.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	if _, ok := findManifestEntry(m, "bad.txt"); ok {
		t.Errorf("manifest contains failed local-only bad.txt: %+v", m.Files)
	}
	if got, ok := findManifestEntry(m, "diff.txt"); !ok || got.SHA256 != oldDiff.SHA256 || got.Size != oldDiff.Size {
		t.Errorf("manifest diff.txt = %+v (found=%v), want previous remote entry %s/%d", got, ok, oldDiff.SHA256, oldDiff.Size)
	}
	if got, ok := findManifestEntry(m, "good.txt"); !ok || got.SHA256 != v2["good.txt"].SHA256 {
		t.Errorf("manifest good.txt = %+v (found=%v), want uploaded hash %s", got, ok, v2["good.txt"].SHA256)
	}

	plan3, err := ws.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff after partial push: %v", err)
	}
	wantStatus := map[string]Status{
		"bad.txt":  StatusLocalOnly,
		"diff.txt": StatusDiffers,
		"good.txt": StatusSynced,
		"keep.txt": StatusSynced,
		"sync.txt": StatusSynced,
	}
	for rel, want := range wantStatus {
		if got := planEntry(t, plan3, rel).Status; got != want {
			t.Errorf("next diff %s status = %q, want %q", rel, got, want)
		}
	}
}

func TestPushWithProgressCancelKeepsOldManifest(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	root := makeRoot(t, map[string]string{"a.txt": "alpha", "b.txt": "beta"}, "Skills/")
	plan, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v1: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push v1: %v", err)
	}
	manifestBefore := getBytes(t, fake, "Skills/manifest.json")

	writeFiles(t, root.LocalPath, map[string]string{
		"a.txt": "alpha-v2",
		"c.txt": "gamma",
		"d.txt": "delta",
	})
	plan2, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v2: %v", err)
	}

	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	rec := &eventRecorder{}
	res, err := s.PushWithProgressSubset(cctx, plan2, nil, func(ev ProgressEvent) {
		rec.record(ev)
		if rec.count() == 1 {
			cancel()
		}
	})
	events := rec.all()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if res.Uploaded < 1 || res.Uploaded > 3 {
		t.Errorf("Uploaded = %d, want 1..3 (files that finished before cancel)", res.Uploaded)
	}
	if res.Failed != 0 || len(events) != res.Uploaded {
		t.Errorf("Result/events after cancel = %+v / %+v, want Failed=0 and one event per finished file", res, events)
	}
	if after := getBytes(t, fake, "Skills/manifest.json"); !bytes.Equal(after, manifestBefore) {
		t.Errorf("manifest overwritten despite cancel:\nbefore %s\nafter  %s", manifestBefore, after)
	}
}

func TestPullWithProgressContinueOnError(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	src := makeRoot(t, map[string]string{"a.txt": "alpha", "b.txt": "beta", "c.txt": "gamma"}, "Skills/")
	srcByPath := hashByPath(scan(t, src))
	plan, err := s.Diff(ctx, src, scan(t, src))
	if err != nil {
		t.Fatalf("diff src: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push src: %v", err)
	}

	wrapped := &failingRemote{Fake: fake, failGetKeys: map[string]bool{
		"Skills/objects/" + srcByPath["b.txt"].SHA256: true,
	}}
	ws := NewSyncer(wrapped)
	dst := config.Root{Name: "skills", LocalPath: t.TempDir(), RemotePrefix: "Skills/"}
	plan2, err := ws.Diff(ctx, dst, scan(t, dst))
	if err != nil {
		t.Fatalf("diff dst: %v", err)
	}

	rec := &eventRecorder{}
	res, err := ws.PullWithProgress(ctx, plan2, rec.record)
	if err != nil {
		t.Fatalf("pull with progress err = %v, want nil (continue-on-error)", err)
	}
	events := rec.all()
	if res.Downloaded != 2 || res.Written != 2 || res.Failed != 1 || !reflect.DeepEqual(res.FailedPaths, []string{"b.txt"}) {
		t.Errorf("Result = %+v, want Downloaded=2 Written=2 Failed=1 FailedPaths=[b.txt]", res)
	}
	if len(events) != 3 {
		t.Fatalf("events = %+v, want 3 actionable events", events)
	}
	assertEventDoneSet(t, events, 3)
	byRel := eventsByPath(events)
	for rel, wantErr := range map[string]bool{"a.txt": false, "b.txt": true, "c.txt": false} {
		ev, ok := byRel[rel]
		if !ok {
			t.Errorf("no event for %q in %+v", rel, events)
			continue
		}
		if (ev.Err != nil) != wantErr {
			t.Errorf("event %s Err = %v, want hasErr=%v", rel, ev.Err, wantErr)
		}
	}
	for _, ev := range events {
		if ev.Done == 3 && ev.Failed != 1 {
			t.Errorf("final event = %+v, want Failed=1 cumulative", ev)
		}
	}

	if got := readLocal(t, dst, "a.txt"); got != "alpha" {
		t.Errorf("a.txt = %q, want alpha", got)
	}
	if got := readLocal(t, dst, "c.txt"); got != "gamma" {
		t.Errorf("c.txt = %q, want gamma", got)
	}
	if _, err := os.Stat(filepath.Join(dst.LocalPath, "b.txt")); !os.IsNotExist(err) {
		t.Errorf("failed b.txt exists on disk (stat err = %v), want absent", err)
	}
	assertNoPullTemps(t, dst.LocalPath)
}

func TestPullWithProgressHashMismatchKeepsLocalAndNoTemp(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	src := makeRoot(t, map[string]string{"a.txt": "aaa", "b.txt": "bbb", "c.txt": "ccc"}, "Skills/")
	srcByPath := hashByPath(scan(t, src))
	plan, err := s.Diff(ctx, src, scan(t, src))
	if err != nil {
		t.Fatalf("diff src: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push src: %v", err)
	}

	dstDir := t.TempDir()
	writeFiles(t, dstDir, map[string]string{"b.txt": "b-local-old"})
	dst := config.Root{Name: "skills", LocalPath: dstDir, RemotePrefix: "Skills/"}

	wrapped := &failingRemote{Fake: fake, corruptGetKeys: map[string]bool{
		"Skills/objects/" + srcByPath["b.txt"].SHA256: true,
	}}
	ws := NewSyncer(wrapped)
	plan2, err := ws.Diff(ctx, dst, scan(t, dst))
	if err != nil {
		t.Fatalf("diff dst: %v", err)
	}
	if e := planEntry(t, plan2, "b.txt"); e.Status != StatusDiffers {
		t.Fatalf("b.txt status = %q, want differs", e.Status)
	}

	rec := &eventRecorder{}
	res, err := ws.PullWithProgress(ctx, plan2, rec.record)
	if err != nil {
		t.Fatalf("pull with progress err = %v, want nil (continue-on-error)", err)
	}
	events := rec.all()
	if res.Downloaded != 2 || res.Failed != 1 || !reflect.DeepEqual(res.FailedPaths, []string{"b.txt"}) {
		t.Errorf("Result = %+v, want Downloaded=2 Failed=1 FailedPaths=[b.txt]", res)
	}
	if len(events) != 3 {
		t.Fatalf("events = %+v, want 3 events", events)
	}
	assertEventDoneSet(t, events, 3)
	bev, ok := eventsByPath(events)["b.txt"]
	if !ok || bev.Err == nil || !strings.Contains(bev.Err.Error(), "hash mismatch") {
		t.Fatalf("b.txt event = %+v (found=%v), want hash-mismatch error event", bev, ok)
	}
	if got := readLocal(t, dst, "a.txt"); got != "aaa" {
		t.Errorf("a.txt = %q, want aaa", got)
	}
	if got := readLocal(t, dst, "c.txt"); got != "ccc" {
		t.Errorf("c.txt = %q, want ccc", got)
	}
	if got := readLocal(t, dst, "b.txt"); got != "b-local-old" {
		t.Errorf("b.txt = %q, want untouched local-old after hash mismatch", got)
	}
	assertNoPullTemps(t, dst.LocalPath)
}

func TestWithProgressNilCallback(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	root := makeRoot(t, map[string]string{"x.txt": "x-content", "y.txt": "y-content"}, "Skills/")
	plan, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff: %v", err)
	}
	res, err := s.PushWithProgressSubset(ctx, plan, nil, nil)
	if err != nil {
		t.Fatalf("push with nil callback: %v", err)
	}
	if res.Uploaded != 2 || res.Failed != 0 {
		t.Errorf("push Result = %+v, want Uploaded=2 Failed=0", res)
	}

	dst := config.Root{Name: "skills", LocalPath: t.TempDir(), RemotePrefix: "Skills/"}
	plan2, err := s.Diff(ctx, dst, scan(t, dst))
	if err != nil {
		t.Fatalf("diff dst: %v", err)
	}
	res, err = s.PullWithProgress(ctx, plan2, nil)
	if err != nil {
		t.Fatalf("pull with nil callback: %v", err)
	}
	if res.Downloaded != 2 || res.Written != 2 || res.Failed != 0 {
		t.Errorf("pull Result = %+v, want Downloaded=2 Written=2 Failed=0", res)
	}
	if got := readLocal(t, dst, "x.txt"); got != "x-content" {
		t.Errorf("x.txt = %q, want x-content", got)
	}
}

func TestLegacyPushStillAbortsOnFirstError(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	root := makeRoot(t, map[string]string{"a.txt": "alpha", "b.txt": "beta"}, "Skills/")
	byPath := hashByPath(scan(t, root))
	wrapped := &failingRemote{Fake: fake, failPutKeys: map[string]bool{
		"Skills/objects/" + byPath["a.txt"].SHA256: true,
	}}
	s := NewSyncer(wrapped)

	plan, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff: %v", err)
	}
	res, err := s.Push(ctx, plan)
	if err == nil || !strings.Contains(err.Error(), "a.txt") {
		t.Fatalf("legacy Push err = %v, want abort error naming a.txt", err)
	}
	if res.Uploaded != 0 || res.Failed != 0 || len(res.FailedPaths) != 0 {
		t.Errorf("legacy Push Result = %+v, want Uploaded=0 and untouched Failed fields", res)
	}
	if keys := objectKeys(t, fake, "Skills/objects/"); len(keys) != 0 {
		t.Errorf("objects after aborted push = %v, want none (b.txt must not be attempted)", keys)
	}
	m, err := s.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	if len(m.Files) != 0 {
		t.Errorf("manifest written despite abort: %+v", m.Files)
	}
}

func TestPullToPullLocalPathSeparateDir(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	src := makeRoot(t, map[string]string{"a.txt": "alpha", "sub/b.txt": "beta-content"}, "Projects/")
	srcEntries := scan(t, src)
	plan, err := s.Diff(ctx, src, srcEntries)
	if err != nil {
		t.Fatalf("diff src: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push src: %v", err)
	}

	pullDir := t.TempDir()
	dstLocal := t.TempDir()
	dst := config.Root{Name: "Projects", LocalPath: dstLocal, RemotePrefix: "Projects/", PullLocalPath: pullDir}
	plan2, err := s.Diff(ctx, dst, scan(t, dst))
	if err != nil {
		t.Fatalf("diff dst: %v", err)
	}
	res, err := s.Pull(ctx, plan2)
	if err != nil {
		t.Fatalf("pull: %v", err)
	}
	if res.Downloaded != 2 || res.Written != 2 {
		t.Errorf("Result = %+v, want Downloaded=2 Written=2", res)
	}

	pulledByPath := map[string]localtree.Entry{}
	for _, e := range scan(t, config.Root{LocalPath: pullDir}) {
		pulledByPath[e.RelPath] = e
	}
	for _, want := range srcEntries {
		got, ok := pulledByPath[want.RelPath]
		if !ok {
			t.Errorf("pulled file %s missing in PullLocalPath", want.RelPath)
			continue
		}
		if got.SHA256 != want.SHA256 || got.Size != want.Size {
			t.Errorf("%s in PullLocalPath = %s/%d, want %s/%d", want.RelPath, got.SHA256, got.Size, want.SHA256, want.Size)
		}
	}
	if got, err := os.ReadFile(filepath.Join(pullDir, "a.txt")); err != nil || string(got) != "alpha" {
		t.Errorf("pullDir/a.txt = %q, %v; want alpha", string(got), err)
	}
	for _, rel := range []string{"a.txt", filepath.Join("sub", "b.txt")} {
		if _, err := os.Stat(filepath.Join(dstLocal, rel)); !os.IsNotExist(err) {
			t.Errorf("file %s unexpectedly present in LocalPath (err=%v)", rel, err)
		}
	}
}

func TestPushWithProgressSubsetAllStatuses(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	root := makeRoot(t, map[string]string{
		"a.txt": "a-v1",
		"d.txt": "d-v1",
		"e.txt": "e-v1",
	}, "Skills/")
	v1 := hashByPath(scan(t, root))

	plan, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v1: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push v1: %v", err)
	}

	writeFiles(t, root.LocalPath, map[string]string{
		"b.txt": "b-new",
		"c.txt": "c-new",
		"d.txt": "d-v2-longer",
	})
	if err := os.Remove(filepath.Join(root.LocalPath, "e.txt")); err != nil {
		t.Fatalf("remove e.txt: %v", err)
	}
	v2 := hashByPath(scan(t, root))

	plan2, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v2: %v", err)
	}
	wantBefore := map[string]Status{
		"a.txt": StatusSynced,
		"b.txt": StatusLocalOnly,
		"c.txt": StatusLocalOnly,
		"d.txt": StatusDiffers,
		"e.txt": StatusRemoteOnly,
	}
	for rel, want := range wantBefore {
		if got := planEntry(t, plan2, rel).Status; got != want {
			t.Fatalf("before subset push %s status = %q, want %q", rel, got, want)
		}
	}

	var events []ProgressEvent
	res, err := s.PushWithProgressSubset(ctx, plan2, map[string]bool{"b.txt": true}, func(ev ProgressEvent) {
		events = append(events, ev)
	})
	if err != nil {
		t.Fatalf("subset push: %v", err)
	}
	if res.Uploaded != 1 || res.Failed != 0 || res.Written != 1 {
		t.Errorf("Result = %+v, want Uploaded=1 Failed=0 Written=1 (only b.txt)", res)
	}
	if len(events) != 1 || events[0].RelPath != "b.txt" || events[0].Done != 1 || events[0].Total != 1 || events[0].Failed != 0 || events[0].Err != nil {
		t.Errorf("events = %+v, want exactly one b.txt event 1/1", events)
	}

	m, err := s.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	if len(m.Files) != 4 {
		t.Fatalf("manifest files = %+v, want 4 entries (a, b, d, e; no c)", m.Files)
	}
	if _, ok := findManifestEntry(m, "c.txt"); ok {
		t.Errorf("manifest contains unselected local-only c.txt: %+v", m.Files)
	}
	wantManifest := map[string]localtree.Entry{
		"a.txt": v1["a.txt"],
		"b.txt": v2["b.txt"],
		"d.txt": v1["d.txt"],
		"e.txt": v1["e.txt"],
	}
	for rel, want := range wantManifest {
		got, ok := findManifestEntry(m, rel)
		if !ok || got.SHA256 != want.SHA256 || got.Size != want.Size {
			t.Errorf("manifest %s = %+v (found=%v), want %s/%d", rel, got, ok, want.SHA256, want.Size)
		}
	}

	plan3, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff after subset push: %v", err)
	}
	wantAfter := map[string]Status{
		"a.txt": StatusSynced,
		"b.txt": StatusSynced,
		"c.txt": StatusLocalOnly,
		"d.txt": StatusDiffers,
		"e.txt": StatusRemoteOnly,
	}
	for rel, want := range wantAfter {
		if got := planEntry(t, plan3, rel).Status; got != want {
			t.Errorf("after subset push %s status = %q, want %q", rel, got, want)
		}
	}
}

func TestPushWithProgressSubsetDiffersFailureKeepsRemoteHash(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	root := makeRoot(t, map[string]string{
		"diff.txt": "diff-v1",
		"sync.txt": "sync",
	}, "Skills/")
	v1 := hashByPath(scan(t, root))

	plan, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v1: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push v1: %v", err)
	}

	writeFiles(t, root.LocalPath, map[string]string{
		"diff.txt": "diff-v2-longer",
		"good.txt": "good-content",
	})
	v2 := hashByPath(scan(t, root))

	wrapped := &failingRemote{Fake: fake, failPutKeys: map[string]bool{
		"Skills/objects/" + v2["diff.txt"].SHA256: true,
	}}
	ws := NewSyncer(wrapped)
	plan2, err := ws.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v2: %v", err)
	}
	if e := planEntry(t, plan2, "diff.txt"); e.Status != StatusDiffers {
		t.Fatalf("diff.txt status = %q, want differs", e.Status)
	}
	if e := planEntry(t, plan2, "good.txt"); e.Status != StatusLocalOnly {
		t.Fatalf("good.txt status = %q, want local-only", e.Status)
	}

	rec := &eventRecorder{}
	res, err := ws.PushWithProgressSubset(ctx, plan2, map[string]bool{"diff.txt": true, "good.txt": true}, rec.record)
	if err != nil {
		t.Fatalf("subset push err = %v, want nil (continue-on-error)", err)
	}
	events := rec.all()
	if res.Uploaded != 1 || res.Written != 1 {
		t.Errorf("Result Uploaded/Written = %d/%d, want 1/1 (only good.txt)", res.Uploaded, res.Written)
	}
	if res.Failed != 1 || !reflect.DeepEqual(res.FailedPaths, []string{"diff.txt"}) {
		t.Errorf("Failed/FailedPaths = %d/%v, want 1/[diff.txt]", res.Failed, res.FailedPaths)
	}
	if len(events) != 2 {
		t.Fatalf("events = %+v, want exactly the 2 selected actionable files", events)
	}
	assertEventDoneSet(t, events, 2)
	byRel := eventsByPath(events)
	if ev, ok := byRel["diff.txt"]; !ok || ev.Err == nil {
		t.Errorf("diff.txt event = %+v (found=%v), want Err non-nil", ev, ok)
	}
	if ev, ok := byRel["good.txt"]; !ok || ev.Err != nil {
		t.Errorf("good.txt event = %+v (found=%v), want Err nil", ev, ok)
	}
	for _, ev := range events {
		if ev.Done == 2 && ev.Failed != 1 {
			t.Errorf("final event = %+v, want Failed=1 cumulative", ev)
		}
	}

	m, err := ws.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	if got, ok := findManifestEntry(m, "diff.txt"); !ok || got.SHA256 != v1["diff.txt"].SHA256 || got.Size != v1["diff.txt"].Size {
		t.Errorf("manifest diff.txt = %+v (found=%v), want previous remote entry %s/%d", got, ok, v1["diff.txt"].SHA256, v1["diff.txt"].Size)
	}
	if got, ok := findManifestEntry(m, "good.txt"); !ok || got.SHA256 != v2["good.txt"].SHA256 || got.Size != v2["good.txt"].Size {
		t.Errorf("manifest good.txt = %+v (found=%v), want uploaded entry %s/%d", got, ok, v2["good.txt"].SHA256, v2["good.txt"].Size)
	}
	if got, ok := findManifestEntry(m, "sync.txt"); !ok || got.SHA256 != v1["sync.txt"].SHA256 {
		t.Errorf("manifest sync.txt = %+v (found=%v), want preserved entry %s", got, ok, v1["sync.txt"].SHA256)
	}

	plan3, err := ws.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff after subset push: %v", err)
	}
	wantStatus := map[string]Status{
		"diff.txt": StatusDiffers,
		"good.txt": StatusSynced,
		"sync.txt": StatusSynced,
	}
	for rel, want := range wantStatus {
		if got := planEntry(t, plan3, rel).Status; got != want {
			t.Errorf("next diff %s status = %q, want %q", rel, got, want)
		}
	}
}

func TestPushWithProgressSubsetCancelKeepsOldManifest(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	root := makeRoot(t, map[string]string{"a.txt": "alpha", "b.txt": "beta"}, "Skills/")
	plan, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v1: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push v1: %v", err)
	}
	manifestBefore := getBytes(t, fake, "Skills/manifest.json")

	writeFiles(t, root.LocalPath, map[string]string{
		"a.txt": "alpha-v2",
		"c.txt": "gamma",
		"d.txt": "delta",
	})
	plan2, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v2: %v", err)
	}

	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	rec := &eventRecorder{}
	res, err := s.PushWithProgressSubset(cctx, plan2, map[string]bool{"a.txt": true, "c.txt": true}, func(ev ProgressEvent) {
		rec.record(ev)
		if rec.count() == 1 {
			cancel()
		}
	})
	events := rec.all()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if res.Uploaded < 1 || res.Uploaded > 2 {
		t.Errorf("Uploaded = %d, want 1..2 (files that finished before cancel)", res.Uploaded)
	}
	if res.Failed != 0 || len(events) != res.Uploaded {
		t.Errorf("Result/events after cancel = %+v / %+v, want Failed=0 and one event per finished file", res, events)
	}
	for _, ev := range events {
		if ev.Total != 2 {
			t.Errorf("event = %+v, want Total=2", ev)
		}
	}
	if after := getBytes(t, fake, "Skills/manifest.json"); !bytes.Equal(after, manifestBefore) {
		t.Errorf("manifest overwritten despite cancel:\nbefore %s\nafter  %s", manifestBefore, after)
	}
}

// hashFailRemote fails Put for specific keys; its own map is mutex-guarded
// so parallel workers may call it concurrently.
type hashFailRemote struct {
	mu       sync.Mutex
	fake     *remote.Fake
	failKeys map[string]bool
}

var _ remote.Remote = (*hashFailRemote)(nil)

func (r *hashFailRemote) List(ctx context.Context, prefix string) ([]remote.Object, error) {
	return r.fake.List(ctx, prefix)
}

func (r *hashFailRemote) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	return r.fake.Get(ctx, key)
}

func (r *hashFailRemote) Put(ctx context.Context, key string, body io.Reader, size int64) error {
	r.mu.Lock()
	fail := r.failKeys[key]
	r.mu.Unlock()
	if fail {
		return fmt.Errorf("test forced put failure for %q", key)
	}
	return r.fake.Put(ctx, key, body, size)
}

func manyFiles(n int, contentFmt string) map[string]string {
	files := make(map[string]string, n)
	for i := 0; i < n; i++ {
		files[fmt.Sprintf("file-%02d.txt", i)] = fmt.Sprintf(contentFmt, i)
	}
	return files
}

type eventRecorder struct {
	mu     sync.Mutex
	events []ProgressEvent
}

func (r *eventRecorder) record(ev ProgressEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, ev)
}

func (r *eventRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.events)
}

func (r *eventRecorder) all() []ProgressEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]ProgressEvent(nil), r.events...)
}

func TestPushWithProgressParallelManyFilesSynced(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	root := makeRoot(t, manyFiles(40, "content-%02d"), "Skills/")
	entries := scan(t, root)
	plan, err := s.Diff(ctx, root, entries)
	if err != nil {
		t.Fatalf("diff: %v", err)
	}
	rec := &eventRecorder{}
	res, err := s.PushWithProgressSubset(ctx, plan, nil, rec.record)
	if err != nil {
		t.Fatalf("parallel push: %v", err)
	}
	if res.Uploaded != 40 || res.Failed != 0 || len(res.FailedPaths) != 0 || res.Written != 1 {
		t.Errorf("Result = %+v, want Uploaded=40 Failed=0 Written=1", res)
	}
	events := rec.all()
	if len(events) != 40 {
		t.Fatalf("events = %d, want 40", len(events))
	}
	assertEventDoneSet(t, events, 40)
	for _, ev := range events {
		if ev.Err != nil || ev.Failed != 0 {
			t.Errorf("event %+v, want success", ev)
		}
	}

	m, err := s.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	if len(m.Files) != 40 {
		t.Fatalf("manifest files = %d, want 40", len(m.Files))
	}
	byPath := hashByPath(entries)
	for _, f := range m.Files {
		want := byPath[f.Path]
		if f.SHA256 != want.SHA256 || f.Size != want.Size {
			t.Errorf("manifest %s = %s/%d, want %s/%d", f.Path, f.SHA256, f.Size, want.SHA256, want.Size)
		}
	}
	plan2, err := s.Diff(ctx, root, entries)
	if err != nil {
		t.Fatalf("diff after push: %v", err)
	}
	for _, e := range plan2.Entries {
		if e.Status != StatusSynced || e.RemoteObjectMissing {
			t.Errorf("%s status=%q missing=%v, want synced present", e.RelPath, e.Status, e.RemoteObjectMissing)
		}
	}
}

func TestPushWithProgressParallelPartialFailuresHonestManifest(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	root := makeRoot(t, map[string]string{"diff.txt": "diff-v1", "keep.txt": "keep"}, "Skills/")
	v1 := hashByPath(scan(t, root))
	plan, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v1: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push v1: %v", err)
	}

	writeFiles(t, root.LocalPath, manyFiles(17, "new-%02d"))
	writeFiles(t, root.LocalPath, map[string]string{"diff.txt": "diff-v2-longer"})
	v2 := hashByPath(scan(t, root))

	failKeys := map[string]bool{
		"Skills/objects/" + v2["file-03.txt"].SHA256: true,
		"Skills/objects/" + v2["file-04.txt"].SHA256: true,
		"Skills/objects/" + v2["diff.txt"].SHA256:    true,
	}
	ws := NewSyncer(&hashFailRemote{fake: fake, failKeys: failKeys})
	plan2, err := ws.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v2: %v", err)
	}

	rec := &eventRecorder{}
	res, err := ws.PushWithProgressSubset(ctx, plan2, nil, rec.record)
	if err != nil {
		t.Fatalf("push err = %v, want nil (continue-on-error)", err)
	}
	wantFailed := []string{"diff.txt", "file-03.txt", "file-04.txt"}
	if res.Uploaded != 15 || res.Written != 1 || res.Failed != 3 || !reflect.DeepEqual(res.FailedPaths, wantFailed) {
		t.Errorf("Result = %+v, want Uploaded=15 Written=1 Failed=3 FailedPaths=%v", res, wantFailed)
	}
	events := rec.all()
	if len(events) != 18 {
		t.Fatalf("events = %d, want 18 actionable", len(events))
	}
	assertEventDoneSet(t, events, 18)
	byRel := eventsByPath(events)
	for _, rel := range wantFailed {
		if ev, ok := byRel[rel]; !ok || ev.Err == nil {
			t.Errorf("event %s = %+v (found=%v), want Err non-nil", rel, ev, ok)
		}
	}
	for _, ev := range events {
		if ev.Done == 18 && ev.Failed != 3 {
			t.Errorf("final event = %+v, want Failed=3 cumulative", ev)
		}
	}

	m, err := ws.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	if len(m.Files) != 17 {
		t.Fatalf("manifest files = %d, want 17 (keep + old diff + 15 good): %+v", len(m.Files), m.Files)
	}
	for _, rel := range []string{"file-03.txt", "file-04.txt"} {
		if _, ok := findManifestEntry(m, rel); ok {
			t.Errorf("manifest contains failed local-only %s", rel)
		}
	}
	if got, ok := findManifestEntry(m, "diff.txt"); !ok || got.SHA256 != v1["diff.txt"].SHA256 || got.Size != v1["diff.txt"].Size {
		t.Errorf("manifest diff.txt = %+v (found=%v), want previous remote %s/%d", got, ok, v1["diff.txt"].SHA256, v1["diff.txt"].Size)
	}
	if got, ok := findManifestEntry(m, "file-05.txt"); !ok || got.SHA256 != v2["file-05.txt"].SHA256 {
		t.Errorf("manifest file-05.txt = %+v (found=%v), want uploaded hash", got, ok)
	}

	plan3, err := ws.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff after partial push: %v", err)
	}
	for rel, want := range map[string]Status{
		"diff.txt":    StatusDiffers,
		"file-03.txt": StatusLocalOnly,
		"file-04.txt": StatusLocalOnly,
		"file-05.txt": StatusSynced,
		"keep.txt":    StatusSynced,
	} {
		if got := planEntry(t, plan3, rel).Status; got != want {
			t.Errorf("next diff %s = %q, want %q", rel, got, want)
		}
	}
}

func TestPullWithProgressParallelManyFiles(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	src := makeRoot(t, manyFiles(30, "pull-%02d"), "Skills/")
	plan, err := s.Diff(ctx, src, scan(t, src))
	if err != nil {
		t.Fatalf("diff src: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push src: %v", err)
	}

	dst := config.Root{Name: "skills", LocalPath: t.TempDir(), RemotePrefix: "Skills/"}
	plan2, err := s.Diff(ctx, dst, scan(t, dst))
	if err != nil {
		t.Fatalf("diff dst: %v", err)
	}
	rec := &eventRecorder{}
	res, err := s.PullWithProgress(ctx, plan2, rec.record)
	if err != nil {
		t.Fatalf("parallel pull: %v", err)
	}
	if res.Downloaded != 30 || res.Written != 30 || res.Failed != 0 || len(res.FailedPaths) != 0 {
		t.Errorf("Result = %+v, want Downloaded=30 Written=30 Failed=0", res)
	}
	events := rec.all()
	if len(events) != 30 {
		t.Fatalf("events = %d, want 30", len(events))
	}
	assertEventDoneSet(t, events, 30)
	for i := 0; i < 30; i++ {
		rel := fmt.Sprintf("file-%02d.txt", i)
		if got := readLocal(t, dst, rel); got != fmt.Sprintf("pull-%02d", i) {
			t.Errorf("%s = %q, want %q", rel, got, fmt.Sprintf("pull-%02d", i))
		}
	}
	assertNoPullTemps(t, dst.LocalPath)
	// Hashes on disk must match the source scan exactly.
	dstByPath := hashByPath(scan(t, dst))
	for rel, want := range hashByPath(scan(t, src)) {
		if got := dstByPath[rel]; got != want {
			t.Errorf("%s pulled entry = %+v, want %+v", rel, got, want)
		}
	}
}

func TestPushWithProgressParallelCancelReturnsNoManifest(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	root := makeRoot(t, map[string]string{"a.txt": "alpha-v1"}, "Skills/")
	plan, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v1: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push v1: %v", err)
	}
	manifestBefore := getBytes(t, fake, "Skills/manifest.json")

	writeFiles(t, root.LocalPath, manyFiles(20, "cancel-%02d"))
	writeFiles(t, root.LocalPath, map[string]string{"a.txt": "alpha-v2-longer"})
	plan2, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v2: %v", err)
	}

	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var once sync.Once
	rec := &eventRecorder{}
	done := make(chan struct{})
	var res Result
	var perr error
	go func() {
		defer close(done)
		res, perr = s.PushWithProgressSubset(cctx, plan2, nil, func(ev ProgressEvent) {
			rec.record(ev)
			once.Do(cancel)
		})
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("PushWithProgress did not return within 10s after cancel (goroutine leak or hang)")
	}
	if !errors.Is(perr, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", perr)
	}
	if res.Written != 0 {
		t.Errorf("Written = %d, want 0 (no manifest on cancel)", res.Written)
	}
	if len(rec.all()) < 1 {
		t.Errorf("events = %+v, want at least the cancelling event", rec.all())
	}
	if after := getBytes(t, fake, "Skills/manifest.json"); !bytes.Equal(after, manifestBefore) {
		t.Errorf("manifest overwritten despite cancel")
	}
}

func TestPullWithProgressParallelCancelReturns(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	src := makeRoot(t, manyFiles(20, "pull-cancel-%02d"), "Skills/")
	plan, err := s.Diff(ctx, src, scan(t, src))
	if err != nil {
		t.Fatalf("diff src: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push src: %v", err)
	}
	dst := config.Root{Name: "skills", LocalPath: t.TempDir(), RemotePrefix: "Skills/"}
	plan2, err := s.Diff(ctx, dst, scan(t, dst))
	if err != nil {
		t.Fatalf("diff dst: %v", err)
	}

	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var once sync.Once
	done := make(chan struct{})
	var perr error
	go func() {
		defer close(done)
		_, perr = s.PullWithProgress(cctx, plan2, func(ev ProgressEvent) {
			once.Do(cancel)
		})
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("PullWithProgress did not return within 10s after cancel (goroutine leak or hang)")
	}
	if !errors.Is(perr, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", perr)
	}
}

func putManifestDirect(t *testing.T, fake *remote.Fake, prefix string, m Manifest) {
	t.Helper()
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	if err := fake.Put(context.Background(), ManifestKey(prefix), bytes.NewReader(data), int64(len(data))); err != nil {
		t.Fatalf("put manifest: %v", err)
	}
}

func TestLoadManifestValidationRejectsBadEntries(t *testing.T) {
	ctx := context.Background()
	validSHA := strings.Repeat("a", 64)
	entry := func(path, sha string, size int64) ManifestEntry {
		return ManifestEntry{Path: path, SHA256: sha, Size: size}
	}
	cases := []struct {
		name string
		m    Manifest
	}{
		{"version 2", Manifest{Version: 2, Files: []ManifestEntry{entry("a.txt", validSHA, 1)}}},
		{"version 0", Manifest{Version: 0, Files: []ManifestEntry{entry("a.txt", validSHA, 1)}}},
		{"empty path", Manifest{Version: 1, Files: []ManifestEntry{entry("", validSHA, 1)}}},
		{"absolute slash", Manifest{Version: 1, Files: []ManifestEntry{entry("/etc/passwd", validSHA, 1)}}},
		{"volume", Manifest{Version: 1, Files: []ManifestEntry{entry("C:/evil.txt", validSHA, 1)}}},
		{"backslash", Manifest{Version: 1, Files: []ManifestEntry{entry("sub\\evil.txt", validSHA, 1)}}},
		{"dotdot leading", Manifest{Version: 1, Files: []ManifestEntry{entry("../evil.txt", validSHA, 1)}}},
		{"dotdot middle", Manifest{Version: 1, Files: []ManifestEntry{entry("a/../b.txt", validSHA, 1)}}},
		{"dotdot trailing", Manifest{Version: 1, Files: []ManifestEntry{entry("a/..", validSHA, 1)}}},
		{"duplicate path", Manifest{Version: 1, Files: []ManifestEntry{entry("a.txt", validSHA, 1), entry("a.txt", validSHA, 1)}}},
		{"sha short", Manifest{Version: 1, Files: []ManifestEntry{entry("a.txt", "abc", 1)}}},
		{"sha non-hex", Manifest{Version: 1, Files: []ManifestEntry{entry("a.txt", strings.Repeat("g", 64), 1)}}},
		{"sha empty", Manifest{Version: 1, Files: []ManifestEntry{entry("a.txt", "", 1)}}},
		{"negative size", Manifest{Version: 1, Files: []ManifestEntry{entry("a.txt", validSHA, -1)}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := remote.NewFake()
			s := NewSyncer(fake)
			putManifestDirect(t, fake, "Skills/", tc.m)
			if _, err := s.LoadManifest(ctx, "Skills/"); err == nil {
				t.Fatalf("LoadManifest(%s) succeeded, want validation error", tc.name)
			} else if sha := tc.m.Files[0].SHA256; len(sha) >= 64 && strings.Contains(err.Error(), sha) {
				t.Errorf("error dumps sha value: %v", err)
			}
		})
	}

	t.Run("uppercase sha normalized", func(t *testing.T) {
		fake := remote.NewFake()
		s := NewSyncer(fake)
		putManifestDirect(t, fake, "Skills/", Manifest{Version: 1, Files: []ManifestEntry{entry("a.txt", strings.Repeat("AB", 32), 3)}})
		m, err := s.LoadManifest(ctx, "Skills/")
		if err != nil {
			t.Fatalf("LoadManifest uppercase sha: %v", err)
		}
		if m.Files[0].SHA256 != strings.Repeat("ab", 32) {
			t.Errorf("sha = %q, want lowercase normalized", m.Files[0].SHA256)
		}
	})
}

func TestLocalPathRejectsEscape(t *testing.T) {
	root := t.TempDir()
	for _, rel := range []string{"../evil.txt", "a/../../evil.txt"} {
		if _, err := localPath(root, rel); err == nil {
			t.Errorf("localPath(%q) succeeded, want escape error", rel)
		}
	}
	if _, err := localPath(root, "sub/ok.txt"); err != nil {
		t.Errorf("localPath(sub/ok.txt): %v", err)
	}
}

func TestSyncedMissingObjectPushRepairs(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	root := makeRoot(t, map[string]string{"a.txt": "repair-me"}, "Skills/")
	entries := scan(t, root)
	sha := hashByPath(entries)["a.txt"].SHA256

	plan, err := s.Diff(ctx, root, entries)
	if err != nil {
		t.Fatalf("diff: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push: %v", err)
	}

	objKey := "Skills/objects/" + sha
	if err := fake.Delete(ctx, objKey); err != nil {
		t.Fatalf("delete object: %v", err)
	}
	plan2, err := s.Diff(ctx, root, entries)
	if err != nil {
		t.Fatalf("diff after delete: %v", err)
	}
	if e := planEntry(t, plan2, "a.txt"); e.Status != StatusSynced || !e.RemoteObjectMissing {
		t.Fatalf("a.txt = %+v, want synced with RemoteObjectMissing", e)
	}

	res, err := s.Push(ctx, plan2)
	if err != nil {
		t.Fatalf("repair push: %v", err)
	}
	if res.Uploaded != 1 {
		t.Errorf("repair Uploaded = %d, want 1", res.Uploaded)
	}
	if got := string(getBytes(t, fake, objKey)); got != "repair-me" {
		t.Errorf("restored object = %q, want repair-me", got)
	}
	plan3, err := s.Diff(ctx, root, entries)
	if err != nil {
		t.Fatalf("diff after repair: %v", err)
	}
	if e := planEntry(t, plan3, "a.txt"); e.Status != StatusSynced || e.RemoteObjectMissing {
		t.Errorf("a.txt after repair = %+v, want synced present", e)
	}

	// A failed repair keeps the previous remote manifest entry (size 999).
	if err := fake.Delete(ctx, objKey); err != nil {
		t.Fatalf("delete object again: %v", err)
	}
	putManifestDirect(t, fake, "Skills/", Manifest{Version: 1, Files: []ManifestEntry{{Path: "a.txt", SHA256: sha, Size: 999}}})
	plan4, err := s.Diff(ctx, root, entries)
	if err != nil {
		t.Fatalf("diff crafted size manifest: %v", err)
	}
	wrapped := NewSyncer(&failingRemote{Fake: fake, failPutKeys: map[string]bool{objKey: true}})
	res, err = wrapped.PushWithProgressSubset(ctx, plan4, nil, nil)
	if err != nil {
		t.Fatalf("failed repair push: %v", err)
	}
	if res.Failed != 1 || len(res.FailedPaths) != 1 || res.FailedPaths[0] != "a.txt" {
		t.Errorf("failed repair Result = %+v, want Failed=1 [a.txt]", res)
	}
	m, err := s.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	if fe, ok := findManifestEntry(m, "a.txt"); !ok || fe.Size != 999 || fe.SHA256 != sha {
		t.Errorf("manifest after failed repair = %+v (found=%v), want remote entry size=999 sha=%s", fe, ok, sha)
	}

	// Unselected synced-missing in a subset push also keeps the remote entry.
	res, err = s.PushWithProgressSubset(ctx, plan4, map[string]bool{}, nil)
	if err != nil {
		t.Fatalf("unselected subset push: %v", err)
	}
	if res.Uploaded != 0 || res.Failed != 0 {
		t.Errorf("unselected subset Result = %+v, want 0/0", res)
	}
	m, err = s.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("load manifest after unselected: %v", err)
	}
	if fe, ok := findManifestEntry(m, "a.txt"); !ok || fe.Size != 999 {
		t.Errorf("manifest after unselected subset = %+v (found=%v), want remote entry kept", fe, ok)
	}
}

// rewriteOnPutRemote rewrites the local target file (same size, different
// bytes) when the object Put starts, simulating a file changed between
// the prep hash and the Put read.
type rewriteOnPutRemote struct {
	*remote.Fake
	target string
}

func (r *rewriteOnPutRemote) Put(ctx context.Context, key string, body io.Reader, size int64) error {
	if strings.HasPrefix(key, "Skills/objects/") {
		if err := os.WriteFile(r.target, []byte("BBBB"), 0o644); err != nil {
			return err
		}
	}
	return r.Fake.Put(ctx, key, body, size)
}

func TestUploadVerifyCatchesChangeBetweenHashAndPut(t *testing.T) {
	ctx := context.Background()

	t.Run("parallel", func(t *testing.T) {
		fake := remote.NewFake()
		root := makeRoot(t, map[string]string{"a.txt": "AAAA"}, "Skills/")
		target := filepath.Join(root.LocalPath, "a.txt")
		ws := NewSyncer(&rewriteOnPutRemote{Fake: fake, target: target})
		plan, err := ws.Diff(ctx, root, scan(t, root))
		if err != nil {
			t.Fatalf("diff: %v", err)
		}
		res, err := ws.PushWithProgressSubset(ctx, plan, nil, nil)
		if err != nil {
			t.Fatalf("parallel push err = %v, want nil continue-on-error", err)
		}
		if res.Failed != 1 || !reflect.DeepEqual(res.FailedPaths, []string{"a.txt"}) {
			t.Errorf("Result = %+v, want Failed=1 [a.txt] from tee verify", res)
		}
		m, err := ws.LoadManifest(ctx, "Skills/")
		if err != nil {
			t.Fatalf("load manifest: %v", err)
		}
		if len(m.Files) != 0 {
			t.Errorf("manifest = %+v, want empty (failed local-only omitted)", m.Files)
		}
	})

	t.Run("sequential legacy", func(t *testing.T) {
		fake := remote.NewFake()
		root := makeRoot(t, map[string]string{"a.txt": "AAAA"}, "Skills/")
		target := filepath.Join(root.LocalPath, "a.txt")
		ws := NewSyncer(&rewriteOnPutRemote{Fake: fake, target: target})
		plan, err := ws.Diff(ctx, root, scan(t, root))
		if err != nil {
			t.Fatalf("diff: %v", err)
		}
		if _, err := ws.Push(ctx, plan); err == nil || !strings.Contains(err.Error(), "a.txt") {
			t.Fatalf("sequential Push err = %v, want verification error naming a.txt", err)
		}
		m, err := ws.LoadManifest(ctx, "Skills/")
		if err != nil {
			t.Fatalf("load manifest: %v", err)
		}
		if len(m.Files) != 0 {
			t.Errorf("manifest = %+v, want empty (abort before write)", m.Files)
		}
	})
}

func TestManifestMergeKeepsExternallyAddedEntry(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	root := makeRoot(t, map[string]string{"a.txt": "alpha"}, "Skills/")

	plan, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push v1: %v", err)
	}

	writeFiles(t, root.LocalPath, map[string]string{"b.txt": "beta"})
	plan2, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v2: %v", err)
	}

	// Another instance adds an entry after our Diff, before our Push.
	cur, err := s.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	cur.Files = append(cur.Files, ManifestEntry{Path: "external.txt", SHA256: strings.Repeat("c", 64), Size: 3})
	putManifestDirect(t, fake, "Skills/", *cur)

	if _, err := s.Push(ctx, plan2); err != nil {
		t.Fatalf("push v2: %v", err)
	}
	m, err := s.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("load manifest after merge: %v", err)
	}
	fe, ok := findManifestEntry(m, "external.txt")
	if !ok || fe.SHA256 != strings.Repeat("c", 64) || fe.Size != 3 {
		t.Errorf("external entry = %+v (found=%v), want preserved c*64/3; manifest=%+v", fe, ok, m.Files)
	}
	if _, ok := findManifestEntry(m, "b.txt"); !ok {
		t.Errorf("manifest missing b.txt after merge: %+v", m.Files)
	}
	if _, ok := findManifestEntry(m, "a.txt"); !ok {
		t.Errorf("manifest missing a.txt after merge: %+v", m.Files)
	}
}

func TestPushWithProgressSubsetDeleteRemovesRemoteOnlyAndOrphanObject(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	root := makeRoot(t, map[string]string{
		"a.txt": "alpha",
		"b.txt": "beta",
		"c.txt": "gamma",
	}, "Skills/")
	v1 := hashByPath(scan(t, root))
	plan, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v1: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push v1: %v", err)
	}
	if err := os.Remove(filepath.Join(root.LocalPath, "b.txt")); err != nil {
		t.Fatalf("remove b.txt: %v", err)
	}
	plan2, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v2: %v", err)
	}
	if e := planEntry(t, plan2, "b.txt"); e.Status != StatusRemoteOnly {
		t.Fatalf("b.txt status = %q, want remote-only", e.Status)
	}

	var events []ProgressEvent
	res, err := s.PushWithProgressSubsetDelete(ctx, plan2, nil, map[string]bool{"b.txt": true}, func(ev ProgressEvent) {
		events = append(events, ev)
	})
	if err != nil {
		t.Fatalf("push delete: %v", err)
	}
	if res.Deleted != 1 || res.Uploaded != 0 || res.Failed != 0 || res.Written != 1 {
		t.Errorf("Result = %+v, want Deleted=1 Uploaded=0 Failed=0 Written=1", res)
	}
	if len(events) != 1 || events[0].RelPath != "b.txt" || events[0].Done != 1 || events[0].Total != 1 || events[0].Failed != 0 || events[0].Err != nil {
		t.Errorf("events = %+v, want one success event for b.txt (Done=1 Total=1)", events)
	}

	m, err := s.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	if _, ok := findManifestEntry(m, "b.txt"); ok {
		t.Errorf("manifest still has deleted b.txt: %+v", m.Files)
	}
	if len(m.Files) != 2 {
		t.Fatalf("manifest files = %+v, want a.txt and c.txt only", m.Files)
	}
	for _, rel := range []string{"a.txt", "c.txt"} {
		got, ok := findManifestEntry(m, rel)
		if !ok || got.SHA256 != v1[rel].SHA256 || got.Size != v1[rel].Size {
			t.Errorf("manifest %s = %+v (found=%v), want %s/%d", rel, got, ok, v1[rel].SHA256, v1[rel].Size)
		}
		if got := getBytes(t, fake, "Skills/objects/"+v1[rel].SHA256); len(got) == 0 {
			t.Errorf("object for %s missing after unrelated delete", rel)
		}
	}
	if _, err := fake.Get(ctx, "Skills/objects/"+v1["b.txt"].SHA256); !errors.Is(err, remote.ErrNotExist) {
		t.Errorf("orphan object for b.txt Get err = %v, want ErrNotExist", err)
	}

	plan3, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff after delete: %v", err)
	}
	for _, e := range plan3.Entries {
		if e.RelPath == "b.txt" {
			t.Errorf("b.txt reappeared in plan after delete: %+v", e)
		}
	}
}

func TestPushWithProgressSubsetDeleteMergeDropsDeletedAndKeepsExternal(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	root := makeRoot(t, map[string]string{"a.txt": "alpha", "gone.txt": "gone-content"}, "Skills/")
	v1 := hashByPath(scan(t, root))
	plan, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v1: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push v1: %v", err)
	}

	// Another writer adds an entry that still references the SHA of the
	// path we are about to delete; the writeManifest merge must keep that
	// external entry (and orphan cleanup must keep the shared object).
	cur, err := s.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("load current manifest: %v", err)
	}
	cur.Files = append(cur.Files, ManifestEntry{Path: "external-copy.txt", SHA256: v1["gone.txt"].SHA256, Size: v1["gone.txt"].Size})
	putManifestDirect(t, fake, "Skills/", *cur)

	if err := os.Remove(filepath.Join(root.LocalPath, "gone.txt")); err != nil {
		t.Fatalf("remove gone.txt: %v", err)
	}
	plan2, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v2: %v", err)
	}
	if e := planEntry(t, plan2, "gone.txt"); e.Status != StatusRemoteOnly {
		t.Fatalf("gone.txt status = %q, want remote-only", e.Status)
	}

	res, err := s.PushWithProgressSubsetDelete(ctx, plan2, nil, map[string]bool{"gone.txt": true}, nil)
	if err != nil {
		t.Fatalf("push delete: %v", err)
	}
	if res.Deleted != 1 || res.Written != 1 {
		t.Errorf("Result = %+v, want Deleted=1 Written=1", res)
	}

	m, err := s.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("load manifest after delete: %v", err)
	}
	if _, ok := findManifestEntry(m, "gone.txt"); ok {
		t.Errorf("merge resurrected deleted gone.txt: %+v", m.Files)
	}
	if got, ok := findManifestEntry(m, "external-copy.txt"); !ok || got.SHA256 != v1["gone.txt"].SHA256 || got.Size != v1["gone.txt"].Size {
		t.Errorf("external-copy.txt = %+v (found=%v), want preserved %s/%d", got, ok, v1["gone.txt"].SHA256, v1["gone.txt"].Size)
	}
	if got, ok := findManifestEntry(m, "a.txt"); !ok || got.SHA256 != v1["a.txt"].SHA256 {
		t.Errorf("a.txt = %+v (found=%v), want preserved %s", got, ok, v1["a.txt"].SHA256)
	}
	if len(m.Files) != 2 {
		t.Errorf("manifest files = %+v, want a.txt and external-copy.txt only", m.Files)
	}
	// The deleted SHA is still referenced by external-copy.txt: object stays.
	if got := getBytes(t, fake, "Skills/objects/"+v1["gone.txt"].SHA256); string(got) != "gone-content" {
		t.Errorf("shared object content = %q, want kept for external-copy.txt", got)
	}
}

func TestPushWithProgressSubsetDeleteKeepsSharedSHAAndDeletesOrphan(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	root := makeRoot(t, map[string]string{
		"keep.txt":        "shared",
		"gone-shared.txt": "shared",
		"gone-unique.txt": "unique",
		"stay.txt":        "stay",
	}, "Skills/")
	v1 := hashByPath(scan(t, root))
	if v1["keep.txt"].SHA256 != v1["gone-shared.txt"].SHA256 {
		t.Fatalf("test setup: keep.txt and gone-shared.txt must share a SHA")
	}
	plan, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v1: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push v1: %v", err)
	}
	if err := os.Remove(filepath.Join(root.LocalPath, "gone-shared.txt")); err != nil {
		t.Fatalf("remove gone-shared.txt: %v", err)
	}
	if err := os.Remove(filepath.Join(root.LocalPath, "gone-unique.txt")); err != nil {
		t.Fatalf("remove gone-unique.txt: %v", err)
	}
	plan2, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v2: %v", err)
	}
	if e := planEntry(t, plan2, "gone-shared.txt"); e.Status != StatusRemoteOnly {
		t.Fatalf("gone-shared.txt status = %q, want remote-only", e.Status)
	}
	if e := planEntry(t, plan2, "gone-unique.txt"); e.Status != StatusRemoteOnly {
		t.Fatalf("gone-unique.txt status = %q, want remote-only", e.Status)
	}

	rec := &eventRecorder{}
	res, err := s.PushWithProgressSubsetDelete(ctx, plan2, nil, map[string]bool{"gone-shared.txt": true, "gone-unique.txt": true}, rec.record)
	if err != nil {
		t.Fatalf("push delete: %v", err)
	}
	if res.Deleted != 2 || res.Uploaded != 0 || res.Written != 1 {
		t.Errorf("Result = %+v, want Deleted=2 Uploaded=0 Written=1", res)
	}
	events := rec.all()
	if len(events) != 2 {
		t.Fatalf("events = %+v, want 2 delete events", events)
	}
	assertEventDoneSet(t, events, 2)
	byRel := eventsByPath(events)
	for _, rel := range []string{"gone-shared.txt", "gone-unique.txt"} {
		if ev, ok := byRel[rel]; !ok || ev.Err != nil || ev.Failed != 0 {
			t.Errorf("event for %s = %+v (found=%v), want success", rel, ev, ok)
		}
	}
	m, err := s.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	if _, ok := findManifestEntry(m, "gone-shared.txt"); ok {
		t.Errorf("manifest still has gone-shared.txt: %+v", m.Files)
	}
	if _, ok := findManifestEntry(m, "gone-unique.txt"); ok {
		t.Errorf("manifest still has gone-unique.txt: %+v", m.Files)
	}
	if len(m.Files) != 2 {
		t.Fatalf("manifest files = %+v, want keep.txt and stay.txt only", m.Files)
	}
	// Shared with keep.txt: object must remain.
	if got := getBytes(t, fake, "Skills/objects/"+v1["keep.txt"].SHA256); string(got) != "shared" {
		t.Errorf("shared object content = %q, want kept", got)
	}
	// Unique to the deleted entry: object must be gone.
	if _, err := fake.Get(ctx, "Skills/objects/"+v1["gone-unique.txt"].SHA256); !errors.Is(err, remote.ErrNotExist) {
		t.Errorf("unique orphan object Get err = %v, want ErrNotExist", err)
	}
	if got := getBytes(t, fake, "Skills/objects/"+v1["stay.txt"].SHA256); string(got) != "stay" {
		t.Errorf("stay object content = %q, want kept", got)
	}
	plan3, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff after delete: %v", err)
	}
	for _, e := range plan3.Entries {
		if e.RelPath == "gone-shared.txt" || e.RelPath == "gone-unique.txt" {
			t.Errorf("deleted path %s reappeared in plan: %+v", e.RelPath, e)
		}
		if e.RelPath == "keep.txt" && (e.Status != StatusSynced || e.RemoteObjectMissing) {
			t.Errorf("keep.txt after deleting shared peer = %+v, want synced with object present", e)
		}
	}
}

func TestPushWithProgressSubsetDeleteRemoteOnlyMissingObject(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	root := makeRoot(t, map[string]string{"a.txt": "alpha", "missing.txt": "vanished"}, "Skills/")
	v1 := hashByPath(scan(t, root))
	plan, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v1: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push v1: %v", err)
	}
	if err := os.Remove(filepath.Join(root.LocalPath, "missing.txt")); err != nil {
		t.Fatalf("remove missing.txt: %v", err)
	}
	if err := fake.Delete(ctx, "Skills/objects/"+v1["missing.txt"].SHA256); err != nil {
		t.Fatalf("delete object: %v", err)
	}
	plan2, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v2: %v", err)
	}
	if e := planEntry(t, plan2, "missing.txt"); e.Status != StatusRemoteOnly || !e.RemoteObjectMissing {
		t.Fatalf("missing.txt entry = %+v, want remote-only with RemoteObjectMissing", e)
	}
	manifestBefore := getBytes(t, fake, "Skills/manifest.json")

	// Not deleting it keeps the existing fatal missing-object guard.
	if _, err := s.PushWithProgressSubsetDelete(ctx, plan2, nil, nil, nil); err == nil || !strings.Contains(err.Error(), "missing.txt") {
		t.Fatalf("push without delete err = %v, want missing-object error naming missing.txt", err)
	}
	if after := getBytes(t, fake, "Skills/manifest.json"); !bytes.Equal(after, manifestBefore) {
		t.Errorf("manifest changed despite missing-object fatal error")
	}

	res, err := s.PushWithProgressSubsetDelete(ctx, plan2, nil, map[string]bool{"missing.txt": true}, nil)
	if err != nil {
		t.Fatalf("push deleting missing-object remote-only: %v, want success", err)
	}
	if res.Deleted != 1 || res.Written != 1 {
		t.Errorf("Result = %+v, want Deleted=1 Written=1", res)
	}
	m, err := s.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	if len(m.Files) != 1 || m.Files[0].Path != "a.txt" {
		t.Errorf("manifest files = %+v, want only a.txt", m.Files)
	}
}

func TestPushWithProgressSubsetDeleteIgnoresNonRemoteOnlyPaths(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	root := makeRoot(t, map[string]string{
		"a.txt":        "a-v1",
		"d.txt":        "d-v1",
		"keep-rem.txt": "remote-keep",
	}, "Skills/")
	v1 := hashByPath(scan(t, root))
	plan, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v1: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push v1: %v", err)
	}
	writeFiles(t, root.LocalPath, map[string]string{
		"d.txt": "d-v2-longer",
		"n.txt": "n-new",
	})
	if err := os.Remove(filepath.Join(root.LocalPath, "keep-rem.txt")); err != nil {
		t.Fatalf("remove keep-rem.txt: %v", err)
	}
	v2 := hashByPath(scan(t, root))
	plan2, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v2: %v", err)
	}
	wantStatus := map[string]Status{
		"a.txt":        StatusSynced,
		"d.txt":        StatusDiffers,
		"n.txt":        StatusLocalOnly,
		"keep-rem.txt": StatusRemoteOnly,
	}
	for rel, want := range wantStatus {
		if got := planEntry(t, plan2, rel).Status; got != want {
			t.Fatalf("status %s = %q, want %q", rel, got, want)
		}
	}

	// Synced, differs, local-only, and unknown paths are all ignored.
	deletes := map[string]bool{
		"a.txt":     true,
		"d.txt":     true,
		"n.txt":     true,
		"ghost.txt": true,
	}
	res, err := s.PushWithProgressSubsetDelete(ctx, plan2, nil, deletes, nil)
	if err != nil {
		t.Fatalf("push: %v", err)
	}
	if res.Deleted != 0 || res.Uploaded != 2 || res.Failed != 0 || res.Written != 1 {
		t.Errorf("Result = %+v, want Deleted=0 Uploaded=2 Failed=0 Written=1", res)
	}
	m, err := s.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	wantManifest := map[string]localtree.Entry{
		"a.txt":        v1["a.txt"],
		"d.txt":        v2["d.txt"],
		"n.txt":        v2["n.txt"],
		"keep-rem.txt": v1["keep-rem.txt"],
	}
	if len(m.Files) != len(wantManifest) {
		t.Fatalf("manifest files = %+v, want %d entries", m.Files, len(wantManifest))
	}
	for rel, want := range wantManifest {
		got, ok := findManifestEntry(m, rel)
		if !ok || got.SHA256 != want.SHA256 || got.Size != want.Size {
			t.Errorf("manifest %s = %+v (found=%v), want %s/%d", rel, got, ok, want.SHA256, want.Size)
		}
	}
	for _, rel := range []string{"a.txt", "d.txt", "n.txt", "keep-rem.txt"} {
		if _, err := fake.Get(ctx, "Skills/objects/"+wantManifest[rel].SHA256); err != nil {
			t.Errorf("object for %s missing after ignored deletes: %v", rel, err)
		}
	}
}

func TestPushWithProgressSubsetDeleteIgnoredDeleteDoesNotBypassMissingCheck(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	root := makeRoot(t, map[string]string{"a.txt": "alpha", "rem.txt": "remote-only-missing"}, "Skills/")
	v1 := hashByPath(scan(t, root))
	plan, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v1: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push v1: %v", err)
	}
	if err := os.Remove(filepath.Join(root.LocalPath, "rem.txt")); err != nil {
		t.Fatalf("remove rem.txt: %v", err)
	}
	if err := fake.Delete(ctx, "Skills/objects/"+v1["rem.txt"].SHA256); err != nil {
		t.Fatalf("delete object: %v", err)
	}
	plan2, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v2: %v", err)
	}
	manifestBefore := getBytes(t, fake, "Skills/manifest.json")
	// Deletes lists only a synced path and an unknown path; rem.txt is not
	// effectively deleted, so its missing object must still be fatal.
	res, err := s.PushWithProgressSubsetDelete(ctx, plan2, nil, map[string]bool{"a.txt": true, "ghost.txt": true}, nil)
	if err == nil || !strings.Contains(err.Error(), "rem.txt") {
		t.Fatalf("err = %v, want missing-object error naming rem.txt", err)
	}
	if res.Deleted != 0 || res.Written != 0 {
		t.Errorf("Result = %+v, want Deleted=0 Written=0 on fatal error", res)
	}
	if after := getBytes(t, fake, "Skills/manifest.json"); !bytes.Equal(after, manifestBefore) {
		t.Errorf("manifest changed despite missing-object fatal error")
	}
}

func TestPushWithProgressSubsetDeleteCombinedUploadAndDelete(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	root := makeRoot(t, map[string]string{
		"keep.txt": "keep",
		"gone.txt": "gone",
		"diff.txt": "diff-v1",
	}, "Skills/")
	v1 := hashByPath(scan(t, root))
	plan, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v1: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push v1: %v", err)
	}
	writeFiles(t, root.LocalPath, map[string]string{
		"diff.txt": "diff-v2-longer",
		"new.txt":  "new-content",
	})
	if err := os.Remove(filepath.Join(root.LocalPath, "gone.txt")); err != nil {
		t.Fatalf("remove gone.txt: %v", err)
	}
	v2 := hashByPath(scan(t, root))
	plan2, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v2: %v", err)
	}

	rec := &eventRecorder{}
	res, err := s.PushWithProgressSubsetDelete(ctx, plan2,
		map[string]bool{"diff.txt": true, "new.txt": true},
		map[string]bool{"gone.txt": true},
		rec.record)
	if err != nil {
		t.Fatalf("combined push: %v", err)
	}
	if res.Uploaded != 2 || res.Deleted != 1 || res.Failed != 0 || res.Written != 1 {
		t.Errorf("Result = %+v, want Uploaded=2 Deleted=1 Failed=0 Written=1", res)
	}
	events := rec.all()
	if len(events) != 3 {
		t.Fatalf("events = %+v, want 3 events (2 uploads + 1 delete)", events)
	}
	assertEventDoneSet(t, events, 3)
	byRel := eventsByPath(events)
	for _, rel := range []string{"diff.txt", "new.txt", "gone.txt"} {
		if ev, ok := byRel[rel]; !ok || ev.Err != nil {
			t.Errorf("event for %s = %+v (found=%v), want success", rel, ev, ok)
		}
	}

	m, err := s.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	wantManifest := map[string]localtree.Entry{
		"keep.txt": v1["keep.txt"],
		"diff.txt": v2["diff.txt"],
		"new.txt":  v2["new.txt"],
	}
	if len(m.Files) != len(wantManifest) {
		t.Fatalf("manifest files = %+v, want keep.txt, diff.txt, new.txt", m.Files)
	}
	for rel, want := range wantManifest {
		got, ok := findManifestEntry(m, rel)
		if !ok || got.SHA256 != want.SHA256 || got.Size != want.Size {
			t.Errorf("manifest %s = %+v (found=%v), want %s/%d", rel, got, ok, want.SHA256, want.Size)
		}
	}
	if _, ok := findManifestEntry(m, "gone.txt"); ok {
		t.Errorf("manifest still has deleted gone.txt: %+v", m.Files)
	}
	if _, err := fake.Get(ctx, "Skills/objects/"+v1["gone.txt"].SHA256); !errors.Is(err, remote.ErrNotExist) {
		t.Errorf("orphan gone.txt object Get err = %v, want ErrNotExist", err)
	}
	for _, rel := range []string{"keep.txt", "diff.txt", "new.txt"} {
		if _, err := fake.Get(ctx, "Skills/objects/"+wantManifest[rel].SHA256); err != nil {
			t.Errorf("object for %s missing: %v", rel, err)
		}
	}
}

func TestPushWithProgressSubsetDeleteCancelKeepsManifestAndObjects(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	root := makeRoot(t, map[string]string{
		"a.txt":    "alpha-v1",
		"gone.txt": "gone",
		"keep.txt": "keep",
	}, "Skills/")
	v1 := hashByPath(scan(t, root))
	plan, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v1: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push v1: %v", err)
	}
	manifestBefore := getBytes(t, fake, "Skills/manifest.json")

	writeFiles(t, root.LocalPath, manyFiles(20, "cancel-%02d"))
	writeFiles(t, root.LocalPath, map[string]string{"a.txt": "alpha-v2-longer"})
	if err := os.Remove(filepath.Join(root.LocalPath, "gone.txt")); err != nil {
		t.Fatalf("remove gone.txt: %v", err)
	}
	plan2, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v2: %v", err)
	}

	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var once sync.Once
	rec := &eventRecorder{}
	res, err := s.PushWithProgressSubsetDelete(cctx, plan2, nil, map[string]bool{"gone.txt": true}, func(ev ProgressEvent) {
		rec.record(ev)
		once.Do(cancel)
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if res.Written != 0 || res.Deleted != 0 {
		t.Errorf("Result = %+v, want Written=0 Deleted=0 on cancel", res)
	}
	if len(rec.all()) < 1 {
		t.Errorf("events = %+v, want at least the cancelling event", rec.all())
	}
	if after := getBytes(t, fake, "Skills/manifest.json"); !bytes.Equal(after, manifestBefore) {
		t.Errorf("manifest changed despite cancel")
	}
	if got := getBytes(t, fake, "Skills/objects/"+v1["gone.txt"].SHA256); string(got) != "gone" {
		t.Errorf("gone.txt object = %q after cancel, want untouched", got)
	}
	m, err := s.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("load manifest after cancel: %v", err)
	}
	if _, ok := findManifestEntry(m, "gone.txt"); !ok {
		t.Errorf("gone.txt missing from manifest after cancel: %+v", m.Files)
	}
}

// noDeleteRemote exposes only remote.Remote (no Delete method), so the
// engine must skip orphan cleanup without panicking.
type noDeleteRemote struct {
	fake *remote.Fake
}

var _ remote.Remote = (*noDeleteRemote)(nil)

func (r *noDeleteRemote) List(ctx context.Context, prefix string) ([]remote.Object, error) {
	return r.fake.List(ctx, prefix)
}

func (r *noDeleteRemote) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	return r.fake.Get(ctx, key)
}

func (r *noDeleteRemote) Put(ctx context.Context, key string, body io.Reader, size int64) error {
	return r.fake.Put(ctx, key, body, size)
}

func TestPushWithProgressSubsetDeleteNilDeleterRemote(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(&noDeleteRemote{fake: fake})
	if _, ok := s.Remote.(remote.Deleter); ok {
		t.Fatal("test setup: noDeleteRemote must not implement remote.Deleter")
	}
	root := makeRoot(t, map[string]string{"a.txt": "alpha", "gone.txt": "gone"}, "Skills/")
	v1 := hashByPath(scan(t, root))
	plan, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v1: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push v1: %v", err)
	}
	if err := os.Remove(filepath.Join(root.LocalPath, "gone.txt")); err != nil {
		t.Fatalf("remove gone.txt: %v", err)
	}
	plan2, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v2: %v", err)
	}

	var events []ProgressEvent
	res, err := s.PushWithProgressSubsetDelete(ctx, plan2, nil, map[string]bool{"gone.txt": true}, func(ev ProgressEvent) {
		events = append(events, ev)
	})
	if err != nil {
		t.Fatalf("push delete without Deleter: %v", err)
	}
	if res.Deleted != 1 || res.Written != 1 {
		t.Errorf("Result = %+v, want Deleted=1 Written=1", res)
	}
	if len(events) != 1 || events[0].RelPath != "gone.txt" || events[0].Done != 1 || events[0].Total != 1 || events[0].Failed != 0 || events[0].Err != nil {
		t.Errorf("events = %+v, want one success event for gone.txt without Deleter", events)
	}
	m, err := s.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	if len(m.Files) != 1 || m.Files[0].Path != "a.txt" {
		t.Errorf("manifest files = %+v, want only a.txt", m.Files)
	}
	// Without a Deleter the object cannot be removed and must be left alone.
	if got := getBytes(t, fake, "Skills/objects/"+v1["gone.txt"].SHA256); string(got) != "gone" {
		t.Errorf("gone.txt object = %q, want left in place when remote has no Deleter", got)
	}
}

func TestCleanupDeletedObjectsNilDeleterAndCancelledContext(t *testing.T) {
	ctx := context.Background()
	sha := strings.Repeat("b", 64)
	entry := PlanEntry{RelPath: "gone.txt", RemoteSHA256: sha}
	// nil deleter: no panic, no delete, but each entry is still reported.
	reported := 0
	cleanupDeletedObjects(ctx, "Skills/", nil, []PlanEntry{entry}, nil, func(PlanEntry) { reported++ })
	if reported != 1 {
		t.Errorf("reported = %d, want 1 with nil deleter", reported)
	}

	fake := remote.NewFake()
	key := "Skills/objects/" + sha
	if err := fake.Put(ctx, key, strings.NewReader("orphan"), 6); err != nil {
		t.Fatalf("put: %v", err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	reported = 0
	cleanupDeletedObjects(cctx, "Skills/", fake, []PlanEntry{entry}, nil, func(PlanEntry) { reported++ })
	if _, err := fake.Get(ctx, key); !errors.Is(err, remote.ErrNotExist) {
		t.Errorf("object Get err = %v, want ErrNotExist (cleanup must ignore cancelled ctx)", err)
	}
	if reported != 1 {
		t.Errorf("reported = %d, want 1 on cancelled parent ctx", reported)
	}
}

func TestPushWithProgressSubsetWrapperPreservesRemoteOnly(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	root := makeRoot(t, map[string]string{"a.txt": "alpha", "e.txt": "echo"}, "Skills/")
	v1 := hashByPath(scan(t, root))
	plan, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v1: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push v1: %v", err)
	}
	writeFiles(t, root.LocalPath, map[string]string{"b.txt": "bravo"})
	if err := os.Remove(filepath.Join(root.LocalPath, "e.txt")); err != nil {
		t.Fatalf("remove e.txt: %v", err)
	}
	plan2, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v2: %v", err)
	}
	if e := planEntry(t, plan2, "e.txt"); e.Status != StatusRemoteOnly {
		t.Fatalf("e.txt status = %q, want remote-only", e.Status)
	}

	res, err := s.PushWithProgressSubset(ctx, plan2, map[string]bool{"b.txt": true}, nil)
	if err != nil {
		t.Fatalf("wrapper push: %v", err)
	}
	if res.Uploaded != 1 || res.Deleted != 0 || res.Written != 1 {
		t.Errorf("Result = %+v, want Uploaded=1 Deleted=0 Written=1", res)
	}
	m, err := s.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	if got, ok := findManifestEntry(m, "e.txt"); !ok || got.SHA256 != v1["e.txt"].SHA256 {
		t.Errorf("wrapper dropped remote-only e.txt: %+v (found=%v)", got, ok)
	}
	if got := getBytes(t, fake, "Skills/objects/"+v1["e.txt"].SHA256); string(got) != "echo" {
		t.Errorf("e.txt object = %q, want preserved by wrapper", got)
	}

	// The new method with nil deletes behaves identically.
	res, err = s.PushWithProgressSubsetDelete(ctx, plan2, nil, nil, nil)
	if err != nil {
		t.Fatalf("nil-deletes push: %v", err)
	}
	if res.Deleted != 0 {
		t.Errorf("Deleted = %d with nil deletes, want 0", res.Deleted)
	}
	m, err = s.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	if _, ok := findManifestEntry(m, "e.txt"); !ok {
		t.Errorf("nil deletes dropped remote-only e.txt: %+v", m.Files)
	}
}

func TestPushWithProgressSubsetDeleteNormalizesUppercaseSHA(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	root := makeRoot(t, map[string]string{"a.txt": "alpha", "gone.txt": "gone"}, "Skills/")
	v1 := hashByPath(scan(t, root))
	plan, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v1: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push v1: %v", err)
	}
	if err := os.Remove(filepath.Join(root.LocalPath, "gone.txt")); err != nil {
		t.Fatalf("remove gone.txt: %v", err)
	}
	plan2, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff v2: %v", err)
	}
	found := false
	for i := range plan2.Entries {
		if plan2.Entries[i].RelPath == "gone.txt" {
			plan2.Entries[i].RemoteSHA256 = strings.ToUpper(plan2.Entries[i].RemoteSHA256)
			found = true
		}
	}
	if !found {
		t.Fatal("gone.txt not in plan2")
	}

	res, err := s.PushWithProgressSubsetDelete(ctx, plan2, nil, map[string]bool{"gone.txt": true}, nil)
	if err != nil {
		t.Fatalf("push delete with uppercase plan SHA: %v", err)
	}
	if res.Deleted != 1 {
		t.Errorf("Deleted = %d, want 1", res.Deleted)
	}
	m, err := s.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	if len(m.Files) != 1 || m.Files[0].Path != "a.txt" {
		t.Errorf("manifest files = %+v, want only a.txt", m.Files)
	}
	if _, err := fake.Get(ctx, "Skills/objects/"+v1["gone.txt"].SHA256); !errors.Is(err, remote.ErrNotExist) {
		t.Errorf("orphan object Get err = %v, want ErrNotExist (candidate SHA must be lowercased)", err)
	}
}

// writeGuardRemote wraps a Fake and records Put/Delete calls so Pull
// tests can assert they never mutate remote state.
type writeGuardRemote struct {
	*remote.Fake
	puts    int
	deletes int
}

func (r *writeGuardRemote) Put(ctx context.Context, key string, body io.Reader, size int64) error {
	r.puts++
	return r.Fake.Put(ctx, key, body, size)
}

func (r *writeGuardRemote) Delete(ctx context.Context, key string) error {
	r.deletes++
	return r.Fake.Delete(ctx, key)
}

func TestPullWithProgressDeleteCombinedDownloadAndDeleteIgnoresNonLocalOnly(t *testing.T) {
	ctx := context.Background()
	guard := &writeGuardRemote{Fake: remote.NewFake()}
	s := NewSyncer(guard)
	src := makeRoot(t, map[string]string{
		"r1.txt":   "r1-new",
		"r2.txt":   "r2-new",
		"same.txt": "same-content",
	}, "Skills/")
	plan, err := s.Diff(ctx, src, scan(t, src))
	if err != nil {
		t.Fatalf("diff src: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push src: %v", err)
	}
	putsBefore := guard.puts
	manifestBefore := getBytes(t, guard.Fake, "Skills/manifest.json")
	keysBefore := objectKeys(t, guard.Fake, "Skills/")

	dstDir := t.TempDir()
	writeFiles(t, dstDir, map[string]string{
		"r1.txt":     "r1-old",
		"same.txt":   "same-content",
		"l1.txt":     "local1",
		"sub/l2.txt": "local2",
	})
	dst := config.Root{Name: "skills", LocalPath: dstDir, RemotePrefix: "Skills/"}
	plan2, err := s.Diff(ctx, dst, scan(t, dst))
	if err != nil {
		t.Fatalf("diff dst: %v", err)
	}
	wantStatus := map[string]Status{
		"l1.txt":     StatusLocalOnly,
		"r1.txt":     StatusDiffers,
		"r2.txt":     StatusRemoteOnly,
		"same.txt":   StatusSynced,
		"sub/l2.txt": StatusLocalOnly,
	}
	for rel, want := range wantStatus {
		if got := planEntry(t, plan2, rel).Status; got != want {
			t.Fatalf("status %s = %q, want %q", rel, got, want)
		}
	}

	// Deletes lists both local-only paths plus every other status and an
	// unknown path: only the local-only paths may be removed, the others
	// must still be handled as normal downloads / preserved.
	deletes := map[string]bool{
		"l1.txt":     true,
		"sub/l2.txt": true,
		"r1.txt":     true,
		"r2.txt":     true,
		"same.txt":   true,
		"ghost.txt":  true,
	}
	rec := &eventRecorder{}
	res, err := s.PullWithProgressDelete(ctx, plan2, deletes, rec.record)
	if err != nil {
		t.Fatalf("pull with deletes: %v", err)
	}
	if res.Downloaded != 2 || res.Written != 2 || res.Deleted != 2 || res.Failed != 0 || len(res.FailedPaths) != 0 {
		t.Errorf("Result = %+v, want Downloaded=2 Written=2 Deleted=2 Failed=0", res)
	}
	events := rec.all()
	if len(events) != 4 {
		t.Fatalf("events = %+v, want 4 (2 downloads + 2 deletes)", events)
	}
	assertEventDoneSet(t, events, 4)
	byRel := eventsByPath(events)
	for _, rel := range []string{"l1.txt", "sub/l2.txt", "r1.txt", "r2.txt"} {
		if ev, ok := byRel[rel]; !ok || ev.Err != nil || ev.Failed != 0 {
			t.Errorf("event for %s = %+v (found=%v), want success", rel, ev, ok)
		}
	}
	for _, rel := range []string{"same.txt", "ghost.txt"} {
		if _, ok := byRel[rel]; ok {
			t.Errorf("ignored delete %s produced an event: %+v", rel, byRel[rel])
		}
	}
	// Downloads complete before deletes run, so delete events continue
	// the same Done sequence at 3 and 4 in plan order.
	if ev := byRel["l1.txt"]; ev.Done != 3 || ev.Total != 4 {
		t.Errorf("l1.txt event = %+v, want Done=3 Total=4", ev)
	}
	if ev := byRel["sub/l2.txt"]; ev.Done != 4 || ev.Total != 4 {
		t.Errorf("sub/l2.txt event = %+v, want Done=4 Total=4", ev)
	}

	if _, err := os.Stat(filepath.Join(dstDir, "l1.txt")); !os.IsNotExist(err) {
		t.Errorf("l1.txt stat err = %v, want removed", err)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "sub")); !os.IsNotExist(err) {
		t.Errorf("empty parent sub stat err = %v, want pruned", err)
	}
	if info, err := os.Stat(dstDir); err != nil || !info.IsDir() {
		t.Errorf("root dir = %v, %v; want existing directory", info, err)
	}
	for rel, want := range map[string]string{
		"r1.txt":   "r1-new",
		"r2.txt":   "r2-new",
		"same.txt": "same-content",
	} {
		if got := readLocal(t, dst, rel); got != want {
			t.Errorf("%s = %q, want %q", rel, got, want)
		}
	}

	if after := getBytes(t, guard.Fake, "Skills/manifest.json"); !bytes.Equal(after, manifestBefore) {
		t.Errorf("manifest changed during Pull:\nbefore %s\nafter  %s", manifestBefore, after)
	}
	if keysAfter := objectKeys(t, guard.Fake, "Skills/"); !reflect.DeepEqual(keysAfter, keysBefore) {
		t.Errorf("remote objects changed during Pull: before %v after %v", keysBefore, keysAfter)
	}
	if guard.puts != putsBefore || guard.deletes != 0 {
		t.Errorf("remote mutated during Pull: puts=%d (want %d) deletes=%d (want 0)", guard.puts, putsBefore, guard.deletes)
	}
}

func TestPullWithProgressDeleteDeleteOnlyAndIdempotentMissing(t *testing.T) {
	ctx := context.Background()
	guard := &writeGuardRemote{Fake: remote.NewFake()}
	s := NewSyncer(guard)
	root := makeRoot(t, map[string]string{"a.txt": "alpha", "sub/b.txt": "beta"}, "Skills/")
	plan, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff: %v", err)
	}
	for _, rel := range []string{"a.txt", "sub/b.txt"} {
		if e := planEntry(t, plan, rel); e.Status != StatusLocalOnly {
			t.Fatalf("%s status = %q, want local-only", rel, e.Status)
		}
	}
	// a.txt disappears between the plan and the delete: removal is
	// idempotent and still counts as a successful delete.
	if err := os.Remove(filepath.Join(root.LocalPath, "a.txt")); err != nil {
		t.Fatalf("remove a.txt: %v", err)
	}

	rec := &eventRecorder{}
	res, err := s.PullWithProgressDelete(ctx, plan, map[string]bool{"a.txt": true, "sub/b.txt": true}, rec.record)
	if err != nil {
		t.Fatalf("delete-only pull: %v", err)
	}
	if res.Downloaded != 0 || res.Written != 0 || res.Deleted != 2 || res.Failed != 0 {
		t.Errorf("Result = %+v, want Downloaded=0 Written=0 Deleted=2 Failed=0", res)
	}
	events := rec.all()
	if len(events) != 2 {
		t.Fatalf("events = %+v, want 2 delete events", events)
	}
	assertEventDoneSet(t, events, 2)
	byRel := eventsByPath(events)
	if ev := byRel["a.txt"]; ev.Done != 1 || ev.Total != 2 || ev.Err != nil {
		t.Errorf("a.txt event = %+v, want Done=1 Total=2 success", ev)
	}
	if ev := byRel["sub/b.txt"]; ev.Done != 2 || ev.Total != 2 || ev.Err != nil {
		t.Errorf("sub/b.txt event = %+v, want Done=2 Total=2 success", ev)
	}
	if _, err := os.Stat(filepath.Join(root.LocalPath, "sub")); !os.IsNotExist(err) {
		t.Errorf("empty parent sub stat err = %v, want pruned", err)
	}
	if info, err := os.Stat(root.LocalPath); err != nil || !info.IsDir() {
		t.Errorf("root dir = %v, %v; want existing directory", info, err)
	}
	if guard.puts != 0 || guard.deletes != 0 {
		t.Errorf("remote mutated during delete-only pull: puts=%d deletes=%d, want 0/0", guard.puts, guard.deletes)
	}
	if keys := objectKeys(t, guard.Fake, "Skills/"); len(keys) != 0 {
		t.Errorf("remote objects = %v, want none", keys)
	}
}

func TestPullWithProgressDeleteCancelBeforeDeletes(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	root := makeRoot(t, map[string]string{"a.txt": "alpha", "b.txt": "beta"}, "Skills/")
	plan, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff: %v", err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()

	rec := &eventRecorder{}
	res, err := s.PullWithProgressDelete(cctx, plan, map[string]bool{"a.txt": true, "b.txt": true}, rec.record)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if res.Deleted != 0 || res.Downloaded != 0 || res.Written != 0 || res.Failed != 0 {
		t.Errorf("Result = %+v, want all zero before any delete", res)
	}
	if events := rec.all(); len(events) != 0 {
		t.Errorf("events = %+v, want none when canceled before deletes", events)
	}
	for rel, want := range map[string]string{"a.txt": "alpha", "b.txt": "beta"} {
		if got := readLocal(t, root, rel); got != want {
			t.Errorf("%s = %q, want untouched %q", rel, got, want)
		}
	}
}

func TestPullWithProgressDeleteCancelMidDeletes(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	root := makeRoot(t, map[string]string{"a.txt": "alpha", "b.txt": "beta", "c.txt": "gamma"}, "Skills/")
	plan, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff: %v", err)
	}
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var once sync.Once
	rec := &eventRecorder{}
	res, err := s.PullWithProgressDelete(cctx, plan,
		map[string]bool{"a.txt": true, "b.txt": true, "c.txt": true},
		func(ev ProgressEvent) {
			rec.record(ev)
			once.Do(cancel)
		})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if res.Deleted != 1 || res.Failed != 0 || res.Downloaded != 0 || res.Written != 0 {
		t.Errorf("Result = %+v, want Deleted=1 Failed=0 Downloaded=0 Written=0", res)
	}
	events := rec.all()
	if len(events) != 1 || events[0].RelPath != "a.txt" || events[0].Done != 1 || events[0].Total != 3 || events[0].Err != nil || events[0].Failed != 0 {
		t.Errorf("events = %+v, want one success event for a.txt Done=1 Total=3", events)
	}
	if _, err := os.Stat(filepath.Join(root.LocalPath, "a.txt")); !os.IsNotExist(err) {
		t.Errorf("a.txt stat err = %v, want removed before cancel", err)
	}
	for rel, want := range map[string]string{"b.txt": "beta", "c.txt": "gamma"} {
		if got := readLocal(t, root, rel); got != want {
			t.Errorf("%s = %q, want untouched %q after cancel", rel, got, want)
		}
	}
}

func TestPullWithProgressDeleteFailureContinues(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	root := makeRoot(t, map[string]string{"a.txt": "alpha", "z.txt": "zeta"}, "Skills/")
	// m-dir is a non-empty directory, so os.Remove fails on it and the
	// delete must be recorded as failed while later entries still run.
	writeFiles(t, root.LocalPath, map[string]string{"m-dir/inner.txt": "inner"})
	local := append(scan(t, root), localtree.Entry{
		RelPath: "m-dir",
		SHA256:  strings.Repeat("d", 64),
		Size:    int64(len("inner")),
	})
	plan, err := s.Diff(ctx, root, local)
	if err != nil {
		t.Fatalf("diff: %v", err)
	}
	for _, rel := range []string{"a.txt", "m-dir", "z.txt"} {
		if e := planEntry(t, plan, rel); e.Status != StatusLocalOnly {
			t.Fatalf("%s status = %q, want local-only", rel, e.Status)
		}
	}

	rec := &eventRecorder{}
	res, err := s.PullWithProgressDelete(ctx, plan,
		map[string]bool{"a.txt": true, "m-dir": true, "z.txt": true}, rec.record)
	if err != nil {
		t.Fatalf("PullWithProgressDelete = %v, want nil (delete failures continue)", err)
	}
	if res.Deleted != 2 || res.Failed != 1 || !reflect.DeepEqual(res.FailedPaths, []string{"m-dir"}) {
		t.Errorf("Result = %+v, want Deleted=2 Failed=1 FailedPaths=[m-dir]", res)
	}
	events := rec.all()
	if len(events) != 3 {
		t.Fatalf("events = %+v, want 3 events (2 deletes + 1 failure)", events)
	}
	assertEventDoneSet(t, events, 3)
	byRel := eventsByPath(events)
	if ev := byRel["m-dir"]; ev.Err == nil || ev.Failed != 1 || !strings.Contains(ev.Err.Error(), "delete local-only") {
		t.Errorf("m-dir event = %+v, want delete failure with Failed=1", ev)
	}
	for _, rel := range []string{"a.txt", "z.txt"} {
		if ev, ok := byRel[rel]; !ok || ev.Err != nil {
			t.Errorf("event for %s = %+v (found=%v), want success event (Err nil)", rel, ev, ok)
		}
		if _, err := os.Stat(filepath.Join(root.LocalPath, rel)); !os.IsNotExist(err) {
			t.Errorf("%s stat err = %v, want removed despite m-dir failure", rel, err)
		}
	}
	if ev := byRel["a.txt"]; ev.Done != 1 || ev.Failed != 0 {
		t.Errorf("a.txt event = %+v, want Done=1 Failed=0", ev)
	}
	if ev := byRel["z.txt"]; ev.Done != 3 || ev.Failed != 1 {
		t.Errorf("z.txt event = %+v, want Done=3 Failed=1 (cumulative) after continued delete", ev)
	}
	if got, err := os.ReadFile(filepath.Join(root.LocalPath, "m-dir", "inner.txt")); err != nil || string(got) != "inner" {
		t.Errorf("m-dir/inner.txt = %q, %v; want untouched", string(got), err)
	}
}

func TestPullWithProgressDeleteRejectsTraversalPath(t *testing.T) {
	ctx := context.Background()
	outer := t.TempDir()
	rootDir := filepath.Join(outer, "root")
	if err := os.MkdirAll(rootDir, 0o755); err != nil {
		t.Fatalf("mkdir root: %v", err)
	}
	outside := filepath.Join(outer, "outside.txt")
	if err := os.WriteFile(outside, []byte("keep"), 0o644); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	writeFiles(t, rootDir, map[string]string{"ok.txt": "ok"})
	root := config.Root{Name: "root", LocalPath: rootDir, RemotePrefix: "Skills/"}
	s := NewSyncer(remote.NewFake())
	local := []localtree.Entry{
		{RelPath: "../outside.txt", SHA256: strings.Repeat("e", 64), Size: 4},
		{RelPath: "ok.txt", SHA256: strings.Repeat("f", 64), Size: 2},
	}
	plan, err := s.Diff(ctx, root, local)
	if err != nil {
		t.Fatalf("diff: %v", err)
	}

	rec := &eventRecorder{}
	res, err := s.PullWithProgressDelete(ctx, plan,
		map[string]bool{"../outside.txt": true, "ok.txt": true}, rec.record)
	if err != nil {
		t.Fatalf("PullWithProgressDelete = %v, want nil (rejected path is a per-file failure)", err)
	}
	if res.Deleted != 1 || res.Failed != 1 || !reflect.DeepEqual(res.FailedPaths, []string{"../outside.txt"}) {
		t.Errorf("Result = %+v, want Deleted=1 Failed=1 FailedPaths=[../outside.txt]", res)
	}
	events := rec.all()
	if len(events) != 2 {
		t.Fatalf("events = %+v, want 2 events", events)
	}
	assertEventDoneSet(t, events, 2)
	byRel := eventsByPath(events)
	if ev := byRel["../outside.txt"]; ev.Err == nil || ev.Failed != 1 || !strings.Contains(ev.Err.Error(), "escapes sync root") {
		t.Errorf("traversal event = %+v, want escapes sync root error", ev)
	}
	if got, err := os.ReadFile(outside); err != nil || string(got) != "keep" {
		t.Errorf("outside file = %q, %v; want untouched", string(got), err)
	}
	if _, err := os.Stat(filepath.Join(rootDir, "ok.txt")); !os.IsNotExist(err) {
		t.Errorf("ok.txt stat err = %v, want removed after traversal failure", err)
	}
}

func TestPullWithProgressDeleteUsesLocalPathNotPullLocalPath(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	src := makeRoot(t, map[string]string{"remote.txt": "remote-data"}, "Projects/")
	plan, err := s.Diff(ctx, src, scan(t, src))
	if err != nil {
		t.Fatalf("diff src: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push src: %v", err)
	}

	dstDir := t.TempDir()
	pullDir := t.TempDir()
	writeFiles(t, dstDir, map[string]string{"local-only.txt": "local-copy"})
	writeFiles(t, pullDir, map[string]string{"local-only.txt": "pull-copy"})
	dst := config.Root{Name: "Projects", LocalPath: dstDir, RemotePrefix: "Projects/", PullLocalPath: pullDir}
	plan2, err := s.Diff(ctx, dst, scan(t, dst))
	if err != nil {
		t.Fatalf("diff dst: %v", err)
	}
	if e := planEntry(t, plan2, "local-only.txt"); e.Status != StatusLocalOnly {
		t.Fatalf("local-only.txt status = %q, want local-only", e.Status)
	}

	rec := &eventRecorder{}
	res, err := s.PullWithProgressDelete(ctx, plan2, map[string]bool{"local-only.txt": true}, rec.record)
	if err != nil {
		t.Fatalf("pull: %v", err)
	}
	if res.Downloaded != 1 || res.Written != 1 || res.Deleted != 1 || res.Failed != 0 {
		t.Errorf("Result = %+v, want Downloaded=1 Written=1 Deleted=1 Failed=0", res)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "local-only.txt")); !os.IsNotExist(err) {
		t.Errorf("LocalPath local-only.txt stat err = %v, want removed from LocalPath", err)
	}
	if got, err := os.ReadFile(filepath.Join(pullDir, "local-only.txt")); err != nil || string(got) != "pull-copy" {
		t.Errorf("PullLocalPath local-only.txt = %q, %v; want untouched pull-copy", string(got), err)
	}
	if got, err := os.ReadFile(filepath.Join(pullDir, "remote.txt")); err != nil || string(got) != "remote-data" {
		t.Errorf("PullLocalPath remote.txt = %q, %v; want remote-data", string(got), err)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "remote.txt")); !os.IsNotExist(err) {
		t.Errorf("LocalPath remote.txt stat err = %v, want download written only under PullLocalPath", err)
	}
	events := rec.all()
	if len(events) != 2 {
		t.Fatalf("events = %+v, want 2 events", events)
	}
	assertEventDoneSet(t, events, 2)
}

func TestPullWithProgressDeletePrunesEmptyDirsNotRoot(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	root := makeRoot(t, map[string]string{
		"deep/nested/gone.txt": "gone",
		"deep/keep.txt":        "keep",
		"only/inner/x.txt":     "x",
	}, "Skills/")
	plan, err := s.Diff(ctx, root, scan(t, root))
	if err != nil {
		t.Fatalf("diff: %v", err)
	}

	rec := &eventRecorder{}
	res, err := s.PullWithProgressDelete(ctx, plan,
		map[string]bool{"deep/nested/gone.txt": true, "only/inner/x.txt": true}, rec.record)
	if err != nil {
		t.Fatalf("pull: %v", err)
	}
	if res.Deleted != 2 || res.Downloaded != 0 || res.Written != 0 || res.Failed != 0 {
		t.Errorf("Result = %+v, want Deleted=2 Downloaded=0 Written=0 Failed=0", res)
	}
	events := rec.all()
	if len(events) != 2 {
		t.Fatalf("events = %+v, want 2 delete events", events)
	}
	assertEventDoneSet(t, events, 2)
	if _, err := os.Stat(filepath.Join(root.LocalPath, "deep", "nested")); !os.IsNotExist(err) {
		t.Errorf("deep/nested stat err = %v, want pruned", err)
	}
	if _, err := os.Stat(filepath.Join(root.LocalPath, "only")); !os.IsNotExist(err) {
		t.Errorf("only stat err = %v, want pruned", err)
	}
	if got := readLocal(t, root, "deep/keep.txt"); got != "keep" {
		t.Errorf("deep/keep.txt = %q, want keep (non-empty dir must not be removed)", got)
	}
	if info, err := os.Stat(root.LocalPath); err != nil || !info.IsDir() {
		t.Errorf("root dir = %v, %v; want existing directory", info, err)
	}
	entries := scan(t, root)
	if len(entries) != 1 || entries[0].RelPath != "deep/keep.txt" {
		t.Errorf("remaining scan = %+v, want only deep/keep.txt", entries)
	}
}

func TestPullWithProgressAndLegacyPreserveLocalOnly(t *testing.T) {
	ctx := context.Background()
	fake := remote.NewFake()
	s := NewSyncer(fake)
	src := makeRoot(t, map[string]string{"remote.txt": "remote-data"}, "Skills/")
	plan, err := s.Diff(ctx, src, scan(t, src))
	if err != nil {
		t.Fatalf("diff src: %v", err)
	}
	if _, err := s.Push(ctx, plan); err != nil {
		t.Fatalf("push src: %v", err)
	}
	dstDir := t.TempDir()
	writeFiles(t, dstDir, map[string]string{"local-only.txt": "keep-local"})
	dst := config.Root{Name: "skills", LocalPath: dstDir, RemotePrefix: "Skills/"}
	plan2, err := s.Diff(ctx, dst, scan(t, dst))
	if err != nil {
		t.Fatalf("diff dst: %v", err)
	}

	// PullWithProgress (nil deletes) downloads remote.txt only; the
	// local-only file is not actionable and Total excludes it.
	rec := &eventRecorder{}
	res, err := s.PullWithProgress(ctx, plan2, rec.record)
	if err != nil {
		t.Fatalf("PullWithProgress: %v", err)
	}
	if res.Downloaded != 1 || res.Written != 1 || res.Deleted != 0 || res.Failed != 0 {
		t.Errorf("PullWithProgress Result = %+v, want Downloaded=1 Written=1 Deleted=0", res)
	}
	events := rec.all()
	if len(events) != 1 || events[0].RelPath != "remote.txt" || events[0].Total != 1 || events[0].Done != 1 {
		t.Errorf("PullWithProgress events = %+v, want one event for remote.txt (Total=1)", events)
	}
	if got := readLocal(t, dst, "local-only.txt"); got != "keep-local" {
		t.Errorf("local-only.txt = %q, want kept after PullWithProgress", got)
	}

	plan3, err := s.Diff(ctx, dst, scan(t, dst))
	if err != nil {
		t.Fatalf("diff after pull: %v", err)
	}
	if e := planEntry(t, plan3, "local-only.txt"); e.Status != StatusLocalOnly {
		t.Fatalf("local-only.txt status = %q, want local-only", e.Status)
	}
	if e := planEntry(t, plan3, "remote.txt"); e.Status != StatusSynced {
		t.Fatalf("remote.txt status = %q, want synced", e.Status)
	}

	// PullWithProgressDelete with nil deletes never removes local-only.
	res, err = s.PullWithProgressDelete(ctx, plan3, nil, nil)
	if err != nil || res.Downloaded != 0 || res.Deleted != 0 || res.Failed != 0 {
		t.Fatalf("PullWithProgressDelete nil deletes = %+v, err=%v; want nothing to do and no deletes", res, err)
	}
	if got := readLocal(t, dst, "local-only.txt"); got != "keep-local" {
		t.Errorf("local-only.txt = %q, want kept after nil-delete PullWithProgressDelete", got)
	}

	// Legacy Pull keeps its behavior and never deletes local-only files.
	res, err = s.Pull(ctx, plan3)
	if err != nil || res.Downloaded != 0 || res.Deleted != 0 {
		t.Fatalf("legacy Pull = %+v, err=%v; want nothing to do and no deletes", res, err)
	}
	if got := readLocal(t, dst, "local-only.txt"); got != "keep-local" {
		t.Errorf("local-only.txt = %q, want kept after legacy Pull", got)
	}
}
