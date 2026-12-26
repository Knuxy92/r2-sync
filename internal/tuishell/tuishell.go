// Package tuishell is the Bubble Tea v2 shell for r2-sync. It imports
// no engine/repository code: all data arrives through the Backend seam
// (backend.go). MockBackend serves the original mock dataset for
// cmd/tui-preview and the shell tests; the real backend lives in
// cmd/r2-sync.
package tuishell

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"r2-sync/internal/clipboard"
)

var (
	styleBold       = lipgloss.NewStyle().Bold(true)
	styleGreen      = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	styleYellow     = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	styleBlue       = lipgloss.NewStyle().Foreground(lipgloss.Color("6"))
	styleGray       = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	styleRed        = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	styleMenuCursor = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("6"))
	styleDropHint   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("6"))
)

func (s status) style() lipgloss.Style {
	switch s {
	case statusLocalOnly:
		return styleGreen
	case statusDiffers:
		return styleYellow
	case statusRemoteOnly:
		return styleBlue
	default:
		return styleGray
	}
}

func (s status) coloredSymbol() string { return s.style().Render(s.symbol()) }

type filterMode int

const (
	filterHideSynced filterMode = iota
	filterAll
	filterLocalOnly
	filterDiffers
	filterRemoteOnly
	filterSynced
)

func (f filterMode) label() string {
	switch f {
	case filterAll:
		return "all"
	case filterLocalOnly:
		return "local-only"
	case filterDiffers:
		return "differs"
	case filterRemoteOnly:
		return "remote-only"
	case filterSynced:
		return "synced"
	default:
		return "hide-synced"
	}
}

func (f filterMode) next() filterMode {
	order := []filterMode{filterHideSynced, filterAll, filterLocalOnly, filterDiffers, filterRemoteOnly, filterSynced}
	for i, v := range order {
		if v == f {
			return order[(i+1)%len(order)]
		}
	}
	return filterHideSynced
}

func (f filterMode) matches(s status) bool {
	switch f {
	case filterAll:
		return true
	case filterHideSynced:
		return s != statusSynced
	case filterLocalOnly:
		return s == statusLocalOnly
	case filterDiffers:
		return s == statusDiffers
	case filterRemoteOnly:
		return s == statusRemoteOnly
	case filterSynced:
		return s == statusSynced
	default:
		return true
	}
}

type screenMode int

const (
	modeHome screenMode = iota
	modeList
	modeDeleteConfirm
	modeModal
	modeProgress
	modeResult
	modeSetup
	modeShareConfirm
	modeShareProgress
	modeShareResult
)

type shareExpiryOption struct {
	label string
	dur   time.Duration
}

var shareExpiryLadder = []shareExpiryOption{
	{"1h", time.Hour},
	{"3h", 3 * time.Hour},
	{"5h", 5 * time.Hour},
	{"1d", 24 * time.Hour},
	{"3d", 72 * time.Hour},
	{"7d", 7 * 24 * time.Hour},
}

const shareDefaultExpiryIdx = 3 // "1d"

// builtinRootCount is how many roots tab/shift+tab cycle between
// (skills/config). Roots after that (e.g. the Projects mock) are
// entered only from Home.
const builtinRootCount = 2

type actionKind int

const (
	actionPush actionKind = iota
	actionPull
)

func (a actionKind) verbLower() string {
	if a == actionPull {
		return "pull"
	}
	return "push"
}

func (a actionKind) titlePhrase() string {
	if a == actionPull {
		return "Pull from"
	}
	return "Push to"
}

func (a actionKind) progressVerb() string {
	if a == actionPull {
		return "Pulling"
	}
	return "Pushing"
}

type tickMsg struct{}

type homeLoadedMsg struct {
	data HomeData
	err  error
}

type planLoadedMsg struct {
	rootIdx int
	seq     int
	entries []EntryDTO
	err     error
}

type progressMsg struct {
	seq int
	dto ProgressDTO
}

type opDoneMsg struct {
	seq       int
	rootIdx   int
	action    actionKind
	result    OpResult
	err       error
	cancelled bool
}

type setupLoadedMsg struct {
	seq  int
	data SetupData
	err  error
}

type setupSavedMsg struct {
	seq int
	err error
}

type shareProgressMsg struct {
	seq int
	dto ShareProgressDTO
}

type shareDoneMsg struct {
	seq       int
	result    ShareResultDTO
	err       error
	cancelled bool
}

type shareDeleteDoneMsg struct {
	seq int
	err error
}

type shareCopyDoneMsg struct {
	seq    int
	method string
	err    error
}

type setupFieldState struct {
	key      string
	label    string
	masked   bool
	required bool
	value    string
}

type progressState struct {
	action  actionKind
	targets []*node
	deletes []string
	total   int
	idx     int
	done    int
	failed  int
	current string
}

type rootState struct {
	cursor int
	offset int
	filter filterMode
	search string
}

type listRoot struct {
	name   string
	prefix string
	// backendIdx is the backend root index for Plan/Push/Pull calls.
	// The shell index (position in Model.roots) may differ after nil
	// roots are squeezed out in applyHome, so never conflate the two.
	backendIdx int
	tops       []*node
	state      rootState
	selected   map[string]bool
	loaded     bool
	loading    bool
	loadSeq    int
}

type Model struct {
	backend Backend
	roots   []*listRoot
	rootIdx int
	width   int
	height  int

	entries           []HomeEntry
	homeCursor        int
	homeLoaded        bool
	homeConn          bool
	homeUserName      string
	homeLastSync      time.Time
	homeSetupNeeded   bool
	homeMissing       []string
	homeNotice        string
	homeConfigWarning string

	mode             screenMode
	action           actionKind
	targets          []*node
	deleteCandidates []*node
	confirmedDeletes []string
	prog             progressState
	resultText       string

	searching bool
	showDiff  bool
	help      bool
	statusMsg string

	opSeq     int
	opCancel  context.CancelFunc
	progCh    chan ProgressDTO
	opCmd     tea.Cmd
	readerCmd tea.Cmd

	setupFields []setupFieldState
	setupFocus  int
	setupErr    string
	setupBusy   bool
	setupSeq    int
	setupCancel context.CancelFunc
	setupCmd    tea.Cmd

	sharePath         string
	shareReturnMode   screenMode
	shareExtraCount   int
	shareExpiryIdx    int
	shareBusy         bool
	shareDone         int
	shareTotal        int
	shareRelPath      string
	shareResult       ShareResultDTO
	shareErr          string
	shareRevoked      bool
	shareCopied       bool
	shareCopying      bool
	shareCopyFallback bool
	shareCopyErr      string
	shareCopySeq      int
	shareCancel       context.CancelFunc
	shareSeq          int
	shareCh           chan ShareProgressDTO
	shareOpCmd        tea.Cmd
	shareReaderCmd    tea.Cmd
	shareDeleteCmd    tea.Cmd
	writeClipboard    func(string) (string, error)
}

var _ tea.Model = Model{}

func New(backend Backend) Model {
	return Model{
		backend: backend,
		mode:    modeHome,
		width:   80,
		height:  24,
	}
}

func (m Model) Init() tea.Cmd {
	return m.homeLoadCmd()
}

func (m Model) homeLoadCmd() tea.Cmd {
	if m.backend == nil {
		return nil
	}
	b := m.backend
	return func() tea.Msg {
		data, err := b.Home(context.Background())
		return homeLoadedMsg{data: data, err: err}
	}
}

func (m *Model) openSetupCmd() tea.Cmd {
	if m.backend == nil {
		return nil
	}
	m.setupSeq++
	seq := m.setupSeq
	b := m.backend
	return func() tea.Msg {
		data, err := b.Setup(context.Background())
		return setupLoadedMsg{seq: seq, data: data, err: err}
	}
}

func (m Model) isMock() bool {
	switch m.backend.(type) {
	case MockBackend, *MockBackend:
		return true
	}
	return false
}

func (m Model) root() *listRoot {
	if m.rootIdx >= 0 && m.rootIdx < len(m.roots) && m.roots[m.rootIdx] != nil {
		return m.roots[m.rootIdx]
	}
	for _, r := range m.roots {
		if r != nil {
			return r
		}
	}
	return nil
}

func newListRoot(title string) *listRoot {
	return &listRoot{
		name:     strings.ToLower(title),
		prefix:   title + "/",
		state:    rootState{filter: filterHideSynced},
		selected: make(map[string]bool),
	}
}

func (m *Model) forcePlanCmd(idx int) tea.Cmd {
	if m.backend == nil || idx < 0 || idx >= len(m.roots) {
		return nil
	}
	r := m.roots[idx]
	if r == nil {
		return nil
	}
	r.loading = true
	r.loadSeq++
	seq := r.loadSeq
	backendIdx := r.backendIdx
	b := m.backend
	return func() tea.Msg {
		entries, err := b.Plan(context.Background(), backendIdx)
		return planLoadedMsg{rootIdx: idx, seq: seq, entries: entries, err: err}
	}
}

func (m *Model) ensurePlanCmd(idx int) tea.Cmd {
	if idx < 0 || idx >= len(m.roots) {
		return nil
	}
	r := m.roots[idx]
	if r == nil {
		return nil
	}
	if r.loaded || r.loading {
		return nil
	}
	return m.forcePlanCmd(idx)
}

func makeReaderCmd(ch chan ProgressDTO, seq int) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		dto, ok := <-ch
		if !ok {
			return nil
		}
		return progressMsg{seq: seq, dto: dto}
	}
}

func makeShareReaderCmd(ch chan ShareProgressDTO, seq int) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		dto, ok := <-ch
		if !ok {
			return nil
		}
		return shareProgressMsg{seq: seq, dto: dto}
	}
}

func buildTree(entries []EntryDTO) []*node {
	var tops []*node
	dirs := make(map[string]*node)
	var dirOf func(path string) *node
	dirOf = func(path string) *node {
		if n, ok := dirs[path]; ok {
			return n
		}
		parts := strings.Split(path, "/")
		name := parts[len(parts)-1]
		n := &node{name: name, isDir: true}
		dirs[path] = n
		if len(parts) == 1 {
			tops = append(tops, n)
		} else {
			parent := dirOf(strings.Join(parts[:len(parts)-1], "/"))
			parent.children = append(parent.children, n)
		}
		return n
	}
	for _, e := range entries {
		parts := strings.Split(e.RelPath, "/")
		st := e.Status
		if st < statusLocalOnly || st > statusSynced {
			st = statusSynced
		}
		f := &node{
			name:          parts[len(parts)-1],
			status:        st,
			localSize:     e.LocalSize,
			remoteSize:    e.RemoteSize,
			localHash:     e.LocalHash,
			remoteHash:    e.RemoteHash,
			remoteMissing: e.RemoteMissing,
		}
		if len(parts) == 1 {
			tops = append(tops, f)
		} else {
			parent := dirOf(strings.Join(parts[:len(parts)-1], "/"))
			parent.children = append(parent.children, f)
		}
	}
	finalizeNodes(tops)
	return tops
}

