package tuishell

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

const testAccountHex = "0123456789abcdef0123456789abcdef"

func setupDataForTest(access, bucket, account string, secretRequired bool) SetupData {
	return SetupData{
		Fields: []SetupField{
			{Key: "R2_ACCESS_KEY_ID", Label: "Access Key ID", Value: access, Required: true},
			{Key: "R2_SECRET_ACCESS_KEY", Label: "Secret Access Key", Masked: true, Required: secretRequired},
			{Key: "R2_BUCKET_NAME", Label: "Bucket Name", Value: bucket, Required: true},
			{Key: "ACCOUNT_ID", Label: "Account ID", Value: account, Required: true},
		},
	}
}

func validSetupDataForTest() SetupData {
	return setupDataForTest("prefill-access", "prefill-bucket", testAccountHex, true)
}

func openSetupForTest(t *testing.T, m Model) Model {
	t.Helper()
	updated, cmd := press(t, m, "s")
	m = runCmds(t, updated, cmd)
	if m.mode != modeSetup {
		t.Fatalf("mode after s = %v, want setup", m.mode)
	}
	return m
}

func typeTextForTest(t *testing.T, m Model, s string) Model {
	t.Helper()
	for _, r := range s {
		m, _ = press(t, m, string(r))
	}
	return m
}

func TestSetupNeededHomeBannerEnterOpensSetupNotList(t *testing.T) {
	f := newFakeBackend()
	f.home.Connected = false
	f.home.SetupNeeded = true
	f.home.Missing = []string{"R2_SECRET_ACCESS_KEY", "ACCOUNT_ID"}
	f.setupData = validSetupDataForTest()
	m := newFakeHomeModel(t, f)
	plain := stripANSIForTest(viewOf(m))
	for _, want := range []string{"R2 not configured", "R2_SECRET_ACCESS_KEY", "ACCOUNT_ID", "press s", "s/enter set up", "(unavailable)"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("setup-needed home missing %q:\n%s", want, plain)
		}
	}
	updated, cmd := press(t, m, "enter")
	m = runCmds(t, updated, cmd)
	if m.mode != modeSetup {
		t.Fatalf("mode after enter on setup-needed home = %v, want setup (not list)", m.mode)
	}
}

func TestSetupNeededHomeSPressOpensSetup(t *testing.T) {
	f := newFakeBackend()
	f.home.Connected = false
	f.home.SetupNeeded = true
	f.home.Missing = []string{"R2_ACCESS_KEY_ID"}
	f.setupData = validSetupDataForTest()
	m := newFakeHomeModel(t, f)
	m = openSetupForTest(t, m)
	if len(m.setupFields) != 4 {
		t.Fatalf("setup fields = %d, want 4", len(m.setupFields))
	}
}

func TestDisconnectedHomeSPressOpensSetup(t *testing.T) {
	f := newFakeBackend()
	f.home.Connected = false
	f.home.SetupNeeded = false
	f.setupData = validSetupDataForTest()
	m := newFakeHomeModel(t, f)
	plain := stripANSIForTest(viewOf(m))
	if !strings.Contains(plain, "* R2 disconnected") {
		t.Fatalf("disconnected home missing status:\n%s", plain)
	}
	if !strings.Contains(plain, "press s to edit settings") {
		t.Fatalf("disconnected home missing s affordance:\n%s", plain)
	}
	m = openSetupForTest(t, m)
	if len(m.setupFields) != 4 {
		t.Fatalf("setup fields = %d, want 4", len(m.setupFields))
	}
}

