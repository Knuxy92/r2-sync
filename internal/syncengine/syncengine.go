// Package syncengine implements manifest-based diff, push and pull between
// a local sync root and a remote prefix.
//
// Remote layout per (normalized) prefix: a manifest at prefix+"manifest.json"
// listing every file by slash RelPath and SHA-256, plus content-addressed
// file contents at prefix+"objects/"+sha256hex. Push never deletes remote
// state: remote-only entries are preserved in the new manifest. Errors name
// only paths/keys, never credential values.
package syncengine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"storage-cf/internal/config"
	"storage-cf/internal/localtree"
	"storage-cf/internal/remote"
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
// Written to 1 when the new manifest was written; Pull counts each file
// downloaded and written locally. Failed and FailedPaths are filled by the
// WithProgress modes, which continue past per-file failures; the legacy
// abort-on-first-error Push/Pull leave them zero.
type Result struct {
	Uploaded    int
	Downloaded  int
	Written     int
	Failed      int
	FailedPaths []string
}

// ProgressAction identifies which operation a ProgressEvent belongs to.
type ProgressAction string

const (
	ProgressPush ProgressAction = "push"
	ProgressPull ProgressAction = "pull"
)

// ProgressEvent reports the outcome of one actionable file. Done and
// Failed are cumulative up to and including this event; Total is the number
// of actionable files computed at the start of the operation. Err is nil
// on success and holds that file's error (paths/keys only, never secrets)
// on failure. In the parallel WithProgress modes events may complete in
// any order across files (Done/Failed cumulative counts, not file order,
// are the contract); callbacks are never invoked concurrently.
type ProgressEvent struct {
	Action  ProgressAction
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
	data, err := io.ReadAll(rc)
	if err != nil {
		return nil, fmt.Errorf("sync: read manifest %q: %w", key, err)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("sync: decode manifest %q: %w", key, err)
	}
	if m.Files == nil {
		m.Files = []ManifestEntry{}
	}
	sort.Slice(m.Files, func(i, j int) bool { return m.Files[i].Path < m.Files[j].Path })
	return &m, nil
}

