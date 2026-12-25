// Package customcfg loads user-defined custom sync roots from config.yaml.
package customcfg

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"storage-cf/internal/config"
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
// envFiles and secretKeys are hard security rules: always excluded,
// cannot be disabled via config.
func ResolveShare(f *File) (SharePolicy, error) {
	exclude := make(map[string]bool, len(ShareRules))
	for _, rule := range ShareRules {
		exclude[rule] = true
	}
	if f == nil || f.Share == nil || len(f.Share.Exclude) == 0 {
		return SharePolicy{Exclude: exclude}, nil
	}
	known := make(map[string]bool, len(ShareRules))
	for _, rule := range ShareRules {
		known[rule] = true
	}
	var unknown []string
	for name := range f.Share.Exclude {
		if !known[name] {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return SharePolicy{}, fmt.Errorf("unknown share exclude rule %q", unknown[0])
	}
	for _, rule := range ShareRules {
		if v, ok := f.Share.Exclude[rule]; ok {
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

// Load reads and parses the config file at path. A missing file yields an
// empty File and no error; a read or parse failure yields an error naming
// the path and the cause, without dumping the file contents.
func Load(path string) (*File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &File{}, nil
		}
		return nil, fmt.Errorf("read custom config %q: %w", path, err)
	}
	var f File
	if err := yaml.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("parse custom config %q: %w", path, err)
	}
	return &f, nil
}

// Resolve validates each entry in file order and turns enabled entries
// into sync roots. Disabled entries get a nil Root and a DisabledReason.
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
		case strings.ContainsAny(title, "/\\:"):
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
		seen[strings.ToLower(title)] = true
		res.Title = title
		pathTarget := strings.TrimSpace(e.Config.PathTarget)
		if pathTarget == "" {
			res.DisabledReason = "PathTarget not set — cannot open"
			res.DisplayPath = "(no path set)"
			out = append(out, res)
			continue
		}
		expanded := expandHome(pathTarget, home)
		info, err := os.Stat(expanded)
		if err != nil || !info.IsDir() {
			res.DisabledReason = fmt.Sprintf("pathTarget not found: %s", pathTarget)
			res.DisplayPath = pathTarget
			out = append(out, res)
			continue
		}
		res.DisplayPath = expanded
		pullPath := strings.TrimSpace(e.Config.PullPath)
		var dest string
		if pullPath != "" {
			dest = expandHome(pullPath, home)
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
		out = append(out, res)
	}
	return out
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
