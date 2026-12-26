package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"r2-sync/internal/config"
	"r2-sync/internal/customcfg"
	"r2-sync/internal/localtree"
	"r2-sync/internal/remote"
	"r2-sync/internal/syncengine"
	"r2-sync/internal/tuishell"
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
	policy, err := customcfg.ResolveShare(file)
	if err != nil {
		t.Fatalf("ResolveShare: %v", err)
	}
	b := newBackend(syncer, roots, entries, cfg, filepath.Join(home, ".env"), policy, "")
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
	res, err := b.Push(ctx, 0, []string{"a.txt", "sub/b.txt"}, nil, nil)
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
	res, err = b.Push(ctx, 0, []string{"a.txt"}, nil, func(d tuishell.ProgressDTO) { events = append(events, d) })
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

const (
	setupValidAccess  = "test-access-123"
	setupValidSecret  = "testSecret+-=_/xyz123"
	setupValidBucket  = "test-bucket-1"
	setupValidAccount = "0123456789abcdef0123456789abcdef"
)

func clearR2Env(t *testing.T) {
	t.Helper()
	for _, key := range []string{config.KeyAccessKeyID, config.KeySecretAccessKey, config.KeyBucketName, "R2_BUGET_NAME", config.KeyAccountID} {
		t.Setenv(key, "")
	}
}

// setupBackendForSetup builds a backend over the usual temp roots but with
// the given cfg/envPath and a nil remote, like main would before setup.
func setupBackendForSetup(t *testing.T, cfg *config.Config, envPath string) *backend {
	t.Helper()
	b, _, _, _ := setupBackend(t)
	b.cfg = cfg
	b.envPath = envPath
	b.syncer = syncengine.NewSyncer(nil)
	return b
}

func validSetupValues() map[string]string {
	return map[string]string{
		config.KeyAccessKeyID:     setupValidAccess,
		config.KeySecretAccessKey: setupValidSecret,
		config.KeyBucketName:      setupValidBucket,
		config.KeyAccountID:       setupValidAccount,
	}
}

