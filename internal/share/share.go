// Package share uploads a local file or folder to remote storage under
// Share/<id>/ and returns an expiring presigned download URL. Folders are
// zipped into a single object; forbidden files are dropped according to
// the share policy before anything is uploaded.
package share

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"r2-sync/internal/customcfg"
	"r2-sync/internal/remote"
)

// maxExpiry is the presign ceiling (7 days).
const maxExpiry = 7 * 24 * time.Hour

// Service shares local files/folders through a Remote that also
// implements remote.Presigner.
type Service struct {
	Remote remote.Remote
	Policy customcfg.SharePolicy
}

// Result describes one completed share.
type Result struct {
	ID        string
	Key       string
	URL       string
	ExpiresAt time.Time
	Files     int
	Bytes     int64
	Skipped   []string
}

// ProgressEvent is emitted after each file is zipped (folder) or once
// after a successful Put (single file).
type ProgressEvent struct {
	RelPath string
	Done    int
	Total   int
}

type shareFile struct {
	full string
	rel  string // slash-separated, relative to the shared folder
	size int64
	mod  time.Time
}

// Share uploads path (a regular file or a folder) and returns a
// presigned URL valid for expiry. onProgress may be nil.
func (s *Service) Share(ctx context.Context, path string, expiry time.Duration, onProgress func(ProgressEvent)) (Result, error) {
	if expiry <= 0 || expiry > maxExpiry {
		return Result{}, fmt.Errorf("share: expiry %s out of range (must be > 0 and <= %s)", expiry, maxExpiry)
	}
	presigner, ok := s.Remote.(remote.Presigner)
	if !ok {
		return Result{}, fmt.Errorf("share: remote does not support presign (no PresignGet)")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return Result{}, fmt.Errorf("share: stat %q: %w", path, err)
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	abs, err := filepath.Abs(path)
	if err != nil {
		return Result{}, fmt.Errorf("share: resolve %q: %w", path, err)
	}
	base := filepath.Base(abs)

	// Every component of the shared path is checked, including the shared
	// root itself (final component): components under home are checked
	// relative to home; outside home every component except the volume.
	if rule, excluded := excludedRule(s.Policy, strings.Join(sharedPathComponents(abs), "/")); excluded {
		return Result{}, fmt.Errorf("share: %q is excluded by rule %q", path, rule)
	}

	id, err := randomID()
	if err != nil {
		return Result{}, fmt.Errorf("share: generate id for %q: %w", path, err)
	}

	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		return Result{}, fmt.Errorf("share: nothing to share: %q is a symbolic link", path)
	case info.IsDir():
		return s.shareFolder(ctx, presigner, path, abs, base, id, expiry, onProgress)
	case info.Mode().IsRegular():
		return s.shareFile(ctx, presigner, path, abs, base, id, expiry, onProgress)
	default:
		return Result{}, fmt.Errorf("share: nothing to share: %q is not a regular file or directory", path)
	}
}

func (s *Service) shareFile(ctx context.Context, presigner remote.Presigner, origPath, abs, base, id string, expiry time.Duration, onProgress func(ProgressEvent)) (Result, error) {
	info, err := os.Lstat(abs)
	if err != nil {
		return Result{}, fmt.Errorf("share: stat %q: %w", origPath, err)
	}
	key := "Share/" + id + "/" + base
	f, err := os.Open(abs)
	if err != nil {
		return Result{}, fmt.Errorf("share: open %q: %w", base, err)
	}
	defer f.Close()
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	counter := &countingReader{r: ctxReader{ctx: ctx, r: f}}
	if err := s.Remote.Put(ctx, key, counter, info.Size()); err != nil {
		return Result{}, fmt.Errorf("share: put %q: %w", key, err)
	}
	if counter.n != info.Size() {
		s.cleanupObject(ctx, key)
		return Result{}, fmt.Errorf("share: put %q uploaded %d bytes, want %d", key, counter.n, info.Size())
	}
	if onProgress != nil {
		onProgress(ProgressEvent{RelPath: base, Done: 1, Total: 1})
	}
	if err := ctx.Err(); err != nil {
		s.cleanupObject(ctx, key)
		return Result{}, err
	}
	url, err := presigner.PresignGet(ctx, key, expiry)
	if err != nil {
		s.cleanupObject(ctx, key)
		return Result{}, fmt.Errorf("share: presign %q: %w", key, err)
	}
	return Result{
		ID:        id,
		Key:       key,
		URL:       url,
		ExpiresAt: time.Now().UTC().Add(expiry),
		Files:     1,
		Bytes:     counter.n,
		Skipped:   []string{},
	}, nil
}

