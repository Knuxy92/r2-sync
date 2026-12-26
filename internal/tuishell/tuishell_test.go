package tuishell

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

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
	case "right":
		return tea.KeyPressMsg{Code: tea.KeyRight}
	case "left":
		return tea.KeyPressMsg{Code: tea.KeyLeft}
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "backspace":
		return tea.KeyPressMsg{Code: tea.KeyBackspace}
	case "space":
		return tea.KeyPressMsg{Code: ' ', Text: " "}
	default:
		return tea.KeyPressMsg{Code: []rune(s)[0], Text: s}
	}
}

func press(t *testing.T, m Model, key string) (Model, tea.Cmd) {
	t.Helper()
	updated, cmd := m.Update(keyMsgFor(key))
	model, ok := updated.(Model)
	if !ok {
		t.Fatalf("Update(%q) returned %T, want Model", key, updated)
	}
	return model, cmd
}

// runCmds executes a Cmd chain synchronously (Home/Plan loads) and feeds
// every resulting message back through Update.
func runCmds(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	for i := 0; i < 50 && cmd != nil; i++ {
		msg := cmd()
		if msg == nil {
			break
		}
		if _, quit := msg.(tea.QuitMsg); quit {
			break
		}
		updated, next := m.Update(msg)
		model, ok := updated.(Model)
		if !ok {
			t.Fatalf("runCmds Update returned %T, want Model", updated)
		}
		m = model
		cmd = next
	}
	return m
}

func newHomeModel(t *testing.T) Model {
	t.Helper()
	m := New(MockBackend{})
	return runCmds(t, m, m.Init())
}

func newListModel(t *testing.T) Model {
	t.Helper()
	m := newHomeModel(t)
	var cmd tea.Cmd
	m, cmd = press(t, m, "enter")
	m = runCmds(t, m, cmd)
	if m.mode != modeList {
		t.Fatalf("newListModel mode = %v, want list", m.mode)
	}
	return m
}

func feedTick(t *testing.T, m Model) (Model, tea.Cmd) {
	t.Helper()
	updated, cmd := m.Update(tickMsg{})
	model, ok := updated.(Model)
	if !ok {
		t.Fatalf("Update(tickMsg) returned %T, want Model", updated)
	}
	return model, cmd
}

func viewOf(m Model) string { return m.View().Content }

func visibleFileCount(m Model) int {
	n := 0
	for _, node := range m.visibleNodes() {
		if !node.isDir {
			n++
		}
	}
	return n
}

func TestCursorMoveJK(t *testing.T) {
	m := newListModel(t)
	if got := m.root().state.cursor; got != 0 {
		t.Fatalf("initial cursor = %d, want 0", got)
	}
	m, _ = press(t, m, "j")
	if got := m.root().state.cursor; got != 1 {
		t.Fatalf("after j cursor = %d, want 1", got)
	}
	m, _ = press(t, m, "j")
	m, _ = press(t, m, "k")
	if got := m.root().state.cursor; got != 1 {
		t.Fatalf("after j,j,k cursor = %d, want 1", got)
	}
	m, _ = press(t, m, "k")
	m, _ = press(t, m, "k")
	if got := m.root().state.cursor; got != 0 {
		t.Fatalf("cursor should clamp at 0, got %d", got)
	}
	m, _ = press(t, m, "down")
	if got := m.root().state.cursor; got != 1 {
		t.Fatalf("after down cursor = %d, want 1", got)
	}
}

func TestFoldUnfoldChangesVisibleRows(t *testing.T) {
	m := newListModel(t)
	before := len(m.visibleNodes())
	// Cursor starts on hallmark/ (expanded).
	m, _ = press(t, m, "h")
	if got := len(m.visibleNodes()); got >= before {
		t.Fatalf("after h visible=%d, want < %d", got, before)
	}
	n, _ := m.currentNode()
	if n == nil || n.name != "hallmark" || !n.folded {
		t.Fatalf("after h cursor node = %+v, want folded hallmark", n)
	}
	m, _ = press(t, m, "l")
	if got := len(m.visibleNodes()); got != before {
		t.Fatalf("after l visible=%d, want %d", got, before)
	}
}

func TestFoldFromFileFoldsParent(t *testing.T) {
	m := newListModel(t)
	// Move down to a file inside hallmark/references if present.
	for i := 0; i < 10; i++ {
		if n, ok := m.currentNode(); ok && !n.isDir {
			break
		}
		m, _ = press(t, m, "j")
	}
	n, ok := m.currentNode()
	if !ok || n.isDir {
		t.Fatalf("expected cursor on a file, got %+v", n)
	}
	m, _ = press(t, m, "h")
	cur, _ := m.currentNode()
	if cur == nil || !cur.isDir || !cur.folded {
		t.Fatalf("after h on file cursor = %+v, want folded parent dir", cur)
	}
}

func TestSpaceSelectsFile(t *testing.T) {
	m := newListModel(t)
	for i := 0; i < 12; i++ {
		if n, ok := m.currentNode(); ok && !n.isDir {
			break
		}
		m, _ = press(t, m, "j")
	}
	if len(m.selectedFiles()) != 0 {
		t.Fatalf("initial selected = %d, want 0", len(m.selectedFiles()))
	}
	m, _ = press(t, m, "space")
	if got := len(m.selectedFiles()); got != 1 {
		t.Fatalf("after space on file selected=%d, want 1", got)
	}
	if view := viewOf(m); !strings.Contains(view, "1 selected") {
		t.Fatalf("status line should show selection:\n%s", view)
	}
	m, _ = press(t, m, "space")
	if got := len(m.selectedFiles()); got != 0 {
		t.Fatalf("after second space selected=%d, want 0", got)
	}
}

func TestSpaceOnFolderTogglesDescendants(t *testing.T) {
	m := newListModel(t)
	// Cursor on hallmark/.
	want := len(descendantFiles(m.root().tops[0]))
	m, _ = press(t, m, "space")
	if got := len(m.selectedFiles()); got != want {
		t.Fatalf("folder space selected=%d, want all descendants %d", got, want)
	}
	m, _ = press(t, m, "space")
	if got := len(m.selectedFiles()); got != 0 {
		t.Fatalf("folder space again selected=%d, want 0", got)
	}
}