// (ก) Configขาด secret+account (LoadPartial จาก .env temp, syncer=NewSyncer(nil)):
// Home ต้องบอก setup-needed โดยไม่ probe, Plan/Push/Pull กันไว้, Setup prefill เฉพาะ non-secret.
func TestBackendHomeSetupNeededWhenConfigIncomplete(t *testing.T) {
	clearR2Env(t)
	envPath := filepath.Join(t.TempDir(), ".env")
	writeTestFile(t, envPath, "R2_ACCESS_KEY_ID=present-access-123\nR2_BUCKET_NAME=present-bucket-1\n")
	partial, err := config.LoadPartial(envPath)
	if err != nil {
		t.Fatalf("LoadPartial: %v", err)
	}
	wantMissing := []string{config.KeySecretAccessKey, config.KeyAccountID}
	if got := partial.Missing(); !slices.Equal(got, wantMissing) {
		t.Fatalf("partial.Missing() = %v, want %v", got, wantMissing)
	}
	b := setupBackendForSetup(t, partial, envPath)
	ctx := context.Background()

	data, err := b.Home(ctx)
	if err != nil {
		t.Fatalf("Home: %v", err)
	}
	if data.Connected {
		t.Error("Home Connected = true, want false when setup needed")
	}
	if !data.SetupNeeded {
		t.Error("Home SetupNeeded = false, want true")
	}
	if !slices.Equal(data.Missing, wantMissing) {
		t.Errorf("Home Missing = %v, want %v", data.Missing, wantMissing)
	}
	if len(data.Entries) == 0 {
		t.Error("Home Entries empty, want entries as before")
	}

	if _, err := b.Plan(ctx, 0); err == nil || err.Error() != "R2 not configured" {
		t.Errorf("Plan error = %v, want %q", err, "R2 not configured")
	}
	if _, err := b.Push(ctx, 0, []string{"a.txt"}, nil, nil); err == nil || err.Error() != "R2 not configured" {
		t.Errorf("Push error = %v, want %q", err, "R2 not configured")
	}
	if _, err := b.Pull(ctx, 0, []string{"a.txt"}, nil, nil); err == nil || err.Error() != "R2 not configured" {
		t.Errorf("Pull error = %v, want %q", err, "R2 not configured")
	}

	setup, err := b.Setup(ctx)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if !slices.Equal(setup.Missing, wantMissing) {
		t.Errorf("Setup Missing = %v, want %v", setup.Missing, wantMissing)
	}
	wantKeys := []string{config.KeyAccessKeyID, config.KeySecretAccessKey, config.KeyBucketName, config.KeyAccountID}
	wantValues := map[string]string{
		config.KeyAccessKeyID:     "present-access-123",
		config.KeySecretAccessKey: "",
		config.KeyBucketName:      "present-bucket-1",
		config.KeyAccountID:       "",
	}
	if len(setup.Fields) != len(wantKeys) {
		t.Fatalf("Setup Fields = %+v, want %d", setup.Fields, len(wantKeys))
	}
	for i, f := range setup.Fields {
		if f.Key != wantKeys[i] {
			t.Errorf("field %d Key = %q, want %q", i, f.Key, wantKeys[i])
		}
		if f.Value != wantValues[f.Key] {
			t.Errorf("field %s Value = %q, want %q", f.Key, f.Value, wantValues[f.Key])
		}
		if !f.Required {
			t.Errorf("field %s Required = false, want true", f.Key)
		}
		wantMasked := f.Key == config.KeySecretAccessKey
		if f.Masked != wantMasked {
			t.Errorf("field %s Masked = %v, want %v", f.Key, f.Masked, wantMasked)
		}
	}

	// No probe while setup is needed, even with a remote present.
	calls := 0
	b.syncer.Remote = &listStubRemote{Fake: remote.NewFake(), listFn: func(prefix string) ([]remote.Object, error) {
		calls++
		return nil, nil
	}}
	if _, err := b.Home(ctx); err != nil {
		t.Fatalf("Home with stub remote: %v", err)
	}
	if calls != 0 {
		t.Errorf("remote List called %d times, want 0 while setup needed", calls)
	}
}

// (ข) SaveSetup กรอกครบลง temp envPath ที่ยังไม่มีไฟล์: .env เกิดใหม่ 4 key,
// secret ตรงที่กรอก, Home หลังบันทึกไม่ setup-needed แล้ว.
func TestBackendSaveSetupWritesEnvAndReloads(t *testing.T) {
	clearR2Env(t)
	envPath := filepath.Join(t.TempDir(), ".env")
	b := setupBackendForSetup(t, nil, envPath)
	ctx := context.Background()

	if err := b.SaveSetup(ctx, validSetupValues()); err != nil {
		t.Fatalf("SaveSetup: %v", err)
	}
	if b.cfg == nil || b.cfg.SecretAccessKey != setupValidSecret {
		t.Fatalf("after SaveSetup cfg secret mismatch: %s", b.cfg.String())
	}
	if _, ok := b.syncer.Remote.(*remote.R2); !ok {
		t.Fatalf("after SaveSetup Remote = %T, want *remote.R2 from NewR2", b.syncer.Remote)
	}

	content, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatalf("read written env: %v", err)
	}
	for key, val := range validSetupValues() {
		if !strings.Contains(string(content), key+"="+val+"\n") {
			t.Errorf("written env missing %s=<submitted value>", key)
		}
	}
	if got := len(strings.Fields(string(content))); got != 4 {
		t.Errorf("written env has %d fields, want 4 keys:\n%s", got, content)
	}
	reloaded, err := config.LoadPartial(envPath)
	if err != nil {
		t.Fatalf("LoadPartial(written): %v", err)
	}
	if reloaded.SecretAccessKey != setupValidSecret || reloaded.AccessKeyID != setupValidAccess || reloaded.BucketName != setupValidBucket || reloaded.AccountID != setupValidAccount {
		t.Errorf("reloaded config mismatch: %s", reloaded.String())
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(envPath)
		if err != nil {
			t.Fatalf("stat written env: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("written env perm = %o, want 600", perm)
		}
	}

	// SaveSetup replaced Remote with a real R2 adapter (NewR2 constructor
	// does no I/O). Swap in Fake before Home so the probe never touches
	// the real network in tests.
	b.syncer.Remote = remote.NewFake()
	data, err := b.Home(ctx)
	if err != nil {
		t.Fatalf("Home after SaveSetup: %v", err)
	}
	if data.SetupNeeded {
		t.Error("Home SetupNeeded = true after SaveSetup, want false")
	}
	if len(data.Missing) != 0 {
		t.Errorf("Home Missing = %v after SaveSetup, want empty", data.Missing)
	}
	if !data.Connected {
		t.Error("Home Connected = false after SaveSetup with Fake, want true")
	}
}

