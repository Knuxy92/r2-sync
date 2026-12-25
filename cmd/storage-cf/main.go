package main

import (
	"fmt"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"

	"storage-cf/internal/config"
	"storage-cf/internal/customcfg"
	"storage-cf/internal/remote"
	"storage-cf/internal/syncengine"
	"storage-cf/internal/tuishell"
)

func main() {
	envPath := config.FindFile(".env")
	cfg, err := loadInitialConfig(envPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	r2, err := remote.NewR2(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	builtin, err := config.DefaultRoots()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	customFile, err := customcfg.Load(config.FindFile("config.yaml"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	homeDir, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	resolved := customcfg.Resolve(customFile, homeDir, []string{"Skills", "Config"})
	roots, homeEntries := assembleRoots(builtin, resolved, homeDir)
	b := newBackend(syncengine.NewSyncer(r2), roots, homeEntries, homeDir, cfg)
	model := tuishell.New(b)
	if _, err := tea.NewProgram(model).Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// loadInitialConfig loads config, falling back to guided first-run setup
// when keys are missing. config.Load returns a nil config on missing keys,
// so LoadPartial (same merged values) supplies the existing values to
// keep; Load itself is unchanged for other callers such as cmd/r2smoke.
func loadInitialConfig(envPath string) (*config.Config, error) {
	cfg, err := config.Load(envPath)
	if err == nil {
		if len(cfg.Missing()) == 0 {
			return cfg, nil
		}
		return loadAfterSetup(cfg)
	}
	if !isMissingConfigError(err) {
		return nil, err
	}
	partial, perr := config.LoadPartial(envPath)
	if perr != nil {
		return nil, perr
	}
	return loadAfterSetup(partial)
}

func loadAfterSetup(partial *config.Config) (*config.Config, error) {
	if err := runGuidedSetup(os.Stdin, os.Stdout, ".env", stdinIsTerminal(), partial.Missing(), configValues(partial)); err != nil {
		return nil, err
	}
	return config.Load(".env")
}

func isMissingConfigError(err error) bool {
	return err != nil && strings.HasPrefix(err.Error(), "missing required config keys:")
}