func (m *Model) applyHome(data HomeData) {
	m.homeLoaded = true
	m.homeConn = data.Connected
	m.homeUserName = data.UserName
	m.homeLastSync = data.LastSync
	m.homeSetupNeeded = data.SetupNeeded
	m.homeMissing = append([]string(nil), data.Missing...)
	m.homeConfigWarning = data.ConfigWarning
	// Rebuild roots as a nil-free slice in enabled-entry order. Each
	// enabled entry's RootIndex is remapped to its shell position in
	// this slice; the original backend index is kept on the root
	// (backendIdx) for Plan/Push/Pull calls, so gaps in backend
	// indices can never leave nil elements or misroute a root.
	entries := append([]HomeEntry(nil), data.Entries...)
	var filtered []*listRoot
	used := make(map[*listRoot]bool)
	for i := range entries {
		if entries[i].RootIndex < 0 {
			continue
		}
		backendIdx := entries[i].RootIndex
		var found *listRoot
		for _, r := range m.roots {
			if r != nil && r.backendIdx == backendIdx && !used[r] {
				found = r
				break
			}
		}
		if found == nil {
			found = newListRoot(entries[i].Title)
			found.backendIdx = backendIdx
		} else {
			found.name = strings.ToLower(entries[i].Title)
			found.prefix = entries[i].Title + "/"
		}
		used[found] = true
		entries[i].RootIndex = len(filtered)
		filtered = append(filtered, found)
	}
	m.entries = entries
	m.roots = filtered
	if m.rootIdx >= len(m.roots) {
		m.rootIdx = len(m.roots) - 1
	}
	if m.rootIdx < 0 {
		m.rootIdx = 0
	}
	if m.homeCursor >= len(m.entries) {
		m.homeCursor = len(m.entries) - 1
	}
	if m.homeCursor < 0 {
		m.homeCursor = 0
	}
}

func (m *Model) applyPlan(msg planLoadedMsg) {
	if msg.rootIdx < 0 || msg.rootIdx >= len(m.roots) {
		return
	}
	r := m.roots[msg.rootIdx]
	if r == nil {
		return
	}
	if msg.seq != r.loadSeq {
		return
	}
	r.loading = false
	if msg.err != nil {
		if msg.rootIdx == m.rootIdx {
			m.statusMsg = msg.err.Error()
		}
		return
	}
	folded := make(map[string]bool)
	var collectFolded func(n *node)
	collectFolded = func(n *node) {
		if n.isDir && n.folded {
			folded[n.path] = true
		}
		for _, c := range n.children {
			collectFolded(c)
		}
	}
	for _, t := range r.tops {
		collectFolded(t)
	}
	tops := buildTree(msg.entries)
	if len(folded) > 0 {
		var restore func(n *node)
		restore = func(n *node) {
			if n.isDir && folded[n.path] {
				n.folded = true
			}
			for _, c := range n.children {
				restore(c)
			}
		}
		for _, t := range tops {
			restore(t)
		}
	}
	r.tops = tops
	r.loaded = true
	present := make(map[string]bool, len(msg.entries))
	for _, e := range msg.entries {
		present[e.RelPath] = true
	}
	for p := range r.selected {
		if !present[p] {
			delete(r.selected, p)
		}
	}
	if msg.rootIdx == m.rootIdx {
		m.adjustWindow()
	}
}

func tickCmd() tea.Cmd {
	return tea.Tick(90*time.Millisecond, func(time.Time) tea.Msg { return tickMsg{} })
}

func allFilesOf(tops []*node) []*node {
	var out []*node
	var walk func(n *node)
	walk = func(n *node) {
		if !n.isDir {
			out = append(out, n)
			return
		}
		for _, c := range n.children {
			walk(c)
		}
	}
	for _, t := range tops {
		walk(t)
	}
	return out
}

func descendantFiles(n *node) []*node {
	if n == nil {
		return nil
	}
	if !n.isDir {
		return []*node{n}
	}
	return allFilesOf(n.children)
}

func aggregate(n *node) (files []*node, counts [4]int, localSum, remoteSum, effSum int64) {
	files = descendantFiles(n)
	for _, f := range files {
		if f.status >= statusLocalOnly && f.status <= statusSynced {
			counts[f.status]++
		}
		localSum += f.localSize
		remoteSum += f.remoteSize
		effSum += f.effectiveSize()
	}
	return files, counts, localSum, remoteSum, effSum
}

func mainStatus(counts [4]int) status {
	best := statusSynced
	bestN := -1
	for _, s := range []status{statusDiffers, statusLocalOnly, statusRemoteOnly, statusSynced} {
		if counts[s] > bestN {
			bestN = counts[s]
			best = s
		}
	}
	return best
}

func (m Model) checkboxOf(n *node) string {
	files := descendantFiles(n)
	if len(files) == 0 {
		return "[ ] "
	}
	sel := 0
	root := m.root()
	for _, f := range files {
		if root != nil && root.selected[f.path] {
			sel++
		}
	}
	switch {
	case sel == 0:
		return "[ ] "
	case sel == len(files):
		return "[x] "
	default:
		return "[-] "
	}
}

func (m Model) fileVisible(n *node) bool {
	root := m.root()
	if root == nil || n == nil {
		return false
	}
	st := root.state
	if !st.filter.matches(n.status) {
		return false
	}
	if st.search == "" {
		return true
	}
	return strings.Contains(strings.ToLower(n.path), strings.ToLower(st.search))
}

func (m Model) subtreeHasVisible(n *node) bool {
	for _, f := range descendantFiles(n) {
		if m.fileVisible(f) {
			return true
		}
	}
	return false
}

func (m Model) visibleNodes() []*node {
	if len(m.roots) == 0 {
		return nil
	}
	root := m.root()
	if root == nil {
		return nil
	}
	var out []*node
	var walk func(n *node)
	walk = func(n *node) {
		if n.isDir {
			if !m.subtreeHasVisible(n) {
				return
			}
			out = append(out, n)
			if !n.folded {
				for _, c := range n.children {
					walk(c)
				}
			}
			return
		}
		if m.fileVisible(n) {
			out = append(out, n)
		}
	}
	for _, t := range root.tops {
		walk(t)
	}
	return out
}

func (m Model) currentNode() (*node, bool) {
	vis := m.visibleNodes()
	if len(vis) == 0 {
		return nil, false
	}
	root := m.root()
	if root == nil {
		return nil, false
	}
	st := root.state
	if st.cursor < 0 || st.cursor >= len(vis) {
		return nil, false
	}
	return vis[st.cursor], true
}

func (m Model) selectedFiles() []*node {
	if len(m.roots) == 0 {
		return nil
	}
	root := m.root()
	if root == nil {
		return nil
	}
	var out []*node
	for _, f := range allFilesOf(root.tops) {
		if root.selected[f.path] {
			out = append(out, f)
		}
	}
	return out
}

func (m Model) effectiveHeight() int {
	if m.height <= 0 {
		return 24
	}
	return m.height
}

func (m Model) effectiveWidth() int {
	if m.width <= 0 {
		return 80
	}
	if m.width < 24 {
		return 24
	}
	return m.width
}

func (m Model) visibleHeight() int {
	fixed := 7
	if m.showDiff {
		fixed += len(m.diffLines())
	}
	h := m.effectiveHeight() - fixed
	if h < 1 {
		h = 1
	}
	return h
}

func (m Model) adjustWindow() {
	root := m.root()
	if root == nil {
		return
	}
	vis := m.visibleNodes()
	st := &root.state
	if len(vis) == 0 {
		st.cursor = 0
		st.offset = 0
		return
	}
	if st.cursor < 0 {
		st.cursor = 0
	}
	if st.cursor > len(vis)-1 {
		st.cursor = len(vis) - 1
	}
	vh := m.visibleHeight()
	if st.cursor < st.offset {
		st.offset = st.cursor
	}
	if st.cursor >= st.offset+vh {
		st.offset = st.cursor - vh + 1
	}
	maxOffset := len(vis) - vh
	if maxOffset < 0 {
		maxOffset = 0
	}
	if st.offset > maxOffset {
		st.offset = maxOffset
	}
	if st.offset < 0 {
		st.offset = 0
	}
}

func (m Model) moveCursor(delta int) {
	root := m.root()
	if root == nil {
		return
	}
	st := &root.state
	st.cursor += delta
	m.adjustWindow()
}

func (m Model) foldCurrent() {
	n, ok := m.currentNode()
	if !ok {
		return
	}
	target := (*node)(nil)
	if n.isDir && !n.folded {
		target = n
	} else if n.parent != nil {
		target = n.parent
	}
	if target == nil {
		return
	}
	target.folded = true
	st := &m.root().state
	for i, v := range m.visibleNodes() {
		if v == target {
			st.cursor = i
			break
		}
	}
	m.adjustWindow()
}

func (m Model) unfoldCurrent() {
	n, ok := m.currentNode()
	if !ok || !n.isDir {
		return
	}
	n.folded = false
	m.adjustWindow()
}

func (m Model) toggleSelectCurrent() {
	n, ok := m.currentNode()
	if !ok {
		return
	}
	root := m.root()
	if root == nil {
		return
	}
	if root.selected == nil {
		root.selected = make(map[string]bool)
	}
	if !n.isDir {
		if root.selected[n.path] {
			delete(root.selected, n.path)
		} else {
			root.selected[n.path] = true
		}
		return
	}
	files := descendantFiles(n)
	all := len(files) > 0
	for _, f := range files {
		if !root.selected[f.path] {
			all = false
			break
		}
	}
	for _, f := range files {
		if all {
			delete(root.selected, f.path)
		} else {
			root.selected[f.path] = true
		}
	}
}

func (m Model) selectAllVisible() {
	root := m.root()
	if root == nil {
		return
	}
	if root.selected == nil {
		root.selected = make(map[string]bool)
	}
	for _, n := range m.visibleNodes() {
		if !n.isDir {
			root.selected[n.path] = true
		}
	}
}

func (m Model) selectAllFiles() {
	root := m.root()
	if root == nil {
		return
	}
	if root.selected == nil {
		root.selected = make(map[string]bool)
	}
	for _, f := range allFilesOf(root.tops) {
		root.selected[f.path] = true
	}
}

func (m Model) cycleFilter() {
	root := m.root()
	if root == nil {
		return
	}
	st := &root.state
	st.filter = st.filter.next()
	st.cursor = 0
	st.offset = 0
	m.adjustWindow()
}

func (m Model) collectTargets(action actionKind) []*node {
	var base []*node
	if sel := m.selectedFiles(); len(sel) > 0 {
		base = sel
	} else if n, ok := m.currentNode(); ok {
		base = descendantFiles(n)
	}
	var out []*node
	for _, f := range base {
		switch action {
		case actionPush:
			if f.status == statusLocalOnly || f.status == statusDiffers {
				out = append(out, f)
			}
		case actionPull:
			if f.status == statusRemoteOnly || f.status == statusDiffers {
				out = append(out, f)
			}
		}
	}
	return out
}

