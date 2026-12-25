// Tests for Diff/Push/Pull against remote.Fake in temp dirs.
package syncengine

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"storage-cf/internal/config"
	"storage-cf/internal/localtree"
	"storage-cf/internal/remote"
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
