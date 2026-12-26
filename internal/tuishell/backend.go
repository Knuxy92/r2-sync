package tuishell

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// EntryDTO is one file in a root plan, as seen by the shell. Status uses
// the shell's own status type; the exported Status* constants let the
// real backend fill it without importing engine types.
type EntryDTO struct {
	RelPath       string
	Status        status
	LocalSize     int64
	RemoteSize    int64
	RemoteMissing bool
	LocalHash     string
	RemoteHash    string
}

// HomeEntry is one row on the Home screen. RootIndex is the backend root
// index for enabled entries and -1 for disabled ones; DisabledReason and
// Note carry the warning text shown under the menu.
type HomeEntry struct {
	Title          string
	DisplayPath    string
	DisabledReason string
	Note           string
	RootIndex      int
}

// HomeData is everything the Home screen needs.
type HomeData struct {
	Connected   bool
	UserName    string
	LastSync    time.Time
	Entries     []HomeEntry
	SetupNeeded bool
	Missing     []string
	// ConfigWarning is a short, already-sanitized message shown on Home
	// when config.yaml could not be loaded and defaults are in use.
	ConfigWarning string
}

// SetupField is one field of the first-run R2 setup form. Masked fields
// (the secret) are never prefilled with a value.
type SetupField struct {
	Key      string
	Label    string
	Masked   bool
	Value    string
	Required bool
}

// SetupData is everything the setup form needs: the fields in canonical
// order plus the canonical names of keys still missing.
type SetupData struct {
	Fields  []SetupField
	Missing []string
}

// ProgressDTO reports one finished file during push/pull. Done and Failed
// are cumulative counts including this file; Total is the actionable
// count computed at the start. Err is empty on success.
type ProgressDTO struct {
	RelPath string
	Done    int
	Total   int
	Failed  int
	Err     string
}

// OpResult summarizes a finished push/pull operation.
type OpResult struct {
	Uploaded    int
	Downloaded  int
	Deleted     int
	Failed      int
	FailedPaths []string
}

// ShareResultDTO describes one completed share: the expiring link, the
// uploaded object key, and what was skipped by the share policy.
type ShareResultDTO struct {
	URL       string
	Key       string
	ExpiresAt time.Time
	Files     int
	Bytes     int64
	Skipped   []string
}

// ShareProgressDTO reports one finished file while sharing a folder
// (or the single file when sharing a file).
type ShareProgressDTO struct {
	RelPath string
	Done    int
	Total   int
}

// Backend is the data seam between the shell and the sync engine. The
// shell never imports engine/config/remote packages.
type Backend interface {
	Home(ctx context.Context) (HomeData, error)
	Plan(ctx context.Context, rootIndex int) ([]EntryDTO, error)
	Push(ctx context.Context, rootIndex int, paths []string, deletes []string, onProgress func(ProgressDTO)) (OpResult, error)
	Pull(ctx context.Context, rootIndex int, paths []string, deletes []string, onProgress func(ProgressDTO)) (OpResult, error)
	Setup(ctx context.Context) (SetupData, error)
	SaveSetup(ctx context.Context, values map[string]string) error
	Share(ctx context.Context, path string, expiry time.Duration, onProgress func(ShareProgressDTO)) (ShareResultDTO, error)
	DeleteShare(ctx context.Context, key string) error
}

// MockBackend serves the original mock dataset through the Backend seam
// so cmd/tui-preview and the shell tests render exactly the approved
// mock screens. Its Push/Pull are only placeholders: the shell drives
// mock progress through its own ticker instead. Both still report
// Deleted from the deletes slice so direct Backend calls match the real
// backend.
type MockBackend struct{}

var _ Backend = MockBackend{}

func (MockBackend) Home(ctx context.Context) (HomeData, error) {
	if err := ctx.Err(); err != nil {
		return HomeData{}, err
	}
	return HomeData{
		Connected: true,
		UserName:  "Knuxy92",
		LastSync:  time.Now().Add(-2 * time.Hour),
		Entries: []HomeEntry{
			{Title: "Skills", DisplayPath: "~/.agents/skills", RootIndex: 0},
			{Title: "Config", DisplayPath: "~/.config/opencode", RootIndex: 1},
			{Title: "Projects", DisplayPath: "~/Projects", RootIndex: 2, Note: "pullPath not set — using ~/Projects"},
			{Title: "SecretBox", DisplayPath: "(no path set)", RootIndex: -1, DisabledReason: "PathTarget not set — cannot open"},
		},
	}, nil
}

