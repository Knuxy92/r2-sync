package tuishell

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeBackend is a test Backend with canned Home/Plan data. Push/Pull
// record the paths they receive and emit one ProgressDTO per path; when
// block is set, Push waits for ctx cancellation instead.
type fakeBackend struct {
	mu          sync.Mutex
	home        HomeData
	planFn      func(call int, rootIndex int) ([]EntryDTO, error)
	planCalls   int
	pushPaths   []string
	pushDeletes []string
	pullPaths   []string
	pullDeletes []string
	pushCalls   int
	pullCalls   int
	block       bool
	started     chan struct{}
	startOnce   sync.Once
	homeCalls   int
	setupData   SetupData
	setupCalls  int
	saveCalls   int
	savedValues map[string]string
	saveErr     error
	saveBlock   bool
	saveStarted chan struct{}
	saveOnce    sync.Once

	shareCalls      int
	lastSharePath   string
	lastShareExpiry time.Duration
	shareProgress   []ShareProgressDTO
	shareBlock      bool
	shareStarted    chan struct{}
	shareOnce       sync.Once
	shareErr        error
	shareResult     ShareResultDTO
	shareCtx        context.Context
	deleteCalls     int
	lastDeleteKey   string
	deleteErr       error
}

func newFakeBackend() *fakeBackend {
	return &fakeBackend{
		home: HomeData{
			Connected: true,
			UserName:  "Tester",
			Entries: []HomeEntry{
				{Title: "Skills", DisplayPath: "~/.agents/skills", RootIndex: 0},
			},
		},
		started:      make(chan struct{}),
		saveStarted:  make(chan struct{}),
		shareStarted: make(chan struct{}),
	}
}

func (f *fakeBackend) Home(ctx context.Context) (HomeData, error) {
	if err := ctx.Err(); err != nil {
		return HomeData{}, err
	}
	f.mu.Lock()
	f.homeCalls++
	home := f.home
	f.mu.Unlock()
	return home, nil
}

func (f *fakeBackend) homeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.homeCalls
}

func (f *fakeBackend) Plan(ctx context.Context, rootIndex int) ([]EntryDTO, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	f.planCalls++
	call := f.planCalls
	fn := f.planFn
	f.mu.Unlock()
	if fn != nil {
		return fn(call, rootIndex)
	}
	return nil, nil
}

func (f *fakeBackend) planCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.planCalls
}

func (f *fakeBackend) Push(ctx context.Context, rootIndex int, paths []string, deletes []string, onProgress func(ProgressDTO)) (OpResult, error) {
	f.mu.Lock()
	f.pushPaths = append([]string(nil), paths...)
	f.pushDeletes = append([]string(nil), deletes...)
	f.pushCalls++
	f.mu.Unlock()
	if f.block {
		f.startOnce.Do(func() { close(f.started) })
		<-ctx.Done()
		return OpResult{}, ctx.Err()
	}
	for i, p := range paths {
		if err := ctx.Err(); err != nil {
			return OpResult{}, err
		}
		if onProgress != nil {
			onProgress(ProgressDTO{RelPath: p, Done: i + 1, Total: len(paths)})
		}
	}
	return OpResult{Uploaded: len(paths), Deleted: len(deletes)}, nil
}

func (f *fakeBackend) Pull(ctx context.Context, rootIndex int, paths []string, deletes []string, onProgress func(ProgressDTO)) (OpResult, error) {
	f.mu.Lock()
	f.pullPaths = append([]string(nil), paths...)
	f.pullDeletes = append([]string(nil), deletes...)
	f.pullCalls++
	f.mu.Unlock()
	for i, p := range paths {
		if err := ctx.Err(); err != nil {
			return OpResult{}, err
		}
		if onProgress != nil {
			onProgress(ProgressDTO{RelPath: p, Done: i + 1, Total: len(paths)})
		}
	}
	return OpResult{Downloaded: len(paths), Deleted: len(deletes)}, nil
}

func (f *fakeBackend) Setup(ctx context.Context) (SetupData, error) {
	if err := ctx.Err(); err != nil {
		return SetupData{}, err
	}
	f.mu.Lock()
	f.setupCalls++
	data := f.setupData
	f.mu.Unlock()
	if len(data.Fields) == 0 {
		f.mu.Lock()
		missing := append([]string(nil), f.home.Missing...)
		f.mu.Unlock()
		return SetupData{Missing: missing}, nil
	}
	return data, nil
}

func (f *fakeBackend) saveCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.saveCalls
}

func (f *fakeBackend) saved() map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(map[string]string, len(f.savedValues))
	for k, v := range f.savedValues {
		out[k] = v
	}
	return out
}

func (f *fakeBackend) SaveSetup(ctx context.Context, values map[string]string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	f.saveCalls++
	f.savedValues = make(map[string]string, len(values))
	for k, v := range values {
		f.savedValues[k] = v
	}
	saveErr := f.saveErr
	block := f.saveBlock
	f.mu.Unlock()
	if block {
		if f.saveStarted != nil {
			f.saveOnce.Do(func() { close(f.saveStarted) })
		}
		<-ctx.Done()
		return ctx.Err()
	}
	if saveErr != nil {
		return saveErr
	}
	// Simulate the real backend: after a successful save the config is
	// complete and Home probes connected again.
	f.mu.Lock()
	f.home.SetupNeeded = false
	f.home.Missing = nil
	f.home.Connected = true
	f.mu.Unlock()
	return nil
}

func (f *fakeBackend) Share(ctx context.Context, path string, expiry time.Duration, onProgress func(ShareProgressDTO)) (ShareResultDTO, error) {
	f.mu.Lock()
	f.shareCalls++
	f.lastSharePath = path
	f.lastShareExpiry = expiry
	f.shareCtx = ctx
	block := f.shareBlock
	progress := append([]ShareProgressDTO(nil), f.shareProgress...)
	shareErr := f.shareErr
	result := f.shareResult
	f.mu.Unlock()
	if block {
		f.shareOnce.Do(func() { close(f.shareStarted) })
		<-ctx.Done()
		return ShareResultDTO{}, ctx.Err()
	}
	for _, d := range progress {
		if err := ctx.Err(); err != nil {
			return ShareResultDTO{}, err
		}
		if onProgress != nil {
			onProgress(d)
		}
	}
	if shareErr != nil {
		return ShareResultDTO{}, shareErr
	}
	if result.URL != "" || result.Key != "" {
		return result, nil
	}
	return ShareResultDTO{
		URL:       "https://example.invalid/share/test",
		Key:       "Share/test/" + filepath.Base(path),
		ExpiresAt: time.Now().Add(expiry),
		Files:     2,
		Bytes:     2048,
		Skipped:   []string{},
	}, nil
}

func (f *fakeBackend) shareCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.shareCalls
}

func (f *fakeBackend) lastShare() (string, time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastSharePath, f.lastShareExpiry
}

func (f *fakeBackend) sawShareCancel() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.shareCtx != nil && f.shareCtx.Err() != nil
}

func (f *fakeBackend) DeleteShare(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	f.deleteCalls++
	f.lastDeleteKey = key
	err := f.deleteErr
	f.mu.Unlock()
	return err
}

func (f *fakeBackend) deleteCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.deleteCalls
}

func (f *fakeBackend) lastDelete() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastDeleteKey
}

func newFakeHomeModel(t *testing.T, f *fakeBackend) Model {
	t.Helper()
	m := New(f)
	return runCmds(t, m, m.Init())
}

func enterFakeRoot(t *testing.T, m Model) Model {
	t.Helper()
	updated, c := press(t, m, "enter")
	return runCmds(t, updated, c)
}

func TestFakeBackendEnterRootShowsFilesAndStatus(t *testing.T) {
	f := newFakeBackend()
	f.planFn = func(call, rootIndex int) ([]EntryDTO, error) {
		return []EntryDTO{
			{RelPath: "a.txt", Status: statusLocalOnly, LocalSize: 100},
			{RelPath: "sub/b.txt", Status: statusDiffers, LocalSize: 200, RemoteSize: 150},
			{RelPath: "c.txt", Status: statusSynced, LocalSize: 50, RemoteSize: 50},
		}, nil
	}
	m := newFakeHomeModel(t, f)
	m = enterFakeRoot(t, m)
	if m.mode != modeList {
		t.Fatalf("mode = %v, want list", m.mode)
	}
	view := viewOf(m)
	for _, want := range []string{"a.txt", "b.txt", "+ local 1", "~ differs 1", "- remote 0", "= synced 1"} {
		if !strings.Contains(view, want) {
			t.Fatalf("list view missing %q:\n%s", want, view)
		}
	}
	found := false
	for _, file := range allFilesOf(m.root().tops) {
		if file.path == "sub/b.txt" {
			found = true
			if file.status != statusDiffers {
				t.Fatalf("sub/b.txt status = %s, want differs", file.status.label())
			}
		}
	}
	if !found {
		t.Fatal("sub/b.txt missing from tree built from fake plan")
	}
}

