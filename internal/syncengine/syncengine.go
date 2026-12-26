// Package syncengine implements manifest-based diff, push and pull between
// a local sync root and a remote prefix.
//
// Remote layout per (normalized) prefix: a manifest at prefix+"manifest.json"
// listing every file by slash RelPath and SHA-256, plus content-addressed
// file contents at prefix+"objects/"+sha256hex. Legacy Push never deletes
// remote state: remote-only entries are preserved in the new manifest.
// PushWithProgressSubsetDelete can drop explicitly selected remote-only
// entries from the manifest and best-effort delete objects no longer
// referenced by it. Errors name only paths/keys, never credential values.
package syncengine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"r2-sync/internal/config"
	"r2-sync/internal/localtree"
	"r2-sync/internal/remote"
)

// Status classifies one file in a diff Plan.
type Status string

const (
	StatusSynced     Status = "synced"
	StatusDiffers    Status = "differs"
	StatusLocalOnly  Status = "local-only"
	StatusRemoteOnly Status = "remote-only"
)

// ManifestEntry is one file recorded in a remote manifest.
type ManifestEntry struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// Manifest is the per-prefix file listing stored at prefix+"manifest.json".
type Manifest struct {
	Version int             `json:"version"`
	Files   []ManifestEntry `json:"files"`
}

// PlanEntry describes one path compared between local disk and the manifest.
type PlanEntry struct {
	RelPath             string
	Status              Status
	LocalSHA256         string
	RemoteSHA256        string
	LocalSize           int64
	RemoteSize          int64
	RemoteObjectMissing bool
}

// Plan is the result of Diff: the root plus every path's status, sorted by
// RelPath.
type Plan struct {
	Root    config.Root
	Entries []PlanEntry
}

// Result counts work actually performed. Push sets Downloaded to 0 and
// Written to 1 when the new manifest was written; Deleted counts
// remote-only manifest entries removed by PushWithProgressSubsetDelete.
// Pull counts each file downloaded and written locally; Deleted counts
// local-only files removed by PullWithProgressDelete. Failed and
// FailedPaths are filled by the WithProgress modes, which continue past
// per-file failures; the legacy abort-on-first-error Push/Pull leave them
// zero.
type Result struct {
	Uploaded    int
	Downloaded  int
	Deleted     int
	Written     int
	Failed      int
	FailedPaths []string
}

// ProgressEvent reports the outcome of one actionable file. Done,
// Failed and Total are cumulative values as of the moment the event was
// snapshotted under the progress lock; Total is the number of actionable
// files computed at the start of the operation. Err is nil on success and
// holds that file's error (paths/keys only, never secrets) on failure. In
// the parallel WithProgress modes events may complete in any order across
// files, so event order by Done is not guaranteed (the cumulative counts
// are the contract).
type ProgressEvent struct {
	RelPath string
	Done    int
	Total   int
	Failed  int
	Err     error
}

// Syncer diffs, pushes and pulls one root at a time through a Remote.
type Syncer struct {
	Remote remote.Remote
}

// NewSyncer returns a Syncer using r.
func NewSyncer(r remote.Remote) *Syncer {
	return &Syncer{Remote: r}
}

const manifestVersion = 1

// progressWorkers bounds concurrent file transfers in the WithProgress
// push/pull modes. The legacy Push/Pull modes stay sequential.
const progressWorkers = 8

func normalizePrefix(prefix string) string {
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		return prefix + "/"
	}
	return prefix
}

func manifestKey(prefix string) string {
	return normalizePrefix(prefix) + "manifest.json"
}

// ManifestKey returns the remote key of the manifest for prefix.
func ManifestKey(prefix string) string {
	return manifestKey(prefix)
}

// maxManifestSize caps a manifest read (64 MiB).
const maxManifestSize = 64 << 20

func objectsPrefix(prefix string) string {
	return normalizePrefix(prefix) + "objects/"
}

func objectKey(prefix, sha256Hex string) string {
	return objectsPrefix(prefix) + sha256Hex
}

func (s *Syncer) checkRemote() error {
	if s == nil || s.Remote == nil {
		return fmt.Errorf("sync: nil remote")
	}
	return nil
}

// LoadManifest reads the manifest for prefix. A missing manifest yields an
// empty manifest (Version 1, no files) with no error; corrupt JSON is an
// error, never silently treated as empty.
func (s *Syncer) LoadManifest(ctx context.Context, prefix string) (*Manifest, error) {
	if err := s.checkRemote(); err != nil {
		return nil, err
	}
	key := manifestKey(prefix)
	rc, err := s.Remote.Get(ctx, key)
	if err != nil {
		if errors.Is(err, remote.ErrNotExist) {
			return &Manifest{Version: manifestVersion, Files: []ManifestEntry{}}, nil
		}
		return nil, fmt.Errorf("sync: get manifest %q: %w", key, err)
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, maxManifestSize+1))
	if err != nil {
		if errors.Is(err, remote.ErrNotExist) {
			return &Manifest{Version: manifestVersion, Files: []ManifestEntry{}}, nil
		}
		return nil, fmt.Errorf("sync: read manifest %q: %w", key, err)
	}
	if len(data) > maxManifestSize {
		return nil, fmt.Errorf("sync: manifest %q exceeds %d bytes", key, maxManifestSize)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("sync: decode manifest %q: %w", key, err)
	}
	if err := validateManifest(&m); err != nil {
		return nil, err
	}
	if m.Files == nil {
		m.Files = []ManifestEntry{}
	}
	sort.Slice(m.Files, func(i, j int) bool { return m.Files[i].Path < m.Files[j].Path })
	return &m, nil
}

