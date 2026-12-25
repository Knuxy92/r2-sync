// Package customcfg loads user-defined custom sync roots from config.yaml.
package customcfg

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"r2-sync/internal/config"
)

// File is the top-level structure of config.yaml.
type File struct {
	Custom []Entry       `yaml:"custom"`
	Share  *ShareSection `yaml:"share"`
}

// ShareSection is the share: section of config.yaml.
type ShareSection struct {
	Exclude map[string]bool `yaml:"exclude"`
}

// ShareRules lists the canonical share.exclude rule names, in order.
var ShareRules = []string{"envFiles", "secretKeys", "vcs", "nodeModules", "buildOutputs", "pythonCache", "osJunk", "logsTemp"}

// SharePolicy is the resolved share.exclude policy.
type SharePolicy struct {
	Exclude map[string]bool
}

// Excluded reports whether rule is excluded. Rules absent from the
// map are not excluded.
func (p SharePolicy) Excluded(rule string) bool {
	return p.Exclude[rule]
}

// ResolveShare resolves f.Share into a SharePolicy. Every rule defaults
// to excluded; rules named in share.exclude use the configured value.
// Rule names match case-insensitively. envFiles and secretKeys are hard
// security rules: always excluded, cannot be disabled via config.
func ResolveShare(f *File) (SharePolicy, error) {
	exclude := make(map[string]bool, len(ShareRules))
	for _, rule := range ShareRules {
		exclude[rule] = true
	}
	if f == nil || f.Share == nil || len(f.Share.Exclude) == 0 {
		return SharePolicy{Exclude: exclude}, nil
	}
	known := make(map[string]string, len(ShareRules))
	for _, rule := range ShareRules {
		known[strings.ToLower(rule)] = rule
	}
	names := make([]string, 0, len(f.Share.Exclude))
	for name := range f.Share.Exclude {
		names = append(names, name)
	}
	sort.Strings(names)
	normalized := make(map[string]bool, len(names))
	var unknown []string
	for _, name := range names {
		lower := strings.ToLower(name)
		if canonical, ok := known[lower]; ok {
			normalized[canonical] = f.Share.Exclude[name]
		} else {
			unknown = append(unknown, lower)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return SharePolicy{}, fmt.Errorf("unknown share exclude rule %q", unknown[0])
	}
	for _, rule := range ShareRules {
		if v, ok := normalized[rule]; ok {
			exclude[rule] = v
		}
	}
	// Hard security rule: envFiles/secretKeys cannot be disabled via config.
	exclude["envFiles"] = true
	exclude["secretKeys"] = true
	return SharePolicy{Exclude: exclude}, nil
}

// Entry is one custom root as written in config.yaml.
type Entry struct {
	Title  string `yaml:"title"`
	Des    string `yaml:"des"`
	Config struct {
		PathTarget string `yaml:"pathTarget"`
		PullPath   string `yaml:"pullPath"`
	} `yaml:"config"`
}

// ResolvedEntry is one Entry after validation. Root is nil when the entry
// is disabled; DisabledReason explains why (English, shown on Home later).
// Note carries a warning for enabled entries, e.g. a defaulted pullPath.
type ResolvedEntry struct {
	Title          string
	Des            string
	Root           *config.Root
	DisabledReason string
	Note           string
	DisplayPath    string
}

// Load reads and parses the config file at path. A missing or empty file
// yields an empty File and no error; unknown fields are an error (the yaml
// decoder names the field). A read or parse failure yields an error naming
// the path and the cause, without dumping the file contents.
func Load(path string) (*File, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &File{}, nil
		}
		return nil, fmt.Errorf("read custom config %q: %w", path, err)
	}
	defer f.Close()
	var out File
	dec := yaml.NewDecoder(f)
	dec.KnownFields(true)
	if err := dec.Decode(&out); err != nil {
		if err == io.EOF {
			return &File{}, nil
		}
		return nil, fmt.Errorf("parse custom config %q: %w", path, err)
	}
	return &out, nil
}