// (ค) SaveSetup ส่ง secret ว่าง (มีแต่ช่องว่าง) ตอนมี secret เดิม: ค่าเดิมคงอยู่.
func TestBackendSaveSetupEmptySecretKeepsExisting(t *testing.T) {
	clearR2Env(t)
	envPath := filepath.Join(t.TempDir(), ".env")
	existing := &config.Config{
		AccessKeyID:     "existing-access-123",
		SecretAccessKey: "existingSecret+-=_/123",
		BucketName:      "existing-bucket-1",
		AccountID:       setupValidAccount,
	}
	b := setupBackendForSetup(t, existing, envPath)
	values := validSetupValues()
	values[config.KeySecretAccessKey] = "   "
	if err := b.SaveSetup(context.Background(), values); err != nil {
		t.Fatalf("SaveSetup: %v", err)
	}
	if b.cfg.SecretAccessKey != existing.SecretAccessKey {
		t.Errorf("cfg secret changed from existing after empty submit")
	}
	reloaded, err := config.LoadPartial(envPath)
	if err != nil {
		t.Fatalf("LoadPartial(written): %v", err)
	}
	if reloaded.SecretAccessKey != existing.SecretAccessKey {
		t.Errorf("written secret not the existing value")
	}
	if reloaded.AccessKeyID != setupValidAccess {
		t.Errorf("written access = %q, want submitted %q", reloaded.AccessKeyID, setupValidAccess)
	}
}

// (ง) SaveSetup account hex ผิด: error ชื่อ ACCOUNT_ID และไฟล์เดิมไม่ถูกเขียนทับ.
func TestBackendSaveSetupInvalidAccountDoesNotOverwrite(t *testing.T) {
	clearR2Env(t)
	envPath := filepath.Join(t.TempDir(), ".env")
	before := "R2_ACCESS_KEY_ID=old-access\nR2_SECRET_ACCESS_KEY=old-secret\nR2_BUCKET_NAME=old-bucket\nACCOUNT_ID=" + setupValidAccount + "\n"
	writeTestFile(t, envPath, before)
	existing := &config.Config{AccessKeyID: "old-access", SecretAccessKey: "old-secret", BucketName: "old-bucket", AccountID: setupValidAccount}
	b := setupBackendForSetup(t, existing, envPath)

	values := validSetupValues()
	values[config.KeyAccountID] = "not-hex-account"
	err := b.SaveSetup(context.Background(), values)
	if err == nil {
		t.Fatal("SaveSetup with bad account: want error, got nil")
	}
	if !strings.HasPrefix(err.Error(), config.KeyAccountID+":") {
		t.Errorf("SaveSetup error = %q, want ACCOUNT_ID prefix", err.Error())
	}
	if !strings.Contains(err.Error(), "must be 32 hex characters") {
		t.Errorf("SaveSetup error = %q, want hex message", err.Error())
	}
	if strings.Contains(err.Error(), "not-hex-account") {
		t.Errorf("SaveSetup error leaks submitted value: %q", err.Error())
	}
	after, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatalf("read env after rejected SaveSetup: %v", err)
	}
	if string(after) != before {
		t.Errorf("env file overwritten by rejected SaveSetup:\nbefore:%q\nafter:%q", before, after)
	}
	if b.cfg.AccountID != setupValidAccount {
		t.Errorf("cfg changed after rejected SaveSetup")
	}
}

