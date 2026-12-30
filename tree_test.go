package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

func entries(paths ...string) []Entry {
	var es []Entry
	for _, p := range paths {
		es = append(es, Entry{Path: p, Code: 'M'})
	}
	return es
}

func showTree(t *fileTree) string {
	var b strings.Builder
	for _, r := range t.rows {
		mark := ""
		if r.dir {
			mark = "▾ "
			if r.collapsed {
				mark = "▸ "
			}
		}
		fmt.Fprintf(&b, "%s%s%s\n", strings.Repeat("  ", r.depth), mark, r.name)
	}
	return b.String()
}

func TestTreeJoinsDirectoriesAndSortsLikeGit(t *testing.T) {
	var tr fileTree
	tr.set(entries("todo.md", "sub/", "spec/services/ui/trees/b.rb", "ticket.md",
		"spec/lib/objs/mod/myp/job.rb", "spec/services/ui/forms/obj.rb", "spec/services/ui/trees/a.rb", "spec.rb"))
	want := `spec.rb
▾ spec
  ▾ lib/objs/mod/myp
    job.rb
  ▾ services/ui
    ▾ forms
      obj.rb
    ▾ trees
      a.rb
      b.rb
sub/
ticket.md
todo.md
`
	if got := showTree(&tr); got != want {
		t.Errorf("tree:\n%s\nwant:\n%s", got, want)
	}
	if r := tr.rows[1]; r.path != "spec" || len(r.entries) != 4 {
		t.Errorf("spec row %+v", r)
	}
	if r := tr.rows[2]; r.path != "spec/lib/objs/mod/myp" || len(r.entries) != 1 {
		t.Errorf("joined row %+v", r)
	}
	if r := tr.rows[10]; r.dir || r.path != "sub/" {
		t.Errorf("a nested repository is a file: %+v", r)
	}
}

func TestTreeCollapsesBigDirectories(t *testing.T) {
	var paths []string
	for i := range 4 {
		paths = append(paths, fmt.Sprintf("big/x/%d", i), fmt.Sprintf("big/y/%d", i))
	}
	for i := range collapseAt - 1 {
		paths = append(paths, fmt.Sprintf("small/%d", i))
	}
	var tr fileTree
	tr.set(entries(paths...))
	if got := showTree(&tr); !strings.HasPrefix(got, "▸ big\n▾ small\n  0\n") {
		t.Fatalf("tree:\n%s", got)
	}
	tr.setCollapsed(0, false)
	tr.setCollapsed(1, true) // big/x
	if got := showTree(&tr); !strings.HasPrefix(got, "▾ big\n  ▸ x\n  ▾ y\n    0\n") {
		t.Fatalf("tree:\n%s", got)
	}

	// A refresh keeps what was chosen, also below a collapsed directory,
	// even when a directory grows past the limit.
	tr.setCollapsed(0, true)
	tr.set(entries(append(paths, "small/new")...))
	tr.setCollapsed(0, false)
	if got := showTree(&tr); !strings.HasPrefix(got, "▾ big\n  ▸ x\n  ▾ y\n") || !strings.Contains(got, "▾ small\n") {
		t.Errorf("tree:\n%s", got)
	}
	if tr.setCollapsed(0, false) || tr.setCollapsed(2, true) == false {
		t.Error("setCollapsed reports changes wrongly")
	}
}