func TestFakeBackendPushSelectedFileOnlyWithProgress(t *testing.T) {
	f := newFakeBackend()
	f.planFn = func(call, rootIndex int) ([]EntryDTO, error) {
		return []EntryDTO{
			{RelPath: "a.txt", Status: statusLocalOnly, LocalSize: 100},
			{RelPath: "b.txt", Status: statusLocalOnly, LocalSize: 100},
		}, nil
	}
	m := newFakeHomeModel(t, f)
	m = enterFakeRoot(t, m)
	m, _ = press(t, m, "space") // select a.txt (cursor row)
	m, _ = press(t, m, "p")
	if m.mode != modeModal {
		t.Fatalf("mode after p = %v, want modal", m.mode)
	}
	m, _ = press(t, m, "enter")
	if m.mode != modeProgress {
		t.Fatalf("mode after modal enter = %v, want progress", m.mode)
	}
	f.mu.Lock()
	gotPaths := len(f.pushPaths)
	f.mu.Unlock()
	if gotPaths != 0 {
		t.Fatal("backend Push should not run before the op Cmd executes")
	}
	if m.opCmd == nil {
		t.Fatal("op Cmd not stored on model")
	}
	doneMsg := m.opCmd()
	progMsg := m.readerCmd()
	if progMsg == nil {
		t.Fatal("reader Cmd produced no progress message")
	}
	updated, _ := m.Update(progMsg)
	m = updated.(Model)
	view := viewOf(m)
	for _, want := range []string{"Pushing", "a.txt", "1/1"} {
		if !strings.Contains(view, want) {
			t.Fatalf("progress view missing %q:\n%s", want, view)
		}
	}
	f.mu.Lock()
	paths := append([]string(nil), f.pushPaths...)
	f.mu.Unlock()
	if len(paths) != 1 || paths[0] != "a.txt" {
		t.Fatalf("backend received paths %v, want [a.txt]", paths)
	}
	updated, _ = m.Update(doneMsg)
	m = updated.(Model)
	if m.mode != modeList {
		t.Fatalf("mode after opDone = %v, want list", m.mode)
	}
}

func TestFakeBackendEscCancelsAndRefreshesPlan(t *testing.T) {
	f := newFakeBackend()
	f.block = true
	f.planFn = func(call, rootIndex int) ([]EntryDTO, error) {
		return []EntryDTO{{RelPath: "a.txt", Status: statusLocalOnly, LocalSize: 100}}, nil
	}
	m := newFakeHomeModel(t, f)
	m = enterFakeRoot(t, m)
	m, _ = press(t, m, "space")
	m, _ = press(t, m, "p")
	m, _ = press(t, m, "enter")
	if m.mode != modeProgress {
		t.Fatalf("mode = %v, want progress", m.mode)
	}
	doneCh := make(chan interface{}, 1)
	go func() { doneCh <- m.opCmd() }()
	select {
	case <-f.started:
	case <-time.After(5 * time.Second):
		t.Fatal("backend Push did not start")
	}
	m, _ = press(t, m, "esc")
	if m.mode != modeProgress {
		t.Fatalf("mode after esc = %v, want still progress until opDone", m.mode)
	}
	var raw interface{}
	select {
	case raw = <-doneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("op Cmd did not return after cancel")
	}
	done, ok := raw.(opDoneMsg)
	if !ok {
		t.Fatalf("op Cmd returned %T, want opDoneMsg", raw)
	}
	if !done.cancelled {
		t.Fatalf("opDone cancelled = false, want true (err=%v)", done.err)
	}
	callsBefore := f.planCount()
	updated, cmd := m.Update(done)
	m = updated.(Model)
	if m.mode != modeList {
		t.Fatalf("mode after cancelled opDone = %v, want list", m.mode)
	}
	if !strings.Contains(m.statusMsg, "cancelled") {
		t.Fatalf("statusMsg = %q, want cancelled summary", m.statusMsg)
	}
	m = runCmds(t, m, cmd)
	if got := f.planCount(); got != callsBefore+1 {
		t.Fatalf("Plan calls after opDone refresh = %d, want %d", got, callsBefore+1)
	}
}

func TestFakeBackendOpDoneSummaryAndSelectionPrune(t *testing.T) {
	f := newFakeBackend()
	f.planFn = func(call, rootIndex int) ([]EntryDTO, error) {
		if call == 1 {
			return []EntryDTO{
				{RelPath: "a.txt", Status: statusLocalOnly, LocalSize: 100},
				{RelPath: "b.txt", Status: statusLocalOnly, LocalSize: 100},
			}, nil
		}
		return []EntryDTO{{RelPath: "a.txt", Status: statusSynced, LocalSize: 100, RemoteSize: 100}}, nil
	}
	m := newFakeHomeModel(t, f)
	m = enterFakeRoot(t, m)
	m, _ = press(t, m, "space") // a.txt
	m, _ = press(t, m, "j")
	m, _ = press(t, m, "space") // b.txt
	if got := len(m.selectedFiles()); got != 2 {
		t.Fatalf("selected = %d, want 2", got)
	}
	m, _ = press(t, m, "p")
	m, _ = press(t, m, "enter")
	doneMsg := m.opCmd()
	for {
		if m.readerCmd == nil {
			break
		}
		pm := m.readerCmd()
		if pm == nil {
			break
		}
		updated, _ := m.Update(pm)
		m = updated.(Model)
	}
	updated, cmd := m.Update(doneMsg)
	m = updated.(Model)
	if !strings.Contains(m.statusMsg, "uploaded 2") {
		t.Fatalf("statusMsg = %q, want uploaded count", m.statusMsg)
	}
	m = runCmds(t, m, cmd)
	if view := viewOf(m); !strings.Contains(view, "uploaded 2") {
		t.Fatalf("status line should show uploaded count:\n%s", view)
	}
	sel := m.selectedFiles()
	if len(sel) != 1 || sel[0].path != "a.txt" {
		t.Fatalf("selection after refresh = %v, want only a.txt (b.txt pruned)", sel)
	}
}

func TestFakeBackendHomeDisabledAndUnknownLastSync(t *testing.T) {
	f := newFakeBackend()
	f.home.Entries = []HomeEntry{
		{Title: "Skills", DisplayPath: "~/.agents/skills", RootIndex: 0},
		{Title: "SecretBox", DisplayPath: "(no path set)", RootIndex: -1, DisabledReason: "PathTarget not set — cannot open"},
	}
	m := newFakeHomeModel(t, f)
	view := viewOf(m)
	if !strings.Contains(view, "Welcome back, Tester. Last sync unknown") {
		t.Fatalf("home view should show unknown last sync:\n%s", view)
	}
	m, _ = press(t, m, "j")
	m, _ = press(t, m, "enter")
	if m.mode != modeHome {
		t.Fatalf("enter disabled mode = %v, want home", m.mode)
	}
	if !strings.Contains(m.statusMsg, "Cannot open: PathTarget not set") {
		t.Fatalf("statusMsg = %q, want Cannot open reason", m.statusMsg)
	}
}

func TestFakeBackendHomeRelativeLastSync(t *testing.T) {
	f := newFakeBackend()
	f.home.LastSync = time.Now().Add(-3 * time.Hour)
	m := newFakeHomeModel(t, f)
	if view := viewOf(m); !strings.Contains(view, "Last sync 3 hours ago") {
		t.Fatalf("home view should show relative last sync:\n%s", view)
	}
}

// Real (non-mock) branch: Connected=false shows the red disconnected
// status with no "(mock)" suffix anywhere on the status line.
func TestFakeBackendHomeDisconnectedRealStatus(t *testing.T) {
	f := newFakeBackend()
	f.home.Connected = false
	f.home.LastSync = time.Time{}
	m := newFakeHomeModel(t, f)
	view := viewOf(m)
	plain := stripANSIForTest(view)
	if !strings.Contains(plain, "* R2 disconnected") {
		t.Fatalf("home view missing disconnected status: %s", view)
	}
	if strings.Contains(plain, "R2 connected") {
		t.Fatalf("disconnected home must not claim connected: %s", view)
	}
	first := stripANSIForTest(strings.Split(view, "\n")[0])
	if strings.Contains(first, "(mock)") {
		t.Fatalf("real-branch status line must not carry (mock): %q", first)
	}
	if !strings.Contains(plain, "Last sync unknown") {
		t.Fatalf("zero LastSync should show unknown: %s", view)
	}
}

// Real (non-mock) branch: Connected=true shows the green connected status
// without the "(mock)" suffix the preview adds.
func TestFakeBackendHomeConnectedRealStatusNoMockSuffix(t *testing.T) {
	f := newFakeBackend()
	f.home.LastSync = time.Now().Add(-2 * time.Hour)
	m := newFakeHomeModel(t, f)
	view := viewOf(m)
	plain := stripANSIForTest(view)
	first := stripANSIForTest(strings.Split(view, "\n")[0])
	if !strings.HasSuffix(first, "* R2 connected") {
		t.Fatalf("real connected status line = %q, want suffix %q", first, "* R2 connected")
	}
	if strings.Contains(first, "(mock)") {
		t.Fatalf("real-branch status line must not carry (mock): %q", first)
	}
	if !strings.Contains(plain, "Last sync 2 hours ago") {
		t.Fatalf("home view should show relative last sync: %s", view)
	}
}