// collectDeleteCandidates returns the delete candidates for action in the
// same scope collectTargets uses: the selected files when any are selected,
// otherwise the descendants of the current node. Push offers remote-only
// files (deleted locally but still on remote); Pull offers local-only files
// (on this machine but not on remote).
func (m Model) collectDeleteCandidates(action actionKind) []*node {
	var base []*node
	if sel := m.selectedFiles(); len(sel) > 0 {
		base = sel
	} else if n, ok := m.currentNode(); ok {
		base = descendantFiles(n)
	}
	want := statusRemoteOnly
	if action == actionPull {
		want = statusLocalOnly
	}
	var out []*node
	for _, f := range base {
		if f.status == want {
			out = append(out, f)
		}
	}
	return out
}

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
	case homeLoadedMsg:
		if msg.err != nil {
			m.statusMsg = msg.err.Error()
			return m, nil
		}
		m.applyHome(msg.data)
		return m, nil
	case setupLoadedMsg:
		if msg.seq != m.setupSeq {
			return m, nil
		}
		if msg.err != nil {
			m.mode = modeHome
			m.statusMsg = msg.err.Error()
			return m, nil
		}
		m.mode = modeSetup
		m.searching = false
		m.help = false
		m.setupFields = make([]setupFieldState, 0, len(msg.data.Fields))
		for _, f := range msg.data.Fields {
			m.setupFields = append(m.setupFields, setupFieldState{
				key: f.Key, label: f.Label, masked: f.Masked, required: f.Required, value: f.Value,
			})
		}
		m.setupFocus = 0
		m.setupErr = ""
		m.setupBusy = false
		return m, nil
	case setupSavedMsg:
		if msg.seq != m.setupSeq {
			return m, nil
		}
		m.setupBusy = false
		m.setupCancel = nil
		m.setupCmd = nil
		if msg.err != nil {
			m.mode = modeSetup
			if errors.Is(msg.err, context.Canceled) || errors.Is(msg.err, context.DeadlineExceeded) {
				m.setupErr = "Save cancelled"
				return m, nil
			}
			m.setupErr = msg.err.Error()
			if idx := strings.Index(msg.err.Error(), ": "); idx > 0 {
				key := msg.err.Error()[:idx]
				for i, f := range m.setupFields {
					if f.key == key {
						m.setupFocus = i
						break
					}
				}
			}
			return m, nil
		}
		m.mode = modeHome
		m.setupFields = nil
		m.setupFocus = 0
		m.setupErr = ""
		m.statusMsg = ""
		m.homeNotice = "Settings saved to .env"
		return m, m.homeLoadCmd()
	case planLoadedMsg:
		m.applyPlan(msg)
		return m, nil
	case progressMsg:
		if m.mode != modeProgress || msg.seq != m.opSeq {
			return m, nil
		}
		d := msg.dto
		if d.Total > 0 {
			m.prog.total = d.Total
		}
		m.prog.failed = d.Failed
		m.prog.done = d.Done - d.Failed
		if m.prog.done < 0 {
			m.prog.done = 0
		}
		if d.RelPath != "" {
			m.prog.current = d.RelPath
		}
		if m.progCh != nil {
			rc := makeReaderCmd(m.progCh, msg.seq)
			m.readerCmd = rc
			return m, rc
		}
		return m, nil
	case opDoneMsg:
		if msg.seq != m.opSeq {
			return m, nil
		}
		m.opCancel = nil
		m.progCh = nil
		m.opCmd = nil
		m.readerCmd = nil
		m.mode = modeList
		m.prog.current = ""
		m.targets = nil
		m.deleteCandidates = nil
		m.confirmedDeletes = nil
		m.resultText = ""
		switch {
		case msg.cancelled:
			m.statusMsg = fmt.Sprintf("%s cancelled: done %d, failed %d", msg.action.verbLower(), msg.result.Uploaded+msg.result.Downloaded+msg.result.Deleted, msg.result.Failed)
		case msg.err != nil:
			m.statusMsg = msg.err.Error()
		case msg.action == actionPull:
			m.statusMsg = fmt.Sprintf("pull done: downloaded %d, deleted %d, failed %d", msg.result.Downloaded, msg.result.Deleted, msg.result.Failed)
		default:
			m.statusMsg = fmt.Sprintf("push done: uploaded %d, deleted %d, failed %d", msg.result.Uploaded, msg.result.Deleted, msg.result.Failed)
		}
		return m, m.forcePlanCmd(msg.rootIdx)
	case shareProgressMsg:
		if m.mode != modeShareProgress || msg.seq != m.shareSeq {
			return m, nil
		}
		d := msg.dto
		if d.Total > 0 {
			m.shareTotal = d.Total
		}
		m.shareDone = d.Done
		if d.RelPath != "" {
			m.shareRelPath = d.RelPath
		}
		if m.shareCh != nil {
			rc := makeShareReaderCmd(m.shareCh, msg.seq)
			m.shareReaderCmd = rc
			return m, rc
		}
		return m, nil
	case shareDoneMsg:
		if msg.seq != m.shareSeq {
			return m, nil
		}
		m.shareCancel = nil
		m.shareCh = nil
		m.shareOpCmd = nil
		m.shareReaderCmd = nil
		m.shareBusy = false
		m.resetShareCopy()
		if msg.cancelled || (msg.err != nil && (errors.Is(msg.err, context.Canceled) || errors.Is(msg.err, context.DeadlineExceeded))) {
			m.mode = modeShareConfirm
			m.shareErr = "Share cancelled"
			m.shareResult = ShareResultDTO{}
			m.shareRevoked = false
			m.shareDone = 0
			m.shareTotal = 0
			m.shareRelPath = ""
			return m, nil
		}
		if msg.err != nil {
			m.mode = modeShareResult
			m.shareErr = msg.err.Error()
			m.shareResult = ShareResultDTO{}
			m.shareRevoked = false
			return m, nil
		}
		m.mode = modeShareResult
		m.shareResult = msg.result
		m.shareErr = ""
		m.shareRevoked = false
		return m, nil
	case shareCopyDoneMsg:
		if msg.seq != m.shareCopySeq || m.mode != modeShareResult {
			return m, nil
		}
		m.shareCopying = false
		if msg.err == nil {
			m.shareCopied = true
			m.shareCopyFallback = false
			m.shareCopyErr = ""
			return m, nil
		}
		if m.shareBusy || m.shareRevoked || m.shareResult.URL == "" {
			return m, nil
		}
		m.shareCopied = true
		m.shareCopyFallback = true
		m.shareCopyErr = truncateRunes(stripTerminalControl(msg.err.Error()), 160)
		return m, tea.SetClipboard(m.shareResult.URL)
	case shareDeleteDoneMsg:
		if msg.seq != m.shareSeq {
			return m, nil
		}
		m.shareBusy = false
		m.shareCancel = nil
		m.shareDeleteCmd = nil
		m.resetShareCopy()
		if msg.err != nil {
			if errors.Is(msg.err, context.Canceled) || errors.Is(msg.err, context.DeadlineExceeded) {
				m.shareErr = "Revoke cancelled"
			} else {
				m.shareErr = msg.err.Error()
			}
			return m, nil
		}
		m.shareRevoked = true
		m.shareErr = ""
		return m, nil
	case tickMsg:
		if m.mode != modeProgress {
			return m, nil
		}
		if m.prog.idx >= m.prog.total || m.prog.total == 0 {
			m.mode = modeResult
			m.prog.current = ""
			m.resultText = fmt.Sprintf("%s done: done %d, failed %d (mock)", m.prog.action.verbLower(), m.prog.done, m.prog.failed)
			return m, nil
		}
		if m.prog.idx < len(m.prog.targets) {
			f := m.prog.targets[m.prog.idx]
			if strings.Contains(f.name, "lottie") {
				m.prog.failed++
			} else {
				m.prog.done++
			}
		} else {
			m.prog.done++
		}
		m.prog.idx++
		if m.prog.idx < m.prog.total {
			if m.prog.idx < len(m.prog.targets) {
				m.prog.current = m.prog.targets[m.prog.idx].path
			} else if d := m.prog.idx - len(m.prog.targets); d < len(m.prog.deletes) {
				m.prog.current = m.prog.deletes[d]
			} else {
				m.prog.current = ""
			}
			return m, tickCmd()
		}
		m.mode = modeResult
		m.prog.current = ""
		m.resultText = fmt.Sprintf("%s done: done %d, failed %d (mock)", m.prog.action.verbLower(), m.prog.done, m.prog.failed)
		return m, nil
	case tea.PasteMsg:
		return m.updatePaste(msg.Content)
	case tea.PasteStartMsg, tea.PasteEndMsg:
		return m, nil
	case tea.MouseClickMsg:
		return m.updateMouseClick(msg)
	case tea.KeyPressMsg:
		return m.updateKey(msg)
	}
	return m, nil
}

// startOpCmd wires the real push/pull: one Cmd runs the backend operation
// and converts its progress callbacks onto a buffered channel, a second
// Cmd reads one event at a time and feeds it back through Update. It is
// only called for non-mock backends.
func (m *Model) startOpCmd() tea.Cmd {
	paths := make([]string, len(m.targets))
	for i, t := range m.targets {
		paths[i] = t.path
	}
	deletes := append([]string(nil), m.confirmedDeletes...)
	ctx, cancel := context.WithCancel(context.Background())
	bufSize := 256
	if len(paths)+len(deletes)+16 > bufSize {
		bufSize = len(paths) + len(deletes) + 16
	}
	ch := make(chan ProgressDTO, bufSize)
	m.opSeq++
	seq := m.opSeq
	m.opCancel = cancel
	m.progCh = ch
	rootIdx := m.rootIdx
	backendIdx := rootIdx
	if r := m.root(); r != nil {
		backendIdx = r.backendIdx
	}
	action := m.action
	b := m.backend
	// Same guard as startShareCmd: sync.Once runs the backend and
	// closes ch exactly once even if this Cmd is reissued, and cb
	// sends only under mu while not closed, so it can never send on
	// a closed channel (no recover tricks).
	done := make(chan struct{})
	var mu sync.Mutex
	closed := false
	var once sync.Once
	var doneMsg tea.Msg
	opCmd := func() tea.Msg {
		once.Do(func() {
			defer cancel()
			cb := func(d ProgressDTO) {
				mu.Lock()
				defer mu.Unlock()
				if closed {
					return
				}
				select {
				case ch <- d:
				case <-ctx.Done():
				case <-done:
				}
			}
			var res OpResult
			var err error
			if action == actionPull {
				res, err = b.Pull(ctx, backendIdx, paths, deletes, cb)
			} else {
				res, err = b.Push(ctx, backendIdx, paths, deletes, cb)
			}
			cancelled := ctx.Err() != nil
			close(done)
			mu.Lock()
			closed = true
			mu.Unlock()
			close(ch)
			doneMsg = opDoneMsg{seq: seq, rootIdx: rootIdx, action: action, result: res, err: err, cancelled: cancelled}
		})
		return doneMsg
	}
	reader := makeReaderCmd(ch, seq)
	m.opCmd = opCmd
	m.readerCmd = reader
	return tea.Batch(reader, opCmd)
}

