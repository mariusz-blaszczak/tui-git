package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func rendered(f *fixture, e Entry, full bool) ([]string, bool) {
	f.Helper()
	raw, truncated, err := f.RawDiff(context.Background(), e, full)
	f.ok(err)
	lines, err := renderDiff(context.Background(), e, raw)
	f.ok(err)
	return lines, truncated
}

func TestRenderHighlightsWords(t *testing.T) {
	f := newFixture(t, true)
	f.write("a.go", "package main\n\nfunc main() {\n\tx := 2\n}\n")
	lines, _ := rendered(f, f.expect("M a.go |").Unstaged[0], false)
	out := strings.Join(lines, "\n")
	for _, want := range []string{"48;2;255;179;173", "48;2;155;224;170"} { // word-level backgrounds
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in %q", want, out)
		}
	}
	for _, row := range layoutLines(lines, 40) {
		if w := ansi.StringWidth(row); w != 40 {
			t.Errorf("row width %d: %q", w, row)
		}
	}
}

func TestLayoutWrapsWithoutLosingText(t *testing.T) {
	f := newFixture(t, true)
	long := strings.Repeat("zażółć日本 ", 40)
	f.write("b.txt", long+"\n")
	lines, _ := rendered(f, f.expect("M b.txt |").Unstaged[0], false)
	var got strings.Builder
	for _, row := range layoutLines(lines, 37) {
		if w := ansi.StringWidth(row); w != 37 {
			t.Fatalf("row width %d: %q", w, row)
		}
		got.WriteString(ansi.Strip(row))
	}
	squash := func(s string) string { return strings.ReplaceAll(s, " ", "") }
	if !strings.Contains(squash(got.String()), squash(long)) {
		t.Fatalf("text lost: %q", got.String())
	}
}

func TestNotesAndTruncation(t *testing.T) {
	f := newFixture(t, true)
	f.write("bin", "\x00\x01\x02")
	f.write("empty", "")
	f.write("esc", "\x1b[2Jboom\n")
	f.write("huge", strings.Repeat("line\n", 20000))
	st := f.expect("? bin, ? empty, ? esc, ? huge |")
	for i, want := range []string{"Binary file", "Empty file"} {
		if l, _ := rendered(f, st.Unstaged[i], false); len(l) != 1 || l[0] != want {
			t.Errorf("note = %q, want %q", l, want)
		}
	}
	if l, _ := rendered(f, st.Unstaged[2], false); strings.Contains(strings.Join(l, ""), "\x1b[2J") {
		t.Error("escape sequence leaked to the terminal")
	}
	l, truncated := rendered(f, st.Unstaged[3], false)
	if !truncated || len(l) > previewLines {
		t.Errorf("truncated=%v lines=%d", truncated, len(l))
	}
	if l, truncated = rendered(f, st.Unstaged[3], true); truncated || len(l) < 20000 {
		t.Errorf("full: truncated=%v lines=%d", truncated, len(l))
	}
	f.ok(os.Chmod(f.Root+"/b.txt", 0o755))
	st, err := f.Status()
	f.ok(err)
	if l, _ := rendered(f, st.Unstaged[0], false); !strings.Contains(l[0], "100644 → 100755") {
		t.Errorf("mode note = %q", l)
	}
}

// drive runs commands synchronously; timers are dropped.
func drive(m *model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case tickMsg, nil:
	case tea.BatchMsg:
		for _, c := range msg {
			drive(m, c)
		}
	default:
		_, next := m.Update(msg)
		drive(m, next)
	}
}

func press(m *model, keys ...string) {
	for _, k := range keys {
		msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
		switch k {
		case "enter":
			msg = tea.KeyMsg{Type: tea.KeyEnter}
		case "tab":
			msg = tea.KeyMsg{Type: tea.KeyTab}
		}
		_, cmd := m.Update(msg)
		drive(m, cmd)
	}
}

func newUI(f *fixture) *model {
	m := newModel(f.Repo)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	drive(m, m.Init())
	return m
}

func checkScreen(t *testing.T, m *model) string {
	t.Helper()
	v := m.View()
	rows := strings.Split(v, "\n")
	if len(rows) != m.height {
		t.Errorf("%d rows, want %d", len(rows), m.height)
	}
	for _, r := range rows {
		if w := ansi.StringWidth(r); w != m.width {
			t.Errorf("row width %d, want %d: %q", w, m.width, ansi.Strip(r))
		}
	}
	return ansi.Strip(v)
}