func TestSetupFormTypesMaskedSecretWithQJKAndBackspace(t *testing.T) {
	f := newFakeBackend()
	f.setupData = validSetupDataForTest()
	m := openSetupForTest(t, newFakeHomeModel(t, f))
	m, _ = press(t, m, "tab")
	if m.setupFocus != 1 {
		t.Fatalf("focus after tab = %d, want secret field 1", m.setupFocus)
	}
	const sentinel = "qjk-secret-sentinel"
	m = typeTextForTest(t, m, sentinel)
	if m.mode != modeSetup {
		t.Fatalf("mode after typing q/j/k = %v, want setup (q must not quit)", m.mode)
	}
	if m.setupFocus != 1 {
		t.Fatalf("focus after typing j/k = %d, want still secret field 1", m.setupFocus)
	}
	if got := m.setupFields[1].value; got != sentinel {
		t.Fatalf("secret field value = %q, want typed sentinel", got)
	}
	view := viewOf(m)
	if strings.Contains(view, sentinel) {
		t.Fatalf("setup view leaks typed secret:\n%s", view)
	}
	if !strings.Contains(view, strings.Repeat("•", len([]rune(sentinel)))) {
		t.Fatalf("setup view missing bullet mask:\n%s", view)
	}
	m, _ = press(t, m, "down")
	if m.setupFocus != 2 {
		t.Fatalf("focus after down = %d, want bucket field 2", m.setupFocus)
	}
	m, _ = press(t, m, "up")
	if m.setupFocus != 1 {
		t.Fatalf("focus after up = %d, want secret field 1", m.setupFocus)
	}
	m, _ = press(t, m, "backspace")
	if got := m.setupFields[1].value; got != sentinel[:len(sentinel)-1] {
		t.Fatalf("secret after backspace = %q, want last rune removed", got)
	}
}

func TestSetupMoveValidatesCurrentFieldAndStays(t *testing.T) {
	f := newFakeBackend()
	f.setupData = setupDataForTest("", "prefill-bucket", testAccountHex, true)
	m := openSetupForTest(t, newFakeHomeModel(t, f))
	m, _ = press(t, m, "tab")
	if m.setupFocus != 0 {
		t.Fatalf("focus after tab past empty required = %d, want stay 0", m.setupFocus)
	}
	if !strings.Contains(m.setupErr, "R2_ACCESS_KEY_ID: must not be empty") {
		t.Fatalf("setupErr = %q, want access empty error", m.setupErr)
	}
	if view := stripANSIForTest(viewOf(m)); !strings.Contains(view, "R2_ACCESS_KEY_ID: must not be empty") {
		t.Fatalf("setup view missing error:\n%s", view)
	}
	m = typeTextForTest(t, m, "now-valid")
	m, _ = press(t, m, "tab")
	if m.setupFocus != 1 {
		t.Fatalf("focus after valid tab = %d, want 1", m.setupFocus)
	}
	if m.setupErr != "" {
		t.Fatalf("setupErr after valid move = %q, want cleared", m.setupErr)
	}
}

func TestSetupSubmitEmptyRequiredDoesNotSave(t *testing.T) {
	f := newFakeBackend()
	f.setupData = setupDataForTest("prefill-access", "prefill-bucket", testAccountHex, true)
	m := openSetupForTest(t, newFakeHomeModel(t, f))
	m, cmd := press(t, m, "enter")
	if cmd != nil {
		t.Fatal("enter with empty required secret returned a save Cmd, want nil")
	}
	if m.mode != modeSetup || m.setupFocus != 1 {
		t.Fatalf("after empty submit mode=%v focus=%d, want setup focus secret 1", m.mode, m.setupFocus)
	}
	if !strings.Contains(m.setupErr, "R2_SECRET_ACCESS_KEY: must not be empty") {
		t.Fatalf("setupErr = %q, want secret empty error", m.setupErr)
	}
	if got := f.saveCount(); got != 0 {
		t.Fatalf("SaveSetup calls = %d, want 0", got)
	}
}

