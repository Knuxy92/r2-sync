package tuishell

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

func dropForTest(t *testing.T, m Model, content string) Model {
	t.Helper()
	model, cmd := pasteForTest(t, m, content)
	if cmd != nil {
		t.Fatalf("drop returned a Cmd, want nil")
	}
	return model
}

// runShareOp executes the stored share op Cmd (like the push/pull tests
// drive opCmd/readerCmd), feeding progress events through Update, then
// feeds the done message.
func runShareOp(t *testing.T, m Model) Model {
	t.Helper()
	if m.shareOpCmd == nil {
		t.Fatal("shareOpCmd is nil, want stored share Cmd after enter")
	}
	raw := m.shareOpCmd()
	for m.shareReaderCmd != nil {
		pm := m.shareReaderCmd()
		if pm == nil {
			break
		}
		updated, _ := m.Update(pm)
		model, ok := updated.(Model)
		if !ok {
			t.Fatalf("Update(share progress) returned %T, want Model", updated)
		}
		m = model
	}
	updated, _ := m.Update(raw)
	model, ok := updated.(Model)
	if !ok {
		t.Fatalf("Update(share done) returned %T, want Model", updated)
	}
	return model
}

func TestParseDroppedPathsTable(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"'/a/b'\n\"c d\"\r\n  /e/f  \n\n", []string{"/a/b", "c d", "/e/f"}},
		{"", nil},
		{"\r\n\x00\x07", nil},
		{"''", nil},
		{"'unclosed", []string{"'unclosed"}},
		{"/one.txt", []string{"/one.txt"}},
	}
	for _, c := range cases {
		got := parseDroppedPaths(c.in)
		if len(got) != len(c.want) {
			t.Errorf("parseDroppedPaths(%q) = %v, want %v", c.in, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("parseDroppedPaths(%q)[%d] = %q, want %q", c.in, i, got[i], c.want[i])
			}
		}
	}
}

func TestShareDropInHomeOpensConfirmDefault1d(t *testing.T) {
	f := newFakeBackend()
	m := newFakeHomeModel(t, f)
	m = dropForTest(t, m, "/tmp/hello.txt")
	if m.mode != modeShareConfirm {
		t.Fatalf("mode after drop in home = %v, want shareConfirm", m.mode)
	}
	if m.sharePath != "/tmp/hello.txt" {
		t.Fatalf("sharePath = %q, want /tmp/hello.txt", m.sharePath)
	}
	if m.shareReturnMode != modeHome {
		t.Fatalf("shareReturnMode = %v, want home", m.shareReturnMode)
	}
	if m.shareExpiryIdx != 3 || shareExpiryLadder[m.shareExpiryIdx].label != "1d" {
		t.Fatalf("shareExpiryIdx = %d, want default 1d", m.shareExpiryIdx)
	}
	plain := stripANSIForTest(viewOf(m))
	for _, want := range []string{"Share file", "/tmp/hello.txt", ">1d", "Files excluded by your share policy will be skipped and listed afterwards.", "enter share", "esc cancel"} {
		if !strings.Contains(plain, want) {
			t.Errorf("confirm view missing %q:\n%s", want, plain)
		}
	}
	if got := f.shareCount(); got != 0 {
		t.Fatalf("Share calls after drop = %d, want 0 (confirm only)", got)
	}
}

func TestShareDropInListOpensConfirm(t *testing.T) {
	f := newFakeBackend()
	m := enterFakeRoot(t, newFakeHomeModel(t, f))
	if m.mode != modeList {
		t.Fatalf("mode = %v, want list", m.mode)
	}
	m = dropForTest(t, m, "/tmp/from-list.txt")
	if m.mode != modeShareConfirm {
		t.Fatalf("mode after drop in list = %v, want shareConfirm", m.mode)
	}
	if m.shareReturnMode != modeList {
		t.Fatalf("shareReturnMode = %v, want list", m.shareReturnMode)
	}
}