func TestFakeBackendNothingToPush(t *testing.T) {
	f := newFakeBackend()
	f.planFn = func(call, rootIndex int) ([]EntryDTO, error) {
		return []EntryDTO{{RelPath: "a.txt", Status: statusSynced, LocalSize: 100, RemoteSize: 100}}, nil
	}
	m := newFakeHomeModel(t, f)
	m = enterFakeRoot(t, m)
	m, _ = press(t, m, "f") // hide-synced -> all
	m, _ = press(t, m, "space")
	m, _ = press(t, m, "p")
	if m.mode != modeList {
		t.Fatalf("mode after p on synced-only = %v, want list (no modal)", m.mode)
	}
	if !strings.Contains(m.statusMsg, "nothing to push") {
		t.Fatalf("statusMsg = %q, want nothing to push", m.statusMsg)
	}
}

func TestDeleteConfirmSanitizedAndYesSendsDeletes(t *testing.T) {
	f := newFakeBackend()
	evil := "dir/evil\x1b[31mRED\nline\u202e.txt"
	f.planFn = func(call, rootIndex int) ([]EntryDTO, error) {
		return []EntryDTO{
			{RelPath: "dir/keep.txt", Status: statusLocalOnly, LocalSize: 100},
			{RelPath: evil, Status: statusRemoteOnly, RemoteSize: 50},
		}, nil
	}
	m := newFakeHomeModel(t, f)
	m = enterFakeRoot(t, m)
	m, _ = press(t, m, "p")
	if m.mode != modeDeleteConfirm {
		t.Fatalf("mode after p = %v, want delete confirm", m.mode)
	}
	if len(m.deleteCandidates) != 1 || m.deleteCandidates[0].path != evil {
		t.Fatalf("delete candidates = %+v, want original evil path", m.deleteCandidates)
	}
	raw := viewOf(m)
	plain := stripANSIForTest(raw)
	for _, want := range []string{
		"Deleted locally — delete from remote too?",
		"1 file(s) missing locally but still in remote manifest",
		"evil[31mREDline.txt",
		"[y] delete on remote   [n] keep remote   [esc] cancel",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("delete confirm view missing %q:\n%s", want, plain)
		}
	}
	for _, bad := range []string{"\x1b[31mRED", "\u202e"} {
		if strings.Contains(raw, bad) {
			t.Fatalf("delete confirm leaked dangerous %q:\n%s", bad, raw)
		}
	}
	if strings.Contains(plain, "dir/keep.txt") {
		t.Fatalf("delete confirm should list only delete candidates:\n%s", plain)
	}
	m, _ = press(t, m, "y")
	if m.mode != modeModal {
		t.Fatalf("mode after y = %v, want modal", m.mode)
	}
	if len(m.confirmedDeletes) != 1 || m.confirmedDeletes[0] != evil {
		t.Fatalf("confirmedDeletes = %v, want [%q]", m.confirmedDeletes, evil)
	}
	if len(m.deleteCandidates) != 0 {
		t.Fatalf("delete candidates not cleared after y: %d", len(m.deleteCandidates))
	}
	modal := stripANSIForTest(viewOf(m))
	for _, want := range []string{"Push to Skills/", "1 new", "0 overwrite", "1 delete", "[enter] push", "[esc] cancel"} {
		if !strings.Contains(modal, want) {
			t.Fatalf("modal view missing %q:\n%s", want, modal)
		}
	}
	m, _ = press(t, m, "enter")
	if m.mode != modeProgress {
		t.Fatalf("mode after enter = %v, want progress", m.mode)
	}
	rawDone := m.opCmd()
	done, ok := rawDone.(opDoneMsg)
	if !ok {
		t.Fatalf("op Cmd returned %T, want opDoneMsg", rawDone)
	}
	if done.err != nil || done.result.Uploaded != 1 || done.result.Deleted != 1 || done.result.Failed != 0 {
		t.Fatalf("done = %+v err=%v, want uploaded 1 deleted 1", done.result, done.err)
	}
	f.mu.Lock()
	gotPaths := append([]string(nil), f.pushPaths...)
	gotDeletes := append([]string(nil), f.pushDeletes...)
	f.mu.Unlock()
	if len(gotPaths) != 1 || gotPaths[0] != "dir/keep.txt" {
		t.Fatalf("backend Push paths = %v, want [dir/keep.txt]", gotPaths)
	}
	if len(gotDeletes) != 1 || gotDeletes[0] != evil {
		t.Fatalf("backend Push deletes = %v, want [%q]", gotDeletes, evil)
	}
	updated, cmd := m.Update(done)
	m = updated.(Model)
	if m.statusMsg != "push done: uploaded 1, deleted 1, failed 0" {
		t.Fatalf("statusMsg = %q, want push done with deleted count", m.statusMsg)
	}
	if len(m.confirmedDeletes) != 0 || m.deleteCandidates != nil || m.targets != nil {
		t.Fatalf("opDone leaked state: deletes=%v candidates=%d targets=%d", m.confirmedDeletes, len(m.deleteCandidates), len(m.targets))
	}
	m = runCmds(t, m, cmd)
	if view := stripANSIForTest(viewOf(m)); !strings.Contains(view, "uploaded 1, deleted 1") {
		t.Fatalf("list view missing push done summary:\n%s", view)
	}
}

func TestDeleteConfirmNoKeepsRemoteAndStillPushesUploads(t *testing.T) {
	f := newFakeBackend()
	f.planFn = func(call, rootIndex int) ([]EntryDTO, error) {
		return []EntryDTO{
			{RelPath: "dir/keep.txt", Status: statusLocalOnly, LocalSize: 100},
			{RelPath: "dir/gone.txt", Status: statusRemoteOnly, RemoteSize: 50},
		}, nil
	}
	m := newFakeHomeModel(t, f)
	m = enterFakeRoot(t, m)
	m, _ = press(t, m, "p")
	if m.mode != modeDeleteConfirm {
		t.Fatalf("mode after p = %v, want delete confirm", m.mode)
	}
	m, _ = press(t, m, "N")
	if m.mode != modeModal {
		t.Fatalf("mode after N = %v, want modal", m.mode)
	}
	if len(m.confirmedDeletes) != 0 || m.deleteCandidates != nil {
		t.Fatalf("N kept deletes in state: deletes=%v candidates=%d", m.confirmedDeletes, len(m.deleteCandidates))
	}
	modal := stripANSIForTest(viewOf(m))
	for _, want := range []string{"1 new", "0 delete", "[enter] push"} {
		if !strings.Contains(modal, want) {
			t.Fatalf("modal view missing %q:\n%s", want, modal)
		}
	}
	m, _ = press(t, m, "enter")
	if m.mode != modeProgress {
		t.Fatalf("mode after enter = %v, want progress", m.mode)
	}
	rawDone := m.opCmd()
	done, ok := rawDone.(opDoneMsg)
	if !ok {
		t.Fatalf("op Cmd returned %T, want opDoneMsg", rawDone)
	}
	if done.err != nil || done.result.Uploaded != 1 || done.result.Deleted != 0 {
		t.Fatalf("done = %+v err=%v, want uploaded 1 deleted 0", done.result, done.err)
	}
	f.mu.Lock()
	gotPaths := append([]string(nil), f.pushPaths...)
	gotDeletes := append([]string(nil), f.pushDeletes...)
	f.mu.Unlock()
	if len(gotPaths) != 1 || gotPaths[0] != "dir/keep.txt" {
		t.Fatalf("backend Push paths = %v, want [dir/keep.txt]", gotPaths)
	}
	if len(gotDeletes) != 0 {
		t.Fatalf("backend Push deletes = %v, want empty after N", gotDeletes)
	}
	updated, _ := m.Update(done)
	m = updated.(Model)
	if m.statusMsg != "push done: uploaded 1, deleted 0, failed 0" {
		t.Fatalf("statusMsg = %q, want push done with deleted 0", m.statusMsg)
	}
}

func TestDeleteConfirmNoWithOnlyDeletesIsNothingToPush(t *testing.T) {
	f := newFakeBackend()
	f.planFn = func(call, rootIndex int) ([]EntryDTO, error) {
		return []EntryDTO{{RelPath: "gone.txt", Status: statusRemoteOnly, RemoteSize: 50}}, nil
	}
	m := newFakeHomeModel(t, f)
	m = enterFakeRoot(t, m)
	m, _ = press(t, m, "p")
	if m.mode != modeDeleteConfirm {
		t.Fatalf("mode after p = %v, want delete confirm", m.mode)
	}
	if len(m.targets) != 0 {
		t.Fatalf("upload targets = %d, want 0", len(m.targets))
	}
	m, _ = press(t, m, "n")
	if m.mode != modeList {
		t.Fatalf("mode after n = %v, want list", m.mode)
	}
	if m.statusMsg != "nothing to push" {
		t.Fatalf("statusMsg = %q, want nothing to push", m.statusMsg)
	}
	if len(m.confirmedDeletes) != 0 || m.deleteCandidates != nil || m.targets != nil {
		t.Fatalf("n leaked state: deletes=%v candidates=%d targets=%d", m.confirmedDeletes, len(m.deleteCandidates), len(m.targets))
	}
	f.mu.Lock()
	calls := f.pushCalls
	f.mu.Unlock()
	if calls != 0 {
		t.Fatalf("backend Push calls = %d, want 0", calls)
	}
}

