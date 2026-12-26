package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"time"

	"r2-sync/internal/config"
	"r2-sync/internal/customcfg"
	"r2-sync/internal/localtree"
	"r2-sync/internal/remote"
	"r2-sync/internal/sanitize"
	"r2-sync/internal/share"
	"r2-sync/internal/syncengine"
	"r2-sync/internal/tuishell"
)

// backend is the real tuishell.Backend: it adapts the sync engine to the
// shell's DTO seam. Errors returned to the shell are sanitized so no
// credential, endpoint, bucket, account, or signed-URL material leaks.
type backend struct {
	syncer        *syncengine.Syncer
	roots         []config.Root
	homeEntries   []tuishell.HomeEntry
	cfg           *config.Config
	envPath       string
	sharePolicy   customcfg.SharePolicy
	configWarning string
}

var _ tuishell.Backend = (*backend)(nil)

var errR2NotConfigured = errors.New("R2 not configured")

var errBackendNotInitialized = errors.New("backend: not initialized")

func newBackend(syncer *syncengine.Syncer, roots []config.Root, homeEntries []tuishell.HomeEntry, cfg *config.Config, envPath string, sharePolicy customcfg.SharePolicy, configWarning string) *backend {
	return &backend{
		syncer:        syncer,
		roots:         roots,
		homeEntries:   homeEntries,
		cfg:           cfg,
		envPath:       envPath,
		sharePolicy:   sharePolicy,
		configWarning: configWarning,
	}
}

func (b *backend) missingKeys() []string {
	if b == nil || b.cfg == nil {
		return append([]string(nil), setupKeys...)
	}
	return b.cfg.Missing()
}

// assembleRoots builds the ordered root list (builtins first, then enabled
// custom roots in file order) together with the matching Home entries.
// Both main and the backend tests use this one constructor path.
func assembleRoots(builtin []config.Root, resolved []customcfg.ResolvedEntry, homeDir string) ([]config.Root, []tuishell.HomeEntry) {
	roots := make([]config.Root, 0, len(builtin)+len(resolved))
	roots = append(roots, builtin...)
	var entries []tuishell.HomeEntry
	for i, r := range builtin {
		entries = append(entries, tuishell.HomeEntry{
			Title:       titleCase(r.Name),
			DisplayPath: shortenHome(r.LocalPath, homeDir),
			RootIndex:   i,
		})
	}
	for _, res := range resolved {
		if res.Root != nil {
			entries = append(entries, tuishell.HomeEntry{
				Title:       res.Title,
				DisplayPath: shortenHome(res.Root.LocalPath, homeDir),
				Note:        res.Note,
				RootIndex:   len(roots),
			})
			roots = append(roots, *res.Root)
			continue
		}
		entries = append(entries, tuishell.HomeEntry{
			Title:          res.Title,
			DisplayPath:    res.DisplayPath,
			DisabledReason: res.DisabledReason,
			Note:           res.Note,
			RootIndex:      -1,
		})
	}
	return roots, entries
}

func titleCase(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	r[0] = []rune(strings.ToUpper(string(r[0])))[0]
	return string(r)
}

// shortenHome replaces the homeDir prefix of path with "~" and converts
// separators to slashes. Paths outside homeDir are returned slashified.
func shortenHome(path, homeDir string) string {
	p := filepath.ToSlash(path)
	if homeDir == "" {
		return p
	}
	h := filepath.ToSlash(homeDir)
	if p == h {
		return "~"
	}
	if strings.HasPrefix(p, h+"/") {
		return "~" + p[len(h):]
	}
	return p
}

// isStrippedRune mirrors tuishell's display guard: C0/C1/DEL controls
// and bidi/format spoofers must never reach a terminal or a log line.
func isStrippedRune(r rune) bool {
	switch {
	case r < 0x20 || (r >= 0x7f && r <= 0x9f):
		return true
	case r >= 0x202a && r <= 0x202e:
		return true
	case r >= 0x2066 && r <= 0x2069:
		return true
	case r == 0xfeff:
		return true
	}
	return false
}