func TestShareDropWhileSearchingStaysQuery(t *testing.T) {
	f := newFakeBackend()
	m := enterFakeRoot(t, newFakeHomeModel(t, f))
	m, _ = press(t, m, "/")
	m = dropForTest(t, m, "hall")
	if m.mode != modeList || !m.searching {
		t.Fatalf("after searching paste mode=%v searching=%v, want list searching", m.mode, m.searching)
	}
	if got := m.root().state.search; got != "hall" {
		t.Fatalf("search = %q, want hall (paste goes to query, no share)", got)
	}
}

func TestShareDropInSetupStaysField(t *testing.T) {
	f := newFakeBackend()
	f.setupData = setupDataForTest("", "prefill-bucket", testAccountHex, true)
	m := openSetupForTest(t, newFakeHomeModel(t, f))
	m = dropForTest(t, m, "/tmp/not-a-share.txt")
	if m.mode != modeSetup {
		t.Fatalf("mode after setup paste = %v, want setup", m.mode)
	}
	if got := m.setupFields[0].value; got != "/tmp/not-a-share.txt" {
		t.Fatalf("focused field = %q, want pasted path text", got)
	}
	if got := f.shareCount(); got != 0 {
		t.Fatalf("Share calls = %d, want 0", got)
	}
}

func TestShareDropMultiplePathsUsesFirstAndNotesExtra(t *testing.T) {
	f := newFakeBackend()
	m := newFakeHomeModel(t, f)
	m = dropForTest(t, m, "  '/tmp/my file.txt'\r\n\"second.txt\"\r\nthird.txt\r\n")
	if m.mode != modeShareConfirm {
		t.Fatalf("mode = %v, want shareConfirm", m.mode)
	}
	if m.sharePath != "/tmp/my file.txt" {
		t.Fatalf("sharePath = %q, want first path with quotes stripped", m.sharePath)
	}
	if m.shareExtraCount != 2 {
		t.Fatalf("shareExtraCount = %d, want 2", m.shareExtraCount)
	}
	plain := stripANSIForTest(viewOf(m))
	if !strings.Contains(plain, "+2 more") {
		t.Fatalf("confirm view missing extra-path note:\n%s", plain)
	}
}

func TestShareDropControlOnlyInHomeIgnored(t *testing.T) {
	f := newFakeBackend()
	m := newFakeHomeModel(t, f)
	m = dropForTest(t, m, "\x00\x07\x1b[31m\r\n")
	if m.mode != modeHome {
		t.Fatalf("mode after control-only paste = %v, want home", m.mode)
	}
}

func TestShareExpiryPickerKeys(t *testing.T) {
	f := newFakeBackend()
	m := dropForTest(t, newFakeHomeModel(t, f), "/tmp/hello.txt")
	steps := []struct {
		key  string
		want int
	}{
		{"tab", 4},
		{"down", 5},
		{"right", 0}, // wrap past the end
		{"up", 5},    // wrap past the start
		{"left", 4},
		{"shift+tab", 3},
		{"1", 0},
		{"6", 5},
	}
	for _, s := range steps {
		m, _ = press(t, m, s.key)
		if m.shareExpiryIdx != s.want {
			t.Fatalf("after %q shareExpiryIdx = %d (%s), want %d", s.key, m.shareExpiryIdx, shareExpiryLadder[m.shareExpiryIdx].label, s.want)
		}
		if m.mode != modeShareConfirm {
			t.Fatalf("after %q mode = %v, want shareConfirm", s.key, m.mode)
		}
	}
	plain := stripANSIForTest(viewOf(m))
	if !strings.Contains(plain, ">7d") {
		t.Fatalf("confirm view missing selected marker >7d:\n%s", plain)
	}
}

func TestShareConfirmEscReturnsWithoutCall(t *testing.T) {
	f := newFakeBackend()
	m := enterFakeRoot(t, newFakeHomeModel(t, f))
	m = dropForTest(t, m, "/tmp/hello.txt")
	m, _ = press(t, m, "esc")
	if m.mode != modeList {
		t.Fatalf("mode after confirm esc = %v, want list (return mode)", m.mode)
	}
	if got := f.shareCount(); got != 0 {
		t.Fatalf("Share calls after esc = %d, want 0", got)
	}
}