// validateManifest rejects a manifest that could point outside the sync
// root (absolute/parent-traversing/duplicate paths) or carry a malformed
// SHA-256. Errors name only the path and entry index, never entry values.
// SHA-256 values are normalized to lowercase.
func validateManifest(m *Manifest) error {
	if m.Version != manifestVersion {
		return fmt.Errorf("sync: manifest version %d unsupported (want %d)", m.Version, manifestVersion)
	}
	seen := make(map[string]bool, len(m.Files))
	for i := range m.Files {
		e := &m.Files[i]
		if err := validateManifestPath(e.Path); err != nil {
			return fmt.Errorf("sync: manifest entry %d (%q): %w", i, e.Path, err)
		}
		if seen[e.Path] {
			return fmt.Errorf("sync: manifest entry %d (%q): duplicate path", i, e.Path)
		}
		seen[e.Path] = true
		if e.Size < 0 {
			return fmt.Errorf("sync: manifest entry %d (%q): negative size", i, e.Path)
		}
		sha, err := normalizeSHA256(e.SHA256)
		if err != nil {
			return fmt.Errorf("sync: manifest entry %d (%q): invalid sha256", i, e.Path)
		}
		e.SHA256 = sha
	}
	return nil
}

func validateManifestPath(p string) error {
	if p == "" {
		return fmt.Errorf("empty path")
	}
	if strings.Contains(p, "\\") {
		return fmt.Errorf("path contains backslash")
	}
	if strings.HasPrefix(p, "/") || filepath.VolumeName(p) != "" || (len(p) >= 2 && p[1] == ':' && isASCIILetter(p[0])) {
		return fmt.Errorf("absolute path")
	}
	for _, seg := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return fmt.Errorf("path contains parent segment")
		}
	}
	return nil
}

func isASCIILetter(b byte) bool {
	return ('a' <= b && b <= 'z') || ('A' <= b && b <= 'Z')
}

func normalizeSHA256(s string) (string, error) {
	if len(s) != 64 {
		return "", fmt.Errorf("invalid sha256 length")
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F') {
			return "", fmt.Errorf("invalid sha256")
		}
	}
	return strings.ToLower(s), nil
}

func (s *Syncer) objectHashes(ctx context.Context, prefix string) (map[string]int64, error) {
	objPrefix := objectsPrefix(prefix)
	objs, err := s.Remote.List(ctx, objPrefix)
	if err != nil {
		return nil, fmt.Errorf("sync: list objects %q: %w", objPrefix, err)
	}
	present := make(map[string]int64, len(objs))
	for _, o := range objs {
		h := strings.TrimPrefix(o.Key, objPrefix)
		if h == "" || strings.Contains(h, "/") {
			continue
		}
		present[strings.ToLower(h)] = o.Size
	}
	return present, nil
}

// objectPresent reports whether sha is listed with exactly size bytes.
func objectPresent(present map[string]int64, sha string, size int64) bool {
	sz, ok := present[strings.ToLower(sha)]
	return ok && sz == size
}