// (จ) SaveSetup ขาด key ที่ไม่กรอกเลย: error ชื่อ key แรกที่ขาดตาม canonical.
func TestBackendSaveSetupMissingKeyErrorOrder(t *testing.T) {
	t.Run("access is first canonical missing", func(t *testing.T) {
		clearR2Env(t)
		envPath := filepath.Join(t.TempDir(), ".env")
		b := setupBackendForSetup(t, nil, envPath)
		values := map[string]string{
			config.KeyBucketName: setupValidBucket,
			config.KeyAccountID:  setupValidAccount,
		}
		err := b.SaveSetup(context.Background(), values)
		if err == nil || err.Error() != config.KeyAccessKeyID+": must not be empty" {
			t.Fatalf("SaveSetup error = %v, want first canonical missing key", err)
		}
	})
	t.Run("account is first missing after earlier keys supplied", func(t *testing.T) {
		clearR2Env(t)
		envPath := filepath.Join(t.TempDir(), ".env")
		b := setupBackendForSetup(t, nil, envPath)
		values := map[string]string{
			config.KeyAccessKeyID:     setupValidAccess,
			config.KeySecretAccessKey: setupValidSecret,
			config.KeyBucketName:      setupValidBucket,
		}
		err := b.SaveSetup(context.Background(), values)
		if err == nil || err.Error() != config.KeyAccountID+": must not be empty" {
			t.Fatalf("SaveSetup error = %v, want ACCOUNT_ID missing", err)
		}
		if _, statErr := os.Stat(envPath); !os.IsNotExist(statErr) {
			t.Errorf("env file created after rejected SaveSetup (stat err = %v)", statErr)
		}
	})
}

func TestBackendShareAndDeleteShare(t *testing.T) {
	b, _, home, _ := setupBackend(t)
	path := filepath.Join(home, "toshare.txt")
	writeTestFile(t, path, "hello share")

	var events []tuishell.ShareProgressDTO
	res, err := b.Share(context.Background(), path, time.Hour, func(d tuishell.ShareProgressDTO) {
		events = append(events, d)
	})
	if err != nil {
		t.Fatalf("Share: %v", err)
	}
	if !strings.HasPrefix(res.Key, "Share/") || !strings.HasSuffix(res.Key, "/toshare.txt") {
		t.Errorf("Key = %q, want Share/<id>/toshare.txt", res.Key)
	}
	if res.URL == "" || res.Files != 1 || res.Bytes != int64(len("hello share")) {
		t.Errorf("result = %+v, want fake presigned URL for exactly this file", res)
	}
	if len(events) != 1 || events[0].Done != 1 || events[0].Total != 1 {
		t.Errorf("progress events = %+v, want one 1/1 event", events)
	}
	if err := b.DeleteShare(context.Background(), res.Key); err != nil {
		t.Errorf("DeleteShare(result key): %v", err)
	}
	if err := b.DeleteShare(context.Background(), "Skills/a.txt"); err == nil {
		t.Error("DeleteShare(non-share key) = nil, want refusal")
	}

	// Missing config guards both operations before any remote work.
	b.cfg = nil
	if _, err := b.Share(context.Background(), path, time.Hour, nil); err == nil || err.Error() != "R2 not configured" {
		t.Errorf("Share without config = %v, want R2 not configured", err)
	}
	if err := b.DeleteShare(context.Background(), res.Key); err == nil || err.Error() != "R2 not configured" {
		t.Errorf("DeleteShare without config = %v, want R2 not configured", err)
	}
}