func TestUIStageDiscardFlow(t *testing.T) {
	f := newFixture(t, true)
	m := newUI(f)
	if !strings.Contains(checkScreen(t, m), "working tree clean") {
		t.Error("clean message missing")
	}
	f.write("a.go", "package main\n")
	f.write("b.txt", "2\n")
	f.write("new.txt", "n\n")
	drive(m, m.fetchStatus())
	if !strings.Contains(checkScreen(t, m), "Unstaged (3)") {
		t.Error("refresh missed the changes")
	}
	press(m, "j", "enter") // stage b.txt; the selection moves to the next file
	f.expect("M a.go, ? new.txt | M b.txt")
	if e := m.selected(); e == nil || e.Path != "new.txt" {
		t.Errorf("selected %v", e)
	}
	press(m, "j", "enter") // down crosses into the staged list; unstage
	f.expect("M a.go, M b.txt, ? new.txt |")
	press(m, "g", "D")
	if screen := checkScreen(t, m); !strings.Contains(screen, "cannot be undone") {
		t.Error("no confirmation")
	} else if !strings.Contains(screen, "Unstaged (3)") || !strings.Contains(screen, "new.txt") {
		t.Error("the popup hides the lists under it")
	}
	press(m, "n")
	f.expect("M a.go, M b.txt, ? new.txt |")
	press(m, "D", "y")
	f.expect("M b.txt, ? new.txt |")
	press(m, "G", "D", "enter", "a") // Enter confirms like y
	f.expect("| M b.txt")
	press(m, "a") // the selection is in the staged list now
	f.expect("M b.txt |")
	press(m, "a")
	f.expect("| M b.txt")
	press(m, "D")
	if !strings.Contains(checkScreen(t, m), "unstage the file") {
		t.Error("discard of a staged file must explain itself")
	}
}

func TestUIRefreshKeepsPosition(t *testing.T) {
	f := newFixture(t, true)
	var s strings.Builder
	for i := range 200 {
		fmt.Fprintln(&s, "line", i)
	}
	f.write("b.txt", s.String())
	m := newUI(f)
	press(m, "l")
	for range 30 {
		press(m, "j")
	}
	f.write("a.go", "changed\n") // appears above the selected file
	f.write("b.txt", s.String()+"more\n")
	drive(m, m.fetchStatus())
	if m.selected().Path != "b.txt" || m.pane().scroll != 30 || !m.inDiff {
		t.Errorf("selected %v scroll %d inDiff %v", m.selected(), m.pane().scroll, m.inDiff)
	}
	press(m, "G")
	if !strings.Contains(checkScreen(t, m), "more") {
		t.Error("refreshed diff not shown")
	}
}

func TestUIFocusedDiffIsMaximised(t *testing.T) {
	f := newFixture(t, true)
	var s strings.Builder
	for i := range 100 {
		fmt.Fprintf(&s, "line %d %s\n", i, strings.Repeat("word ", 15)) // wraps only in the narrow panel
	}
	f.write("b.txt", s.String())
	f.git("add", "b.txt")
	m := newUI(f)
	if !strings.Contains(checkScreen(t, m), "Staged (1)") {
		t.Fatal("lists missing")
	}
	press(m, "l")
	if strings.Contains(checkScreen(t, m), "Staged (1)") {
		t.Error("lists still visible next to a focused diff")
	}
	for range 40 {
		press(m, "j")
	}
	line := m.pane().rowLine[m.pane().scroll]
	press(m, "h")
	if !strings.Contains(checkScreen(t, m), "Staged (1)") {
		t.Error("lists did not come back")
	}
	if got := m.pane().rowLine[m.pane().scroll]; got != line {
		t.Errorf("top line moved from %d to %d", line, got)
	}
	press(m, "l", "enter") // unstaging from the diff keeps the layout valid
	checkScreen(t, m)
}

func TestGapBetweenHunksIsMarked(t *testing.T) {
	f := newFixture(t, true)
	var s strings.Builder
	for i := range 40 {
		fmt.Fprintln(&s, "- item", i)
	}
	f.write("b.txt", s.String())
	f.git("add", "b.txt")
	f.git("commit", "-qm", "items")
	f.write("b.txt", strings.NewReplacer("item 1\n", "item one\n", "item 30\n", "item thirty\n").Replace(s.String()))
	lines, _ := rendered(f, f.expect("M b.txt |").Unstaged[0], false)
	out := ansi.Strip(strings.Join(lines, "\n"))
	if strings.Count(out, "⋯") != 1 || strings.HasPrefix(out, "⋯") {
		t.Errorf("want one marker between the hunks:\n%s", out)
	}
	if strings.Contains(out, "│") {
		t.Errorf("line number gutter is back:\n%s", out)
	}
}