// Diff loads the manifest and the remote object listing for root, then
// classifies every path present on either side.
func (s *Syncer) Diff(ctx context.Context, root config.Root, local []localtree.Entry) (Plan, error) {
	if err := s.checkRemote(); err != nil {
		return Plan{}, err
	}
	manifest, err := s.LoadManifest(ctx, root.RemotePrefix)
	if err != nil {
		return Plan{}, err
	}
	present, err := s.objectHashes(ctx, root.RemotePrefix)
	if err != nil {
		return Plan{}, err
	}

	localByPath := make(map[string]localtree.Entry, len(local))
	for _, e := range local {
		localByPath[e.RelPath] = e
	}
	remoteByPath := make(map[string]ManifestEntry, len(manifest.Files))
	for _, e := range manifest.Files {
		remoteByPath[e.Path] = e
	}

	pathSet := make(map[string]bool, len(localByPath)+len(remoteByPath))
	for p := range localByPath {
		pathSet[p] = true
	}
	for p := range remoteByPath {
		pathSet[p] = true
	}
	paths := make([]string, 0, len(pathSet))
	for p := range pathSet {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	entries := make([]PlanEntry, 0, len(paths))
	for _, p := range paths {
		if err := ctx.Err(); err != nil {
			return Plan{}, err
		}
		le, hasLocal := localByPath[p]
		me, hasRemote := remoteByPath[p]
		e := PlanEntry{RelPath: p}
		if hasLocal {
			e.LocalSHA256 = le.SHA256
			e.LocalSize = le.Size
		}
		if hasRemote {
			e.RemoteSHA256 = me.SHA256
			e.RemoteSize = me.Size
			_, listed := present[me.SHA256]
			e.RemoteObjectMissing = !listed
		}
		switch {
		case hasLocal && hasRemote:
			if le.SHA256 == me.SHA256 {
				e.Status = StatusSynced
			} else {
				e.Status = StatusDiffers
			}
		case hasLocal:
			e.Status = StatusLocalOnly
		default:
			e.Status = StatusRemoteOnly
		}
		entries = append(entries, e)
	}
	return Plan{Root: root, Entries: entries}, nil
}

// isPushActionable reports whether Push must (re)upload this entry: a
// local-only or differing file, or a synced file whose remote object is
// missing (repaired by re-uploading the local copy).
func isPushActionable(e PlanEntry) bool {
	return e.Status == StatusLocalOnly || e.Status == StatusDiffers ||
		(e.Status == StatusSynced && e.RemoteObjectMissing)
}

// buildManifestFiles assembles the new manifest from the full plan. A
// failed local-only entry is omitted; a failed or unselected differs or
// synced-missing entry keeps its previous remote SHA-256/size; a
// remote-only entry in deletes is omitted.
func buildManifestFiles(plan Plan, only map[string]bool, deletes map[string]bool, failed func(string) bool) []ManifestEntry {
	files := make([]ManifestEntry, 0, len(plan.Entries))
	for _, e := range plan.Entries {
		unselected := only != nil && !only[e.RelPath]
		switch {
		case e.Status == StatusRemoteOnly:
			if deletes[e.RelPath] {
				continue
			}
			files = append(files, ManifestEntry{Path: e.RelPath, SHA256: e.RemoteSHA256, Size: e.RemoteSize})
		case e.Status == StatusLocalOnly && (failed(e.RelPath) || unselected):
			continue
		case (e.Status == StatusDiffers || (e.Status == StatusSynced && e.RemoteObjectMissing)) && (failed(e.RelPath) || unselected):
			files = append(files, ManifestEntry{Path: e.RelPath, SHA256: e.RemoteSHA256, Size: e.RemoteSize})
		default:
			files = append(files, ManifestEntry{Path: e.RelPath, SHA256: e.LocalSHA256, Size: e.LocalSize})
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files
}

// writeManifest re-reads the current manifest and merges files over it by
// path: entries absent from this round are preserved, except paths in
// deletes which are dropped before files is overlaid (so a stale current
// entry cannot resurrect a deleted path; files wins when a path appears in
// both). It returns the final sorted entry list written. A missing current
// manifest counts as empty; any other re-read error aborts without
// writing. Residual race: another writer can still write between this
// re-read and the Put below; accepted for a single-user tool.
func (s *Syncer) writeManifest(ctx context.Context, prefix string, files []ManifestEntry, deletes map[string]bool) ([]ManifestEntry, error) {
	current, err := s.LoadManifest(ctx, prefix)
	if err != nil {
		return nil, err
	}
	merged := make(map[string]ManifestEntry, len(current.Files)+len(files))
	for _, f := range current.Files {
		if deletes[f.Path] {
			continue
		}
		merged[f.Path] = f
	}
	for _, f := range files {
		merged[f.Path] = f
	}
	out := make([]ManifestEntry, 0, len(merged))
	for _, f := range merged {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	data, err := json.Marshal(Manifest{Version: manifestVersion, Files: out})
	if err != nil {
		return nil, fmt.Errorf("sync: encode manifest: %w", err)
	}
	key := manifestKey(prefix)
	if err := s.Remote.Put(ctx, key, bytes.NewReader(data), int64(len(data))); err != nil {
		return nil, fmt.Errorf("sync: write manifest %q: %w", key, err)
	}
	return out, nil
}

// effectiveDeletes filters deletes down to paths whose plan entry is
// remote-only: any other path (synced, differs, local-only, or absent
// from plan) is ignored and can never be deleted. It returns the
// effective path set and the matching plan entries.
func effectiveDeletes(plan Plan, deletes map[string]bool) (map[string]bool, []PlanEntry) {
	if len(deletes) == 0 {
		return nil, nil
	}
	eff := make(map[string]bool)
	var entries []PlanEntry
	for _, e := range plan.Entries {
		if e.Status == StatusRemoteOnly && deletes[e.RelPath] {
			eff[e.RelPath] = true
			entries = append(entries, e)
		}
	}
	return eff, entries
}

// effectiveLocalDeletes filters deletes down to paths whose plan entry is
// local-only: any other path (synced, differs, remote-only, or absent
// from plan) is ignored and can never be deleted. Matching entries are
// returned in plan order.
func effectiveLocalDeletes(plan Plan, deletes map[string]bool) []PlanEntry {
	if len(deletes) == 0 {
		return nil
	}
	var entries []PlanEntry
	for _, e := range plan.Entries {
		if e.Status == StatusLocalOnly && deletes[e.RelPath] {
			entries = append(entries, e)
		}
	}
	return entries
}

// orphanObjectKeys returns the object keys of deleted entries whose
// content is not referenced by any entry of the final merged manifest.
// SHAs are normalized to lowercase and deduplicated; an invalid SHA is
// never treated as an orphan.
func orphanObjectKeys(prefix string, deleted []PlanEntry, final []ManifestEntry) []string {
	referenced := make(map[string]bool, len(final))
	for _, f := range final {
		sha := strings.ToLower(f.SHA256)
		if norm, err := normalizeSHA256(f.SHA256); err == nil {
			sha = norm
		}
		referenced[sha] = true
	}
	seen := make(map[string]bool, len(deleted))
	var keys []string
	for _, e := range deleted {
		sha, err := normalizeSHA256(e.RemoteSHA256)
		if err != nil || referenced[sha] || seen[sha] {
			continue
		}
		seen[sha] = true
		keys = append(keys, objectKey(prefix, sha))
	}
	sort.Strings(keys)
	return keys
}

// cleanupDeletedObjects best-effort deletes the objects of deleted
// manifest entries that are not referenced by the final merged manifest,
// then invokes onDeleted for every deleted entry in plan order. It runs
// only after the manifest Put succeeded; the delete context is bounded
// and detached from ctx cancellation (matching share cleanup), and delete
// errors are ignored because the manifest is already committed.
func cleanupDeletedObjects(ctx context.Context, prefix string, deleter remote.Deleter, deleted []PlanEntry, final []ManifestEntry, onDeleted func(PlanEntry)) {
	orphans := make(map[string]bool)
	for _, key := range orphanObjectKeys(prefix, deleted, final) {
		orphans[key] = true
	}
	var dctx context.Context
	var cancel context.CancelFunc
	if deleter != nil && len(orphans) > 0 {
		dctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
	}
	attempted := make(map[string]bool)
	for _, e := range deleted {
		if dctx != nil && dctx.Err() == nil {
			if sha, err := normalizeSHA256(e.RemoteSHA256); err == nil {
				key := objectKey(prefix, sha)
				if orphans[key] && !attempted[sha] {
					attempted[sha] = true
					_ = deleter.Delete(dctx, key)
				}
			}
		}
		if onDeleted != nil {
			onDeleted(e)
		}
	}
}

// Push uploads the content of every local-only and differing entry whose
// object is not already present remotely, plus synced entries whose
// remote object is missing, then writes a new manifest holding all local
// entries plus any remote-only entries unchanged. The manifest is written
// last; if a preserved remote-only object's content is missing, Push
// errors and the old manifest is left untouched. Push aborts on the first
// per-file error.
func (s *Syncer) Push(ctx context.Context, plan Plan) (Result, error) {
	return s.push(ctx, plan, nil, nil, nil, false)
}

// PushWithProgressSubset is PushWithProgressSubsetDelete with nil deletes:
// remote-only entries are always preserved.
func (s *Syncer) PushWithProgressSubset(ctx context.Context, plan Plan, only map[string]bool, onProgress func(ProgressEvent)) (Result, error) {
	return s.PushWithProgressSubsetDelete(ctx, plan, only, nil, onProgress)
}

// PushWithProgressSubsetDelete is the parallel continue-on-error Push with
// per-file progress events over a selected subset of a full plan: only
// actionable entries whose RelPath is in only (non-nil) are uploaded and
// reported (Total counts just those). The manifest is always built from
// the full plan, never from the subset, so unselected synced and
// remote-only entries are preserved, unselected differs keeps its
// previous remote SHA-256/size, and unselected local-only stays out
// (still local-only next round). A nil only selects every actionable
// entry. A file that fails is recorded in Result.Failed/FailedPaths and
// processing continues; fatal conditions (missing remote-only object,
// manifest write failure, cancellation) still return an error and leave
// the old manifest untouched.
//
// Paths in deletes are honored only when their plan entry is remote-only;
// any other path (synced, differs, local-only, or absent from plan) is
// ignored, so a non-remote-only path can never be deleted. Deleting a
// remote-only entry skips the missing-object fatal check for it, omits it
// from the new manifest (also across the writeManifest merge), counts it
// in Result.Deleted, and after the manifest Put succeeds best-effort
// deletes its object when no entry of the final merged manifest still
// references that SHA-256 and the remote implements remote.Deleter.
// Cleanup uses a bounded context independent of ctx cancellation and its
// errors never fail the Push. Progress Total includes honored deletes and
// one success event per deleted entry is reported after the manifest Put.
func (s *Syncer) PushWithProgressSubsetDelete(ctx context.Context, plan Plan, only map[string]bool, deletes map[string]bool, onProgress func(ProgressEvent)) (Result, error) {
	return s.push(ctx, plan, only, deletes, onProgress, true)
}

func (s *Syncer) push(ctx context.Context, plan Plan, only map[string]bool, deletes map[string]bool, onProgress func(ProgressEvent), continueOnError bool) (Result, error) {
	// continueOnError always dispatches to the parallel mode above this
	// sequential body, so no continue-on-error arm is reachable here.
	if continueOnError {
		return s.pushParallel(ctx, plan, only, deletes, onProgress)
	}
	if err := s.checkRemote(); err != nil {
		return Result{}, err
	}
	prefix := plan.Root.RemotePrefix
	present, err := s.objectHashes(ctx, prefix)
	if err != nil {
		return Result{}, err
	}

	var result Result
	for _, e := range plan.Entries {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if !isPushActionable(e) {
			continue
		}
		uploaded, ferr := s.uploadOne(ctx, prefix, plan.Root.LocalPath, e, present)
		if ferr != nil {
			return result, ferr
		}
		if uploaded {
			result.Uploaded++
		}
		if err := ctx.Err(); err != nil {
			return result, err
		}
	}

	for _, e := range plan.Entries {
		if e.Status != StatusRemoteOnly {
			continue
		}
		if !objectPresent(present, e.RemoteSHA256, e.RemoteSize) {
			return result, fmt.Errorf("sync: remote-only file %q references missing object %q; refusing to write manifest", e.RelPath, objectKey(prefix, e.RemoteSHA256))
		}
	}

	files := buildManifestFiles(plan, only, nil, func(string) bool { return false })
	if _, err := s.writeManifest(ctx, prefix, files, nil); err != nil {
		return result, err
	}
	result.Written = 1
	return result, nil
}

// uploadOne opens one actionable file once: it hashes that fd, seeks back,
// and re-reads it through a tee during Put, verifying the digest and byte
// count actually sent against the plan. It reports whether a Put actually
// happened (false when the object was already present with the right size).
func (s *Syncer) uploadOne(ctx context.Context, prefix, localRoot string, e PlanEntry, present map[string]int64) (bool, error) {
	full, err := localPath(localRoot, e.RelPath)
	if err != nil {
		return false, err
	}
	f, err := os.Open(full)
	if err != nil {
		return false, fmt.Errorf("sync: re-hash %q: %w", e.RelPath, err)
	}
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(h, ctxReader{ctx: ctx, r: f})
	if err != nil {
		return false, fmt.Errorf("sync: re-hash %q: %w", e.RelPath, err)
	}
	sha := hex.EncodeToString(h.Sum(nil))
	if sha != strings.ToLower(e.LocalSHA256) || size != e.LocalSize {
		return false, fmt.Errorf("sync: file %q changed since scan (scanned sha256=%s size=%d, current sha256=%s size=%d)", e.RelPath, e.LocalSHA256, e.LocalSize, sha, size)
	}
	if objectPresent(present, sha, size) {
		return false, nil
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return false, fmt.Errorf("sync: rewind %q for upload: %w", e.RelPath, err)
	}
	if err := s.putObjectVerified(ctx, prefix, e, f, size); err != nil {
		return false, err
	}
	present[sha] = size
	return true, nil
}

// countingHashWriter tees bytes into a hash while counting them.
type countingHashWriter struct {
	h hash.Hash
	n int64
}

func (w *countingHashWriter) Write(p []byte) (int, error) {
	n, err := w.h.Write(p)
	w.n += int64(n)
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

// putObjectVerified Puts body (a file positioned at its start) under the
// plan SHA-256 key through a tee, then verifies the digest and byte count
// actually read against the plan SHA-256/size.
func (s *Syncer) putObjectVerified(ctx context.Context, prefix string, e PlanEntry, body io.Reader, expectSize int64) error {
	key := objectKey(prefix, strings.ToLower(e.LocalSHA256))
	cw := &countingHashWriter{h: sha256.New()}
	if err := s.Remote.Put(ctx, key, io.TeeReader(body, cw), expectSize); err != nil {
		return fmt.Errorf("sync: upload %q to %q: %w", e.RelPath, key, err)
	}
	got := hex.EncodeToString(cw.h.Sum(nil))
	if got != strings.ToLower(e.LocalSHA256) || cw.n != e.LocalSize {
		return fmt.Errorf("sync: upload %q to %q failed verification (want sha256=%s size=%d, uploaded sha256=%s size=%d)", e.RelPath, key, e.LocalSHA256, e.LocalSize, got, cw.n)
	}
	return nil
}

// Pull downloads every differing and remote-only entry to its local path,
// verifying the SHA-256 as it streams to a temp file in the destination
// directory before renaming it into place. Local-only and synced entries
// are left untouched and Pull deletes nothing. Pull aborts on the first
// per-file error.
func (s *Syncer) Pull(ctx context.Context, plan Plan) (Result, error) {
	return s.pull(ctx, plan, nil, nil, false)
}

// PullWithProgress is PullWithProgressDelete with nil deletes: local-only
// entries are never deleted. It reports per-file progress events and
// continues past per-file failures: a file that fails to download is
// recorded in Result.Failed/FailedPaths, its temp file is removed, and
// processing continues with the next file. On completion of every file it
// returns the full Result and a nil error even when Failed > 0. Context
// cancellation stops immediately with ctx.Err().
func (s *Syncer) PullWithProgress(ctx context.Context, plan Plan, onProgress func(ProgressEvent)) (Result, error) {
	return s.PullWithProgressDelete(ctx, plan, nil, onProgress)
}

// PullWithProgressDelete is PullWithProgress plus deletion of selected
// local-only entries from the local root (plan.Root.LocalPath only, never
// PullLocalPath). Downloads remain limited to differing and remote-only
// entries; paths in deletes are honored only when their plan entry is
// local-only, so any other path (synced, differs, remote-only, or absent
// from plan) is ignored and never deleted, and a delete never makes a
// local-only entry downloadable. Progress Total is the number of
// download-actionable entries plus honored deletes, computed at the
// start.
//
// After every download worker finishes and while ctx is still alive,
// honored deletes run in plan order: each path is resolved with
// localPath under plan.Root.LocalPath, removed with os.Remove (a missing
// file counts as success, so deletion is idempotent), counted in
// Result.Deleted, and reported as one success progress event (Done
// continues from downloads). Empty parent directories left behind are
// pruned best-effort up to but never including Root.LocalPath. A delete
// failure is recorded in Result.Failed/FailedPaths and processing
// continues with the next delete; deletion errors never fail the Pull.
// Each delete checks ctx.Err() first: cancellation returns the Result
// accumulated so far (including Deleted for files already removed) and
// ctx.Err(), leaving the remaining local-only files untouched. Pull
// never writes the manifest or modifies remote state; the remote is
// only read for downloads.
func (s *Syncer) PullWithProgressDelete(ctx context.Context, plan Plan, deletes map[string]bool, onProgress func(ProgressEvent)) (Result, error) {
	return s.pull(ctx, plan, deletes, onProgress, true)
}

func (s *Syncer) pull(ctx context.Context, plan Plan, deletes map[string]bool, onProgress func(ProgressEvent), continueOnError bool) (Result, error) {
	if continueOnError {
		return s.pullParallel(ctx, plan, deletes, onProgress)
	}
	if err := s.checkRemote(); err != nil {
		return Result{}, err
	}
	// Legacy mode only (continue-on-error dispatches to pullParallel
	// above, so no continue arm is reachable here; onProgress is nil).
	prefix := plan.Root.RemotePrefix
	var result Result
	for _, e := range plan.Entries {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if e.Status != StatusDiffers && e.Status != StatusRemoteOnly {
			continue
		}
		if ferr := s.downloadOne(ctx, prefix, pullDest(plan.Root), e, &result); ferr != nil {
			return result, ferr
		}
		if err := ctx.Err(); err != nil {
			return result, err
		}
	}
	return result, nil
}

// downloadOne fetches one actionable entry, verifies its hash into a temp
// file in the destination directory, then renames it into place.
func (s *Syncer) downloadOne(ctx context.Context, prefix, localRoot string, e PlanEntry, result *Result) error {
	key := objectKey(prefix, e.RemoteSHA256)
	rc, err := s.Remote.Get(ctx, key)
	if err != nil {
		return fmt.Errorf("sync: download %q from %q: %w", e.RelPath, key, err)
	}
	dest, err := localPath(localRoot, e.RelPath)
	if err != nil {
		rc.Close()
		return err
	}
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		rc.Close()
		return fmt.Errorf("sync: create directory for %q: %w", e.RelPath, err)
	}
	tmp, err := os.CreateTemp(dir, ".r2-sync-pull-*")
	if err != nil {
		rc.Close()
		return fmt.Errorf("sync: create temp file for %q: %w", e.RelPath, err)
	}
	tmpName := tmp.Name()
	h := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(tmp, h), ctxReader{ctx: ctx, r: rc})
	closeErr := tmp.Close()
	rc.Close()
	if copyErr != nil {
		os.Remove(tmpName)
		return fmt.Errorf("sync: download %q from %q: %w", e.RelPath, key, copyErr)
	}
	if closeErr != nil {
		os.Remove(tmpName)
		return fmt.Errorf("sync: write temp file for %q: %w", e.RelPath, closeErr)
	}
	got := hex.EncodeToString(h.Sum(nil))
	if got != strings.ToLower(e.RemoteSHA256) {
		os.Remove(tmpName)
		return fmt.Errorf("sync: file %q hash mismatch after download (want sha256=%s, got sha256=%s)", e.RelPath, e.RemoteSHA256, got)
	}
	mode := os.FileMode(0o644)
	if st, serr := os.Lstat(dest); serr == nil {
		mode = st.Mode().Perm()
	}
	if err := os.Chmod(tmpName, mode); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("sync: set permissions for %q: %w", e.RelPath, err)
	}
	if err := renameReplace(tmpName, dest); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("sync: install downloaded file %q: %w", e.RelPath, err)
	}
	result.Downloaded++
	result.Written++
	return nil
}

// pullDest returns where Pull writes: PullLocalPath when set, else LocalPath.
func pullDest(root config.Root) string {
	if root.PullLocalPath != "" {
		return root.PullLocalPath
	}
	return root.LocalPath
}

// localPath joins relSlash under rootPath and verifies the result stays
// inside the root (defense in depth behind manifest validation).
func localPath(rootPath, relSlash string) (string, error) {
	joined := filepath.Join(rootPath, filepath.FromSlash(relSlash))
	absRoot, err := filepath.Abs(rootPath)
	if err != nil {
		return "", fmt.Errorf("sync: resolve root for %q: %w", relSlash, err)
	}
	absJoined, err := filepath.Abs(joined)
	if err != nil {
		return "", fmt.Errorf("sync: resolve path %q: %w", relSlash, err)
	}
	rel, err := filepath.Rel(absRoot, absJoined)
	if err != nil {
		return "", fmt.Errorf("sync: resolve path %q: %w", relSlash, err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("sync: path %q escapes sync root", relSlash)
	}
	return joined, nil
}

func hashLocalFile(ctx context.Context, path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(h, ctxReader{ctx: ctx, r: f})
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), size, nil
}

// renameReplace moves src over dst. If a direct rename fails (Windows
// refuses to rename over an existing file in some cases), the existing
// dst is first moved aside to a backup temp in the same directory, src is
// renamed in, and the backup is restored if that second rename fails.
// The original dst is never deleted before its replacement is in place.
func renameReplace(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	dir := filepath.Dir(dst)
	bf, err := os.CreateTemp(dir, ".r2-sync-pull-backup-*")
	if err != nil {
		return err
	}
	backup := bf.Name()
	bf.Close()
	os.Remove(backup)
	if err := os.Rename(dst, backup); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err != nil {
		_ = os.Rename(backup, dst)
		return err
	}
	os.Remove(backup)
	return nil
}

// progressState accumulates Result counters for the parallel WithProgress
// modes. Counters are updated and snapshotted under the mutex; the
// callback is invoked after unlocking so a slow callback cannot block
// other workers (event order by Done is therefore not guaranteed).
type progressState struct {
	mu          sync.Mutex
	done        int
	uploaded    int
	downloaded  int
	deleted     int
	written     int
	failed      int
	failedPaths []string
	failedSet   map[string]bool
}

func (st *progressState) recordSuccess(rel string, total int, onProgress func(ProgressEvent), uploaded, downloaded, written int) {
	st.mu.Lock()
	st.done++
	st.uploaded += uploaded
	st.downloaded += downloaded
	st.written += written
	ev := ProgressEvent{RelPath: rel, Done: st.done, Total: total, Failed: st.failed}
	st.mu.Unlock()
	if onProgress != nil {
		onProgress(ev)
	}
}

// recordDeleteSuccess counts one removed local-only file: Done and
// Deleted advance together and a success event is emitted with the same
// cumulative counters.
func (st *progressState) recordDeleteSuccess(rel string, total int, onProgress func(ProgressEvent)) {
	st.mu.Lock()
	st.done++
	st.deleted++
	ev := ProgressEvent{RelPath: rel, Done: st.done, Total: total, Failed: st.failed}
	st.mu.Unlock()
	if onProgress != nil {
		onProgress(ev)
	}
}

func (st *progressState) recordFailure(rel string, total int, onProgress func(ProgressEvent), ferr error, downloaded int) {
	st.mu.Lock()
	st.done++
	st.downloaded += downloaded
	st.failed++
	st.failedPaths = append(st.failedPaths, rel)
	if st.failedSet == nil {
		st.failedSet = make(map[string]bool)
	}
	st.failedSet[rel] = true
	ev := ProgressEvent{RelPath: rel, Done: st.done, Total: total, Failed: st.failed, Err: ferr}
	st.mu.Unlock()
	if onProgress != nil {
		onProgress(ev)
	}
}

func (st *progressState) hasFailed(rel string) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.failedSet[rel]
}