// startShareCmd wires a share the same way startOpCmd wires push/pull:
// one Cmd runs Backend.Share and forwards progress onto a channel, a
// second Cmd reads one event at a time back through Update.
func (m *Model) startShareCmd() tea.Cmd {
	if m.backend == nil {
		return nil
	}
	if len(shareExpiryLadder) == 0 {
		return nil
	}
	if m.shareExpiryIdx < 0 || m.shareExpiryIdx >= len(shareExpiryLadder) {
		m.shareExpiryIdx = shareDefaultExpiryIdx
		if m.shareExpiryIdx >= len(shareExpiryLadder) {
			m.shareExpiryIdx = 0
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan ShareProgressDTO, 1024)
	m.shareSeq++
	seq := m.shareSeq
	m.shareCancel = cancel
	m.shareCh = ch
	path := m.sharePath
	expiry := shareExpiryLadder[m.shareExpiryIdx].dur
	b := m.backend
	// The op Cmd must not run the backend (or close ch) more than once
	// even if it is reissued: sync.Once runs the work on the first call
	// and every later call returns the same done message. cb is guarded
	// by done+mu so it can never send on ch after ch is closed (a send
	// on a closed channel panics even inside a select).
	done := make(chan struct{})
	var mu sync.Mutex
	closed := false
	var once sync.Once
	var doneMsg tea.Msg
	opCmd := func() tea.Msg {
		once.Do(func() {
			defer cancel()
			cb := func(d ShareProgressDTO) {
				mu.Lock()
				defer mu.Unlock()
				if closed {
					return
				}
				select {
				case ch <- d:
				case <-ctx.Done():
				case <-done:
				}
			}
			res, err := b.Share(ctx, path, expiry, cb)
			cancelled := ctx.Err() != nil
			close(done)
			mu.Lock()
			closed = true
			mu.Unlock()
			close(ch)
			doneMsg = shareDoneMsg{seq: seq, result: res, err: err, cancelled: cancelled}
		})
		return doneMsg
	}
	reader := makeShareReaderCmd(ch, seq)
	m.shareOpCmd = opCmd
	m.shareReaderCmd = reader
	return tea.Batch(reader, opCmd)
}

// setupFieldError mirrors config.ValidateValue's rules and messages for
// the shell (the shell imports no config package). It returns "" when the
// value is acceptable, otherwise "<KEY>: <msg>". An empty value on a
// non-required field passes: the backend keeps the existing value then.
func setupFieldError(f setupFieldState) string {
	trimmed := strings.TrimSpace(f.value)
	if trimmed == "" {
		if f.required {
			return f.key + ": must not be empty"
		}
		return ""
	}
	switch f.key {
	case "R2_ACCESS_KEY_ID", "R2_SECRET_ACCESS_KEY":
		if strings.ContainsAny(trimmed, " \t") {
			return f.key + ": must not contain spaces"
		}
	case "ACCOUNT_ID":
		if len(trimmed) != 32 {
			return f.key + ": must be 32 hex characters"
		}
		for _, r := range trimmed {
			isHex := (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')
			if !isHex {
				return f.key + ": must be 32 hex characters"
			}
		}
	case "R2_BUCKET_NAME", "R2_BUGET_NAME":
		if len(trimmed) < 3 || len(trimmed) > 63 {
			return f.key + ": must be 3-63 characters"
		}
		if strings.ContainsAny(trimmed, " \t/\\") {
			return f.key + ": must not contain spaces or slashes"
		}
	}
	return ""
}

// isStrippedRune reports runes that must never reach the terminal as
// visible text: C0/C1/DEL controls (ESC can forge key/escape sequences,
// newline can forge whole lines) and bidi/format spoofers that can
// disguise the rest of a filename or path.
func isStrippedRune(r rune) bool {
	switch {
	case r < 0x20 || (r >= 0x7f && r <= 0x9f):
		return true
	case r >= 0x202a && r <= 0x202e:
		return true
	case r >= 0x2066 && r <= 0x2069:
		return true
	case r == 0xfeff:
		return true
	}
	return false
}

// stripTerminalControl removes isStrippedRune runes for display only.
// Callers keep the original string (e.g. node.path) for real work, so
// stripping here can never make a displayed name point at a wrong file.
func stripTerminalControl(s string) string {
	if !strings.ContainsFunc(s, isStrippedRune) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if !isStrippedRune(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

const maxInputRunes = 64 * 1024

// capRunes truncates s to at most max runes.
func capRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max])
}

// appendCapped appends add to cur without letting the result exceed
// maxInputRunes; excess input is silently dropped, never a panic.
func appendCapped(cur, add string) string {
	room := maxInputRunes - utf8.RuneCountInString(cur)
	if room <= 0 {
		return cur
	}
	return cur + capRunes(add, room)
}

// sanitizePaste strips everything that must not enter a single-line
// field from pasted text: CR/LF (paste must never submit), other control
// runes, and escape sequences. Ordinary spaces are kept; validation
// rejects them where they are not allowed.
func sanitizePaste(s string) string {
	r := []rune(s)
	var b strings.Builder
	b.Grow(len(s))
	i := 0
	for i < len(r) {
		c := r[i]
		if c == 0x1b {
			if i+1 >= len(r) {
				break
			}
			switch r[i+1] {
			case '[': // CSI: ESC [ parameter/intermediate bytes, one final byte
				i += 2
				for i < len(r) && !(r[i] >= 0x40 && r[i] <= 0x7e) {
					i++
				}
				if i < len(r) {
					i++
				}
			case ']': // OSC: ESC ] ... terminated by BEL or ESC \
				i += 2
				for i < len(r) && r[i] != 0x07 && !(r[i] == 0x1b && i+1 < len(r) && r[i+1] == '\\') {
					i++
				}
				if i+1 < len(r) && r[i] == 0x1b {
					i += 2
				} else if i < len(r) {
					i++
				}
			default: // ESC + intermediate bytes + one final byte
				i++
				for i < len(r) && r[i] >= 0x20 && r[i] <= 0x2f {
					i++
				}
				if i < len(r) {
					i++
				}
			}
			continue
		}
		if c == '\r' || c == '\n' || isStrippedRune(c) {
			i++
			continue
		}
		b.WriteRune(c)
		i++
	}
	return b.String()
}

// parseDroppedPaths interprets raw paste content as dropped paths: one
// path per line, surrounding matched quotes stripped, then the same
// sanitizePaste pass used for setup/search text. Empty lines drop out.
func parseDroppedPaths(content string) []string {
	var out []string
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSuffix(line, "\r")
		line = strings.TrimSpace(line)
		if len(line) >= 2 {
			q := line[0]
			if (q == '\'' || q == '"') && line[len(line)-1] == q {
				line = line[1 : len(line)-1]
			}
		}
		line = sanitizePaste(line)
		if line == "" {
			continue
		}
		out = append(out, line)
	}
	return out
}

// updatePaste inserts bracketed-paste text into the focused setup field
// or, while searching in the list, appends it to the search query. On
// Home or in the plain list it instead treats the paste as dropped
// file paths and opens the share confirm screen. Every other mode
// ignores the paste. Paste never moves focus or submits.
func (m Model) updatePaste(content string) (tea.Model, tea.Cmd) {
	content = capRunes(content, maxInputRunes)
	if m.mode == modeSetup {
		text := sanitizePaste(content)
		if text == "" {
			return m, nil
		}
		if m.setupBusy || len(m.setupFields) == 0 {
			return m, nil
		}
		if m.setupFocus < 0 || m.setupFocus >= len(m.setupFields) {
			m.setupFocus = 0
		}
		m.setupFields[m.setupFocus].value = appendCapped(m.setupFields[m.setupFocus].value, text)
		m.setupErr = ""
		return m, nil
	}
	if m.mode == modeList && m.searching {
		text := sanitizePaste(content)
		if text == "" {
			return m, nil
		}
		root := m.root()
		if root == nil {
			return m, nil
		}
		root.state.search = appendCapped(root.state.search, text)
		m.adjustWindow()
		return m, nil
	}
	if m.mode == modeHome || m.mode == modeList {
		paths := parseDroppedPaths(content)
		if len(paths) == 0 {
			return m, nil
		}
		m.sharePath = paths[0]
		m.shareReturnMode = m.mode
		m.shareExtraCount = len(paths) - 1
		m.shareExpiryIdx = shareDefaultExpiryIdx
		m.shareBusy = false
		m.shareDone = 0
		m.shareTotal = 0
		m.shareRelPath = ""
		m.shareResult = ShareResultDTO{}
		m.shareErr = ""
		m.shareRevoked = false
		m.resetShareCopy()
		m.help = false
		m.mode = modeShareConfirm
		return m, nil
	}
	return m, nil
}

func (m Model) updateSetupKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	if m.setupBusy {
		if key == "esc" && m.setupCancel != nil {
			m.setupCancel()
		}
		return m, nil
	}
	if len(m.setupFields) == 0 {
		if key == "esc" {
			m.mode = modeHome
			m.setupErr = ""
		}
		return m, nil
	}
	if m.setupFocus < 0 || m.setupFocus >= len(m.setupFields) {
		m.setupFocus = 0
	}

	move := func(delta int) {
		if errText := setupFieldError(m.setupFields[m.setupFocus]); errText != "" {
			m.setupErr = errText
			return
		}
		m.setupErr = ""
		n := len(m.setupFields)
		m.setupFocus = ((m.setupFocus+delta)%n + n) % n
	}

	switch key {
	case "esc":
		m.mode = modeHome
		m.setupFields = nil
		m.setupFocus = 0
		m.setupErr = ""
		m.setupBusy = false
		m.setupCancel = nil
		m.setupCmd = nil
		m.setupSeq++
		return m, nil
	case "tab", "down":
		move(1)
		return m, nil
	case "shift+tab", "up":
		move(-1)
		return m, nil
	case "enter":
		for i, f := range m.setupFields {
			if errText := setupFieldError(f); errText != "" {
				m.setupErr = errText
				m.setupFocus = i
				return m, nil
			}
		}
		if m.backend == nil {
			return m, nil
		}
		values := make(map[string]string, len(m.setupFields))
		for _, f := range m.setupFields {
			values[f.key] = f.value
		}
		m.setupSeq++
		seq := m.setupSeq
		ctx, cancel := context.WithCancel(context.Background())
		m.setupCancel = cancel
		m.setupBusy = true
		m.setupErr = ""
		b := m.backend
		cmd := func() tea.Msg {
			return setupSavedMsg{seq: seq, err: b.SaveSetup(ctx, values)}
		}
		m.setupCmd = cmd
		return m, cmd
	case "backspace", "delete", "del", "ctrl+h":
		r := []rune(m.setupFields[m.setupFocus].value)
		if len(r) > 0 {
			m.setupFields[m.setupFocus].value = string(r[:len(r)-1])
		}
		m.setupErr = ""
		return m, nil
	default:
		txt := msg.Text
		if txt == "" {
			if key == "space" {
				txt = " "
			} else if utf8.RuneCountInString(key) == 1 {
				txt = key
			}
		}
		if txt != "" {
			m.setupFields[m.setupFocus].value = appendCapped(m.setupFields[m.setupFocus].value, txt)
			m.setupErr = ""
		}
		return m, nil
	}
}

// resetShareCopy clears all copy feedback and invalidates any in-flight
// clipboard command so a stale completion can never mark a newer result
// as copied.
func (m *Model) resetShareCopy() {
	m.shareCopySeq++
	m.shareCopying = false
	m.shareCopyFallback = false
	m.shareCopyErr = ""
	m.shareCopied = false
}

// copyShareLink is the single copy path for the c key and for a click on
// the Link line. It tries the native OS clipboard helper asynchronously;
// only when that fails does the completion handler fall back to OSC 52
// (tea.SetClipboard) with a visible warning.
func (m Model) copyShareLink() (tea.Model, tea.Cmd) {
	if m.shareBusy || m.shareRevoked || m.shareResult.URL == "" || m.shareCopying {
		return m, nil
	}
	m.shareCopySeq++
	seq := m.shareCopySeq
	url := m.shareResult.URL
	writer := m.writeClipboard
	if writer == nil {
		writer = clipboard.Write
	}
	m.shareCopying = true
	m.shareCopied = false
	m.shareCopyFallback = false
	m.shareCopyErr = ""
	return m, func() tea.Msg {
		method, err := writer(url)
		return shareCopyDoneMsg{seq: seq, method: method, err: err}
	}
}

// updateMouseClick handles a mouse-button press. Bubble Tea mouse
// coordinates are zero-based (0,0 = upper-left corner), so msg.Y compares
// directly against the rendered line index. A left press anywhere on the
// visible Link line of the result screen copies; releases arrive as the
// distinct tea.MouseReleaseMsg type and fall through Update untouched, as
// do all other modes, buttons, and off-screen coordinates.
func (m Model) updateMouseClick(msg tea.MouseClickMsg) (tea.Model, tea.Cmd) {
	if m.mode != modeShareResult || msg.Button != tea.MouseLeft || msg.X < 0 || msg.Y < 0 {
		return m, nil
	}
	if m.shareRevoked || m.shareResult.URL == "" {
		return m, nil
	}
	_, row, colStart, colEnd := m.shareResultLines()
	if row < 0 || int(msg.Y) != row || int(msg.X) < colStart || int(msg.X) >= colEnd {
		return m, nil
	}
	return m.copyShareLink()
}

