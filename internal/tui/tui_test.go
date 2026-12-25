package tui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"storage-cf/internal/config"
	"storage-cf/internal/localtree"
	"storage-cf/internal/remote"
	"storage-cf/internal/syncengine"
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

func skillsRoot(t *testing.T, files map[string]string) config.Root {
	t.Helper()
	dir := t.TempDir()
	writeFiles(t, dir, files)
	return config.Root{Name: "skills", LocalPath: dir, RemotePrefix: "Skills/"}
}

func hashFile(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		t.Fatalf("hash %s: %v", path, err)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func keyMsgFor(s string) tea.KeyPressMsg {
	switch s {
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	case "shift+tab":
		return tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEsc}
	case "ctrl+c":
		return tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	default:
		return tea.KeyPressMsg{Code: []rune(s)[0], Text: s}
	}
}

// viewOf renders the model content (Bubble Tea v2 View is a struct).
func viewOf(m Model) string {
	return m.View().Content
}

// press feeds one key into Update and returns the new model and command.
func press(t *testing.T, m Model, key string) (Model, tea.Cmd) {
	t.Helper()
	msg := keyMsgFor(key)
	if got := msg.String(); got != key {
		t.Fatalf("keyMsgFor(%q).String() = %q", key, got)
	}
	updated, cmd := m.Update(msg)
	model, ok := updated.(Model)
	if !ok {
		t.Fatalf("Update(%q) returned %T, want Model", key, updated)
	}
	return model, cmd
}

// feedCmd executes cmd synchronously and feeds its message back into Update.
func feedCmd(t *testing.T, m Model, cmd tea.Cmd) (Model, tea.Cmd) {
	t.Helper()
	if cmd == nil {
		t.Fatalf("expected a non-nil Cmd")
	}
	msg := cmd()
	updated, next := m.Update(msg)
	model, ok := updated.(Model)
	if !ok {
		t.Fatalf("Update(%T) returned %T, want Model", msg, updated)
	}
	return model, next
}

func initModel(t *testing.T, m Model) Model {
	t.Helper()
	model, _ := feedCmd(t, m, m.Init())
	return model
}

// applyViaTUI presses key (p or P), confirms with y, and feeds both the
// apply result and the follow-up refresh back into the model.
func applyViaTUI(t *testing.T, m Model, key string) Model {
	t.Helper()
	m, cmd := press(t, m, key)
	if cmd != nil {
		t.Fatalf("press %q returned a Cmd, want nil (confirm mode only)", key)
	}
	m, cmd = press(t, m, "y")
	m, cmd = feedCmd(t, m, cmd)
	if cmd == nil {
		t.Fatalf("apply via %q: expected refresh Cmd after apply result", key)
	}
	m, _ = feedCmd(t, m, cmd)
	return m
}

func fakeKeys(t *testing.T, fake *remote.Fake, prefix string) []string {
	t.Helper()
	objs, err := fake.List(context.Background(), prefix)
	if err != nil {
		t.Fatalf("fake List(%q): %v", prefix, err)
	}
	keys := make([]string, 0, len(objs))
	for _, o := range objs {
		keys = append(keys, o.Key)
	}
	return keys
}

func TestInitShowsLocalOnly(t *testing.T) {
	root := skillsRoot(t, map[string]string{"a.txt": "alpha", "sub/b.txt": "beta"})
	m := initModel(t, New([]config.Root{root}, syncengine.NewSyncer(remote.NewFake())))
	view := viewOf(m)
	for _, want := range []string{
		"storage-cf — skills -> Skills/",
		"local-only: 2",
		"[local-only] a.txt",
		"[local-only] sub/b.txt",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("View missing %q:\n%s", want, view)
		}
	}
}

func TestPushCancelLeavesRemoteEmpty(t *testing.T) {
	root := skillsRoot(t, map[string]string{"a.txt": "alpha", "sub/b.txt": "beta"})
	fake := remote.NewFake()
	m := initModel(t, New([]config.Root{root}, syncengine.NewSyncer(fake)))

	m, cmd := press(t, m, "p")
	if cmd != nil {
		t.Fatalf("press p returned a Cmd, want nil (confirm first)")
	}
	if view := viewOf(m); !strings.Contains(view, "Push 2 file(s)?") || !strings.Contains(view, "a.txt") {
		t.Fatalf("confirm View should show count and paths:\n%s", view)
	}

	m, _ = press(t, m, "n")
	if keys := fakeKeys(t, fake, ""); len(keys) != 0 {
		t.Fatalf("after cancel via n, fake keys = %v, want empty", keys)
	}
	if view := viewOf(m); strings.Contains(view, "Push 2 file(s)?") {
		t.Fatalf("after cancel, View should leave confirm mode:\n%s", view)
	}

	// esc cancels the same way.
	m, _ = press(t, m, "p")
	m, _ = press(t, m, "esc")
	if keys := fakeKeys(t, fake, ""); len(keys) != 0 {
		t.Fatalf("after cancel via esc, fake keys = %v, want empty", keys)
	}
}

