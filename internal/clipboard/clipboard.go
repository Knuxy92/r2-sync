// Package clipboard writes text to the operating system clipboard by
// invoking the platform's native helper tool, without a shell and without
// sending the text to the terminal.
package clipboard

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

const commandTimeout = 5 * time.Second

// candidateTimeout is a var so tests can shorten a hanging helper.
var candidateTimeout = 2 * time.Second

// ErrNoTool reports that none of the platform clipboard helpers could be
// found and run successfully.
var ErrNoTool = errors.New("clipboard: no working clipboard tool")

// Candidate is one native clipboard writer command probed by Write.
type Candidate struct {
	Name string
	Args []string
}

// Candidates returns the native clipboard writers to try, in order, for
// goos and the environment reported by getenv. Linux prefers Wayland's
// wl-copy when WAYLAND_DISPLAY is set and X11's xclip/xsel when DISPLAY
// is set; with neither variable all three are tried in that order. WSL
// tries clip.exe first because it always reaches the Windows clipboard.
func Candidates(goos string, getenv func(string) string) []Candidate {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	var out []Candidate
	seen := make(map[string]bool)
	add := func(name string, args ...string) {
		key := name + "\x00" + strings.Join(args, "\x00")
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, Candidate{Name: name, Args: args})
	}
	switch goos {
	case "windows":
		add("clip")
	case "darwin":
		add("pbcopy")
	case "linux":
		wsl := getenv("WSL_DISTRO_NAME") != "" || getenv("WSL_INTEROP") != ""
		wayland := getenv("WAYLAND_DISPLAY") != ""
		x11 := getenv("DISPLAY") != ""
		if wsl {
			add("clip.exe")
		}
		if wayland {
			add("wl-copy")
		}
		if x11 {
			add("xclip", "-selection", "clipboard", "-in")
			add("xsel", "--clipboard", "--input")
		}
		if !wsl && !wayland && !x11 {
			add("wl-copy")
			add("xclip", "-selection", "clipboard", "-in")
			add("xsel", "--clipboard", "--input")
		}
	}
	return out
}

// Write writes text to the OS clipboard using the first working native
// helper for the current platform. It returns the helper name on success.
// Errors never include text.
func Write(text string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	return writeContext(ctx, runtime.GOOS, os.Getenv, exec.LookPath, runCandidate, text)
}

// WriteContext is Write bounded by the caller's context as well as the
// package timeout. A nil ctx is treated as context.Background().
func WriteContext(ctx context.Context, text string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	return writeContext(ctx, runtime.GOOS, os.Getenv, exec.LookPath, runCandidate, text)
}

type lookPathFunc func(string) (string, error)
type runFunc func(context.Context, string, Candidate, string) error

func writeContext(ctx context.Context, goos string, getenv func(string) string, lookPath lookPathFunc, run runFunc, text string) (string, error) {
	cands := Candidates(goos, getenv)
	if len(cands) == 0 {
		return "", fmt.Errorf("%w: unsupported OS %q", ErrNoTool, goos)
	}
	var tried, missing []string
	var lastErr error
	for _, c := range cands {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		path, err := lookPath(c.Name)
		if err != nil {
			missing = append(missing, c.Name)
			continue
		}
		tried = append(tried, c.Name)
		cctx, cancel := context.WithTimeout(ctx, candidateTimeout)
		err = run(cctx, path, c, text)
		cancel()
		if err == nil {
			return c.Name, nil
		}
		lastErr = fmt.Errorf("%s: %w", c.Name, err)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
	}
	hint := ""
	if goos == "linux" {
		hint = "; Linux: install wl-clipboard (Wayland) or xclip/xsel (X11)"
	}
	if len(tried) == 0 {
		return "", fmt.Errorf("%w (not found: %s)%s", ErrNoTool, strings.Join(missing, ", "), hint)
	}
	return "", fmt.Errorf("%w (tried %s): %v%s", ErrNoTool, strings.Join(tried, ", "), lastErr, hint)
}

func runCandidate(ctx context.Context, path string, c Candidate, text string) error {
	cmd := exec.CommandContext(ctx, path, c.Args...)
	cmd.Stdin = strings.NewReader(text)
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.WaitDelay = 500 * time.Millisecond
	return cmd.Run()
}
