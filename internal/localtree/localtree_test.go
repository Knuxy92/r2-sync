package localtree

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"r2-sync/internal/config"
)

const (
	emptySHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	abcSHA256   = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
)

func writeFile(t *testing.T, root, relSlash, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(relSlash))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir for %q: %v", relSlash, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %q: %v", relSlash, err)
	}
}

func scanOK(t *testing.T, root config.Root) []Entry {
	t.Helper()
	entries, err := Scan(root)
	if err != nil {
		t.Fatalf("Scan(%+v): %v", root, err)
	}
	return entries
}

func byPath(t *testing.T, entries []Entry) map[string]Entry {
	t.Helper()
	m := make(map[string]Entry, len(entries))
	for _, e := range entries {
		if _, dup := m[e.RelPath]; dup {
			t.Fatalf("duplicate RelPath %q in %v", e.RelPath, entries)
		}
		m[e.RelPath] = e
	}
	return m
}

func relPaths(entries []Entry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.RelPath
	}
	return out
}

func TestScanNestedFilesAndKnownHashes(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "empty.txt", "")
	writeFile(t, root, "abc.txt", "abc")
	writeFile(t, root, "sub/nested.txt", "abc")
	writeFile(t, root, "sub/deep/more.txt", "")

	entries := scanOK(t, config.Root{Name: "skills", LocalPath: root})
	got := byPath(t, entries)

	want := map[string]Entry{
		"empty.txt":         {RelPath: "empty.txt", SHA256: emptySHA256, Size: 0},
		"abc.txt":           {RelPath: "abc.txt", SHA256: abcSHA256, Size: 3},
		"sub/nested.txt":    {RelPath: "sub/nested.txt", SHA256: abcSHA256, Size: 3},
		"sub/deep/more.txt": {RelPath: "sub/deep/more.txt", SHA256: emptySHA256, Size: 0},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("entries: got %+v want %+v", got, want)
	}
	for _, e := range entries {
		if strings.Contains(e.RelPath, "\\") {
			t.Errorf("RelPath %q contains backslash, want slash-separated", e.RelPath)
		}
	}
}

func TestScanExcludesEnvAndGit(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "keep.txt", "abc")
	writeFile(t, root, ".env", "SECRET=1")
	writeFile(t, root, "sub/.env", "SECRET=2")
	writeFile(t, root, "sub/keep.txt", "")
	writeFile(t, root, ".git/config", "gitconfig")
	writeFile(t, root, ".git/hooks/pre-commit", "hook")
	writeFile(t, root, "sub/.git/nested.txt", "nested")

	entries := scanOK(t, config.Root{LocalPath: root})
	if got, want := relPaths(entries), []string{"keep.txt", "sub/keep.txt"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("RelPaths = %v, want %v", got, want)
	}
}

func TestScanIncludeListOnly(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "AGENTS.md", "abc")
	writeFile(t, root, "opencode.jsonc", "")
	writeFile(t, root, "other.txt", "ignored")
	writeFile(t, root, ".env", "SECRET=1")
	writeFile(t, root, "sub/AGENTS.md", "nested must be ignored")

	entries := scanOK(t, config.Root{
		Name: "config", LocalPath: root,
		Include: []string{"AGENTS.md", "opencode.jsonc"},
	})
	want := []Entry{
		{RelPath: "AGENTS.md", SHA256: abcSHA256, Size: 3},
		{RelPath: "opencode.jsonc", SHA256: emptySHA256, Size: 0},
	}
	if !reflect.DeepEqual(entries, want) {
		t.Fatalf("entries = %+v, want %+v", entries, want)
	}
}

func TestScanIncludeMissingFileErrors(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "AGENTS.md", "abc")

	_, err := Scan(config.Root{
		LocalPath: root,
		Include:   []string{"AGENTS.md", "opencode.jsonc"},
	})
	if err == nil {
		t.Fatal("Scan with missing included file: nil error, want error")
	}
	if !strings.Contains(err.Error(), "opencode.jsonc") {
		t.Fatalf("error %q does not name missing file opencode.jsonc", err)
	}
}