func (st *progressState) result() Result {
	st.mu.Lock()
	var sorted []string
	if st.failedPaths != nil {
		sorted = append(sorted, st.failedPaths...)
	}
	res := Result{
		Uploaded:    st.uploaded,
		Downloaded:  st.downloaded,
		Deleted:     st.deleted,
		Written:     st.written,
		Failed:      st.failed,
		FailedPaths: sorted,
	}
	st.mu.Unlock()
	sort.Strings(sorted)
	return res
}

// prepUpload re-hashes one entry and checks it against the scan, exactly
// as uploadOne does before its present-object shortcut. The worker's
// tee-verify during Put is still the success decision.
func (s *Syncer) prepUpload(ctx context.Context, localRoot string, e PlanEntry) (string, int64, error) {
	full, err := localPath(localRoot, e.RelPath)
	if err != nil {
		return "", 0, err
	}
	sha, size, err := hashLocalFile(ctx, full)
	if err != nil {
		return "", 0, fmt.Errorf("sync: re-hash %q: %w", e.RelPath, err)
	}
	if sha != strings.ToLower(e.LocalSHA256) || size != e.LocalSize {
		return "", 0, fmt.Errorf("sync: file %q changed since scan (scanned sha256=%s size=%d, current sha256=%s size=%d)", e.RelPath, e.LocalSHA256, e.LocalSize, sha, size)
	}
	return sha, size, nil
}

