package tuishell

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// linkRowForTest finds the Link line index in the rendered view, the same
// zero-based row a real MouseClickMsg.Y would carry.
func linkRowForTest(t *testing.T, m Model) int {
	t.Helper()
	for i, line := range strings.Split(stripANSIForTest(viewOf(m)), "\n") {
		if strings.HasPrefix(line, "Link: ") {
			return i
		}
	}
	t.Fatalf("no Link line in view:\n%s", stripANSIForTest(viewOf(m)))
	return -1
}

func clickForTest(t *testing.T, m Model, msg tea.Msg) (Model, tea.Cmd) {
	t.Helper()
	updated, cmd := m.Update(msg)
	model, ok := updated.(Model)
	if !ok {
		t.Fatalf("Update(%T) returned %T, want Model", msg, updated)
	}
	return model, cmd
}

func TestShareResultMouseModeOnlyOnResult(t *testing.T) {
	f := newFakeBackend()
	home := newFakeHomeModel(t, f)
	if got := home.View().MouseMode; got != tea.MouseModeNone {
		t.Errorf("home MouseMode = %v, want %v", got, tea.MouseModeNone)
	}
	confirm := dropForTest(t, home, "/tmp/hello.txt")
	if confirm.mode != modeShareConfirm {
		t.Fatalf("mode after drop = %v, want shareConfirm", confirm.mode)
	}
	if got := confirm.View().MouseMode; got != tea.MouseModeNone {
		t.Errorf("shareConfirm MouseMode = %v, want %v", got, tea.MouseModeNone)
	}
	m := driveToShareResultForTest(t, f)
	if got := m.View().MouseMode; got != tea.MouseModeCellMotion {
		t.Errorf("shareResult MouseMode = %v, want %v", got, tea.MouseModeCellMotion)
	}
}

