package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"r2-sync/internal/config"
	"r2-sync/internal/remote"
)

func TestSanitizeStringStripsControlAndRedacts(t *testing.T) {
	cfg := &config.Config{
		AccessKeyID:     "akid-value-123",
		SecretAccessKey: "s3cr3t-value-123",
		BucketName:      "bkt-value-123",
		AccountID:       "acct-value-123",
	}
	in := "boom s3cr3t-value-123 akid-value-123 bkt-value-123 acct-value-123 " +
		"https://acct-value-123.r2.cloudflarestorage.com/x?X-Amz-Signature=SIG999 " +
		"\x1b[31mRED\x7f\u202e end"
	out := sanitizeString(in, cfg)
	for _, bad := range []string{"s3cr3t-value-123", "akid-value-123", "bkt-value-123", "acct-value-123", "SIG999", "http", "\x1b", "\x7f", "\u202e", "cloudflarestorage"} {
		if strings.Contains(out, bad) {
			t.Errorf("sanitizeString output contains %q: %q", bad, out)
		}
	}
	if !strings.Contains(out, "<redacted>") {
		t.Errorf("sanitizeString output = %q, want redaction marker", out)
	}
	// nil cfg must be safe.
	if got := sanitizeString("\x1b[31mplain", nil); strings.Contains(got, "\x1b") {
		t.Errorf("sanitizeString with nil cfg leaked ESC: %q", got)
	}
}

func TestBackendHomeReturnsConfigWarning(t *testing.T) {
	b, _, _, _ := setupBackend(t)
	b.configWarning = "config.yaml: broken (using defaults)"
	data, err := b.Home(context.Background())
	if err != nil {
		t.Fatalf("Home: %v", err)
	}
	if data.ConfigWarning != "config.yaml: broken (using defaults)" {
		t.Fatalf("Home ConfigWarning = %q, want the degraded-config warning", data.ConfigWarning)
	}
}

func TestBackendNilSafety(t *testing.T) {
	ctx := context.Background()
	var nb *backend
	if _, err := nb.Home(ctx); err == nil {
		t.Error("nil backend Home: want error, got nil")
	}
	if _, err := nb.Setup(ctx); err == nil {
		t.Error("nil backend Setup: want error, got nil")
	}
	if err := nb.SaveSetup(ctx, validSetupValues()); err == nil {
		t.Error("nil backend SaveSetup: want error, got nil")
	}
	if _, err := nb.Plan(ctx, 0); err == nil {
		t.Error("nil backend Plan: want error, got nil")
	}
	if _, err := nb.Push(ctx, 0, []string{"a.txt"}, []string{"b.txt"}, nil); err == nil {
		t.Error("nil backend Push: want error, got nil")
	}
	if _, err := nb.Pull(ctx, 0, []string{"a.txt"}, nil, nil); err == nil {
		t.Error("nil backend Pull: want error, got nil")
	}
	if _, err := nb.Share(ctx, "/tmp/x.txt", 3600*1000000000, nil); err == nil {
		t.Error("nil backend Share: want error, got nil")
	}
	if err := nb.DeleteShare(ctx, "Share/x.txt"); err == nil {
		t.Error("nil backend DeleteShare: want error, got nil")
	}

	// Non-nil backend, nil syncer, complete cfg: operations that need
	// the syncer fail with a readable error instead of panicking,
	// while Home just reports disconnected.
	b, _, _, _ := setupBackend(t)
	b.syncer = nil
	if _, err := b.Plan(ctx, 0); err == nil {
		t.Error("nil-syncer Plan: want error, got nil")
	}
	if _, err := b.Push(ctx, 0, []string{"a.txt"}, nil, nil); err == nil {
		t.Error("nil-syncer Push: want error, got nil")
	}
	if _, err := b.Pull(ctx, 0, []string{"a.txt"}, nil, nil); err == nil {
		t.Error("nil-syncer Pull: want error, got nil")
	}
	if _, err := b.Share(ctx, "/tmp/x.txt", 3600*1000000000, nil); err == nil {
		t.Error("nil-syncer Share: want error, got nil")
	}
	if err := b.DeleteShare(ctx, "Share/x.txt"); err == nil {
		t.Error("nil-syncer DeleteShare: want error, got nil")
	}
	if data, err := b.Home(ctx); err != nil || data.Connected {
		t.Errorf("nil-syncer Home = connected:%v err:%v, want disconnected without error", data.Connected, err)
	}

	// SaveSetup with a nil syncer builds a fresh one (existing path).
	clearR2Env(t)
	envPath := filepath.Join(t.TempDir(), ".env")
	b2 := setupBackendForSetup(t, nil, envPath)
	b2.syncer = nil
	if err := b2.SaveSetup(ctx, validSetupValues()); err != nil {
		t.Fatalf("SaveSetup with nil syncer: %v", err)
	}
	if b2.syncer == nil {
		t.Fatal("SaveSetup with nil syncer left syncer nil")
	}
	if _, ok := b2.syncer.Remote.(*remote.R2); !ok {
		t.Fatalf("SaveSetup Remote = %T, want *remote.R2", b2.syncer.Remote)
	}
}