func TestShareEnterProgressThenResult(t *testing.T) {
	f := newFakeBackend()
	expires := time.Now().Add(5 * time.Hour).UTC().Truncate(time.Second)
	var skipped []string
	for i := 0; i < 10; i++ {
		skipped = append(skipped, fmt.Sprintf("skip-%d/.env", i))
	}
	f.shareResult = ShareResultDTO{
		URL:       "https://example.invalid/share/abc",
		Key:       "Share/abc/hello.txt",
		ExpiresAt: expires,
		Files:     3,
		Bytes:     2048,
		Skipped:   skipped,
	}
	f.shareProgress = []ShareProgressDTO{
		{RelPath: "a.txt", Done: 1, Total: 2},
		{RelPath: "b.txt", Done: 2, Total: 2},
	}
	m := dropForTest(t, newFakeHomeModel(t, f), "/tmp/hello.txt")
	m, _ = press(t, m, "3") // jump to 5h
	if got := shareExpiryLadder[m.shareExpiryIdx].label; got != "5h" {
		t.Fatalf("selected expiry = %q, want 5h", got)
	}
	m, _ = press(t, m, "enter")
	if m.mode != modeShareProgress {
		t.Fatalf("mode after enter = %v, want shareProgress", m.mode)
	}
	if !m.shareBusy {
		t.Fatal("shareBusy = false after enter, want true")
	}
	if got := f.shareCount(); got != 0 {
		t.Fatalf("Share calls before op Cmd runs = %d, want 0", got)
	}
	raw := m.shareOpCmd()
	if path, dur := f.lastShare(); path != "/tmp/hello.txt" || dur != 5*time.Hour {
		t.Fatalf("backend got (%q, %s), want (/tmp/hello.txt, 5h)", path, dur)
	}
	// One progress event updates the progress screen in place.
	pm := m.shareReaderCmd()
	if pm == nil {
		t.Fatal("share reader Cmd produced no progress message")
	}
	updated, _ := m.Update(pm)
	m = updated.(Model)
	plain := stripANSIForTest(viewOf(m))
	for _, want := range []string{"Sharing hello.txt", "1/2", "a.txt"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("progress view missing %q:\n%s", want, plain)
		}
	}
	// Drain the remaining progress (the op Cmd already ran above, so
	// it must not execute again), then feed the done message.
	for m.shareReaderCmd != nil {
		pm := m.shareReaderCmd()
		if pm == nil {
			break
		}
		updated, _ := m.Update(pm)
		m = updated.(Model)
	}
	updated, _ = m.Update(raw)
	m = updated.(Model)
	if m.mode != modeShareResult {
		t.Fatalf("mode after share done = %v, want shareResult", m.mode)
	}
	if m.shareBusy {
		t.Fatal("shareBusy = true after done, want false")
	}
	plain = stripANSIForTest(viewOf(m))
	for _, want := range []string{
		"Link ready",
		"Link: hello.txt",
		"(Ctrl+Click to open)",
		"Expires: " + expires.Format(time.RFC3339) + " (5h)",
		"Share/abc/hello.txt",
		"Files: 3",
		"Size: 2.0 KB",
		"Skipped",
		"skip-0/.env",
		"skip-7/.env",
		"… and 2 more",
		"Anyone with this link can download this file until it expires.",
		"c copy link  d revoke link  esc back",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("result view missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "skip-8/.env") || strings.Contains(plain, "skip-9/.env") {
		t.Errorf("result view lists beyond the first 8 skipped:\n%s", plain)
	}
	rawView := viewOf(m)
	if !strings.Contains(rawView, "\x1b]8;;https://example.invalid/share/abc") {
		t.Errorf("result view missing OSC8 hyperlink opener with full URL:\n%q", rawView)
	}
	if strings.Contains(plain, "https://example.invalid/share/abc") {
		t.Errorf("result view prints full URL as visible text:\n%s", plain)
	}
}

