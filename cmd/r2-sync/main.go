package main

import (
	"errors"
	"fmt"
	"os"

	tea "charm.land/bubbletea/v2"

	"r2-sync/internal/config"
	"r2-sync/internal/customcfg"
	"r2-sync/internal/remote"
	"r2-sync/internal/syncengine"
	"r2-sync/internal/tuishell"
)

func main() {
	envPath := config.FindFile(".env")
	cfg, needsSetup, err := resolveStartConfig(envPath, stdinIsTerminal(), os.Stderr)
	if err != nil {
		if !errors.Is(err, errMissingConfig) {
			fmt.Fprintln(os.Stderr, sanitizeString(err.Error(), cfg))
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
			fmt.Fprintln(os.Stderr, sanitizeString(err.Error(), cfg))
			os.Exit(1)
		}
		syncer = syncengine.NewSyncer(r2)
	}
	builtin, err := config.DefaultRoots()
	if err != nil {
		fmt.Fprintln(os.Stderr, sanitizeString(err.Error(), cfg))
		os.Exit(1)
	}
	// Degraded config.yaml: a broken custom config must not stop the
	// app. Fall back to an empty file plus the default share policy
	// and surface a short warning on the Home screen instead.
	configWarning := ""
	customFile, err := customcfg.Load(config.FindFile("config.yaml"))
	if err != nil {
		configWarning = sanitizeString("config.yaml: "+err.Error()+" (using defaults)", cfg)
		customFile = &customcfg.File{}
	}
	sharePolicy, err := customcfg.ResolveShare(customFile)
	if err != nil {
		if configWarning == "" {
			configWarning = sanitizeString("config.yaml: "+err.Error()+" (using defaults)", cfg)
		}
		sharePolicy, _ = customcfg.ResolveShare(&customcfg.File{})
	}
	homeDir, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, sanitizeString(err.Error(), cfg))
		os.Exit(1)
	}
	resolved := customcfg.Resolve(customFile, homeDir, []string{"Skills", "Config"})
	roots, homeEntries := assembleRoots(builtin, resolved, homeDir)
	b := newBackend(syncer, roots, homeEntries, cfg, envPath, sharePolicy, configWarning)
	model := tuishell.New(b)
	if _, err := tea.NewProgram(model).Run(); err != nil {
		fmt.Fprintln(os.Stderr, sanitizeString(err.Error(), cfg))
		os.Exit(1)
	}
}
