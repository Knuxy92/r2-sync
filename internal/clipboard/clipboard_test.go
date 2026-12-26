package clipboard

import (
	"context"
	"errors"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"
)

func envMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestCandidates(t *testing.T) {
	all := []Candidate{
		{Name: "wl-copy"},
		{Name: "xclip", Args: []string{"-selection", "clipboard", "-in"}},
		{Name: "xsel", Args: []string{"--clipboard", "--input"}},
	}
	cases := []struct {
		name string
		goos string
		env  map[string]string
		want []Candidate
	}{
		{"windows", "windows", nil, []Candidate{{Name: "clip"}}},
		{"darwin", "darwin", nil, []Candidate{{Name: "pbcopy"}}},
		{"linux none", "linux", nil, all},
		{"linux wayland", "linux", map[string]string{"WAYLAND_DISPLAY": "wayland-0"}, all[:1]},
		{"linux x11", "linux", map[string]string{"DISPLAY": ":0"}, all[1:]},
		{"linux both", "linux", map[string]string{"WAYLAND_DISPLAY": "wayland-0", "DISPLAY": ":0"}, all},
		{"wsl no display", "linux", map[string]string{"WSL_DISTRO_NAME": "Ubuntu"}, []Candidate{{Name: "clip.exe"}}},
		{"wsl x11", "linux", map[string]string{"WSL_DISTRO_NAME": "Ubuntu", "DISPLAY": ":0"}, []Candidate{{Name: "clip.exe"}, all[1], all[2]}},
		{"wsl interop wayland", "linux", map[string]string{"WSL_INTEROP": "/run/WSL/1", "WAYLAND_DISPLAY": "wayland-0"}, []Candidate{{Name: "clip.exe"}, {Name: "wl-copy"}}},
		{"unknown", "plan9", nil, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Candidates(tc.goos, envMap(tc.env))
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("Candidates(%q) = %#v, want %#v", tc.goos, got, tc.want)
			}
		})
	}
	if got := Candidates("linux", nil); !reflect.DeepEqual(got, all) {
		t.Fatalf("Candidates with nil getenv = %#v, want %#v", got, all)
	}
	if got := len(Candidates("linux", envMap(map[string]string{"WSL_DISTRO_NAME": "Ubuntu", "DISPLAY": ":0", "WAYLAND_DISPLAY": "w"}))); got != 4 {
		t.Fatalf("wsl dual display candidates = %d, want 4", got)
	}
}

func TestWriteContextSkipsMissingAndTriesNext(t *testing.T) {
	var order []string
	var gotArgs []string
	var gotText string
	look := func(name string) (string, error) {
		order = append(order, "look:"+name)
		if name == "xclip" {
			return "/usr/bin/xclip", nil
		}
		return "", exec.ErrNotFound
	}
	run := func(ctx context.Context, path string, c Candidate, text string) error {
		order = append(order, "run:"+c.Name)
		if path != "/usr/bin/xclip" || c.Name != "xclip" {
			t.Errorf("run got path=%q candidate=%q, want xclip path", path, c.Name)
		}
		gotArgs = append([]string(nil), c.Args...)
		gotText = text
		return nil
	}
	secret := "https://example.invalid/x?token=SECRET"
	got, err := writeContext(context.Background(), "linux", envMap(map[string]string{"WAYLAND_DISPLAY": "w", "DISPLAY": ":0"}), look, run, secret)
	if err != nil {
		t.Fatalf("writeContext error = %v", err)
	}
	if got != "xclip" {
		t.Fatalf("method = %q, want xclip", got)
	}
	if want := []string{"look:wl-copy", "look:xclip", "run:xclip"}; !reflect.DeepEqual(order, want) {
		t.Fatalf("order = %v, want %v", order, want)
	}
	if want := []string{"-selection", "clipboard", "-in"}; !reflect.DeepEqual(gotArgs, want) {
		t.Fatalf("args = %v, want %v", gotArgs, want)
	}
	if gotText != secret {
		t.Fatalf("stdin text = %q, want %q", gotText, secret)
	}
}