func TestBackendSaveSetupTrimsExistingValues(t *testing.T) {
	clearR2Env(t)
	envPath := filepath.Join(t.TempDir(), ".env")
	existing := &config.Config{
		AccessKeyID:     "  existing-access-123  ",
		SecretAccessKey: " existingSecret+-=_/123 ",
		BucketName:      " existing-bucket-1  ",
		AccountID:       " " + setupValidAccount + " ",
	}
	b := setupBackendForSetup(t, existing, envPath)
	values := map[string]string{
		config.KeyAccessKeyID:     "",
		config.KeySecretAccessKey: " ",
		config.KeyBucketName:      "",
		config.KeyAccountID:       "",
	}
	if err := b.SaveSetup(context.Background(), values); err != nil {
		t.Fatalf("SaveSetup keeping padded existing values: %v", err)
	}
	content, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatalf("read written env: %v", err)
	}
	for _, want := range []string{
		"R2_ACCESS_KEY_ID=existing-access-123\n",
		"R2_SECRET_ACCESS_KEY=existingSecret+-=_/123\n",
		"R2_BUCKET_NAME=existing-bucket-1\n",
		"ACCOUNT_ID=" + setupValidAccount + "\n",
	} {
		if !strings.Contains(string(content), want) {
			t.Errorf("written env missing trimmed %q:\n%s", want, content)
		}
	}
	reloaded, err := config.LoadPartial(envPath)
	if err != nil {
		t.Fatalf("LoadPartial(written): %v", err)
	}
	if reloaded.AccessKeyID != "existing-access-123" || reloaded.SecretAccessKey != "existingSecret+-=_/123" {
		t.Errorf("reloaded config not trimmed: %s", reloaded.String())
	}
}

func TestBackendAuditLogAfterPushAndBestEffort(t *testing.T) {
	b, _, home, roots := setupBackend(t)
	ctx := context.Background()
	auditDir := filepath.Join(home, "auditdir")
	if err := os.MkdirAll(auditDir, 0o755); err != nil {
		t.Fatalf("mkdir audit dir: %v", err)
	}
	b.envPath = filepath.Join(auditDir, ".env")

	res, err := b.Push(ctx, 0, []string{"a.txt"}, nil, nil)
	if err != nil || res.Uploaded != 1 {
		t.Fatalf("Push = %+v err=%v, want uploaded 1", res, err)
	}
	auditPath := filepath.Join(auditDir, "r2-sync-audit.log")
	content, err := os.ReadFile(auditPath)
	if err != nil {
		t.Fatalf("read audit log: %v", err)
	}
	text := string(content)
	for _, want := range []string{"op=push", "result=ok", "target=Skills/"} {
		if !strings.Contains(text, want) {
			t.Errorf("audit log missing %q:\n%s", want, text)
		}
	}
	for _, bad := range []string{"dummy-secret", "dummy-access", "http"} {
		if strings.Contains(text, bad) {
			t.Errorf("audit log leaks %q:\n%s", bad, text)
		}
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(auditPath)
		if err != nil {
			t.Fatalf("stat audit log: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("audit log perm = %o, want 600", perm)
		}
	}

	// Best-effort: with the audit directory gone, Push still succeeds.
	if err := os.RemoveAll(auditDir); err != nil {
		t.Fatalf("remove audit dir: %v", err)
	}
	writeTestFile(t, filepath.Join(roots[0].LocalPath, "a.txt"), "aaa-v2")
	res, err = b.Push(ctx, 0, []string{"a.txt"}, nil, nil)
	if err != nil || res.Uploaded != 1 {
		t.Fatalf("Push after audit dir removal = %+v err=%v, want uploaded 1 (audit must be best-effort)", res, err)
	}
}