func TestDeleteConfirmEscCancelsWithoutCallingBackend(t *testing.T) {
	f := newFakeBackend()
	f.planFn = func(call, rootIndex int) ([]EntryDTO, error) {
		return []EntryDTO{
			{RelPath: "dir/keep.txt", Status: statusLocalOnly, LocalSize: 100},
			{RelPath: "dir/gone.txt", Status: statusRemoteOnly, RemoteSize: 50},
		}, nil
	}
	m := newFakeHomeModel(t, f)
	m = enterFakeRoot(t, m)
	m, _ = press(t, m, "space")
	if got := len(m.selectedFiles()); got != 2 {
		t.Fatalf("selected = %d, want 2", got)
	}
	m, _ = press(t, m, "p")
	if m.mode != modeDeleteConfirm {
		t.Fatalf("mode after p = %v, want delete confirm", m.mode)
	}
	m, _ = press(t, m, "esc")
	if m.mode != modeList {
		t.Fatalf("mode after esc = %v, want list", m.mode)
	}
	if len(m.confirmedDeletes) != 0 || m.deleteCandidates != nil || m.targets != nil {
		t.Fatalf("esc leaked state: deletes=%v candidates=%d targets=%d", m.confirmedDeletes, len(m.deleteCandidates), len(m.targets))
	}
	if m.statusMsg != "" {
		t.Fatalf("statusMsg after esc = %q, want empty", m.statusMsg)
	}
	if got := len(m.selectedFiles()); got != 2 {
		t.Fatalf("esc changed selection: selected=%d, want 2", got)
	}
	f.mu.Lock()
	calls := f.pushCalls
	f.mu.Unlock()
	if calls != 0 {
		t.Fatalf("backend Push calls = %d, want 0", calls)
	}
}

