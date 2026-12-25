package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"storage-cf/internal/config"
	"storage-cf/internal/customcfg"
	"storage-cf/internal/localtree"
	"storage-cf/internal/remote"
	"storage-cf/internal/syncengine"
	"storage-cf/internal/tuishell"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func customEntry(title, pathTarget, pullPath string) customcfg.Entry {
	e := customcfg.Entry{Title: title}
	e.Config.PathTarget = pathTarget
	e.Config.PullPath = pullPath
	return e
}

// setupBackend builds the real backend exactly like main does, but over
// temp roots and a fake remote. No network, no real home directory.
func setupBackend(t *testing.T) (*backend, *syncengine.Syncer, string, []config.Root) {
	t.Helper()
	home := t.TempDir()
	skillsLocal := filepath.Join(home, "skillsdata")
	writeTestFile(t, filepath.Join(skillsLocal, "a.txt"), "aaa")
	writeTestFile(t, filepath.Join(skillsLocal, "sub", "b.txt"), "bbb")
	configLocal := filepath.Join(home, "cfgdata")
	writeTestFile(t, filepath.Join(configLocal, "c.txt"), "ccc")
	projLocal := filepath.Join(home, "projdata")
	writeTestFile(t, filepath.Join(projLocal, "p.txt"), "ppp")
	file := &customcfg.File{Custom: []customcfg.Entry{
		customEntry("Projects", filepath.ToSlash(projLocal), ""),
		customEntry("SecretBox", "", ""),
		customEntry("Missing", "~/nope-missing-xyz", ""),
	}}
	resolved := customcfg.Resolve(file, home, []string{"Skills", "Config"})
	builtin := []config.Root{
		{Name: "skills", LocalPath: skillsLocal, RemotePrefix: "Skills/"},
		{Name: "config", LocalPath: configLocal, RemotePrefix: "Config/"},
	}
	roots, entries := assembleRoots(builtin, resolved, home)
	syncer := syncengine.NewSyncer(remote.NewFake())
	cfg := &config.Config{AccessKeyID: "dummy-access", SecretAccessKey: "dummy-secret", BucketName: "dummy-bucket", AccountID: "dummy-account"}
	b := newBackend(syncer, roots, entries, home, cfg)
	return b, syncer, home, roots
}

func TestBackendHomeEntriesOrderAndDisabled(t *testing.T) {
	b, _, _, _ := setupBackend(t)
	data, err := b.Home(context.Background())
	if err != nil {
		t.Fatalf("Home: %v", err)
	}
	if !data.Connected {
		t.Error("Connected = false, want true")
	}
	if data.UserName == "" {
		t.Error("UserName empty")
	}
	if !data.LastSync.IsZero() {
		t.Errorf("LastSync = %v, want zero", data.LastSync)
	}
	wantTitles := []string{"Skills", "Config", "Projects", "SecretBox", "Missing"}
	wantIdx := []int{0, 1, 2, -1, -1}
	wantPaths := []string{"~/skillsdata", "~/cfgdata", "~/projdata", "(no path set)", "~/nope-missing-xyz"}
	if len(data.Entries) != len(wantTitles) {
		t.Fatalf("Entries = %+v, want %d", data.Entries, len(wantTitles))
	}
	for i, e := range data.Entries {
		if e.Title != wantTitles[i] || e.RootIndex != wantIdx[i] || e.DisplayPath != wantPaths[i] {
			t.Errorf("entry %d = %+v, want title=%s rootIdx=%d path=%s", i, e, wantTitles[i], wantIdx[i], wantPaths[i])
		}
	}
	if got := data.Entries[3].DisabledReason; got != "PathTarget not set — cannot open" {
		t.Errorf("SecretBox DisabledReason = %q", got)
	}
	if got := data.Entries[2].Note; got != "pullPath not set — using ~/Projects" {
		t.Errorf("Projects Note = %q", got)
	}
}

func TestBackendPlanDTOMatchesDiff(t *testing.T) {
	b, syncer, _, roots := setupBackend(t)
	ctx := context.Background()
	local, err := localtree.Scan(roots[0])
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	exp, err := syncer.Diff(ctx, roots[0], local)
	if err != nil {
		t.Fatalf("diff: %v", err)
	}
	got, err := b.Plan(ctx, 0)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if len(got) != len(exp.Entries) {
		t.Fatalf("Plan DTOs = %d, want %d", len(got), len(exp.Entries))
	}
	for i, e := range exp.Entries {
		d := got[i]
		if d.RelPath != e.RelPath || d.LocalSize != e.LocalSize || d.RemoteSize != e.RemoteSize || d.RemoteMissing != e.RemoteObjectMissing {
			t.Errorf("entry %d = %+v, want %+v", i, d, e)
		}
		if e.Status == syncengine.StatusLocalOnly && d.Status != tuishell.StatusLocalOnly {
			t.Errorf("entry %d status = %v, want local-only", i, d.Status)
		}
	}
}