func (s *Syncer) objectHashes(ctx context.Context, prefix string) (map[string]bool, error) {
	objPrefix := objectsPrefix(prefix)
	objs, err := s.Remote.List(ctx, objPrefix)
	if err != nil {
		return nil, fmt.Errorf("sync: list objects %q: %w", objPrefix, err)
	}
	present := make(map[string]bool, len(objs))
	for _, o := range objs {
		h := strings.TrimPrefix(o.Key, objPrefix)
		if h == "" || strings.Contains(h, "/") {
			continue
		}
		present[h] = true
	}
	return present, nil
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
			e.RemoteObjectMissing = !present[me.SHA256]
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

// Push uploads the content of every local-only and differing entry whose
// object is not already present remotely, then writes a new manifest
// holding all local entries plus any remote-only entries unchanged. The
// manifest is written last; if a preserved remote-only object's content is
// missing, Push errors and the old manifest is left untouched. Push aborts
// on the first per-file error.
func (s *Syncer) Push(ctx context.Context, plan Plan) (Result, error) {
	return s.push(ctx, plan, nil, nil, false)
}

// PushWithProgress is Push with per-file progress events and
// continue-on-error: a file that fails to upload is recorded in
// Result.Failed/FailedPaths and processing continues with the next file.
// On completion of every file it returns the full Result and a nil error
// even when Failed > 0. Fatal conditions (missing remote-only object,
// manifest write failure, context cancellation) still return an error and
// leave the old manifest untouched. The new manifest never claims a failed
// file is synced: failed local-only entries are omitted and failed differs
// entries keep their previous remote SHA-256/size.
func (s *Syncer) PushWithProgress(ctx context.Context, plan Plan, onProgress func(ProgressEvent)) (Result, error) {
	return s.push(ctx, plan, nil, onProgress, true)
}

// PushWithProgressSubset is PushWithProgress over a selected subset of a
// full plan: only actionable entries whose RelPath is in only (non-nil)
// are uploaded and reported (Total counts just those). The manifest is
// always built from the full plan, never from the subset, so unselected
// synced and remote-only entries are preserved, unselected differs keeps
// its previous remote SHA-256/size, and unselected local-only stays out
// (still local-only next round). A nil only behaves exactly like
// PushWithProgress.
func (s *Syncer) PushWithProgressSubset(ctx context.Context, plan Plan, only map[string]bool, onProgress func(ProgressEvent)) (Result, error) {
	return s.push(ctx, plan, only, onProgress, true)
}

func (s *Syncer) push(ctx context.Context, plan Plan, only map[string]bool, onProgress func(ProgressEvent), continueOnError bool) (Result, error) {
	if continueOnError {
		return s.pushParallel(ctx, plan, only, onProgress)
	}
	if err := s.checkRemote(); err != nil {
		return Result{}, err
	}
	prefix := plan.Root.RemotePrefix
	// only filters which files are uploaded/reported; the manifest below
	// is always built from the full plan, never from the subset.
	inSubset := func(e PlanEntry) bool { return only == nil || only[e.RelPath] }
	total := 0
	for _, e := range plan.Entries {
		if (e.Status == StatusLocalOnly || e.Status == StatusDiffers) && inSubset(e) {
			total++
		}
	}
	present, err := s.objectHashes(ctx, prefix)
	if err != nil {
		return Result{}, err
	}

	var result Result
	failed := make(map[string]bool)
	done := 0
	emit := func(e PlanEntry, err error) {
		if onProgress != nil {
			onProgress(ProgressEvent{Action: ProgressPush, RelPath: e.RelPath, Done: done, Total: total, Failed: result.Failed, Err: err})
		}
	}
	for _, e := range plan.Entries {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if e.Status != StatusLocalOnly && e.Status != StatusDiffers {
			continue
		}
		if !inSubset(e) {
			continue
		}
		uploaded, ferr := s.uploadOne(ctx, prefix, plan.Root.LocalPath, e, present)
		done++
		if ferr != nil {
			if !continueOnError {
				return result, ferr
			}
			result.Failed++
			result.FailedPaths = append(result.FailedPaths, e.RelPath)
			failed[e.RelPath] = true
			emit(e, ferr)
		} else {
			if uploaded {
				result.Uploaded++
			}
			emit(e, nil)
		}
		if err := ctx.Err(); err != nil {
			return result, err
		}
	}

	for _, e := range plan.Entries {
		if e.Status != StatusRemoteOnly {
			continue
		}
		if !present[e.RemoteSHA256] {
			return result, fmt.Errorf("sync: remote-only file %q references missing object %q; refusing to write manifest", e.RelPath, objectKey(prefix, e.RemoteSHA256))
		}
	}

	// Manifest from the full plan: unselected differs keeps its remote
	// entry and unselected local-only stays out (see PushWithProgressSubset).
	files := make([]ManifestEntry, 0, len(plan.Entries))
	for _, e := range plan.Entries {
		if failed[e.RelPath] && e.Status == StatusLocalOnly {
			continue
		}
		if only != nil && e.Status == StatusLocalOnly && !only[e.RelPath] {
			continue
		}
		switch {
		case e.Status == StatusRemoteOnly:
			files = append(files, ManifestEntry{Path: e.RelPath, SHA256: e.RemoteSHA256, Size: e.RemoteSize})
		case e.Status == StatusDiffers && (failed[e.RelPath] || (only != nil && !only[e.RelPath])):
			files = append(files, ManifestEntry{Path: e.RelPath, SHA256: e.RemoteSHA256, Size: e.RemoteSize})
		default:
			files = append(files, ManifestEntry{Path: e.RelPath, SHA256: e.LocalSHA256, Size: e.LocalSize})
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })

	data, err := json.Marshal(Manifest{Version: manifestVersion, Files: files})
	if err != nil {
		return result, fmt.Errorf("sync: encode manifest: %w", err)
	}
	key := manifestKey(prefix)
	if err := s.Remote.Put(ctx, key, bytes.NewReader(data), int64(len(data))); err != nil {
		return result, fmt.Errorf("sync: write manifest %q: %w", key, err)
	}
	result.Written = 1
	return result, nil
}

// uploadOne re-hashes and uploads one actionable entry. It reports whether
// a Put actually happened (false when the object was already present).
func (s *Syncer) uploadOne(ctx context.Context, prefix, localRoot string, e PlanEntry, present map[string]bool) (bool, error) {
	full := localPath(localRoot, e.RelPath)
	sha, size, err := hashLocalFile(full)
	if err != nil {
		return false, fmt.Errorf("sync: re-hash %q: %w", e.RelPath, err)
	}
	if sha != e.LocalSHA256 || size != e.LocalSize {
		return false, fmt.Errorf("sync: file %q changed since scan (scanned sha256=%s size=%d, current sha256=%s size=%d)", e.RelPath, e.LocalSHA256, e.LocalSize, sha, size)
	}
	if present[sha] {
		return false, nil
	}
	f, err := os.Open(full)
	if err != nil {
		return false, fmt.Errorf("sync: open %q for upload: %w", e.RelPath, err)
	}
	putErr := s.Remote.Put(ctx, objectKey(prefix, sha), f, size)
	closeErr := f.Close()
	if putErr != nil {
		return false, fmt.Errorf("sync: upload %q to %q: %w", e.RelPath, objectKey(prefix, sha), putErr)
	}
	if closeErr != nil {
		return false, fmt.Errorf("sync: close %q after upload: %w", e.RelPath, closeErr)
	}
	present[sha] = true
	return true, nil
}

// Pull downloads every differing and remote-only entry to its local path,
// verifying the SHA-256 as it streams to a temp file in the destination
// directory before renaming it into place. Local-only and synced entries
// are left untouched. Pull aborts on the first per-file error.
func (s *Syncer) Pull(ctx context.Context, plan Plan) (Result, error) {
	return s.pull(ctx, plan, nil, false)
}

// PullWithProgress is Pull with per-file progress events and
// continue-on-error: a file that fails to download is recorded in
// Result.Failed/FailedPaths, its temp file is removed, and processing
// continues with the next file. On completion of every file it returns the
// full Result and a nil error even when Failed > 0. Context cancellation
// stops immediately with ctx.Err().
func (s *Syncer) PullWithProgress(ctx context.Context, plan Plan, onProgress func(ProgressEvent)) (Result, error) {
	return s.pull(ctx, plan, onProgress, true)
}

func (s *Syncer) pull(ctx context.Context, plan Plan, onProgress func(ProgressEvent), continueOnError bool) (Result, error) {
	if continueOnError {
		return s.pullParallel(ctx, plan, onProgress)
	}
	if err := s.checkRemote(); err != nil {
		return Result{}, err
	}
	prefix := plan.Root.RemotePrefix
	total := 0
	for _, e := range plan.Entries {
		if e.Status == StatusDiffers || e.Status == StatusRemoteOnly {
			total++
		}
	}
	var result Result
	done := 0
	emit := func(e PlanEntry, err error) {
		if onProgress != nil {
			onProgress(ProgressEvent{Action: ProgressPull, RelPath: e.RelPath, Done: done, Total: total, Failed: result.Failed, Err: err})
		}
	}
	for _, e := range plan.Entries {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if e.Status != StatusDiffers && e.Status != StatusRemoteOnly {
			continue
		}
		ferr := s.downloadOne(ctx, prefix, pullDest(plan.Root), e, &result)
		done++
		if ferr != nil {
			if !continueOnError {
				return result, ferr
			}
			result.Failed++
			result.FailedPaths = append(result.FailedPaths, e.RelPath)
			emit(e, ferr)
		} else {
			emit(e, nil)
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
	dest := localPath(localRoot, e.RelPath)
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		rc.Close()
		return fmt.Errorf("sync: create directory for %q: %w", e.RelPath, err)
	}
	tmp, err := os.CreateTemp(dir, ".storage-cf-pull-*")
	if err != nil {
		rc.Close()
		return fmt.Errorf("sync: create temp file for %q: %w", e.RelPath, err)
	}
	tmpName := tmp.Name()
	h := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(tmp, h), rc)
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
	if got != e.RemoteSHA256 {
		os.Remove(tmpName)
		return fmt.Errorf("sync: file %q hash mismatch after download (want sha256=%s, got sha256=%s)", e.RelPath, e.RemoteSHA256, got)
	}
	result.Downloaded++
	if err := renameReplace(tmpName, dest); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("sync: install downloaded file %q: %w", e.RelPath, err)
	}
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

func localPath(rootPath, relSlash string) string {
	return filepath.Join(rootPath, filepath.FromSlash(relSlash))
}

func hashLocalFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), size, nil
}

