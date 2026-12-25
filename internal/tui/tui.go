// Package tui renders a plain-text Bubble Tea interface over the sync
// engine: pick a root, inspect its diff plan, and confirm push/pull before
// anything is applied. It talks only to syncengine (plus localtree.Scan to
// prepare the local list Diff requires); it never touches a Remote directly.
package tui

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"storage-cf/internal/config"
	"storage-cf/internal/localtree"
	"storage-cf/internal/syncengine"
)

type pendingAction int

const (
	pendingNone pendingAction = iota
	pendingPush
	pendingPull
)

type diffResultMsg struct {
	plan syncengine.Plan
	err  error
}

type applyResultMsg struct {
	action pendingAction
	result syncengine.Result
	err    error
}

// Model is the Bubble Tea model. The zero value is not usable; use New.
type Model struct {
	roots  []config.Root
	syncer *syncengine.Syncer

	rootIdx int
	cursor  int
	offset  int
	width   int
	height  int

	pendingAction pendingAction
	busy          bool
	statusLine    string
	errLine       string
	plan          syncengine.Plan
}

var _ tea.Model = Model{}

// New returns a Model for roots driven through syncer. Size defaults to
// 80x24 until the first WindowSizeMsg arrives.
func New(roots []config.Root, syncer *syncengine.Syncer) Model {
	m := Model{roots: roots, syncer: syncer, width: 80, height: 24}
	switch {
	case len(roots) == 0:
		m.errLine = "no sync roots configured"
	case syncer == nil:
		m.errLine = "no sync engine configured"
	default:
		m.busy = true
	}
	return m
}

func (m Model) root() config.Root {
	if len(m.roots) == 0 {
		return config.Root{}
	}
	if m.rootIdx < 0 || m.rootIdx >= len(m.roots) {
		return m.roots[0]
	}
	return m.roots[m.rootIdx]
}

// Init loads the diff for the current root.
func (m Model) Init() tea.Cmd {
	return m.loadCmd()
}

func (m Model) loadCmd() tea.Cmd {
	if len(m.roots) == 0 {
		return func() tea.Msg { return diffResultMsg{err: fmt.Errorf("tui: no sync roots configured")} }
	}
	if m.syncer == nil {
		return func() tea.Msg { return diffResultMsg{err: fmt.Errorf("tui: no sync engine configured")} }
	}
	root := m.root()
	syncer := m.syncer
	return func() tea.Msg {
		local, err := localtree.Scan(root)
		if err != nil {
			return diffResultMsg{err: err}
		}
		plan, err := syncer.Diff(context.Background(), root, local)
		if err != nil {
			return diffResultMsg{err: err}
		}
		return diffResultMsg{plan: plan}
	}
}

func (m Model) applyCmdFor(action pendingAction) tea.Cmd {
	plan := m.plan
	syncer := m.syncer
	return func() tea.Msg {
		if syncer == nil {
			return applyResultMsg{action: action, err: fmt.Errorf("tui: no sync engine configured")}
		}
		var res syncengine.Result
		var err error
		if action == pendingPush {
			res, err = syncer.Push(context.Background(), plan)
		} else {
			res, err = syncer.Pull(context.Background(), plan)
		}
		return applyResultMsg{action: action, result: res, err: err}
	}
}

// Update handles messages per the Bubble Tea v1 Model interface.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		if msg.Width > 0 {
			m.width = msg.Width
		}
		if msg.Height > 0 {
			m.height = msg.Height
		}
		m.adjustWindow()
		return m, nil
	case diffResultMsg:
		m.busy = false
		if msg.err != nil {
			m.errLine = msg.err.Error()
			return m, nil
		}
		m.plan = msg.plan
		m.errLine = ""
		m.adjustWindow()
		return m, nil
	case applyResultMsg:
		m.busy = false
		m.pendingAction = pendingNone
		if msg.err != nil {
			m.statusLine = ""
			m.errLine = msg.err.Error()
			return m, nil
		}
		if msg.action == pendingPush {
			m.statusLine = fmt.Sprintf("push done: uploaded %d objects", msg.result.Uploaded)
		} else if msg.action == pendingPull {
			m.statusLine = fmt.Sprintf("pull done: downloaded %d", msg.result.Downloaded)
		}
		m.errLine = ""
		m.busy = true
		return m, m.loadCmd()
	case tea.KeyPressMsg:
		return m.updateKey(msg)
	}
	return m, nil
}