func TestDeleteConfirmScopeFollowsSelection(t *testing.T) {
	f := newFakeBackend()
	f.planFn = func(call, rootIndex int) ([]EntryDTO, error) {
		return []EntryDTO{
			{RelPath: "keep.txt", Status: statusLocalOnly, LocalSize: 100},
			{RelPath: "gone.txt", Status: statusRemoteOnly, RemoteSize: 50},
			{RelPath: "other.txt", Status: statusLocalOnly, LocalSize: 30},
		}, nil
	}
	m := newFakeHomeModel(t, f)
	m = enterFakeRoot(t, m)
	m, _ = press(t, m, "space") // select keep.txt only
	if sel := m.selectedFiles(); len(sel) != 1 || sel[0].path != "keep.txt" {
		t.Fatalf("selected = %+v, want only keep.txt", sel)
	}
	m, _ = press(t, m, "p")
	if m.mode != modeModal {
		t.Fatalf("p with only local-only selected mode = %v, want modal (no delete confirm)", m.mode)
	}
	if len(m.deleteCandidates) != 0 || len(m.confirmedDeletes) != 0 {
		t.Fatalf("selection without remote-only offered deletes: candidates=%d deletes=%v", len(m.deleteCandidates), m.confirmedDeletes)
	}
	if view := stripANSIForTest(viewOf(m)); !strings.Contains(view, "0 delete") {
		t.Fatalf("modal should show 0 delete when sibling remote-only is out of scope:\n%s", view)
	}
	m, _ = press(t, m, "esc")
	m, _ = press(t, m, "space") // deselect keep.txt
	if got := len(m.selectedFiles()); got != 0 {
		t.Fatalf("deselect left selected=%d, want 0", got)
	}
	m, _ = press(t, m, "j") // cursor on gone.txt
	if n, ok := m.currentNode(); !ok || n.path != "gone.txt" {
		t.Fatalf("cursor node = %+v, want gone.txt", n)
	}
	m, _ = press(t, m, "space")
	if sel := m.selectedFiles(); len(sel) != 1 || sel[0].path != "gone.txt" {
		t.Fatalf("selected = %+v, want only gone.txt", sel)
	}
	m, _ = press(t, m, "p")
	if m.mode != modeDeleteConfirm {
		t.Fatalf("p with remote-only selected mode = %v, want delete confirm", m.mode)
	}
	if len(m.targets) != 0 {
		t.Fatalf("upload targets = %d, want 0", len(m.targets))
	}
	if len(m.deleteCandidates) != 1 || m.deleteCandidates[0].path != "gone.txt" {
		t.Fatalf("delete candidates = %+v, want only gone.txt", m.deleteCandidates)
	}
	plain := stripANSIForTest(viewOf(m))
	for _, want := range []string{"1 file(s) missing locally but still in remote manifest", "gone.txt"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("delete confirm missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "keep.txt") {
		t.Fatalf("delete confirm listed non-candidate keep.txt:\n%s", plain)
	}
	m, _ = press(t, m, "n")
	if m.mode != modeList || m.statusMsg != "nothing to push" {
		t.Fatalf("n with only deletes mode=%v statusMsg=%q, want list/nothing to push", m.mode, m.statusMsg)
	}
	f.mu.Lock()
	calls := f.pushCalls
	f.mu.Unlock()
	if calls != 0 {
		t.Fatalf("backend Push calls = %d, want 0", calls)
	}
}

func TestDeleteOnlyPushRealReachesDoneAndClears(t *testing.T) {
	f := newFakeBackend()
	f.planFn = func(call, rootIndex int) ([]EntryDTO, error) {
		return []EntryDTO{{RelPath: "gone.txt", Status: statusRemoteOnly, RemoteSize: 50}}, nil
	}
	m := newFakeHomeModel(t, f)
	m = enterFakeRoot(t, m)
	if n, ok := m.currentNode(); !ok || n.path != "gone.txt" {
		t.Fatalf("cursor node = %+v, want gone.txt", n)
	}
	m, _ = press(t, m, "p")
	if m.mode != modeDeleteConfirm {
		t.Fatalf("mode after p = %v, want delete confirm", m.mode)
	}
	m, _ = press(t, m, "Y")
	if m.mode != modeModal {
		t.Fatalf("mode after Y = %v, want modal", m.mode)
	}
	modal := stripANSIForTest(viewOf(m))
	for _, want := range []string{"0 new", "0 overwrite", "1 delete", "[enter] push"} {
		if !strings.Contains(modal, want) {
			t.Fatalf("modal view missing %q:\n%s", want, modal)
		}
	}
	m, _ = press(t, m, "enter")
	if m.mode != modeProgress {
		t.Fatalf("mode after enter = %v, want progress", m.mode)
	}
	if m.prog.total != 1 || len(m.targets) != 0 || len(m.prog.deletes) != 1 || m.prog.deletes[0] != "gone.txt" {
		t.Fatalf("deletion-only progress total=%d targets=%d deletes=%v, want 1/0/[gone.txt]", m.prog.total, len(m.targets), m.prog.deletes)
	}
	if m.opCmd == nil || m.readerCmd == nil {
		t.Fatal("deletion-only push did not start op/reader Cmds")
	}
	rawDone := m.opCmd()
	done, ok := rawDone.(opDoneMsg)
	if !ok {
		t.Fatalf("op Cmd returned %T, want opDoneMsg", rawDone)
	}
	if done.err != nil || done.result.Uploaded != 0 || done.result.Deleted != 1 || done.result.Failed != 0 {
		t.Fatalf("done = %+v err=%v, want uploaded 0 deleted 1", done.result, done.err)
	}
	if msg := m.readerCmd(); msg != nil {
		t.Fatalf("reader with total 0 after close produced %T, want nil", msg)
	}
	f.mu.Lock()
	pushCalls := f.pushCalls
	gotPaths := append([]string(nil), f.pushPaths...)
	gotDeletes := append([]string(nil), f.pushDeletes...)
	f.mu.Unlock()
	if pushCalls != 1 {
		t.Fatalf("backend Push calls = %d, want 1", pushCalls)
	}
	if len(gotPaths) != 0 {
		t.Fatalf("backend Push paths = %v, want empty", gotPaths)
	}
	if len(gotDeletes) != 1 || gotDeletes[0] != "gone.txt" {
		t.Fatalf("backend Push deletes = %v, want [gone.txt]", gotDeletes)
	}
	updated, cmd := m.Update(done)
	m = updated.(Model)
	if m.mode != modeList {
		t.Fatalf("mode after opDone = %v, want list", m.mode)
	}
	if m.statusMsg != "push done: uploaded 0, deleted 1, failed 0" {
		t.Fatalf("statusMsg = %q, want deleted-only push done summary", m.statusMsg)
	}
	if len(m.confirmedDeletes) != 0 || m.deleteCandidates != nil || m.targets != nil {
		t.Fatalf("opDone leaked state: deletes=%v candidates=%d targets=%d", m.confirmedDeletes, len(m.deleteCandidates), len(m.targets))
	}
	m = runCmds(t, m, cmd)
	if view := stripANSIForTest(viewOf(m)); !strings.Contains(view, "deleted 1") {
		t.Fatalf("list view missing deleted count:\n%s", view)
	}
}

func TestOpDoneClearsDeletesBeforeNextPush(t *testing.T) {
	f := newFakeBackend()
	f.planFn = func(call, rootIndex int) ([]EntryDTO, error) {
		if call == 1 {
			return []EntryDTO{
				{RelPath: "dir/keep.txt", Status: statusLocalOnly, LocalSize: 100},
				{RelPath: "dir/gone.txt", Status: statusRemoteOnly, RemoteSize: 50},
			}, nil
		}
		return []EntryDTO{{RelPath: "dir/keep.txt", Status: statusLocalOnly, LocalSize: 100}}, nil
	}
	m := newFakeHomeModel(t, f)
	m = enterFakeRoot(t, m)
	m, _ = press(t, m, "p")
	if m.mode != modeDeleteConfirm {
		t.Fatalf("mode after p = %v, want delete confirm", m.mode)
	}
	m, _ = press(t, m, "y")
	m, _ = press(t, m, "enter")
	if m.mode != modeProgress {
		t.Fatalf("mode after enter = %v, want progress", m.mode)
	}
	rawDone := m.opCmd()
	done, ok := rawDone.(opDoneMsg)
	if !ok || done.err != nil || done.result.Uploaded != 1 || done.result.Deleted != 1 {
		t.Fatalf("first op done = %T %+v err=%v, want uploaded 1 deleted 1", rawDone, done.result, done.err)
	}
	f.mu.Lock()
	firstDeletes := append([]string(nil), f.pushDeletes...)
	f.mu.Unlock()
	if len(firstDeletes) != 1 || firstDeletes[0] != "dir/gone.txt" {
		t.Fatalf("first Push deletes = %v, want [dir/gone.txt]", firstDeletes)
	}
	updated, cmd := m.Update(done)
	m = updated.(Model)
	if m.mode != modeList {
		t.Fatalf("mode after first opDone = %v, want list", m.mode)
	}
	if len(m.confirmedDeletes) != 0 || m.deleteCandidates != nil {
		t.Fatalf("first opDone left delete state: deletes=%v candidates=%d", m.confirmedDeletes, len(m.deleteCandidates))
	}
	m = runCmds(t, m, cmd)
	m, _ = press(t, m, "p")
	if m.mode != modeModal {
		t.Fatalf("second p mode = %v, want modal (no remote-only left)", m.mode)
	}
	if len(m.confirmedDeletes) != 0 {
		t.Fatalf("second push started with stale deletes: %v", m.confirmedDeletes)
	}
	if view := stripANSIForTest(viewOf(m)); !strings.Contains(view, "0 delete") {
		t.Fatalf("second modal should show 0 delete:\n%s", view)
	}
	m, _ = press(t, m, "enter")
	if m.mode != modeProgress {
		t.Fatalf("second enter mode = %v, want progress", m.mode)
	}
	rawDone2 := m.opCmd()
	done2, ok := rawDone2.(opDoneMsg)
	if !ok || done2.err != nil || done2.result.Uploaded != 1 || done2.result.Deleted != 0 {
		t.Fatalf("second op done = %T %+v err=%v, want uploaded 1 deleted 0", rawDone2, done2.result, done2.err)
	}
	f.mu.Lock()
	secondDeletes := append([]string(nil), f.pushDeletes...)
	pushCalls := f.pushCalls
	f.mu.Unlock()
	if len(secondDeletes) != 0 {
		t.Fatalf("second Push deletes = %v, want empty (no stale deletes)", secondDeletes)
	}
	if pushCalls != 2 {
		t.Fatalf("backend Push calls = %d, want 2", pushCalls)
	}
	updated, _ = m.Update(done2)
	m = updated.(Model)
	if m.statusMsg != "push done: uploaded 1, deleted 0, failed 0" {
		t.Fatalf("second statusMsg = %q, want deleted 0", m.statusMsg)
	}
}

func TestDeleteConfirmListsAtMostEightPaths(t *testing.T) {
	f := newFakeBackend()
	var entries []EntryDTO
	for i := 0; i < 10; i++ {
		entries = append(entries, EntryDTO{
			RelPath:    fmt.Sprintf("remote-%02d.txt", i),
			Status:     statusRemoteOnly,
			RemoteSize: 10,
		})
	}
	f.planFn = func(call, rootIndex int) ([]EntryDTO, error) { return entries, nil }
	m := newFakeHomeModel(t, f)
	m = enterFakeRoot(t, m)
	m, _ = press(t, m, "a")
	if got := len(m.selectedFiles()); got != 10 {
		t.Fatalf("selected = %d, want 10", got)
	}
	m, _ = press(t, m, "p")
	if m.mode != modeDeleteConfirm {
		t.Fatalf("mode after p = %v, want delete confirm", m.mode)
	}
	plain := stripANSIForTest(viewOf(m))
	if !strings.Contains(plain, "10 file(s) missing locally but still in remote manifest") {
		t.Fatalf("delete confirm missing total count:\n%s", plain)
	}
	for i := 0; i < 8; i++ {
		want := fmt.Sprintf("remote-%02d.txt", i)
		if !strings.Contains(plain, want) {
			t.Fatalf("delete confirm missing %q:\n%s", want, plain)
		}
	}
	for i := 8; i < 10; i++ {
		bad := fmt.Sprintf("remote-%02d.txt", i)
		if strings.Contains(plain, bad) {
			t.Fatalf("delete confirm should cap listed paths, found %q:\n%s", bad, plain)
		}
	}
	if !strings.Contains(plain, "... and 2 more") {
		t.Fatalf("delete confirm missing overflow line:\n%s", plain)
	}
}

func TestPullDeleteConfirmLocalOnlyCopySanitizedAndYesSendsDeletes(t *testing.T) {
	f := newFakeBackend()
	evil := "dir/evil\x1b[31mRED\nline\u202e.txt"
	f.planFn = func(call, rootIndex int) ([]EntryDTO, error) {
		return []EntryDTO{
			{RelPath: "dir/diff.txt", Status: statusDiffers, LocalSize: 100, RemoteSize: 90},
			{RelPath: "dir/download.txt", Status: statusRemoteOnly, RemoteSize: 50},
			{RelPath: evil, Status: statusLocalOnly, LocalSize: 100},
			{RelPath: "dir/extra.txt", Status: statusLocalOnly, LocalSize: 40},
			{RelPath: "dir/synced.txt", Status: statusSynced, LocalSize: 10, RemoteSize: 10},
		}, nil
	}
	m := newFakeHomeModel(t, f)
	m = enterFakeRoot(t, m)
	if n, ok := m.currentNode(); !ok || !n.isDir || n.path != "dir" {
		t.Fatalf("cursor node = %+v, want dir folder", n)
	}
	m, _ = press(t, m, "P")
	if m.mode != modeDeleteConfirm {
		t.Fatalf("mode after P = %v, want delete confirm", m.mode)
	}
	if len(m.deleteCandidates) != 2 || m.deleteCandidates[0].path != evil || m.deleteCandidates[1].path != "dir/extra.txt" {
		t.Fatalf("delete candidates = %+v, want [evil dir/extra.txt]", m.deleteCandidates)
	}
	if len(m.targets) != 2 || len(m.confirmedDeletes) != 0 {
		t.Fatalf("after P targets=%d confirmedDeletes=%v, want 2/empty", len(m.targets), m.confirmedDeletes)
	}
	raw := viewOf(m)
	plain := stripANSIForTest(raw)
	for _, want := range []string{
		"Missing on remote — delete local copy too?",
		"2 file(s) on this machine but not on remote",
		"evil[31mREDline.txt",
		"[y] delete local   [n] keep local   [esc] cancel",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("pull delete confirm missing %q:\n%s", want, plain)
		}
	}
	for _, bad := range []string{
		"Deleted locally", "missing locally but still in remote manifest",
		"delete on remote", "keep remote",
		"dir/diff.txt", "dir/download.txt", "dir/synced.txt",
	} {
		if strings.Contains(plain, bad) {
			t.Fatalf("pull delete confirm should not contain %q:\n%s", bad, plain)
		}
	}
	for _, bad := range []string{"\x1b[31mRED", "\u202e"} {
		if strings.Contains(raw, bad) {
			t.Fatalf("pull delete confirm leaked dangerous %q:\n%s", bad, raw)
		}
	}
	m, _ = press(t, m, "y")
	if m.mode != modeModal {
		t.Fatalf("mode after y = %v, want modal", m.mode)
	}
	if len(m.confirmedDeletes) != 2 || m.confirmedDeletes[0] != evil || m.confirmedDeletes[1] != "dir/extra.txt" {
		t.Fatalf("confirmedDeletes = %v, want [evil dir/extra.txt]", m.confirmedDeletes)
	}
	if len(m.deleteCandidates) != 0 {
		t.Fatalf("delete candidates not cleared after y: %d", len(m.deleteCandidates))
	}
	modal := stripANSIForTest(viewOf(m))
	for _, want := range []string{"Pull from Skills/", "1 new", "1 overwrite", "2 delete local", "[enter] pull", "[esc] cancel"} {
		if !strings.Contains(modal, want) {
			t.Fatalf("pull modal missing %q:\n%s", want, modal)
		}
	}
	if strings.Contains(modal, "delete remote") || strings.Contains(modal, "[enter] push") {
		t.Fatalf("pull modal leaked push labels:\n%s", modal)
	}
	m, _ = press(t, m, "enter")
	if m.mode != modeProgress {
		t.Fatalf("mode after enter = %v, want progress", m.mode)
	}
	if m.prog.total != 4 || len(m.prog.targets) != 2 || len(m.prog.deletes) != 2 {
		t.Fatalf("progress total=%d targets=%d deletes=%d, want 4/2/2", m.prog.total, len(m.prog.targets), len(m.prog.deletes))
	}
	if m.prog.current != "dir/diff.txt" {
		t.Fatalf("progress current = %q, want first target dir/diff.txt", m.prog.current)
	}
	if strings.Contains(stripANSIForTest(m.progressRender()), "Pushing") {
		t.Fatalf("pull progress should render Pulling:\n%s", m.progressRender())
	}
	if m.opCmd == nil {
		t.Fatal("pull op Cmd not stored on model")
	}
	rawDone := m.opCmd()
	done, ok := rawDone.(opDoneMsg)
	if !ok {
		t.Fatalf("op Cmd returned %T, want opDoneMsg", rawDone)
	}
	if done.err != nil || done.result.Downloaded != 2 || done.result.Deleted != 2 || done.result.Failed != 0 {
		t.Fatalf("done = %+v err=%v, want downloaded 2 deleted 2", done.result, done.err)
	}
	f.mu.Lock()
	gotPaths := append([]string(nil), f.pullPaths...)
	gotDeletes := append([]string(nil), f.pullDeletes...)
	pullCalls, pushCalls := f.pullCalls, f.pushCalls
	f.mu.Unlock()
	if len(gotPaths) != 2 || gotPaths[0] != "dir/diff.txt" || gotPaths[1] != "dir/download.txt" {
		t.Fatalf("backend Pull paths = %v, want [dir/diff.txt dir/download.txt]", gotPaths)
	}
	if len(gotDeletes) != 2 || gotDeletes[0] != evil || gotDeletes[1] != "dir/extra.txt" {
		t.Fatalf("backend Pull deletes = %v, want [evil dir/extra.txt]", gotDeletes)
	}
	if pullCalls != 1 || pushCalls != 0 {
		t.Fatalf("backend calls pull=%d push=%d, want 1/0", pullCalls, pushCalls)
	}
	updated, cmd := m.Update(done)
	m = updated.(Model)
	if m.mode != modeList {
		t.Fatalf("mode after opDone = %v, want list", m.mode)
	}
	if m.statusMsg != "pull done: downloaded 2, deleted 2, failed 0" {
		t.Fatalf("statusMsg = %q, want pull done with deleted count", m.statusMsg)
	}
	if len(m.confirmedDeletes) != 0 || m.deleteCandidates != nil || m.targets != nil || m.resultText != "" || m.prog.current != "" {
		t.Fatalf("opDone leaked state: deletes=%v candidates=%d targets=%d result=%q current=%q", m.confirmedDeletes, len(m.deleteCandidates), len(m.targets), m.resultText, m.prog.current)
	}
	m = runCmds(t, m, cmd)
	if view := stripANSIForTest(viewOf(m)); !strings.Contains(view, "downloaded 2, deleted 2") {
		t.Fatalf("list view missing pull done summary:\n%s", view)
	}
}

