// Package localtree scans a local sync root and hashes its files.
package localtree

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"storage-cf/internal/config"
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

// Scan walks root.LocalPath and returns the regular files it contains,
// sorted by RelPath. Files named .env and anything under a .git directory
// are always excluded. When root.Include is non-empty, only the listed
// top-level files are returned and a missing listed file is an error.
func Scan(root config.Root) ([]Entry, error) {
	if len(root.Include) > 0 {
		return scanInclude(root)
	}
	return scanAll(root)
}

func scanAll(root config.Root) ([]Entry, error) {
	info, err := os.Lstat(root.LocalPath)
	if err != nil {
		return nil, fmt.Errorf("stat root %q: %w", root.LocalPath, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("root %q is not a directory", root.LocalPath)
	}

	entries := make([]Entry, 0)
	err = filepath.WalkDir(root.LocalPath, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		name := d.Name()
		if d.IsDir() {
			if name == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if name == ".env" || name == ".git" {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return fmt.Errorf("stat %q: %w", path, err)
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(root.LocalPath, path)
		if err != nil {
			return fmt.Errorf("relative path for %q: %w", path, err)
		}
		entry, err := hashFile(path, filepath.ToSlash(rel))
		if err != nil {
			return err
		}
		entries = append(entries, entry)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].RelPath < entries[j].RelPath })
	return entries, nil
}

func scanInclude(root config.Root) ([]Entry, error) {
	entries := make([]Entry, 0, len(root.Include))
	for _, name := range root.Include {
		if name == ".env" || filepath.Base(name) == ".env" {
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
		rel := filepath.ToSlash(name)
		entry, err := hashFile(full, rel)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].RelPath < entries[j].RelPath })
	return entries, nil
}

func hashFile(path, relPath string) (Entry, error) {
	f, err := os.Open(path)
	if err != nil {
		return Entry{}, fmt.Errorf("open %q: %w", path, err)
	}
	defer f.Close()

	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		return Entry{}, fmt.Errorf("hash %q: %w", path, err)
	}
	return Entry{RelPath: relPath, SHA256: hex.EncodeToString(h.Sum(nil)), Size: size}, nil
}