func (MockBackend) Setup(ctx context.Context) (SetupData, error) {
	if err := ctx.Err(); err != nil {
		return SetupData{}, err
	}
	return SetupData{
		Fields: []SetupField{
			{Key: "R2_ACCESS_KEY_ID", Label: "Access Key ID", Required: true},
			{Key: "R2_SECRET_ACCESS_KEY", Label: "Secret Access Key", Masked: true, Required: true},
			{Key: "R2_BUCKET_NAME", Label: "Bucket Name", Required: true},
			{Key: "ACCOUNT_ID", Label: "Account ID", Required: true},
		},
	}, nil
}

func (MockBackend) SaveSetup(ctx context.Context, values map[string]string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return nil
}

func mockTopsFor(rootIndex int) ([]*node, error) {
	switch rootIndex {
	case 0:
		return buildSkillsMock(), nil
	case 1:
		return buildConfigMock(), nil
	case 2:
		return buildProjectsMock(), nil
	default:
		return nil, fmt.Errorf("mock: unknown root %d", rootIndex)
	}
}

func (MockBackend) Plan(ctx context.Context, rootIndex int) ([]EntryDTO, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	tops, err := mockTopsFor(rootIndex)
	if err != nil {
		return nil, err
	}
	var out []EntryDTO
	for _, f := range allFilesOf(tops) {
		out = append(out, EntryDTO{
			RelPath:    f.path,
			Status:     f.status,
			LocalSize:  f.localSize,
			RemoteSize: f.remoteSize,
			LocalHash:  f.localHash,
			RemoteHash: f.remoteHash,
		})
	}
	return out, nil
}

func (b MockBackend) Push(ctx context.Context, rootIndex int, paths []string, deletes []string, onProgress func(ProgressDTO)) (OpResult, error) {
	res, err := b.runMockOp(ctx, rootIndex, paths, onProgress, actionPush)
	if err != nil {
		return res, err
	}
	res.Deleted = len(deletes)
	return res, nil
}

// Pull mirrors Push: runMockOp counts downloads for actionable pull
// paths, then Deleted is the number of local-only deletes requested.
func (b MockBackend) Pull(ctx context.Context, rootIndex int, paths []string, deletes []string, onProgress func(ProgressDTO)) (OpResult, error) {
	res, err := b.runMockOp(ctx, rootIndex, paths, onProgress, actionPull)
	if err != nil {
		return res, err
	}
	res.Deleted = len(deletes)
	return res, nil
}

func (b MockBackend) runMockOp(ctx context.Context, rootIndex int, paths []string, onProgress func(ProgressDTO), action actionKind) (OpResult, error) {
	plan, err := b.Plan(ctx, rootIndex)
	if err != nil {
		return OpResult{}, err
	}
	want := make(map[string]bool, len(paths))
	for _, p := range paths {
		want[p] = true
	}
	var targets []EntryDTO
	for _, e := range plan {
		if !want[e.RelPath] {
			continue
		}
		if action == actionPush && e.Status != statusLocalOnly && e.Status != statusDiffers {
			continue
		}
		if action == actionPull && e.Status != statusRemoteOnly && e.Status != statusDiffers {
			continue
		}
		targets = append(targets, e)
	}
	var res OpResult
	for i, e := range targets {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		dto := ProgressDTO{RelPath: e.RelPath, Total: len(targets)}
		if strings.Contains(e.RelPath, "lottie") {
			res.Failed++
			res.FailedPaths = append(res.FailedPaths, e.RelPath)
			dto.Err = "mock upload failed"
		} else if action == actionPush {
			res.Uploaded++
		} else {
			res.Downloaded++
		}
		dto.Done = i + 1
		dto.Failed = res.Failed
		if onProgress != nil {
			onProgress(dto)
		}
	}
	return res, nil
}

func (MockBackend) Share(ctx context.Context, path string, expiry time.Duration, onProgress func(ShareProgressDTO)) (ShareResultDTO, error) {
	if err := ctx.Err(); err != nil {
		return ShareResultDTO{}, err
	}
	base := filepath.Base(path)
	if onProgress != nil {
		onProgress(ShareProgressDTO{RelPath: base, Done: 1, Total: 1})
	}
	return ShareResultDTO{
		URL:       "https://example.invalid/share/mock",
		Key:       "Share/mock/" + base,
		ExpiresAt: time.Now().Add(expiry),
		Files:     1,
		Bytes:     4096,
		Skipped:   []string{},
	}, nil
}

func (MockBackend) DeleteShare(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return nil
}