// renameReplace moves src over dst. Windows refuses to rename over an
// existing file in some cases, so fall back to removing dst and retrying.
func renameReplace(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	if err := os.Remove(dst); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.Rename(src, dst)
}

// progressState accumulates Result counters for the parallel WithProgress
// modes. The mutex serializes counter updates and callback invocation, so
// every event carries a coherent Done/Failed snapshot and callbacks never
// run concurrently.
type progressState struct {
	mu          sync.Mutex
	done        int
	uploaded    int
	downloaded  int
	written     int
	failed      int
	failedPaths []string
	failedSet   map[string]bool
}

func (st *progressState) recordSuccess(action ProgressAction, rel string, total int, onProgress func(ProgressEvent), uploaded, downloaded, written int) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.done++
	st.uploaded += uploaded
	st.downloaded += downloaded
	st.written += written
	if onProgress != nil {
		onProgress(ProgressEvent{Action: action, RelPath: rel, Done: st.done, Total: total, Failed: st.failed})
	}
}

func (st *progressState) recordFailure(action ProgressAction, rel string, total int, onProgress func(ProgressEvent), ferr error, downloaded int) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.done++
	st.downloaded += downloaded
	st.failed++
	st.failedPaths = append(st.failedPaths, rel)
	if st.failedSet == nil {
		st.failedSet = make(map[string]bool)
	}
	st.failedSet[rel] = true
	if onProgress != nil {
		onProgress(ProgressEvent{Action: action, RelPath: rel, Done: st.done, Total: total, Failed: st.failed, Err: ferr})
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
		Written:     st.written,
		Failed:      st.failed,
		FailedPaths: sorted,
	}
	st.mu.Unlock()
	sort.Strings(sorted)
	return res
}