func TestPullDeleteConfirmNoKeepsLocalAndOpensModal(t *testing.T) {
	f := newFakeBackend()
	f.planFn = func(call, rootIndex int) ([]EntryDTO, error) {
		return []EntryDTO{
			{RelPath: "dir/local.txt", Status: statusLocalOnly, LocalSize: 100},
			{RelPath: "dir/remote.txt", Status: statusRemoteOnly, RemoteSize: 50},
		}, nil
	}
	m := newFakeHomeModel(t, f)
	m = enterFakeRoot(t, m)
	m, _ = press(t, m, "P")
	if m.mode != modeDeleteConfirm {
		t.Fatalf("mode after P = %v, want delete confirm", m.mode)
	}
	m, _ = press(t, m, "n")
	if m.mode != modeModal {
		t.Fatalf("mode after n = %v, want modal", m.mode)
	}
	if len(m.confirmedDeletes) != 0 || m.deleteCandidates != nil {
		t.Fatalf("n kept deletes in state: deletes=%v candidates=%d", m.confirmedDeletes, len(m.deleteCandidates))
	}
	if len(m.targets) != 1 || m.targets[0].path != "dir/remote.txt" {
		t.Fatalf("targets after n = %+v, want [dir/remote.txt]", m.targets)
	}
	modal := stripANSIForTest(viewOf(m))
	for _, want := range []string{"Pull from Skills/", "1 new", "0 overwrite", "0 delete local", "[enter] pull"} {
		if !strings.Contains(modal, want) {
			t.Fatalf("pull modal missing %q:\n%s", want, modal)
		}
	}
	m, _ = press(t, m, "enter")
	if m.mode != modeProgress {
		t.Fatalf("mode after enter = %v, want progress", m.mode)
	}
	if m.prog.total != 1 || len(m.prog.deletes) != 0 {
		t.Fatalf("progress total=%d deletes=%v, want 1/empty", m.prog.total, m.prog.deletes)
	}
	done, ok := m.opCmd().(opDoneMsg)
	if !ok {
		t.Fatal("op Cmd did not return opDoneMsg")
	}
	if done.err != nil || done.result.Downloaded != 1 || done.result.Deleted != 0 {
		t.Fatalf("done = %+v err=%v, want downloaded 1 deleted 0", done.result, done.err)
	}
	f.mu.Lock()
	gotPaths := append([]string(nil), f.pullPaths...)
	gotDeletes := append([]string(nil), f.pullDeletes...)
	f.mu.Unlock()
	if len(gotPaths) != 1 || gotPaths[0] != "dir/remote.txt" {
		t.Fatalf("backend Pull paths = %v, want [dir/remote.txt]", gotPaths)
	}
	if len(gotDeletes) != 0 {
		t.Fatalf("backend Pull deletes = %v, want empty after n", gotDeletes)
	}
	updated, _ := m.Update(done)
	m = updated.(Model)
	if m.statusMsg != "pull done: downloaded 1, deleted 0, failed 0" {
		t.Fatalf("statusMsg = %q, want pull done with deleted 0", m.statusMsg)
	}
}

func TestPullDeleteConfirmNoWithOnlyDeletesIsNothingToPull(t *testing.T) {
	f := newFakeBackend()
	f.planFn = func(call, rootIndex int) ([]EntryDTO, error) {
		return []EntryDTO{{RelPath: "dir/local.txt", Status: statusLocalOnly, LocalSize: 100}}, nil
	}
	m := newFakeHomeModel(t, f)
	m = enterFakeRoot(t, m)
	m, _ = press(t, m, "P")
	if m.mode != modeDeleteConfirm {
		t.Fatalf("mode after P = %v, want delete confirm", m.mode)
	}
	if len(m.targets) != 0 {
		t.Fatalf("pull targets = %d, want 0", len(m.targets))
	}
	m, _ = press(t, m, "n")
	if m.mode != modeList {
		t.Fatalf("mode after n = %v, want list", m.mode)
	}
	if m.statusMsg != "nothing to pull" {
		t.Fatalf("statusMsg = %q, want nothing to pull", m.statusMsg)
	}
	if len(m.confirmedDeletes) != 0 || m.deleteCandidates != nil || m.targets != nil {
		t.Fatalf("n leaked state: deletes=%v candidates=%d targets=%d", m.confirmedDeletes, len(m.deleteCandidates), len(m.targets))
	}
	f.mu.Lock()
	calls := f.pullCalls
	f.mu.Unlock()
	if calls != 0 {
		t.Fatalf("backend Pull calls = %d, want 0", calls)
	}
}

func TestPullDeleteConfirmEscCancelsWithoutCallingBackend(t *testing.T) {
	f := newFakeBackend()
	f.planFn = func(call, rootIndex int) ([]EntryDTO, error) {
		return []EntryDTO{
			{RelPath: "dir/keep.txt", Status: statusLocalOnly, LocalSize: 100},
			{RelPath: "dir/remote.txt", Status: statusRemoteOnly, RemoteSize: 50},
		}, nil
	}
	m := newFakeHomeModel(t, f)
	m = enterFakeRoot(t, m)
	m, _ = press(t, m, "space")
	if got := len(m.selectedFiles()); got != 2 {
		t.Fatalf("selected = %d, want 2", got)
	}
	m, _ = press(t, m, "P")
	if m.mode != modeDeleteConfirm {
		t.Fatalf("mode after P = %v, want delete confirm", m.mode)
	}
	m, _ = press(t, m, "esc")
	if m.mode != modeList {
		t.Fatalf("mode after esc = %v, want list", m.mode)
	}
	if len(m.confirmedDeletes) != 0 || m.deleteCandidates != nil || m.targets != nil {
		t.Fatalf("esc leaked state: deletes=%v candidates=%d targets=%d", m.confirmedDeletes, len(m.deleteCandidates), len(m.targets))
	}
	if m.statusMsg != "" {
		t.Fatalf("statusMsg after esc = %q, want empty", m.statusMsg)
	}
	if got := len(m.selectedFiles()); got != 2 {
		t.Fatalf("esc changed selection: selected=%d, want 2", got)
	}
	f.mu.Lock()
	calls := f.pullCalls
	f.mu.Unlock()
	if calls != 0 {
		t.Fatalf("backend Pull calls = %d, want 0", calls)
	}
}