func TestSelectAllVisible(t *testing.T) {
	m := newListModel(t)
	visFiles := visibleFileCount(m)
	if visFiles == 0 {
		t.Fatal("no visible files initially")
	}
	m, _ = press(t, m, "a")
	if got := len(m.selectedFiles()); got != visFiles {
		t.Fatalf("after a selected=%d, want visible files %d", got, visFiles)
	}
	for _, n := range m.visibleNodes() {
		if !n.isDir && !m.root().selected[n.path] {
			t.Fatalf("visible file %s not selected after a", n.path)
		}
	}
}

func TestSelectAllFiles(t *testing.T) {
	setup := func() Model {
		t.Helper()
		f := newFakeBackend()
		f.planFn = func(call, rootIndex int) ([]EntryDTO, error) {
			return []EntryDTO{
				{RelPath: "visible.txt", Status: statusLocalOnly, LocalSize: 100},
				{RelPath: "synced.txt", Status: statusSynced, LocalSize: 50, RemoteSize: 50},
				{RelPath: "sub/folded.txt", Status: statusLocalOnly, LocalSize: 200},
			}, nil
		}
		m := enterFakeRoot(t, newFakeHomeModel(t, f))
		if m.root().state.filter != filterHideSynced {
			t.Fatalf("filter = %s, want hide-synced default", m.root().state.filter.label())
		}
		m, _ = press(t, m, "j")
		if n, ok := m.currentNode(); !ok || !n.isDir || n.path != "sub" {
			t.Fatalf("cursor after j = %+v, want sub dir", n)
		}
		m, _ = press(t, m, "h")
		if n, ok := m.currentNode(); !ok || !n.folded {
			t.Fatalf("after h cursor = %+v, want folded sub", n)
		}
		return m
	}
	hidden := []string{"synced.txt", "sub/folded.txt"}

	mVisible := setup()
	mVisible, _ = press(t, mVisible, "a")
	if !mVisible.root().selected["visible.txt"] {
		t.Fatal("a should select visible.txt")
	}
	for _, p := range hidden {
		if mVisible.root().selected[p] {
			t.Fatalf("a must not select hidden %s", p)
		}
	}

	mAll := setup()
	mAll, _ = press(t, mAll, "A")
	for _, p := range append([]string{"visible.txt"}, hidden...) {
		if !mAll.root().selected[p] {
			t.Fatalf("A should select %s", p)
		}
	}
	if got, want := len(mAll.selectedFiles()), len(allFilesOf(mAll.root().tops)); got != want {
		t.Fatalf("after A selected=%d, want all files %d", got, want)
	}
	if mAll.root().selected["sub"] {
		t.Fatal("A must not select folders")
	}
}

func TestTabSwitchesRootAndPreservesCursor(t *testing.T) {
	m := newListModel(t)
	m, _ = press(t, m, "j")
	m, _ = press(t, m, "j")
	var tabCmd tea.Cmd
	m, tabCmd = press(t, m, "tab")
	m = runCmds(t, m, tabCmd)
	if view := viewOf(m); !strings.Contains(view, "config -> Config/") || !strings.Contains(view, "AGENTS.md") {
		t.Fatalf("after tab header/files wrong:\n%s", view)
	}
	if strings.Contains(viewOf(m), "hallmark") {
		t.Fatalf("config root should not list skills rows:\n%s", viewOf(m))
	}
	m, _ = press(t, m, "shift+tab")
	if view := viewOf(m); !strings.Contains(view, "skills -> Skills/") {
		t.Fatalf("shift+tab should return to skills:\n%s", view)
	}
	if got := m.root().state.cursor; got != 2 {
		t.Fatalf("skills cursor after round-trip = %d, want preserved 2", got)
	}
}

func TestFilterCycleAndDefaultHideSynced(t *testing.T) {
	m := newListModel(t)
	if m.root().state.filter != filterHideSynced {
		t.Fatalf("default filter = %v, want hide-synced", m.root().state.filter.label())
	}
	for _, n := range m.visibleNodes() {
		if !n.isDir && n.status == statusSynced {
			t.Fatalf("synced file %s visible under hide-synced default", n.path)
		}
	}
	if view := viewOf(m); !strings.Contains(view, "filter:hide-synced") {
		t.Fatalf("status line must always show filter mode:\n%s", view)
	}
	wantOrder := []filterMode{filterAll, filterLocalOnly, filterDiffers, filterRemoteOnly, filterSynced, filterHideSynced}
	for _, want := range wantOrder {
		m, _ = press(t, m, "f")
		if m.root().state.filter != want {
			t.Fatalf("after f filter=%s, want %s", m.root().state.filter.label(), want.label())
		}
		if want == filterDiffers {
			for _, n := range m.visibleNodes() {
				if !n.isDir && n.status != statusDiffers {
					t.Fatalf("differs filter shows %s (%s)", n.path, n.status.label())
				}
			}
		}
	}
}

func TestSearchFilter(t *testing.T) {
	m := newListModel(t)
	before := len(m.visibleNodes())
	m, _ = press(t, m, "/")
	for _, ch := range "lottie" {
		m, _ = press(t, m, string(ch))
	}
	if !m.searching {
		t.Fatal("should be in search typing mode after / + chars")
	}
	if got := m.root().state.search; got != "lottie" {
		t.Fatalf("search query = %q, want lottie", got)
	}
	vis := m.visibleNodes()
	if len(vis) >= before {
		t.Fatalf("search should narrow visible rows: before=%d after=%d", before, len(vis))
	}
	for _, n := range vis {
		if !n.isDir && !strings.Contains(strings.ToLower(n.path), "lottie") {
			t.Fatalf("search result file %s does not match lottie", n.path)
		}
	}
	if view := viewOf(m); !strings.Contains(view, "/lottie") {
		t.Fatalf("view should show search query:\n%s", view)
	}
	// Enter leaves typing mode but keeps the filter.
	m, _ = press(t, m, "enter")
	if m.searching {
		t.Fatal("enter should leave search typing mode")
	}
	if got := m.root().state.search; got != "lottie" {
		t.Fatalf("enter should keep filter, query=%q", got)
	}
	// Esc while typing clears the query.
	m, _ = press(t, m, "/")
	m, _ = press(t, m, "x")
	m, _ = press(t, m, "esc")
	if m.searching || m.root().state.search != "" {
		t.Fatalf("esc in search should clear: searching=%v query=%q", m.searching, m.root().state.search)
	}
	if got := len(m.visibleNodes()); got != before {
		t.Fatalf("after clearing search visible=%d, want %d", got, before)
	}
}