func TestScanEmptyFolder(t *testing.T) {
	root := t.TempDir()
	entries, err := Scan(config.Root{LocalPath: root})
	if err != nil {
		t.Fatalf("Scan(empty): %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("Scan(empty) = %v, want empty", entries)
	}
}

func TestScanResultsSorted(t *testing.T) {
	root := t.TempDir()
	for _, rel := range []string{"z.txt", "sub/b.txt", "a.txt", "sub/a.txt", "m.txt"} {
		writeFile(t, root, rel, "x")
	}
	entries := scanOK(t, config.Root{LocalPath: root})
	if !slices.IsSortedFunc(entries, func(a, b Entry) int { return strings.Compare(a.RelPath, b.RelPath) }) {
		t.Fatalf("entries not sorted by RelPath: %v", relPaths(entries))
	}
	want := []string{"a.txt", "m.txt", "sub/a.txt", "sub/b.txt", "z.txt"}
	if got := relPaths(entries); !reflect.DeepEqual(got, want) {
		t.Fatalf("RelPaths = %v, want %v", got, want)
	}
}

func TestScanSkipsSymlinks(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "real.txt", "abc")
	writeFile(t, root, "realdir/inside.txt", "abc")
	if err := os.Symlink(filepath.Join(root, "real.txt"), filepath.Join(root, "link.txt")); err != nil {
		t.Skipf("cannot create symlink file: %v", err)
	}
	if err := os.Symlink(filepath.Join(root, "realdir"), filepath.Join(root, "linkdir")); err != nil {
		t.Skipf("cannot create symlink dir: %v", err)
	}

	entries := scanOK(t, config.Root{LocalPath: root})
	want := []string{"real.txt", "realdir/inside.txt"}
	if got := relPaths(entries); !reflect.DeepEqual(got, want) {
		t.Fatalf("RelPaths = %v, want %v (symlinks skipped, symlinked dir not followed)", got, want)
	}
}

func TestScanRootsForHomeWiring(t *testing.T) {
	home := t.TempDir()
	roots := config.RootsForHome(home)
	if len(roots) != 2 {
		t.Fatalf("RootsForHome returned %d roots, want 2", len(roots))
	}
	skillsDir := filepath.Join(home, ".agents", "skills")
	configDir := filepath.Join(home, ".config", "opencode")
	writeFile(t, skillsDir, "s/a.txt", "abc")
	writeFile(t, skillsDir, ".env", "SECRET=1")
	writeFile(t, configDir, "AGENTS.md", "abc")
	writeFile(t, configDir, "opencode.jsonc", "")
	writeFile(t, configDir, "extra.txt", "ignored")

	skills := scanOK(t, roots[0])
	if got, want := relPaths(skills), []string{"s/a.txt"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("skills RelPaths = %v, want %v", got, want)
	}
	cfg := scanOK(t, roots[1])
	if got, want := relPaths(cfg), []string{"AGENTS.md", "opencode.jsonc"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("config RelPaths = %v, want %v", got, want)
	}
}

func TestScanExcludesEnvGitAnyCase(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "keep.txt", "abc")
	writeFile(t, root, ".ENV", "SECRET=1")
	writeFile(t, root, "sub/.Env", "SECRET=2")
	writeFile(t, root, ".Git/config", "gitconfig")
	writeFile(t, root, "sub/.gIt/nested.txt", "nested")
	writeFile(t, root, "sub/keep.txt", "")

	entries := scanOK(t, config.Root{LocalPath: root})
	if got, want := relPaths(entries), []string{"keep.txt", "sub/keep.txt"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("RelPaths = %v, want %v", got, want)
	}
}

func TestScanSymlinkRoot(t *testing.T) {
	real := t.TempDir()
	writeFile(t, real, "a.txt", "abc")
	writeFile(t, real, "sub/b.txt", "")
	linkPath := filepath.Join(t.TempDir(), "linkroot")
	if err := os.Symlink(real, linkPath); err != nil {
		t.Skipf("cannot create symlink root: %v", err)
	}
	entries := scanOK(t, config.Root{LocalPath: linkPath})
	if got, want := relPaths(entries), []string{"a.txt", "sub/b.txt"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("RelPaths = %v, want %v (scanning through symlinked root)", got, want)
	}
}

func TestScanDanglingSymlinkPartialScanError(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "keep.txt", "abc")
	if err := os.Symlink(filepath.Join(root, "missing-target-xyz"), filepath.Join(root, "bad.txt")); err != nil {
		t.Skipf("cannot create dangling symlink: %v", err)
	}
	entries, err := Scan(config.Root{LocalPath: root})
	if err == nil {
		t.Fatal("Scan with dangling symlink: want ScanError, got nil")
	}
	var scanErr *ScanError
	if !errors.As(err, &scanErr) {
		t.Fatalf("error %T %q is not a *ScanError", err, err.Error())
	}
	if want := []string{"bad.txt"}; !reflect.DeepEqual(scanErr.Paths, want) {
		t.Errorf("ScanError.Paths = %v, want %v", scanErr.Paths, want)
	}
	if got, want := relPaths(entries), []string{"keep.txt"}; !reflect.DeepEqual(got, want) {
		t.Errorf("partial RelPaths = %v, want %v", got, want)
	}
	if !strings.Contains(err.Error(), "bad.txt") {
		t.Errorf("ScanError message %q does not name the unreadable path", err.Error())
	}
}