func (m Model) updateShareKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	n := len(shareExpiryLadder)
	switch m.mode {
	case modeShareConfirm:
		switch key {
		case "tab", "down", "right":
			if n > 0 {
				m.shareExpiryIdx = (m.shareExpiryIdx + 1) % n
			}
			m.shareErr = ""
			return m, nil
		case "shift+tab", "up", "left":
			if n > 0 {
				m.shareExpiryIdx = (m.shareExpiryIdx - 1 + n) % n
			}
			m.shareErr = ""
			return m, nil
		case "1", "2", "3", "4", "5", "6":
			m.shareExpiryIdx = int(key[0] - '1')
			m.shareErr = ""
			return m, nil
		case "enter":
			if m.backend == nil || n == 0 {
				return m, nil
			}
			if m.shareExpiryIdx < 0 || m.shareExpiryIdx >= n {
				m.shareExpiryIdx = shareDefaultExpiryIdx
			}
			m.shareBusy = true
			m.shareErr = ""
			m.shareDone = 0
			m.shareTotal = 0
			m.shareRelPath = ""
			m.shareResult = ShareResultDTO{}
			m.shareRevoked = false
			m.resetShareCopy()
			m.mode = modeShareProgress
			return m, m.startShareCmd()
		case "esc":
			m.shareSeq++
			m.shareCancel = nil
			m.shareCh = nil
			m.shareOpCmd = nil
			m.shareReaderCmd = nil
			m.shareBusy = false
			m.shareErr = ""
			m.mode = m.shareReturnMode
			if m.mode != modeHome && m.mode != modeList {
				m.mode = modeHome
			}
			return m, nil
		}
		return m, nil
	case modeShareProgress:
		if key == "esc" && m.shareCancel != nil {
			m.shareCancel()
		}
		return m, nil
	case modeShareResult:
		switch key {
		case "esc":
			if m.shareBusy {
				if m.shareCancel != nil {
					m.shareCancel()
				}
				m.shareSeq++
			}
			m.shareBusy = false
			m.shareCancel = nil
			m.shareDeleteCmd = nil
			m.resetShareCopy()
			m.mode = m.shareReturnMode
			if m.mode != modeHome && m.mode != modeList {
				m.mode = modeHome
			}
			return m, nil
		case "c":
			return m.copyShareLink()
		case "d":
			if m.shareBusy || m.shareRevoked || m.shareResult.URL == "" || m.shareResult.Key == "" || m.backend == nil {
				return m, nil
			}
			m.shareSeq++
			seq := m.shareSeq
			ctx, cancel := context.WithCancel(context.Background())
			m.shareCancel = cancel
			m.shareBusy = true
			m.shareErr = ""
			m.resetShareCopy()
			sharedKey := m.shareResult.Key
			b := m.backend
			cmd := func() tea.Msg {
				return shareDeleteDoneMsg{seq: seq, err: b.DeleteShare(ctx, sharedKey)}
			}
			m.shareDeleteCmd = cmd
			return m, cmd
		}
		return m, nil
	}
	return m, nil
}

func (m Model) updateKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	if m.searching && m.mode == modeList {
		root := m.root()
		if root == nil {
			m.searching = false
			return m, nil
		}
		st := &root.state
		switch key {
		case "ctrl+c":
			return m, tea.Quit
		case "esc":
			m.searching = false
			st.search = ""
			m.statusMsg = ""
			m.adjustWindow()
			return m, nil
		case "enter":
			m.searching = false
			return m, nil
		case "backspace":
			r := []rune(st.search)
			if len(r) > 0 {
				st.search = string(r[:len(r)-1])
			}
			m.adjustWindow()
			return m, nil
		default:
			txt := msg.Text
			if txt == "" {
				if key == "space" {
					txt = " "
				} else if utf8.RuneCountInString(key) == 1 {
					txt = key
				}
			}
			if txt != "" {
				st.search = appendCapped(st.search, txt)
				m.adjustWindow()
			}
			return m, nil
		}
	}

	if key == "ctrl+c" {
		if m.opCancel != nil {
			m.opCancel()
		}
		if m.setupCancel != nil {
			m.setupCancel()
		}
		if m.shareCancel != nil {
			m.shareCancel()
		}
		return m, tea.Quit
	}

	if m.mode == modeSetup {
		return m.updateSetupKey(msg)
	}

	if m.mode == modeShareConfirm || m.mode == modeShareProgress || m.mode == modeShareResult {
		return m.updateShareKey(msg)
	}

	if m.mode == modeHome {
		m.homeNotice = ""
		switch key {
		case "q":
			return m, tea.Quit
		case "s":
			m.statusMsg = ""
			return m, m.openSetupCmd()
		case "j", "down":
			m.statusMsg = ""
			if m.homeCursor < len(m.entries)-1 {
				m.homeCursor++
			}
		case "k", "up":
			m.statusMsg = ""
			if m.homeCursor > 0 {
				m.homeCursor--
			}
		case "enter":
			if len(m.entries) == 0 || m.homeCursor < 0 || m.homeCursor >= len(m.entries) {
				return m, nil
			}
			if m.homeSetupNeeded {
				m.statusMsg = ""
				return m, m.openSetupCmd()
			}
			entry := m.entries[m.homeCursor]
			if entry.RootIndex < 0 || entry.RootIndex >= len(m.roots) {
				reason := strings.TrimSuffix(entry.DisabledReason, " — cannot open")
				if reason == "" {
					reason = "unavailable"
				}
				m.statusMsg = "Cannot open: " + reason
				return m, nil
			}
			m.rootIdx = entry.RootIndex
			m.mode = modeList
			m.searching = false
			m.help = false
			m.showDiff = false
			m.statusMsg = ""
			m.adjustWindow()
			return m, m.ensurePlanCmd(entry.RootIndex)
		}
		return m, nil
	}

	switch m.mode {
	case modeDeleteConfirm:
		switch key {
		case "q":
			return m, tea.Quit
		case "y", "Y":
			m.confirmedDeletes = make([]string, 0, len(m.deleteCandidates))
			for _, f := range m.deleteCandidates {
				m.confirmedDeletes = append(m.confirmedDeletes, f.path)
			}
			m.deleteCandidates = nil
			m.mode = modeModal
		case "n", "N":
			m.deleteCandidates = nil
			m.confirmedDeletes = nil
			if len(m.targets) == 0 {
				m.mode = modeList
				if m.action == actionPull {
					m.statusMsg = "nothing to pull"
				} else {
					m.statusMsg = "nothing to push"
				}
				return m, nil
			}
			m.mode = modeModal
		case "esc":
			m.deleteCandidates = nil
			m.confirmedDeletes = nil
			m.targets = nil
			m.mode = modeList
		}
		return m, nil
	case modeModal:
		switch key {
		case "q":
			return m, tea.Quit
		case "esc":
			m.mode = modeList
			m.targets = nil
			m.deleteCandidates = nil
			m.confirmedDeletes = nil
			return m, nil
		case "enter":
			m.mode = modeProgress
			deletes := []string(nil)
			if len(m.confirmedDeletes) > 0 {
				deletes = append(deletes, m.confirmedDeletes...)
			}
			m.prog = progressState{action: m.action, targets: m.targets, deletes: deletes, total: len(m.targets) + len(deletes)}
			if len(m.targets) > 0 {
				m.prog.current = m.targets[0].path
			} else if len(deletes) > 0 {
				m.prog.current = deletes[0]
			}
			if m.isMock() || m.backend == nil {
				return m, tickCmd()
			}
			return m, m.startOpCmd()
		}
		return m, nil
	case modeProgress:
		switch key {
		case "q":
			if m.opCancel != nil {
				m.opCancel()
			}
			return m, tea.Quit
		case "esc":
			if m.isMock() {
				m.mode = modeResult
				m.prog.current = ""
				m.resultText = fmt.Sprintf("%s stopped: done %d, failed %d (mock)", m.prog.action.verbLower(), m.prog.done, m.prog.failed)
				return m, nil
			}
			if m.opCancel != nil {
				m.opCancel()
			}
			return m, nil
		}
		return m, nil
	case modeResult:
		if key == "q" {
			return m, tea.Quit
		}
		m.mode = modeList
		m.resultText = ""
		m.targets = nil
		m.deleteCandidates = nil
		m.confirmedDeletes = nil
		return m, nil
	}

	if m.help {
		if key == "q" {
			return m, tea.Quit
		}
		m.help = false
		return m, nil
	}

	if key != "r" {
		m.statusMsg = ""
	}

	var outCmd tea.Cmd
	switch key {
	case "q":
		return m, tea.Quit
	case "tab":
		if m.rootIdx >= builtinRootCount {
			m.rootIdx = 0
		} else if builtinRootCount > 0 {
			m.rootIdx = (m.rootIdx + 1) % builtinRootCount
		}
		m.searching = false
		m.help = false
		m.mode = modeList
		m.showDiff = false
		m.adjustWindow()
		outCmd = m.ensurePlanCmd(m.rootIdx)
	case "shift+tab":
		if m.rootIdx >= builtinRootCount {
			m.rootIdx = builtinRootCount - 1
		} else if builtinRootCount > 0 {
			m.rootIdx = (m.rootIdx - 1 + builtinRootCount) % builtinRootCount
		}
		m.searching = false
		m.help = false
		m.mode = modeList
		m.showDiff = false
		m.adjustWindow()
		outCmd = m.ensurePlanCmd(m.rootIdx)
	case "j", "down":
		m.moveCursor(1)
	case "k", "up":
		m.moveCursor(-1)
	case "h":
		m.foldCurrent()
	case "l":
		m.unfoldCurrent()
	case "space", " ":
		m.toggleSelectCurrent()
	case "a":
		m.selectAllVisible()
	case "A", "shift+a":
		m.selectAllFiles()
	case "/":
		m.searching = true
	case "f":
		m.cycleFilter()
	case "d":
		m.showDiff = !m.showDiff
		m.adjustWindow()
	case "r":
		if m.isMock() {
			m.statusMsg = "refreshed (mock)"
		} else {
			m.statusMsg = ""
			outCmd = m.forcePlanCmd(m.rootIdx)
		}
		m.targets = nil
		m.deleteCandidates = nil
		m.confirmedDeletes = nil
	case "p":
		m.action = actionPush
		m.targets = m.collectTargets(actionPush)
		m.deleteCandidates = m.collectDeleteCandidates(actionPush)
		m.confirmedDeletes = nil
		if len(m.targets) == 0 && len(m.deleteCandidates) == 0 {
			m.deleteCandidates = nil
			m.statusMsg = "nothing to push"
			return m, nil
		}
		if len(m.deleteCandidates) > 0 {
			m.mode = modeDeleteConfirm
			return m, nil
		}
		m.mode = modeModal
	case "P", "shift+p":
		m.action = actionPull
		m.targets = m.collectTargets(actionPull)
		m.deleteCandidates = m.collectDeleteCandidates(actionPull)
		m.confirmedDeletes = nil
		if len(m.targets) == 0 && len(m.deleteCandidates) == 0 {
			m.deleteCandidates = nil
			m.statusMsg = "nothing to pull"
			return m, nil
		}
		if len(m.deleteCandidates) > 0 {
			m.mode = modeDeleteConfirm
			return m, nil
		}
		m.mode = modeModal
	case "?":
		m.help = true
	case "esc":
		root := m.root()
		if root != nil && root.state.search != "" {
			st := &root.state
			st.search = ""
			m.adjustWindow()
		} else if m.showDiff {
			m.showDiff = false
			m.adjustWindow()
		} else {
			m.mode = modeHome
			m.searching = false
			m.help = false
			m.statusMsg = ""
		}
	}
	return m, outCmd
}

func (m Model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	// Mouse mode only on the share-result screen, so clicking its Link
	// line can copy; every other screen keeps MouseModeNone so the
	// terminal's own text selection keeps working there.
	if m.mode == modeShareResult {
		v.MouseMode = tea.MouseModeCellMotion
	}
	// Bracketed paste is on by default in Bubble Tea v2 (this flag
	// only disables it); keep it explicit so terminals send Ctrl+V
	// pastes as tea.PasteMsg instead of bare keystrokes.
	v.DisableBracketedPasteMode = false
	return v
}

func runeLen(s string) int { return utf8.RuneCountInString(s) }

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	return string(r[:max-1]) + "…"
}

func formatSize(b int64) string {
	switch {
	case b < 1024:
		return fmt.Sprintf("%d B", b)
	case b < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(b)/1024)
	default:
		return fmt.Sprintf("%.1f MB", float64(b)/(1024*1024))
	}
}