func TestBackendPushWithDeletesRemovesRemoteOnly(t *testing.T) {
	b, syncer, _, roots := setupBackend(t)
	ctx := context.Background()
	fake, ok := syncer.Remote.(*remote.Fake)
	if !ok {
		t.Fatalf("syncer.Remote = %T, want *remote.Fake", syncer.Remote)
	}

	res, err := b.Push(ctx, 0, []string{"a.txt", "sub/b.txt"}, nil, nil)
	if err != nil {
		t.Fatalf("initial Push: %v", err)
	}
	if res.Uploaded != 2 || res.Deleted != 0 {
		t.Fatalf("initial Push result = %+v, want Uploaded=2 Deleted=0", res)
	}
	before, err := syncer.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	var bEntry syncengine.ManifestEntry
	for _, f := range before.Files {
		if f.Path == "sub/b.txt" {
			bEntry = f
		}
	}
	if bEntry.SHA256 == "" {
		t.Fatalf("manifest before delete missing sub/b.txt: %+v", before.Files)
	}

	if err := os.Remove(filepath.Join(roots[0].LocalPath, "sub", "b.txt")); err != nil {
		t.Fatalf("remove local sub/b.txt: %v", err)
	}

	// Whitespace and empty delete entries are trimmed/ignored; a.txt is
	// synced, so listing it in deletes must be ignored by the engine.
	var events []tuishell.ProgressDTO
	res, err = b.Push(ctx, 0, nil, []string{" sub/b.txt ", "", "   ", "a.txt"}, func(d tuishell.ProgressDTO) {
		events = append(events, d)
	})
	if err != nil {
		t.Fatalf("Push with deletes: %v", err)
	}
	if res.Deleted != 1 || res.Uploaded != 0 || res.Failed != 0 {
		t.Errorf("Push result = %+v, want Deleted=1 Uploaded=0 Failed=0", res)
	}
	if len(events) != 1 || events[0].RelPath != "sub/b.txt" || events[0].Done != 1 || events[0].Total != 1 || events[0].Failed != 0 || events[0].Err != "" {
		t.Errorf("events = %+v, want one success event for sub/b.txt", events)
	}

	after, err := syncer.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("load manifest after delete: %v", err)
	}
	if len(after.Files) != 1 || after.Files[0].Path != "a.txt" {
		t.Errorf("manifest after delete = %+v, want only a.txt", after.Files)
	}
	if _, err := fake.Get(ctx, "Skills/objects/"+bEntry.SHA256); !errors.Is(err, remote.ErrNotExist) {
		t.Errorf("orphan object for sub/b.txt Get err = %v, want ErrNotExist", err)
	}
	dtos, err := b.Plan(ctx, 0)
	if err != nil {
		t.Fatalf("Plan after delete: %v", err)
	}
	for _, d := range dtos {
		if d.RelPath == "sub/b.txt" {
			t.Errorf("Plan still lists deleted sub/b.txt: %+v", d)
		}
	}
}

func TestBackendPushNilAndEmptyDeletesPreservesRemoteOnly(t *testing.T) {
	b, syncer, _, roots := setupBackend(t)
	ctx := context.Background()
	if _, err := b.Push(ctx, 0, []string{"a.txt", "sub/b.txt"}, nil, nil); err != nil {
		t.Fatalf("initial Push: %v", err)
	}
	if err := os.Remove(filepath.Join(roots[0].LocalPath, "sub", "b.txt")); err != nil {
		t.Fatalf("remove local sub/b.txt: %v", err)
	}

	res, err := b.Push(ctx, 0, []string{"a.txt"}, nil, nil)
	if err != nil {
		t.Fatalf("Push with nil deletes: %v", err)
	}
	if res.Deleted != 0 || res.Uploaded != 0 {
		t.Errorf("nil deletes result = %+v, want Deleted=0 Uploaded=0", res)
	}
	res, err = b.Push(ctx, 0, nil, []string{}, nil)
	if err != nil {
		t.Fatalf("Push with empty deletes: %v", err)
	}
	if res.Deleted != 0 {
		t.Errorf("empty deletes Deleted = %d, want 0", res.Deleted)
	}
	res, err = b.Push(ctx, 0, nil, []string{"a.txt"}, nil)
	if err != nil {
		t.Fatalf("Push with synced path in deletes: %v", err)
	}
	if res.Deleted != 0 {
		t.Errorf("synced-path deletes Deleted = %d, want 0", res.Deleted)
	}

	m, err := syncer.LoadManifest(ctx, "Skills/")
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	got := make(map[string]bool, len(m.Files))
	for _, f := range m.Files {
		got[f.Path] = true
	}
	if len(m.Files) != 2 || !got["a.txt"] || !got["sub/b.txt"] {
		t.Errorf("manifest files = %+v, want a.txt and sub/b.txt preserved", m.Files)
	}
}

