package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Dummy fixture values only; tests never read the real .env file.
const (
	dummyAccess  = "dummy-access-key"
	dummySecret  = "dummy-secret-value"
	dummyBucket  = "dummy-bucket"
	dummyAccount = "dummy-account-id"
)

func writeEnv(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatalf("write env fixture: %v", err)
	}
	return path
}

func emptyLookup(string) (string, bool) { return "", false }

func mapLookup(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
}

func fileContent(bucketKey string) string {
	return strings.Join([]string{
		"R2_ACCESS_KEY_ID=" + dummyAccess,
		"R2_SECRET_ACCESS_KEY=" + dummySecret,
		bucketKey + "=" + dummyBucket,
		"ACCOUNT_ID=" + dummyAccount,
		"",
	}, "\n")
}

func assertNoSecrets(t *testing.T, s string) {
	t.Helper()
	for _, secret := range []string{dummyAccess, dummySecret} {
		if strings.Contains(s, secret) {
			t.Errorf("output leaks a secret value: %q", s)
		}
	}
}

func TestLoadFromFileBothBucketSpellings(t *testing.T) {
	for _, bucketKey := range []string{"R2_BUCKET_NAME", "R2_BUGET_NAME"} {
		t.Run(bucketKey, func(t *testing.T) {
			path := writeEnv(t, fileContent(bucketKey))
			cfg, err := LoadWithLookup(path, emptyLookup)
			if err != nil {
				t.Fatalf("LoadWithLookup: %v", err)
			}
			if cfg.AccessKeyID != dummyAccess || cfg.SecretAccessKey != dummySecret {
				t.Errorf("credentials mismatch: %s", cfg.String())
			}
			if cfg.BucketName != dummyBucket {
				t.Errorf("BucketName = %q, want %q", cfg.BucketName, dummyBucket)
			}
			if cfg.AccountID != dummyAccount {
				t.Errorf("AccountID = %q, want %q", cfg.AccountID, dummyAccount)
			}
			wantEndpoint := "https://" + dummyAccount + ".r2.cloudflarestorage.com"
			if cfg.Endpoint() != wantEndpoint {
				t.Errorf("Endpoint() = %q, want %q", cfg.Endpoint(), wantEndpoint)
			}
			assertNoSecrets(t, cfg.String())
		})
	}
}

func TestEnvOverridesFile(t *testing.T) {
	path := writeEnv(t, fileContent("R2_BUCKET_NAME"))
	lookup := mapLookup(map[string]string{
		"R2_SECRET_ACCESS_KEY": "env-secret",
		"R2_BUCKET_NAME":       "env-bucket",
	})
	cfg, err := LoadWithLookup(path, lookup)
	if err != nil {
		t.Fatalf("LoadWithLookup: %v", err)
	}
	if cfg.SecretAccessKey != "env-secret" {
		t.Errorf("SecretAccessKey = %q, want env value", cfg.SecretAccessKey)
	}
	if cfg.BucketName != "env-bucket" {
		t.Errorf("BucketName = %q, want env value", cfg.BucketName)
	}
	if cfg.AccessKeyID != dummyAccess || cfg.AccountID != dummyAccount {
		t.Errorf("non-overridden fields = %s, want file values", cfg.String())
	}
}

func TestEnvAliasBucketAndMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "does-not-exist.env")
	lookup := mapLookup(map[string]string{
		"R2_ACCESS_KEY_ID":     dummyAccess,
		"R2_SECRET_ACCESS_KEY": dummySecret,
		"R2_BUGET_NAME":        dummyBucket,
		"ACCOUNT_ID":           dummyAccount,
	})
	cfg, err := LoadWithLookup(path, lookup)
	if err != nil {
		t.Fatalf("LoadWithLookup: %v", err)
	}
	if cfg.BucketName != dummyBucket {
		t.Errorf("BucketName = %q, want %q via alias", cfg.BucketName, dummyBucket)
	}
}

func TestMissingKeysErrorNamesOnly(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    []string
	}{
		{
			name: "missing account while secret present",
			content: strings.Join([]string{
				"R2_ACCESS_KEY_ID=" + dummyAccess,
				"R2_SECRET_ACCESS_KEY=" + dummySecret,
				"R2_BUCKET_NAME=" + dummyBucket,
				"",
			}, "\n"),
			want: []string{"ACCOUNT_ID"},
		},
		{
			name: "missing bucket under both spellings",
			content: strings.Join([]string{
				"R2_ACCESS_KEY_ID=" + dummyAccess,
				"R2_SECRET_ACCESS_KEY=" + dummySecret,
				"ACCOUNT_ID=" + dummyAccount,
				"",
			}, "\n"),
			want: []string{"R2_BUCKET_NAME"},
		},
		{
			name: "empty value counts as missing",
			content: strings.Join([]string{
				"R2_ACCESS_KEY_ID=",
				"R2_SECRET_ACCESS_KEY=" + dummySecret,
				"R2_BUGET_NAME=" + dummyBucket,
				"ACCOUNT_ID=" + dummyAccount,
				"",
			}, "\n"),
			want: []string{"R2_ACCESS_KEY_ID"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := writeEnv(t, tc.content)
			cfg, err := LoadWithLookup(path, emptyLookup)
			if err == nil {
				t.Fatalf("expected error, got cfg %s", cfg.String())
			}
			for _, key := range tc.want {
				if !strings.Contains(err.Error(), key) {
					t.Errorf("error %q does not name missing key %q", err.Error(), key)
				}
			}
			assertNoSecrets(t, err.Error())
			if strings.Contains(err.Error(), dummyBucket) || strings.Contains(err.Error(), dummyAccount) {
				t.Errorf("error leaks a configured value: %q", err.Error())
			}
		})
	}
}

func TestMissingFileAndEnvNamesAllKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "does-not-exist.env")
	_, err := LoadWithLookup(path, emptyLookup)
	if err == nil {
		t.Fatal("expected error for missing configuration")
	}
	for _, key := range []string{"R2_ACCESS_KEY_ID", "R2_SECRET_ACCESS_KEY", "R2_BUCKET_NAME", "ACCOUNT_ID"} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("error %q does not name missing key %q", err.Error(), key)
		}
	}
}

func TestParseQuotedExportAndComments(t *testing.T) {
	content := strings.Join([]string{
		"# a comment",
		"",
		"export R2_ACCESS_KEY_ID=\"" + dummyAccess + "\"",
		"R2_SECRET_ACCESS_KEY='" + dummySecret + "'",
		"R2_BUGET_NAME = " + dummyBucket + " ",
		"ACCOUNT_ID=" + dummyAccount,
		"",
	}, "\n")
	path := writeEnv(t, content)
	cfg, err := LoadWithLookup(path, emptyLookup)
	if err != nil {
		t.Fatalf("LoadWithLookup: %v", err)
	}
	if cfg.AccessKeyID != dummyAccess || cfg.SecretAccessKey != dummySecret || cfg.BucketName != dummyBucket || cfg.AccountID != dummyAccount {
		t.Errorf("parsed config mismatch: %s", cfg.String())
	}
}

func TestDefaultRootsData(t *testing.T) {
	home := filepath.Join("home", "testuser")
	roots := RootsForHome(home)
	if len(roots) != 2 {
		t.Fatalf("RootsForHome returned %d roots, want 2", len(roots))
	}

	skills := roots[0]
	if skills.Name != "skills" {
		t.Errorf("roots[0].Name = %q, want %q", skills.Name, "skills")
	}
	if skills.RemotePrefix != "Skills/" {
		t.Errorf("skills.RemotePrefix = %q, want %q", skills.RemotePrefix, "Skills/")
	}
	if len(skills.Include) != 0 {
		t.Errorf("skills.Include = %v, want empty (whole folder)", skills.Include)
	}
	if want := filepath.Join(home, ".agents", "skills"); skills.LocalPath != want {
		t.Errorf("skills.LocalPath = %q, want %q", skills.LocalPath, want)
	}

	cfgRoot := roots[1]
	if cfgRoot.Name != "config" {
		t.Errorf("roots[1].Name = %q, want %q", cfgRoot.Name, "config")
	}
	if cfgRoot.RemotePrefix != "Config/" {
		t.Errorf("config.RemotePrefix = %q, want %q", cfgRoot.RemotePrefix, "Config/")
	}
	wantInclude := []string{"AGENTS.md", "opencode.jsonc"}
	if len(cfgRoot.Include) != len(wantInclude) {
		t.Fatalf("config.Include = %v, want %v", cfgRoot.Include, wantInclude)
	}
	for i, name := range wantInclude {
		if cfgRoot.Include[i] != name {
			t.Errorf("config.Include[%d] = %q, want %q", i, cfgRoot.Include[i], name)
		}
	}
	if want := filepath.Join(home, ".config", "opencode"); cfgRoot.LocalPath != want {
		t.Errorf("config.LocalPath = %q, want %q", cfgRoot.LocalPath, want)
	}

	roots, err := DefaultRoots()
	if err != nil {
		t.Fatalf("DefaultRoots: %v", err)
	}
	if len(roots) != 2 || roots[0].RemotePrefix != "Skills/" || roots[1].RemotePrefix != "Config/" {
		t.Errorf("DefaultRoots prefixes mismatch: %+v", roots)
	}
}

func TestFindFileInWorkingDirectory(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("custom: []\n"), 0600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	t.Chdir(dir)
	if got := FindFile("config.yaml"); got != "config.yaml" {
		t.Errorf("FindFile cwd hit = %q, want %q", got, "config.yaml")
	}
}

func TestFindFileFallbackReturnsWorkingDirName(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	// The exe-directory hit case is not exercised here: the test binary
	// location is not controllable from the test, so only the cwd-hit and
	// fallback branches are verified.
	got := FindFile("config.yaml")
	if got != "config.yaml" {
		t.Errorf("FindFile fallback = %q, want cwd name %q", got, "config.yaml")
	}
	if _, err := os.Stat(got); !os.IsNotExist(err) {
		t.Errorf("fallback %q unexpectedly stat-able from empty cwd: %v", got, err)
	}
}

func TestDefaultRootsPullLocalPathEmpty(t *testing.T) {
	roots := RootsForHome(filepath.Join("home", "testuser"))
	for _, r := range roots {
		if r.PullLocalPath != "" {
			t.Errorf("root %q PullLocalPath = %q, want empty (uses LocalPath)", r.Name, r.PullLocalPath)
		}
	}
}
