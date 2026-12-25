// Package localtree scans a local sync root and hashes its files.
package localtree

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"r2-sync/internal/config"
)

// Entry is one regular file found under a sync root.
type Entry struct {
	// RelPath is the path relative to the root, always slash-separated.
	RelPath string
	// SHA256 is the hex-encoded SHA-256 of the file contents.
	SHA256 string
	// Size is the file size in bytes.
	Size int64
}

// ScanError reports per-path failures encountered during Scan. The paths
// that could not be read are skipped; Scan still returns the entries it
// could read together with a *ScanError. Fatal root failures are plain
// errors instead and return no entries.
type ScanError struct {
	Paths []string
}

// Error summarises the number of unreadable paths and names a few of
// them. File contents are never included.
func (e *ScanError) Error() string {
	if e == nil || len(e.Paths) == 0 {
		return "scan: path errors"
	}
	shown := e.Paths
	if len(shown) > 3 {
		shown = shown[:3]
	}
	return fmt.Sprintf("scan: %d path(s) unreadable: %s", len(e.Paths), strings.Join(shown, ", "))
}

// Scan walks root.LocalPath and returns the regular files it contains,
// sorted by RelPath. Files named .env (any case) and anything under a
// .git directory (any case) are always excluded. When root.Include is
// non-empty, only the listed top-level files are returned and a missing
// listed file is an error. Per-path failures skip that file and are
// returned as a *ScanError alongside the partial entries.
func Scan(root config.Root) ([]Entry, error) {
	if len(root.Include) > 0 {
		return scanInclude(root)
	}
	return scanAll(root)
}

func scanAll(root config.Root) ([]Entry, error) {
	info, err := os.Stat(root.LocalPath)
	if err != nil {
		return nil, fmt.Errorf("stat root %q: %w", root.LocalPath, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("root %q is not a directory", root.LocalPath)
	}
	if strings.EqualFold(filepath.Base(filepath.Clean(root.LocalPath)), ".git") {
		return nil, errors.New("root is a .git directory")
	}
	walkRoot, err := resolveWalkRoot(root.LocalPath)
	if err != nil {
		return nil, fmt.Errorf("resolve root %q: %w", root.LocalPath, err)
	}
	if strings.EqualFold(filepath.Base(walkRoot), ".git") {
		return nil, errors.New("root is a .git directory")
	}

	entries := make([]Entry, 0)
	var errPaths []string
	relOf := func(p string) (string, bool) {
		rel, rerr := filepath.Rel(walkRoot, p)
		if rerr != nil {
			return "", false
		}
		return filepath.ToSlash(rel), true
	}
	record := func(p string) {
		if rel, ok := relOf(p); ok {
			errPaths = append(errPaths, rel)
		} else {
			errPaths = append(errPaths, p)
		}
	}
	err = filepath.WalkDir(walkRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if p == walkRoot {
				return walkErr
			}
			record(p)
			return nil
		}
		if d == nil {
			record(p)
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if strings.EqualFold(name, ".git") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.EqualFold(name, ".env") || strings.EqualFold(name, ".git") {
			return nil
		}
		// Symlinks are not followed. A dangling symlink is a per-path
		// error; a symlink whose target exists is skipped silently.
		if d.Type()&fs.ModeSymlink != 0 {
			if _, serr := os.Stat(p); serr != nil {
				record(p)
			}
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			record(p)
			return nil
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			if _, serr := os.Stat(p); serr != nil {
				record(p)
			}
			return nil
		}
		if !info.Mode().IsRegular() {
			// Special files are skipped, but a broken link-like entry
			// (e.g. a dangling junction) is a per-path error.
			if _, serr := os.Stat(p); serr != nil {
				record(p)
			}
			return nil
		}
		rel, ok := relOf(p)
		if !ok {
			record(p)
			return nil
		}
		if !utf8.ValidString(rel) {
			errPaths = append(errPaths, rel)
			return nil
		}
		entry, herr := hashChecked(p, rel, info.Size(), info.ModTime())
		if herr != nil {
			errPaths = append(errPaths, rel)
			return nil
		}
		entries = append(entries, entry)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk root %q: %w", root.LocalPath, err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].RelPath < entries[j].RelPath })
	if len(errPaths) > 0 {
		return entries, &ScanError{Paths: errPaths}
	}
	return entries, nil
}

// resolveWalkRoot resolves a possibly symlinked root for walking.
// EvalSymlinks handles symbolic links; on Windows it does not resolve
// junctions, so unresolved links are followed with Readlink as well.
func resolveWalkRoot(p string) (string, error) {
	walkRoot, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", err
	}
	for i := 0; i < 40; i++ {
		target, err := os.Readlink(walkRoot)
		if err != nil {
			break
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(walkRoot), target)
		}
		target = filepath.Clean(target)
		if ev, err := filepath.EvalSymlinks(target); err == nil {
			target = ev
		}
		if target == walkRoot {
			break
		}
		walkRoot = target
	}
	return walkRoot, nil
}

func scanInclude(root config.Root) ([]Entry, error) {
	entries := make([]Entry, 0, len(root.Include))
	var errPaths []string
	for _, name := range root.Include {
		if strings.EqualFold(name, ".env") || strings.EqualFold(filepath.Base(name), ".env") {
			continue
		}
		rel := filepath.ToSlash(name)
		if !utf8.ValidString(rel) {
			errPaths = append(errPaths, rel)
			continue
		}
		full := filepath.Join(root.LocalPath, filepath.FromSlash(name))
		info, err := os.Lstat(full)
		if err != nil {
			if os.IsNotExist(err) {
				return nil, fmt.Errorf("included file %q not found in %q", name, root.LocalPath)
			}
			return nil, fmt.Errorf("stat included file %q: %w", name, err)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("included file %q is not a regular file", name)
		}
		entry, herr := hashChecked(full, rel, info.Size(), info.ModTime())
		if herr != nil {
			errPaths = append(errPaths, rel)
			continue
		}
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].RelPath < entries[j].RelPath })
	if len(errPaths) > 0 {
		return entries, &ScanError{Paths: errPaths}
	}
	return entries, nil
}

// HashFile streams the file at path through SHA-256 and returns the hex
// digest and the number of bytes hashed.
func HashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, fmt.Errorf("open %q: %w", path, err)
	}
	defer f.Close()

	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		return "", 0, fmt.Errorf("hash %q: %w", path, err)
	}
	return hex.EncodeToString(h.Sum(nil)), size, nil
}

// hashChecked hashes path and verifies the file did not change across
// the hash by comparing size and mtime before and after.
func hashChecked(path, relPath string, beforeSize int64, beforeMod time.Time) (Entry, error) {
	sha, size, err := HashFile(path)
	if err != nil {
		return Entry{}, err
	}
	after, err := os.Stat(path)
	if err != nil {
		return Entry{}, fmt.Errorf("stat %q: %w", path, err)
	}
	if size != beforeSize || after.Size() != beforeSize || !after.ModTime().Equal(beforeMod) {
		return Entry{}, fmt.Errorf("file %q changed during hashing", relPath)
	}
	return Entry{RelPath: relPath, SHA256: sha, Size: size}, nil
}
