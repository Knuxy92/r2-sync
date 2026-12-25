package main

import (
	"fmt"
	"os"

	tea "charm.land/bubbletea/v2"

	"r2-sync/internal/tuishell"
)

func main() {
	p := tea.NewProgram(tuishell.New(tuishell.MockBackend{}))
	if _, err := p.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