func TestWriteContextTriesNextAfterRunFailure(t *testing.T) {
	look := func(name string) (string, error) { return "/bin/" + name, nil }
	var ran []string
	run := func(ctx context.Context, path string, c Candidate, text string) error {
		ran = append(ran, c.Name)
		if c.Name == "wl-copy" {
			return errors.New("cannot connect to wayland")
		}
		return nil
	}
	got, err := writeContext(context.Background(), "linux", envMap(map[string]string{"WAYLAND_DISPLAY": "w", "DISPLAY": ":0"}), look, run, "payload")
	if err != nil {
		t.Fatalf("writeContext error = %v", err)
	}
	if got != "xclip" {
		t.Fatalf("method = %q, want xclip", got)
	}
	if want := []string{"wl-copy", "xclip"}; !reflect.DeepEqual(ran, want) {
		t.Fatalf("ran = %v, want %v", ran, want)
	}
}

func TestWriteContextNoToolErrorsDoNotLeakText(t *testing.T) {
	secret := "https://example.invalid/share?signature=SUPERSECRET"
	look := func(name string) (string, error) { return "", exec.ErrNotFound }
	run := func(ctx context.Context, path string, c Candidate, text string) error {
		t.Fatal("run must not be called when nothing is on PATH")
		return nil
	}
	method, err := writeContext(context.Background(), "linux", envMap(map[string]string{"WAYLAND_DISPLAY": "w", "DISPLAY": ":0"}), look, run, secret)
	if err == nil {
		t.Fatal("writeContext error = nil, want ErrNoTool")
	}
	if method != "" {
		t.Fatalf("method = %q, want empty", method)
	}
	if !errors.Is(err, ErrNoTool) {
		t.Fatalf("error %v does not wrap ErrNoTool", err)
	}
	msg := err.Error()
	if strings.Contains(msg, "SUPERSECRET") || strings.Contains(msg, "example.invalid") {
		t.Fatalf("error leaks clipboard text: %q", msg)
	}
	if !strings.Contains(msg, "wl-copy") || !strings.Contains(msg, "xclip") || !strings.Contains(msg, "wl-clipboard") {
		t.Fatalf("error missing tool/hint names: %q", msg)
	}
}

func TestWriteContextAllRunFailuresWrapsErrNoTool(t *testing.T) {
	secret := "SECRET-PAYLOAD"
	look := func(name string) (string, error) { return "/bin/" + name, nil }
	run := func(ctx context.Context, path string, c Candidate, text string) error {
		return errors.New("exit status 1")
	}
	_, err := writeContext(context.Background(), "darwin", nil, look, run, secret)
	if !errors.Is(err, ErrNoTool) {
		t.Fatalf("error %v does not wrap ErrNoTool", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaks clipboard text: %q", err.Error())
	}
	if !strings.Contains(err.Error(), "pbcopy") {
		t.Fatalf("error missing tried tool: %q", err.Error())
	}
}

func TestWriteContextUnknownOS(t *testing.T) {
	_, err := writeContext(context.Background(), "plan9", nil, nil, nil, "x")
	if !errors.Is(err, ErrNoTool) {
		t.Fatalf("error %v does not wrap ErrNoTool", err)
	}
}

func TestWriteContextParentCanceledStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	look := func(name string) (string, error) {
		t.Fatal("lookPath must not be called with a canceled context")
		return "", nil
	}
	run := func(context.Context, string, Candidate, string) error {
		t.Fatal("run must not be called with a canceled context")
		return nil
	}
	_, err := writeContext(ctx, "windows", nil, look, run, "x")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}

func TestWriteContextCandidateTimeoutFallsBack(t *testing.T) {
	old := candidateTimeout
	candidateTimeout = 20 * time.Millisecond
	defer func() { candidateTimeout = old }()

	look := func(name string) (string, error) { return "/bin/" + name, nil }
	run := func(ctx context.Context, path string, c Candidate, text string) error {
		if c.Name == "wl-copy" {
			<-ctx.Done()
			return ctx.Err()
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return nil
	}
	got, err := writeContext(context.Background(), "linux", envMap(map[string]string{"WAYLAND_DISPLAY": "w", "DISPLAY": ":0"}), look, run, "payload")
	if err != nil {
		t.Fatalf("writeContext error = %v", err)
	}
	if got != "xclip" {
		t.Fatalf("method = %q, want xclip after wl-copy timeout", got)
	}
}

func TestWriteContextWithCanceledContextRealDispatch(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got, err := WriteContext(ctx, "never copied"); !errors.Is(err, context.Canceled) || got != "" {
		t.Fatalf("WriteContext(canceled) = (%q, %v), want context.Canceled", got, err)
	}
}
