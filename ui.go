package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Colours follow the user's light gitui theme.
var (
	colText   = lipgloss.Color("#1e1e2e")
	colMuted  = lipgloss.Color("#6c6f85")
	colBar    = lipgloss.Color("#ccd0da")
	colSel    = lipgloss.Color("#bcc0cc")
	colAccent = lipgloss.Color("#1e66f5")
	colGreen  = lipgloss.Color("#2b8a1e")
	colRed    = lipgloss.Color("#d20f39")
	colYellow = lipgloss.Color("#b26a00")

	mutedStyle = lipgloss.NewStyle().Foreground(colMuted)
	barStyle   = lipgloss.NewStyle().Foreground(colText).Background(colBar)
)

const minRefresh = time.Second

type (
	statusMsg struct {
		seq  int
		st   Status
		err  error
		took time.Duration
	}
	tickMsg struct{ seq int }
	diffMsg struct {
		tab       tab
		seq       int
		unchanged bool
		hash      [32]byte
		lines     []string
		truncated bool
		err       error
	}
	opMsg struct{ err error }
)

type diffKey struct {
	entry Entry
	full  bool
}

// tab is a view of the window: the working tree status or the log.
type tab int

const (
	tabStatus tab = iota
	tabLog
)

// diffPane is the diff panel of one tab.
type diffPane struct {
	key       *diffKey // what the panel shows or is loading
	seq       int
	loading   bool
	cancel    context.CancelFunc
	hasDiff   bool
	hash      [32]byte
	lines     []string
	rows      []string // lines wrapped to rowsWidth
	rowLine   []int    // index in lines of each row
	rowsWidth int
	truncated bool
	err       error
	scroll    int
}

type model struct {
	repo          *Repo
	width, height int
	tab           tab
	panes         [2]diffPane
	log           logView

	status    Status
	loaded    bool
	statusSeq int
	statusErr error

	trees     [2]fileTree // the unstaged and staged lists
	section   Section     // list holding the selection
	inDiff    bool        // keyboard focus is on the diff
	cursor    [2]int      // a row of trees
	listTop   [2]int
	confirm   *target
	amendOn   string // the upstream a pushed HEAD is on, while amending it waits for confirmation
	errorText string
	notice    string // shown in the footer until the next key press
	allKeys   bool   // the footer lists every key, on as many rows as needed
	busy      bool
}

func newModel(r *Repo) *model { return &model{repo: r} }

func (m *model) Init() tea.Cmd { return m.fetchStatus() }

func (m *model) fetchStatus() tea.Cmd {
	m.statusSeq++
	seq, repo := m.statusSeq, m.repo
	return func() tea.Msg {
		start := time.Now()
		st, err := repo.Status()
		return statusMsg{seq, st, err, time.Since(start)}
	}
}

// target is what a key acts on: one file, or every file of a directory.
type target struct {
	path    string
	dir     bool
	entries []Entry
}

// blocker returns why check refuses t; for a directory it names the file.
func (t *target) blocker(check func(Entry) error) error {
	for _, e := range t.entries {
		if err := check(e); err != nil {
			if t.dir {
				return fmt.Errorf("%s: %w", e.Path, err)
			}
			return err
		}
	}
	return nil
}

func rowTarget(r *treeRow) *target {
	if r == nil {
		return nil
	}
	return &target{r.path, r.dir, r.entries}
}

func (m *model) rows(s Section) []treeRow { return m.trees[s].rows }

// row is the selected row: a file or a directory.
func (m *model) row() *treeRow { return m.trees[m.section].row(m.cursor[m.section]) }

// selected is the selected file, nil when a directory is selected.
func (m *model) selected() *Entry { return m.row().file() }

func (m *model) applyStatus(st Status) {
	var sel [2]*treeRow
	for s := Unstaged; s <= Staged; s++ {
		if r := m.trees[s].row(m.cursor[s]); r != nil {
			sel[s] = r
		}
	}
	m.status, m.loaded = st, true
	m.trees[Unstaged].set(st.Unstaged)
	m.trees[Staged].set(st.Staged)
	for s := Unstaged; s <= Staged; s++ {
		m.cursor[s] = max(0, min(m.cursor[s], len(m.rows(s))-1))
		if sel[s] != nil {
			if i := m.trees[s].find(*sel[s]); i >= 0 {
				m.cursor[s] = i
			}
		}
	}
	if len(m.rows(m.section)) == 0 && len(m.rows(1-m.section)) > 0 {
		m.section = 1 - m.section
	}
	if m.selected() == nil {
		m.inDiff = false
	}
}