func TestShareResultClickLinkLineCopies(t *testing.T) {
	f := newFakeBackend()
	m := driveToShareResultForTest(t, f)
	url := m.shareResult.URL
	row := linkRowForTest(t, m)
	_, linkRow, colStart, colEnd := m.shareResultLines()
	if linkRow != row {
		t.Fatalf("shareResultLines Link row = %d, view Link row = %d", linkRow, row)
	}
	if colStart != 0 || colEnd <= 0 {
		t.Fatalf("shareResultLines Link cols = [%d,%d), want [0,%d) whole line", colStart, colEnd, colEnd)
	}
	plain := stripANSIForTest(viewOf(m))
	if !strings.Contains(plain, "(Ctrl+Click to open)") {
		t.Fatalf("result view missing Ctrl+Click hint before click:\n%s", plain)
	}
	// Any left click on the Link line, including the "Link: " prefix, copies.
	var wrote string
	m.writeClipboard = func(text string) (string, error) {
		wrote = text
		return "test-clipboard", nil
	}
	m, cmd := clickForTest(t, m, tea.MouseClickMsg{X: 0, Y: row, Button: tea.MouseLeft})
	if cmd == nil {
		t.Fatal("click on Link line returned nil Cmd, want clipboard Cmd")
	}
	if !m.shareCopying || m.shareCopied {
		t.Fatalf("after click copying=%v copied=%v, want true/false", m.shareCopying, m.shareCopied)
	}
	m, fallback := completeCopyForTest(t, m, cmd)
	if fallback != nil {
		t.Fatal("native copy success returned fallback Cmd, want nil")
	}
	if wrote != url {
		t.Fatalf("clipboard writer got %q, want full URL %q", wrote, url)
	}
	if !m.shareCopied {
		t.Fatal("shareCopied = false after copy completed, want true")
	}
	raw := viewOf(m)
	if !strings.Contains(raw, "\x1b]8;;"+url+"\x07") {
		t.Fatalf("after click, view missing OSC8 hyperlink to full URL:\n%q", raw)
	}
	plain = stripANSIForTest(raw)
	for _, want := range []string{"✓ Copied — paste it anywhere", "Link copied"} {
		if !strings.Contains(plain, want) {
			t.Errorf("result view after click missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "(Ctrl+Click to open)") {
		t.Errorf("result view after click still shows Ctrl+Click hint:\n%s", plain)
	}
}

func TestShareResultClicksElsewhereDoNothing(t *testing.T) {
	f := newFakeBackend()
	m := driveToShareResultForTest(t, f)
	row := linkRowForTest(t, m)
	_, _, _, linkColEnd := m.shareResultLines()
	lines := strings.Split(stripANSIForTest(viewOf(m)), "\n")
	keyRow := -1
	for i, line := range lines {
		if strings.HasPrefix(line, "Key: ") {
			keyRow = i
		}
	}
	if keyRow < 0 {
		t.Fatalf("result view has no Key line:\n%s", stripANSIForTest(viewOf(m)))
	}
	cases := []struct {
		name string
		msg  tea.Msg
	}{
		{"header row", tea.MouseClickMsg{X: 0, Y: 0, Button: tea.MouseLeft}},
		{"heading row", tea.MouseClickMsg{X: 0, Y: row - 1, Button: tea.MouseLeft}},
		{"key row", tea.MouseClickMsg{X: 0, Y: keyRow, Button: tea.MouseLeft}},
		{"footer row", tea.MouseClickMsg{X: 0, Y: len(lines) - 1, Button: tea.MouseLeft}},
		{"right button on Link", tea.MouseClickMsg{X: 0, Y: row, Button: tea.MouseRight}},
		{"middle button on Link", tea.MouseClickMsg{X: 0, Y: row, Button: tea.MouseMiddle}},
		{"release on Link", tea.MouseReleaseMsg{X: 0, Y: row, Button: tea.MouseLeft}},
		{"negative Y", tea.MouseClickMsg{X: 0, Y: -1, Button: tea.MouseLeft}},
		{"negative X on Link", tea.MouseClickMsg{X: -3, Y: row, Button: tea.MouseLeft}},
		{"past right edge of Link", tea.MouseClickMsg{X: linkColEnd, Y: row, Button: tea.MouseLeft}},
		{"Y far off screen", tea.MouseClickMsg{X: 0, Y: 9999, Button: tea.MouseLeft}},
	}
	for _, tc := range cases {
		m2, cmd := clickForTest(t, m, tc.msg)
		if cmd != nil {
			t.Errorf("%s: returned a Cmd, want nil", tc.name)
		}
		if m2.shareCopied {
			t.Errorf("%s: shareCopied = true, want false", tc.name)
		}
		if m2.mode != modeShareResult {
			t.Errorf("%s: mode changed to %v, want shareResult", tc.name, m2.mode)
		}
	}
	// A click in another mode (home) must not copy anything either.
	home := newFakeHomeModel(t, f)
	home2, cmd := clickForTest(t, home, tea.MouseClickMsg{X: 0, Y: row, Button: tea.MouseLeft})
	if cmd != nil {
		t.Error("click on home returned a Cmd, want nil")
	}
	if home2.shareCopied || home2.mode != modeHome {
		t.Errorf("click on home changed model: mode=%v copied=%v, want home/false", home2.mode, home2.shareCopied)
	}
}

func TestShareResultClickAfterRevokeDoesNothing(t *testing.T) {
	f := newFakeBackend()
	m := driveToShareResultForTest(t, f)
	m, cmd := press(t, m, "d")
	if cmd == nil {
		t.Fatal("d on result returned nil Cmd, want revoke Cmd")
	}
	m, _ = clickForTest(t, m, cmd())
	if !m.shareRevoked {
		t.Fatal("shareRevoked = false after delete, want true")
	}
	row := linkRowForTest(t, m)
	m, cmd = clickForTest(t, m, tea.MouseClickMsg{X: 0, Y: row, Button: tea.MouseLeft})
	if cmd != nil {
		t.Fatal("click on revoked Link line returned a Cmd, want nil")
	}
	if m.shareCopied {
		t.Fatal("shareCopied = true after revoked click, want false")
	}
	plain := stripANSIForTest(viewOf(m))
	if !strings.Contains(plain, "(revoked)") || strings.Contains(plain, "Copied — paste") {
		t.Errorf("revoked view wrong after click:\n%s", plain)
	}
}

func TestShareResultCopyKeyChangesSuffixLikeClick(t *testing.T) {
	f := newFakeBackend()
	m := driveToShareResultForTest(t, f)
	m, cmd := press(t, m, "c")
	m, fallback := completeCopyForTest(t, m, cmd)
	if fallback != nil {
		t.Fatal("native copy returned fallback Cmd, want nil")
	}
	if !m.shareCopied {
		t.Fatal("shareCopied = false after c completed, want true")
	}
	plain := stripANSIForTest(viewOf(m))
	if !strings.Contains(plain, "✓ Copied — paste it anywhere") {
		t.Fatalf("result view after c missing Copied suffix:\n%s", plain)
	}
	if strings.Contains(plain, "(Ctrl+Click to open)") {
		t.Errorf("result view after c still shows Ctrl+Click hint:\n%s", plain)
	}
}

func TestShareResultClickNarrowWidth(t *testing.T) {
	f := newFakeBackend()
	m := driveToShareResultForTest(t, f)
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 24, Height: 40})
	m = updated.(Model)
	if got := m.View().MouseMode; got != tea.MouseModeCellMotion {
		t.Fatalf("narrow result MouseMode = %v, want %v", got, tea.MouseModeCellMotion)
	}
	row := linkRowForTest(t, m)
	m, cmd := clickForTest(t, m, tea.MouseClickMsg{X: 0, Y: row, Button: tea.MouseLeft})
	if cmd == nil {
		t.Fatal("click at width 24 returned nil Cmd, want clipboard Cmd")
	}
	m, fallback := completeCopyForTest(t, m, cmd)
	if fallback != nil {
		t.Fatal("native copy at width 24 returned fallback Cmd, want nil")
	}
	if !m.shareCopied {
		t.Fatal("shareCopied = false after click at width 24 completed, want true")
	}
	limit := m.effectiveWidth()
	for _, line := range strings.Split(viewOf(m), "\n") {
		if got := lipgloss.Width(stripANSIForTest(line)); got > limit {
			t.Fatalf("width 24: line visible width %d > %d: %q", got, limit, stripANSIForTest(line))
		}
	}
	if plain := stripANSIForTest(viewOf(m)); !strings.Contains(plain, "Link copied") {
		t.Fatalf("narrow result after click missing Link copied feedback:\n%s", plain)
	}
}