func TestUIDirectory(t *testing.T) {
	copied := ""
	old := copyToClipboard
	copyToClipboard = func(s string) error { copied = s; return nil }
	defer func() { copyToClipboard = old }()

	f := newFixture(t, true)
	f.write("dir/x.txt", "x\n")
	f.write("dir/y.txt", "y\n")
	f.write("top.txt", "t\n")
	m := newUI(f)
	screen := checkScreen(t, m)
	for _, want := range []string{"Unstaged (3)", "▾dir", "?   x.txt", "dir/ — 2 files", "h collapse"} {
		if !strings.Contains(screen, want) {
			t.Errorf("missing %q in\n%s", want, screen)
		}
	}
	press(m, "h")
	if screen = checkScreen(t, m); !strings.Contains(screen, "▸dir") || strings.Contains(screen, "x.txt") || !strings.Contains(screen, "l expand") {
		t.Errorf("not collapsed:\n%s", screen)
	}
	press(m, "l", "y")
	if m.inDiff || copied != "dir" || !strings.Contains(checkScreen(t, m), "x.txt") {
		t.Errorf("inDiff %v copied %q", m.inDiff, copied)
	}
	press(m, "j", "h") // h on a file goes nowhere
	if e := m.selected(); m.inDiff || e == nil || e.Path != "dir/x.txt" {
		t.Errorf("selected %v", e)
	}

	press(m, "g", "enter")
	f.expect("? top.txt | A dir/x.txt, A dir/y.txt")
	press(m, "j") // into the staged list
	if r := m.row(); m.section != Staged || r == nil || r.path != "dir" {
		t.Fatalf("section %v row %+v", m.section, r)
	}
	press(m, "enter")
	f.expect("? dir/x.txt, ? dir/y.txt, ? top.txt |")

	press(m, "g", "D")
	if screen = checkScreen(t, m); !strings.Contains(screen, "all 2 files") || !strings.Contains(screen, "2 new files go to the Trash") {
		t.Errorf("no confirmation:\n%s", screen)
	}
	press(m, "y")
	f.expect("? top.txt |")

	f.write("dir/x.txt", "x\n")
	f.write("a.go", "changed\n")
	f.write("other/a.go", "a\n")
	f.git("add", "other")
	f.write("other/a.go", "b\n")
	drive(m, m.fetchStatus())
	press(m, "g", "j", "i") // dir is untracked
	f.expect("M a.go, M other/a.go, ? .gitignore, ? top.txt | A other/a.go")
	if got := f.read(".gitignore"); got != "/dir/\n" {
		t.Errorf(".gitignore = %q", got)
	}
	m.cursor[Unstaged] = 2 // other
	if r := m.row(); r == nil || r.path != "other" {
		t.Fatalf("row %+v", r)
	}
	press(m, "i")
	if !strings.Contains(checkScreen(t, m), "other/a.go: only untracked files") {
		t.Errorf("ignoring a tracked directory must explain itself:\n%s", checkScreen(t, m))
	}
}

func TestUILogTree(t *testing.T) {
	f := newFixture(t, true)
	f.write("dir/x.txt", "x\n")
	f.write("dir/y.txt", "y\n")
	f.git("add", "-A")
	f.git("commit", "-qm", "dir")
	m := newUI(f)
	press(m, "2", "enter")
	screen := checkScreen(t, m)
	for _, want := range []string{"Files (2)", "▾dir", "dir/ — 2 files", "h collapse"} {
		if !strings.Contains(screen, want) {
			t.Errorf("missing %q in\n%s", want, screen)
		}
	}
	press(m, "h")
	if m.log.level != levelFiles || !strings.Contains(checkScreen(t, m), "▸dir") {
		t.Fatal("h did not collapse the directory")
	}
	press(m, "h")
	if m.log.level != levelCommits {
		t.Fatal("h on a collapsed directory goes back to the commits")
	}
	press(m, "enter", "j", "l")
	if m.log.level != levelDiff || m.pane().key.entry.Path != "dir/x.txt" {
		t.Errorf("level %v diff %v", m.log.level, m.pane().key)
	}
	press(m, "h", "k", "esc")
	if m.log.level != levelCommits {
		t.Error("esc goes back even on an expanded directory")
	}
}

func TestUIListWidensToShowNames(t *testing.T) {
	f := newFixture(t, true)
	long := "spec/services/ui/trees/equipments_tree_config_spec.rb"
	f.write(long, "x\n")
	m := newUI(f) // 100 columns
	if !strings.Contains(checkScreen(t, m), "equipments_tree_config_spec.rb") {
		t.Errorf("name cut:\n%s", checkScreen(t, m))
	}
	if w := m.leftWidth(tabStatus); w <= 30 || w > 50 {
		t.Errorf("left width %d", w)
	}
	f.write("short.txt", "x\n")
	f.ok(os.Remove(f.Root + "/" + long))
	drive(m, m.fetchStatus())
	if w := m.leftWidth(tabStatus); w != 30 {
		t.Errorf("short names: left width %d, want 30%%", w)
	}
	f.write("a/"+strings.Repeat("x", 80), "x\n")
	drive(m, m.fetchStatus())
	if w := m.leftWidth(tabStatus); w != 50 {
		t.Errorf("long names: left width %d, want half", w)
	}
	checkScreen(t, m)
}