func (m *model) pane() *diffPane { return &m.panes[m.tab] }

func (m *model) syncStatus(full bool) tea.Cmd { return m.loadDiff(tabStatus, m.selected(), full) }

// loadDiff loads the diff of e into the panel of tab t. A reload of the same
// diff keeps the scroll position and never interrupts a load in progress.
func (m *model) loadDiff(t tab, e *Entry, full bool) tea.Cmd {
	p := &m.panes[t]
	if e == nil {
		p.reset()
		return nil
	}
	if p.key != nil && p.key.entry == *e {
		if !full {
			full = p.key.full
		}
		if p.key.full == full && p.loading {
			return nil
		}
		p.key.full = full
	} else {
		old := p.key
		sameFile := old != nil && old.entry.Path == e.Path && old.entry.Section == e.Section && old.entry.Commit == e.Commit
		scroll := p.scroll
		p.reset()
		if sameFile {
			p.scroll = scroll
		}
		p.key = &diffKey{*e, full}
	}
	if p.cancel != nil {
		p.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	p.cancel = cancel
	p.seq++
	p.loading = true
	seq, repo, key, has, old := p.seq, m.repo, *p.key, p.hasDiff, p.hash
	return func() tea.Msg {
		raw, truncated, err := repo.RawDiff(ctx, key.entry, key.full)
		if err != nil {
			return diffMsg{tab: t, seq: seq, err: err}
		}
		hash := sha256.Sum256(append(raw, fmt.Sprint(truncated)...))
		if has && hash == old {
			return diffMsg{tab: t, seq: seq, unchanged: true}
		}
		lines, err := renderDiff(ctx, key.entry, raw)
		return diffMsg{tab: t, seq: seq, hash: hash, lines: lines, truncated: truncated, err: err}
	}
}

func (p *diffPane) reset() {
	if p.cancel != nil {
		p.cancel()
	}
	*p = diffPane{seq: p.seq + 1}
}

func (p *diffPane) layout(width int) {
	p.rowsWidth = width
	p.rows, p.rowLine = nil, nil
	for i, line := range p.lines {
		for _, row := range layoutLines([]string{line}, width) {
			p.rows, p.rowLine = append(p.rows, row), append(p.rowLine, i)
		}
	}
}

// fit wraps the diff again after its panel changed width, keeping the same
// line at the top.
func (p *diffPane) fit(width, visible int) {
	if !p.hasDiff || p.rowsWidth == width {
		return
	}
	line := 0
	if p.scroll < len(p.rowLine) {
		line = p.rowLine[p.scroll]
	}
	p.layout(width)
	p.scroll, _ = slices.BinarySearch(p.rowLine, line)
	p.clamp(visible)
}

func (p *diffPane) clamp(visible int) {
	p.scroll = max(0, min(p.scroll, len(p.rows)-visible))
}

func (m *model) op(f func() error) tea.Cmd {
	m.busy = true
	return func() tea.Msg { return opMsg{f()} }
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	// Resizing, focusing the diff and switching tabs change the diff's width.
	defer func() { m.pane().fit(m.diffWidth(m.tab), m.bodyHeight()) }()
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		for i := range m.panes {
			m.panes[i].clamp(m.bodyHeight())
		}
	case statusMsg:
		if msg.seq != m.statusSeq {
			return m, nil
		}
		m.statusErr = msg.err
		// Slow repositories are polled less often.
		tick := tea.Tick(max(minRefresh, 5*msg.took), func(time.Time) tea.Msg { return tickMsg{msg.seq} })
		if msg.err != nil {
			return m, tick
		}
		m.applyStatus(msg.st)
		return m, tea.Batch(tick, m.syncStatus(false))
	case tickMsg:
		if msg.seq == m.statusSeq {
			return m, m.fetchStatus()
		}
	case diffMsg:
		p := &m.panes[msg.tab]
		if msg.seq != p.seq {
			return m, nil
		}
		p.loading = false
		if msg.unchanged {
			p.err = nil
			return m, nil
		}
		p.err = msg.err
		p.hasDiff = msg.err == nil
		if msg.err == nil {
			p.hash, p.lines, p.truncated = msg.hash, msg.lines, msg.truncated
			p.layout(m.diffWidth(msg.tab))
			p.clamp(m.bodyHeight())
		}
	case logMsg:
		return m, m.applyLog(msg)
	case detailMsg:
		return m, m.applyDetail(msg)
	case opMsg:
		m.busy = false
		if msg.err != nil {
			m.errorText = msg.err.Error()
		}
		return m, m.fetchStatus()
	case tea.KeyMsg:
		return m, m.handleKey(msg.String())
	}
	return m, nil
}

