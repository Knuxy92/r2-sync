package tuishell

import (
	"context"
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
	pullPaths   []string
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

func (f *fakeBackend) Push(ctx context.Context, rootIndex int, paths []string, onProgress func(ProgressDTO)) (OpResult, error) {
	f.mu.Lock()
	f.pushPaths = append([]string(nil), paths...)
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
	return OpResult{Uploaded: len(paths)}, nil
}

func (f *fakeBackend) Pull(ctx context.Context, rootIndex int, paths []string, onProgress func(ProgressDTO)) (OpResult, error) {
	f.mu.Lock()
	f.pullPaths = append([]string(nil), paths...)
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
	return OpResult{Downloaded: len(paths)}, nil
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