func TestPushModalFromCursorRow(t *testing.T) {
	m := newListModel(t)
	// No selection: cursor is on hallmark/ folder, which has a
	// remote-only descendant so delete confirmation comes first.
	m, _ = press(t, m, "p")
	if m.mode != modeDeleteConfirm {
		t.Fatalf("mode after p = %v, want delete confirm", m.mode)
	}
	m, _ = press(t, m, "y")
	if m.mode != modeModal {
		t.Fatalf("mode after y = %v, want modal", m.mode)
	}
	if len(m.targets) == 0 {
		t.Fatal("modal from folder cursor should collect descendant push targets")
	}
	view := viewOf(m)
	for _, want := range []string{"Push to Skills/", "new", "overwrite", "1 delete", "[enter] push", "[esc] cancel"} {
		if !strings.Contains(view, want) {
			t.Fatalf("modal view missing %q:\n%s", want, view)
		}
	}
}

func TestMockDeleteConfirmKeepRemoteGoesToModalWithZeroDeletes(t *testing.T) {
	m := newListModel(t)
	m, _ = press(t, m, "p")
	if m.mode != modeDeleteConfirm {
		t.Fatalf("mode after p = %v, want delete confirm", m.mode)
	}
	m, _ = press(t, m, "n")
	if m.mode != modeModal {
		t.Fatalf("mode after n = %v, want modal", m.mode)
	}
	if len(m.confirmedDeletes) != 0 || m.deleteCandidates != nil {
		t.Fatalf("n left delete state: deletes=%v candidates=%d", m.confirmedDeletes, len(m.deleteCandidates))
	}
	if len(m.targets) == 0 {
		t.Fatal("keep remote on folder with uploads should still open modal with upload targets")
	}
	modal := stripANSIForTest(viewOf(m))
	for _, want := range []string{"Push to Skills/", "0 delete", "new", "overwrite", "[enter] push", "[esc] cancel"} {
		if !strings.Contains(modal, want) {
			t.Fatalf("modal view missing %q:\n%s", want, modal)
		}
	}
}

func TestMockDeleteOnlyFlowReachesResultAndClears(t *testing.T) {
	m := newListModel(t)
	target := "hallmark/references/layout-grids.md"
	found := false
	for i := 0; i < 200; i++ {
		if n, ok := m.currentNode(); ok && !n.isDir && n.path == target {
			found = true
			break
		}
		m, _ = press(t, m, "j")
	}
	if !found {
		t.Fatalf("cursor never reached remote-only mock file %s", target)
	}
	m, _ = press(t, m, "p")
	if m.mode != modeDeleteConfirm {
		t.Fatalf("mode after p on remote-only file = %v, want delete confirm", m.mode)
	}
	plain := stripANSIForTest(viewOf(m))
	for _, want := range []string{"1 file(s) missing locally but still in remote manifest", target} {
		if !strings.Contains(plain, want) {
			t.Fatalf("delete confirm missing %q:\n%s", want, plain)
		}
	}
	m, _ = press(t, m, "y")
	if m.mode != modeModal {
		t.Fatalf("mode after y = %v, want modal", m.mode)
	}
	modal := stripANSIForTest(viewOf(m))
	for _, want := range []string{"0 new", "0 overwrite", "1 delete", "[enter] push"} {
		if !strings.Contains(modal, want) {
			t.Fatalf("modal view missing %q:\n%s", want, modal)
		}
	}
	m, cmd := press(t, m, "enter")
	if m.mode != modeProgress {
		t.Fatalf("mode after enter = %v, want progress", m.mode)
	}
	if m.prog.total != 1 || len(m.targets) != 0 || len(m.prog.deletes) != 1 {
		t.Fatalf("deletion-only mock progress total=%d targets=%d deletes=%d, want 1/0/1", m.prog.total, len(m.targets), len(m.prog.deletes))
	}
	if cmd == nil {
		t.Fatal("deletion-only mock enter should schedule tick Cmd")
	}
	m, _ = feedTick(t, m)
	if m.mode != modeResult {
		t.Fatalf("mode after delete tick = %v, want result", m.mode)
	}
	if m.prog.done != 1 || m.prog.failed != 0 {
		t.Fatalf("after delete tick done=%d failed=%d, want 1/0", m.prog.done, m.prog.failed)
	}
	res := stripANSIForTest(viewOf(m))
	if !strings.Contains(res, "push done: done 1, failed 0 (mock)") {
		t.Fatalf("deletion-only mock result view wrong:\n%s", res)
	}
	m, _ = press(t, m, "x")
	if m.mode != modeList {
		t.Fatalf("mode after result key = %v, want list", m.mode)
	}
	if len(m.confirmedDeletes) != 0 || m.deleteCandidates != nil || m.targets != nil {
		t.Fatalf("mock result exit leaked state: deletes=%v candidates=%d targets=%d", m.confirmedDeletes, len(m.deleteCandidates), len(m.targets))
	}
}

func TestPullModalCountsOverwrite(t *testing.T) {
	m := newListModel(t)
	m, _ = press(t, m, "P")
	if m.mode != modeDeleteConfirm {
		t.Fatalf("mode after P = %v, want delete confirm (mock has local-only descendants)", m.mode)
	}
	m, _ = press(t, m, "n")
	if m.mode != modeModal {
		t.Fatalf("mode after n = %v, want modal", m.mode)
	}
	view := viewOf(m)
	for _, want := range []string{"Pull from Skills/", "1 new", "2 overwrite", "0 delete local", "[enter] pull"} {
		if !strings.Contains(view, want) {
			t.Fatalf("pull modal missing %q:\n%s", want, view)
		}
	}
}

