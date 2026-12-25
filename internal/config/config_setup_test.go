package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestMissingCompleteEachAndAll(t *testing.T) {
	all := []string{KeyAccessKeyID, KeySecretAccessKey, KeyBucketName, KeyAccountID}
	tests := []struct {
		name string
		cfg  *Config
		want []string
	}{
		{name: "complete", cfg: &Config{AccessKeyID: dummyAccess, SecretAccessKey: dummySecret, BucketName: dummyBucket, AccountID: dummyAccount}},
		{name: "missing access", cfg: &Config{SecretAccessKey: dummySecret, BucketName: dummyBucket, AccountID: dummyAccount}, want: []string{KeyAccessKeyID}},
		{name: "missing secret", cfg: &Config{AccessKeyID: dummyAccess, BucketName: dummyBucket, AccountID: dummyAccount}, want: []string{KeySecretAccessKey}},
		{name: "missing bucket", cfg: &Config{AccessKeyID: dummyAccess, SecretAccessKey: dummySecret, AccountID: dummyAccount}, want: []string{KeyBucketName}},
		{name: "missing account", cfg: &Config{AccessKeyID: dummyAccess, SecretAccessKey: dummySecret, BucketName: dummyBucket}, want: []string{KeyAccountID}},
		{name: "all empty", cfg: &Config{}, want: all},
		{name: "nil config", cfg: nil, want: all},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.cfg.Missing()
			if tc.want == nil {
				if len(got) != 0 {
					t.Errorf("Missing() = %v, want empty", got)
				}
				return
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Missing() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestLoadPartialKeepsExistingValuesAndLoadUnchanged(t *testing.T) {
	path := writeEnv(t, strings.Join([]string{
		"R2_ACCESS_KEY_ID=" + dummyAccess,
		"R2_BUGET_NAME=" + dummyBucket,
		"",
	}, "\n"))
	partial, err := LoadPartialWithLookup(path, emptyLookup)
	if err != nil {
		t.Fatalf("LoadPartialWithLookup: %v", err)
	}
	if partial.AccessKeyID != dummyAccess || partial.BucketName != dummyBucket {
		t.Errorf("partial values = %s, want file access and alias bucket", partial.String())
	}
	wantMissing := []string{KeySecretAccessKey, KeyAccountID}
	if got := partial.Missing(); !reflect.DeepEqual(got, wantMissing) {
		t.Errorf("partial.Missing() = %v, want %v", got, wantMissing)
	}
	assertNoSecrets(t, partial.String())

	cfg, err := LoadWithLookup(path, emptyLookup)
	if err == nil {
		t.Fatalf("LoadWithLookup: expected missing-keys error, got cfg %s", cfg.String())
	}
	if cfg != nil {
		t.Errorf("LoadWithLookup cfg = %s, want nil on missing keys", cfg.String())
	}
	wantErr := "missing required config keys: R2_SECRET_ACCESS_KEY, ACCOUNT_ID"
	if err.Error() != wantErr {
		t.Errorf("LoadWithLookup error = %q, want %q", err.Error(), wantErr)
	}
}

func TestWriteEnvFileRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	values := map[string]string{
		KeyAccountID:       dummyAccount,
		KeyBucketName:      dummyBucket,
		KeySecretAccessKey: dummySecret,
		KeyAccessKeyID:     dummyAccess,
	}
	if err := WriteEnvFile(path, values); err != nil {
		t.Fatalf("WriteEnvFile: %v", err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read written env: %v", err)
	}
	want := strings.Join([]string{
		"R2_ACCESS_KEY_ID=" + dummyAccess,
		"R2_SECRET_ACCESS_KEY=" + dummySecret,
		"R2_BUCKET_NAME=" + dummyBucket,
		"ACCOUNT_ID=" + dummyAccount,
		"",
	}, "\n")
	if string(content) != want {
		t.Errorf("written content = %q, want %q", string(content), want)
	}
	cfg, err := LoadWithLookup(path, emptyLookup)
	if err != nil {
		t.Fatalf("LoadWithLookup(written): %v", err)
	}
	if cfg.AccessKeyID != dummyAccess || cfg.SecretAccessKey != dummySecret || cfg.BucketName != dummyBucket || cfg.AccountID != dummyAccount {
		t.Errorf("round-trip config mismatch: %s", cfg.String())
	}
}

func TestWriteEnvFileOnlyPresentNonEmptyStandardKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	values := map[string]string{
		KeyAccessKeyID:     dummyAccess,
		KeySecretAccessKey: "",
		KeyAccountID:       dummyAccount,
		"OTHER_KEY":        "other-value",
	}
	if err := WriteEnvFile(path, values); err != nil {
		t.Fatalf("WriteEnvFile: %v", err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read written env: %v", err)
	}
	want := "R2_ACCESS_KEY_ID=" + dummyAccess + "\nACCOUNT_ID=" + dummyAccount + "\n"
	if string(content) != want {
		t.Errorf("written content = %q, want %q", string(content), want)
	}
}

func TestWriteEnvFileNewlineValueErrorsNamingKey(t *testing.T) {
	tests := []struct {
		name   string
		values map[string]string
		key    string
	}{
		{
			name:   "newline in secret",
			values: map[string]string{KeyAccessKeyID: dummyAccess, KeySecretAccessKey: "bad\nvalue"},
			key:    KeySecretAccessKey,
		},
		{
			name:   "carriage return in bucket",
			values: map[string]string{KeyAccessKeyID: dummyAccess, KeyBucketName: "bad\rvalue"},
			key:    KeyBucketName,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), ".env")
			err := WriteEnvFile(path, tc.values)
			if err == nil {
				t.Fatal("expected newline error, got nil")
			}
			if !strings.Contains(err.Error(), tc.key) {
				t.Errorf("error %q does not name key %q", err.Error(), tc.key)
			}
			if strings.Contains(err.Error(), "bad") {
				t.Errorf("error leaks a value: %q", err.Error())
			}
			if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
				t.Errorf("file exists after rejected write (stat err = %v)", statErr)
			}
		})
	}
}