// prepUpload re-hashes one entry and checks it against the scan, exactly
// as uploadOne does before its present-object shortcut.
func (s *Syncer) prepUpload(localRoot string, e PlanEntry) (string, int64, error) {
	full := localPath(localRoot, e.RelPath)
	sha, size, err := hashLocalFile(full)
	if err != nil {
		return "", 0, fmt.Errorf("sync: re-hash %q: %w", e.RelPath, err)
	}
	if sha != e.LocalSHA256 || size != e.LocalSize {
		return "", 0, fmt.Errorf("sync: file %q changed since scan (scanned sha256=%s size=%d, current sha256=%s size=%d)", e.RelPath, e.LocalSHA256, e.LocalSize, sha, size)
	}
	return sha, size, nil
}

// putObjectFile opens and uploads one prepared entry, mirroring uploadOne.
func (s *Syncer) putObjectFile(ctx context.Context, prefix, localRoot string, e PlanEntry, sha string, size int64) error {
	full := localPath(localRoot, e.RelPath)
	f, err := os.Open(full)
	if err != nil {
		return fmt.Errorf("sync: open %q for upload: %w", e.RelPath, err)
	}
	putErr := s.Remote.Put(ctx, objectKey(prefix, sha), f, size)
	closeErr := f.Close()
	if putErr != nil {
		return fmt.Errorf("sync: upload %q to %q: %w", e.RelPath, objectKey(prefix, sha), putErr)
	}
	if closeErr != nil {
		return fmt.Errorf("sync: close %q after upload: %w", e.RelPath, closeErr)
	}
	return nil
}

type parallelPushJob struct {
	entry PlanEntry
	sha   string
	size  int64
}

