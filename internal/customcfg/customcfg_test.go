package customcfg

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeEntry(title, des, pathTarget, pullPath string) Entry {
	e := Entry{Title: title, Des: des}
	e.Config.PathTarget = pathTarget
	e.Config.PullPath = pullPath
	return e
}

func writeYAML(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatalf("write config fixture: %v", err)
	}
	return path
}

func mustMkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
}

func TestLoadMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	f, err := Load(path)
	if err != nil {
		t.Fatalf("Load missing: %v", err)
	}
	if f == nil {
		t.Fatal("Load missing returned nil File")
	}
	if len(f.Custom) != 0 {
		t.Errorf("Custom = %+v, want empty", f.Custom)
	}
}

func TestLoadInvalidYAML(t *testing.T) {
	path := writeYAML(t, "custom:\n  - title: [unclosed\n")
	_, err := Load(path)
	if err == nil {
		t.Fatal("Load invalid YAML: want error, got nil")
	}
	if !strings.Contains(err.Error(), "config.yaml") {
		t.Errorf("error %q does not name the config path", err.Error())
	}
}

func TestResolveValidFullFromYAML(t *testing.T) {
	home := t.TempDir()
	target := filepath.Join(home, "Projects")
	mustMkdir(t, target)
	content := "custom:\n  - title: Projects\n    des: My project files\n    config:\n      pathTarget: " + filepath.ToSlash(target) + "\n      pullPath: ~/dev/Projects\n"
	path := writeYAML(t, content)
	f, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(f.Custom) != 1 {
		t.Fatalf("Custom = %+v, want 1 entry", f.Custom)
	}
	if got := f.Custom[0].Config.PathTarget; got != filepath.ToSlash(target) {
		t.Fatalf("Config.PathTarget = %q, want %q (pathTarget key must map)", got, filepath.ToSlash(target))
	}
	if got := f.Custom[0].Config.PullPath; got != "~/dev/Projects" {
		t.Fatalf("Config.PullPath = %q, want ~/dev/Projects (pullPath key must map)", got)
	}
	resolved := Resolve(f, home, []string{"Skills", "Config"})
	if len(resolved) != 1 {
		t.Fatalf("resolved = %+v, want 1 entry", resolved)
	}
	r := resolved[0]
	if r.Title != "Projects" || r.Des != "My project files" {
		t.Errorf("Title/Des = %q/%q, want Projects/My project files", r.Title, r.Des)
	}
	if r.DisabledReason != "" || r.Note != "" {
		t.Errorf("DisabledReason/Note = %q/%q, want both empty", r.DisabledReason, r.Note)
	}
	if r.Root == nil {
		t.Fatal("Root = nil, want enabled root")
	}
	if r.Root.Name != "Projects" {
		t.Errorf("Root.Name = %q, want Projects", r.Root.Name)
	}
	if r.Root.LocalPath != filepath.ToSlash(target) {
		t.Errorf("Root.LocalPath = %q, want %q", r.Root.LocalPath, filepath.ToSlash(target))
	}
	if r.Root.RemotePrefix != "Projects/" {
		t.Errorf("Root.RemotePrefix = %q, want Projects/", r.Root.RemotePrefix)
	}
	if want := filepath.Join(home, "dev", "Projects"); r.Root.PullLocalPath != want {
		t.Errorf("Root.PullLocalPath = %q, want %q", r.Root.PullLocalPath, want)
	}
}

func TestResolvePullPathEmptyDefaults(t *testing.T) {
	home := t.TempDir()
	target := filepath.Join(home, "src")
	mustMkdir(t, target)
	f := &File{Custom: []Entry{makeEntry("Projects", "d", filepath.ToSlash(target), "")}}
	resolved := Resolve(f, home, []string{"Skills", "Config"})
	if len(resolved) != 1 || resolved[0].Root == nil {
		t.Fatalf("resolved = %+v, want 1 enabled entry", resolved)
	}
	r := resolved[0]
	if want := filepath.Join(home, "Projects"); r.Root.PullLocalPath != want {
		t.Errorf("PullLocalPath = %q, want default %q", r.Root.PullLocalPath, want)
	}
	if want := "pullPath not set — using ~/Projects"; r.Note != want {
		t.Errorf("Note = %q, want %q", r.Note, want)
	}
}