func (s *Service) shareFolder(ctx context.Context, presigner remote.Presigner, origPath, abs, base, id string, expiry time.Duration, onProgress func(ProgressEvent)) (Result, error) {
	files, skipped, err := s.collect(ctx, abs)
	if err != nil {
		return Result{}, err
	}
	if len(files) == 0 {
		return Result{}, fmt.Errorf("share: nothing to share: %q has no shareable files", origPath)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].rel < files[j].rel })
	sort.Strings(skipped)

	tmpDir, err := os.MkdirTemp("", "share-*")
	if err != nil {
		return Result{}, fmt.Errorf("share: create temp dir for %q: %w", origPath, err)
	}
	defer os.RemoveAll(tmpDir)
	tmpPath := filepath.Join(tmpDir, "share.zip")

	size, err := zipFolder(ctx, tmpPath, base, files, onProgress)
	if err != nil {
		return Result{}, err
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	key := "Share/" + id + "/" + base + ".zip"
	zf, err := os.Open(tmpPath)
	if err != nil {
		return Result{}, fmt.Errorf("share: open zip for %q: %w", key, err)
	}
	defer zf.Close()
	if err := s.Remote.Put(ctx, key, zf, size); err != nil {
		return Result{}, fmt.Errorf("share: put %q: %w", key, err)
	}
	if err := ctx.Err(); err != nil {
		s.cleanupObject(ctx, key)
		return Result{}, err
	}
	url, err := presigner.PresignGet(ctx, key, expiry)
	if err != nil {
		s.cleanupObject(ctx, key)
		return Result{}, fmt.Errorf("share: presign %q: %w", key, err)
	}
	return Result{
		ID:        id,
		Key:       key,
		URL:       url,
		ExpiresAt: time.Now().UTC().Add(expiry),
		Files:     len(files),
		Bytes:     size,
		Skipped:   skipped,
	}, nil
}

// collect walks root without following symlinks, returning the files to
// include and the slash relpaths that were pruned or skipped.
func (s *Service) collect(ctx context.Context, root string) ([]shareFile, []string, error) {
	var files []shareFile
	var skipped []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if p == root {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return fmt.Errorf("share: relative path for %q: %w", p, err)
		}
		relSlash := filepath.ToSlash(rel)

		if d.Type()&fs.ModeSymlink != 0 {
			skipped = append(skipped, relSlash)
			return nil
		}
		if d.IsDir() {
			if _, excluded := excludedRule(s.Policy, relSlash); excluded {
				skipped = append(skipped, relSlash)
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return fmt.Errorf("share: stat %q: %w", relSlash, err)
		}
		if !info.Mode().IsRegular() {
			skipped = append(skipped, relSlash)
			return nil
		}
		if _, excluded := excludedRule(s.Policy, relSlash); excluded {
			skipped = append(skipped, relSlash)
			return nil
		}
		files = append(files, shareFile{full: p, rel: relSlash, size: info.Size(), mod: info.ModTime()})
		return nil
	})
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, nil, ctxErr
		}
		return nil, nil, err
	}
	if skipped == nil {
		skipped = []string{}
	}
	return files, skipped, nil
}

func zipFolder(ctx context.Context, tmpPath, folderName string, files []shareFile, onProgress func(ProgressEvent)) (int64, error) {
	out, err := os.Create(tmpPath)
	if err != nil {
		return 0, fmt.Errorf("share: create zip temp: %w", err)
	}
	zw := zip.NewWriter(out)
	for i, f := range files {
		if err := ctx.Err(); err != nil {
			zw.Close()
			out.Close()
			return 0, err
		}
		if err := zipOne(ctx, zw, folderName+"/"+f.rel, f); err != nil {
			zw.Close()
			out.Close()
			return 0, err
		}
		if onProgress != nil {
			onProgress(ProgressEvent{RelPath: f.rel, Done: i + 1, Total: len(files)})
		}
	}
	if err := ctx.Err(); err != nil {
		zw.Close()
		out.Close()
		return 0, err
	}
	if err := zw.Close(); err != nil {
		out.Close()
		return 0, fmt.Errorf("share: finish zip: %w", err)
	}
	if err := out.Close(); err != nil {
		return 0, fmt.Errorf("share: close zip temp: %w", err)
	}
	st, err := os.Stat(tmpPath)
	if err != nil {
		return 0, fmt.Errorf("share: stat zip temp: %w", err)
	}
	return st.Size(), nil
}