func TestMockPullDeleteConfirmFolderCopyAndKeepLocal(t *testing.T) {
	m := newListModel(t)
	// Cursor starts on hallmark/; local-only descendants are
	// references/typography.md and templates/landing.html.
	m, _ = press(t, m, "P")
	if m.mode != modeDeleteConfirm {
		t.Fatalf("mode after P = %v, want delete confirm", m.mode)
	}
	if len(m.deleteCandidates) != 2 ||
		m.deleteCandidates[0].path != "hallmark/references/typography.md" ||
		m.deleteCandidates[1].path != "hallmark/templates/landing.html" {
		t.Fatalf("delete candidates = %+v, want typography.md and landing.html", m.deleteCandidates)
	}
	plain := stripANSIForTest(viewOf(m))
	for _, want := range []string{
		"Missing on remote — delete local copy too?",
		"2 file(s) on this machine but not on remote",
		"hallmark/references/typography.md",
		"hallmark/templates/landing.html",
		"[y] delete local   [n] keep local   [esc] cancel",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("pull delete confirm missing %q:\n%s", want, plain)
		}
	}
	for _, bad := range []string{
		"Deleted locally", "missing locally but still in remote manifest",
		"delete on remote", "keep remote",
		"layout-grids.md", "design-tokens.md", "dashboard.html",
	} {
		if strings.Contains(plain, bad) {
			t.Fatalf("pull delete confirm should not contain %q:\n%s", bad, plain)
		}
	}
	m, _ = press(t, m, "n")
	if m.mode != modeModal {
		t.Fatalf("mode after n = %v, want modal", m.mode)
	}
	if len(m.confirmedDeletes) != 0 || m.deleteCandidates != nil {
		t.Fatalf("n left delete state: deletes=%v candidates=%d", m.confirmedDeletes, len(m.deleteCandidates))
	}
	if len(m.targets) != 3 {
		t.Fatalf("pull targets after n = %d, want 3 (2 differs + 1 remote-only)", len(m.targets))
	}
	modal := stripANSIForTest(viewOf(m))
	for _, want := range []string{"Pull from Skills/", "1 new", "2 overwrite", "0 delete local", "[enter] pull", "[esc] cancel"} {
		if !strings.Contains(modal, want) {
			t.Fatalf("pull modal missing %q:\n%s", want, modal)
		}
	}
	for _, bad := range []string{"delete remote", "[enter] push", "Pushing"} {
		if strings.Contains(modal, bad) {
			t.Fatalf("pull modal should not contain %q:\n%s", bad, modal)
		}
	}
}

func TestMockPullDeleteConfirmEscCancels(t *testing.T) {
	m := newListModel(t)
	m, _ = press(t, m, "P")
	if m.mode != modeDeleteConfirm {
		t.Fatalf("mode after P = %v, want delete confirm", m.mode)
	}
	m, _ = press(t, m, "esc")
	if m.mode != modeList {
		t.Fatalf("mode after esc = %v, want list", m.mode)
	}
	if m.statusMsg != "" {
		t.Fatalf("statusMsg after esc = %q, want empty", m.statusMsg)
	}
	if len(m.confirmedDeletes) != 0 || m.deleteCandidates != nil || m.targets != nil {
		t.Fatalf("esc leaked state: deletes=%v candidates=%d targets=%d", m.confirmedDeletes, len(m.deleteCandidates), len(m.targets))
	}
}

func TestMockPullDeleteOnlyFlowReachesResultAndClears(t *testing.T) {
	m := newListModel(t)
	target := "hallmark/references/typography.md"
	found := false
	for i := 0; i < 200; i++ {
		if n, ok := m.currentNode(); ok && !n.isDir && n.path == target {
			found = true
			break
		}
		m, _ = press(t, m, "j")
	}
	if !found {
		t.Fatalf("cursor never reached local-only mock file %s", target)
	}
	m, _ = press(t, m, "P")
	if m.mode != modeDeleteConfirm {
		t.Fatalf("mode after P on local-only file = %v, want delete confirm", m.mode)
	}
	plain := stripANSIForTest(viewOf(m))
	for _, want := range []string{
		"Missing on remote — delete local copy too?",
		"1 file(s) on this machine but not on remote",
		target,
		"[y] delete local   [n] keep local   [esc] cancel",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("pull delete confirm missing %q:\n%s", want, plain)
		}
	}
	m, _ = press(t, m, "y")
	if m.mode != modeModal {
		t.Fatalf("mode after y = %v, want modal", m.mode)
	}
	modal := stripANSIForTest(viewOf(m))
	for _, want := range []string{"Pull from Skills/", "0 new", "0 overwrite", "1 delete local", "[enter] pull"} {
		if !strings.Contains(modal, want) {
			t.Fatalf("pull modal missing %q:\n%s", want, modal)
		}
	}
	if len(m.targets) != 0 || len(m.confirmedDeletes) != 1 || m.confirmedDeletes[0] != target {
		t.Fatalf("pull delete-only state targets=%d deletes=%v, want 0/[%s]", len(m.targets), m.confirmedDeletes, target)
	}
	m, cmd := press(t, m, "enter")
	if m.mode != modeProgress {
		t.Fatalf("mode after enter = %v, want progress", m.mode)
	}
	if m.prog.total != 1 || len(m.prog.targets) != 0 || len(m.prog.deletes) != 1 || m.prog.current != target {
		t.Fatalf("deletion-only mock progress total=%d targets=%d deletes=%v current=%q, want 1/0/[%s]/%s", m.prog.total, len(m.prog.targets), m.prog.deletes, m.prog.current, target, target)
	}
	if cmd == nil {
		t.Fatal("deletion-only mock enter should schedule tick Cmd")
	}
	if view := stripANSIForTest(m.progressRender()); !strings.Contains(view, "Pulling") || !strings.Contains(view, target) {
		t.Fatalf("pull delete-only progress view wrong:\n%s", view)
	}
	m, _ = feedTick(t, m)
	if m.mode != modeResult {
		t.Fatalf("mode after delete tick = %v, want result", m.mode)
	}
	if m.prog.done != 1 || m.prog.failed != 0 {
		t.Fatalf("after delete tick done=%d failed=%d, want 1/0", m.prog.done, m.prog.failed)
	}
	res := stripANSIForTest(viewOf(m))
	if !strings.Contains(res, "pull done: done 1, failed 0 (mock)") {
		t.Fatalf("deletion-only mock result view wrong:\n%s", res)
	}
	m, _ = press(t, m, "x")
	if m.mode != modeList {
		t.Fatalf("mode after result key = %v, want list", m.mode)
	}
	if len(m.confirmedDeletes) != 0 || m.deleteCandidates != nil || m.targets != nil || m.resultText != "" || m.prog.current != "" {
		t.Fatalf("mock result exit leaked state: deletes=%v candidates=%d targets=%d result=%q current=%q", m.confirmedDeletes, len(m.deleteCandidates), len(m.targets), m.resultText, m.prog.current)
	}
}