func (m Model) updateKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "ctrl+c" {
		return m, tea.Quit
	}
	if m.pendingAction != pendingNone {
		switch key {
		case "y":
			action := m.pendingAction
			m.pendingAction = pendingNone
			m.busy = true
			m.statusLine = ""
			m.errLine = ""
			return m, m.applyCmdFor(action)
		case "n", "esc":
			m.pendingAction = pendingNone
			m.statusLine = "cancelled"
			return m, nil
		}
		return m, nil
	}
	if key == "q" {
		return m, tea.Quit
	}
	if m.busy {
		return m, nil
	}
	switch key {
	case "tab":
		return m.switchRoot(1)
	case "shift+tab":
		return m.switchRoot(-1)
	case "j", "down":
		if m.cursor < len(m.plan.Entries)-1 {
			m.cursor++
		}
		m.adjustWindow()
	case "k", "up":
		if m.cursor > 0 {
			m.cursor--
		}
		m.adjustWindow()
	case "r", "d":
		m.busy = true
		m.errLine = ""
		return m, m.loadCmd()
	case "p":
		if len(m.pushPaths()) == 0 {
			m.statusLine = "nothing to push"
			return m, nil
		}
		m.pendingAction = pendingPush
		m.statusLine = ""
	case "P", "shift+p":
		if len(m.pullPaths()) == 0 {
			m.statusLine = "nothing to pull"
			return m, nil
		}
		m.pendingAction = pendingPull
		m.statusLine = ""
	}
	return m, nil
}

func (m Model) switchRoot(delta int) (tea.Model, tea.Cmd) {
	if len(m.roots) == 0 {
		return m, nil
	}
	n := len(m.roots)
	m.rootIdx = ((m.rootIdx+delta)%n + n) % n
	m.cursor = 0
	m.offset = 0
	m.plan = syncengine.Plan{}
	m.pendingAction = pendingNone
	m.statusLine = ""
	m.errLine = ""
	m.busy = true
	return m, m.loadCmd()
}

func (m Model) pushPaths() []string {
	var paths []string
	for _, e := range m.plan.Entries {
		if e.Status == syncengine.StatusLocalOnly || e.Status == syncengine.StatusDiffers {
			paths = append(paths, e.RelPath)
		}
	}
	return paths
}

func (m Model) pullPaths() []string {
	var paths []string
	for _, e := range m.plan.Entries {
		if e.Status == syncengine.StatusDiffers || e.Status == syncengine.StatusRemoteOnly {
			paths = append(paths, e.RelPath)
		}
	}
	return paths
}

func (m Model) pathsFor(action pendingAction) []string {
	if action == pendingPush {
		return m.pushPaths()
	}
	return m.pullPaths()
}

func (m Model) effectiveHeight() int {
	if m.height <= 0 {
		return 24
	}
	return m.height
}

// visibleHeight is the number of entry rows that fit beside the fixed
// lines (header, summary, status, error, footer).
func (m Model) visibleHeight() int {
	h := m.effectiveHeight() - 5
	if h < 1 {
		h = 1
	}
	return h
}