// pushParallel is the parallel form of PushWithProgress: preparation
// (re-hash, present-object skip) runs sequentially in plan order, then up
// to progressWorkers goroutines Put objects concurrently. Entries that
// share one SHA-256 upload once (the first in plan order); duplicates
// resolve from that primary's outcome so Result and the manifest match
// the sequential result. Manifest assembly after every worker has joined
// uses the same rules as the sequential push.
func (s *Syncer) pushParallel(ctx context.Context, plan Plan, only map[string]bool, onProgress func(ProgressEvent)) (Result, error) {
	if err := s.checkRemote(); err != nil {
		return Result{}, err
	}
	prefix := plan.Root.RemotePrefix
	inSubset := func(e PlanEntry) bool { return only == nil || only[e.RelPath] }
	total := 0
	for _, e := range plan.Entries {
		if (e.Status == StatusLocalOnly || e.Status == StatusDiffers) && inSubset(e) {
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
		if e.Status != StatusLocalOnly && e.Status != StatusDiffers {
			continue
		}
		if !inSubset(e) {
			continue
		}
		sha, size, perr := s.prepUpload(plan.Root.LocalPath, e)
		if perr != nil {
			state.recordFailure(ProgressPush, e.RelPath, total, onProgress, perr, 0)
			continue
		}
		if present[sha] {
			state.recordSuccess(ProgressPush, e.RelPath, total, onProgress, 0, 0, 0)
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
	var uploadedSHAs []string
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
					state.recordFailure(ProgressPush, job.entry.RelPath, total, onProgress, ferr, 0)
					continue
				}
				resMu.Lock()
				uploadedSHAs = append(uploadedSHAs, job.sha)
				resMu.Unlock()
				state.recordSuccess(ProgressPush, job.entry.RelPath, total, onProgress, 1, 0, 0)
			}
		}()
	}
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return state.result(), err
	}
	for _, d := range dups {
		if ferr, failed := primaryErr[d.sha]; failed {
			state.recordFailure(ProgressPush, d.entry.RelPath, total, onProgress, ferr, 0)
		} else {
			state.recordSuccess(ProgressPush, d.entry.RelPath, total, onProgress, 0, 0, 0)
		}
		if err := ctx.Err(); err != nil {
			return state.result(), err
		}
	}
	for _, sha := range uploadedSHAs {
		present[sha] = true
	}

	for _, e := range plan.Entries {
		if e.Status != StatusRemoteOnly {
			continue
		}
		if !present[e.RemoteSHA256] {
			return state.result(), fmt.Errorf("sync: remote-only file %q references missing object %q; refusing to write manifest", e.RelPath, objectKey(prefix, e.RemoteSHA256))
		}
	}

	// Manifest from the full plan, identical rules to the sequential push:
	// unselected differs keeps its remote entry and unselected local-only
	// stays out (see PushWithProgressSubset).
	failed := func(rel string) bool { return state.hasFailed(rel) }
	files := make([]ManifestEntry, 0, len(plan.Entries))
	for _, e := range plan.Entries {
		if failed(e.RelPath) && e.Status == StatusLocalOnly {
			continue
		}
		if only != nil && e.Status == StatusLocalOnly && !only[e.RelPath] {
			continue
		}
		switch {
		case e.Status == StatusRemoteOnly:
			files = append(files, ManifestEntry{Path: e.RelPath, SHA256: e.RemoteSHA256, Size: e.RemoteSize})
		case e.Status == StatusDiffers && (failed(e.RelPath) || (only != nil && !only[e.RelPath])):
			files = append(files, ManifestEntry{Path: e.RelPath, SHA256: e.RemoteSHA256, Size: e.RemoteSize})
		default:
			files = append(files, ManifestEntry{Path: e.RelPath, SHA256: e.LocalSHA256, Size: e.LocalSize})
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })

	data, err := json.Marshal(Manifest{Version: manifestVersion, Files: files})
	if err != nil {
		return state.result(), fmt.Errorf("sync: encode manifest: %w", err)
	}
	key := manifestKey(prefix)
	if err := s.Remote.Put(ctx, key, bytes.NewReader(data), int64(len(data))); err != nil {
		return state.result(), fmt.Errorf("sync: write manifest %q: %w", key, err)
	}
	result := state.result()
	result.Written = 1
	return result, nil
}

// pullParallel is the parallel form of PullWithProgress: up to
// progressWorkers goroutines run the unchanged downloadOne per file (each
// with its own Result sink) and counters merge under lock.
func (s *Syncer) pullParallel(ctx context.Context, plan Plan, onProgress func(ProgressEvent)) (Result, error) {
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
	total := len(actionable)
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
					state.recordFailure(ProgressPull, e.RelPath, total, onProgress, ferr, local.Downloaded)
					continue
				}
				state.recordSuccess(ProgressPull, e.RelPath, total, onProgress, 0, local.Downloaded, local.Written)
			}
		}()
	}
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return state.result(), err
	}
	return state.result(), nil
}
