package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"storage-cf/internal/config"
)

func TestGuidedSetupTerminalWritesMergedEnv(t *testing.T) {
	dest := filepath.Join(t.TempDir(), ".env")
	existing := map[string]string{
		config.KeyAccessKeyID: "existing-access",
		config.KeyBucketName:  "existing-bucket",
	}
	missing := []string{config.KeySecretAccessKey, config.KeyAccountID}
	input := "entered-secret-sentinel\r\nentered-account-sentinel\r\n"
	var out bytes.Buffer
	err := runGuidedSetup(strings.NewReader(input), &out, dest, true, missing, existing)
	if err != nil {
		t.Fatalf("runGuidedSetup: %v", err)
	}
	content, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("read written env: %v", err)
	}
	want := strings.Join([]string{
		"R2_ACCESS_KEY_ID=existing-access",
		"R2_SECRET_ACCESS_KEY=entered-secret-sentinel",
		"R2_BUCKET_NAME=existing-bucket",
		"ACCOUNT_ID=entered-account-sentinel",
		"",
	}, "\n")
	if string(content) != want {
		t.Errorf("written content = %q, want %q", string(content), want)
	}
	for _, leaked := range []string{"entered-secret-sentinel", "entered-account-sentinel", "existing-access", "existing-bucket"} {
		if strings.Contains(out.String(), leaked) {
			t.Errorf("program output echoes a value %q: %q", leaked, out.String())
		}
	}
	if !strings.Contains(out.String(), "R2_SECRET_ACCESS_KEY: ") {
		t.Errorf("output missing secret prompt: %q", out.String())
	}
	if strings.Contains(out.String(), "R2_ACCESS_KEY_ID: ") {
		t.Errorf("output prompted for an existing key: %q", out.String())
	}
	if !strings.Contains(out.String(), dest) {
		t.Errorf("output does not confirm written path %q: %q", dest, out.String())
	}
}

func TestGuidedSetupEmptyAnswerErrorsWithoutWriting(t *testing.T) {
	dest := filepath.Join(t.TempDir(), ".env")
	existing := map[string]string{
		config.KeyBucketName: "existing-bucket",
		config.KeyAccountID:  "existing-account",
	}
	missing := []string{config.KeyAccessKeyID, config.KeySecretAccessKey}
	var out bytes.Buffer
	err := runGuidedSetup(strings.NewReader("entered-access-sentinel\n\n"), &out, dest, true, missing, existing)
	if err == nil {
		t.Fatal("expected error on empty answer, got nil")
	}
	if !strings.Contains(err.Error(), config.KeySecretAccessKey) {
		t.Errorf("error %q does not name %s", err.Error(), config.KeySecretAccessKey)
	}
	if _, statErr := os.Stat(dest); !os.IsNotExist(statErr) {
		t.Errorf("file written after empty answer (stat err = %v)", statErr)
	}
	if strings.Contains(out.String(), "entered-access-sentinel") {
		t.Errorf("program output echoes an entered value: %q", out.String())
	}
}

func TestGuidedSetupNonTerminalPrintsExampleOnly(t *testing.T) {
	dest := filepath.Join(t.TempDir(), ".env")
	existing := map[string]string{
		config.KeySecretAccessKey: "existing-secret-sentinel",
		config.KeyBucketName:      "existing-bucket-sentinel",
	}
	missing := []string{config.KeyAccessKeyID, config.KeyAccountID}
	var out bytes.Buffer
	err := runGuidedSetup(strings.NewReader("ignored-input-sentinel\n"), &out, dest, false, missing, existing)
	if err == nil {
		t.Fatal("expected error in non-terminal mode, got nil")
	}
	for _, key := range missing {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("error %q does not name missing key %q", err.Error(), key)
		}
		if !strings.Contains(out.String(), key) {
			t.Errorf("output does not name missing key %q: %q", key, out.String())
		}
	}
	for _, line := range []string{"R2_ACCESS_KEY_ID=\n", "R2_SECRET_ACCESS_KEY=\n", "R2_BUCKET_NAME=\n", "ACCOUNT_ID=\n"} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("output missing example line %q: %q", line, out.String())
		}
	}
	for _, leaked := range []string{"existing-secret-sentinel", "existing-bucket-sentinel", "ignored-input-sentinel"} {
		if strings.Contains(out.String(), leaked) {
			t.Errorf("program output leaks a value %q: %q", leaked, out.String())
		}
	}
	if _, statErr := os.Stat(dest); !os.IsNotExist(statErr) {
		t.Errorf("file written in non-terminal mode (stat err = %v)", statErr)
	}
}

func TestGuidedSetupEOFMidwayErrorsWithoutPanic(t *testing.T) {
	dest := filepath.Join(t.TempDir(), ".env")
	existing := map[string]string{config.KeyAccountID: "existing-account"}
	missing := []string{config.KeyAccessKeyID, config.KeySecretAccessKey, config.KeyBucketName}
	var out bytes.Buffer
	err := runGuidedSetup(strings.NewReader("entered-access-sentinel\n"), &out, dest, true, missing, existing)
	if err == nil {
		t.Fatal("expected error on EOF, got nil")
	}
	if !strings.Contains(err.Error(), config.KeySecretAccessKey) {
		t.Errorf("error %q does not name %s", err.Error(), config.KeySecretAccessKey)
	}
	if _, statErr := os.Stat(dest); !os.IsNotExist(statErr) {
		t.Errorf("file written after EOF (stat err = %v)", statErr)
	}
	if strings.Contains(out.String(), "entered-access-sentinel") {
		t.Errorf("program output echoes an entered value: %q", out.String())
	}
}