func TestScanRootGitDirectoryError(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, ".git/config", "gitconfig")
	gitRoot := filepath.Join(root, ".git")
	entries, err := Scan(config.Root{LocalPath: gitRoot})
	if err == nil {
		t.Fatal("Scan of .git root: want error, got nil")
	}
	if !strings.Contains(err.Error(), "root is a .git directory") {
		t.Errorf("error = %q, want it to say root is a .git directory", err.Error())
	}
	var scanErr *ScanError
	if errors.As(err, &scanErr) {
		t.Errorf("error %q is a *ScanError, want a plain fatal error", err.Error())
	}
	if len(entries) != 0 {
		t.Errorf("entries = %v, want none for a fatal root error", entries)
	}
}

func TestHashFileKnownVector(t *testing.T) {
	path := filepath.Join(t.TempDir(), "abc.txt")
	if err := os.WriteFile(path, []byte("abc"), 0644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	sha, size, err := HashFile(path)
	if err != nil {
		t.Fatalf("HashFile: %v", err)
	}
	if sha != abcSHA256 || size != 3 {
		t.Errorf("HashFile = (%q, %d), want (%q, 3)", sha, size, abcSHA256)
	}
}

func TestHashCheckedDetectsChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "abc.txt")
	if err := os.WriteFile(path, []byte("abc"), 0644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat fixture: %v", err)
	}
	if _, err := hashChecked(path, "abc.txt", info.Size(), info.ModTime()); err != nil {
		t.Fatalf("hashChecked with matching snapshot: %v", err)
	}
	if _, err := hashChecked(path, "abc.txt", info.Size()+1, info.ModTime()); err == nil {
		t.Fatal("hashChecked with mismatched before-size: want change error, got nil")
	}
}

func TestScanIncludeEnvAnyCaseSkipped(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "AGENTS.md", "abc")
	writeFile(t, root, ".ENV", "SECRET=1")

	entries := scanOK(t, config.Root{
		LocalPath: root,
		Include:   []string{".ENV", "AGENTS.md"},
	})
	if got, want := relPaths(entries), []string{"AGENTS.md"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("RelPaths = %v, want %v (.ENV in include list skipped any-case)", got, want)
	}
}

// TestScanJunctionRootWindows covers a Windows junction root, which
// filepath.EvalSymlinks does not resolve (unlike a symbolic link). It
// skips on platforms or setups where creating a junction fails.
func TestScanJunctionRootWindows(t *testing.T) {
	real := t.TempDir()
	writeFile(t, real, "a.txt", "abc")
	writeFile(t, real, "sub/b.txt", "")
	linkPath := filepath.Join(t.TempDir(), "jroot")
	out, err := exec.Command("cmd", "/c", "mklink", "/J", linkPath, real).CombinedOutput()
	if err != nil {
		t.Skipf("cannot create junction root: %v: %s", err, out)
	}
	entries := scanOK(t, config.Root{LocalPath: linkPath})
	if got, want := relPaths(entries), []string{"a.txt", "sub/b.txt"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("RelPaths = %v, want %v (scanning through junction root)", got, want)
	}
}

// TestScanDanglingJunctionPartialScanErrorWindows is the Windows-runnable
// counterpart of the dangling-symlink test: a junction whose target was
// removed is a per-path error and yields partial entries plus a
// *ScanError. It skips where junctions cannot be created.
func TestScanDanglingJunctionPartialScanErrorWindows(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "keep.txt", "abc")
	target := filepath.Join(t.TempDir(), "gone")
	mustMkdirForJunction := func(p string) {
		if err := os.MkdirAll(p, 0755); err != nil {
			t.Fatalf("mkdir %s: %v", p, err)
		}
	}
	mustMkdirForJunction(target)
	linkPath := filepath.Join(root, "bad.txt")
	out, err := exec.Command("cmd", "/c", "mklink", "/J", linkPath, target).CombinedOutput()
	if err != nil {
		t.Skipf("cannot create junction: %v: %s", err, out)
	}
	if err := os.RemoveAll(target); err != nil {
		t.Fatalf("remove junction target: %v", err)
	}
	entries, err := Scan(config.Root{LocalPath: root})
	if err == nil {
		t.Fatal("Scan with dangling junction: want ScanError, got nil")
	}
	var scanErr *ScanError
	if !errors.As(err, &scanErr) {
		t.Fatalf("error %T %q is not a *ScanError", err, err.Error())
	}
	if want := []string{"bad.txt"}; !reflect.DeepEqual(scanErr.Paths, want) {
		t.Errorf("ScanError.Paths = %v, want %v", scanErr.Paths, want)
	}
	if got, want := relPaths(entries), []string{"keep.txt"}; !reflect.DeepEqual(got, want) {
		t.Errorf("partial RelPaths = %v, want %v", got, want)
	}
}