func TestResolvePathTargetEmptyDisabled(t *testing.T) {
	home := t.TempDir()
	f := &File{Custom: []Entry{makeEntry("Projects", "d", "", "")}}
	resolved := Resolve(f, home, []string{"Skills", "Config"})
	if len(resolved) != 1 {
		t.Fatalf("resolved = %+v, want 1", resolved)
	}
	if resolved[0].Root != nil {
		t.Errorf("Root = %+v, want nil for disabled", resolved[0].Root)
	}
	if want := "PathTarget not set — cannot open"; resolved[0].DisabledReason != want {
		t.Errorf("DisabledReason = %q, want %q", resolved[0].DisabledReason, want)
	}
}

func TestResolvePathTargetNotFoundDisabled(t *testing.T) {
	home := t.TempDir()
	f := &File{Custom: []Entry{makeEntry("Projects", "d", "~/nope-missing-xyz", "~/pull")}}
	resolved := Resolve(f, home, []string{"Skills", "Config"})
	if len(resolved) != 1 || resolved[0].Root != nil {
		t.Fatalf("resolved = %+v, want 1 disabled", resolved)
	}
	want := "pathTarget not found: ~/nope-missing-xyz"
	if resolved[0].DisabledReason != want {
		t.Errorf("DisabledReason = %q, want %q", resolved[0].DisabledReason, want)
	}
}

func TestResolveEmptyTitleDisabled(t *testing.T) {
	home := t.TempDir()
	target := t.TempDir()
	f := &File{Custom: []Entry{makeEntry("   ", "d", filepath.ToSlash(target), "")}}
	resolved := Resolve(f, home, []string{"Skills", "Config"})
	if len(resolved) != 1 {
		t.Fatalf("resolved = %+v, want 1", resolved)
	}
	if resolved[0].Title != "(unnamed)" {
		t.Errorf("Title = %q, want (unnamed)", resolved[0].Title)
	}
	if want := "title not set — cannot open"; resolved[0].DisabledReason != want {
		t.Errorf("DisabledReason = %q, want %q", resolved[0].DisabledReason, want)
	}
	if resolved[0].Root != nil {
		t.Errorf("Root = %+v, want nil", resolved[0].Root)
	}
}

func TestResolveInvalidTitleDisabled(t *testing.T) {
	home := t.TempDir()
	target := t.TempDir()
	for _, title := range []string{"a/b", "a\\b", "a:b"} {
		f := &File{Custom: []Entry{makeEntry(title, "d", filepath.ToSlash(target), "")}}
		resolved := Resolve(f, home, []string{"Skills", "Config"})
		if len(resolved) != 1 || resolved[0].Root != nil {
			t.Fatalf("title %q: resolved = %+v, want 1 disabled", title, resolved)
		}
		if want := "invalid title — cannot open"; resolved[0].DisabledReason != want {
			t.Errorf("title %q: DisabledReason = %q, want %q", title, resolved[0].DisabledReason, want)
		}
	}
}

func TestResolveDuplicateBuiltinCaseInsensitive(t *testing.T) {
	home := t.TempDir()
	target := t.TempDir()
	f := &File{Custom: []Entry{makeEntry("skills", "d", filepath.ToSlash(target), "")}}
	resolved := Resolve(f, home, []string{"Skills", "Config"})
	if len(resolved) != 1 || resolved[0].Root != nil {
		t.Fatalf("resolved = %+v, want 1 disabled", resolved)
	}
	if want := "duplicate title — cannot open"; resolved[0].DisabledReason != want {
		t.Errorf("DisabledReason = %q, want %q", resolved[0].DisabledReason, want)
	}
}

func TestResolveDuplicateSelfDisabled(t *testing.T) {
	home := t.TempDir()
	target := t.TempDir()
	f := &File{Custom: []Entry{
		makeEntry("Projects", "first", filepath.ToSlash(target), "~/pull1"),
		makeEntry("projects", "second", filepath.ToSlash(target), "~/pull2"),
	}}
	resolved := Resolve(f, home, []string{"Skills", "Config"})
	if len(resolved) != 2 {
		t.Fatalf("resolved = %+v, want 2", resolved)
	}
	if resolved[0].Root == nil {
		t.Errorf("first entry disabled (%q), want enabled", resolved[0].DisabledReason)
	}
	if resolved[1].Root != nil {
		t.Errorf("second Root = %+v, want nil", resolved[1].Root)
	}
	if want := "duplicate title — cannot open"; resolved[1].DisabledReason != want {
		t.Errorf("second DisabledReason = %q, want %q", resolved[1].DisabledReason, want)
	}
}