func TestMockPullCombinedDeleteFlowIncludesDeletesInProgress(t *testing.T) {
	m := newListModel(t)
	m, _ = press(t, m, "P")
	if m.mode != modeDeleteConfirm {
		t.Fatalf("mode after P = %v, want delete confirm", m.mode)
	}
	m, _ = press(t, m, "y")
	if m.mode != modeModal {
		t.Fatalf("mode after y = %v, want modal", m.mode)
	}
	modal := stripANSIForTest(viewOf(m))
	for _, want := range []string{"Pull from Skills/", "1 new", "2 overwrite", "2 delete local", "[enter] pull"} {
		if !strings.Contains(modal, want) {
			t.Fatalf("combined pull modal missing %q:\n%s", want, modal)
		}
	}
	if len(m.confirmedDeletes) != 2 || len(m.targets) != 3 {
		t.Fatalf("combined pull state targets=%d deletes=%d, want 3/2", len(m.targets), len(m.confirmedDeletes))
	}
	m, cmd := press(t, m, "enter")
	if m.mode != modeProgress {
		t.Fatalf("mode after enter = %v, want progress", m.mode)
	}
	if m.prog.total != 5 || len(m.prog.targets) != 3 || len(m.prog.deletes) != 2 {
		t.Fatalf("combined progress total=%d targets=%d deletes=%d, want 5/3/2", m.prog.total, len(m.prog.targets), len(m.prog.deletes))
	}
	if m.prog.current != "hallmark/references/design-tokens.md" {
		t.Fatalf("combined progress current = %q, want first target hallmark/references/design-tokens.md", m.prog.current)
	}
	if cmd == nil {
		t.Fatal("combined mock enter should schedule tick Cmd")
	}
	for i := 0; i < 20 && m.mode == modeProgress; i++ {
		m, _ = feedTick(t, m)
	}
	if m.mode != modeResult {
		t.Fatalf("mode after feeding ticks = %v, want result", m.mode)
	}
	if m.prog.done != 5 || m.prog.failed != 0 {
		t.Fatalf("after combined ticks done=%d failed=%d, want 5/0 (delete slots counted done)", m.prog.done, m.prog.failed)
	}
	res := stripANSIForTest(viewOf(m))
	if !strings.Contains(res, "pull done: done 5, failed 0 (mock)") {
		t.Fatalf("combined mock result view wrong:\n%s", res)
	}
}

func TestMockPullNothingToPull(t *testing.T) {
	m := newListModel(t)
	for i := 0; i < 10 && m.root().state.filter != filterSynced; i++ {
		m, _ = press(t, m, "f")
	}
	if m.root().state.filter != filterSynced {
		t.Fatalf("filter = %s, want synced", m.root().state.filter.label())
	}
	for i := 0; i < 20; i++ {
		if n, ok := m.currentNode(); ok && !n.isDir {
			break
		}
		m, _ = press(t, m, "j")
	}
	n, ok := m.currentNode()
	if !ok || n.isDir || n.status != statusSynced {
		t.Fatalf("cursor node = %+v, want a synced file", n)
	}
	m, _ = press(t, m, "space")
	if sel := m.selectedFiles(); len(sel) != 1 || sel[0].status != statusSynced {
		t.Fatalf("selected = %+v, want one synced file", sel)
	}
	m, _ = press(t, m, "P")
	if m.mode != modeList {
		t.Fatalf("mode after P on synced-only selection = %v, want list", m.mode)
	}
	if m.statusMsg != "nothing to pull" {
		t.Fatalf("statusMsg = %q, want nothing to pull", m.statusMsg)
	}
	if m.deleteCandidates != nil || len(m.confirmedDeletes) != 0 || m.targets != nil {
		t.Fatalf("nothing-to-pull leaked state: candidates=%d deletes=%v targets=%d", len(m.deleteCandidates), m.confirmedDeletes, len(m.targets))
	}
}

func TestModalEscCancelsAndKeepsSelection(t *testing.T) {
	m := newListModel(t)
	m, _ = press(t, m, "a")
	selBefore := len(m.selectedFiles())
	m, _ = press(t, m, "p")
	if m.mode != modeDeleteConfirm {
		t.Fatalf("mode after p = %v, want delete confirm", m.mode)
	}
	m, _ = press(t, m, "y")
	if m.mode != modeModal {
		t.Fatalf("mode after y = %v, want modal", m.mode)
	}
	m, _ = press(t, m, "esc")
	if m.mode != modeList {
		t.Fatalf("mode after esc in modal = %v, want list", m.mode)
	}
	if got := len(m.selectedFiles()); got != selBefore {
		t.Fatalf("esc cancel changed selection: before=%d after=%d", selBefore, got)
	}
	if len(m.confirmedDeletes) != 0 || m.deleteCandidates != nil || m.targets != nil {
		t.Fatalf("esc in modal leaked delete state: deletes=%v candidates=%d targets=%d", m.confirmedDeletes, len(m.deleteCandidates), len(m.targets))
	}
}

func TestModalEnterStartsProgressAndTickAdvances(t *testing.T) {
	m := newListModel(t)
	m, _ = press(t, m, "p")
	m, _ = press(t, m, "y")
	m, cmd := press(t, m, "enter")
	if m.mode != modeProgress {
		t.Fatalf("mode after enter in modal = %v, want progress", m.mode)
	}
	if cmd == nil {
		t.Fatal("enter in modal should return tick Cmd")
	}
	// Execute the tick Cmd synchronously once (waits one tick interval).
	msg := cmd()
	if _, ok := msg.(tickMsg); !ok {
		t.Fatalf("tick Cmd produced %T, want tickMsg", msg)
	}
	updated, _ := m.Update(msg)
	m = updated.(Model)
	if got := m.prog.done + m.prog.failed; got != 1 {
		t.Fatalf("after first tick processed=%d, want 1", got)
	}
	// Feed further ticks directly instead of waiting.
	m, _ = feedTick(t, m)
	m, _ = feedTick(t, m)
	if got := m.prog.done + m.prog.failed; got != 3 {
		t.Fatalf("after 3 ticks processed=%d, want 3", got)
	}
	if view := viewOf(m); !strings.Contains(view, "Pushing") || !strings.Contains(view, "[esc] stop") {
		t.Fatalf("progress view missing Push/bar/stop:\n%s", view)
	}
}

