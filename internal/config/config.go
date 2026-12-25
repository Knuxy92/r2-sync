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
// (never the value itself). Unknown keys always pass. WriteEnvFile applies
// it to every non-empty managed value it writes.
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
		if v, ok := lookup(key); ok {
			if trimmed := strings.TrimSpace(v); trimmed != "" {
				return trimmed
			}
		}
		return fileValues[key]
	}

	bucket := ""
	for _, key := range []string{KeyBucketName, keyBucketNameAlias} {
		if v, ok := lookup(key); ok {
			if trimmed := strings.TrimSpace(v); trimmed != "" {
				bucket = trimmed
				break
			}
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
// only, trimmed and validated) as KEY=value lines in canonical order to
// path. Unknown KEY=VALUE pairs already in the file (not one of the four
// standard keys, not comments) are preserved after the managed keys in
// their original order. The file is replaced atomically via a temp file
// in the same directory: sync, chmod 0600, then rename. An error naming
// only the key is returned for invalid values; values are never dumped.
func WriteEnvFile(path string, values map[string]string) error {
	if path == "" {
		return fmt.Errorf("env file path is empty")
	}
	managed := make([]envPair, 0, len(standardKeys))
	for _, key := range standardKeys {
		raw, ok := values[key]
		if !ok {
			continue
		}
		if strings.ContainsAny(raw, "\r\n") {
			return fmt.Errorf("%s: value contains a newline", key)
		}
		val := strings.TrimSpace(raw)
		if val == "" {
			continue
		}
		if msg := ValidateValue(key, val); msg != "" {
			return fmt.Errorf("%s: %s", key, msg)
		}
		managed = append(managed, envPair{key: key, val: val})
	}
	pairs, exists, err := readDotEnvPairs(path)
	if err != nil {
		return err
	}
	preserved := make([]string, 0)
	for _, p := range pairs {
		if isStandardKey(p.key) {
			continue
		}
		preserved = append(preserved, p.raw)
	}
	if len(managed) == 0 && len(preserved) == 0 && !exists {
		return fmt.Errorf("nothing to write: no values and no existing env file %q", path)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".env.tmp-*")
	if err != nil {
		return fmt.Errorf("create temp env file: %w", err)
	}
	tmpName := tmp.Name()
	fail := func(err error) error {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	for _, p := range managed {
		if _, err := fmt.Fprintf(tmp, "%s=%s\n", p.key, p.val); err != nil {
			return fail(fmt.Errorf("write env file: %w", err))
		}
	}
	for _, raw := range preserved {
		if _, err := fmt.Fprintf(tmp, "%s\n", raw); err != nil {
			return fail(fmt.Errorf("write env file: %w", err))
		}
	}
	if err := tmp.Sync(); err != nil {
		return fail(fmt.Errorf("sync env file: %w", err))
	}
	// 0600 is explicit even though CreateTemp already uses it on Unix.
	// On Windows POSIX permission bits have limited effect (not ACLs).
	if err := tmp.Chmod(0600); err != nil {
		return fail(fmt.Errorf("chmod env file: %w", err))
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("close env file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("rename env file: %w", err)
	}
	return nil
}

type envPair struct {
	key string
	val string
	// raw is the comment-stripped KEY=VALUE text, for verbatim preserve.
	raw string
}

func isStandardKey(key string) bool {
	for _, k := range standardKeys {
		if k == key {
			return true
		}
	}
	return false
}

// readDotEnv parses a simple KEY=VALUE .env file. Blank lines and comments
// are ignored, an optional "export" prefix followed by space/tab is
// allowed, matching single or double quotes around a value are stripped,
// a leading BOM is removed, and an inline comment starting at " #" or a
// tab-# outside quotes is discarded. A duplicate key whose later value is
// empty does not overwrite an earlier non-empty value.
func readDotEnv(path string) (map[string]string, error) {
	pairs, _, err := readDotEnvPairs(path)
	if err != nil {
		return nil, err
	}
	values := make(map[string]string)
	for _, p := range pairs {
		if p.val == "" {
			if existing, ok := values[p.key]; ok && existing != "" {
				continue
			}
		}
		values[p.key] = p.val
	}
	return values, nil
}

// readDotEnvPairs returns the parsed pairs in file order and whether the
// file existed. A missing file yields no pairs and exists=false.
func readDotEnvPairs(path string) ([]envPair, bool, error) {
	if path == "" {
		return nil, false, nil
	}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("open env file: %w", err)
	}
	defer f.Close()

	var pairs []envPair
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	lineNo := 0
	first := true
	for scanner.Scan() {
		lineNo++
		text := scanner.Text()
		isFirst := first
		first = false
		if isFirst {
			text = strings.TrimPrefix(text, "\ufeff")
		}
		line := strings.TrimSpace(text)
		if isFirst {
			line = strings.TrimPrefix(line, "\ufeff")
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export") && len(line) > len("export") && (line[len("export")] == ' ' || line[len("export")] == '\t') {
			line = strings.TrimLeft(line[len("export"):], " \t")
		}
		key, _, found := strings.Cut(line, "=")
		if !found {
			continue
		}
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		idx := strings.Index(line, "=")
		valPart := strings.TrimSpace(stripInlineComment(line[idx+1:]))
		val := valPart
		if len(val) >= 2 {
			firstCh, lastCh := val[0], val[len(val)-1]
			if (firstCh == '"' && lastCh == '"') || (firstCh == '\'' && lastCh == '\'') {
				val = val[1 : len(val)-1]
			}
		}
		raw := strings.TrimSpace(line[:idx+1] + valPart)
		pairs = append(pairs, envPair{key: key, val: val, raw: raw})
	}
	if err := scanner.Err(); err != nil {
		return nil, false, fmt.Errorf("line %d: %w", lineNo+1, err)
	}
	return pairs, true, nil
}

// stripInlineComment cuts s at the first " #" or tab-# that lies outside
// single and double quotes. A # inside quotes is kept verbatim.
func stripInlineComment(s string) string {
	inSingle, inDouble := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case inDouble:
			if c == '\\' {
				i++
				continue
			}
			if c == '"' {
				inDouble = false
			}
		case inSingle:
			if c == '\'' {
				inSingle = false
			}
		case c == '"':
			inDouble = true
		case c == '\'':
			inSingle = true
		case c == '#' && i > 0 && (s[i-1] == ' ' || s[i-1] == '\t'):
			return s[:i]
		}
	}
	return s
}