func (m Model) headerLine() string {
	w0 := m.effectiveWidth()
	root := m.root()
	if root == nil {
		return truncateRunes("r2-sync", w0)
	}
	leftPlain := fmt.Sprintf("r2-sync   %s -> %s", stripTerminalControl(root.name), stripTerminalControl(root.prefix))
	rightPlain := "[tab] root"
	w := m.effectiveWidth()
	if runeLen(leftPlain)+1+runeLen(rightPlain) > w {
		return truncateRunes(leftPlain, w)
	}
	pad := w - runeLen(leftPlain) - runeLen(rightPlain)
	return styleBold.Render(leftPlain) + strings.Repeat(" ", pad) + styleGray.Render(rightPlain)
}

func (m Model) summaryLine() string {
	var counts [4]int
	var tops []*node
	if root := m.root(); root != nil {
		tops = root.tops
	}
	for _, f := range allFilesOf(tops) {
		if f != nil && f.status >= statusLocalOnly && f.status <= statusSynced {
			counts[f.status]++
		}
	}
	plain := fmt.Sprintf("+ local %d    ~ differs %d    - remote %d    = synced %d",
		counts[statusLocalOnly], counts[statusDiffers], counts[statusRemoteOnly], counts[statusSynced])
	w := m.effectiveWidth()
	if runeLen(plain) > w {
		return truncateRunes(plain, w)
	}
	return strings.Join([]string{
		styleGreen.Render(fmt.Sprintf("+ local %d", counts[statusLocalOnly])),
		styleYellow.Render(fmt.Sprintf("~ differs %d", counts[statusDiffers])),
		styleBlue.Render(fmt.Sprintf("- remote %d", counts[statusRemoteOnly])),
		styleGray.Render(fmt.Sprintf("= synced %d", counts[statusSynced])),
	}, "    ")
}

func (m Model) separatorLine() string {
	return strings.Repeat("─", m.effectiveWidth())
}

func (m Model) rowLine(globalIdx int, n *node) string {
	if n == nil {
		return ""
	}
	w := m.effectiveWidth()
	root := m.root()
	cursor := -1
	if root != nil {
		cursor = root.state.cursor
	}
	prefix := "  "
	if globalIdx == cursor {
		prefix = " >"
	}
	indent := strings.Repeat("  ", n.depth)
	foldIcon := "  "
	nameDisp := stripTerminalControl(n.name)
	var rightPlain, rightStyled, symStr string
	if n.isDir {
		nameDisp = stripTerminalControl(n.name) + "/"
		if n.folded {
			foldIcon = "▸ "
		} else {
			foldIcon = "▾ "
		}
		files, counts, _, _, effSum := aggregate(n)
		ms := mainStatus(counts)
		symStr = ""
		rightPlain = fmt.Sprintf("%s %d · %s", ms.symbol(), len(files), formatSize(effSum))
		rightStyled = ms.style().Render(ms.symbol()) + fmt.Sprintf(" %d · %s", len(files), formatSize(effSum))
	} else {
		if n.remoteMissing {
			nameDisp += " MISSING-OBJ"
		}
		symStr = n.status.symbol() + " "
		rightPlain = formatSize(n.effectiveSize())
		rightStyled = styleGray.Render(rightPlain)
	}
	checkbox := m.checkboxOf(n)
	nameStyled := nameDisp
	if globalIdx == cursor {
		nameStyled = styleBold.Render(nameDisp)
	}
	var b strings.Builder
	b.WriteString(prefix)
	b.WriteString(indent)
	b.WriteString(foldIcon)
	b.WriteString(checkbox)
	if !n.isDir {
		b.WriteString(n.status.coloredSymbol())
		b.WriteString(" ")
	}
	b.WriteString(nameStyled)

	leftPlainLen := runeLen(prefix + indent + foldIcon + checkbox + symStr + nameDisp)
	rightLen := runeLen(rightPlain)
	if leftPlainLen+1+rightLen > w {
		plainLeft := prefix + indent + foldIcon + checkbox + symStr + nameDisp
		avail := w - rightLen - 1
		if avail < 1 {
			return truncateRunes(plainLeft, w)
		}
		return truncateRunes(plainLeft, avail) + " " + rightPlain
	}
	pad := w - leftPlainLen - rightLen
	return b.String() + strings.Repeat(" ", pad) + rightStyled
}

func hashOrDash(s string) string {
	if s == "" {
		return "-"
	}
	return stripTerminalControl(s)
}

func sizeOrDash(b int64) string {
	if b == 0 {
		return "-"
	}
	return formatSize(b)
}

func (m Model) diffLines() []string {
	n, ok := m.currentNode()
	if !ok {
		return []string{"diff: (no files)"}
	}
	if n.isDir {
		files, counts, localSum, remoteSum, _ := aggregate(n)
		pushN := counts[statusLocalOnly] + counts[statusDiffers]
		pullN := counts[statusRemoteOnly] + counts[statusDiffers]
		return []string{
			fmt.Sprintf("diff: %s/  (folder)", stripTerminalControl(n.path)),
			fmt.Sprintf("  files %d   + %d  ~ %d  - %d  = %d", len(files), counts[statusLocalOnly], counts[statusDiffers], counts[statusRemoteOnly], counts[statusSynced]),
			fmt.Sprintf("  local : %s   remote: %s", formatSize(localSum), formatSize(remoteSum)),
			fmt.Sprintf("  push: %d file(s)   pull: %d file(s)", pushN, pullN),
		}
	}
	var act string
	switch n.status {
	case statusSynced:
		act = "  push: no change   pull: no change"
	case statusLocalOnly:
		act = "  push: upload new   pull: no change"
	case statusRemoteOnly:
		act = "  push: no change   pull: download new"
	case statusDiffers:
		act = "  push: overwrite remote   pull: overwrite local"
	}
	diffTitle := fmt.Sprintf("diff: %s  %s", stripTerminalControl(n.path), n.status.coloredSymbol()+" "+n.status.label())
	if n.remoteMissing {
		diffTitle += " MISSING-OBJ"
	}
	return []string{
		diffTitle,
		fmt.Sprintf("  local : %s  %s", sizeOrDash(n.localSize), hashOrDash(n.localHash)),
		fmt.Sprintf("  remote: %s  %s", sizeOrDash(n.remoteSize), hashOrDash(n.remoteHash)),
		act,
	}
}

func (m Model) statusLine(visLen int) string {
	root := m.root()
	var st rootState
	if root != nil {
		st = root.state
	}
	sel := m.selectedFiles()
	var selSize int64
	for _, f := range sel {
		selSize += f.effectiveSize()
	}
	left := fmt.Sprintf("%d selected (%s)  filter:%s", len(sel), formatSize(selSize), st.filter.label())
	if st.search != "" {
		left += fmt.Sprintf("  /%s", stripTerminalControl(st.search))
	}
	if m.searching {
		left += " (searching)"
	}
	if m.statusMsg != "" {
		left += "  " + stripTerminalControl(m.statusMsg)
	}
	pos := 0
	if visLen > 0 {
		pos = st.cursor + 1
	}
	right := fmt.Sprintf("%d / %d", pos, visLen)
	w := m.effectiveWidth()
	if runeLen(left)+1+runeLen(right) > w {
		avail := w - runeLen(right) - 1
		if avail > 3 {
			return truncateRunes(left, avail) + " " + styleGray.Render(right)
		}
		return truncateRunes(left, w)
	}
	pad := w - runeLen(left) - runeLen(right)
	return left + strings.Repeat(" ", pad) + styleGray.Render(right)
}

func (m Model) listRender() string {
	w := m.effectiveWidth()
	vis := m.visibleNodes()
	lines := []string{
		m.headerLine(),
		m.summaryLine(),
		m.separatorLine(),
	}
	if len(vis) == 0 {
		lines = append(lines, "  (no files match)")
	} else {
		vh := m.visibleHeight()
		start := 0
		if root := m.root(); root != nil {
			start = root.state.offset
		}
		if start < 0 {
			start = 0
		}
		if start > len(vis)-1 {
			start = len(vis) - 1
		}
		end := start + vh
		if end > len(vis) {
			end = len(vis)
		}
		for i := start; i < end; i++ {
			lines = append(lines, m.rowLine(i, vis[i]))
		}
	}
	if m.showDiff {
		lines = append(lines, m.diffLines()...)
	}
	lines = append(lines, m.separatorLine())
	lines = append(lines, m.statusLine(len(vis)))
	lines = append(lines, truncateRunes("j/k move  h/l fold  space select  a/A all  / search  f filter", w))
	lines = append(lines, truncateRunes("p push    P pull    d diff        r refresh        ? help   q quit", w))
	return strings.Join(lines, "\n")
}

func (m Model) modalCounts() (newN int, newSize int64, overN int, overSize int64) {
	for _, f := range m.targets {
		size := f.localSize
		if m.action == actionPull {
			size = f.remoteSize
		}
		if f.status == statusDiffers {
			overN++
			overSize += size
		} else if m.action == actionPush && f.status == statusLocalOnly {
			newN++
			newSize += size
		} else if m.action == actionPull && f.status == statusRemoteOnly {
			newN++
			newSize += size
		}
	}
	return newN, newSize, overN, overSize
}

func (m Model) deleteConfirmRender() string {
	w := m.effectiveWidth()
	n := len(m.deleteCandidates)
	warnStyle := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("3"))
	dangerStyle := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("1"))

	var title, count, footerPlain, footerStyled string
	if m.action == actionPull {
		title = "Missing on remote — delete local copy too?"
		count = fmt.Sprintf("%d file(s) on this machine but not on remote", n)
		footerPlain = "[y] delete local   [n] keep local   [esc] cancel"
		footerStyled = dangerStyle.Render("[y] delete local") + "   " +
			styleGreen.Render("[n] keep local") + "   " +
			styleGray.Render("[esc] cancel")
	} else {
		title = "Deleted locally — delete from remote too?"
		count = fmt.Sprintf("%d file(s) missing locally but still in remote manifest", n)
		footerPlain = "[y] delete on remote   [n] keep remote   [esc] cancel"
		footerStyled = dangerStyle.Render("[y] delete on remote") + "   " +
			styleGreen.Render("[n] keep remote") + "   " +
			styleGray.Render("[esc] cancel")
	}
	titlePlain := "  ! " + title
	titleLine := truncateRunes(titlePlain, w)
	if runeLen(titlePlain) <= w {
		titleLine = "  " + dangerStyle.Render("!") + " " + warnStyle.Render(title)
	}
	countPlain := "    " + count
	countLine := truncateRunes(countPlain, w)
	if runeLen(countPlain) <= w {
		countLine = "    " + styleBlue.Render(count)
	}

	lines := []string{m.headerLine(), "", titleLine, countLine, ""}

	const maxShown = 8
	totalW := w
	if totalW > 74 {
		totalW = 74
	}
	innerW := totalW - 2
	if innerW < 12 {
		innerW = 12
	}
	leftPad := 0
	if w > totalW {
		leftPad = (w - totalW) / 2
	}
	pad := strings.Repeat(" ", leftPad)
	border := func(s string) string { return styleYellow.Render(s) }
	boxLine := func(plain, styled string) string {
		if runeLen(plain) > innerW {
			plain = truncateRunes(plain, innerW)
			styled = plain
		}
		spaces := innerW - runeLen(plain)
		if spaces < 0 {
			spaces = 0
		}
		return pad + border("│") + styled + strings.Repeat(" ", spaces) + border("│")
	}

	lines = append(lines, pad+border("┌"+strings.Repeat("─", innerW)+"┐"))
	for i, f := range m.deleteCandidates {
		if i >= maxShown {
			break
		}
		path := stripTerminalControl(f.path)
		plain := "  " + path
		styled := plain
		if runeLen(plain) <= innerW {
			if slash := strings.LastIndex(path, "/"); slash >= 0 {
				styled = "  " + styleGray.Render(path[:slash+1]) + styleBold.Render(path[slash+1:])
			} else {
				styled = "  " + styleBold.Render(path)
			}
		}
		lines = append(lines, boxLine(plain, styled))
	}
	if n > maxShown {
		overflow := fmt.Sprintf("  ... and %d more", n-maxShown)
		plain := truncateRunes(overflow, innerW)
		styled := plain
		if runeLen(overflow) <= innerW {
			styled = "  " + styleGray.Render(fmt.Sprintf("... and %d more", n-maxShown))
		}
		lines = append(lines, boxLine(plain, styled))
	}
	lines = append(lines, pad+border("└"+strings.Repeat("─", innerW)+"┘"))

	footerLine := truncateRunes("  "+footerPlain, w)
	if runeLen("  "+footerPlain) <= w {
		footerLine = "  " + footerStyled
	}
	lines = append(lines, "", footerLine)
	return strings.Join(lines, "\n")
}

