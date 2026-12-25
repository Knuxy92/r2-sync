package main

import (
	"errors"
	"fmt"
	"os"

	tea "charm.land/bubbletea/v2"

	"storage-cf/internal/config"
	"storage-cf/internal/customcfg"
	"storage-cf/internal/remote"
	"storage-cf/internal/syncengine"
	"storage-cf/internal/tuishell"
)

func main() {
	envPath := config.FindFile(".env")
	cfg, needsSetup, err := resolveStartConfig(envPath, stdinIsTerminal(), os.Stderr)
	if err != nil {
		if !errors.Is(err, errMissingConfig) {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(1)
	}
	var syncer *syncengine.Syncer
	if needsSetup {
		// No usable remote yet: the TUI Home screen shows the
		// setup-needed banner and SaveSetup swaps in a real remote.
		syncer = syncengine.NewSyncer(nil)
	} else {
		r2, err := remote.NewR2(cfg)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		syncer = syncengine.NewSyncer(r2)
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
	sharePolicy, err := customcfg.ResolveShare(customFile)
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
	b := newBackend(syncer, roots, homeEntries, homeDir, cfg, envPath, sharePolicy)
	model := tuishell.New(b)
	if _, err := tea.NewProgram(model).Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