// Resolve validates each entry in file order and turns enabled entries
// into sync roots. Disabled entries get a nil Root and a DisabledReason.
// A title is reserved only once an entry is enabled, so a disabled entry
// does not block a later enabled entry with the same title.
func Resolve(f *File, home string, builtinTitles []string) []ResolvedEntry {
	if f == nil {
		return nil
	}
	seen := make(map[string]bool, len(builtinTitles)+len(f.Custom))
	for _, t := range builtinTitles {
		seen[strings.ToLower(strings.TrimSpace(t))] = true
	}
	var out []ResolvedEntry
	for _, e := range f.Custom {
		title := strings.TrimSpace(e.Title)
		res := ResolvedEntry{Des: e.Des}
		switch {
		case title == "":
			res.Title = "(unnamed)"
			res.DisabledReason = "title not set — cannot open"
			res.DisplayPath = "(no path set)"
			out = append(out, res)
			continue
		case title == "." || title == ".." || strings.ContainsAny(title, "/\\:"):
			res.Title = title
			res.DisabledReason = "invalid title — cannot open"
			res.DisplayPath = "(no path set)"
			out = append(out, res)
			continue
		case seen[strings.ToLower(title)]:
			res.Title = title
			res.DisabledReason = "duplicate title — cannot open"
			res.DisplayPath = "(no path set)"
			out = append(out, res)
			continue
		}
		res.Title = title
		pathTarget := strings.TrimSpace(e.Config.PathTarget)
		if pathTarget == "" {
			res.DisabledReason = "PathTarget not set — cannot open"
			res.DisplayPath = "(no path set)"
			out = append(out, res)
			continue
		}
		expanded := expandHome(pathTarget, home)
		if escapesHome(pathTarget, expanded, home) {
			res.DisabledReason = fmt.Sprintf("path escapes home: %s", pathTarget)
			res.DisplayPath = pathTarget
			out = append(out, res)
			continue
		}
		info, err := os.Stat(expanded)
		if err != nil {
			res.DisabledReason = fmt.Sprintf("pathTarget not found: %s", pathTarget)
			res.DisplayPath = pathTarget
			out = append(out, res)
			continue
		}
		if !info.IsDir() {
			res.DisabledReason = fmt.Sprintf("pathTarget is not a directory: %s", pathTarget)
			res.DisplayPath = pathTarget
			out = append(out, res)
			continue
		}
		res.DisplayPath = expanded
		pullPath := strings.TrimSpace(e.Config.PullPath)
		var dest string
		if pullPath != "" {
			pullExpanded := expandHome(pullPath, home)
			if escapesHome(pullPath, pullExpanded, home) {
				res.DisabledReason = fmt.Sprintf("path escapes home: %s", pullPath)
				out = append(out, res)
				continue
			}
			if pinfo, perr := os.Stat(pullExpanded); perr == nil && !pinfo.IsDir() {
				res.DisabledReason = fmt.Sprintf("pullPath is not a directory: %s", pullPath)
				out = append(out, res)
				continue
			}
			dest = pullExpanded
		} else {
			dest = filepath.Join(home, title)
			res.Note = fmt.Sprintf("pullPath not set — using ~/%s", title)
		}
		res.Root = &config.Root{
			Name:          title,
			LocalPath:     expanded,
			RemotePrefix:  title + "/",
			PullLocalPath: dest,
		}
		seen[strings.ToLower(title)] = true
		out = append(out, res)
	}
	return out
}

// escapesHome reports whether a tilde-expanded path escapes home after
// cleaning. Only values expanded from "~", "~/" or "~\" are checked;
// other values are taken as the user wrote them.
func escapesHome(original, expanded, home string) bool {
	if home == "" {
		return false
	}
	if original != "~" && !strings.HasPrefix(original, "~/") && !strings.HasPrefix(original, "~\\") {
		return false
	}
	cleanHome := filepath.Clean(home)
	cleanExpanded := filepath.Clean(expanded)
	if strings.EqualFold(cleanExpanded, cleanHome) {
		return false
	}
	prefix := cleanHome
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	if len(cleanExpanded) < len(prefix) {
		return true
	}
	return !strings.EqualFold(cleanExpanded[:len(prefix)], prefix)
}

// expandHome expands a leading "~" or "~/" / "~\" prefix against home.
// Other forms such as "~user" are left unchanged.
func expandHome(p string, home string) string {
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, "~\\") {
		return filepath.Join(home, p[2:])
	}
	return p
}
