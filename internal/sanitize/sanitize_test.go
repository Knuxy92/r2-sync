package sanitize

import (
	"strings"
	"testing"

	"r2-sync/internal/config"
)

func dummyCfg() *config.Config {
	return &config.Config{
		AccessKeyID:     "akid-dummy-123",
		SecretAccessKey: "s3cr3t-dummy-123",
		BucketName:      "bkt-dummy-123",
		AccountID:       "0123456789abcdef0123456789abcdef",
	}
}

func TestStringRedactsConfigValuesAndSignedURL(t *testing.T) {
	cfg := dummyCfg()
	in := "boom s3cr3t-dummy-123 akid-dummy-123 bkt-dummy-123 0123456789abcdef0123456789abcdef " +
		"https://0123456789abcdef0123456789abcdef.r2.cloudflarestorage.com/x?X-Amz-Signature=SIG999 " +
		"\x1b[31mRED\x7f\x00\u202e end"
	out := String(in, cfg)
	for _, bad := range []string{
		"s3cr3t-dummy-123", "akid-dummy-123", "bkt-dummy-123",
		"0123456789abcdef0123456789abcdef", "SIG999", "http",
		"cloudflarestorage", "\x1b", "\x7f", "\x00", "\u202e",
	} {
		if strings.Contains(out, bad) {
			t.Errorf("String output contains %q: %q", bad, out)
		}
	}
	if !strings.Contains(out, "<redacted>") {
		t.Errorf("String output = %q, want redaction marker", out)
	}
	if !strings.Contains(out, "<redacted-url>") {
		t.Errorf("String output = %q, want redacted-url marker", out)
	}
}

func TestStringRedactsBareEndpointHost(t *testing.T) {
	cfg := dummyCfg()
	bareHost := strings.TrimPrefix(cfg.Endpoint(), "https://")
	out := String("host "+bareHost+" dead", cfg)
	if strings.Contains(out, bareHost) || strings.Contains(out, cfg.AccountID) {
		t.Errorf("String output leaked endpoint host: %q", out)
	}
}

func TestStringRedactsSignatureParamsOutsideURL(t *testing.T) {
	out := String("X-Amz-Signature=SIG999 X-Amz-Credential=CRED999 Signature=SIG888", nil)
	for _, bad := range []string{"SIG999", "CRED999", "SIG888"} {
		if strings.Contains(out, bad) {
			t.Errorf("String output contains %q: %q", bad, out)
		}
	}
	if !strings.Contains(out, "X-Amz-Signature=<redacted>") {
		t.Errorf("String output = %q, want signature redaction marker", out)
	}
}

func TestStringStripsControlRunesWithNilCfg(t *testing.T) {
	out := String("\x1b[31mplain\x00\x1f\x7f\u0085\u202e", nil)
	for _, bad := range []string{"\x1b", "\x00", "\x1f", "\x7f", "\u0085", "\u202e"} {
		if strings.Contains(out, bad) {
			t.Errorf("String output contains control %q: %q", bad, out)
		}
	}
	if !strings.Contains(out, "plain") {
		t.Errorf("String output = %q, want plain text kept", out)
	}
}

func TestStringLeavesNormalTextUnchanged(t *testing.T) {
	in := "hello world: synced 42 files (ok)"
	if got := String(in, dummyCfg()); got != in {
		t.Errorf("String(normal, cfg) = %q, want %q unchanged", got, in)
	}
	if got := String(in, nil); got != in {
		t.Errorf("String(normal, nil) = %q, want %q unchanged", got, in)
	}
}