func TestProgressEscStopsToResultThenAnyKeyBack(t *testing.T) {
	m := newListModel(t)
	m, _ = press(t, m, "p")
	m, _ = press(t, m, "y")
	m, _ = press(t, m, "enter")
	m, _ = feedTick(t, m)
	m, _ = press(t, m, "esc")
	if m.mode != modeResult {
		t.Fatalf("mode after esc in progress = %v, want result", m.mode)
	}
	if view := viewOf(m); !strings.Contains(view, "push stopped: done") || !strings.Contains(view, "(mock)") {
		t.Fatalf("result view wrong:\n%s", view)
	}
	m, _ = press(t, m, "x")
	if m.mode != modeList {
		t.Fatalf("mode after any key on result = %v, want list", m.mode)
	}
}

func TestProgressCompletesWithDeterministicLottieFailure(t *testing.T) {
	m := newListModel(t)
	m, _ = press(t, m, "a")
	m, _ = press(t, m, "p")
	m, _ = press(t, m, "y")
	m, _ = press(t, m, "enter")
	for i := 0; i < 200 && m.mode == modeProgress; i++ {
		m, _ = feedTick(t, m)
	}
	if m.mode != modeResult {
		t.Fatalf("after feeding ticks mode=%v, want result", m.mode)
	}
	if m.prog.failed != 1 {
		t.Fatalf("failed=%d, want deterministic 1 (lottie)", m.prog.failed)
	}
	if m.prog.done == 0 {
		t.Fatal("done should be > 0")
	}
	if got := m.prog.done + m.prog.failed; got != m.prog.total {
		t.Fatalf("processed=%d, want total=%d (deletes included in mock progress)", got, m.prog.total)
	}
	if view := viewOf(m); !strings.Contains(view, "failed 1") {
		t.Fatalf("result should show failed count:\n%s", view)
	}
}

func TestDiffPaneAndRefresh(t *testing.T) {
	m := newListModel(t)
	m, _ = press(t, m, "d")
	if !m.showDiff {
		t.Fatal("d should show diff pane")
	}
	if view := viewOf(m); !strings.Contains(view, "diff:") {
		t.Fatalf("diff pane missing:\n%s", view)
	}
	m, _ = press(t, m, "d")
	if m.showDiff {
		t.Fatal("second d should hide diff pane")
	}
	m, _ = press(t, m, "r")
	if view := viewOf(m); !strings.Contains(view, "refreshed (mock)") {
		t.Fatalf("r should show refreshed (mock):\n%s", view)
	}
}

func TestHelpOverlay(t *testing.T) {
	m := newListModel(t)
	m, _ = press(t, m, "?")
	if view := viewOf(m); !strings.Contains(view, "Help") || !strings.Contains(view, "local-only") {
		t.Fatalf("help view missing legend:\n%s", view)
	}
	m, _ = press(t, m, "esc")
	if m.help {
		t.Fatal("esc should close help")
	}
}

func TestQuitKeys(t *testing.T) {
	for _, key := range []string{"q", "ctrl+c"} {
		m := newListModel(t)
		_, cmd := press(t, m, key)
		if cmd == nil {
			t.Fatalf("press %q: expected Quit Cmd", key)
		}
		if _, ok := cmd().(tea.QuitMsg); !ok {
			t.Fatalf("press %q: cmd() should be tea.QuitMsg", key)
		}
	}
}

func TestWindowSizeSmallTerminal(t *testing.T) {
	m := newListModel(t)
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 60, Height: 12})
	m = updated.(Model)
	lines := strings.Split(viewOf(m), "\n")
	if len(lines) > 12 {
		t.Fatalf("view lines=%d > height 12:\n%s", len(lines), viewOf(m))
	}
	for i := 0; i < 20; i++ {
		m, _ = press(t, m, "j")
	}
	if m.root().state.offset == 0 {
		t.Fatal("window should scroll (offset>0) after moving cursor down in small terminal")
	}
	if view := viewOf(m); !strings.Contains(view, " >") {
		t.Fatalf("cursor row marker missing:\n%s", view)
	}
}

