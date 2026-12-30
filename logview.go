package main

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// logPage is how many commits one load of the log brings.
const logPage = 200

// logLevel is how deep the log tab is opened.
type logLevel int

const (
	levelCommits logLevel = iota // the list of commits
	levelFiles                   // an opened commit: its files next to the diff
	levelDiff                    // the diff of one file of the commit, full width
)

type logView struct {
	commits  []Commit
	loaded   bool
	more     bool // the log may go on past the loaded commits
	fetching bool
	seq      int
	err      error // of the first load; later errors open a dialog
	cursor   int
	top      int
	hideRefs bool // the list of commits leaves out branches and tags

	level      logLevel
	detail     *CommitDetail // the opened commit, nil while it loads
	detailSeq  int
	files      fileTree // the files of the opened commit
	fileCursor int      // a row of files
	fileTop    int
}

type (
	logMsg struct {
		seq, skip, n int
		commits      []Commit
		err          error
	}
	detailMsg struct {
		seq int
		d   CommitDetail
		err error
	}
)

// fetchLog reloads the log, as many commits as are loaded already.
func (m *model) fetchLog() tea.Cmd {
	m.log.seq++
	return m.logCmd(0, max(logPage, len(m.log.commits)))
}

func (m *model) logCmd(skip, n int) tea.Cmd {
	m.log.fetching = true
	seq, repo := m.log.seq, m.repo
	return func() tea.Msg {
		commits, err := repo.Log(skip, n)
		return logMsg{seq, skip, n, commits, err}
	}
}

// moreLog loads the next page when the selection nears the end of the log.
func (m *model) moreLog() tea.Cmd {
	l := &m.log
	if !l.more || l.fetching || l.cursor < len(l.commits)-logPage/4 {
		return nil
	}
	return m.logCmd(len(l.commits), logPage)
}

func (m *model) applyLog(msg logMsg) tea.Cmd {
	l := &m.log
	if msg.seq != l.seq {
		return nil
	}
	l.fetching = false
	if msg.err != nil {
		if l.loaded {
			m.errorText = msg.err.Error()
		} else {
			l.err = msg.err
		}
		return nil
	}
	l.err = nil
	if msg.skip == 0 {
		sel := ""
		if l.cursor < len(l.commits) {
			sel = l.commits[l.cursor].Hash
		}
		l.commits = msg.commits
		l.cursor = max(0, min(l.cursor, len(l.commits)-1))
		for i, c := range l.commits {
			if c.Hash == sel {
				l.cursor = i
				break
			}
		}
	} else {
		l.commits = append(l.commits, msg.commits...)
	}
	l.loaded, l.more = true, len(msg.commits) == msg.n
	return m.moreLog()
}

func (m *model) logCommit() *Commit {
	if l := &m.log; l.cursor < len(l.commits) {
		return &l.commits[l.cursor]
	}
	return nil
}

// logRow is the selected row of the opened commit: a file or a directory.
func (m *model) logRow() *treeRow {
	l := &m.log
	if l.level == levelCommits || l.detail == nil {
		return nil
	}
	return l.files.row(l.fileCursor)
}

// logFile is the selected file of the opened commit.
func (m *model) logFile() *Entry { return m.logRow().file() }

func (m *model) syncLog(full bool) tea.Cmd { return m.loadDiff(tabLog, m.logFile(), full) }

func (m *model) openCommit() tea.Cmd {
	c := m.logCommit()
	if c == nil {
		return nil
	}
	l := &m.log
	l.level, l.detail, l.files, l.fileCursor, l.fileTop = levelFiles, nil, fileTree{}, 0, 0
	l.detailSeq++
	m.panes[tabLog].reset()
	seq, repo, hash := l.detailSeq, m.repo, c.Hash
	return func() tea.Msg {
		d, err := repo.CommitDetail(hash)
		return detailMsg{seq, d, err}
	}
}

func (m *model) closeCommit() tea.Cmd {
	l := &m.log
	l.level, l.detail = levelCommits, nil
	l.detailSeq++
	return m.syncLog(false)
}