func (m Model) adjustWindow() {
	n := len(m.plan.Entries)
	if n == 0 {
		m.cursor = 0
		m.offset = 0
		return
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.cursor > n-1 {
		m.cursor = n - 1
	}
	vh := m.visibleHeight()
	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if m.cursor >= m.offset+vh {
		m.offset = m.cursor - vh + 1
	}
	maxOffset := n - vh
	if maxOffset < 0 {
		maxOffset = 0
	}
	if m.offset > maxOffset {
		m.offset = maxOffset
	}
	if m.offset < 0 {
		m.offset = 0
	}
}

func (m Model) counts() (synced, differs, localOnly, remoteOnly int) {
	for _, e := range m.plan.Entries {
		switch e.Status {
		case syncengine.StatusSynced:
			synced++
		case syncengine.StatusDiffers:
			differs++
		case syncengine.StatusLocalOnly:
			localOnly++
		case syncengine.StatusRemoteOnly:
			remoteOnly++
		}
	}
	return synced, differs, localOnly, remoteOnly
}

// View renders plain text: header, per-status summary, a windowed entry
// list, then status/error lines and the key footer. Bubble Tea v2 expects
// a tea.View; the alternate screen gives the TUI the full terminal.
func (m Model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	return v
}

func (m Model) render() string {
	root := m.root()
	header := fmt.Sprintf("storage-cf — %s -> %s", root.Name, root.RemotePrefix)
	if m.pendingAction != pendingNone {
		return m.confirmView(header)
	}
	synced, differs, localOnly, remoteOnly := m.counts()
	lines := []string{
		header,
		fmt.Sprintf("synced: %d  differs: %d  local-only: %d  remote-only: %d", synced, differs, localOnly, remoteOnly),
	}
	if len(m.plan.Entries) == 0 {
		lines = append(lines, "  (no files)")
	} else {
		start, end := m.windowRange()
		for i := start; i < end; i++ {
			e := m.plan.Entries[i]
			prefix := "  "
			if i == m.cursor {
				prefix = "> "
			}
			line := fmt.Sprintf("%s[%s] %s", prefix, e.Status, e.RelPath)
			if e.RemoteObjectMissing {
				line += " MISSING-OBJ"
			}
			lines = append(lines, line)
		}
	}
	lines = append(lines, m.effectiveStatus())
	if m.errLine != "" {
		lines = append(lines, "error: "+m.errLine)
	} else {
		lines = append(lines, "")
	}
	lines = append(lines, "tab: root  j/k: move  p: push  P: pull  r/d: refresh  q: quit")
	return strings.Join(lines, "\n")
}

func (m Model) windowRange() (start, end int) {
	n := len(m.plan.Entries)
	if n == 0 {
		return 0, 0
	}
	vh := m.visibleHeight()
	start = m.offset
	if start < 0 {
		start = 0
	}
	if start > n-1 {
		start = n - 1
	}
	if m.cursor >= 0 && m.cursor < n {
		if m.cursor < start {
			start = m.cursor
		}
		if m.cursor >= start+vh {
			start = m.cursor - vh + 1
		}
	}
	end = start + vh
	if end > n {
		end = n
	}
	if end < start {
		end = start
	}
	return start, end
}

func (m Model) effectiveStatus() string {
	s := m.statusLine
	if m.busy {
		if s == "" {
			return "loading..."
		}
		s += " (working...)"
	}
	return s
}

func (m Model) confirmView(header string) string {
	action := m.pendingAction
	verb := "Push"
	if action == pendingPull {
		verb = "Pull"
	}
	paths := m.pathsFor(action)
	lines := []string{
		header,
		fmt.Sprintf("%s %d file(s)?", verb, len(paths)),
	}
	listHeight := m.effectiveHeight() - 3
	if listHeight < 1 {
		listHeight = 1
	}
	if len(paths) > listHeight {
		show := listHeight - 1
		if show < 0 {
			show = 0
		}
		for _, p := range paths[:show] {
			lines = append(lines, "  "+p)
		}
		lines = append(lines, fmt.Sprintf("  ... and %d more", len(paths)-show))
	} else {
		for _, p := range paths {
			lines = append(lines, "  "+p)
		}
	}
	if m.errLine != "" {
		lines = append(lines, "error: "+m.errLine)
	}
	lines = append(lines, "[y] confirm  [n] cancel  (esc cancel)")
	return strings.Join(lines, "\n")
}