func TestSetupSubmitBadAccountDoesNotSave(t *testing.T) {
	f := newFakeBackend()
	f.setupData = setupDataForTest("prefill-access", "prefill-bucket", "xyz", true)
	m := openSetupForTest(t, newFakeHomeModel(t, f))
	m = typeTextForTest(t, m, "")
	// Fill the secret so ACCOUNT_ID is the first invalid field on submit:
	// move access -> secret (valid), type secret, then submit from there.
	m, _ = press(t, m, "tab")
	m = typeTextForTest(t, m, "valid-secret")
	m, cmd := press(t, m, "enter")
	if cmd != nil {
		t.Fatal("enter with bad ACCOUNT_ID returned a save Cmd, want nil")
	}
	if m.mode != modeSetup || m.setupFocus != 3 {
		t.Fatalf("after bad account submit mode=%v focus=%d, want setup focus account 3", m.mode, m.setupFocus)
	}
	if !strings.Contains(m.setupErr, "ACCOUNT_ID: must be 32 hex characters") {
		t.Fatalf("setupErr = %q, want account hex error", m.setupErr)
	}
	if got := f.saveCount(); got != 0 {
		t.Fatalf("SaveSetup calls = %d, want 0", got)
	}
}

func TestSetupSubmitSuccessSavesReturnsHomeWithNoticeAndReprobes(t *testing.T) {
	f := newFakeBackend()
	f.home.SetupNeeded = true
	f.home.Missing = append([]string(nil), "R2_ACCESS_KEY_ID", "R2_SECRET_ACCESS_KEY", "R2_BUCKET_NAME", "ACCOUNT_ID")
	f.setupData = setupDataForTest("", "", "", true)
	m := newFakeHomeModel(t, f)
	m = openSetupForTest(t, m)
	account := strings.Repeat("a1", 16)
	m = typeTextForTest(t, m, "typed-access")
	m, _ = press(t, m, "tab")
	m = typeTextForTest(t, m, "typed-secret")
	m, _ = press(t, m, "tab")
	m = typeTextForTest(t, m, "typed-bucket")
	m, _ = press(t, m, "tab")
	m = typeTextForTest(t, m, account)
	homeBefore := f.homeCount()
	updated, cmd := press(t, m, "enter")
	if cmd == nil {
		t.Fatal("enter on valid form returned nil Cmd, want save Cmd")
	}
	m = runCmds(t, updated, cmd)
	if m.mode != modeHome {
		t.Fatalf("mode after successful save = %v, want home", m.mode)
	}
	if m.homeNotice != "Settings saved to .env" {
		t.Fatalf("homeNotice = %q, want saved notice", m.homeNotice)
	}
	if view := stripANSIForTest(viewOf(m)); !strings.Contains(view, "Settings saved to .env") {
		t.Fatalf("home view missing saved notice:\n%s", view)
	}
	if got := f.homeCount(); got <= homeBefore {
		t.Fatalf("Home calls after save = %d, want > %d (reprobe)", got, homeBefore)
	}
	want := map[string]string{
		"R2_ACCESS_KEY_ID":     "typed-access",
		"R2_SECRET_ACCESS_KEY": "typed-secret",
		"R2_BUCKET_NAME":       "typed-bucket",
		"ACCOUNT_ID":           account,
	}
	got := f.saved()
	if len(got) != len(want) {
		t.Fatalf("saved values = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("saved[%s] = %q, want %q", k, got[k], v)
		}
	}
	if strings.Contains(viewOf(m), "typed-secret") {
		t.Fatalf("home view leaks saved secret:\n%s", viewOf(m))
	}
}

func TestSetupSaveErrorShowsAndFocusesKeyField(t *testing.T) {
	f := newFakeBackend()
	f.setupData = setupDataForTest("prefill-access", "prefill-bucket", testAccountHex, true)
	f.saveErr = errors.New("ACCOUNT_ID: must be 32 hex characters")
	m := openSetupForTest(t, newFakeHomeModel(t, f))
	m = typeTextForTest(t, m, "")
	// Submit requires a non-empty secret locally; type one first.
	m, _ = press(t, m, "tab")
	m = typeTextForTest(t, m, "typed-secret")
	updated, cmd := press(t, m, "enter")
	m = runCmds(t, updated, cmd)
	if m.mode != modeSetup {
		t.Fatalf("mode after SaveSetup error = %v, want setup", m.mode)
	}
	if m.setupFocus != 3 {
		t.Fatalf("focus after SaveSetup error = %d, want account field 3", m.setupFocus)
	}
	if !strings.Contains(m.setupErr, "ACCOUNT_ID: must be 32 hex characters") {
		t.Fatalf("setupErr = %q, want backend key error", m.setupErr)
	}
	if got := f.saveCount(); got != 1 {
		t.Fatalf("SaveSetup calls = %d, want 1", got)
	}
}