func (m *model) applyDetail(msg detailMsg) tea.Cmd {
	l := &m.log
	if msg.seq != l.detailSeq {
		return nil
	}
	if msg.err != nil {
		m.errorText = msg.err.Error()
		return m.closeCommit()
	}
	l.detail = &msg.d
	l.files.set(msg.d.Files)
	return m.syncLog(false)
}

func (m *model) logKey(key string) tea.Cmd {
	l := &m.log
	page := max(1, m.bodyHeight()/2)
	switch key {
	case "j", "down":
		return m.logMove(1)
	case "k", "up":
		return m.logMove(-1)
	case "ctrl+d", "pgdown":
		return m.logMove(page)
	case "ctrl+u", "pgup":
		return m.logMove(-page)
	case "g", "home":
		return m.logMove(-1 << 30)
	case "G", "end":
		return m.logMove(1 << 30)
	case "enter", "l", "right":
		switch l.level {
		case levelCommits:
			return m.openCommit()
		case levelFiles:
			if r := m.logRow(); r != nil && r.dir {
				l.files.setCollapsed(l.fileCursor, false)
			} else if r != nil {
				l.level = levelDiff
			}
		}
	case "h", "left", "esc":
		switch l.level {
		case levelDiff:
			l.level = levelFiles
		case levelFiles:
			if key == "esc" || !l.files.setCollapsed(l.fileCursor, true) {
				return m.closeCommit()
			}
		}
	case "b":
		if l.level == levelCommits {
			l.hideRefs = !l.hideRefs
		}
	case "y":
		if l.level == levelCommits {
			if c := m.logCommit(); c != nil {
				m.copy(c.Hash)
			}
		} else if r := m.logRow(); r != nil {
			m.copy(r.path)
		}
	case "f":
		if l.level != levelCommits && m.pane().truncated {
			return m.syncLog(true)
		}
	}
	return nil
}

func (m *model) logMove(d int) tea.Cmd {
	l := &m.log
	switch l.level {
	case levelCommits:
		if len(l.commits) == 0 {
			return nil
		}
		l.cursor = max(0, min(l.cursor+d, len(l.commits)-1))
		return m.moreLog()
	case levelFiles:
		if len(l.files.rows) == 0 {
			return nil
		}
		l.fileCursor = max(0, min(l.fileCursor+d, len(l.files.rows)-1))
		return m.syncLog(false)
	}
	m.scrollDiff(d)
	return nil
}

// --- layout ---

func (m *model) logBody(h int) string {
	l := &m.log
	switch l.level {
	case levelCommits:
		return m.commitsBox(h)
	case levelDiff:
		return m.logDiffBox(h)
	}
	w := m.leftWidth(tabLog)
	info := m.commitInfo(w - 2)
	infoH := min(len(info)+2, h/2)
	left := box("Commit", info, w, infoH, false) + "\n" + m.filesBox(h-infoH)
	return lipgloss.JoinHorizontal(lipgloss.Top, left, m.logDiffBox(h))
}

func (m *model) logDiffBox(h int) string {
	empty := dirNote(m.logRow())
	if d := m.log.detail; d != nil && len(d.Files) == 0 {
		empty = "No changes in this commit"
	}
	return m.diffBox(h, empty)
}

func (m *model) commitsBox(h int) string {
	l, w, visible := &m.log, m.width, h-2
	var rows []string
	switch {
	case l.err != nil:
		for _, line := range strings.Split(cleanOutput(l.err.Error()), "\n") {
			rows = append(rows, fit(" "+line, w-2))
		}
	case !l.loaded:
		rows = []string{mutedStyle.Render(fit(" Loading…", w-2))}
	case len(l.commits) == 0:
		rows = []string{mutedStyle.Render(fit(" No commits yet", w-2))}
	default:
		l.top = scrollTop(l.cursor, l.top, len(l.commits), visible)
		now := time.Now()
		for i := l.top; i < len(l.commits) && i < l.top+visible; i++ {
			rows = append(rows, commitRow(l.commits[i], w-2, i == l.cursor, !l.hideRefs, now))
		}
	}
	more := ""
	if l.more {
		more = "+"
	}
	return box(fmt.Sprintf("Log (%d%s)", len(l.commits), more), rows, w, h, true)
}