// putObjectFile opens and uploads one prepared entry through the same
// tee-verify as the sequential path.
func (s *Syncer) putObjectFile(ctx context.Context, prefix, localRoot string, e PlanEntry, sha string, size int64) error {
	full, err := localPath(localRoot, e.RelPath)
	if err != nil {
		return err
	}
	f, err := os.Open(full)
	if err != nil {
		return fmt.Errorf("sync: open %q for upload: %w", e.RelPath, err)
	}
	defer f.Close()
	return s.putObjectVerified(ctx, prefix, e, f, size)
}

type parallelPushJob struct {
	entry PlanEntry
	sha   string
	size  int64
}

// pushParallel is the parallel continue-on-error push: preparation
// (re-hash, present-object skip) runs sequentially in plan order, then up
// to progressWorkers goroutines Put objects concurrently. Entries that
// share one SHA-256 upload once (the first in plan order); duplicates
// resolve from that primary's outcome so Result and the manifest match
// the sequential result. Manifest assembly after every worker has joined
// uses the same rules as the sequential push. deletes filters to
// remote-only plan entries; those entries skip the missing-object check,
// are dropped from the manifest, and their orphaned objects are cleaned
// up best-effort after the manifest Put succeeds, with one progress event
// per deleted entry (Total includes uploads plus honored deletes).
func (s *Syncer) pushParallel(ctx context.Context, plan Plan, only map[string]bool, deletes map[string]bool, onProgress func(ProgressEvent)) (Result, error) {
	if err := s.checkRemote(); err != nil {
		return Result{}, err
	}
	prefix := plan.Root.RemotePrefix
	effDeletes, deleted := effectiveDeletes(plan, deletes)
	inSubset := func(e PlanEntry) bool { return only == nil || only[e.RelPath] }
	total := len(deleted)
	for _, e := range plan.Entries {
		if isPushActionable(e) && inSubset(e) {
			total++
		}
	}
	present, err := s.objectHashes(ctx, prefix)
	if err != nil {
		return Result{}, err
	}

	state := &progressState{}
	type dupRef struct {
		entry PlanEntry
		sha   string
	}
	var queue []parallelPushJob
	var dups []dupRef
	queued := make(map[string]bool)
	for _, e := range plan.Entries {
		if err := ctx.Err(); err != nil {
			return state.result(), err
		}
		if !isPushActionable(e) {
			continue
		}
		if !inSubset(e) {
			continue
		}
		sha, size, perr := s.prepUpload(ctx, plan.Root.LocalPath, e)
		if perr != nil {
			state.recordFailure(e.RelPath, total, onProgress, perr, 0)
			continue
		}
		if objectPresent(present, sha, size) {
			state.recordSuccess(e.RelPath, total, onProgress, 0, 0, 0)
			continue
		}
		if queued[sha] {
			dups = append(dups, dupRef{entry: e, sha: sha})
			continue
		}
		queued[sha] = true
		queue = append(queue, parallelPushJob{entry: e, sha: sha, size: size})
	}

	jobs := make(chan parallelPushJob, len(queue))
	for _, j := range queue {
		jobs <- j
	}
	close(jobs)

	var resMu sync.Mutex
	primaryErr := make(map[string]error)
	var uploadedSHAs []parallelPushJob
	workers := progressWorkers
	if len(queue) < workers {
		workers = len(queue)
	}
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobs {
				if err := ctx.Err(); err != nil {
					return
				}
				ferr := s.putObjectFile(ctx, prefix, plan.Root.LocalPath, job.entry, job.sha, job.size)
				if ferr != nil {
					if ctx.Err() != nil {
						return
					}
					resMu.Lock()
					primaryErr[job.sha] = ferr
					resMu.Unlock()
					state.recordFailure(job.entry.RelPath, total, onProgress, ferr, 0)
					continue
				}
				resMu.Lock()
				uploadedSHAs = append(uploadedSHAs, job)
				resMu.Unlock()
				state.recordSuccess(job.entry.RelPath, total, onProgress, 1, 0, 0)
			}
		}()
	}
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return state.result(), err
	}
	for _, d := range dups {
		if ferr, failed := primaryErr[d.sha]; failed {
			state.recordFailure(d.entry.RelPath, total, onProgress, ferr, 0)
		} else {
			state.recordSuccess(d.entry.RelPath, total, onProgress, 0, 0, 0)
		}
		if err := ctx.Err(); err != nil {
			return state.result(), err
		}
	}
	for _, job := range uploadedSHAs {
		present[job.sha] = job.size
	}

	for _, e := range plan.Entries {
		if e.Status != StatusRemoteOnly {
			continue
		}
		if effDeletes[e.RelPath] {
			continue
		}
		if !objectPresent(present, e.RemoteSHA256, e.RemoteSize) {
			return state.result(), fmt.Errorf("sync: remote-only file %q references missing object %q; refusing to write manifest", e.RelPath, objectKey(prefix, e.RemoteSHA256))
		}
	}

	files := buildManifestFiles(plan, only, effDeletes, func(rel string) bool { return state.hasFailed(rel) })
	final, err := s.writeManifest(ctx, prefix, files, effDeletes)
	if err != nil {
		return state.result(), err
	}
	if len(deleted) > 0 {
		var deleter remote.Deleter
		if d, ok := s.Remote.(remote.Deleter); ok {
			deleter = d
		}
		cleanupDeletedObjects(ctx, prefix, deleter, deleted, final, func(e PlanEntry) {
			state.recordSuccess(e.RelPath, total, onProgress, 0, 0, 0)
		})
	}
	result := state.result()
	result.Deleted = len(deleted)
	result.Written = 1
	return result, nil
}

