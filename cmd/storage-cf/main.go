package main

import (
	"fmt"
	"os"
	"path/filepath"

	tea "charm.land/bubbletea/v2"

	"storage-cf/internal/config"
	"storage-cf/internal/remote"
	"storage-cf/internal/syncengine"
	"storage-cf/internal/tui"
)

func main() {
	envPath := findEnvFile()
	cfg, err := config.Load(envPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	r2, err := remote.NewR2(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	roots, err := config.DefaultRoots()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	model := tui.New(roots, syncengine.NewSyncer(r2))
	if _, err := tea.NewProgram(model).Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// findEnvFile prefers .env in the working directory, then .env next to the
// executable. If neither exists it still returns the working-directory path:
// config.Load tolerates a missing file so env-only configuration works.
func findEnvFile() string {
	const cwdEnv = ".env"
	if _, err := os.Stat(cwdEnv); err == nil {
		return cwdEnv
	}
	exe, err := os.Executable()
	if err != nil {
		return cwdEnv
	}
	candidate := filepath.Join(filepath.Dir(exe), ".env")
	if _, err := os.Stat(candidate); err == nil {
		return candidate
	}
	return cwdEnv
}
