// Package config loads application settings and defines the default sync roots.
package config

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Canonical .env / environment key names. The bucket key also accepts the
// legacy misspelling R2_BUGET_NAME (see LoadWithLookup).
const (
	KeyAccessKeyID     = "R2_ACCESS_KEY_ID"
	KeySecretAccessKey = "R2_SECRET_ACCESS_KEY"
	KeyBucketName      = "R2_BUCKET_NAME"
	keyBucketNameAlias = "R2_BUGET_NAME"
	KeyAccountID       = "ACCOUNT_ID"
)

var standardKeys = []string{
	KeyAccessKeyID,
	KeySecretAccessKey,
	KeyBucketName,
	KeyAccountID,
}

// Config holds validated settings needed to talk to Cloudflare R2.
// The secret fields must never be printed; see String.
type Config struct {
	AccessKeyID     string
	SecretAccessKey string
	BucketName      string
	AccountID       string
}

// String returns a redacted representation safe to log: the access key and
// secret are never included.
func (c *Config) String() string {
	if c == nil {
		return "<nil>"
	}
	return fmt.Sprintf("Config{BucketName:%q AccountID:%q AccessKeyID:<redacted> SecretAccessKey:<redacted>}", c.BucketName, c.AccountID)
}

// Endpoint returns the R2 S3-compatible endpoint for the configured account.
func (c *Config) Endpoint() string {
	if c == nil || c.AccountID == "" {
		return ""
	}
	return "https://" + c.AccountID + ".r2.cloudflarestorage.com"
}

// Missing returns the canonical names of required keys whose values are
// empty, in canonical order. A nil Config reports every key as missing.
func (c *Config) Missing() []string {
	if c == nil {
		return append([]string(nil), standardKeys...)
	}
	values := map[string]string{
		KeyAccessKeyID:     c.AccessKeyID,
		KeySecretAccessKey: c.SecretAccessKey,
		KeyBucketName:      c.BucketName,
		KeyAccountID:       c.AccountID,
	}
	var missing []string
	for _, key := range standardKeys {
		if values[key] == "" {
			missing = append(missing, key)
		}
	}
	return missing
}

// ValidateValue checks a single setup value for key and returns "" when
// it is acceptable, otherwise a short error message naming the problem
// (never the value itself). Unknown keys always pass. This is a UI/backend
// layer check only; WriteEnvFile keeps its own empty/newline checks.
func ValidateValue(key, value string) string {
	trimmed := strings.TrimSpace(value)
	switch key {
	case KeyAccessKeyID, KeySecretAccessKey:
		if trimmed == "" {
			return "must not be empty"
		}
		if strings.ContainsAny(trimmed, " \t") {
			return "must not contain spaces"
		}
	case KeyAccountID:
		if trimmed == "" {
			return "must not be empty"
		}
		if len(trimmed) != 32 {
			return "must be 32 hex characters"
		}
		for _, r := range trimmed {
			isHex := (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')
			if !isHex {
				return "must be 32 hex characters"
			}
		}
	case KeyBucketName, keyBucketNameAlias:
		if trimmed == "" {
			return "must not be empty"
		}
		if len(trimmed) < 3 || len(trimmed) > 63 {
			return "must be 3-63 characters"
		}
		if strings.ContainsAny(trimmed, " \t/\\") {
			return "must not contain spaces or slashes"
		}
	}
	return ""
}

// Root is one default sync root: a local folder mapped to a remote prefix.
// Include lists the only files synced when non-empty; empty means all files.
type Root struct {
	Name         string
	LocalPath    string
	RemotePrefix string
	Include      []string
	// PullLocalPath is the local destination used by Pull when set; empty means LocalPath.
	PullLocalPath string
}

// RootsForHome returns the default roots under the given home directory.
func RootsForHome(homeDir string) []Root {
	return []Root{
		{
			Name:         "skills",
			LocalPath:    filepath.Join(homeDir, ".agents", "skills"),
			RemotePrefix: "Skills/",
		},
		{
			Name:         "config",
			LocalPath:    filepath.Join(homeDir, ".config", "opencode"),
			RemotePrefix: "Config/",
			Include:      []string{"AGENTS.md", "opencode.jsonc"},
		},
	}
}

// DefaultRoots returns the default roots under the current user's home.
func DefaultRoots() ([]Root, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("determine home directory: %w", err)
	}
	return RootsForHome(homeDir), nil
}