func TestResolveExpandTilde(t *testing.T) {
	home := t.TempDir()
	mustMkdir(t, filepath.Join(home, "x"))
	f := &File{Custom: []Entry{
		makeEntry("HomeRoot", "d", "~", ""),
		makeEntry("XRoot", "d", "~/x", ""),
	}}
	resolved := Resolve(f, home, []string{"Skills", "Config"})
	if len(resolved) != 2 {
		t.Fatalf("resolved = %+v, want 2", resolved)
	}
	if resolved[0].Root == nil || resolved[0].Root.LocalPath != home {
		t.Errorf("~ entry = %+v, want LocalPath %q", resolved[0], home)
	}
	if want := filepath.Join(home, "x"); resolved[1].Root == nil || resolved[1].Root.LocalPath != want {
		t.Errorf("~/x entry = %+v, want LocalPath %q", resolved[1], want)
	}
}

func assertShareExcluded(t *testing.T, p SharePolicy, want map[string]bool) {
	t.Helper()
	for _, rule := range ShareRules {
		if got := p.Excluded(rule); got != want[rule] {
			t.Errorf("Excluded(%q) = %v, want %v", rule, got, want[rule])
		}
		if got := p.Exclude[rule]; got != want[rule] {
			t.Errorf("Exclude[%q] = %v, want %v", rule, got, want[rule])
		}
	}
}

func allShareRulesExcluded() map[string]bool {
	want := make(map[string]bool, len(ShareRules))
	for _, rule := range ShareRules {
		want[rule] = true
	}
	return want
}

func TestResolveShareNoSectionDefaultsAllExcluded(t *testing.T) {
	for name, f := range map[string]*File{
		"nil file":      nil,
		"empty file":    {},
		"share no excl": {Share: &ShareSection{}},
		"empty exclude": {Share: &ShareSection{Exclude: map[string]bool{}}},
	} {
		p, err := ResolveShare(f)
		if err != nil {
			t.Fatalf("%s: ResolveShare: %v", name, err)
		}
		assertShareExcluded(t, p, allShareRulesExcluded())
		if p.Excluded("notARule") {
			t.Errorf("%s: Excluded(unknown rule) = true, want false for rule absent from map", name)
		}
	}
}

func TestResolveShareDisableNodeModulesOnly(t *testing.T) {
	f := &File{Share: &ShareSection{Exclude: map[string]bool{"nodeModules": false}}}
	p, err := ResolveShare(f)
	if err != nil {
		t.Fatalf("ResolveShare: %v", err)
	}
	want := allShareRulesExcluded()
	want["nodeModules"] = false
	assertShareExcluded(t, p, want)
}

func TestResolveShareHardRulesLocked(t *testing.T) {
	f := &File{Share: &ShareSection{Exclude: map[string]bool{
		"envFiles":    false,
		"secretKeys":  false,
		"nodeModules": false,
	}}}
	p, err := ResolveShare(f)
	if err != nil {
		t.Fatalf("ResolveShare: %v", err)
	}
	want := allShareRulesExcluded()
	want["nodeModules"] = false
	assertShareExcluded(t, p, want)
	if !p.Excluded("envFiles") || !p.Excluded("secretKeys") {
		t.Errorf("Excluded(envFiles/secretKeys) = %v/%v, want true/true (hard rules)",
			p.Excluded("envFiles"), p.Excluded("secretKeys"))
	}
}

func TestResolveShareUnknownRuleError(t *testing.T) {
	f := &File{Share: &ShareSection{Exclude: map[string]bool{"bogusrule": false}}}
	_, err := ResolveShare(f)
	if err == nil {
		t.Fatal("ResolveShare unknown rule: want error, got nil")
	}
	if !strings.Contains(err.Error(), "bogusrule") {
		t.Errorf("error %q does not name unknown rule %q", err.Error(), "bogusrule")
	}
	// Deterministic: with several unknown rules, report the smallest name.
	f = &File{Share: &ShareSection{Exclude: map[string]bool{"zzzUnknown": true, "aaaunknown": true}}}
	_, err = ResolveShare(f)
	if err == nil {
		t.Fatal("ResolveShare unknown rules: want error, got nil")
	}
	if !strings.Contains(err.Error(), "aaaunknown") {
		t.Errorf("error %q does not name smallest unknown rule %q", err.Error(), "aaaunknown")
	}
}