func TestPushConfirmAppliesAndShowsSynced(t *testing.T) {
	root := skillsRoot(t, map[string]string{"a.txt": "alpha", "sub/b.txt": "beta"})
	fake := remote.NewFake()
	m := initModel(t, New([]config.Root{root}, syncengine.NewSyncer(fake)))

	m, _ = press(t, m, "p")
	if view := viewOf(m); !strings.Contains(view, "Push 2 file(s)?") {
		t.Fatalf("confirm View missing before apply:\n%s", view)
	}
	m, cmd := press(t, m, "y")
	m, cmd = feedCmd(t, m, cmd)
	if view := viewOf(m); !strings.Contains(view, "push done: uploaded 2 objects") {
		t.Fatalf("status after push:\n%s", view)
	}
	if cmd == nil {
		t.Fatalf("expected auto-refresh Cmd after successful push")
	}
	m, _ = feedCmd(t, m, cmd)

	view := viewOf(m)
	for _, want := range []string{"[synced] a.txt", "[synced] sub/b.txt", "synced: 2"} {
		if !strings.Contains(view, want) {
			t.Errorf("View after push+refresh missing %q:\n%s", want, view)
		}
	}
	foundManifest := false
	for _, k := range fakeKeys(t, fake, "Skills/") {
		if k == "Skills/manifest.json" {
			foundManifest = true
		}
	}
	if !foundManifest {
		t.Fatalf("manifest missing from fake, keys=%v", fakeKeys(t, fake, ""))
	}
}