func TestMockRootsShape(t *testing.T) {
	m := newListModel(t)
	if len(m.roots) != 3 {
		t.Fatalf("roots=%d, want 3 (skills/config/projects)", len(m.roots))
	}
	skills := allFilesOf(m.roots[0].tops)
	if len(skills) < 40 || len(skills) > 60 {
		t.Fatalf("skills mock files=%d, want 40-60 rows", len(skills))
	}
	seen := map[string]bool{}
	for _, f := range skills {
		seen[strings.Split(f.path, "/")[0]] = true
	}
	for _, want := range []string{"hallmark", "handoff", "how-plan", "hyperframes-animation"} {
		if !seen[want] {
			t.Fatalf("skills mock missing %s", want)
		}
	}
	// Load the config root via tab.
	var cmd tea.Cmd
	m, cmd = press(t, m, "tab")
	m = runCmds(t, m, cmd)
	cfg := allFilesOf(m.roots[1].tops)
	if len(cfg) != 2 || cfg[0].name != "AGENTS.md" || cfg[1].name != "opencode.jsonc" {
		t.Fatalf("config mock wrong: %+v", cfg)
	}
	// Load the projects root via Home (enter from esc-back).
	m, _ = press(t, m, "esc")
	m, _ = press(t, m, "j")
	m, _ = press(t, m, "j")
	m, cmd = press(t, m, "enter")
	m = runCmds(t, m, cmd)
	proj := allFilesOf(m.roots[2].tops)
	if len(proj) != 5 {
		t.Fatalf("projects mock files=%d, want 5", len(proj))
	}
}
func stripANSIForTest(s string) string {
	var b strings.Builder
	inEsc, inCSI, inOSC := false, false, false
	for _, r := range s {
		if inOSC {
			if r == '\a' {
				inOSC = false
			} else if r == '\x1b' {
				inOSC = false
				inEsc = true
			}
			continue
		}
		if inCSI {
			if r >= '@' && r <= '~' {
				inCSI = false
			}
			continue
		}
		if inEsc {
			inEsc = false
			switch r {
			case ']':
				inOSC = true
			case '[':
				inCSI = true
			}
			continue
		}
		if r == '\x1b' {
			inEsc = true
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func TestHomeHeaderWelcomeMenuAlignAndWarnings(t *testing.T) {
	m := newHomeModel(t)
	if m.mode != modeHome {
		t.Fatalf("initial mode = %v, want home", m.mode)
	}
	view := viewOf(m)
	lines := strings.Split(view, "\n")
	if len(lines) == 0 {
		t.Fatal("home view empty")
	}
	first := stripANSIForTest(lines[0])
	plainView := stripANSIForTest(view)
	if !strings.HasPrefix(first, "r2-sync") {
		t.Fatalf("home first line should start with r2-sync: %q\n%s", first, view)
	}
	if !strings.HasSuffix(first, "* R2 connected (mock)") {
		t.Fatalf("home first line should end with status: %q\n%s", first, view)
	}
	for _, want := range []string{
		"Welcome back, Knuxy92. Last sync 2 hours ago",
		"> Skills", "Config", "Projects", "SecretBox",
		"~/.agents/skills", "~/.config/opencode", "~/Projects",
		"(no path set)", "(unavailable)",
		"▲ Projects: pullPath not set — using ~/Projects",
		"▲ SecretBox: PathTarget not set — cannot open",
		"j/k move  enter open  q quit",
	} {
		if !strings.Contains(plainView, want) {
			t.Fatalf("home view missing %q:\n%s", want, view)
		}
	}
	for _, bad := range []string{"[ Skills ]", "[ Config ]", "[ Projects ]", "[ SecretBox ]", "█", "Welcome Back!"} {
		if strings.Contains(view, bad) {
			t.Fatalf("home view should not contain %q:\n%s", bad, view)
		}
	}
	col := -1
	for _, want := range []string{"~/.agents/skills", "~/.config/opencode", "~/Projects"} {
		found := false
		for _, line := range lines {
			plain := stripANSIForTest(line)
			if i := strings.Index(plain, want); i >= 0 {
				found = true
				if col < 0 {
					col = i
				} else if i != col {
					t.Fatalf("path column misaligned: %q at %d, want %d\n%s", want, i, col, view)
				}
				break
			}
		}
		if !found {
			t.Fatalf("home view missing path %q:\n%s", want, view)
		}
	}
}

func TestHomeMoveClampAndEnterSkillsEscBackPreservesCursor(t *testing.T) {
	m := newHomeModel(t)
	if m.homeCursor != 0 {
		t.Fatalf("initial homeCursor=%d, want 0", m.homeCursor)
	}
	m, _ = press(t, m, "k")
	if m.homeCursor != 0 {
		t.Fatalf("home cursor should clamp at 0, got %d", m.homeCursor)
	}
	m, _ = press(t, m, "j")
	if m.homeCursor != 1 {
		t.Fatalf("after j homeCursor=%d, want 1", m.homeCursor)
	}
	m, _ = press(t, m, "down")
	m, _ = press(t, m, "up")
	if m.homeCursor != 1 {
		t.Fatalf("down/up homeCursor=%d, want 1", m.homeCursor)
	}
	m, _ = press(t, m, "k")
	var enterCmd tea.Cmd
	m, enterCmd = press(t, m, "enter")
	m = runCmds(t, m, enterCmd)
	if m.mode != modeList || m.rootIdx != 0 {
		t.Fatalf("enter Skills mode=%v rootIdx=%d, want list/0", m.mode, m.rootIdx)
	}
	m, _ = press(t, m, "j")
	m, _ = press(t, m, "j")
	if got := m.root().state.cursor; got != 2 {
		t.Fatalf("list cursor=%d, want 2", got)
	}
	m, _ = press(t, m, "esc")
	if m.mode != modeHome {
		t.Fatalf("esc from list mode=%v, want home", m.mode)
	}
	m, enterCmd = press(t, m, "enter")
	m = runCmds(t, m, enterCmd)
	if m.mode != modeList {
		t.Fatalf("re-enter mode=%v, want list", m.mode)
	}
	if got := m.root().state.cursor; got != 2 {
		t.Fatalf("list cursor after re-enter=%d, want preserved 2", got)
	}
}

func TestHomeEnterSecretBoxStaysHome(t *testing.T) {
	m := newHomeModel(t)
	m, _ = press(t, m, "j")
	m, _ = press(t, m, "j")
	m, _ = press(t, m, "j")
	if m.homeCursor != 3 {
		t.Fatalf("homeCursor=%d, want 3 (SecretBox)", m.homeCursor)
	}
	m, _ = press(t, m, "j")
	if m.homeCursor != 3 {
		t.Fatalf("home cursor should clamp at last, got %d", m.homeCursor)
	}
	before := m.rootIdx
	m, _ = press(t, m, "enter")
	if m.mode != modeHome {
		t.Fatalf("enter SecretBox mode=%v, want home (disabled)", m.mode)
	}
	if m.rootIdx != before {
		t.Fatalf("enter SecretBox changed rootIdx %d -> %d", before, m.rootIdx)
	}
	if !strings.Contains(m.statusMsg, "Cannot open: PathTarget not set") {
		t.Fatalf("statusMsg=%q, want PathTarget reason", m.statusMsg)
	}
	if view := viewOf(m); !strings.Contains(view, "Cannot open: PathTarget not set") {
		t.Fatalf("home view should show disabled reason:\n%s", view)
	}
}

func TestHomeEnterProjects(t *testing.T) {
	m := newHomeModel(t)
	m, _ = press(t, m, "j")
	m, _ = press(t, m, "j")
	var enterCmd tea.Cmd
	m, enterCmd = press(t, m, "enter")
	m = runCmds(t, m, enterCmd)
	if m.mode != modeList || m.root().name != "projects" {
		t.Fatalf("enter Projects mode=%v root=%s, want list/projects", m.mode, m.root().name)
	}
	if view := viewOf(m); !strings.Contains(view, "notes.md") {
		t.Fatalf("projects list missing notes.md:\n%s", view)
	}
}

func TestHomeNarrowWidthFallbackNoOverflow(t *testing.T) {
	m := newHomeModel(t)
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 40, Height: 24})
	m = updated.(Model)
	if m.mode != modeHome {
		t.Fatalf("mode=%v, want home", m.mode)
	}
	view := viewOf(m)
	if !strings.Contains(view, "Welcome back, Knuxy92.") {
		t.Fatalf("narrow home welcome line missing:\n%s", view)
	}
	if strings.Contains(view, "█") {
		t.Fatalf("narrow home should not use 3D banner:\n%s", view)
	}
	first := stripANSIForTest(strings.Split(view, "\n")[0])
	if !strings.Contains(first, "r2-sync") || !strings.Contains(first, "* R2 connected (mock)") {
		t.Fatalf("narrow header should keep status on first line: %q\n%s", first, view)
	}
	for _, line := range strings.Split(view, "\n") {
		plain := stripANSIForTest(line)
		if n := len([]rune(plain)); n > 40 {
			t.Fatalf("line rune width %d > 40: %q\nfull view:\n%s", n, plain, view)
		}
	}
}

func TestHomeShowsDragDropHint(t *testing.T) {
	m := newHomeModel(t)
	if m.mode != modeHome {
		t.Fatalf("mode=%v, want home", m.mode)
	}
	plain := stripANSIForTest(viewOf(m))
	if !strings.Contains(plain, "Drag Drop Here To Share File / Folder") {
		t.Fatalf("home view missing drag-drop hint:\n%s", plain)
	}
	hintIdx := strings.Index(plain, "Drag Drop Here To Share File / Folder")
	footerIdx := strings.Index(plain, "j/k move")
	if footerIdx < 0 || hintIdx > footerIdx {
		t.Fatalf("drag-drop hint should appear before the footer:\n%s", plain)
	}
}

func TestHomeSetupNeededShowsDragDropHint(t *testing.T) {
	f := newFakeBackend()
	f.home.Connected = false
	f.home.SetupNeeded = true
	f.home.Missing = []string{"R2_ACCESS_KEY_ID"}
	f.setupData = validSetupDataForTest()
	m := newFakeHomeModel(t, f)
	plain := stripANSIForTest(viewOf(m))
	if !strings.Contains(plain, "R2 not configured") {
		t.Fatalf("setup-needed home missing banner:\n%s", plain)
	}
	if !strings.Contains(plain, "Drag Drop Here To Share File / Folder") {
		t.Fatalf("setup-needed home missing drag-drop hint:\n%s", plain)
	}
}

func TestHomeDisconnectedShowsDragDropHint(t *testing.T) {
	f := newFakeBackend()
	f.home.Connected = false
	f.home.SetupNeeded = false
	f.setupData = validSetupDataForTest()
	m := newFakeHomeModel(t, f)
	plain := stripANSIForTest(viewOf(m))
	if !strings.Contains(plain, "* R2 disconnected") {
		t.Fatalf("disconnected home missing status:\n%s", plain)
	}
	if !strings.Contains(plain, "Drag Drop Here To Share File / Folder") {
		t.Fatalf("disconnected home missing drag-drop hint:\n%s", plain)
	}
}

func TestHomeDragDropHintNarrowWidthNoOverflow(t *testing.T) {
	for _, width := range []int{10, 24} {
		m := newHomeModel(t)
		updated, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: 24})
		m = updated.(Model)
		if m.mode != modeHome {
			t.Fatalf("width %d: mode=%v, want home", width, m.mode)
		}
		// effectiveWidth clamps terminal widths below 24 to 24; every
		// rendered line is bounded by that effective width.
		limit := m.effectiveWidth()
		view := viewOf(m)
		plainView := stripANSIForTest(view)
		if !strings.Contains(plainView, "Drag Drop Here") {
			t.Fatalf("width %d: home view missing truncated drag-drop hint:\n%s", width, plainView)
		}
		for _, line := range strings.Split(view, "\n") {
			plain := stripANSIForTest(line)
			if n := len([]rune(plain)); n > limit {
				t.Fatalf("width %d: line rune width %d > %d: %q\nfull view:\n%s", width, n, limit, plain, view)
			}
		}
	}
}