// commitRow is: short hash, age, author, branches and tags if refs, subject.
func commitRow(c Commit, w int, selected, refs bool, now time.Time) string {
	st := func(col lipgloss.Color) lipgloss.Style {
		s := lipgloss.NewStyle().Foreground(col)
		if selected {
			s = s.Background(colSel)
		}
		return s
	}
	hash := c.Hash
	if len(hash) > 7 {
		hash = hash[:7]
	}
	row := st(colAccent).Render(" "+hash+" ") +
		st(colMuted).Render(fmt.Sprintf("%4s ", relTime(c.Date, now))) +
		st(colGreen).Render(fit(cleanName(c.Author), 12)+" ")
	if refs && c.Refs != "" {
		row += st(colYellow).Bold(true).Render("(" + cleanName(c.Refs) + ") ")
	}
	row += st(colText).Render(cleanName(c.Subject))
	row = ansi.Truncate(row, w, "…") + "\x1b[0m"
	return row + st(colText).Render(strings.Repeat(" ", max(0, w-ansi.StringWidth(row))))
}

// commitInfo describes the opened commit in rows w cells wide.
func (m *model) commitInfo(w int) []string {
	d := m.log.detail
	if d == nil {
		return []string{mutedStyle.Render(fit(" Loading…", w))}
	}
	var rows []string
	add := func(st lipgloss.Style, s string) {
		s = strings.ReplaceAll(s, "\t", "    ")
		for _, line := range strings.Split(ansi.Wrap(cleanName(s), w-1, ""), "\n") {
			rows = append(rows, st.Render(fit(" "+line, w)))
		}
	}
	text := lipgloss.NewStyle().Foreground(colText)
	add(lipgloss.NewStyle().Foreground(colAccent), d.Hash)
	add(text, d.Author+" <"+d.Email+">")
	add(mutedStyle, d.Date.Format("2006-01-02 15:04 -0700"))
	if d.Refs != "" {
		add(lipgloss.NewStyle().Foreground(colYellow).Bold(true), d.Refs)
	}
	rows = append(rows, fit("", w))
	for _, line := range strings.Split(d.Message, "\n") {
		add(text, line)
	}
	return rows
}

func (m *model) filesBox(h int) string {
	l, w, visible := &m.log, m.leftWidth(tabLog), h-2
	title := "Files"
	var rows []string
	if l.detail != nil {
		files := l.files.rows
		title = fmt.Sprintf("Files (%d)", len(l.detail.Files))
		l.fileTop = scrollTop(l.fileCursor, l.fileTop, len(files), visible)
		for i := l.fileTop; i < len(files) && i < l.fileTop+visible; i++ {
			rows = append(rows, treeRowView(files[i], w-2, i == l.fileCursor))
		}
	}
	return box(title, rows, w, h, l.level == levelFiles)
}

func (m *model) logHelp() []string {
	l := &m.log
	var parts []string
	switch l.level {
	case levelCommits:
		parts = []string{"jk move", "⏎ open"}
		if m.logCommit() != nil {
			parts = append(parts, "y copy hash")
		}
		if l.hideRefs {
			parts = append(parts, "b show refs")
		} else {
			parts = append(parts, "b hide refs")
		}
	case levelFiles:
		switch r := m.logRow(); {
		case r != nil && r.dir && !r.collapsed:
			parts = []string{"jk move", "h collapse", "esc back"}
		case r != nil && r.dir:
			parts = []string{"jk move", "l expand", "h back"}
		default:
			parts = []string{"jk move", "l diff", "h back"}
		}
	default:
		parts = []string{"jk scroll", "h back"}
	}
	if l.level != levelCommits {
		if m.logRow() != nil {
			parts = append(parts, "y copy path")
		}
		if m.pane().truncated {
			parts = append(parts, "f full diff")
		}
	}
	return append(parts, "1 status", "q quit")
}