func TestBackendPushSubsetOnlyListedFile(t *testing.T) {
	b, syncer, _, roots := setupBackend(t)
	ctx := context.Background()

	// Full push first so a.txt and sub/b.txt are synced in the manifest.
	res, err := b.Push(ctx, 0, []string{"a.txt", "sub/b.txt"}, nil)
	if err != nil {
		t.Fatalf("Push full: %v", err)
	}
	if res.Uploaded != 2 {
		t.Fatalf("full Push Uploaded = %d, want 2", res.Uploaded)
	}
	before, err := syncer.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("manifest before: %v", err)
	}
	var beforeA, beforeB syncengine.ManifestEntry
	for _, f := range before.Files {
		switch f.Path {
		case "a.txt":
			beforeA = f
		case "sub/b.txt":
			beforeB = f
		}
	}
	if beforeA.SHA256 == "" || beforeB.SHA256 == "" {
		t.Fatalf("manifest before = %+v, want a.txt and sub/b.txt", before.Files)
	}

	// a.txt now differs (selected); c.txt is new but unselected.
	writeTestFile(t, filepath.Join(roots[0].LocalPath, "a.txt"), "aaa-v2")
	writeTestFile(t, filepath.Join(roots[0].LocalPath, "c.txt"), "ccc-new")

	var events []tuishell.ProgressDTO
	res, err = b.Push(ctx, 0, []string{"a.txt"}, func(d tuishell.ProgressDTO) { events = append(events, d) })
	if err != nil {
		t.Fatalf("Push subset: %v", err)
	}
	if res.Uploaded != 1 {
		t.Errorf("Uploaded = %d, want 1", res.Uploaded)
	}
	if len(events) != 1 || events[0].RelPath != "a.txt" || events[0].Done != 1 || events[0].Total != 1 {
		t.Errorf("progress events = %+v, want one event for a.txt 1/1", events)
	}

	// Manifest is built from the full plan: selected a.txt updated,
	// unselected-but-synced sub/b.txt preserved, unselected c.txt absent.
	manifest, err := syncer.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("manifest: %v", err)
	}
	if len(manifest.Files) != 2 {
		t.Fatalf("manifest files = %+v, want a.txt and sub/b.txt only", manifest.Files)
	}
	for _, f := range manifest.Files {
		switch f.Path {
		case "a.txt":
			if f.SHA256 == beforeA.SHA256 || f.Size != beforeA.Size+3 {
				t.Errorf("manifest a.txt = %+v, want updated entry (before %+v)", f, beforeA)
			}
		case "sub/b.txt":
			if f.SHA256 != beforeB.SHA256 || f.Size != beforeB.Size {
				t.Errorf("manifest sub/b.txt = %+v, want preserved %+v", f, beforeB)
			}
		default:
			t.Errorf("manifest contains unexpected %q (unselected c.txt must stay out)", f.Path)
		}
	}

	planDTOs, err := b.Plan(ctx, 0)
	if err != nil {
		t.Fatalf("Plan after subset push: %v", err)
	}
	byPath := make(map[string]tuishell.EntryDTO, len(planDTOs))
	for _, d := range planDTOs {
		byPath[d.RelPath] = d
	}
	if d, ok := byPath["a.txt"]; !ok || d.Status != tuishell.StatusSynced {
		t.Errorf("Plan a.txt = %+v (found=%v), want synced", d, ok)
	}
	if d, ok := byPath["sub/b.txt"]; !ok || d.Status != tuishell.StatusSynced {
		t.Errorf("Plan sub/b.txt = %+v (found=%v), want synced (preserved)", d, ok)
	}
	if d, ok := byPath["c.txt"]; !ok || d.Status != tuishell.StatusLocalOnly {
		t.Errorf("Plan c.txt = %+v (found=%v), want local-only (unselected)", d, ok)
	}
}

// listStubRemote delegates List to listFn so Home probe scenarios can be
// scripted per prefix; everything else goes to the embedded fake.
type listStubRemote struct {
	*remote.Fake
	listFn func(prefix string) ([]remote.Object, error)
}

func (s *listStubRemote) List(ctx context.Context, prefix string) ([]remote.Object, error) {
	if s.listFn != nil {
		return s.listFn(prefix)
	}
	return s.Fake.List(ctx, prefix)
}

func setupBackendWithRemote(t *testing.T, rem remote.Remote) *backend {
	t.Helper()
	b, syncer, _, _ := setupBackend(t)
	syncer.Remote = rem
	return b
}

var (
	homeT1 = time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	homeT2 = time.Date(2026, 1, 2, 11, 30, 0, 0, time.UTC)
)