func backendFakeKeys(t *testing.T, fake *remote.Fake, prefix string) []string {
	t.Helper()
	objs, err := fake.List(context.Background(), prefix)
	if err != nil {
		t.Fatalf("list %q: %v", prefix, err)
	}
	keys := make([]string, 0, len(objs))
	for _, o := range objs {
		keys = append(keys, o.Key)
	}
	return keys
}

func backendManifestBytes(t *testing.T, fake *remote.Fake, prefix string) string {
	t.Helper()
	rc, err := fake.Get(context.Background(), syncengine.ManifestKey(prefix))
	if err != nil {
		t.Fatalf("get manifest %q: %v", prefix, err)
	}
	defer rc.Close()
	data, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("read manifest %q: %v", prefix, err)
	}
	return string(data)
}

func TestBackendPullDeletesLocalOnlyAndLeavesRemoteUntouched(t *testing.T) {
	b, syncer, _, roots := setupBackend(t)
	ctx := context.Background()
	fake, ok := syncer.Remote.(*remote.Fake)
	if !ok {
		t.Fatalf("syncer.Remote = %T, want *remote.Fake", syncer.Remote)
	}
	if res, err := b.Push(ctx, 0, []string{"a.txt", "sub/b.txt"}, nil, nil); err != nil || res.Uploaded != 2 {
		t.Fatalf("initial Push = %+v err=%v, want Uploaded=2", res, err)
	}
	writeTestFile(t, filepath.Join(roots[0].LocalPath, "new-local.txt"), "fresh-local")
	manifestBefore := backendManifestBytes(t, fake, "Skills/")
	keysBefore := backendFakeKeys(t, fake, "Skills/")

	// Delete-only Pull: paths is nil, whitespace/empty deletes are trimmed
	// or ignored, and the remote/manifest must not change.
	var events []tuishell.ProgressDTO
	res, err := b.Pull(ctx, 0, nil, []string{" new-local.txt ", "", "   "}, func(d tuishell.ProgressDTO) {
		events = append(events, d)
	})
	if err != nil {
		t.Fatalf("Pull delete-only: %v", err)
	}
	if res.Deleted != 1 || res.Downloaded != 0 || res.Failed != 0 {
		t.Errorf("Pull result = %+v, want Deleted=1 Downloaded=0 Failed=0", res)
	}
	if len(events) != 1 || events[0].RelPath != "new-local.txt" || events[0].Done != 1 || events[0].Total != 1 || events[0].Failed != 0 || events[0].Err != "" {
		t.Errorf("events = %+v, want one success event for new-local.txt (Done=1 Total=1)", events)
	}
	if _, err := os.Stat(filepath.Join(roots[0].LocalPath, "new-local.txt")); !os.IsNotExist(err) {
		t.Errorf("new-local.txt stat err = %v, want removed", err)
	}
	if got, err := os.ReadFile(filepath.Join(roots[0].LocalPath, "a.txt")); err != nil || string(got) != "aaa" {
		t.Errorf("a.txt = %q, %v; want kept", string(got), err)
	}
	if got, err := os.ReadFile(filepath.Join(roots[0].LocalPath, "sub", "b.txt")); err != nil || string(got) != "bbb" {
		t.Errorf("sub/b.txt = %q, %v; want kept", string(got), err)
	}
	if after := backendManifestBytes(t, fake, "Skills/"); after != manifestBefore {
		t.Errorf("manifest changed during delete-only Pull:\nbefore %s\nafter  %s", manifestBefore, after)
	}
	if keysAfter := backendFakeKeys(t, fake, "Skills/"); !slices.Equal(keysAfter, keysBefore) {
		t.Errorf("remote keys changed during delete-only Pull: before %v after %v", keysBefore, keysAfter)
	}
}

