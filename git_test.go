package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type fixture struct {
	*testing.T
	*Repo
	trash string
}

func newFixture(t *testing.T, commit bool) *fixture {
	t.Helper()
	// Isolate from the user's git configuration.
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, who := range []string{"AUTHOR", "COMMITTER"} {
		t.Setenv("GIT_"+who+"_NAME", "t")
		t.Setenv("GIT_"+who+"_EMAIL", "t@example.com")
	}
	f := &fixture{T: t, Repo: &Repo{Root: t.TempDir()}, trash: t.TempDir()}
	old := moveToTrash
	moveToTrash = func(p string) error { return os.Rename(p, filepath.Join(f.trash, filepath.Base(p))) }
	t.Cleanup(func() { moveToTrash = old })
	f.git("init", "-q", "-b", "main")
	if commit {
		f.write("a.go", "package main\n\nfunc main() {\n\tx := 1\n}\n")
		f.write("b.txt", "b\n")
		f.git("add", "-A")
		f.git("commit", "-qm", "init")
	}
	return f
}

func (f *fixture) git(args ...string) string {
	f.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = f.Root
	out, err := cmd.CombinedOutput()
	if err != nil {
		f.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func (f *fixture) write(name, content string) {
	f.Helper()
	p := filepath.Join(f.Root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		f.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		f.Fatal(err)
	}
}

func (f *fixture) read(name string) string {
	f.Helper()
	b, err := os.ReadFile(filepath.Join(f.Root, name))
	if err != nil {
		f.Fatal(err)
	}
	return string(b)
}

func (f *fixture) ok(err error) {
	f.Helper()
	if err != nil {
		f.Fatal(err)
	}
}

// expect compares the status, written as "M a.go | A new" (unstaged | staged).
func (f *fixture) expect(want string) Status {
	f.Helper()
	st, err := f.Status()
	f.ok(err)
	show := func(l []Entry) string {
		var s []string
		for _, e := range l {
			s = append(s, string(e.Code)+" "+e.Path)
		}
		return strings.Join(s, ", ")
	}
	if got := strings.TrimSpace(show(st.Unstaged) + " | " + show(st.Staged)); got != want {
		f.Fatalf("status = %q, want %q", got, want)
	}
	return st
}

func TestStageUnstageAwkwardNames(t *testing.T) {
	names := []string{"with space.txt", "zażółć gęślą.txt", "*.go", ":(top)x", "-rf", "new\nline", `quo"te`, "dir/sub/ź.txt"}
	for _, commit := range []bool{true, false} { // false: repository without commits
		for _, n := range names {
			f := newFixture(t, commit)
			f.write(n, "hi\n")
			f.write("other.go", "x\n")
			find := func(l []Entry) Entry {
				for _, e := range l {
					if e.Path == n {
						return e
					}
				}
				t.Fatalf("%q not listed in %v", n, l)
				return Entry{}
			}
			st, err := f.Status()
			f.ok(err)
			e := find(st.Unstaged)
			raw, _, err := f.RawDiff(context.Background(), e, false)
			f.ok(err)
			if !strings.Contains(string(raw), "+hi") {
				t.Fatalf("%q: untracked diff = %q", n, raw)
			}
			f.ok(f.Stage(e))
			st, err = f.Status()
			f.ok(err)
			if len(st.Staged) != 1 {
				t.Fatalf("%q: staged %v", n, st.Staged)
			}
			e = find(st.Staged)
			raw, _, err = f.RawDiff(context.Background(), e, false)
			f.ok(err)
			if !strings.Contains(string(raw), "+hi") {
				t.Fatalf("%q: staged diff = %q", n, raw)
			}
			f.ok(f.Unstage(e))
			st, err = f.Status()
			f.ok(err)
			if len(st.Staged) != 0 || len(st.Unstaged) != 2 {
				t.Fatalf("%q: after unstage %+v", n, st)
			}
		}
	}
}

func TestDeleteAndRename(t *testing.T) {
	f := newFixture(t, true)
	f.ok(os.Remove(filepath.Join(f.Root, "b.txt")))
	st := f.expect("D b.txt |")
	f.ok(f.Stage(st.Unstaged[0]))
	st = f.expect("| D b.txt")
	f.ok(f.Unstage(st.Staged[0]))
	st = f.expect("D b.txt |")
	f.ok(f.Discard(st.Unstaged[0]))
	f.expect("|")

	f.git("mv", "a.go", "c d.go")
	st = f.expect("| R c d.go")
	if st.Staged[0].Orig != "a.go" {
		t.Fatalf("orig = %q", st.Staged[0].Orig)
	}
	raw, _, err := f.RawDiff(context.Background(), st.Staged[0], false)
	f.ok(err)
	if !strings.Contains(string(raw), "rename from a.go") {
		t.Fatalf("diff = %s", raw)
	}
	f.ok(f.Unstage(st.Staged[0]))
	f.expect("D a.go, ? c d.go |")
}

func TestDiscardKeepsStagedPart(t *testing.T) {
	f := newFixture(t, true)
	f.write("b.txt", "staged\n")
	f.git("add", "b.txt")
	f.write("b.txt", "unstaged\n")
	st := f.expect("M b.txt | M b.txt")
	if f.Discard(st.Staged[0]) == nil {
		t.Fatal("discarding a staged entry must fail")
	}
	f.ok(f.Discard(st.Unstaged[0]))
	if got := f.read("b.txt"); got != "staged\n" {
		t.Fatalf("content = %q", got)
	}
	f.expect("| M b.txt")
}

func TestDiscardUsesTrash(t *testing.T) {
	f := newFixture(t, true)
	f.write("new.txt", "precious\n")
	f.write("intent.txt", "precious\n")
	f.git("add", "-N", "intent.txt")
	st := f.expect("A intent.txt, ? new.txt |")
	for _, e := range st.Unstaged {
		f.ok(f.Discard(e))
		b, err := os.ReadFile(filepath.Join(f.trash, e.Path))
		if err != nil || string(b) != "precious\n" {
			t.Fatalf("%s not in trash: %q %v", e.Path, b, err)
		}
	}
	f.expect("|")
}

func TestDiscardRefusesWhenStateChanged(t *testing.T) {
	f := newFixture(t, true)
	f.write("new.txt", "x\n")
	e := f.expect("? new.txt |").Unstaged[0]
	f.git("add", "new.txt")
	f.write("new.txt", "y\n")
	if f.Discard(e) == nil {
		t.Fatal("want an error")
	}
	if f.read("new.txt") != "y\n" {
		t.Fatal("file was touched")
	}
}

func TestConflictIsProtected(t *testing.T) {
	f := newFixture(t, true)
	f.git("checkout", "-qb", "other")
	f.write("b.txt", "other\n")
	f.git("commit", "-qam", "other")
	f.git("checkout", "-q", "main")
	f.write("b.txt", "main\n")
	f.git("commit", "-qam", "main")
	cmd := exec.Command("git", "merge", "other")
	cmd.Dir = f.Root
	if cmd.Run() == nil {
		t.Fatal("expected a conflict")
	}
	f.write("new.txt", "n\n")
	st := f.expect("U b.txt, ? new.txt |")
	if f.Stage(st.Unstaged[0]) == nil || f.Discard(st.Unstaged[0]) == nil {
		t.Fatal("conflict must be protected")
	}
	if !f.Merging() {
		t.Fatal("merge not detected")
	}
	f.ok(f.StageAll())
	f.expect("U b.txt | A new.txt")
	f.ok(f.UnstageAll())
	f.expect("U b.txt, ? new.txt |")
	if !f.Merging() {
		t.Fatal("unstage all aborted the merge")
	}
}

func TestStageAllSkipsNestedRepo(t *testing.T) {
	f := newFixture(t, true)
	f.ok(f.StageAll()) // nothing to do
	f.write("nested/x", "x\n")
	f.git("-C", "nested", "init", "-q")
	f.git("-C", "nested", "add", "-A")
	f.git("-C", "nested", "commit", "-qm", "n")
	f.write("b.txt", "2\n")
	f.ok(os.Remove(filepath.Join(f.Root, "a.go")))
	st := f.expect("D a.go, M b.txt, ? nested/ |")
	if f.Discard(st.Unstaged[2]) == nil {
		t.Fatal("nested repository must be protected")
	}
	f.ok(f.StageAll())
	f.expect("? nested/ | D a.go, M b.txt")
}

func TestUnstageAll(t *testing.T) {
	for _, commit := range []bool{true, false} {
		f := newFixture(t, commit)
		f.ok(f.UnstageAll()) // nothing to do
		f.write("*.x", "1\n")
		f.write("ź ź.txt", "2\n")
		if commit {
			f.git("mv", "a.go", "c.go")
		}
		f.ok(f.StageAll())
		f.ok(f.UnstageAll())
		if commit {
			f.expect("D a.go, ? *.x, ? c.go, ? ź ź.txt |")
		} else {
			f.expect("? *.x, ? ź ź.txt |")
		}
	}
}

func TestCommit(t *testing.T) {
	f := newFixture(t, true)
	f.write("b.txt", "2\n")
	f.ok(f.StageAll())
	t.Setenv("GIT_EDITOR", "echo message >")
	if out, err := f.CommitCommand(false).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	f.expect("|")
	if got := strings.TrimSpace(f.git("log", "-1", "--format=%s")); got != "message" {
		t.Fatalf("subject = %q", got)
	}

	f.write("c.txt", "c\n")
	f.ok(f.StageAll())
	t.Setenv("GIT_EDITOR", "echo amended >")
	if out, err := f.CommitCommand(true).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	f.expect("|")
	if got := f.git("log", "--format=%s", "--name-only", "HEAD~1..HEAD"); !strings.Contains(got, "amended") || !strings.Contains(got, "b.txt") || !strings.Contains(got, "c.txt") {
		t.Fatalf("amended commit = %q", got)
	}
	if n := strings.TrimSpace(f.git("rev-list", "--count", "HEAD")); n != "2" {
		t.Fatalf("%s commits, want 2", n)
	}
}

func TestPushedTo(t *testing.T) {
	f := newFixture(t, false)
	if f.HasCommits() {
		t.Error("an empty repository has commits")
	}
	f.write("a", "a\n")
	f.git("add", "a")
	f.git("commit", "-qm", "a")
	if _, ok := f.PushedTo(); ok || !f.HasCommits() {
		t.Error("no upstream, yet pushed")
	}
	f.git("branch", "up")
	f.git("branch", "--set-upstream-to=up")
	if up, ok := f.PushedTo(); !ok || up != "up" {
		t.Errorf("PushedTo = %q %v", up, ok)
	}
	f.git("commit", "-qm", "b", "--allow-empty")
	if _, ok := f.PushedTo(); ok {
		t.Error("a commit not on the upstream counts as pushed")
	}
}

func TestRealTrash(t *testing.T) {
	if os.Getenv("TEST_REAL_TRASH") == "" {
		t.Skip("set TEST_REAL_TRASH=1 to move a file to the real Trash")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	link := filepath.Join(dir, "tui-git test ź link")
	if err := os.WriteFile(target, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := moveToTrash(link); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatal("link still exists")
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatal("trash followed the symlink")
	}
}

func TestIgnore(t *testing.T) {
	f := newFixture(t, true)
	names := []string{"with space.txt", "trailing ", "zażółć.txt", "*.go", "[ab].txt", "#hash", "!bang", `back\slash`, "q?", "dir/sub/x.log"}
	for _, n := range names {
		f.write(n, "x\n")
	}
	f.write("keep.go", "x\n") // must survive the "*.go" pattern
	f.write(".gitignore", "tmp/") // no trailing newline
	st, err := f.Status()
	f.ok(err)
	for _, e := range st.Unstaged {
		if e.Path != "keep.go" && e.Path != ".gitignore" {
			f.ok(f.Ignore(e))
		}
	}
	f.expect("? .gitignore, ? keep.go |")
	if got := f.read(".gitignore"); !strings.HasPrefix(got, "tmp/\n/") {
		t.Errorf(".gitignore = %q", got)
	}
	st = f.expect("? .gitignore, ? keep.go |")
	if f.Ignore(st.Unstaged[0]) == nil {
		t.Error("ignoring .gitignore must fail")
	}
	f.write("b.txt", "changed\n")
	st = f.expect("M b.txt, ? .gitignore, ? keep.go |")
	if f.Ignore(st.Unstaged[0]) == nil {
		t.Error("ignoring a tracked file must fail")
	}
}