func TestRenderProgressBarBlockShades(t *testing.T) {
	cases := []struct {
		processed, total, width int
		want                    string
	}{
		{0, 10, 16, strings.Repeat("░", 16)},
		{10, 10, 16, strings.Repeat("█", 16)},
		{0, 0, 16, strings.Repeat("░", 16)},
		{-5, 10, 16, strings.Repeat("░", 16)},
		{99, 10, 16, strings.Repeat("█", 16)},
		{5, 10, 16, strings.Repeat("█", 8) + strings.Repeat("░", 8)},
		{1, 64, 16, "▒" + strings.Repeat("░", 15)},
		{1, 32, 16, "▓" + strings.Repeat("░", 15)},
		{17, 32, 16, strings.Repeat("█", 8) + "▓" + strings.Repeat("░", 7)},
	}
	for _, c := range cases {
		got := stripANSIForTest(renderProgressBar(c.processed, c.total, c.width))
		if got != c.want {
			t.Errorf("renderProgressBar(%d,%d,%d) = %q, want %q", c.processed, c.total, c.width, got, c.want)
		}
	}
	if got := stripANSIForTest(renderProgressBar(1, 2, 0)); got != "" {
		t.Errorf("renderProgressBar width 0 = %q, want empty", got)
	}
	for _, p := range []int{1, 3, 7, 15, 31} {
		got := stripANSIForTest(renderProgressBar(p, 32, 16))
		if n := len([]rune(got)); n != 16 {
			t.Errorf("bar width = %d, want 16 (%q)", n, got)
		}
		for _, r := range got {
			if !strings.ContainsRune("░▒▓█", r) {
				t.Errorf("bar contains %q outside block shades: %q", r, got)
			}
		}
	}
}

func TestProgressAndShareRenderUseBlockBar(t *testing.T) {
	m := newListModel(t)
	m.mode = modeProgress
	m.prog = progressState{action: actionPush, total: 4, done: 2, current: "a.txt"}
	view := stripANSIForTest(m.progressRender())
	if !strings.Contains(view, "Pushing  ["+strings.Repeat("█", 8)+strings.Repeat("░", 8)+"]  2/4") {
		t.Fatalf("progress view missing block bar 2/4:\n%s", view)
	}

	m.sharePath = "a.txt"
	m.shareRelPath = "sub/a.txt"
	m.shareDone = 1
	m.shareTotal = 2
	sview := stripANSIForTest(m.shareProgressRender())
	if !strings.Contains(sview, "["+strings.Repeat("█", 8)+strings.Repeat("░", 8)+"]  1/2") {
		t.Fatalf("share progress view missing block bar 1/2:\n%s", sview)
	}
}