// FindFile returns name in the working directory when a file with that name
// exists there, else the same name next to the executable when present
// there, else name in the working directory (callers such as Load tolerate
// a missing file).
func FindFile(name string) string {
	if _, err := os.Stat(name); err == nil {
		return name
	}
	exe, err := os.Executable()
	if err != nil {
		return name
	}
	candidate := filepath.Join(filepath.Dir(exe), name)
	if _, err := os.Stat(candidate); err == nil {
		return candidate
	}
	return name
}

// Load reads settings from the .env file at path, with real environment
// variables taking precedence over file values.
func Load(path string) (*Config, error) {
	return LoadWithLookup(path, os.LookupEnv)
}

// LoadWithLookup is Load with an injectable environment lookup, for tests.
// A missing .env file is treated as empty, so env-only configuration works.
// The bucket accepts R2_BUCKET_NAME and its alias R2_BUGET_NAME; lookup
// order is env canonical, env alias, file canonical, file alias.
// On validation failure the error names only the missing keys, never values.
func LoadWithLookup(path string, lookup func(string) (string, bool)) (*Config, error) {
	cfg, err := loadMerged(path, lookup)
	if err != nil {
		return nil, err
	}
	if missing := cfg.Missing(); len(missing) > 0 {
		return nil, fmt.Errorf("missing required config keys: %s", strings.Join(missing, ", "))
	}
	return cfg, nil
}

// LoadPartialWithLookup is like LoadWithLookup but returns the merged
// config with whatever values are present instead of failing on missing
// keys; empty fields name the missing keys via (*Config).Missing. It
// still fails when the env file cannot be read or parsed. LoadWithLookup
// keeps its original behavior (nil config plus a missing-keys error).
func LoadPartialWithLookup(path string, lookup func(string) (string, bool)) (*Config, error) {
	return loadMerged(path, lookup)
}

// LoadPartial is LoadPartialWithLookup with the real environment lookup.
func LoadPartial(path string) (*Config, error) {
	return LoadPartialWithLookup(path, os.LookupEnv)
}

func loadMerged(path string, lookup func(string) (string, bool)) (*Config, error) {
	if lookup == nil {
		lookup = func(string) (string, bool) { return "", false }
	}
	fileValues, err := readDotEnv(path)
	if err != nil {
		return nil, err
	}

	value := func(key string) string {
		if v, ok := lookup(key); ok && v != "" {
			return v
		}
		return fileValues[key]
	}

	bucket := ""
	for _, key := range []string{KeyBucketName, keyBucketNameAlias} {
		if v, ok := lookup(key); ok && v != "" {
			bucket = v
			break
		}
	}
	if bucket == "" {
		if v := fileValues[KeyBucketName]; v != "" {
			bucket = v
		} else {
			bucket = fileValues[keyBucketNameAlias]
		}
	}

	cfg := &Config{
		AccessKeyID:     value(KeyAccessKeyID),
		SecretAccessKey: value(KeySecretAccessKey),
		BucketName:      bucket,
		AccountID:       value(KeyAccountID),
	}

	return cfg, nil
}

// WriteEnvFile writes the standard keys present in values (non-empty
// only) as KEY=value lines in canonical order to path, creating the file
// with 0600 permissions. A value containing a newline is rejected by key
// name; errors never include values.
func WriteEnvFile(path string, values map[string]string) error {
	for key, val := range values {
		if strings.ContainsAny(val, "\r\n") {
			return fmt.Errorf("value for %s contains a newline", key)
		}
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return fmt.Errorf("open env file for writing: %w", err)
	}
	for _, key := range standardKeys {
		val, ok := values[key]
		if !ok || val == "" {
			continue
		}
		if _, err := fmt.Fprintf(f, "%s=%s\n", key, val); err != nil {
			_ = f.Close()
			return fmt.Errorf("write env file: %w", err)
		}
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close env file: %w", err)
	}
	return nil
}

// readDotEnv parses a simple KEY=VALUE .env file. Blank lines and comments
// are ignored, an optional "export " prefix is allowed, and matching single
// or double quotes around a value are stripped.
func readDotEnv(path string) (map[string]string, error) {
	values := make(map[string]string)
	if path == "" {
		return values, nil
	}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return values, nil
		}
		return nil, fmt.Errorf("open env file: %w", err)
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		key, val, found := strings.Cut(line, "=")
		if !found {
			continue
		}
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		val = strings.TrimSpace(val)
		if len(val) >= 2 {
			first, last := val[0], val[len(val)-1]
			if (first == '"' && last == '"') || (first == '\'' && last == '\'') {
				val = val[1 : len(val)-1]
			}
		}
		values[key] = val
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read env file: %w", err)
	}
	return values, nil
}