func zipOne(ctx context.Context, zw *zip.Writer, entryName string, f shareFile) error {
	in, err := os.Open(f.full)
	if err != nil {
		return fmt.Errorf("share: read %q: %w", f.rel, err)
	}
	defer in.Close()
	// Zip entries are slash-separated; a backslash in a file name (e.g.
	// from a Windows path) is replaced so it cannot forge a directory.
	entryName = strings.ReplaceAll(entryName, "\\", "_")
	hdr := &zip.FileHeader{Name: entryName, Method: zip.Deflate, Modified: f.mod}
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		return fmt.Errorf("share: zip %q: %w", f.rel, err)
	}
	if _, err := io.Copy(w, ctxReader{ctx: ctx, r: in}); err != nil {
		return fmt.Errorf("share: read %q: %w", f.rel, err)
	}
	return nil
}

func randomID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// sharedPathComponents returns the path components to exclude-check: the
// components under home when abs is inside home, otherwise every component
// except the volume.
func sharedPathComponents(abs string) []string {
	check := abs
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if rel, err := filepath.Rel(home, abs); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			check = rel
		}
	}
	check = strings.TrimPrefix(check, filepath.VolumeName(check))
	parts := strings.FieldsFunc(check, func(r rune) bool {
		return r == rune(filepath.Separator) || r == '/'
	})
	out := parts[:0]
	for _, p := range parts {
		if p != "." {
			out = append(out, p)
		}
	}
	return out
}

// countingReader counts bytes actually read through it.
type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// ctxReader aborts a stream copy when ctx is cancelled, checked per chunk.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (cr ctxReader) Read(p []byte) (int, error) {
	if err := cr.ctx.Err(); err != nil {
		return 0, err
	}
	return cr.r.Read(p)
}

// cleanupObject best-effort deletes a just-put object when the share
// cannot complete (presign failure, cancellation, byte mismatch).
func (s *Service) cleanupObject(ctx context.Context, key string) {
	deleter, ok := s.Remote.(remote.Deleter)
	if !ok {
		return
	}
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	_ = deleter.Delete(dctx, key)
}

var buildOutputs = map[string]bool{
	"dist": true, "build": true, "out": true, "target": true, ".next": true, ".cache": true,
}

var pythonCacheDirs = map[string]bool{
	"__pycache__": true, "venv": true, ".venv": true,
}

var osJunk = map[string]bool{
	".ds_store": true, "thumbs.db": true, "desktop.ini": true,
}

// excludedRule reports the first rule that excludes any component of the
// slash-separated relpath. Name comparisons are case-insensitive.
// envFiles and secretKeys are hard rules: they apply regardless of the
// policy map. An empty policy map turns every other rule on; a non-empty
// map keeps the previous behavior (absent rules are off).
func excludedRule(policy customcfg.SharePolicy, relSlash string) (string, bool) {
	ruleOn := func(rule string) bool {
		if len(policy.Exclude) == 0 {
			return true
		}
		return policy.Excluded(rule)
	}
	for _, comp := range strings.Split(relSlash, "/") {
		if comp == "" || comp == "." {
			continue
		}
		if isEnvName(comp) {
			return "envFiles", true
		}
		if isSecretKey(comp) {
			return "secretKeys", true
		}
		if ruleOn("vcs") && isVCS(comp) {
			return "vcs", true
		}
		if ruleOn("nodeModules") && strings.EqualFold(comp, "node_modules") {
			return "nodeModules", true
		}
		if ruleOn("buildOutputs") && buildOutputs[strings.ToLower(comp)] {
			return "buildOutputs", true
		}
		if ruleOn("pythonCache") && isPythonCache(comp) {
			return "pythonCache", true
		}
		if ruleOn("osJunk") && osJunk[strings.ToLower(comp)] {
			return "osJunk", true
		}
		if ruleOn("logsTemp") && isLogsTemp(comp) {
			return "logsTemp", true
		}
	}
	return "", false
}

func isEnvName(comp string) bool {
	if strings.EqualFold(comp, ".env") {
		return true
	}
	return len(comp) >= 5 && strings.EqualFold(comp[:5], ".env.")
}

func isSecretKey(comp string) bool {
	lower := strings.ToLower(comp)
	for _, prefix := range []string{"id_rsa", "id_ed25519", "id_ecdsa", "id_dsa"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	for _, seg := range []string{".pem", ".key", ".p12", ".pfx", ".p8"} {
		if strings.Contains(lower, seg) {
			return true
		}
	}
	return false
}

func isVCS(comp string) bool {
	return strings.EqualFold(comp, ".git") || strings.EqualFold(comp, ".svn") || strings.EqualFold(comp, ".hg")
}

func isPythonCache(comp string) bool {
	if pythonCacheDirs[strings.ToLower(comp)] {
		return true
	}
	switch strings.ToLower(path.Ext(comp)) {
	case ".pyc", ".pyo":
		return true
	}
	return false
}

func isLogsTemp(comp string) bool {
	switch strings.ToLower(path.Ext(comp)) {
	case ".log", ".tmp":
		return true
	}
	return false
}