func TestPullDeleteOnlyReachesDoneAndClears(t *testing.T) {
	f := newFakeBackend()
	f.planFn = func(call, rootIndex int) ([]EntryDTO, error) {
		return []EntryDTO{
			{RelPath: "dir/a.txt", Status: statusLocalOnly, LocalSize: 100},
			{RelPath: "dir/b.txt", Status: statusLocalOnly, LocalSize: 80},
		}, nil
	}
	m := newFakeHomeModel(t, f)
	m = enterFakeRoot(t, m)
	m, _ = press(t, m, "P")
	if m.mode != modeDeleteConfirm {
		t.Fatalf("mode after P = %v, want delete confirm", m.mode)
	}
	m, _ = press(t, m, "Y")
	if m.mode != modeModal {
		t.Fatalf("mode after Y = %v, want modal", m.mode)
	}
	modal := stripANSIForTest(viewOf(m))
	for _, want := range []string{"0 new", "0 overwrite", "2 delete local", "[enter] pull"} {
		if !strings.Contains(modal, want) {
			t.Fatalf("pull modal missing %q:\n%s", want, modal)
		}
	}
	m, _ = press(t, m, "enter")
	if m.mode != modeProgress {
		t.Fatalf("mode after enter = %v, want progress", m.mode)
	}
	if m.prog.total != 2 || len(m.targets) != 0 || len(m.prog.deletes) != 2 || m.prog.deletes[0] != "dir/a.txt" || m.prog.deletes[1] != "dir/b.txt" {
		t.Fatalf("deletion-only progress total=%d targets=%d deletes=%v, want 2/0/[dir/a.txt dir/b.txt]", m.prog.total, len(m.targets), m.prog.deletes)
	}
	if m.prog.current != "dir/a.txt" {
		t.Fatalf("progress current = %q, want first delete dir/a.txt", m.prog.current)
	}
	if m.opCmd == nil {
		t.Fatal("deletion-only pull did not start op Cmd")
	}
	rawDone := m.opCmd()
	done, ok := rawDone.(opDoneMsg)
	if !ok {
		t.Fatalf("op Cmd returned %T, want opDoneMsg", rawDone)
	}
	if done.err != nil || done.result.Downloaded != 0 || done.result.Deleted != 2 || done.result.Failed != 0 {
		t.Fatalf("done = %+v err=%v, want downloaded 0 deleted 2", done.result, done.err)
	}
	f.mu.Lock()
	gotPaths := append([]string(nil), f.pullPaths...)
	gotDeletes := append([]string(nil), f.pullDeletes...)
	pullCalls, pushCalls := f.pullCalls, f.pushCalls
	f.mu.Unlock()
	if len(gotPaths) != 0 {
		t.Fatalf("backend Pull paths = %v, want empty", gotPaths)
	}
	if len(gotDeletes) != 2 || gotDeletes[0] != "dir/a.txt" || gotDeletes[1] != "dir/b.txt" {
		t.Fatalf("backend Pull deletes = %v, want [dir/a.txt dir/b.txt]", gotDeletes)
	}
	if pullCalls != 1 || pushCalls != 0 {
		t.Fatalf("backend calls pull=%d push=%d, want 1/0", pullCalls, pushCalls)
	}
	updated, cmd := m.Update(done)
	m = updated.(Model)
	if m.mode != modeList {
		t.Fatalf("mode after opDone = %v, want list", m.mode)
	}
	if m.statusMsg != "pull done: downloaded 0, deleted 2, failed 0" {
		t.Fatalf("statusMsg = %q, want deleted-only pull done summary", m.statusMsg)
	}
	if len(m.confirmedDeletes) != 0 || m.deleteCandidates != nil || m.targets != nil {
		t.Fatalf("opDone leaked state: deletes=%v candidates=%d targets=%d", m.confirmedDeletes, len(m.deleteCandidates), len(m.targets))
	}
	m = runCmds(t, m, cmd)
	if view := stripANSIForTest(viewOf(m)); !strings.Contains(view, "deleted 2") {
		t.Fatalf("list view missing deleted count:\n%s", view)
	}
}

func TestPullDeleteConfirmScopeFollowsSelectionAndCursorFolder(t *testing.T) {
	f := newFakeBackend()
	f.planFn = func(call, rootIndex int) ([]EntryDTO, error) {
		return []EntryDTO{
			{RelPath: "keep.txt", Status: statusLocalOnly, LocalSize: 100},
			{RelPath: "remote.txt", Status: statusRemoteOnly, RemoteSize: 50},
			{RelPath: "other.txt", Status: statusLocalOnly, LocalSize: 30},
		}, nil
	}
	m := newFakeHomeModel(t, f)
	m = enterFakeRoot(t, m)
	if n, ok := m.currentNode(); !ok || n.path != "keep.txt" {
		t.Fatalf("initial cursor node = %+v, want keep.txt", n)
	}
	m, _ = press(t, m, "space")
	m, _ = press(t, m, "P")
	if m.mode != modeDeleteConfirm {
		t.Fatalf("P with selected local-only mode = %v, want delete confirm", m.mode)
	}
	if len(m.deleteCandidates) != 1 || m.deleteCandidates[0].path != "keep.txt" {
		t.Fatalf("selection delete candidates = %+v, want only keep.txt", m.deleteCandidates)
	}
	if len(m.targets) != 0 {
		t.Fatalf("selection pull targets = %d, want 0", len(m.targets))
	}
	plain := stripANSIForTest(viewOf(m))
	if !strings.Contains(plain, "keep.txt") || strings.Contains(plain, "other.txt") || strings.Contains(plain, "remote.txt") {
		t.Fatalf("selected-scope confirm listed wrong files:\n%s", plain)
	}
	m, _ = press(t, m, "esc")
	m, _ = press(t, m, "space") // deselect keep.txt; cursor still keep.txt
	m, _ = press(t, m, "j")
	if n, ok := m.currentNode(); !ok || n.path != "remote.txt" {
		t.Fatalf("cursor node after j = %+v, want remote.txt", n)
	}
	m, _ = press(t, m, "space")
	m, _ = press(t, m, "P")
	if m.mode != modeModal {
		t.Fatalf("P with only remote-only selected mode = %v, want modal (no delete confirm)", m.mode)
	}
	if len(m.confirmedDeletes) != 0 || len(m.deleteCandidates) != 0 {
		t.Fatalf("selection without local-only offered deletes: candidates=%d deletes=%v", len(m.deleteCandidates), m.confirmedDeletes)
	}
	modal := stripANSIForTest(viewOf(m))
	for _, want := range []string{"1 new", "0 delete local", "[enter] pull"} {
		if !strings.Contains(modal, want) {
			t.Fatalf("pull modal missing %q:\n%s", want, modal)
		}
	}
	m, _ = press(t, m, "esc")
	m, _ = press(t, m, "space") // deselect remote.txt
	m, _ = press(t, m, "j")
	if n, ok := m.currentNode(); !ok || n.path != "other.txt" {
		t.Fatalf("cursor node after j = %+v, want other.txt", n)
	}
	m, _ = press(t, m, "space")
	m, _ = press(t, m, "P")
	if m.mode != modeDeleteConfirm {
		t.Fatalf("P with selected other.txt mode = %v, want delete confirm", m.mode)
	}
	if len(m.deleteCandidates) != 1 || m.deleteCandidates[0].path != "other.txt" {
		t.Fatalf("selection delete candidates = %+v, want only other.txt", m.deleteCandidates)
	}
	plain = stripANSIForTest(viewOf(m))
	if strings.Contains(plain, "keep.txt") || strings.Contains(plain, "remote.txt") {
		t.Fatalf("confirm for other.txt listed out-of-scope files:\n%s", plain)
	}

	f2 := newFakeBackend()
	f2.planFn = func(call, rootIndex int) ([]EntryDTO, error) {
		return []EntryDTO{
			{RelPath: "a/local1.txt", Status: statusLocalOnly, LocalSize: 10},
			{RelPath: "a/remote1.txt", Status: statusRemoteOnly, RemoteSize: 20},
			{RelPath: "b/local2.txt", Status: statusLocalOnly, LocalSize: 30},
		}, nil
	}
	m2 := newFakeHomeModel(t, f2)
	m2 = enterFakeRoot(t, m2)
	if n, ok := m2.currentNode(); !ok || !n.isDir || n.path != "a" {
		t.Fatalf("cursor node = %+v, want folder a", n)
	}
	m2, _ = press(t, m2, "P")
	if m2.mode != modeDeleteConfirm {
		t.Fatalf("P on folder a mode = %v, want delete confirm", m2.mode)
	}
	if len(m2.deleteCandidates) != 1 || m2.deleteCandidates[0].path != "a/local1.txt" {
		t.Fatalf("folder delete candidates = %+v, want only a/local1.txt", m2.deleteCandidates)
	}
	if len(m2.targets) != 1 || m2.targets[0].path != "a/remote1.txt" {
		t.Fatalf("folder pull targets = %+v, want only a/remote1.txt", m2.targets)
	}
	plain2 := stripANSIForTest(viewOf(m2))
	if !strings.Contains(plain2, "a/local1.txt") || strings.Contains(plain2, "b/local2.txt") || strings.Contains(plain2, "a/remote1.txt") {
		t.Fatalf("folder-scope confirm listed wrong files:\n%s", plain2)
	}
}