func (m Model) modalRender() string {
	w := m.effectiveWidth()
	prefix := ""
	if root := m.root(); root != nil {
		prefix = stripTerminalControl(root.prefix)
	}
	newN, newSize, overN, overSize := m.modalCounts()
	title := fmt.Sprintf("%s %s", m.action.titlePhrase(), prefix)
	bodyNew := fmt.Sprintf("  %d new (%s)", newN, formatSize(newSize))
	bodyOver := fmt.Sprintf("  %d overwrite (%s)", overN, formatSize(overSize))
	deleteN := len(m.confirmedDeletes)
	bodyDel := fmt.Sprintf("  %d delete", deleteN)
	if m.action == actionPull {
		bodyDel = fmt.Sprintf("  %d delete local", deleteN)
	}
	bodyDelStyled := ""
	if deleteN > 0 {
		bodyDelStyled = styleRed.Render(bodyDel)
	}
	bodyFoot := fmt.Sprintf("  [enter] %s   [esc] cancel", m.action.verbLower())

	innerW := 44
	totalW := 46
	if w < totalW {
		totalW = w
		if totalW < 20 {
			totalW = 20
		}
		innerW = totalW - 2
	}
	titleDisp := truncateRunes(title, innerW-5)
	if titleDisp == "" {
		titleDisp = title
	}
	dashes := innerW - runeLen(titleDisp) - 3
	if dashes < 0 {
		dashes = 0
	}
	leftPad := 0
	if w > totalW {
		leftPad = (w - totalW) / 2
	}
	pad := strings.Repeat(" ", leftPad)
	top := pad + "┌─ " + styleBold.Render(titleDisp) + " " + strings.Repeat("─", dashes) + "┐"
	boxLine := func(plain, styled string) string {
		if styled == "" {
			styled = plain
		}
		plainDisp := truncateRunes(plain, innerW)
		spaces := innerW - runeLen(plainDisp)
		if spaces < 0 {
			spaces = 0
		}
		return pad + "│" + styled + strings.Repeat(" ", spaces) + "│"
	}
	bottom := pad + "└" + strings.Repeat("─", innerW) + "┘"
	lines := []string{
		m.headerLine(),
		"",
		top,
		boxLine(bodyNew, ""),
		boxLine(bodyOver, styleRed.Render(bodyOver)),
		boxLine(bodyDel, bodyDelStyled),
		boxLine(bodyFoot, ""),
		bottom,
	}
	return strings.Join(lines, "\n")
}

const progressBarWidth = 16

// renderProgressBar draws a fixed-width bar with block shades: █ for
// completed cells, ▒/▓ for the boundary cell and ░ for remaining cells.
func renderProgressBar(processed, total, width int) string {
	if width <= 0 {
		return ""
	}
	if total <= 0 || processed <= 0 {
		return styleGray.Render(strings.Repeat("░", width))
	}
	if processed >= total {
		return styleGreen.Render(strings.Repeat("█", width))
	}
	scaled := processed * width
	full := scaled / total
	rem := scaled % total
	if full > width {
		full = width
	}
	var b strings.Builder
	used := 0
	if full > 0 {
		b.WriteString(styleGreen.Render(strings.Repeat("█", full)))
		used = full
	}
	if rem > 0 && full < width {
		ch := "▒"
		if rem*2 >= total {
			ch = "▓"
		}
		b.WriteString(styleYellow.Render(ch))
		used++
	}
	if rest := width - used; rest > 0 {
		b.WriteString(styleGray.Render(strings.Repeat("░", rest)))
	}
	return b.String()
}

func (m Model) progressRender() string {
	w := m.effectiveWidth()
	processed := m.prog.done + m.prog.failed
	bar := renderProgressBar(processed, m.prog.total, progressBarWidth)
	failedText := fmt.Sprintf("%d failed", m.prog.failed)
	if m.prog.failed > 0 {
		failedText = styleRed.Render(failedText)
	}
	current := m.prog.current
	if current == "" {
		current = "(done)"
	}
	lines := []string{
		m.headerLine(),
		"",
		fmt.Sprintf("%s  [%s]  %d/%d   %s", m.prog.action.progressVerb(), bar, processed, m.prog.total, failedText),
		truncateRunes("  "+stripTerminalControl(current), w),
		"",
		"[esc] stop",
	}
	return strings.Join(lines, "\n")
}

func (m Model) resultRender() string {
	w := m.effectiveWidth()
	return strings.Join([]string{
		m.headerLine(),
		"",
		truncateRunes(stripTerminalControl(m.resultText), w),
		"",
		"any other key: back to list   q: quit",
	}, "\n")
}

func (m Model) refreshHelpLine() string {
	if m.isMock() {
		return "r              refresh (mock)"
	}
	return "r              refresh"
}

func (m Model) helpRender() string {
	lines := []string{
		m.headerLine(),
		"",
		styleBold.Render("Help"),
		"j/k, arrows    move",
		"h / l          fold / unfold",
		"space          select row (folder: all descendants)",
		"a              select all visible",
		"A              select all files",
		"tab/shift+tab  switch root",
		"/              search (esc clears, enter keeps)",
		"f              cycle filter",
		"d              diff pane",
		m.refreshHelpLine(),
		"p / P          push / pull",
		"?              help",
		"q / ctrl+c     quit",
		"",
		styleGreen.Render("+") + " local-only    " + styleYellow.Render("~") + " differs",
		styleBlue.Render("-") + " remote-only   " + styleGray.Render("=") + " synced",
		"[x] selected   [-] partial   [ ] none",
		"",
		"[esc] close   q quit",
	}
	return strings.Join(lines, "\n")
}

func (m Model) homeEntryLine(idx int, e HomeEntry, titleCol int, w int) string {
	prefix := "  "
	if idx == m.homeCursor {
		prefix = "> "
	}
	title := stripTerminalControl(e.Title)
	path := stripTerminalControl(e.DisplayPath)
	if strings.TrimSpace(path) == "" {
		path = "(no path set)"
	}
	disabled := e.RootIndex < 0 || m.homeSetupNeeded
	suffix := ""
	if disabled {
		suffix = " (unavailable)"
	}
	pad := titleCol - runeLen(title)
	if pad < 0 {
		pad = 0
	}
	titlePadded := title + strings.Repeat(" ", pad)
	plain := prefix + titlePadded + path + suffix
	if runeLen(plain) > w {
		return truncateRunes(plain, w)
	}
	if disabled {
		return styleGray.Render(plain)
	}
	titleStyled := styleBold.Render(titlePadded)
	pathStyled := styleGray.Render(path)
	if idx == m.homeCursor {
		titleStyled = styleMenuCursor.Render(titlePadded)
		pathStyled = path
	}
	return prefix + titleStyled + pathStyled + suffix
}

func (m Model) homeHeaderLines(w int) []string {
	left := "r2-sync"
	label := "R2 disconnected"
	st := styleRed
	if m.homeConn {
		label = "R2 connected"
		if m.isMock() {
			label += " (mock)"
		}
		st = styleGreen
	}
	right := "* " + label
	if runeLen(left)+1+runeLen(right) <= w {
		pad := w - runeLen(left) - runeLen(right)
		return []string{styleBold.Render(left) + strings.Repeat(" ", pad) + st.Render(right)}
	}
	lines := []string{styleBold.Render(truncateRunes(left, w))}
	if runeLen(right) > w {
		lines = append(lines, st.Render(truncateRunes(right, w)))
	} else {
		lines = append(lines, strings.Repeat(" ", w-runeLen(right))+st.Render(right))
	}
	return lines
}

func (m Model) lastSyncText() string {
	if m.homeLastSync.IsZero() {
		return "Last sync unknown"
	}
	d := time.Since(m.homeLastSync)
	switch {
	case d < time.Minute:
		return "Last sync just now"
	case d < time.Hour:
		n := int(d / time.Minute)
		if n == 1 {
			return "Last sync 1 minute ago"
		}
		return fmt.Sprintf("Last sync %d minutes ago", n)
	case d < 24*time.Hour:
		n := int(d / time.Hour)
		if n == 1 {
			return "Last sync 1 hour ago"
		}
		return fmt.Sprintf("Last sync %d hours ago", n)
	default:
		n := int(d / (24 * time.Hour))
		if n == 1 {
			return "Last sync 1 day ago"
		}
		return fmt.Sprintf("Last sync %d days ago", n)
	}
}

func (m Model) homeRender() string {
	w := m.effectiveWidth()
	lines := m.homeHeaderLines(w)
	welcome := fmt.Sprintf("Welcome back, %s. %s", stripTerminalControl(m.homeUserName), m.lastSyncText())
	lines = append(lines, truncateRunes(welcome, w))
	if m.homeSetupNeeded {
		plain := "▲ R2 not configured"
		if len(m.homeMissing) > 0 {
			plain += " — missing: " + strings.Join(m.homeMissing, ", ")
		}
		plain += " — press s to set up"
		plain = stripTerminalControl(plain)
		if runeLen(plain) > w {
			lines = append(lines, truncateRunes(plain, w))
		} else {
			lines = append(lines, styleYellow.Render(plain))
		}
	} else if m.homeLoaded && !m.homeConn {
		plain := "▲ R2 disconnected — press s to edit settings"
		if runeLen(plain) > w {
			lines = append(lines, truncateRunes(plain, w))
		} else {
			lines = append(lines, styleYellow.Render(plain))
		}
	}
	if m.homeConfigWarning != "" {
		plain := "▲ " + stripTerminalControl(m.homeConfigWarning)
		if runeLen(plain) > w {
			lines = append(lines, truncateRunes(plain, w))
		} else {
			lines = append(lines, styleYellow.Render(plain))
		}
	}
	if m.homeNotice != "" {
		notice := stripTerminalControl(m.homeNotice)
		if runeLen(notice) > w {
			lines = append(lines, truncateRunes(notice, w))
		} else {
			lines = append(lines, styleGreen.Render(notice))
		}
	}
	lines = append(lines, "")
	titleCol := 0
	for _, e := range m.entries {
		if n := runeLen(stripTerminalControl(e.Title)); n > titleCol {
			titleCol = n
		}
	}
	titleCol += 3
	for i, e := range m.entries {
		lines = append(lines, m.homeEntryLine(i, e, titleCol, w))
	}
	var warnLines []string
	for _, e := range m.entries {
		text := ""
		st := styleYellow
		if e.DisabledReason != "" {
			text = e.DisabledReason
			st = styleRed
		} else if e.Note != "" {
			text = e.Note
		}
		if text == "" {
			continue
		}
		plain := stripTerminalControl("▲ " + e.Title + ": " + text)
		if runeLen(plain) > w {
			plain = truncateRunes(plain, w)
			warnLines = append(warnLines, plain)
			continue
		}
		warnLines = append(warnLines, st.Render(plain))
	}
	if len(warnLines) > 0 {
		lines = append(lines, "")
		lines = append(lines, warnLines...)
	}
	if m.statusMsg != "" {
		lines = append(lines, truncateRunes(stripTerminalControl(m.statusMsg), w))
	}
	lines = append(lines, "")
	lines = append(lines, styleDropHint.Render(truncateRunes("  Drag Drop Here To Share File / Folder", w)))
	lines = append(lines, m.separatorLine())
	footer := "j/k move  enter open  q quit"
	if m.homeSetupNeeded {
		footer = "j/k move  s/enter set up  q quit"
	} else if m.homeLoaded && !m.homeConn {
		footer = "j/k move  enter open  s settings  q quit"
	}
	lines = append(lines, truncateRunes(footer, w))
	return strings.Join(lines, "\n")
}