func (m *model) handleKey(key string) tea.Cmd {
	if key == "ctrl+c" {
		return tea.Quit
	}
	m.notice = ""
	if m.errorText != "" {
		m.errorText = ""
		return nil
	}
	if m.amendOn != "" {
		switch key {
		case "y", "enter":
			m.amendOn = ""
			return m.commit(true)
		case "n", "esc", "q":
			m.amendOn = ""
		}
		return nil
	}
	if m.confirm != nil {
		es := m.confirm.entries
		switch key {
		case "y", "enter":
			m.confirm = nil
			return m.op(func() error { return m.repo.Discard(es...) })
		case "n", "esc", "q":
			m.confirm = nil
		}
		return nil
	}

	switch key {
	case "q":
		return tea.Quit
	case ".":
		m.allKeys = !m.allKeys
		return nil
	case "1":
		m.tab = tabStatus
		return nil
	case "2":
		m.tab = tabLog
		return m.fetchLog()
	}
	if m.tab == tabLog {
		return m.logKey(key)
	}

	page := max(1, m.bodyHeight()/2)
	switch key {
	case "j", "down":
		return m.move(1)
	case "k", "up":
		return m.move(-1)
	case "ctrl+d", "pgdown":
		return m.move(page)
	case "ctrl+u", "pgup":
		return m.move(-page)
	case "g", "home":
		return m.move(-1 << 30)
	case "G", "end":
		return m.move(1 << 30)
	case "l", "right":
		if r := m.row(); r != nil && r.dir {
			m.trees[m.section].setCollapsed(m.cursor[m.section], false)
		} else {
			m.inDiff = r != nil
		}
	case "h", "left":
		if m.inDiff {
			m.inDiff = false
		} else {
			m.trees[m.section].setCollapsed(m.cursor[m.section], true)
		}
	case "esc":
		m.inDiff = false
	case "w", "tab":
		if len(m.rows(1-m.section)) > 0 {
			m.section, m.inDiff = 1-m.section, false
			return m.syncStatus(false)
		}
	case "y":
		if r := m.row(); r != nil {
			m.copy(r.path)
		}
	case "f":
		if m.pane().truncated {
			return m.syncStatus(true)
		}
	}
	if m.busy {
		return nil
	}
	t := rowTarget(m.row())
	switch key {
	case "enter":
		if t == nil {
			return nil
		}
		if m.section == Staged {
			return m.op(func() error { return m.repo.Unstage(t.entries...) })
		}
		return m.op(func() error { return m.repo.Stage(t.entries...) })
	case "a":
		if m.section == Staged {
			return m.op(m.repo.UnstageAll)
		}
		return m.op(m.repo.StageAll)
	case "D":
		if t == nil {
			return nil
		}
		if err := t.blocker(discardBlocker); err != nil {
			m.errorText = err.Error()
			return nil
		}
		m.confirm = t
	case "i":
		if t == nil {
			return nil
		}
		if err := t.blocker(ignoreBlocker); err != nil {
			m.errorText = err.Error()
			return nil
		}
		if t.dir {
			return m.op(func() error { return m.repo.IgnoreDir(t.path, t.entries) })
		}
		return m.op(func() error { return m.repo.Ignore(t.entries[0]) })
	case "c":
		if len(m.status.Staged) == 0 && !m.repo.Merging() {
			m.errorText = "nothing is staged"
			return nil
		}
		return m.commit(false)
	case "A":
		switch {
		case !m.repo.HasCommits():
			m.errorText = "nothing to amend yet"
		case m.repo.Merging():
			m.errorText = "finish the merge before amending"
		default:
			if up, ok := m.repo.PushedTo(); ok {
				m.amendOn = up
				return nil
			}
			return m.commit(true)
		}
	}
	return nil
}