func TestPullDeleteConfirmListsAtMostEightPaths(t *testing.T) {
	f := newFakeBackend()
	var entries []EntryDTO
	for i := 0; i < 10; i++ {
		entries = append(entries, EntryDTO{
			RelPath:   fmt.Sprintf("dir/local-%02d.txt", i),
			Status:    statusLocalOnly,
			LocalSize: 10,
		})
	}
	f.planFn = func(call, rootIndex int) ([]EntryDTO, error) { return entries, nil }
	m := newFakeHomeModel(t, f)
	m = enterFakeRoot(t, m)
	m, _ = press(t, m, "P")
	if m.mode != modeDeleteConfirm {
		t.Fatalf("mode after P = %v, want delete confirm", m.mode)
	}
	plain := stripANSIForTest(viewOf(m))
	if !strings.Contains(plain, "10 file(s) on this machine but not on remote") {
		t.Fatalf("pull delete confirm missing total count:\n%s", plain)
	}
	for i := 0; i < 8; i++ {
		want := fmt.Sprintf("local-%02d.txt", i)
		if !strings.Contains(plain, want) {
			t.Fatalf("pull delete confirm missing %q:\n%s", want, plain)
		}
	}
	for i := 8; i < 10; i++ {
		bad := fmt.Sprintf("local-%02d.txt", i)
		if strings.Contains(plain, bad) {
			t.Fatalf("pull delete confirm should cap listed paths, found %q:\n%s", bad, plain)
		}
	}
	if !strings.Contains(plain, "... and 2 more") {
		t.Fatalf("pull delete confirm missing overflow line:\n%s", plain)
	}
}

func TestOpDoneClearsPullDeletesBeforeNextPull(t *testing.T) {
	f := newFakeBackend()
	f.planFn = func(call, rootIndex int) ([]EntryDTO, error) {
		if call == 1 {
			return []EntryDTO{
				{RelPath: "dir/local-a.txt", Status: statusLocalOnly, LocalSize: 100},
				{RelPath: "dir/remote-a.txt", Status: statusRemoteOnly, RemoteSize: 50},
			}, nil
		}
		return []EntryDTO{{RelPath: "dir/remote-b.txt", Status: statusRemoteOnly, RemoteSize: 50}}, nil
	}
	m := newFakeHomeModel(t, f)
	m = enterFakeRoot(t, m)
	m, _ = press(t, m, "P")
	if m.mode != modeDeleteConfirm {
		t.Fatalf("mode after P = %v, want delete confirm", m.mode)
	}
	m, _ = press(t, m, "y")
	m, _ = press(t, m, "enter")
	if m.mode != modeProgress {
		t.Fatalf("mode after enter = %v, want progress", m.mode)
	}
	rawDone := m.opCmd()
	done, ok := rawDone.(opDoneMsg)
	if !ok || done.err != nil || done.result.Downloaded != 1 || done.result.Deleted != 1 {
		t.Fatalf("first op done = %T %+v err=%v, want downloaded 1 deleted 1", rawDone, done.result, done.err)
	}
	f.mu.Lock()
	firstDeletes := append([]string(nil), f.pullDeletes...)
	f.mu.Unlock()
	if len(firstDeletes) != 1 || firstDeletes[0] != "dir/local-a.txt" {
		t.Fatalf("first Pull deletes = %v, want [dir/local-a.txt]", firstDeletes)
	}
	updated, cmd := m.Update(done)
	m = updated.(Model)
	if m.mode != modeList {
		t.Fatalf("mode after first opDone = %v, want list", m.mode)
	}
	if len(m.confirmedDeletes) != 0 || m.deleteCandidates != nil {
		t.Fatalf("first opDone left delete state: deletes=%v candidates=%d", m.confirmedDeletes, len(m.deleteCandidates))
	}
	m = runCmds(t, m, cmd)
	m, _ = press(t, m, "P")
	if m.mode != modeModal {
		t.Fatalf("second P mode = %v, want modal (no local-only left)", m.mode)
	}
	if len(m.confirmedDeletes) != 0 {
		t.Fatalf("second pull started with stale deletes: %v", m.confirmedDeletes)
	}
	if len(m.targets) != 1 || m.targets[0].path != "dir/remote-b.txt" {
		t.Fatalf("second pull targets = %+v, want [dir/remote-b.txt]", m.targets)
	}
	if view := stripANSIForTest(viewOf(m)); !strings.Contains(view, "0 delete local") {
		t.Fatalf("second pull modal should show 0 delete local:\n%s", view)
	}
	m, _ = press(t, m, "enter")
	if m.mode != modeProgress {
		t.Fatalf("second enter mode = %v, want progress", m.mode)
	}
	rawDone2 := m.opCmd()
	done2, ok := rawDone2.(opDoneMsg)
	if !ok || done2.err != nil || done2.result.Downloaded != 1 || done2.result.Deleted != 0 {
		t.Fatalf("second op done = %T %+v err=%v, want downloaded 1 deleted 0", rawDone2, done2.result, done2.err)
	}
	f.mu.Lock()
	secondPaths := append([]string(nil), f.pullPaths...)
	secondDeletes := append([]string(nil), f.pullDeletes...)
	pullCalls, pushCalls := f.pullCalls, f.pushCalls
	f.mu.Unlock()
	if len(secondPaths) != 1 || secondPaths[0] != "dir/remote-b.txt" {
		t.Fatalf("second Pull paths = %v, want [dir/remote-b.txt]", secondPaths)
	}
	if len(secondDeletes) != 0 {
		t.Fatalf("second Pull deletes = %v, want empty (no stale deletes)", secondDeletes)
	}
	if pullCalls != 2 || pushCalls != 0 {
		t.Fatalf("backend calls pull=%d push=%d, want 2/0", pullCalls, pushCalls)
	}
	updated, _ = m.Update(done2)
	m = updated.(Model)
	if m.statusMsg != "pull done: downloaded 1, deleted 0, failed 0" {
		t.Fatalf("second statusMsg = %q, want deleted 0", m.statusMsg)
	}
}

func TestRefreshClearsStaleDeleteState(t *testing.T) {
	m := newListModel(t)
	m.targets = []*node{{path: "stale-target"}}
	m.deleteCandidates = []*node{{path: "stale-candidate"}}
	m.confirmedDeletes = []string{"stale-delete"}
	m, _ = press(t, m, "r")
	if !strings.Contains(m.statusMsg, "refreshed (mock)") {
		t.Fatalf("statusMsg = %q, want refreshed (mock)", m.statusMsg)
	}
	if m.targets != nil || m.deleteCandidates != nil || len(m.confirmedDeletes) != 0 {
		t.Fatalf("refresh leaked delete state: targets=%v candidates=%v deletes=%v", m.targets, m.deleteCandidates, m.confirmedDeletes)
	}
}

func TestMockBackendPullReportsDeleted(t *testing.T) {
	res, err := (MockBackend{}).Pull(
		context.Background(),
		0,
		[]string{"hallmark/references/layout-grids.md"},
		[]string{"hallmark/references/typography.md"},
		nil,
	)
	if err != nil {
		t.Fatalf("MockBackend.Pull: %v", err)
	}
	if res.Downloaded != 1 || res.Deleted != 1 || res.Failed != 0 {
		t.Fatalf("MockBackend.Pull result = %+v, want downloaded 1 deleted 1", res)
	}
}

func TestMockBackendPushReportsDeleted(t *testing.T) {
	res, err := (MockBackend{}).Push(
		context.Background(),
		0,
		[]string{"hallmark/references/typography.md"},
		[]string{"hallmark/references/layout-grids.md"},
		nil,
	)
	if err != nil {
		t.Fatalf("MockBackend.Push: %v", err)
	}
	if res.Uploaded != 1 || res.Deleted != 1 || res.Failed != 0 {
		t.Fatalf("MockBackend.Push result = %+v, want uploaded 1 deleted 1", res)
	}
}

func TestMockBackendSetupFields(t *testing.T) {
	data, err := MockBackend{}.Setup(context.Background())
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	wantKeys := []string{"R2_ACCESS_KEY_ID", "R2_SECRET_ACCESS_KEY", "R2_BUCKET_NAME", "ACCOUNT_ID"}
	if len(data.Fields) != len(wantKeys) {
		t.Fatalf("Setup fields = %+v, want %d canonical fields", data.Fields, len(wantKeys))
	}
	for i, f := range data.Fields {
		if f.Key != wantKeys[i] {
			t.Errorf("field %d Key = %q, want %q", i, f.Key, wantKeys[i])
		}
		if !f.Required {
			t.Errorf("field %s Required = false, want true", f.Key)
		}
		if f.Value != "" {
			t.Errorf("field %s Value = %q, want empty", f.Key, f.Value)
		}
		wantMasked := f.Key == "R2_SECRET_ACCESS_KEY"
		if f.Masked != wantMasked {
			t.Errorf("field %s Masked = %v, want %v", f.Key, f.Masked, wantMasked)
		}
	}
	if err := (MockBackend{}).SaveSetup(context.Background(), map[string]string{}); err != nil {
		t.Errorf("SaveSetup: %v, want nil", err)
	}
}