// pullParallel is the parallel form of PullWithProgressDelete: up to
// progressWorkers goroutines run the unchanged downloadOne per actionable
// file (each with its own Result sink) and counters merge under lock;
// honored local-only deletes then run sequentially in plan order.
func (s *Syncer) pullParallel(ctx context.Context, plan Plan, deletes map[string]bool, onProgress func(ProgressEvent)) (Result, error) {
	if err := s.checkRemote(); err != nil {
		return Result{}, err
	}
	prefix := plan.Root.RemotePrefix
	var actionable []PlanEntry
	for _, e := range plan.Entries {
		if e.Status == StatusDiffers || e.Status == StatusRemoteOnly {
			actionable = append(actionable, e)
		}
	}
	localDeletes := effectiveLocalDeletes(plan, deletes)
	total := len(actionable) + len(localDeletes)
	state := &progressState{}

	jobs := make(chan PlanEntry, len(actionable))
	for _, e := range actionable {
		jobs <- e
	}
	close(jobs)

	workers := progressWorkers
	if len(actionable) < workers {
		workers = len(actionable)
	}
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for e := range jobs {
				if err := ctx.Err(); err != nil {
					return
				}
				var local Result
				ferr := s.downloadOne(ctx, prefix, pullDest(plan.Root), e, &local)
				if ferr != nil {
					if ctx.Err() != nil {
						return
					}
					state.recordFailure(e.RelPath, total, onProgress, ferr, local.Downloaded)
					continue
				}
				state.recordSuccess(e.RelPath, total, onProgress, 0, local.Downloaded, local.Written)
			}
		}()
	}
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return state.result(), err
	}

	for _, e := range localDeletes {
		if err := ctx.Err(); err != nil {
			return state.result(), err
		}
		full, lerr := localPath(plan.Root.LocalPath, e.RelPath)
		if lerr != nil {
			state.recordFailure(e.RelPath, total, onProgress, lerr, 0)
			continue
		}
		if rerr := os.Remove(full); rerr != nil && !os.IsNotExist(rerr) {
			state.recordFailure(e.RelPath, total, onProgress, fmt.Errorf("sync: delete local-only file %q: %w", e.RelPath, rerr), 0)
			continue
		}
		state.recordDeleteSuccess(e.RelPath, total, onProgress)
		pruneEmptyParents(plan.Root.LocalPath, full)
	}
	return state.result(), nil
}

// pruneEmptyParents removes empty directories upward from the parent of
// removedPath, stopping at (and never removing) rootPath or at the first
// os.Remove failure (non-empty, missing, permission). It is best-effort
// and only walks ancestors that stay inside rootPath.
func pruneEmptyParents(rootPath, removedPath string) {
	rootAbs, err := filepath.Abs(rootPath)
	if err != nil {
		return
	}
	dir, err := filepath.Abs(filepath.Dir(removedPath))
	if err != nil {
		return
	}
	for {
		rel, rerr := filepath.Rel(rootAbs, dir)
		if rerr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return
		}
		if err := os.Remove(dir); err != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}