// commit runs git commit, or git commit --amend, in the user's editor.
func (m *model) commit(amend bool) tea.Cmd {
	m.busy = true
	cmd := m.repo.CommitCommand(amend)
	// Keep hook and git errors: the terminal output vanishes with the redraw.
	var stderr bytes.Buffer
	cmd.Stderr = io.MultiWriter(os.Stderr, &stderr)
	what := "commit not created"
	if amend {
		what = "commit not amended"
	}
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		if err != nil {
			err = fmt.Errorf("%s\n\n%s", what, cleanOutput(stderr.String()))
		}
		return opMsg{err}
	})
}

func (m *model) copy(text string) {
	if err := copyToClipboard(text); err != nil {
		m.errorText = err.Error()
	} else {
		m.notice = "Copied " + cleanName(text)
	}
}

// cleanOutput keeps the readable tail of a command's output.
func cleanOutput(s string) string {
	s = string(sanitize([]byte(ansi.Strip(s))))
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > 15 {
		lines = append([]string{"…"}, lines[len(lines)-15:]...)
	}
	return strings.ReplaceAll(strings.Join(lines, "\n"), "\t", "    ")
}

// move scrolls the diff, or moves the selection through both lists as if they
// were one.
func (m *model) move(d int) tea.Cmd {
	if m.inDiff {
		m.scrollDiff(d)
		return nil
	}
	nu, total := len(m.rows(Unstaged)), len(m.rows(Unstaged))+len(m.rows(Staged))
	if total == 0 {
		return nil
	}
	pos := m.cursor[m.section]
	if m.section == Staged {
		pos += nu
	}
	pos = max(0, min(pos+d, total-1))
	if pos < nu {
		m.section, m.cursor[Unstaged] = Unstaged, pos
	} else {
		m.section, m.cursor[Staged] = Staged, pos-nu
	}
	return m.syncStatus(false)
}

func (m *model) scrollDiff(d int) {
	p := m.pane()
	p.scroll += d
	p.clamp(m.bodyHeight())
}

// --- layout ---

// boxHeight is the height of the panels: the window minus the header and
// the footer.
func (m *model) boxHeight() int      { return max(3, m.height-1-len(m.footer())) }
func (m *model) bodyHeight() int     { return m.boxHeight() - 2 } // minus the borders
func (m *model) diffWidth(t tab) int { return max(1, m.width-m.leftWidth(t)-2) }

func (m *model) diffFocused(t tab) bool {
	if t == tabLog {
		return m.log.level == levelDiff
	}
	return m.inDiff
}

// leftWidth is the width of the lists of tab t: wide enough to show the
// files whole, between 30% and half of the window. A focused diff takes the
// whole window.
func (m *model) leftWidth(t tab) int {
	if m.diffFocused(t) {
		return 0
	}
	need := m.log.files.width()
	if t == tabStatus {
		need = max(m.trees[Unstaged].width(), m.trees[Staged].width())
	}
	return max(20, min(need+2, m.width/2), m.width*3/10) // +2: the borders
}

func (m *model) View() string {
	if m.width == 0 {
		return ""
	}
	if m.width < 50 || m.height < 10 {
		return "Window too small"
	}
	footer := m.footer()
	boxH := m.boxHeight()
	var body string
	switch {
	case m.tab == tabLog:
		body = m.logBody(boxH)
	case m.inDiff:
		body = m.statusDiffBox(boxH)
	default:
		top := boxH / 2
		left := m.listBox(Unstaged, top) + "\n" + m.listBox(Staged, boxH-top)
		body = lipgloss.JoinHorizontal(lipgloss.Top, left, m.statusDiffBox(boxH))
	}
	switch {
	case m.errorText != "":
		body = overlay(body, m.dialog(boxH, colRed, "Error", m.errorText, "press any key"))
	case m.amendOn != "":
		text := "The last commit is already on " + cleanName(m.amendOn) + ".\nAmending rewrites it, and pushing then needs --force."
		body = overlay(body, m.dialog(boxH, colYellow, "Amend", text, "⏎/y: amend   esc/n: cancel"))
	case m.confirm != nil:
		text := discardText(m.confirm)
		body = overlay(body, m.dialog(boxH, colYellow, "Discard", text, "⏎/y: discard   esc/n: cancel"))
	}
	for i, row := range footer {
		footer[i] = bar(row, m.width)
	}
	return m.header() + "\n" + body + "\n" + strings.Join(footer, "\n")
}

