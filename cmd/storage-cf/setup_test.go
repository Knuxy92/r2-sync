package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"storage-cf/internal/config"
)

func lookupFrom(values map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		v, ok := values[key]
		return v, ok
	}
}

func TestResolveStartConfigMissingNonTTYPrintsEnglishHintAndWritesNothing(t *testing.T) {
	envPath := filepath.Join(t.TempDir(), ".env")
	lookup := lookupFrom(map[string]string{
		config.KeyAccessKeyID: "env-access-sentinel",
		config.KeyBucketName:  "env-bucket-sentinel",
	})
	var out bytes.Buffer
	cfg, needsSetup, err := resolveStartConfigWithLookup(envPath, false, &out, lookup)
	if err == nil {
		t.Fatal("missing non-TTY: want error, got nil")
	}
	if !errors.Is(err, errMissingConfig) {
		t.Fatalf("err = %v, want errMissingConfig", err)
	}
	if cfg != nil {
		t.Fatalf("cfg = %v, want nil on non-TTY missing", cfg)
	}
	if !needsSetup {
		t.Fatal("needsSetup = false, want true")
	}
	for _, key := range []string{config.KeySecretAccessKey, config.KeyAccountID} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("err %q does not name missing key %q", err.Error(), key)
		}
		if !strings.Contains(out.String(), key) {
			t.Errorf("hint does not name missing key %q: %q", key, out.String())
		}
	}
	for _, line := range []string{"R2_ACCESS_KEY_ID=\n", "R2_SECRET_ACCESS_KEY=\n", "R2_BUCKET_NAME=\n", "ACCOUNT_ID=\n"} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("hint missing example line %q: %q", line, out.String())
		}
	}
	if !strings.Contains(out.String(), "terminal") {
		t.Errorf("hint does not mention running in a terminal: %q", out.String())
	}
	for _, leaked := range []string{"env-access-sentinel", "env-bucket-sentinel"} {
		if strings.Contains(out.String(), leaked) || strings.Contains(err.Error(), leaked) {
			t.Errorf("hint/err leaks a configured value %q", leaked)
		}
	}
	if _, statErr := os.Stat(envPath); !os.IsNotExist(statErr) {
		t.Errorf("non-TTY missing wrote a file (stat err = %v)", statErr)
	}
}

func TestResolveStartConfigMissingTTYReturnsPartialWithoutHintOrWrite(t *testing.T) {
	envPath := filepath.Join(t.TempDir(), ".env")
	lookup := lookupFrom(map[string]string{
		config.KeyAccessKeyID: "env-access-sentinel",
		config.KeyBucketName:  "env-bucket-sentinel",
	})
	var out bytes.Buffer
	cfg, needsSetup, err := resolveStartConfigWithLookup(envPath, true, &out, lookup)
	if err != nil {
		t.Fatalf("missing TTY: %v", err)
	}
	if !needsSetup {
		t.Fatal("needsSetup = false, want true")
	}
	if cfg == nil {
		t.Fatal("cfg = nil, want partial config for the TUI backend")
	}
	if cfg.AccessKeyID != "env-access-sentinel" || cfg.BucketName != "env-bucket-sentinel" {
		t.Fatalf("partial cfg lost existing values: %s", cfg.String())
	}
	wantMissing := []string{config.KeySecretAccessKey, config.KeyAccountID}
	if strings.Join(cfg.Missing(), ",") != strings.Join(wantMissing, ",") {
		t.Fatalf("partial Missing = %v, want %v", cfg.Missing(), wantMissing)
	}
	if out.Len() != 0 {
		t.Fatalf("TTY missing printed %q, want no terminal hint", out.String())
	}
	if _, statErr := os.Stat(envPath); !os.IsNotExist(statErr) {
		t.Errorf("TTY resolve wrote a file before the TUI (stat err = %v)", statErr)
	}
}

func TestResolveStartConfigComplete(t *testing.T) {
	envPath := filepath.Join(t.TempDir(), ".env")
	lookup := lookupFrom(map[string]string{
		config.KeyAccessKeyID:     "access-value",
		config.KeySecretAccessKey: "secret-value",
		config.KeyBucketName:      "bucket-value",
		config.KeyAccountID:       "0123456789abcdef0123456789abcdef",
	})
	var out bytes.Buffer
	cfg, needsSetup, err := resolveStartConfigWithLookup(envPath, false, &out, lookup)
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if needsSetup {
		t.Fatal("needsSetup = true, want false for complete config")
	}
	if cfg == nil || len(cfg.Missing()) != 0 {
		t.Fatalf("cfg = %v, want complete config", cfg)
	}
	if out.Len() != 0 {
		t.Fatalf("complete config printed %q", out.String())
	}
}

func TestResolveStartConfigParseErrorIsNotMissingHint(t *testing.T) {
	for _, isTTY := range []bool{false, true} {
		envPath := filepath.Join(t.TempDir(), ".env")
		// A single line over the parser buffer limit makes readDotEnv fail.
		long := strings.Repeat("x", 1024*1024+4096) + "\n"
		if err := os.WriteFile(envPath, []byte(long), 0o600); err != nil {
			t.Fatalf("write oversized env: %v", err)
		}
		var out bytes.Buffer
		cfg, needsSetup, err := resolveStartConfigWithLookup(envPath, isTTY, &out, lookupFrom(nil))
		if err == nil {
			t.Fatalf("isTTY=%v: parse error: want error, got nil", isTTY)
		}
		if errors.Is(err, errMissingConfig) {
			t.Fatalf("isTTY=%v: parse error reported as missing config: %v", isTTY, err)
		}
		if cfg != nil || needsSetup {
			t.Fatalf("isTTY=%v: cfg=%v needsSetup=%v, want nil/false", isTTY, cfg, needsSetup)
		}
		if out.Len() != 0 {
			t.Fatalf("isTTY=%v: parse error printed hint %q, want nothing (error goes to stderr in main)", isTTY, out.String())
		}
	}
}
