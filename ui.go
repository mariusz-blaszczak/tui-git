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

type model struct {
	repo          *Repo
	width, height int

	status    Status
	loaded    bool
	statusSeq int
	statusErr error

	section   Section // list holding the selection
	inDiff    bool    // keyboard focus is on the diff
	cursor    [2]int
	listTop   [2]int
	confirm   *Entry
	errorText string
	notice    string // shown in the footer until the next key press
	busy      bool

	key       *diffKey // what the diff panel shows or is loading
	diffSeq   int
	loading   bool
	cancel    context.CancelFunc
	hasDiff   bool
	diffHash  [32]byte
	lines     []string
	rows      []string // lines wrapped to rowsWidth
	rowLine   []int    // index in lines of each row
	rowsWidth int
	truncated bool
	diffErr   error
	scroll    int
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

func (m *model) list(s Section) []Entry {
	if s == Staged {
		return m.status.Staged
	}
	return m.status.Unstaged
}

func (m *model) selected() *Entry {
	l := m.list(m.section)
	if c := m.cursor[m.section]; c < len(l) {
		return &l[c]
	}
	return nil
}

func (m *model) applyStatus(st Status) {
	var paths [2]string
	for s := Unstaged; s <= Staged; s++ {
		if l := m.list(s); m.cursor[s] < len(l) {
			paths[s] = l[m.cursor[s]].Path
		}
	}
	m.status, m.loaded = st, true
	for s := Unstaged; s <= Staged; s++ {
		l := m.list(s)
		m.cursor[s] = max(0, min(m.cursor[s], len(l)-1))
		for i, e := range l {
			if e.Path == paths[s] {
				m.cursor[s] = i
			}
		}
	}
	if len(m.list(m.section)) == 0 && len(m.list(1-m.section)) > 0 {
		m.section = 1 - m.section
	}
	if m.selected() == nil {
		m.inDiff = false
	}
}

// syncDiff loads the diff of the selection. A reload of the same diff keeps
// the scroll position and never interrupts a load in progress.
func (m *model) syncDiff(full bool) tea.Cmd {
	e := m.selected()
	if e == nil {
		m.resetDiff()
		return nil
	}
	if m.key != nil && m.key.entry == *e {
		if !full {
			full = m.key.full
		}
		if m.key.full == full && m.loading {
			return nil
		}
		m.key.full = full
	} else {
		sameFile := m.key != nil && m.key.entry.Path == e.Path && m.key.entry.Section == e.Section
		scroll := m.scroll
		m.resetDiff()
		if sameFile {
			m.scroll = scroll
		}
		m.key = &diffKey{*e, full}
	}
	if m.cancel != nil {
		m.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.diffSeq++
	m.loading = true
	seq, repo, key, has, old := m.diffSeq, m.repo, *m.key, m.hasDiff, m.diffHash
	return func() tea.Msg {
		raw, truncated, err := repo.RawDiff(ctx, key.entry, key.full)
		if err != nil {
			return diffMsg{seq: seq, err: err}
		}
		hash := sha256.Sum256(append(raw, fmt.Sprint(truncated)...))
		if has && hash == old {
			return diffMsg{seq: seq, unchanged: true}
		}
		lines, err := renderDiff(ctx, key.entry, raw)
		return diffMsg{seq: seq, hash: hash, lines: lines, truncated: truncated, err: err}
	}
}

func (m *model) resetDiff() {
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	m.diffSeq++
	m.key, m.loading, m.hasDiff = nil, false, false
	m.lines, m.rows, m.rowLine, m.truncated, m.diffErr, m.scroll = nil, nil, nil, false, nil, 0
}

func (m *model) layoutDiff() {
	m.rowsWidth = m.diffWidth()
	m.rows, m.rowLine = nil, nil
	for i, line := range m.lines {
		for _, row := range layoutLines([]string{line}, m.rowsWidth) {
			m.rows, m.rowLine = append(m.rows, row), append(m.rowLine, i)
		}
	}
}

// fitDiff wraps the diff again after its panel changed width, keeping the same
// line at the top.
func (m *model) fitDiff() {
	if !m.hasDiff || m.rowsWidth == m.diffWidth() {
		return
	}
	line := 0
	if m.scroll < len(m.rowLine) {
		line = m.rowLine[m.scroll]
	}
	m.layoutDiff()
	m.scroll, _ = slices.BinarySearch(m.rowLine, line)
	m.clampScroll()
}

func (m *model) clampScroll() {
	m.scroll = max(0, min(m.scroll, len(m.rows)-m.bodyHeight()))
}

func (m *model) op(f func() error) tea.Cmd {
	m.busy = true
	return func() tea.Msg { return opMsg{f()} }
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	defer m.fitDiff() // resizing and focusing the diff both change its width
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		if m.hasDiff {
			m.clampScroll()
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
		return m, tea.Batch(tick, m.syncDiff(false))
	case tickMsg:
		if msg.seq == m.statusSeq {
			return m, m.fetchStatus()
		}
	case diffMsg:
		if msg.seq != m.diffSeq {
			return m, nil
		}
		m.loading = false
		if msg.unchanged {
			m.diffErr = nil
			return m, nil
		}
		m.diffErr = msg.err
		m.hasDiff = msg.err == nil
		if msg.err == nil {
			m.diffHash, m.lines, m.truncated = msg.hash, msg.lines, msg.truncated
			m.layoutDiff()
			m.clampScroll()
		}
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
	if m.confirm != nil {
		e := *m.confirm
		switch key {
		case "y", "enter":
			m.confirm = nil
			return m.op(func() error { return m.repo.Discard(e) })
		case "n", "esc", "q":
			m.confirm = nil
		}
		return nil
	}

	page := max(1, m.bodyHeight()/2)
	switch key {
	case "q":
		return tea.Quit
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
		m.inDiff = m.selected() != nil
	case "h", "left", "esc":
		m.inDiff = false
	case "w", "tab":
		if len(m.list(1-m.section)) > 0 {
			m.section, m.inDiff = 1-m.section, false
			return m.syncDiff(false)
		}
	case "y":
		if e := m.selected(); e != nil {
			if err := copyToClipboard(e.Path); err != nil {
				m.errorText = err.Error()
			} else {
				m.notice = "Copied " + cleanName(e.Path)
			}
		}
	case "f":
		if m.truncated {
			return m.syncDiff(true)
		}
	}
	if m.busy {
		return nil
	}
	e := m.selected()
	switch key {
	case "enter":
		if e == nil {
			return nil
		}
		entry := *e
		if entry.Section == Staged {
			return m.op(func() error { return m.repo.Unstage(entry) })
		}
		return m.op(func() error { return m.repo.Stage(entry) })
	case "a":
		if m.section == Staged {
			return m.op(m.repo.UnstageAll)
		}
		return m.op(m.repo.StageAll)
	case "D":
		if e == nil {
			return nil
		}
		if err := discardBlocker(*e); err != nil {
			m.errorText = err.Error()
			return nil
		}
		entry := *e
		m.confirm = &entry
	case "c":
		if len(m.status.Staged) == 0 && !m.repo.Merging() {
			m.errorText = "nothing is staged"
			return nil
		}
		m.busy = true
		cmd := m.repo.CommitCommand()
		// Keep hook and git errors: the terminal output vanishes with the redraw.
		var stderr bytes.Buffer
		cmd.Stderr = io.MultiWriter(os.Stderr, &stderr)
		return tea.ExecProcess(cmd, func(err error) tea.Msg {
			if err != nil {
				err = fmt.Errorf("commit not created\n\n%s", cleanOutput(stderr.String()))
			}
			return opMsg{err}
		})
	}
	return nil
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
		m.scroll += d
		m.clampScroll()
		return nil
	}
	nu, total := len(m.status.Unstaged), len(m.status.Unstaged)+len(m.status.Staged)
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
	return m.syncDiff(false)
}

// --- layout ---

func (m *model) bodyHeight() int { return max(1, m.height-4) } // two bars, two borders
func (m *model) diffWidth() int  { return max(1, m.width-m.leftWidth()-2) }

// leftWidth is the width of the lists; a focused diff takes the whole window.
func (m *model) leftWidth() int {
	if m.inDiff {
		return 0
	}
	return max(20, min(m.width*3/10, 56))
}

func (m *model) View() string {
	if m.width == 0 {
		return ""
	}
	if m.width < 50 || m.height < 10 {
		return "Window too small"
	}
	header := " " + cleanName(m.status.Branch) + "  " + cleanName(m.repo.Root)
	footer := m.help()
	if m.notice != "" {
		footer = " " + m.notice
	}
	if m.statusErr != nil {
		footer = " " + cleanOutput(m.statusErr.Error())
		footer = strings.ReplaceAll(footer, "\n", " ")
	}
	boxH := m.height - 2
	var body string
	switch {
	case m.errorText != "":
		body = m.dialog(boxH, colRed, "Error", m.errorText, "press any key")
	case m.confirm != nil:
		text := "Discard unstaged changes in\n" + cleanName(m.confirm.Path) + "\n\nThis cannot be undone."
		if m.confirm.trashes() {
			text = "Move this file to the Trash?\n" + cleanName(m.confirm.Path)
		}
		body = m.dialog(boxH, colYellow, "Discard", text, "⏎/y: discard   esc/n: cancel")
	case m.inDiff:
		body = m.diffBox(boxH)
	default:
		top := boxH / 2
		left := m.listBox(Unstaged, top) + "\n" + m.listBox(Staged, boxH-top)
		body = lipgloss.JoinHorizontal(lipgloss.Top, left, m.diffBox(boxH))
	}
	return bar(header, m.width) + "\n" + body + "\n" + bar(footer, m.width)
}

func (m *model) help() string {
	parts := []string{"hjkl move", "w switch list"}
	if m.inDiff {
		parts = []string{"jk scroll", "h back"}
	}
	if e := m.selected(); e != nil {
		if e.Section == Staged {
			parts = append(parts, "⏎ unstage")
		} else {
			parts = append(parts, "⏎ stage", "D discard")
		}
	}
	all := "a stage all"
	if m.section == Staged {
		all = "a unstage all"
	}
	parts = append(parts, all, "c commit")
	if m.selected() != nil {
		parts = append(parts, "y copy path")
	}
	if m.truncated {
		parts = append(parts, "f full diff")
	}
	return " " + strings.Join(append(parts, "q quit"), " · ")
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

func (m *model) listBox(s Section, h int) string {
	l, w, visible := m.list(s), m.leftWidth(), h-2
	cur := m.cursor[s]
	top := max(0, min(m.listTop[s], len(l)-visible))
	if cur < top {
		top = cur
	} else if cur >= top+visible {
		top = cur - visible + 1
	}
	m.listTop[s] = top
	var rows []string
	for i := top; i < len(l) && i < top+visible; i++ {
		rows = append(rows, listRow(l[i], w-2, s == m.section && i == cur))
	}
	name := "Unstaged"
	if s == Staged {
		name = "Staged"
	}
	return box(fmt.Sprintf("%s (%d)", name, len(l)), rows, w, h, s == m.section && !m.inDiff)
}

func listRow(e Entry, w int, selected bool) string {
	col := colYellow
	switch e.Code {
	case 'A', '?':
		col = colGreen
	case 'D', 'U':
		col = colRed
	case 'R', 'C':
		col = colAccent
	}
	name := cleanName(e.Path)
	// Cut long paths on the left: the file name matters most.
	if over := ansi.StringWidth(name) - (w - 3); over > 0 {
		name = ansi.TruncateLeft(name, over+1, "…")
	}
	code, text := lipgloss.NewStyle().Foreground(col).Bold(true), lipgloss.NewStyle().Foreground(colText)
	if selected {
		code, text = code.Background(colSel), text.Background(colSel)
	}
	return code.Render(" "+string(e.Code)+" ") + text.Render(fit(name, w-3))
}

func (m *model) diffBox(h int) string {
	w, visible := m.width-m.leftWidth(), h-2
	title := "Diff"
	if m.key != nil {
		title = cleanName(m.key.entry.Path)
		if o := m.key.entry.Orig; o != "" {
			title = cleanName(o) + " → " + title
		}
		if m.key.entry.Conflict() {
			title += " — CONFLICT"
		}
		if m.truncated {
			title += " — truncated, press f for all"
		}
		if n := len(m.rows); n > visible {
			title += fmt.Sprintf(" — %d%%", min(100, (m.scroll+visible)*100/n))
		}
	}
	var rows []string
	switch {
	case m.diffErr != nil:
		for _, l := range strings.Split(cleanOutput(m.diffErr.Error()), "\n") {
			rows = append(rows, fit(" "+l, w-2))
		}
	case m.key == nil && m.loaded:
		rows = []string{mutedStyle.Render(fit(" Nothing to commit, working tree clean", w-2))}
	case !m.hasDiff:
		rows = []string{mutedStyle.Render(fit(" Loading…", w-2))}
	default:
		from := min(m.scroll, len(m.rows))
		rows = m.rows[from:min(len(m.rows), from+visible)]
	}
	return box(title, rows, w, h, m.inDiff)
}

func (m *model) dialog(h int, col lipgloss.Color, title, text, hint string) string {
	content := lipgloss.NewStyle().Bold(true).Foreground(col).Render(title) + "\n\n" + text + "\n\n" + mutedStyle.Render(hint)
	d := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(col).
		Foreground(colText).Padding(0, 2).Width(min(80, m.width-6)).MaxHeight(h).Render(content)
	return lipgloss.Place(m.width, h, lipgloss.Center, lipgloss.Center, d)
}