func TestPullRestoresFilesAndPreservesLocalOnly(t *testing.T) {
	ctx := context.Background()
	source := skillsRoot(t, map[string]string{"a.txt": "alpha", "sub/b.txt": "beta"})
	fake := remote.NewFake()
	syncer := syncengine.NewSyncer(fake)
	local, err := localtree.Scan(source)
	if err != nil {
		t.Fatalf("scan source: %v", err)
	}
	plan, err := syncer.Diff(ctx, source, local)
	if err != nil {
		t.Fatalf("diff source: %v", err)
	}
	if _, err := syncer.Push(ctx, plan); err != nil {
		t.Fatalf("push source: %v", err)
	}

	targetDir := t.TempDir()
	writeFiles(t, targetDir, map[string]string{"unrelated.txt": "keep me"})
	target := config.Root{Name: "skills", LocalPath: targetDir, RemotePrefix: "Skills/"}
	m := initModel(t, New([]config.Root{target}, syncer))
	if view := viewOf(m); !strings.Contains(view, "[remote-only] a.txt") || !strings.Contains(view, "[local-only] unrelated.txt") {
		t.Fatalf("pull target View:\n%s", view)
	}

	m, _ = press(t, m, "P")
	if view := viewOf(m); !strings.Contains(view, "Pull 2 file(s)?") || !strings.Contains(view, "sub/b.txt") {
		t.Fatalf("pull confirm View should show count and paths:\n%s", view)
	}
	m, cmd := press(t, m, "y")
	m, cmd = feedCmd(t, m, cmd)
	if view := viewOf(m); !strings.Contains(view, "pull done: downloaded 2") {
		t.Fatalf("status after pull:\n%s", view)
	}
	if cmd == nil {
		t.Fatalf("expected auto-refresh Cmd after successful pull")
	}
	m, _ = feedCmd(t, m, cmd)
	if view := viewOf(m); !strings.Contains(view, "[synced] a.txt") || !strings.Contains(view, "[local-only] unrelated.txt") {
		t.Fatalf("View after pull+refresh:\n%s", view)
	}

	for rel, want := range map[string]string{"a.txt": "alpha", "sub/b.txt": "beta", "unrelated.txt": "keep me"} {
		data, err := os.ReadFile(filepath.Join(targetDir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read pulled %s: %v", rel, err)
		}
		if string(data) != want {
			t.Errorf("pulled %s content = %q, want %q", rel, data, want)
		}
	}
	for _, rel := range []string{"a.txt", "sub/b.txt"} {
		gotHash := hashFile(t, filepath.Join(targetDir, filepath.FromSlash(rel)))
		srcHash := hashFile(t, filepath.Join(source.LocalPath, filepath.FromSlash(rel)))
		if gotHash != srcHash {
			t.Errorf("hash mismatch for %s: pulled=%s source=%s", rel, gotHash, srcHash)
		}
	}
}

func TestQuitReturnsQuitCmd(t *testing.T) {
	root := skillsRoot(t, map[string]string{"a.txt": "alpha"})
	m := initModel(t, New([]config.Root{root}, syncengine.NewSyncer(remote.NewFake())))
	for _, key := range []string{"q", "ctrl+c"} {
		_, cmd := press(t, m, key)
		if cmd == nil {
			t.Fatalf("press %q: expected non-nil Cmd", key)
		}
		msg := cmd()
		if _, ok := msg.(tea.QuitMsg); !ok {
			t.Fatalf("press %q: cmd() = %T, want tea.QuitMsg", key, msg)
		}
	}
}

func TestTabSwitchesRootHeader(t *testing.T) {
	roots := []config.Root{skillsRoot(t, map[string]string{"a.txt": "alpha"})}
	configDir := t.TempDir()
	writeFiles(t, configDir, map[string]string{"AGENTS.md": "# cfg", "opencode.jsonc": "{}"})
	roots = append(roots, config.Root{
		Name:         "config",
		LocalPath:    configDir,
		RemotePrefix: "Config/",
		Include:      []string{"AGENTS.md", "opencode.jsonc"},
	})
	m := initModel(t, New(roots, syncengine.NewSyncer(remote.NewFake())))
	if view := viewOf(m); !strings.Contains(view, "storage-cf — skills -> Skills/") {
		t.Fatalf("initial header:\n%s", view)
	}

	m, cmd := press(t, m, "tab")
	if view := viewOf(m); !strings.Contains(view, "Config/") {
		t.Fatalf("header should switch to Config immediately after tab:\n%s", view)
	}
	m, _ = feedCmd(t, m, cmd)
	view := viewOf(m)
	if !strings.Contains(view, "storage-cf — config -> Config/") || !strings.Contains(view, "AGENTS.md") {
		t.Fatalf("View after tab+load:\n%s", view)
	}
	if strings.Contains(view, "a.txt") {
		t.Fatalf("config root View should not list skills files:\n%s", view)
	}

	m, cmd = press(t, m, "shift+tab")
	m, _ = feedCmd(t, m, cmd)
	if view := viewOf(m); !strings.Contains(view, "Skills/") {
		t.Fatalf("shift+tab should switch back to Skills:\n%s", view)
	}
}

func TestNothingToPushOrPull(t *testing.T) {
	root := skillsRoot(t, map[string]string{"a.txt": "alpha"})
	fake := remote.NewFake()
	m := initModel(t, New([]config.Root{root}, syncengine.NewSyncer(fake)))

	// Nothing remote yet: pull has no work.
	m, _ = press(t, m, "P")
	if view := viewOf(m); !strings.Contains(view, "nothing to pull") || strings.Contains(view, "Pull 1 file(s)?") {
		t.Fatalf("expected 'nothing to pull' status, no confirm:\n%s", view)
	}

	m = applyViaTUI(t, m, "p")

	// Now synced: push has no work.
	m, _ = press(t, m, "p")
	if view := viewOf(m); !strings.Contains(view, "nothing to push") {
		t.Fatalf("expected 'nothing to push' status:\n%s", view)
	}
}

func TestCursorMovement(t *testing.T) {
	root := skillsRoot(t, map[string]string{"a.txt": "alpha", "sub/b.txt": "beta"})
	m := initModel(t, New([]config.Root{root}, syncengine.NewSyncer(remote.NewFake())))
	if view := viewOf(m); !strings.Contains(view, "> [local-only] a.txt") {
		t.Fatalf("initial cursor:\n%s", view)
	}
	m, _ = press(t, m, "j")
	if view := viewOf(m); !strings.Contains(view, "> [local-only] sub/b.txt") {
		t.Fatalf("cursor after j:\n%s", view)
	}
	m, _ = press(t, m, "j")
	if view := viewOf(m); !strings.Contains(view, "> [local-only] sub/b.txt") {
		t.Fatalf("cursor should clamp at last entry:\n%s", view)
	}
	m, _ = press(t, m, "k")
	if view := viewOf(m); !strings.Contains(view, "> [local-only] a.txt") {
		t.Fatalf("cursor after k:\n%s", view)
	}
}