func TestBackendPullDeletesNonLocalOnlyIgnored(t *testing.T) {
	b, syncer, _, roots := setupBackend(t)
	ctx := context.Background()
	fake, ok := syncer.Remote.(*remote.Fake)
	if !ok {
		t.Fatalf("syncer.Remote = %T, want *remote.Fake", syncer.Remote)
	}
	if res, err := b.Push(ctx, 0, []string{"a.txt", "sub/b.txt"}, nil, nil); err != nil || res.Uploaded != 2 {
		t.Fatalf("initial Push = %+v err=%v, want Uploaded=2", res, err)
	}
	local := roots[0].LocalPath
	// a.txt differs, sub/b.txt is remote-only, keep-local.txt is
	// local-only but not listed in deletes.
	writeTestFile(t, filepath.Join(local, "keep-local.txt"), "local-untouched")
	writeTestFile(t, filepath.Join(local, "a.txt"), "aaa-v2")
	if err := os.Remove(filepath.Join(local, "sub", "b.txt")); err != nil {
		t.Fatalf("remove sub/b.txt: %v", err)
	}
	manifestBefore := backendManifestBytes(t, fake, "Skills/")
	keysBefore := backendFakeKeys(t, fake, "Skills/")

	// Non-local-only paths in deletes must be ignored: neither deleted nor
	// added to the subset plan (so they are not downloaded either).
	var events []tuishell.ProgressDTO
	res, err := b.Pull(ctx, 0, nil, []string{"a.txt", "sub/b.txt", "ghost.txt"}, func(d tuishell.ProgressDTO) {
		events = append(events, d)
	})
	if err != nil {
		t.Fatalf("Pull with non-local-only deletes: %v", err)
	}
	if res.Deleted != 0 || res.Downloaded != 0 || res.Failed != 0 {
		t.Errorf("Pull result = %+v, want all zero (non-local-only deletes ignored)", res)
	}
	if len(events) != 0 {
		t.Errorf("events = %+v, want none", events)
	}
	if got, err := os.ReadFile(filepath.Join(local, "a.txt")); err != nil || string(got) != "aaa-v2" {
		t.Errorf("a.txt = %q, %v; want unchanged differs file", string(got), err)
	}
	if _, err := os.Stat(filepath.Join(local, "sub", "b.txt")); !os.IsNotExist(err) {
		t.Errorf("sub/b.txt stat err = %v, want not downloaded via deletes", err)
	}
	if got, err := os.ReadFile(filepath.Join(local, "keep-local.txt")); err != nil || string(got) != "local-untouched" {
		t.Errorf("keep-local.txt = %q, %v; want untouched", string(got), err)
	}
	if after := backendManifestBytes(t, fake, "Skills/"); after != manifestBefore {
		t.Errorf("manifest changed:\nbefore %s\nafter  %s", manifestBefore, after)
	}
	if keysAfter := backendFakeKeys(t, fake, "Skills/"); !slices.Equal(keysAfter, keysBefore) {
		t.Errorf("remote keys changed: before %v after %v", keysBefore, keysAfter)
	}
}