// (ก) Connected, two roots have manifests at different times: LastSync is
// the later UpdatedAt, exactly.
func TestBackendHomeProbeLastSyncIsMaxManifestTime(t *testing.T) {
	stub := &listStubRemote{Fake: remote.NewFake(), listFn: func(prefix string) ([]remote.Object, error) {
		switch prefix {
		case "Skills/manifest.json":
			return []remote.Object{{Key: prefix, Size: 10, UpdatedAt: homeT1}}, nil
		case "Config/manifest.json":
			return []remote.Object{{Key: prefix, Size: 10, UpdatedAt: homeT2}}, nil
		default:
			return nil, nil
		}
	}}
	b := setupBackendWithRemote(t, stub)
	data, err := b.Home(context.Background())
	if err != nil {
		t.Fatalf("Home: %v", err)
	}
	if !data.Connected {
		t.Error("Connected = false, want true")
	}
	if !data.LastSync.Equal(homeT2) {
		t.Errorf("LastSync = %v, want %v (max manifest UpdatedAt)", data.LastSync, homeT2)
	}
}

// (ข) List always fails: disconnected, zero LastSync, and Home itself
// returns a nil error (probe failure is data, never raw error text).
func TestBackendHomeProbeFailureIsDisconnectedNotError(t *testing.T) {
	stub := &listStubRemote{Fake: remote.NewFake(), listFn: func(prefix string) ([]remote.Object, error) {
		return nil, errors.New("dial boom-secret-endpoint")
	}}
	b := setupBackendWithRemote(t, stub)
	data, err := b.Home(context.Background())
	if err != nil {
		t.Fatalf("Home error = %v, want nil (probe failure must not be fatal)", err)
	}
	if data.Connected {
		t.Error("Connected = true, want false")
	}
	if !data.LastSync.IsZero() {
		t.Errorf("LastSync = %v, want zero", data.LastSync)
	}
	if strings.Contains(fmt.Sprintf("%+v", data), "boom-secret-endpoint") {
		t.Errorf("HomeData leaks probe error text: %+v", data)
	}
}

// (ค) Connected but never pushed (empty listings): connected, zero LastSync.
func TestBackendHomeProbeConnectedNeverPushed(t *testing.T) {
	stub := &listStubRemote{Fake: remote.NewFake(), listFn: func(prefix string) ([]remote.Object, error) {
		return nil, nil
	}}
	b := setupBackendWithRemote(t, stub)
	data, err := b.Home(context.Background())
	if err != nil {
		t.Fatalf("Home: %v", err)
	}
	if !data.Connected {
		t.Error("Connected = false, want true (empty list still means reachable)")
	}
	if !data.LastSync.IsZero() {
		t.Errorf("LastSync = %v, want zero (no manifest found)", data.LastSync)
	}
}

// (ง) First root probes fine with a manifest; a later root errors: still
// connected, LastSync from the first root, no fatal error.
func TestBackendHomeProbeLaterRootErrorKeepsConnected(t *testing.T) {
	stub := &listStubRemote{Fake: remote.NewFake(), listFn: func(prefix string) ([]remote.Object, error) {
		if prefix == "Skills/manifest.json" {
			return []remote.Object{{Key: prefix, Size: 10, UpdatedAt: homeT1}}, nil
		}
		return nil, errors.New("later root boom")
	}}
	b := setupBackendWithRemote(t, stub)
	data, err := b.Home(context.Background())
	if err != nil {
		t.Fatalf("Home: %v", err)
	}
	if !data.Connected {
		t.Error("Connected = false, want true (first root succeeded)")
	}
	if !data.LastSync.Equal(homeT1) {
		t.Errorf("LastSync = %v, want %v (first root manifest)", data.LastSync, homeT1)
	}
}

// No enabled roots: disconnected without calling the remote at all.
func TestBackendHomeNoRootsSkipsProbe(t *testing.T) {
	calls := 0
	stub := &listStubRemote{Fake: remote.NewFake(), listFn: func(prefix string) ([]remote.Object, error) {
		calls++
		return []remote.Object{{Key: prefix, UpdatedAt: homeT2}}, nil
	}}
	b := setupBackendWithRemote(t, stub)
	b.roots = nil
	data, err := b.Home(context.Background())
	if err != nil {
		t.Fatalf("Home: %v", err)
	}
	if data.Connected {
		t.Error("Connected = true, want false (no enabled roots)")
	}
	if !data.LastSync.IsZero() {
		t.Errorf("LastSync = %v, want zero", data.LastSync)
	}
	if calls != 0 {
		t.Errorf("remote List called %d times, want 0 when no enabled roots", calls)
	}
}

func TestBackendPlanErrorSanitized(t *testing.T) {
	b, _, home, roots := setupBackend(t)
	b.roots = append([]config.Root(nil), roots...)
	b.roots[0].LocalPath = filepath.Join(home, "missing-dir")
	_, err := b.Plan(context.Background(), 0)
	if err == nil {
		t.Fatal("Plan on missing root: want error")
	}
	for _, secret := range []string{"dummy-secret", "dummy-access", "dummy-bucket", "dummy-account", "r2.cloudflarestorage.com"} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("error leaks %q: %v", secret, err)
		}
	}
}