func TestLoadShareExcludeFromYAML(t *testing.T) {
	content := "share:\n" +
		"  exclude:\n" +
		"    envFiles: true\n" +
		"    secretKeys: true\n" +
		"    vcs: false\n" +
		"    nodeModules: false\n" +
		"    buildOutputs: true\n" +
		"    pythonCache: false\n" +
		"    osJunk: true\n" +
		"    logsTemp: false\n"
	path := writeYAML(t, content)
	f, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if f.Share == nil {
		t.Fatal("Share = nil, want share section loaded")
	}
	p, err := ResolveShare(f)
	if err != nil {
		t.Fatalf("ResolveShare: %v", err)
	}
	assertShareExcluded(t, p, map[string]bool{
		"envFiles":     true,
		"secretKeys":   true,
		"vcs":          false,
		"nodeModules":  false,
		"buildOutputs": true,
		"pythonCache":  false,
		"osJunk":       true,
		"logsTemp":     false,
	})
}

func TestLoadCustomAndShareTogether(t *testing.T) {
	home := t.TempDir()
	target := filepath.Join(home, "Projects")
	mustMkdir(t, target)
	content := "custom:\n" +
		"  - title: Projects\n" +
		"    des: My project files\n" +
		"    config:\n" +
		"      pathTarget: " + filepath.ToSlash(target) + "\n" +
		"      pullPath: ~/dev/Projects\n" +
		"share:\n" +
		"  exclude:\n" +
		"    nodeModules: false\n" +
		"    buildOutputs: false\n" +
		"    envFiles: false\n"
	path := writeYAML(t, content)
	f, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(f.Custom) != 1 {
		t.Fatalf("Custom = %+v, want 1 entry", f.Custom)
	}
	resolved := Resolve(f, home, []string{"Skills", "Config"})
	if len(resolved) != 1 || resolved[0].Root == nil {
		t.Fatalf("resolved = %+v, want 1 enabled entry", resolved)
	}
	r := resolved[0]
	if r.Title != "Projects" || r.Des != "My project files" {
		t.Errorf("Title/Des = %q/%q, want Projects/My project files", r.Title, r.Des)
	}
	if r.Root.Name != "Projects" || r.Root.RemotePrefix != "Projects/" {
		t.Errorf("Root Name/RemotePrefix = %q/%q, want Projects/Projects/", r.Root.Name, r.Root.RemotePrefix)
	}
	if r.Root.LocalPath != filepath.ToSlash(target) {
		t.Errorf("Root.LocalPath = %q, want %q", r.Root.LocalPath, filepath.ToSlash(target))
	}
	if want := filepath.Join(home, "dev", "Projects"); r.Root.PullLocalPath != want {
		t.Errorf("Root.PullLocalPath = %q, want %q", r.Root.PullLocalPath, want)
	}
	p, err := ResolveShare(f)
	if err != nil {
		t.Fatalf("ResolveShare: %v", err)
	}
	want := allShareRulesExcluded()
	want["nodeModules"] = false
	want["buildOutputs"] = false
	assertShareExcluded(t, p, want)
}

func TestLoadTypoFieldError(t *testing.T) {
	path := writeYAML(t, "custom:\n  - titl: Projects\n")
	_, err := Load(path)
	if err == nil {
		t.Fatal("Load with typo field: want error, got nil")
	}
	if !strings.Contains(err.Error(), "titl") {
		t.Errorf("error %q does not name typo field titl", err.Error())
	}
	if !strings.Contains(err.Error(), "config.yaml") {
		t.Errorf("error %q does not name the config path", err.Error())
	}
}

func TestResolveShareCaseInsensitiveRule(t *testing.T) {
	f := &File{Share: &ShareSection{Exclude: map[string]bool{
		"NodeModules": false,
		"ENVFILES":    false,
	}}}
	p, err := ResolveShare(f)
	if err != nil {
		t.Fatalf("ResolveShare: %v", err)
	}
	if p.Excluded("nodeModules") {
		t.Errorf("Excluded(nodeModules) = true, want false (NodeModules matched case-insensitively)")
	}
	if !p.Excluded("envFiles") {
		t.Errorf("Excluded(envFiles) = false, want true (hard rule)")
	}
	_, err = ResolveShare(&File{Share: &ShareSection{Exclude: map[string]bool{"BogusRule": false}}})
	if err == nil {
		t.Fatal("ResolveShare unknown rule: want error, got nil")
	}
	if !strings.Contains(err.Error(), "bogusrule") {
		t.Errorf("error %q does not use lowercased unknown name bogusrule", err.Error())
	}
}

func TestResolveDotTitlesDisabled(t *testing.T) {
	home := t.TempDir()
	target := t.TempDir()
	for _, title := range []string{".", ".."} {
		f := &File{Custom: []Entry{makeEntry(title, "d", filepath.ToSlash(target), "")}}
		resolved := Resolve(f, home, []string{"Skills", "Config"})
		if len(resolved) != 1 || resolved[0].Root != nil {
			t.Fatalf("title %q: resolved = %+v, want 1 disabled", title, resolved)
		}
		if want := "invalid title — cannot open"; resolved[0].DisabledReason != want {
			t.Errorf("title %q: DisabledReason = %q, want %q", title, resolved[0].DisabledReason, want)
		}
	}
}