func TestUICopyPath(t *testing.T) {
	copied := ""
	old := copyToClipboard
	copyToClipboard = func(s string) error { copied = s; return nil }
	defer func() { copyToClipboard = old }()

	f := newFixture(t, true)
	m := newUI(f)
	press(m, "y") // nothing selected
	if copied != "" {
		t.Fatalf("copied %q", copied)
	}
	f.write("dir/zażółć x.txt", "1\n")
	drive(m, m.fetchStatus())
	press(m, "j") // past the directory row
	for _, keys := range [][]string{{"y"}, {"l", "y"}} { // from the list and from the diff
		copied = ""
		press(m, keys...)
		if copied != "dir/zażółć x.txt" {
			t.Errorf("%v copied %q", keys, copied)
		}
		if !strings.Contains(checkScreen(t, m), "Copied dir/zażółć x.txt") {
			t.Errorf("%v: no confirmation in the footer", keys)
		}
	}
	press(m, "h")
	if strings.Contains(checkScreen(t, m), "Copied") {
		t.Error("notice did not go away")
	}
}

func TestUISwitchList(t *testing.T) {
	f := newFixture(t, true)
	f.write("a.go", "x\n")
	m := newUI(f)
	press(m, "w") // the staged list is empty, so the selection stays
	if m.section != Unstaged {
		t.Error("moved to an empty list")
	}
	f.write("b.txt", "2\n")
	f.git("add", "b.txt")
	drive(m, m.fetchStatus())
	for _, want := range []string{"b.txt", "a.go"} {
		press(m, "w")
		if e := m.selected(); e == nil || e.Path != want || m.pane().key.entry.Path != want {
			t.Errorf("selected %v, want %s", e, want)
		}
		checkScreen(t, m)
	}
}

func TestUIIgnore(t *testing.T) {
	f := newFixture(t, true)
	f.write("new.txt", "n\n")
	m := newUI(f)
	if !strings.Contains(checkScreen(t, m), "i ignore") {
		t.Error("help misses i ignore")
	}
	press(m, "i")
	f.expect("? .gitignore |")
	if got := f.read(".gitignore"); got != "/new.txt\n" {
		t.Errorf(".gitignore = %q", got)
	}
	f.write("a.go", "changed\n")
	drive(m, m.fetchStatus())
	press(m, "G", "i") // a.go sorts after .gitignore
	if !strings.Contains(checkScreen(t, m), "only untracked files") {
		t.Error("ignoring a tracked file must explain itself")
	}
}

func TestUIFooterHidesKeysThatDoNotFit(t *testing.T) {
	f := newFixture(t, true)
	f.write("new.txt", "n\n")
	m := newUI(f)
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 24})
	s := checkScreen(t, m)
	if !strings.Contains(s, ". more") || strings.Contains(s, "q quit") {
		t.Errorf("footer should hide keys behind . more:\n%s", s)
	}
	press(m, ".")
	s = checkScreen(t, m)
	for _, want := range []string{"q quit", "i ignore", ". less"} {
		if !strings.Contains(s, want) {
			t.Errorf("expanded footer misses %q:\n%s", want, s)
		}
	}
	press(m, ".")
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 24})
	if s := checkScreen(t, m); strings.Contains(s, ". more") || !strings.Contains(s, "q quit") {
		t.Errorf("a wide window shows every key:\n%s", s)
	}
}

func TestOverlayKeepsBackground(t *testing.T) {
	red := "\x1b[31m"
	bg := strings.Join([]string{
		red + "aaaaaaaaaa" + "\x1b[0m",
		red + "bbbbbbbbbb" + "\x1b[0m",
		red + "cccccccccc" + "\x1b[0m",
	}, "\n")
	got := strings.Split(overlay(bg, "XX\nYY"), "\n")
	want := []string{"aaaaXXaaaa", "bbbbYYbbbb", "cccccccccc"}
	for i, w := range want {
		if s := ansi.Strip(got[i]); s != w {
			t.Errorf("row %d = %q, want %q", i, s, w)
		}
	}
	if right := got[0][strings.Index(got[0], "XX"):]; !strings.Contains(right, red) {
		t.Errorf("right side lost its style: %q", got[0])
	}
}

func TestUIAmendChecks(t *testing.T) {
	m := newUI(newFixture(t, false))
	press(m, "A")
	if !strings.Contains(checkScreen(t, m), "nothing to amend yet") {
		t.Error("amend without commits must explain itself")
	}

	f := newFixture(t, true)
	f.git("branch", "up")
	f.git("branch", "--set-upstream-to=up")
	m = newUI(f)
	if !strings.Contains(checkScreen(t, m), "A amend") {
		t.Error("help misses A amend")
	}
	press(m, "A")
	if s := checkScreen(t, m); !strings.Contains(s, "already on up") || !strings.Contains(s, "--force") {
		t.Errorf("no warning for a pushed commit:\n%s", s)
	}
	press(m, "n")
	if m.amendOn != "" || m.busy || strings.Contains(checkScreen(t, m), "already on up") {
		t.Error("cancel did not close the warning")
	}
}