func TestBackendPullCombinedPathsAndDeletes(t *testing.T) {
	b, syncer, _, roots := setupBackend(t)
	ctx := context.Background()
	fake, ok := syncer.Remote.(*remote.Fake)
	if !ok {
		t.Fatalf("syncer.Remote = %T, want *remote.Fake", syncer.Remote)
	}
	if res, err := b.Push(ctx, 0, []string{"a.txt", "sub/b.txt"}, nil, nil); err != nil || res.Uploaded != 2 {
		t.Fatalf("initial Push = %+v err=%v, want Uploaded=2", res, err)
	}
	local := roots[0].LocalPath
	// a.txt differs, sub/b.txt is remote-only, and three local-only files
	// exist: two selected for deletion and one unselected.
	writeTestFile(t, filepath.Join(local, "a.txt"), "aaa-local-change")
	if err := os.Remove(filepath.Join(local, "sub", "b.txt")); err != nil {
		t.Fatalf("remove sub/b.txt: %v", err)
	}
	writeTestFile(t, filepath.Join(local, "l1.txt"), "local-one")
	writeTestFile(t, filepath.Join(local, "sub2", "l2.txt"), "local-two")
	writeTestFile(t, filepath.Join(local, "unselected.txt"), "keep-me")
	manifestBefore := backendManifestBytes(t, fake, "Skills/")
	keysBefore := backendFakeKeys(t, fake, "Skills/")

	var events []tuishell.ProgressDTO
	res, err := b.Pull(ctx, 0, []string{"a.txt", "sub/b.txt"}, []string{"l1.txt", "sub2/l2.txt"}, func(d tuishell.ProgressDTO) {
		events = append(events, d)
	})
	if err != nil {
		t.Fatalf("combined Pull: %v", err)
	}
	if res.Downloaded != 2 || res.Deleted != 2 || res.Failed != 0 {
		t.Errorf("Pull result = %+v, want Downloaded=2 Deleted=2 Failed=0", res)
	}
	if len(events) != 4 {
		t.Fatalf("events = %+v, want 4 (2 downloads + 2 deletes)", events)
	}
	seenDone := map[int]bool{}
	byPath := make(map[string]tuishell.ProgressDTO, len(events))
	for _, ev := range events {
		if ev.Total != 4 {
			t.Errorf("event %s Total = %d, want 4", ev.RelPath, ev.Total)
		}
		if ev.Done < 1 || ev.Done > 4 || seenDone[ev.Done] {
			t.Errorf("event %s Done = %d invalid/duplicate (events %+v)", ev.RelPath, ev.Done, events)
		}
		seenDone[ev.Done] = true
		if ev.Err != "" {
			t.Errorf("event %s Err = %q, want empty", ev.RelPath, ev.Err)
		}
		byPath[ev.RelPath] = ev
	}
	for _, rel := range []string{"a.txt", "sub/b.txt", "l1.txt", "sub2/l2.txt"} {
		if _, ok := byPath[rel]; !ok {
			t.Errorf("no event for %s in %+v", rel, events)
		}
	}
	if ev := byPath["l1.txt"]; ev.Done != 3 {
		t.Errorf("l1.txt delete event Done = %d, want 3 (after 2 downloads)", ev.Done)
	}
	if ev := byPath["sub2/l2.txt"]; ev.Done != 4 {
		t.Errorf("sub2/l2.txt delete event Done = %d, want 4", ev.Done)
	}
	if got, err := os.ReadFile(filepath.Join(local, "a.txt")); err != nil || string(got) != "aaa" {
		t.Errorf("a.txt = %q, %v; want restored %q", string(got), err, "aaa")
	}
	if got, err := os.ReadFile(filepath.Join(local, "sub", "b.txt")); err != nil || string(got) != "bbb" {
		t.Errorf("sub/b.txt = %q, %v; want restored %q", string(got), err, "bbb")
	}
	if _, err := os.Stat(filepath.Join(local, "l1.txt")); !os.IsNotExist(err) {
		t.Errorf("l1.txt stat err = %v, want removed", err)
	}
	if _, err := os.Stat(filepath.Join(local, "sub2")); !os.IsNotExist(err) {
		t.Errorf("empty parent sub2 stat err = %v, want pruned", err)
	}
	if got, err := os.ReadFile(filepath.Join(local, "unselected.txt")); err != nil || string(got) != "keep-me" {
		t.Errorf("unselected.txt = %q, %v; want kept (not in delete set)", string(got), err)
	}
	if after := backendManifestBytes(t, fake, "Skills/"); after != manifestBefore {
		t.Errorf("manifest changed during Pull:\nbefore %s\nafter  %s", manifestBefore, after)
	}
	if keysAfter := backendFakeKeys(t, fake, "Skills/"); !slices.Equal(keysAfter, keysBefore) {
		t.Errorf("remote keys changed during Pull: before %v after %v", keysBefore, keysAfter)
	}
}