func stripTerminalControl(s string) string {
	if !strings.ContainsFunc(s, isStrippedRune) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if !isStrippedRune(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// sanitizeString removes credential values, endpoint/bucket/account
// strings, and signed-URL material from s, then strips terminal
// control runes. It is package-level so main can sanitize startup
// errors with the same rules. cfg may be nil.
func sanitizeString(s string, cfg *config.Config) string {
	return sanitize.String(s, cfg)
}

// sanitize removes credential values, endpoint/bucket/account strings,
// and signed-URL material from an error message via sanitizeString.
func (b *backend) sanitize(s string) string {
	var cfg *config.Config
	if b != nil {
		cfg = b.cfg
	}
	return sanitizeString(s, cfg)
}

// audit appends one best-effort line to r2-sync-audit.log next to the
// env file: RFC3339 time, op, target (a remote key or root prefix
// only — never a full URL, secret, or file content), and result.
// Any failure (including a missing directory) is swallowed so logging
// can never break the operation being audited.
func (b *backend) audit(op, target, result string) {
	if b == nil {
		return
	}
	dir := "."
	if b.envPath != "" {
		dir = filepath.Dir(b.envPath)
	}
	target = strings.Join(strings.Fields(stripTerminalControl(target)), "_")
	if target == "" {
		target = "-"
	}
	line := fmt.Sprintf("%s op=%s target=%s result=%s\n", time.Now().Format(time.RFC3339), op, target, result)
	f, err := os.OpenFile(filepath.Join(dir, "r2-sync-audit.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(line)
}

func (b *backend) rootPrefix(rootIndex int) string {
	if b == nil || rootIndex < 0 || rootIndex >= len(b.roots) {
		return "-"
	}
	if p := b.roots[rootIndex].RemotePrefix; p != "" {
		return p
	}
	return "-"
}

func (b *backend) errOut(err error) error {
	if err == nil {
		return nil
	}
	return errors.New(b.sanitize(err.Error()))
}

func (b *backend) Home(ctx context.Context) (tuishell.HomeData, error) {
	if b == nil {
		return tuishell.HomeData{}, errBackendNotInitialized
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return tuishell.HomeData{}, err
	}
	name := ""
	if u, err := user.Current(); err == nil && u != nil {
		name = u.Username
	}
	if name == "" {
		name = os.Getenv("USERNAME")
	}
	if name == "" {
		name = "user"
	}
	data := tuishell.HomeData{
		UserName:      name,
		Entries:       b.homeEntries,
		ConfigWarning: b.configWarning,
	}
	if missing := b.missingKeys(); len(missing) > 0 {
		data.SetupNeeded = true
		data.Missing = missing
		return data, nil
	}
	// Probe reality: no enabled roots (or no remote) means disconnected
	// without touching the network. A failed probe is data for the Home
	// screen, not a fatal error, and no probe error text ever reaches
	// HomeData.
	if b.syncer == nil || b.syncer.Remote == nil || len(b.roots) == 0 {
		return data, nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	rem := b.syncer.Remote
	var last time.Time
	consider := func(objs []remote.Object, key string) {
		for _, o := range objs {
			if o.Key == key && o.UpdatedAt.After(last) {
				last = o.UpdatedAt
			}
		}
	}
	firstKey := syncengine.ManifestKey(b.roots[0].RemotePrefix)
	objs, err := rem.List(probeCtx, firstKey)
	if err != nil {
		return data, nil
	}
	data.Connected = true
	consider(objs, firstKey)
	for _, root := range b.roots[1:] {
		key := syncengine.ManifestKey(root.RemotePrefix)
		objs, err := rem.List(probeCtx, key)
		if err != nil {
			continue
		}
		consider(objs, key)
	}
	data.LastSync = last
	return data, nil
}

func (b *backend) Setup(ctx context.Context) (tuishell.SetupData, error) {
	if b == nil {
		return tuishell.SetupData{}, errBackendNotInitialized
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return tuishell.SetupData{}, err
	}
	fields := make([]tuishell.SetupField, 0, len(setupKeys))
	for _, key := range setupKeys {
		field := tuishell.SetupField{Key: key, Required: true}
		switch key {
		case config.KeyAccessKeyID:
			field.Label = "Access Key ID"
			if b != nil && b.cfg != nil {
				field.Value = b.cfg.AccessKeyID
			}
		case config.KeySecretAccessKey:
			field.Label = "Secret Access Key"
			field.Masked = true
			field.Value = ""
			field.Required = b == nil || b.cfg == nil || b.cfg.SecretAccessKey == ""
		case config.KeyBucketName:
			field.Label = "Bucket Name"
			if b != nil && b.cfg != nil {
				field.Value = b.cfg.BucketName
			}
		case config.KeyAccountID:
			field.Label = "Account ID"
			if b != nil && b.cfg != nil {
				field.Value = b.cfg.AccountID
			}
		}
		fields = append(fields, field)
	}
	return tuishell.SetupData{Fields: fields, Missing: b.missingKeys()}, nil
}

func (b *backend) SaveSetup(ctx context.Context, values map[string]string) error {
	if b == nil {
		return errBackendNotInitialized
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		b.audit("save-setup", "-", "error")
		return err
	}
	merged := make(map[string]string, len(setupKeys))
	if b.cfg != nil {
		merged[config.KeyAccessKeyID] = b.cfg.AccessKeyID
		merged[config.KeySecretAccessKey] = b.cfg.SecretAccessKey
		merged[config.KeyBucketName] = b.cfg.BucketName
		merged[config.KeyAccountID] = b.cfg.AccountID
	}
	for _, key := range setupKeys {
		if v, ok := values[key]; ok {
			if trimmed := strings.TrimSpace(v); trimmed != "" {
				merged[key] = trimmed
			}
		}
	}
	// Trim the whole merged set (existing cfg values included) so a
	// padded stored value cannot fail validation or be written back.
	for _, key := range setupKeys {
		merged[key] = strings.TrimSpace(merged[key])
	}
	for _, key := range setupKeys {
		if msg := config.ValidateValue(key, merged[key]); msg != "" {
			b.audit("save-setup", "-", "error")
			return fmt.Errorf("%s: %s", key, msg)
		}
	}
	if err := config.WriteEnvFile(b.envPath, merged); err != nil {
		b.audit("save-setup", "-", "error")
		return b.errOut(err)
	}
	newCfg, err := config.Load(b.envPath)
	if err != nil {
		b.audit("save-setup", "-", "error")
		return b.errOut(err)
	}
	r2, err := remote.NewR2(newCfg)
	if err != nil {
		b.audit("save-setup", "-", "error")
		return b.errOut(err)
	}
	b.cfg = newCfg
	if b.syncer == nil {
		b.syncer = syncengine.NewSyncer(r2)
	} else {
		b.syncer.Remote = r2
	}
	b.audit("save-setup", "-", "ok")
	return nil
}

func (b *backend) Plan(ctx context.Context, rootIndex int) ([]tuishell.EntryDTO, error) {
	if b == nil {
		return nil, errBackendNotInitialized
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if len(b.missingKeys()) > 0 {
		return nil, errR2NotConfigured
	}
	if b.syncer == nil {
		return nil, errors.New("backend: nil syncer")
	}
	plan, err := b.diffFresh(ctx, rootIndex)
	if err != nil {
		return nil, err
	}
	out := make([]tuishell.EntryDTO, 0, len(plan.Entries))
	for _, e := range plan.Entries {
		out = append(out, entryDTO(e))
	}
	return out, nil
}

func (b *backend) diffFresh(ctx context.Context, rootIndex int) (syncengine.Plan, error) {
	if b == nil || b.syncer == nil {
		return syncengine.Plan{}, errors.New("backend: nil syncer")
	}
	if rootIndex < 0 || rootIndex >= len(b.roots) {
		return syncengine.Plan{}, fmt.Errorf("backend: root index %d out of range", rootIndex)
	}
	if err := ctx.Err(); err != nil {
		return syncengine.Plan{}, err
	}
	root := b.roots[rootIndex]
	local, err := localtree.Scan(root)
	if err != nil {
		var scanErr *localtree.ScanError
		if !errors.As(err, &scanErr) {
			return syncengine.Plan{}, b.errOut(err)
		}
		// Partial scan: proceed with the entries that did scan; the
		// unreadable paths are simply absent from this plan instead
		// of aborting the whole root.
	}
	plan, err := b.syncer.Diff(ctx, root, local)
	if err != nil {
		return syncengine.Plan{}, b.errOut(err)
	}
	return plan, nil
}

func entryDTO(e syncengine.PlanEntry) tuishell.EntryDTO {
	dto := tuishell.EntryDTO{
		RelPath:       e.RelPath,
		LocalSize:     e.LocalSize,
		RemoteSize:    e.RemoteSize,
		RemoteMissing: e.RemoteObjectMissing,
		LocalHash:     e.LocalSHA256,
		RemoteHash:    e.RemoteSHA256,
	}
	switch e.Status {
	case syncengine.StatusLocalOnly:
		dto.Status = tuishell.StatusLocalOnly
	case syncengine.StatusDiffers:
		dto.Status = tuishell.StatusDiffers
	case syncengine.StatusRemoteOnly:
		dto.Status = tuishell.StatusRemoteOnly
	default:
		dto.Status = tuishell.StatusSynced
	}
	return dto
}

func subsetPlan(plan syncengine.Plan, paths []string) syncengine.Plan {
	want := make(map[string]bool, len(paths))
	for _, p := range paths {
		want[p] = true
	}
	var entries []syncengine.PlanEntry
	for _, e := range plan.Entries {
		if want[e.RelPath] {
			entries = append(entries, e)
		}
	}
	return syncengine.Plan{Root: plan.Root, Entries: entries}
}

func (b *backend) Push(ctx context.Context, rootIndex int, paths []string, deletes []string, onProgress func(tuishell.ProgressDTO)) (tuishell.OpResult, error) {
	if b == nil {
		return tuishell.OpResult{}, errBackendNotInitialized
	}
	if ctx == nil {
		ctx = context.Background()
	}
	target := b.rootPrefix(rootIndex)
	if len(b.missingKeys()) > 0 {
		b.audit("push", target, "error")
		return tuishell.OpResult{}, errR2NotConfigured
	}
	if b.syncer == nil {
		b.audit("push", target, "error")
		return tuishell.OpResult{}, errors.New("backend: nil syncer")
	}
	plan, err := b.diffFresh(ctx, rootIndex)
	if err != nil {
		b.audit("push", target, "error")
		return tuishell.OpResult{}, err
	}
	only := make(map[string]bool, len(paths))
	for _, p := range paths {
		only[p] = true
	}
	delSet := make(map[string]bool, len(deletes))
	for _, d := range deletes {
		if trimmed := strings.TrimSpace(d); trimmed != "" {
			delSet[trimmed] = true
		}
	}
	// Full plan + only: engine uploads just the subset but builds the
	// manifest from the full plan, so unselected files are not dropped.
	// The engine honors deletes only for remote-only plan entries.
	res, err := b.syncer.PushWithProgressSubsetDelete(ctx, plan, only, delSet, func(ev syncengine.ProgressEvent) {
		if onProgress != nil {
			onProgress(b.progressDTO(ev))
		}
	})
	if err != nil {
		b.audit("push", target, "error")
	} else {
		b.audit("push", target, "ok")
	}
	return opResult(res), b.errOut(err)
}

// Pull downloads paths and deletes local-only paths from LocalPath. It
// writes no manifest and never touches remote state, so filtering the
// plan to the requested entries is safe (unlike Push). Deletes are
// honored only for plan entries whose status is local-only; a non-local
// path listed in deletes is ignored and is not added to the subset plan.
func (b *backend) Pull(ctx context.Context, rootIndex int, paths []string, deletes []string, onProgress func(tuishell.ProgressDTO)) (tuishell.OpResult, error) {
	if b == nil {
		return tuishell.OpResult{}, errBackendNotInitialized
	}
	if ctx == nil {
		ctx = context.Background()
	}
	target := b.rootPrefix(rootIndex)
	if len(b.missingKeys()) > 0 {
		b.audit("pull", target, "error")
		return tuishell.OpResult{}, errR2NotConfigured
	}
	if b.syncer == nil {
		b.audit("pull", target, "error")
		return tuishell.OpResult{}, errors.New("backend: nil syncer")
	}
	plan, err := b.diffFresh(ctx, rootIndex)
	if err != nil {
		b.audit("pull", target, "error")
		return tuishell.OpResult{}, err
	}
	delSet := make(map[string]bool, len(deletes))
	statusByPath := make(map[string]syncengine.Status, len(plan.Entries))
	for _, e := range plan.Entries {
		statusByPath[e.RelPath] = e.Status
	}
	for _, d := range deletes {
		if trimmed := strings.TrimSpace(d); trimmed != "" && statusByPath[trimmed] == syncengine.StatusLocalOnly {
			delSet[trimmed] = true
		}
	}
	selected := make([]string, 0, len(paths)+len(delSet))
	selected = append(selected, paths...)
	for d := range delSet {
		selected = append(selected, d)
	}
	res, err := b.syncer.PullWithProgressDelete(ctx, subsetPlan(plan, selected), delSet, func(ev syncengine.ProgressEvent) {
		if onProgress != nil {
			onProgress(b.progressDTO(ev))
		}
	})
	if err != nil {
		b.audit("pull", target, "error")
	} else {
		b.audit("pull", target, "ok")
	}
	return opResult(res), b.errOut(err)
}

func (b *backend) progressDTO(ev syncengine.ProgressEvent) tuishell.ProgressDTO {
	dto := tuishell.ProgressDTO{
		RelPath: ev.RelPath,
		Done:    ev.Done,
		Total:   ev.Total,
		Failed:  ev.Failed,
	}
	if ev.Err != nil {
		dto.Err = b.sanitize(ev.Err.Error())
	}
	return dto
}

func opResult(res syncengine.Result) tuishell.OpResult {
	return tuishell.OpResult{
		Uploaded:    res.Uploaded,
		Downloaded:  res.Downloaded,
		Deleted:     res.Deleted,
		Failed:      res.Failed,
		FailedPaths: res.FailedPaths,
	}
}

func (b *backend) Share(ctx context.Context, path string, expiry time.Duration, onProgress func(tuishell.ShareProgressDTO)) (tuishell.ShareResultDTO, error) {
	if b == nil {
		return tuishell.ShareResultDTO{}, errBackendNotInitialized
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if len(b.missingKeys()) > 0 {
		b.audit("share", "-", "error")
		return tuishell.ShareResultDTO{}, errR2NotConfigured
	}
	if b.syncer == nil {
		b.audit("share", "-", "error")
		return tuishell.ShareResultDTO{}, errors.New("backend: nil syncer")
	}
	if b.syncer.Remote == nil {
		b.audit("share", "-", "error")
		return tuishell.ShareResultDTO{}, errors.New("backend: nil remote")
	}
	svc := share.Service{Remote: b.syncer.Remote, Policy: b.sharePolicy}
	res, err := svc.Share(ctx, path, expiry, func(ev share.ProgressEvent) {
		if onProgress != nil {
			onProgress(tuishell.ShareProgressDTO{RelPath: ev.RelPath, Done: ev.Done, Total: ev.Total})
		}
	})
	if err != nil {
		b.audit("share", res.Key, "error")
		return tuishell.ShareResultDTO{}, b.errOut(err)
	}
	b.audit("share", res.Key, "ok")
	return tuishell.ShareResultDTO{
		URL:       res.URL,
		Key:       res.Key,
		ExpiresAt: res.ExpiresAt,
		Files:     res.Files,
		Bytes:     res.Bytes,
		Skipped:   res.Skipped,
	}, nil
}

func (b *backend) DeleteShare(ctx context.Context, key string) error {
	if b == nil {
		return errBackendNotInitialized
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if len(b.missingKeys()) > 0 {
		b.audit("delete-share", key, "error")
		return errR2NotConfigured
	}
	if !strings.HasPrefix(key, "Share/") {
		b.audit("delete-share", key, "error")
		return errors.New(b.sanitize(fmt.Sprintf("backend: refusing to delete non-share key %q", key)))
	}
	if b.syncer == nil {
		b.audit("delete-share", key, "error")
		return errors.New("backend: nil syncer")
	}
	if b.syncer.Remote == nil {
		b.audit("delete-share", key, "error")
		return errors.New("backend: nil remote")
	}
	deleter, ok := b.syncer.Remote.(remote.Deleter)
	if !ok {
		b.audit("delete-share", key, "error")
		return errors.New("backend: remote does not support delete")
	}
	if err := deleter.Delete(ctx, key); err != nil {
		b.audit("delete-share", key, "error")
		return b.errOut(err)
	}
	b.audit("delete-share", key, "ok")
	return nil
}
