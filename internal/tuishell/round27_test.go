package tuishell

import (
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
)

func TestStripTerminalControlTable(t *testing.T) {
	cases := []struct{ in, want string }{
		{"plain.txt", "plain.txt"},
		{"a\x1b[31mRED\x1b[0mb", "a[31mRED[0mb"},
		{"line1\nline2\rline3", "line1line2line3"},
		{"a\x00b\x07c\x7fd", "abcd"},
		{"a\u0085b\u009fc", "abc"},
		{"a\u202eb\u2066c\ufeffd", "abcd"},
		{"\u202a\u202b\u202c\u202d\u2067\u2068\u2069", ""},
	}
	for _, c := range cases {
		if got := stripTerminalControl(c.in); got != c.want {
			t.Errorf("stripTerminalControl(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestEscapeFilenameStrippedInViewButPathPreserved(t *testing.T) {
	thePath := "evil\x1b[31mRED\nline\u202e.txt"
	f := newFakeBackend()
	f.planFn = func(call, rootIndex int) ([]EntryDTO, error) {
		return []EntryDTO{
			{RelPath: thePath, Status: statusLocalOnly, LocalSize: 100},
			{RelPath: "good.txt", Status: statusLocalOnly, LocalSize: 100},
		}, nil
	}
	m := newFakeHomeModel(t, f)
	m = enterFakeRoot(t, m)
	plain := stripANSIForTest(viewOf(m))
	for _, bad := range []string{"\x1b", "\r", "\u202e", "\u2066"} {
		if strings.Contains(plain, bad) {
			t.Errorf("plain view contains dangerous %q:\n%s", bad, plain)
		}
	}
	// The filename ESC was removed before rendering, so its literal
	// "[31m" survives as visible text instead of being eaten as a
	// renderer escape sequence, and the embedded newline cannot have
	// forged a second row.
	if !strings.Contains(plain, "evil[31mREDline") {
		t.Fatalf("plain view missing sanitized filename text:\n%s", plain)
	}
	found := false
	for _, file := range allFilesOf(m.root().tops) {
		if strings.HasPrefix(file.path, "evil") {
			found = true
			if file.path != thePath {
				t.Fatalf("node path = %q, want original %q (display stripping must not rewrite the working path)", file.path, thePath)
			}
		}
	}
	if !found {
		t.Fatal("evil file missing from tree")
	}
	// Selection still keys on the original path.
	m, _ = press(t, m, "space")
	sel := m.selectedFiles()
	if len(sel) != 1 || sel[0].path != thePath {
		t.Fatalf("selected = %+v, want the original evil path", sel)
	}
	// Diff pane shows the same sanitized display.
	m, _ = press(t, m, "d")
	plain = stripANSIForTest(viewOf(m))
	if strings.Contains(plain, "\x1b") || strings.Contains(plain, "\u202e") {
		t.Fatalf("diff pane leaks dangerous bytes:\n%s", plain)
	}
	if !strings.Contains(plain, "evil[31mREDline") {
		t.Fatalf("diff pane missing sanitized filename:\n%s", plain)
	}
}

func TestOpCmdPushDoubleExecuteSafe(t *testing.T) {
	f := newFakeBackend()
	f.planFn = func(call, rootIndex int) ([]EntryDTO, error) {
		return []EntryDTO{{RelPath: "a.txt", Status: statusLocalOnly, LocalSize: 100}}, nil
	}
	m := newFakeHomeModel(t, f)
	m = enterFakeRoot(t, m)
	m, _ = press(t, m, "space")
	m, _ = press(t, m, "p")
	m, _ = press(t, m, "enter")
	if m.mode != modeProgress || m.opCmd == nil {
		t.Fatalf("mode=%v opCmd nil=%v, want progress with op Cmd", m.mode, m.opCmd == nil)
	}
	msgs := make([]interface{}, 2)
	var wg sync.WaitGroup
	for i := range msgs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			msgs[i] = m.opCmd()
		}(i)
	}
	wg.Wait()
	first := m.opCmd() // one more sequential call, still cached
	for i, raw := range append(msgs, first) {
		done, ok := raw.(opDoneMsg)
		if !ok {
			t.Fatalf("call %d returned %T, want opDoneMsg", i, raw)
		}
		if done.err != nil || done.result.Uploaded != 1 {
			t.Fatalf("call %d done = %+v err=%v, want uploaded 1", i, done.result, done.err)
		}
	}
	f.mu.Lock()
	calls := f.pushCalls
	f.mu.Unlock()
	if calls != 1 {
		t.Fatalf("backend Push calls = %d, want 1 (op Cmd must run once)", calls)
	}
}

func TestOpCmdPullDoubleExecuteSafe(t *testing.T) {
	f := newFakeBackend()
	f.planFn = func(call, rootIndex int) ([]EntryDTO, error) {
		return []EntryDTO{{RelPath: "b.txt", Status: statusRemoteOnly, RemoteSize: 100}}, nil
	}
	m := newFakeHomeModel(t, f)
	m = enterFakeRoot(t, m)
	m, _ = press(t, m, "space")
	m, _ = press(t, m, "P")
	m, _ = press(t, m, "enter")
	if m.mode != modeProgress || m.opCmd == nil {
		t.Fatalf("mode=%v opCmd nil=%v, want progress with op Cmd", m.mode, m.opCmd == nil)
	}
	first := m.opCmd()
	second := m.opCmd()
	for i, raw := range []interface{}{first, second} {
		done, ok := raw.(opDoneMsg)
		if !ok {
			t.Fatalf("call %d returned %T, want opDoneMsg", i, raw)
		}
		if done.err != nil || done.result.Downloaded != 1 {
			t.Fatalf("call %d done = %+v err=%v, want downloaded 1", i, done.result, done.err)
		}
	}
	f.mu.Lock()
	calls := f.pullCalls
	f.mu.Unlock()
	if calls != 1 {
		t.Fatalf("backend Pull calls = %d, want 1 (op Cmd must run once)", calls)
	}
}

func TestRootNilElementAndBackendGapNoPanic(t *testing.T) {
	f := newFakeBackend()
	f.home.Entries = []HomeEntry{
		{Title: "Only", DisplayPath: "~/only", RootIndex: 2},
	}
	seenBackendIdx := -1
	f.planFn = func(call, rootIndex int) ([]EntryDTO, error) {
		seenBackendIdx = rootIndex
		return []EntryDTO{{RelPath: "a.txt", Status: statusLocalOnly, LocalSize: 100}}, nil
	}
	m := newFakeHomeModel(t, f)
	if len(m.roots) != 1 {
		t.Fatalf("roots = %d, want 1 nil-free root after squeezing the gap", len(m.roots))
	}
	if m.roots[0] == nil || m.roots[0].backendIdx != 2 {
		t.Fatalf("roots[0] = %+v, want backendIdx 2", m.roots[0])
	}
	if m.entries[0].RootIndex != 0 {
		t.Fatalf("entry RootIndex = %d, want remapped shell index 0", m.entries[0].RootIndex)
	}
	m = enterFakeRoot(t, m)
	if m.mode != modeList {
		t.Fatalf("mode = %v, want list", m.mode)
	}
	if seenBackendIdx != 2 {
		t.Fatalf("backend Plan received rootIndex %d, want original backend index 2", seenBackendIdx)
	}
	if view := viewOf(m); !strings.Contains(view, "a.txt") {
		t.Fatalf("list view missing a.txt:\n%s", view)
	}
	// A stray nil element in the slice must not panic rendering: root()
	// falls back to the first non-nil root.
	m.roots = []*listRoot{nil, m.roots[0]}
	m.rootIdx = 0
	_ = m.headerLine()
	_ = viewOf(m)
	// All-nil roots must not panic either.
	m2 := New(f)
	m2.mode = modeList
	m2.roots = []*listRoot{nil, nil}
	_ = viewOf(m2)
}

func TestEntryStatusOutOfRangeClamped(t *testing.T) {
	f := newFakeBackend()
	f.planFn = func(call, rootIndex int) ([]EntryDTO, error) {
		return []EntryDTO{
			{RelPath: "hi.txt", Status: status(99), LocalSize: 10, RemoteSize: 10},
			{RelPath: "lo.txt", Status: status(-2), LocalSize: 10, RemoteSize: 10},
		}, nil
	}
	m := newFakeHomeModel(t, f)
	m = enterFakeRoot(t, m)
	plain := stripANSIForTest(viewOf(m))
	if !strings.Contains(plain, "= synced 2") {
		t.Fatalf("summary should clamp out-of-range statuses to synced:\n%s", plain)
	}
	for _, file := range allFilesOf(m.root().tops) {
		if file.status != statusSynced {
			t.Fatalf("%s status = %d, want clamped synced", file.path, int(file.status))
		}
	}
}

func TestPasteAndTypingCappedAt64KiB(t *testing.T) {
	f := newFakeBackend()
	f.setupData = setupDataForTest("", "prefill-bucket", testAccountHex, true)
	m := openSetupForTest(t, newFakeHomeModel(t, f))
	m = pasteTextForTest(t, m, strings.Repeat("a", 70000))
	if got := utf8.RuneCountInString(m.setupFields[0].value); got != maxInputRunes {
		t.Fatalf("setup field runes after huge paste = %d, want %d", got, maxInputRunes)
	}
	m, _ = press(t, m, "b")
	if got := utf8.RuneCountInString(m.setupFields[0].value); got != maxInputRunes {
		t.Fatalf("setup field runes after typing at cap = %d, want %d (extra input dropped)", got, maxInputRunes)
	}

	list := newListModel(t)
	list, _ = press(t, list, "/")
	list = pasteTextForTest(t, list, strings.Repeat("s", 70000))
	if got := utf8.RuneCountInString(list.root().state.search); got != maxInputRunes {
		t.Fatalf("search runes after huge paste = %d, want %d", got, maxInputRunes)
	}
	list, _ = press(t, list, "x")
	if got := utf8.RuneCountInString(list.root().state.search); got != maxInputRunes {
		t.Fatalf("search runes after typing at cap = %d, want %d", got, maxInputRunes)
	}
}

func TestMaskedSecretBulletsFixedLength(t *testing.T) {
	f := newFakeBackend()
	f.setupData = validSetupDataForTest()
	m := openSetupForTest(t, newFakeHomeModel(t, f))
	for _, secret := range []string{"abc", strings.Repeat("z", 40)} {
		m.setupFields[1].value = secret
		view := viewOf(m)
		if got := strings.Count(view, "•"); got != 12 {
			t.Fatalf("secret of %d runes showed %d bullets, want fixed 12:\n%s", utf8.RuneCountInString(secret), got, view)
		}
	}
	m.setupFields[1].value = ""
	if got := strings.Count(viewOf(m), "•"); got != 0 {
		t.Fatalf("empty secret showed %d bullets, want 0", got)
	}
}

func TestConfigWarningShownOnHome(t *testing.T) {
	f := newFakeBackend()
	f.home.ConfigWarning = "config.yaml: broken (using defaults)"
	m := newFakeHomeModel(t, f)
	plain := stripANSIForTest(viewOf(m))
	if !strings.Contains(plain, "\u25b2 config.yaml: broken (using defaults)") {
		t.Fatalf("home view missing config warning line:\n%s", plain)
	}
}

func TestMissingObjMarkerInListAndDiff(t *testing.T) {
	f := newFakeBackend()
	f.planFn = func(call, rootIndex int) ([]EntryDTO, error) {
		return []EntryDTO{{RelPath: "gone.txt", Status: statusSynced, LocalSize: 10, RemoteSize: 10, RemoteMissing: true}}, nil
	}
	m := newFakeHomeModel(t, f)
	m = enterFakeRoot(t, m)
	m, _ = press(t, m, "f") // hide-synced -> all, so the synced row shows
	plain := stripANSIForTest(viewOf(m))
	if !strings.Contains(plain, "gone.txt") || !strings.Contains(plain, "MISSING-OBJ") {
		t.Fatalf("list view missing MISSING-OBJ marker:\n%s", plain)
	}
	m, _ = press(t, m, "d")
	plain = stripANSIForTest(viewOf(m))
	if !strings.Contains(plain, "MISSING-OBJ") {
		t.Fatalf("diff pane missing MISSING-OBJ marker:\n%s", plain)
	}
}

func TestShareClickOutsideLinkLineNoCopy(t *testing.T) {
	f := newFakeBackend()
	m := driveToShareResultForTest(t, f)
	_, row, colStart, colEnd := m.shareResultLines()
	if colStart != 0 || colEnd <= 0 {
		t.Fatalf("Link hit range = [%d,%d), want whole line starting at 0", colStart, colEnd)
	}
	for _, x := range []int{-1, colEnd, colEnd + 30} {
		m2, cmd := clickForTest(t, m, tea.MouseClickMsg{X: x, Y: row, Button: tea.MouseLeft})
		if cmd != nil || m2.shareCopied || m2.shareCopying {
			t.Errorf("click at X=%d outside [0,%d): copying=%v copied=%v cmd=%v, want no copy", x, colEnd, m2.shareCopying, m2.shareCopied, cmd != nil)
		}
	}
	for _, x := range []int{0, colEnd - 1} {
		m3, cmd := clickForTest(t, m, tea.MouseClickMsg{X: x, Y: row, Button: tea.MouseLeft})
		if cmd == nil || !m3.shareCopying {
			t.Fatalf("click inside Link line at X=%d did not start copy", x)
		}
		m4, fallback := completeCopyForTest(t, m3, cmd)
		if !m4.shareCopied || fallback != nil {
			t.Fatalf("click at X=%d completed copied=%v fallback=%v, want native success", x, m4.shareCopied, fallback != nil)
		}
	}
}

func TestStartShareCmdClampsExpiryIndex(t *testing.T) {
	f := newFakeBackend()
	m := dropForTest(t, newFakeHomeModel(t, f), "/tmp/hello.txt")
	m.shareExpiryIdx = 99
	_ = m.startShareCmd()
	if m.shareExpiryIdx != shareDefaultExpiryIdx {
		t.Fatalf("shareExpiryIdx after clamp = %d, want default %d", m.shareExpiryIdx, shareDefaultExpiryIdx)
	}
	raw := m.shareOpCmd()
	done, ok := raw.(shareDoneMsg)
	if !ok || done.err != nil {
		t.Fatalf("share op = %T %+v err=%v, want success", raw, done, done.err)
	}
	if _, expiry := f.lastShare(); expiry != shareExpiryLadder[shareDefaultExpiryIdx].dur {
		t.Fatalf("backend expiry = %v, want default %v", expiry, shareExpiryLadder[shareDefaultExpiryIdx].dur)
	}
	m.shareExpiryIdx = -5
	_ = m.startShareCmd()
	if m.shareExpiryIdx != shareDefaultExpiryIdx {
		t.Fatalf("negative shareExpiryIdx after clamp = %d, want default %d", m.shareExpiryIdx, shareDefaultExpiryIdx)
	}
}
