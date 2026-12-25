package tuishell

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// pasteForTest sends one synthetic bracketed-paste message, the same
// shape Bubble Tea v2 delivers for a terminal Ctrl+V paste.
func pasteForTest(t *testing.T, m Model, content string) (Model, tea.Cmd) {
	t.Helper()
	updated, cmd := m.Update(tea.PasteMsg{Content: content})
	model, ok := updated.(Model)
	if !ok {
		t.Fatalf("Update(PasteMsg) returned %T, want Model", updated)
	}
	return model, cmd
}

func pasteTextForTest(t *testing.T, m Model, content string) Model {
	t.Helper()
	model, cmd := pasteForTest(t, m, content)
	if cmd != nil {
		t.Fatalf("paste returned a Cmd, want nil")
	}
	return model
}

func TestSanitizePasteTable(t *testing.T) {
	cases := []struct{ in, want string }{
		{"plain-value_123", "plain-value_123"},
		{"a b  c", "a b  c"}, // ordinary spaces kept; validation judges them
		{"line1\r\nline2\nline3\r", "line1line2line3"},
		{"a\tb", "ab"},
		{"a\x00b\x07c\x7fd", "abcd"},
		{"a\x1b[31mRED\x1b[0mb", "aREDb"},
		{"x\x1b]0;window title\x07y", "xy"},
		{"z\x1b", "z"},
		{"\x1b[200~wrapped\x1b[201~", "wrapped"},
		{"", ""},
		{"\r\n\r\n", ""},
	}
	for _, c := range cases {
		if got := sanitizePaste(c.in); got != c.want {
			t.Errorf("sanitizePaste(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestSetupPastePlainValuesAndSubmitSaves(t *testing.T) {
	f := newFakeBackend()
	f.setupData = setupDataForTest("", "", "", true)
	m := newFakeHomeModel(t, f)
	m = openSetupForTest(t, m)
	account := strings.Repeat("b2", 16)
	m = pasteTextForTest(t, m, "paste-access")
	if got := m.setupFields[0].value; got != "paste-access" {
		t.Fatalf("access after paste = %q, want paste-access", got)
	}
	m, _ = press(t, m, "tab")
	m = pasteTextForTest(t, m, "paste-secret")
	m, _ = press(t, m, "tab")
	m = pasteTextForTest(t, m, "paste-bucket")
	m, _ = press(t, m, "tab")
	m = pasteTextForTest(t, m, account)
	if got := f.saveCount(); got != 0 {
		t.Fatalf("SaveSetup calls before real enter = %d, want 0", got)
	}
	updated, cmd := press(t, m, "enter")
	m = runCmds(t, updated, cmd)
	if m.mode != modeHome {
		t.Fatalf("mode after paste + enter submit = %v, want home", m.mode)
	}
	want := map[string]string{
		"R2_ACCESS_KEY_ID":     "paste-access",
		"R2_SECRET_ACCESS_KEY": "paste-secret",
		"R2_BUCKET_NAME":       "paste-bucket",
		"ACCOUNT_ID":           account,
	}
	got := f.saved()
	for k, v := range want {
		if got[k] != v {
			t.Errorf("saved[%s] = %q, want %q", k, got[k], v)
		}
	}
}

func TestSetupPasteNewlinesJoinWithoutSubmitting(t *testing.T) {
	f := newFakeBackend()
	f.setupData = setupDataForTest("", "prefill-bucket", testAccountHex, true)
	m := openSetupForTest(t, newFakeHomeModel(t, f))
	m = pasteTextForTest(t, m, "abc\r\ndef\n\r\n")
	if got := m.setupFields[0].value; got != "abcdef" {
		t.Fatalf("access after newline paste = %q, want abcdef (no newline, joined)", got)
	}
	if m.mode != modeSetup || m.setupBusy || m.setupFocus != 0 {
		t.Fatalf("after newline paste mode=%v busy=%v focus=%d, want setup idle focus 0", m.mode, m.setupBusy, m.setupFocus)
	}
	if got := f.saveCount(); got != 0 {
		t.Fatalf("SaveSetup calls after paste = %d, want 0 (paste must not submit)", got)
	}
}

func TestSetupPasteClearsFieldError(t *testing.T) {
	f := newFakeBackend()
	f.setupData = setupDataForTest("", "prefill-bucket", testAccountHex, true)
	m := openSetupForTest(t, newFakeHomeModel(t, f))
	m, _ = press(t, m, "tab") // empty required access: error, stay
	if !strings.Contains(m.setupErr, "R2_ACCESS_KEY_ID") {
		t.Fatalf("setupErr = %q, want access error before paste", m.setupErr)
	}
	m = pasteTextForTest(t, m, "now-valid")
	if m.setupErr != "" {
		t.Fatalf("setupErr after paste = %q, want cleared", m.setupErr)
	}
	if got := m.setupFields[0].value; got != "now-valid" {
		t.Fatalf("access after paste = %q, want now-valid", got)
	}
}

func TestSetupPasteSecretStaysMaskedInView(t *testing.T) {
	f := newFakeBackend()
	f.setupData = validSetupDataForTest()
	m := openSetupForTest(t, newFakeHomeModel(t, f))
	m, _ = press(t, m, "tab")
	const sentinel = "paste-secret-sentinel"
	m = pasteTextForTest(t, m, sentinel)
	if got := m.setupFields[1].value; got != sentinel {
		t.Fatalf("secret field after paste = %q, want pasted sentinel", got)
	}
	view := viewOf(m)
	if strings.Contains(view, sentinel) {
		t.Fatalf("setup view leaks pasted secret:\n%s", view)
	}
	if !strings.Contains(view, strings.Repeat("•", 12)) {
		t.Fatalf("setup view missing fixed 12-bullet mask for pasted secret:\n%s", view)
	}
	if strings.Contains(view, strings.Repeat("•", len([]rune(sentinel)))) {
		t.Fatalf("setup view mask leaks the real secret length:\n%s", view)
	}
}

func TestSetupPasteIgnoredWhileBusy(t *testing.T) {
	f := newFakeBackend()
	f.setupData = setupDataForTest("prefill-access", "prefill-bucket", testAccountHex, true)
	m := openSetupForTest(t, newFakeHomeModel(t, f))
	m, _ = press(t, m, "tab")
	m = typeTextForTest(t, m, "valid-secret")
	updated, cmd := press(t, m, "enter")
	m = updated
	if cmd == nil {
		t.Fatal("enter on valid form returned nil Cmd, want save Cmd")
	}
	if !m.setupBusy {
		t.Fatal("setupBusy = false after submit, want true")
	}
	before := make([]string, len(m.setupFields))
	for i, fld := range m.setupFields {
		before[i] = fld.value
	}
	m = pasteTextForTest(t, m, "SHOULD-NOT-LAND")
	for i, fld := range m.setupFields {
		if fld.value != before[i] {
			t.Fatalf("field %d changed while busy: %q -> %q", i, before[i], fld.value)
		}
	}
	if m.mode != modeSetup {
		t.Fatalf("mode after busy paste = %v, want setup", m.mode)
	}
}

func TestPasteIgnoredInHomeAndListWithoutSearch(t *testing.T) {
	// Control-only paste carries no path and stays ignored; plain text
	// now opens share confirm instead (see share_test.go).
	home := newHomeModel(t)
	updated, cmd := pasteForTest(t, home, "\x00\x07\x1b[31m")
	if cmd != nil {
		t.Fatal("paste in home returned a Cmd (quit?), want nil")
	}
	if updated.mode != modeHome {
		t.Fatalf("mode after home paste = %v, want home", updated.mode)
	}
	list := newListModel(t)
	updated, cmd = pasteForTest(t, list, "\r\n\x00")
	if cmd != nil {
		t.Fatal("paste in list returned a Cmd, want nil")
	}
	if updated.mode != modeList || updated.searching {
		t.Fatalf("after list paste mode=%v searching=%v, want list not searching", updated.mode, updated.searching)
	}
	if got := updated.root().state.search; got != "" {
		t.Fatalf("search after non-search paste = %q, want empty", got)
	}
}

func TestPasteAppendsToSearchWhileSearching(t *testing.T) {
	m := newListModel(t)
	m, _ = press(t, m, "/")
	if !m.searching {
		t.Fatal("searching = false after /, want true")
	}
	m = pasteTextForTest(t, m, "hall\r\nmark")
	if got := m.root().state.search; got != "hallmark" {
		t.Fatalf("search after paste = %q, want hallmark (sanitized, joined)", got)
	}
	if !m.searching || m.mode != modeList {
		t.Fatalf("after search paste mode=%v searching=%v, want list searching", m.mode, m.searching)
	}
	_ = viewOf(m) // filtered render must not panic
}

func TestViewBracketedPasteEnabledByDefault(t *testing.T) {
	// Bubble Tea v2 enables bracketed paste unless the view disables
	// it (go doc charm.land/bubbletea/v2 View.DisableBracketedPasteMode).
	// There is no NewProgram option for it in v2.4.1.
	if New(MockBackend{}).View().DisableBracketedPasteMode {
		t.Fatal("DisableBracketedPasteMode = true, want false (bracketed paste on)")
	}
}