func TestResolvePathTargetFileNotDirectory(t *testing.T) {
	home := t.TempDir()
	filePath := filepath.Join(home, "file.txt")
	if err := os.WriteFile(filePath, []byte("x"), 0600); err != nil {
		t.Fatalf("write file fixture: %v", err)
	}
	f := &File{Custom: []Entry{makeEntry("Projects", "d", "~/file.txt", "")}}
	resolved := Resolve(f, home, []string{"Skills", "Config"})
	if len(resolved) != 1 || resolved[0].Root != nil {
		t.Fatalf("resolved = %+v, want 1 disabled", resolved)
	}
	if want := "pathTarget is not a directory: ~/file.txt"; resolved[0].DisabledReason != want {
		t.Errorf("DisabledReason = %q, want %q", resolved[0].DisabledReason, want)
	}
}

func TestResolvePullPathFileDisabled(t *testing.T) {
	home := t.TempDir()
	target := filepath.Join(home, "src")
	mustMkdir(t, target)
	filePath := filepath.Join(home, "pullfile.txt")
	if err := os.WriteFile(filePath, []byte("x"), 0600); err != nil {
		t.Fatalf("write file fixture: %v", err)
	}
	f := &File{Custom: []Entry{makeEntry("Projects", "d", "~/src", "~/pullfile.txt")}}
	resolved := Resolve(f, home, []string{"Skills", "Config"})
	if len(resolved) != 1 || resolved[0].Root != nil {
		t.Fatalf("resolved = %+v, want 1 disabled", resolved)
	}
	if want := "pullPath is not a directory: ~/pullfile.txt"; resolved[0].DisabledReason != want {
		t.Errorf("DisabledReason = %q, want %q", resolved[0].DisabledReason, want)
	}
}

func TestResolveTildeEscapeDisabled(t *testing.T) {
	home := t.TempDir()
	mustMkdir(t, filepath.Join(home, "src"))
	absoluteOutside := t.TempDir()
	f := &File{Custom: []Entry{
		makeEntry("EscapeTarget", "d", "~/../outside-xyz", ""),
		makeEntry("EscapePull", "d", "~/src", "~/../outside-pull"),
		makeEntry("AbsoluteOutside", "d", filepath.ToSlash(absoluteOutside), ""),
	}}
	resolved := Resolve(f, home, []string{"Skills", "Config"})
	if len(resolved) != 3 {
		t.Fatalf("resolved = %+v, want 3", resolved)
	}
	if want := "path escapes home: ~/../outside-xyz"; resolved[0].DisabledReason != want {
		t.Errorf("pathTarget escape: DisabledReason = %q, want %q", resolved[0].DisabledReason, want)
	}
	if resolved[0].Root != nil {
		t.Errorf("pathTarget escape: Root = %+v, want nil", resolved[0].Root)
	}
	if want := "path escapes home: ~/../outside-pull"; resolved[1].DisabledReason != want {
		t.Errorf("pullPath escape: DisabledReason = %q, want %q", resolved[1].DisabledReason, want)
	}
	if resolved[1].Root != nil {
		t.Errorf("pullPath escape: Root = %+v, want nil", resolved[1].Root)
	}
	if resolved[2].Root == nil {
		t.Errorf("absolute outside home: disabled (%q), want enabled (non-tilde not containment-checked)", resolved[2].DisabledReason)
	}
}

func TestResolveSeenReservedOnlyAfterEnabled(t *testing.T) {
	home := t.TempDir()
	target := filepath.Join(home, "src")
	mustMkdir(t, target)
	f := &File{Custom: []Entry{
		makeEntry("Projects", "first", "", ""),
		makeEntry("Projects", "second", "~/src", ""),
	}}
	resolved := Resolve(f, home, []string{"Skills", "Config"})
	if len(resolved) != 2 {
		t.Fatalf("resolved = %+v, want 2", resolved)
	}
	if want := "PathTarget not set — cannot open"; resolved[0].DisabledReason != want {
		t.Errorf("first DisabledReason = %q, want %q", resolved[0].DisabledReason, want)
	}
	if resolved[1].Root == nil {
		t.Errorf("second entry disabled (%q), want enabled (first disabled entry must not reserve the title)", resolved[1].DisabledReason)
	}
}