func TestShareOpCmdDoubleExecuteIsSafe(t *testing.T) {
	f := newFakeBackend()
	f.shareProgress = []ShareProgressDTO{{RelPath: "a.txt", Done: 1, Total: 1}}
	m := dropForTest(t, newFakeHomeModel(t, f), "/tmp/hello.txt")
	m, _ = press(t, m, "enter")
	if m.shareOpCmd == nil {
		t.Fatal("shareOpCmd is nil after enter")
	}
	// Reissuing the op Cmd (even concurrently) must run the backend
	// once, close the progress channel once, and return the same done
	// message every time instead of panicking on a second close.
	msgs := make([]interface{}, 2)
	var wg sync.WaitGroup
	for i := range msgs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			msgs[i] = m.shareOpCmd()
		}(i)
	}
	wg.Wait()
	first := m.shareOpCmd() // one more sequential call, still cached
	for i, raw := range append(msgs, first) {
		done, ok := raw.(shareDoneMsg)
		if !ok {
			t.Fatalf("call %d returned %T, want shareDoneMsg", i, raw)
		}
		if done.err != nil || done.result.URL == "" {
			t.Fatalf("call %d done = %+v, want successful result", i, done)
		}
	}
	if got := f.shareCount(); got != 1 {
		t.Fatalf("backend Share calls = %d, want 1", got)
	}
	updated, _ := m.Update(msgs[0])
	m = updated.(Model)
	if m.mode != modeShareResult {
		t.Fatalf("mode after done = %v, want shareResult", m.mode)
	}
}
func TestShareResultRevokeFlow(t *testing.T) {
	f := newFakeBackend()
	m := dropForTest(t, newFakeHomeModel(t, f), "/tmp/hello.txt")
	m, _ = press(t, m, "enter")
	m = runShareOp(t, m)
	if m.mode != modeShareResult {
		t.Fatalf("mode = %v, want shareResult", m.mode)
	}
	key := m.shareResult.Key
	m, cmd := press(t, m, "d")
	if cmd == nil {
		t.Fatal("d on result returned nil Cmd, want revoke Cmd")
	}
	msg := cmd()
	updated, _ := m.Update(msg)
	m = updated.(Model)
	if got := f.lastDelete(); got != key {
		t.Fatalf("DeleteShare key = %q, want result key %q", got, key)
	}
	if !m.shareRevoked {
		t.Fatal("shareRevoked = false after delete, want true")
	}
	plain := stripANSIForTest(viewOf(m))
	for _, want := range []string{"(revoked)", "Link revoked — the uploaded object was deleted."} {
		if !strings.Contains(plain, want) {
			t.Errorf("revoked view missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, m.shareResult.URL) {
		t.Errorf("revoked view must not print the full URL as visible text:\n%s", plain)
	}
	if !strings.Contains(plain, "Link: hello.txt (revoked)") {
		t.Errorf("revoked view missing basename link line:\n%s", plain)
	}
	// Second d must not call again.
	m, cmd = press(t, m, "d")
	if cmd != nil {
		t.Fatal("second d returned a Cmd, want nil")
	}
	if got := f.deleteCount(); got != 1 {
		t.Fatalf("DeleteShare calls after second d = %d, want 1", got)
	}
	// c must not copy once revoked.
	m, cmd = press(t, m, "c")
	if cmd != nil {
		t.Fatal("c after revoke returned a Cmd, want nil")
	}
	if strings.Contains(stripANSIForTest(viewOf(m)), "Link copied") {
		t.Fatal("revoked result shows Link copied after c")
	}
	m, _ = press(t, m, "esc")
	if m.mode != modeHome {
		t.Fatalf("mode after result esc = %v, want home (return mode)", m.mode)
	}
}

func TestShareResultDeleteErrorStays(t *testing.T) {
	f := newFakeBackend()
	f.deleteErr = errors.New("delete boom")
	m := dropForTest(t, newFakeHomeModel(t, f), "/tmp/hello.txt")
	m, _ = press(t, m, "enter")
	m = runShareOp(t, m)
	m, cmd := press(t, m, "d")
	if cmd == nil {
		t.Fatal("d returned nil Cmd, want revoke Cmd")
	}
	updated, _ := m.Update(cmd())
	m = updated.(Model)
	if m.shareRevoked {
		t.Fatal("shareRevoked = true after delete error, want false")
	}
	if m.mode != modeShareResult {
		t.Fatalf("mode after delete error = %v, want shareResult", m.mode)
	}
	plain := stripANSIForTest(viewOf(m))
	if !strings.Contains(plain, "delete boom") {
		t.Fatalf("result view missing delete error:\n%s", plain)
	}
}

func TestShareErrorShowsRedNoURL(t *testing.T) {
	f := newFakeBackend()
	f.shareErr = errors.New("boom share failed")
	m := dropForTest(t, newFakeHomeModel(t, f), "/tmp/hello.txt")
	m, _ = press(t, m, "enter")
	m = runShareOp(t, m)
	if m.mode != modeShareResult {
		t.Fatalf("mode after share error = %v, want shareResult (error)", m.mode)
	}
	plain := stripANSIForTest(viewOf(m))
	for _, want := range []string{"Share failed", "boom share failed"} {
		if !strings.Contains(plain, want) {
			t.Errorf("error view missing %q:\n%s", want, plain)
		}
	}
	for _, notWant := range []string{"Link ready", "https://example.invalid/share/test"} {
		if strings.Contains(plain, notWant) {
			t.Errorf("error view must not contain %q:\n%s", notWant, plain)
		}
	}
	m, _ = press(t, m, "esc")
	if m.mode != modeHome {
		t.Fatalf("mode after error esc = %v, want home", m.mode)
	}
}

func TestShareBusyEscCancelsToConfirm(t *testing.T) {
	f := newFakeBackend()
	f.shareBlock = true
	m := dropForTest(t, newFakeHomeModel(t, f), "/tmp/hello.txt")
	m, _ = press(t, m, "enter")
	if m.mode != modeShareProgress {
		t.Fatalf("mode = %v, want shareProgress", m.mode)
	}
	doneCh := make(chan interface{}, 1)
	go func() { doneCh <- m.shareOpCmd() }()
	select {
	case <-f.shareStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("backend Share did not start")
	}
	m, _ = press(t, m, "esc")
	if m.mode != modeShareProgress {
		t.Fatalf("mode after esc = %v, want still progress until done", m.mode)
	}
	var raw interface{}
	select {
	case raw = <-doneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("share op Cmd did not return after cancel")
	}
	done, ok := raw.(shareDoneMsg)
	if !ok {
		t.Fatalf("op Cmd returned %T, want shareDoneMsg", raw)
	}
	if !done.cancelled {
		t.Fatalf("shareDone cancelled = false, want true (err=%v)", done.err)
	}
	updated, _ := m.Update(done)
	m = updated.(Model)
	if m.mode != modeShareConfirm {
		t.Fatalf("mode after cancelled done = %v, want shareConfirm", m.mode)
	}
	if m.shareBusy {
		t.Fatal("shareBusy = true after cancel, want false")
	}
	if !strings.Contains(m.shareErr, "cancelled") {
		t.Fatalf("shareErr = %q, want cancelled notice", m.shareErr)
	}
	if !f.sawShareCancel() {
		t.Fatal("fake backend did not observe ctx cancellation")
	}
}

func TestMockBackendShareDTO(t *testing.T) {
	var events []ShareProgressDTO
	before := time.Now()
	res, err := MockBackend{}.Share(context.Background(), "/tmp/mockfile.txt", 3*time.Hour, func(d ShareProgressDTO) {
		events = append(events, d)
	})
	after := time.Now()
	if err != nil {
		t.Fatalf("MockBackend.Share: %v", err)
	}
	if res.URL != "https://example.invalid/share/mock" {
		t.Errorf("URL = %q, want mock URL", res.URL)
	}
	if res.Key != "Share/mock/mockfile.txt" {
		t.Errorf("Key = %q, want Share/mock/mockfile.txt", res.Key)
	}
	if res.ExpiresAt.Before(before.Add(3*time.Hour)) || res.ExpiresAt.After(after.Add(3*time.Hour)) {
		t.Errorf("ExpiresAt = %v, want now+3h", res.ExpiresAt)
	}
	if len(events) != 1 || events[0].Done != 1 || events[0].Total != 1 {
		t.Errorf("progress events = %+v, want one 1/1 event", events)
	}
	if err := (MockBackend{}).DeleteShare(context.Background(), res.Key); err != nil {
		t.Errorf("MockBackend.DeleteShare: %v", err)
	}
}

func driveToShareResultForTest(t *testing.T, f *fakeBackend) Model {
	t.Helper()
	m := dropForTest(t, newFakeHomeModel(t, f), "/tmp/hello.txt")
	m.writeClipboard = func(string) (string, error) { return "test-clipboard", nil }
	m, _ = press(t, m, "enter")
	m = runShareOp(t, m)
	if m.mode != modeShareResult {
		t.Fatalf("mode = %v, want shareResult", m.mode)
	}
	return m
}

func completeCopyForTest(t *testing.T, m Model, cmd tea.Cmd) (Model, tea.Cmd) {
	t.Helper()
	if cmd == nil {
		t.Fatal("copy returned nil Cmd, want clipboard Cmd")
	}
	msg := cmd()
	if _, ok := msg.(shareCopyDoneMsg); !ok {
		t.Fatalf("copy Cmd returned %T, want shareCopyDoneMsg", msg)
	}
	updated, next := m.Update(msg)
	mm, ok := updated.(Model)
	if !ok {
		t.Fatalf("Update(%T) returned %T, want Model", msg, updated)
	}
	return mm, next
}

func TestShareResultLinkHyperlinkAndCopyKey(t *testing.T) {
	f := newFakeBackend()
	m := driveToShareResultForTest(t, f)
	url := m.shareResult.URL
	if url == "" {
		t.Fatal("result URL empty, want fake share URL")
	}
	raw := viewOf(m)
	if !strings.Contains(raw, "\x1b]8;;"+url+"\x07") {
		t.Fatalf("result view missing OSC8 hyperlink opener for full URL:\n%q", raw)
	}
	if !strings.Contains(raw, "\x1b]8;;\x07") {
		t.Fatalf("result view missing OSC8 hyperlink reset:\n%q", raw)
	}
	plain := stripANSIForTest(raw)
	for _, want := range []string{"Link: hello.txt", "(Ctrl+Click to open)", "c copy link  d revoke link  esc back"} {
		if !strings.Contains(plain, want) {
			t.Errorf("result view missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, url) {
		t.Errorf("result view prints full URL as visible text:\n%s", plain)
	}
	if strings.Contains(plain, "Link copied") {
		t.Errorf("result view shows Link copied before c:\n%s", plain)
	}
	// c copies the full URL through the native clipboard writer first.
	var wrote string
	m.writeClipboard = func(text string) (string, error) {
		wrote = text
		return "test-clipboard", nil
	}
	m, cmd := press(t, m, "c")
	m, fallback := completeCopyForTest(t, m, cmd)
	if fallback != nil {
		t.Fatal("native copy success returned fallback Cmd, want nil")
	}
	if wrote != url {
		t.Fatalf("clipboard writer got %q, want full URL", wrote)
	}
	plain = stripANSIForTest(viewOf(m))
	if !strings.Contains(plain, "Link copied") || !strings.Contains(plain, "✓ Copied — paste it anywhere") {
		t.Fatalf("result view missing native copy feedback after c:\n%s", plain)
	}
	if strings.Contains(plain, url) {
		t.Fatalf("full URL leaked into visible view after c:\n%s", plain)
	}
	// c again works.
	m, cmd = press(t, m, "c")
	m, fallback = completeCopyForTest(t, m, cmd)
	if fallback != nil || wrote != url {
		t.Fatalf("second c: wrote=%q fallback=%v, want native success", wrote, fallback != nil)
	}
}

func TestShareResultCopyFallbackToOSC52(t *testing.T) {
	f := newFakeBackend()
	m := driveToShareResultForTest(t, f)
	url := m.shareResult.URL
	m.writeClipboard = func(string) (string, error) {
		return "", errors.New("no clipboard tool found (install wl-clipboard or xclip)")
	}
	m, cmd := press(t, m, "c")
	// A second copy request while one is in flight is ignored.
	if _, again := press(t, m, "c"); again != nil {
		t.Fatal("c while copy in flight returned Cmd, want nil")
	}
	if !m.shareCopying || m.shareCopied {
		t.Fatalf("during native copy copying=%v copied=%v, want true/false", m.shareCopying, m.shareCopied)
	}
	m, fallback := completeCopyForTest(t, m, cmd)
	if fallback == nil {
		t.Fatal("native failure did not return OSC52 fallback Cmd")
	}
	if !m.shareCopied || !m.shareCopyFallback {
		t.Fatalf("after fallback copied=%v fallback=%v, want true/true", m.shareCopied, m.shareCopyFallback)
	}
	plain := stripANSIForTest(viewOf(m))
	for _, want := range []string{"✓ Copy sent to terminal", "Terminal clipboard fallback (OSC 52)", "no clipboard tool found"} {
		if !strings.Contains(plain, want) {
			t.Errorf("fallback view missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "✓ Copied — paste it anywhere") {
		t.Errorf("fallback view promises paste success:\n%s", plain)
	}
	if strings.Contains(plain, url) {
		t.Errorf("fallback view leaked full URL:\n%s", plain)
	}
	introspect := fallback()
	if got := fmt.Sprint(introspect); !strings.Contains(got, url) {
		t.Fatalf("OSC52 fallback Msg = %q, want it to carry full URL", got)
	}
}

func TestShareCopyKeyInOtherModesDoesNothing(t *testing.T) {
	f := newFakeBackend()
	home := newFakeHomeModel(t, f)
	if _, cmd := press(t, home, "c"); cmd != nil {
		t.Fatal("c in home returned a Cmd, want nil")
	}
	m := dropForTest(t, newFakeHomeModel(t, f), "/tmp/hello.txt")
	if m.mode != modeShareConfirm {
		t.Fatalf("mode after drop = %v, want shareConfirm", m.mode)
	}
	m2, cmd := press(t, m, "c")
	if cmd != nil {
		t.Fatal("c in shareConfirm returned a Cmd, want nil")
	}
	if m2.mode != modeShareConfirm || m2.shareCopied {
		t.Fatalf("c in shareConfirm changed model: mode=%v copied=%v", m2.mode, m2.shareCopied)
	}
}

func TestShareResultNarrowWidthNoOverflow(t *testing.T) {
	for _, width := range []int{24, 10} {
		f := newFakeBackend()
		m := driveToShareResultForTest(t, f)
		updated, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: 40})
		m = updated.(Model)
		limit := m.effectiveWidth()
		view := viewOf(m)
		for _, line := range strings.Split(view, "\n") {
			if got := lipgloss.Width(stripANSIForTest(line)); got > limit {
				t.Fatalf("width %d: line visible width %d > %d: %q\nfull view:\n%s", width, got, limit, stripANSIForTest(line), view)
			}
		}
		plain := stripANSIForTest(view)
		if !strings.Contains(plain, "Link:") || !strings.Contains(plain, "hello") {
			t.Fatalf("width %d: narrow result missing truncated link line:\n%s", width, plain)
		}
	}
}