func discardText(t *target) string {
	if !t.dir {
		if t.entries[0].trashes() {
			return "Move this file to the Trash?\n" + cleanName(t.path)
		}
		return "Discard unstaged changes in\n" + cleanName(t.path) + "\n\nThis cannot be undone."
	}
	trash := 0
	for _, e := range t.entries {
		if e.trashes() {
			trash++
		}
	}
	text := fmt.Sprintf("Discard unstaged changes in all %d files in\n%s/\n\n", len(t.entries), cleanName(t.path))
	if trash > 0 {
		text += fmt.Sprintf("%d new files go to the Trash. ", trash)
	}
	return text + "This cannot be undone."
}

// footer returns the rows of the bottom bar. Keys that do not fit are hidden
// behind ". more", like in gitui; with allKeys they wrap onto more rows.
func (m *model) footer() []string {
	if m.statusErr != nil {
		return []string{" " + strings.ReplaceAll(cleanOutput(m.statusErr.Error()), "\n", " ")}
	}
	if m.notice != "" {
		return []string{" " + m.notice}
	}
	join := func(parts []string) string { return " " + strings.Join(parts, " · ") }
	fits := func(parts []string) bool { return ansi.StringWidth(join(parts)) <= m.width }
	parts := m.help()
	if fits(parts) {
		return []string{join(parts)}
	}
	if !m.allKeys {
		n := len(parts)
		for n > 0 && !fits(append(slices.Clone(parts[:n]), ". more")) {
			n--
		}
		return []string{join(append(slices.Clone(parts[:n]), ". more"))}
	}
	var rows []string
	var row []string
	for _, p := range append(parts, ". less") {
		if len(row) > 0 && !fits(append(slices.Clone(row), p)) {
			rows, row = append(rows, join(row)), nil
		}
		row = append(row, p)
	}
	return append(rows, join(row))
}

// header shows the tabs, then the branch and the repository.
func (m *model) header() string {
	active := barStyle.Foreground(colAccent).Bold(true)
	s := barStyle.Render(" ")
	for i, name := range []string{"[1] Status", "[2] Log"} {
		st := barStyle
		if tab(i) == m.tab {
			st = active
		}
		s += st.Render(name) + barStyle.Render("  ")
	}
	s += barStyle.Render(" " + cleanName(m.status.Branch) + "  " + cleanName(m.repo.Root))
	s = ansi.Truncate(s, m.width, "…")
	return s + barStyle.Render(strings.Repeat(" ", max(0, m.width-ansi.StringWidth(s))))
}

// help lists the keys of the current view, the most useful first.
func (m *model) help() []string {
	if m.tab == tabLog {
		return m.logHelp()
	}
	parts := []string{"hjkl move", "w switch list"}
	if m.inDiff {
		parts = []string{"jk scroll", "h back"}
	}
	if r := m.row(); r != nil {
		if r.dir && r.collapsed {
			parts = append(parts, "l expand")
		} else if r.dir {
			parts = append(parts, "h collapse")
		}
		if m.section == Staged {
			parts = append(parts, "⏎ unstage")
		} else {
			parts = append(parts, "⏎ stage", "D discard")
		}
		if rowTarget(r).blocker(ignoreBlocker) == nil {
			parts = append(parts, "i ignore")
		}
	}
	all := "a stage all"
	if m.section == Staged {
		all = "a unstage all"
	}
	parts = append(parts, all, "c commit", "A amend")
	if m.row() != nil {
		parts = append(parts, "y copy path")
	}
	if m.pane().truncated {
		parts = append(parts, "f full diff")
	}
	return append(parts, "2 log", "q quit")
}

func bar(s string, w int) string { return barStyle.Render(fit(s, w)) }

// fit truncates or pads s to exactly w cells.
func fit(s string, w int) string {
	s = ansi.Truncate(s, w, "…")
	return s + strings.Repeat(" ", max(0, w-ansi.StringWidth(s)))
}

// box draws a titled border around rows that are already w-2 cells wide.
func box(title string, rows []string, w, h int, focused bool) string {
	st := lipgloss.NewStyle().Foreground(colSel)
	ts := mutedStyle
	if focused {
		st = lipgloss.NewStyle().Foreground(colAccent)
		ts = st.Bold(true)
	}
	in := w - 2
	title = ansi.Truncate(" "+title+" ", in, "…")
	var b strings.Builder
	b.WriteString(st.Render("╭") + ts.Render(title) + st.Render(strings.Repeat("─", in-ansi.StringWidth(title))+"╮"))
	for i := 0; i < h-2; i++ {
		row := ""
		if i < len(rows) {
			row = rows[i]
		} else {
			row = strings.Repeat(" ", in)
		}
		b.WriteString("\n" + st.Render("│") + row + st.Render("│"))
	}
	b.WriteString("\n" + st.Render("╰"+strings.Repeat("─", in)+"╯"))
	return b.String()
}

