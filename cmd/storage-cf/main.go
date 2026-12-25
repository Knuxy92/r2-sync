package main

import (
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