func TestSetupEscReturnsHomeWithoutSaving(t *testing.T) {
	f := newFakeBackend()
	f.setupData = validSetupDataForTest()
	m := openSetupForTest(t, newFakeHomeModel(t, f))
	m = typeTextForTest(t, m, "partial")
	m, cmd := press(t, m, "esc")
	if cmd != nil {
		t.Fatal("esc in setup returned a Cmd, want nil")
	}
	if m.mode != modeHome {
		t.Fatalf("mode after esc = %v, want home", m.mode)
	}
	if len(m.setupFields) != 0 || m.setupFocus != 0 || m.setupErr != "" || m.setupBusy {
		t.Fatalf("setup state not cleared after esc: fields=%d focus=%d err=%q busy=%v", len(m.setupFields), m.setupFocus, m.setupErr, m.setupBusy)
	}
	if got := f.saveCount(); got != 0 {
		t.Fatalf("SaveSetup calls after esc = %d, want 0", got)
	}
}

func TestSetupBusyEscCancelsAndShowsReadableError(t *testing.T) {
	f := newFakeBackend()
	f.setupData = setupDataForTest("prefill-access", "prefill-bucket", testAccountHex, true)
	f.saveBlock = true
	m := openSetupForTest(t, newFakeHomeModel(t, f))
	m, _ = press(t, m, "tab")
	m = typeTextForTest(t, m, "typed-secret")
	updated, cmd := press(t, m, "enter")
	m = updated
	if cmd == nil {
		t.Fatal("enter on valid form returned nil Cmd, want save Cmd")
	}
	if !m.setupBusy {
		t.Fatal("setupBusy = false after submit, want true")
	}
	doneCh := make(chan interface{}, 1)
	go func() { doneCh <- cmd() }()
	select {
	case <-f.saveStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("backend SaveSetup did not start")
	}
	m, _ = press(t, m, "esc")
	if m.mode != modeSetup || !m.setupBusy {
		t.Fatalf("after busy esc mode=%v busy=%v, want setup busy until saved msg", m.mode, m.setupBusy)
	}
	var raw interface{}
	select {
	case raw = <-doneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("save Cmd did not return after cancel")
	}
	msg, ok := raw.(setupSavedMsg)
	if !ok {
		t.Fatalf("save Cmd returned %T, want setupSavedMsg", raw)
	}
	if !errors.Is(msg.err, context.Canceled) {
		t.Fatalf("saved msg err = %v, want context canceled", msg.err)
	}
	updatedModel, _ := m.Update(msg)
	m = updatedModel.(Model)
	if m.mode != modeSetup || m.setupBusy {
		t.Fatalf("after cancelled saved msg mode=%v busy=%v, want setup not busy", m.mode, m.setupBusy)
	}
	if !strings.Contains(m.setupErr, "cancelled") {
		t.Fatalf("setupErr = %q, want readable cancelled text", m.setupErr)
	}
}

func TestSetupRenderNarrowAndEmptyDoNotPanicOrLeak(t *testing.T) {
	f := newFakeBackend()
	f.setupData = validSetupDataForTest()
	m := openSetupForTest(t, newFakeHomeModel(t, f))
	m, _ = press(t, m, "tab")
	m = typeTextForTest(t, m, "narrow-secret-sentinel")
	m.width = 10
	m.height = 5
	view := viewOf(m)
	if strings.Contains(view, "narrow-secret-sentinel") {
		t.Fatalf("narrow setup view leaks secret:\n%s", view)
	}
	empty := New(f)
	empty.mode = modeSetup
	empty.width = 10
	_ = viewOf(empty)
}