// scrollTop keeps the row cur of n in view.
func scrollTop(cur, top, n, visible int) int {
	top = max(0, min(top, n-visible))
	if cur < top {
		top = cur
	} else if cur >= top+visible {
		top = cur - visible + 1
	}
	return top
}

func (m *model) listBox(s Section, h int) string {
	t, w, visible := &m.trees[s], m.leftWidth(tabStatus), h-2
	cur := m.cursor[s]
	top := scrollTop(cur, m.listTop[s], len(t.rows), visible)
	m.listTop[s] = top
	var rows []string
	for i := top; i < len(t.rows) && i < top+visible; i++ {
		rows = append(rows, treeRowView(t.rows[i], w-2, s == m.section && i == cur))
	}
	name := "Unstaged"
	if s == Staged {
		name = "Staged"
	}
	return box(fmt.Sprintf("%s (%d)", name, len(t.entries)), rows, w, h, s == m.section && !m.inDiff)
}

// diffBox draws the diff panel of the current tab. empty explains a panel
// with nothing to show; while it is empty the panel is still loading.
func (m *model) diffBox(h int, empty string) string {
	p, w, visible := m.pane(), m.width-m.leftWidth(m.tab), h-2
	title := "Diff"
	if p.key != nil {
		title = cleanName(p.key.entry.Path)
		if o := p.key.entry.Orig; o != "" {
			title = cleanName(o) + " → " + title
		}
		if p.key.entry.Conflict() {
			title += " — CONFLICT"
		}
		if p.truncated {
			title += " — truncated, press f for all"
		}
		if n := len(p.rows); n > visible {
			title += fmt.Sprintf(" — %d%%", min(100, (p.scroll+visible)*100/n))
		}
	}
	var rows []string
	switch {
	case p.err != nil:
		for _, l := range strings.Split(cleanOutput(p.err.Error()), "\n") {
			rows = append(rows, fit(" "+l, w-2))
		}
	case p.key == nil && empty != "":
		rows = []string{mutedStyle.Render(fit(" "+empty, w-2))}
	case !p.hasDiff:
		rows = []string{mutedStyle.Render(fit(" Loading…", w-2))}
	default:
		from := min(p.scroll, len(p.rows))
		rows = p.rows[from:min(len(p.rows), from+visible)]
	}
	return box(title, rows, w, h, m.diffFocused(m.tab))
}

func (m *model) statusDiffBox(h int) string {
	empty := dirNote(m.row())
	if empty == "" && m.loaded {
		empty = "Nothing to commit, working tree clean"
	}
	return m.diffBox(h, empty)
}

func (m *model) dialog(h int, col lipgloss.Color, title, text, hint string) string {
	content := lipgloss.NewStyle().Bold(true).Foreground(col).Render(title) + "\n\n" + text + "\n\n" + mutedStyle.Render(hint)
	d := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(col).
		Foreground(colText).Padding(0, 2).Width(min(80, m.width-6)).MaxHeight(h).Render(content)
	return d
}

// overlay draws the popup centered over bg, keeping the rest of bg visible,
// like the popups of gitui.
func overlay(bg, popup string) string {
	rows := strings.Split(bg, "\n")
	lines := strings.Split(popup, "\n")
	bgW := 0
	for _, r := range rows {
		bgW = max(bgW, ansi.StringWidth(r))
	}
	popW := 0
	for _, l := range lines {
		popW = max(popW, ansi.StringWidth(l))
	}
	top := max(0, (len(rows)-len(lines))/2)
	left := max(0, (bgW-popW)/2)
	for i, l := range lines {
		y := top + i
		if y >= len(rows) {
			break
		}
		r := rows[y]
		l = fit(l, popW)
		rows[y] = fit(ansi.Truncate(r, left, ""), left) + "\x1b[0m" + l + "\x1b[0m" + ansi.TruncateLeft(r, left+popW, "")
	}
	return strings.Join(rows, "\n")
}
