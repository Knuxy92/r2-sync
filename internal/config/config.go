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

	var missing []string
	if cfg.AccessKeyID == "" {
		missing = append(missing, KeyAccessKeyID)
	}
	if cfg.SecretAccessKey == "" {
		missing = append(missing, KeySecretAccessKey)
	}
	if cfg.BucketName == "" {
		missing = append(missing, KeyBucketName)
	}
	if cfg.AccountID == "" {
		missing = append(missing, KeyAccountID)
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("missing required config keys: %s", strings.Join(missing, ", "))
	}
	return cfg, nil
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