func TestValidateValue(t *testing.T) {
	tests := []struct {
		name  string
		key   string
		value string
		want  string
	}{
		{name: "access ok", key: KeyAccessKeyID, value: "dummy-access-key-123", want: ""},
		{name: "secret with symbols ok", key: KeySecretAccessKey, value: "AbC+-=_/123xyz", want: ""},
		{name: "account ok", key: KeyAccountID, value: "0123456789abcdef0123456789abcdef", want: ""},
		{name: "bucket ok", key: KeyBucketName, value: "my-bucket-1", want: ""},
		{name: "legacy bucket ok", key: "R2_BUGET_NAME", value: "my-bucket-1", want: ""},
		{name: "unknown key empty ok", key: "OTHER_KEY", value: "", want: ""},
		{name: "unknown key anything ok", key: "OTHER_KEY", value: "a b/c", want: ""},

		{name: "access empty", key: KeyAccessKeyID, value: "", want: "must not be empty"},
		{name: "secret empty", key: KeySecretAccessKey, value: "", want: "must not be empty"},
		{name: "account empty", key: KeyAccountID, value: "", want: "must not be empty"},
		{name: "bucket empty", key: KeyBucketName, value: "", want: "must not be empty"},
		{name: "legacy bucket empty", key: "R2_BUGET_NAME", value: "", want: "must not be empty"},
		{name: "access whitespace only", key: KeyAccessKeyID, value: "  \t ", want: "must not be empty"},

		{name: "access inner space", key: KeyAccessKeyID, value: "abc def", want: "must not contain spaces"},
		{name: "secret inner tab", key: KeySecretAccessKey, value: "abc\tdef", want: "must not contain spaces"},

		{name: "account too short", key: KeyAccountID, value: "0123456789abcdef0123456789abcde", want: "must be 32 hex characters"},
		{name: "account too long 33", key: KeyAccountID, value: "0123456789abcdef0123456789abcdef0", want: "must be 32 hex characters"},
		{name: "account non hex g", key: KeyAccountID, value: "0123456789abcdef0123456789abcdeg", want: "must be 32 hex characters"},

		{name: "bucket too short 2", key: KeyBucketName, value: "ab", want: "must be 3-63 characters"},
		{name: "bucket too long 64", key: KeyBucketName, value: strings.Repeat("a", 64), want: "must be 3-63 characters"},
		{name: "bucket slash", key: KeyBucketName, value: "my/bucket", want: "must not contain spaces or slashes"},
		{name: "bucket backslash", key: KeyBucketName, value: "my\\bucket", want: "must not contain spaces or slashes"},
		{name: "bucket space", key: KeyBucketName, value: "my bucket", want: "must not contain spaces or slashes"},
		{name: "legacy bucket too short", key: "R2_BUGET_NAME", value: "ab", want: "must be 3-63 characters"},
		{name: "legacy bucket space", key: "R2_BUGET_NAME", value: "my bucket", want: "must not contain spaces or slashes"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ValidateValue(tc.key, tc.value); got != tc.want {
				t.Errorf("ValidateValue(%q, %q) = %q, want %q", tc.key, tc.value, got, tc.want)
			}
		})
	}
}

func TestWriteEnvFilePreservesUnknownKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	existing := "# a comment\n" +
		"R2_ACCESS_KEY_ID=old-access\n" +
		"UNKNOWN1=one\n" +
		"R2_BUCKET_NAME=old-bucket\n" +
		"\n" +
		"UNKNOWN2=two # trailing comment\n" +
		"export UNKNOWN3=three\n"
	if err := os.WriteFile(path, []byte(existing), 0600); err != nil {
		t.Fatalf("write existing env: %v", err)
	}
	values := map[string]string{
		KeyAccessKeyID:     "  " + dummyAccess + "  ",
		KeySecretAccessKey: dummySecret,
		KeyBucketName:      dummyBucket,
		KeyAccountID:       dummyAccount,
	}
	if err := WriteEnvFile(path, values); err != nil {
		t.Fatalf("WriteEnvFile: %v", err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read written env: %v", err)
	}
	want := "R2_ACCESS_KEY_ID=" + dummyAccess + "\n" +
		"R2_SECRET_ACCESS_KEY=" + dummySecret + "\n" +
		"R2_BUCKET_NAME=" + dummyBucket + "\n" +
		"ACCOUNT_ID=" + dummyAccount + "\n" +
		"UNKNOWN1=one\n" +
		"UNKNOWN2=two\n" +
		"UNKNOWN3=three\n"
	if string(content) != want {
		t.Errorf("written content = %q, want %q", string(content), want)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != ".env" {
		names := make([]string, len(entries))
		for i, e := range entries {
			names[i] = e.Name()
		}
		t.Errorf("dir entries = %v, want only .env (no temp leftovers)", names)
	}
}

func TestWriteEnvFileEmptyMapNoExistingFileErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	err := WriteEnvFile(path, map[string]string{})
	if err == nil {
		t.Fatal("WriteEnvFile with empty map and no existing file: want error, got nil")
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Errorf("file exists after rejected write (stat err = %v)", statErr)
	}
}

func TestWriteEnvFileValidatesValues(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	values := map[string]string{
		KeyAccessKeyID:     dummyAccess,
		KeySecretAccessKey: dummySecret,
		KeyBucketName:      "ab",
		KeyAccountID:       dummyAccount,
	}
	err := WriteEnvFile(path, values)
	if err == nil {
		t.Fatal("WriteEnvFile with invalid bucket: want error, got nil")
	}
	if want := "R2_BUCKET_NAME: must be 3-63 characters"; err.Error() != want {
		t.Errorf("error = %q, want %q", err.Error(), want)
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Errorf("file exists after rejected write (stat err = %v)", statErr)
	}
}