func (m Model) setupRender() string {
	w := m.effectiveWidth()
	lines := m.homeHeaderLines(w)
	lines = append(lines, "")
	lines = append(lines, styleBold.Render(truncateRunes("R2 Setup", w)))
	lines = append(lines, truncateRunes("Enter your R2 settings. They are saved to .env.", w))
	lines = append(lines, "")
	if len(m.setupFields) == 0 {
		lines = append(lines, truncateRunes("No setup fields available.", w))
	}
	for i, f := range m.setupFields {
		marker := "  "
		if i == m.setupFocus {
			marker = "> "
		}
		label := stripTerminalControl(f.label)
		if label == "" {
			label = stripTerminalControl(f.key)
		}
		value := f.value
		if f.masked {
			// Fixed-length mask: never reveal the real secret length.
			value = ""
			if f.value != "" {
				value = strings.Repeat("•", 12)
			}
		} else {
			value = stripTerminalControl(value)
		}
		if i == m.setupFocus {
			value += "_"
		}
		hint := ""
		if f.required {
			hint = " (required)"
		} else if f.masked {
			hint = " (blank keeps existing)"
		}
		plain := marker + label + ": " + value + hint
		if runeLen(plain) > w {
			lines = append(lines, truncateRunes(plain, w))
		} else if i == m.setupFocus {
			lines = append(lines, styleMenuCursor.Render(plain))
		} else {
			lines = append(lines, plain)
		}
	}
	if m.setupBusy {
		lines = append(lines, "")
		lines = append(lines, truncateRunes("Saving...", w))
	}
	if m.setupErr != "" {
		lines = append(lines, "")
		lines = append(lines, styleRed.Render(truncateRunes(stripTerminalControl(m.setupErr), w)))
	}
	lines = append(lines, m.separatorLine())
	lines = append(lines, truncateRunes("tab/up/down choose  enter save  esc cancel  ctrl+c quit", w))
	return strings.Join(lines, "\n")
}

func (m Model) shareExpiryLabel() string {
	if m.shareExpiryIdx < 0 || m.shareExpiryIdx >= len(shareExpiryLadder) {
		return shareExpiryLadder[shareDefaultExpiryIdx].label
	}
	return shareExpiryLadder[m.shareExpiryIdx].label
}

func (m Model) shareConfirmRender() string {
	w := m.effectiveWidth()
	lines := []string{
		styleBold.Render("r2-sync"),
		"",
		styleBold.Render("Share file"),
		truncateRunes("  "+stripTerminalControl(m.sharePath), w),
	}
	if m.shareExtraCount > 0 {
		lines = append(lines, truncateRunes(fmt.Sprintf("  (+%d more path(s) ignored — only the first will be shared)", m.shareExtraCount), w))
	}
	var segs []string
	segs = append(segs, "  Expires:")
	for i, opt := range shareExpiryLadder {
		if i == m.shareExpiryIdx {
			segs = append(segs, styleMenuCursor.Render(">"+opt.label))
		} else {
			segs = append(segs, styleGray.Render(opt.label))
		}
	}
	lines = append(lines, truncateRunes(strings.Join(segs, " "), w))
	lines = append(lines, truncateRunes("Files excluded by your share policy will be skipped and listed afterwards.", w))
	if m.shareErr != "" {
		lines = append(lines, styleRed.Render(truncateRunes(stripTerminalControl(m.shareErr), w)))
	}
	lines = append(lines, m.separatorLine())
	lines = append(lines, truncateRunes("tab/↑↓ choose  1-6 jump  enter share  esc cancel", w))
	return strings.Join(lines, "\n")
}

func (m Model) shareProgressRender() string {
	w := m.effectiveWidth()
	base := stripTerminalControl(filepath.Base(m.sharePath))
	if base == "" || base == "." || base == "/" {
		base = stripTerminalControl(m.sharePath)
	}
	bar := renderProgressBar(m.shareDone, m.shareTotal, progressBarWidth)
	lines := []string{
		styleBold.Render("r2-sync"),
		"",
		styleBold.Render(truncateRunes("Sharing "+base, w)),
		ansi.Truncate(fmt.Sprintf("  [%s]  %d/%d", bar, m.shareDone, m.shareTotal), w, "…"),
	}
	if m.shareRelPath != "" {
		lines = append(lines, truncateRunes("  "+stripTerminalControl(m.shareRelPath), w))
	}
	lines = append(lines, m.separatorLine())
	lines = append(lines, truncateRunes("esc cancel", w))
	return strings.Join(lines, "\n")
}

// shareLinkBase returns the visible file name for a share result: the last
// path segment of the object Key (keys always use forward slashes), falling
// back to the dropped local path, then a generic label.
func (m Model) shareLinkBase() string {
	base := m.shareResult.Key
	if i := strings.LastIndex(base, "/"); i >= 0 {
		base = base[i+1:]
	}
	if base == "" {
		base = filepath.Base(m.sharePath)
	}
	if base == "" || base == "." || base == "/" {
		base = "link"
	}
	return stripTerminalControl(base)
}

// shareLinkLine renders the result link without printing the full URL: the
// visible text is "Link: <basename>" plus a short hint, and (while the link
// is live) the basename carries an OSC 8 hyperlink to the full URL so
// Ctrl+Click opens it (handled by the terminal). After a native copy the
// hint reads "✓ Copied — paste it anywhere"; after an OSC 52 fallback it
// reads "✓ Copy sent to terminal" so a failed paste is not promised.
// The visible text is truncated to the terminal width with the
// ANSI-aware ansi.Truncate before any escape sequences are added, so a
// narrow terminal can never cut an escape sequence in half.
// shareLinkLine also returns the clickable column range [colStart, colEnd)
// of the whole visible Link line (the click target is the entire line).
func (m Model) shareLinkLine(w int) (string, int, int) {
	prefix := "Link: "
	suffix := " (Ctrl+Click to open)"
	switch {
	case m.shareRevoked:
		suffix = " (revoked)"
	case m.shareCopying:
		suffix = " (copying…)"
	case m.shareCopied && m.shareCopyFallback:
		suffix = " ✓ Copy sent to terminal"
	case m.shareCopied:
		suffix = " ✓ Copied — paste it anywhere"
	}
	avail := w - ansi.StringWidth(prefix) - ansi.StringWidth(suffix)
	if avail < 8 {
		suffix = ""
		avail = w - ansi.StringWidth(prefix)
	}
	if avail < 1 {
		avail = 1
	}
	disp := ansi.Truncate(m.shareLinkBase(), avail, "…")
	colEnd := ansi.StringWidth(prefix) + ansi.StringWidth(disp) + ansi.StringWidth(suffix)
	if w > 0 && colEnd > w {
		colEnd = w
	}
	if m.shareRevoked {
		return styleGray.Render(ansi.Truncate(prefix+disp+suffix, w, "…")), 0, colEnd
	}
	if m.shareResult.URL == "" {
		return ansi.Truncate(prefix+disp+suffix, w, "…"), 0, colEnd
	}
	linkStyle := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("6")).Hyperlink(m.shareResult.URL)
	return prefix + linkStyle.Render(disp) + suffix, 0, colEnd
}

// shareResultLines builds the result screen lines and reports the index
// of the Link line (-1 when there is none, e.g. the share-failed screen)
// plus the clickable visible column range [colStart, colEnd) of the whole
// Link line.
// Rendering and mouse hit-testing share this so the click row/columns
// can never drift from what is on screen.
func (m Model) shareResultLines() ([]string, int, int, int) {
	w := m.effectiveWidth()
	lines := []string{
		styleBold.Render("r2-sync"),
		"",
	}
	if m.shareErr != "" && m.shareResult.URL == "" {
		lines = append(lines, styleBold.Render("Share failed"))
		lines = append(lines, styleRed.Render(truncateRunes(stripTerminalControl(m.shareErr), w)))
		lines = append(lines, m.separatorLine())
		lines = append(lines, truncateRunes("esc back", w))
		return lines, -1, 0, 0
	}
	lines = append(lines, styleBold.Render("Link ready"))
	linkRow := len(lines)
	linkLine, colStart, colEnd := m.shareLinkLine(w)
	lines = append(lines, linkLine)
	lines = append(lines, truncateRunes(fmt.Sprintf("Expires: %s (%s)", m.shareResult.ExpiresAt.Format(time.RFC3339), m.shareExpiryLabel()), w))
	if m.shareResult.Key != "" {
		lines = append(lines, styleGray.Render(truncateRunes("Key: "+stripTerminalControl(m.shareResult.Key), w)))
	}
	lines = append(lines, truncateRunes(fmt.Sprintf("Files: %d  Size: %s", m.shareResult.Files, formatSize(m.shareResult.Bytes)), w))
	if len(m.shareResult.Skipped) > 0 {
		lines = append(lines, "Skipped by share policy:")
		shown := m.shareResult.Skipped
		if len(shown) > 8 {
			lines = append(lines, func() []string {
				out := make([]string, 0, 9)
				for _, s := range shown[:8] {
					out = append(out, truncateRunes("  "+stripTerminalControl(s), w))
				}
				out = append(out, truncateRunes(fmt.Sprintf("… and %d more", len(shown)-8), w))
				return out
			}()...)
		} else {
			for _, s := range shown {
				lines = append(lines, truncateRunes("  "+stripTerminalControl(s), w))
			}
		}
	}
	if runeLen("Anyone with this link can download this file until it expires.") > w {
		lines = append(lines, truncateRunes("Anyone with this link can download this file until it expires.", w))
	} else {
		lines = append(lines, styleYellow.Render("Anyone with this link can download this file until it expires."))
	}
	if m.shareRevoked {
		lines = append(lines, styleGreen.Render(truncateRunes("Link revoked — the uploaded object was deleted.", w)))
	}
	if m.shareBusy {
		lines = append(lines, truncateRunes("Revoking...", w))
	}
	if m.shareErr != "" {
		lines = append(lines, styleRed.Render(truncateRunes(stripTerminalControl(m.shareErr), w)))
	}
	if m.shareCopying {
		lines = append(lines, truncateRunes("Copying to clipboard...", w))
	}
	if m.shareCopied && !m.shareCopyFallback {
		lines = append(lines, styleGreen.Render(truncateRunes("Link copied", w)))
	}
	if m.shareCopyFallback {
		lines = append(lines, styleYellow.Render(truncateRunes("Terminal clipboard fallback (OSC 52) — paste may be empty", w)))
		if m.shareCopyErr != "" {
			lines = append(lines, styleYellow.Render(truncateRunes("Clipboard tool: "+m.shareCopyErr, w)))
		}
		lines = append(lines, styleGray.Render(truncateRunes("Linux: install wl-clipboard (Wayland) or xclip/xsel (X11)", w)))
	}
	lines = append(lines, m.separatorLine())
	lines = append(lines, truncateRunes("c copy link  d revoke link  esc back", w))
	return lines, linkRow, colStart, colEnd
}

func (m Model) shareResultRender() string {
	lines, _, _, _ := m.shareResultLines()
	return strings.Join(lines, "\n")
}

func (m Model) render() string {
	switch m.mode {
	case modeHome:
		return m.homeRender()
	case modeDeleteConfirm:
		return m.deleteConfirmRender()
	case modeModal:
		return m.modalRender()
	case modeProgress:
		return m.progressRender()
	case modeResult:
		return m.resultRender()
	case modeSetup:
		return m.setupRender()
	case modeShareConfirm:
		return m.shareConfirmRender()
	case modeShareProgress:
		return m.shareProgressRender()
	case modeShareResult:
		return m.shareResultRender()
	}
	if m.help {
		return m.helpRender()
	}
	return m.listRender()
}
