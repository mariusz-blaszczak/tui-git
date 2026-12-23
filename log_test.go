package main

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func files(es []Entry) string {
	var s []string
	for _, e := range es {
		name := e.Path
		if e.Orig != "" {
			name = e.Orig + "->" + name
		}
		s = append(s, string(e.Code)+" "+name)
	}
	return strings.Join(s, ", ")
}

func TestLogAndCommitDetail(t *testing.T) {
	f := newFixture(t, false)
	if c, err := f.Log(0, 10); err != nil || c != nil {
		t.Fatalf("empty repository: %v %v", c, err)
	}
	f.write("a.go", "package main\n")
	f.write("b.txt", "b\nb\nb\nb\n")
	f.git("add", "-A")
	f.git("commit", "-qm", "init")
	f.write("a.go", "package main\n\nfunc main() {}\n")
	f.git("mv", "b.txt", "c.txt")
	f.write("new.txt", "n\n")
	f.git("add", "-A")
	f.git("commit", "-qm", "second\n\nbody line\twith tab")
	f.git("tag", "v1")

	log, err := f.Log(0, 10)
	f.ok(err)
	if len(log) != 2 || log[0].Subject != "second" || log[1].Subject != "init" {
		t.Fatalf("log %+v", log)
	}
	if log[0].Refs != "HEAD -> main, tag: v1" || log[0].Author != "t" || len(log[0].Parents) != 1 {
		t.Errorf("head %+v", log[0])
	}
	if time.Since(log[0].Date) > time.Minute {
		t.Errorf("date %v", log[0].Date)
	}
	if rest, _ := f.Log(1, 10); len(rest) != 1 || rest[0].Hash != log[1].Hash {
		t.Errorf("skip: %+v", rest)
	}

	d, err := f.CommitDetail(log[0].Hash)
	f.ok(err)
	if d.Message != "second\n\nbody line\twith tab" || d.Email != "t@example.com" {
		t.Errorf("detail %q %q", d.Message, d.Email)
	}
	if got := files(d.Files); got != "M a.go, R b.txt->c.txt, A new.txt" {
		t.Errorf("files %s", got)
	}
	raw, _, err := f.RawDiff(context.Background(), d.Files[0], false)
	f.ok(err)
	if !strings.Contains(string(raw), "+func main() {}") {
		t.Errorf("diff %s", raw)
	}

	root, err := f.CommitDetail(log[1].Hash)
	f.ok(err)
	if got := files(root.Files); got != "A a.go, A b.txt" {
		t.Errorf("root files %s", got)
	}
	raw, _, err = f.RawDiff(context.Background(), root.Files[1], false)
	f.ok(err)
	if !strings.Contains(string(raw), "+b") {
		t.Errorf("root diff %s", raw)
	}
}

func TestMergeShowsWhatItBrought(t *testing.T) {
	f := newFixture(t, true)
	f.git("switch", "-qc", "topic")
	f.write("topic.txt", "t\n")
	f.git("add", "-A")
	f.git("commit", "-qm", "topic")
	f.git("switch", "-q", "main")
	f.write("main.txt", "m\n")
	f.git("add", "-A")
	f.git("commit", "-qm", "main")
	f.git("merge", "-q", "--no-ff", "-m", "merge topic", "topic")
	log, err := f.Log(0, 1)
	f.ok(err)
	d, err := f.CommitDetail(log[0].Hash)
	f.ok(err)
	if got := files(d.Files); got != "A topic.txt" {
		t.Errorf("files %s", got)
	}
}

func TestRelTime(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		ago  time.Duration
		want string
	}{
		{10 * time.Second, "now"}, {5 * time.Minute, "5m"}, {3 * time.Hour, "3h"},
		{50 * time.Hour, "2d"}, {130 * 24 * time.Hour, "4mo"}, {800 * 24 * time.Hour, "2y"},
	} {
		if got := relTime(now.Add(-c.ago), now); got != c.want {
			t.Errorf("%v: %s, want %s", c.ago, got, c.want)
		}
	}
}

func TestUILog(t *testing.T) {
	copied := ""
	old := copyToClipboard
	copyToClipboard = func(s string) error { copied = s; return nil }
	defer func() { copyToClipboard = old }()

	f := newFixture(t, true)
	f.write("a.go", "package main\n\nfunc main() {\n\tx := 2\n}\n")
	f.write("c.txt", "c\n")
	f.git("add", "-A")
	f.git("commit", "-qm", "second")
	m := newUI(f)
	press(m, "2")
	screen := checkScreen(t, m)
	for _, want := range []string{"[2] Log", "Log (2)", "(HEAD -> main) second", "init"} {
		if !strings.Contains(screen, want) {
			t.Errorf("missing %q in\n%s", want, screen)
		}
	}
	press(m, "y")
	if len(copied) != 40 || !strings.Contains(screen, copied[:7]) {
		t.Errorf("copied %q", copied)
	}

	press(m, "enter")
	screen = checkScreen(t, m)
	for _, want := range []string{"Files (2)", "M a.go", "A c.txt", "t <t@example.com>", "x := 2"} {
		if !strings.Contains(screen, want) {
			t.Errorf("missing %q in\n%s", want, screen)
		}
	}
	press(m, "j", "y")
	if copied != "c.txt" || m.pane().key.entry.Path != "c.txt" {
		t.Errorf("copied %q, diff of %v", copied, m.pane().key)
	}
	press(m, "l")
	if screen = checkScreen(t, m); strings.Contains(screen, "Files (2)") {
		t.Error("files still visible next to a focused diff")
	}
	press(m, "h", "h")
	if screen = checkScreen(t, m); !strings.Contains(screen, "Log (2)") {
		t.Errorf("not back at the commits:\n%s", screen)
	}

	press(m, "j") // select init; a new commit must not move the selection
	f.write("d.txt", "d\n")
	f.git("add", "-A")
	f.git("commit", "-qm", "third")
	press(m, "1")
	if screen = checkScreen(t, m); !strings.Contains(screen, "working tree clean") {
		t.Errorf("status tab missing:\n%s", screen)
	}
	press(m, "2")
	if c := m.logCommit(); c == nil || c.Subject != "init" || len(m.log.commits) != 3 {
		t.Errorf("selected %+v of %d", c, len(m.log.commits))
	}
}

func TestUILogHideRefs(t *testing.T) {
	m := newUI(newFixture(t, true))
	press(m, "2")
	if screen := checkScreen(t, m); !strings.Contains(screen, "(HEAD -> main) init") || !strings.Contains(screen, "b hide refs") {
		t.Errorf("refs not shown:\n%s", screen)
	}
	press(m, "b")
	screen := checkScreen(t, m)
	if strings.Contains(screen, "HEAD -> main") || !strings.Contains(screen, "init") || !strings.Contains(screen, "b show refs") {
		t.Errorf("refs not hidden:\n%s", screen)
	}
	press(m, "enter")
	if screen = checkScreen(t, m); !strings.Contains(screen, "HEAD -> main") {
		t.Errorf("opened commit lost its refs:\n%s", screen)
	}
	press(m, "h", "b")
	if screen = checkScreen(t, m); !strings.Contains(screen, "(HEAD -> main) init") {
		t.Errorf("refs not shown again:\n%s", screen)
	}
}

func TestUILogEmptyRepository(t *testing.T) {
	m := newUI(newFixture(t, false))
	press(m, "2", "enter", "y")
	if !strings.Contains(checkScreen(t, m), "No commits yet") {
		t.Error("no empty message")
	}
}

func TestUILogLoadsMore(t *testing.T) {
	f := newFixture(t, true)
	cmd := exec.Command("sh", "-c", `for i in $(seq 250); do git commit -q --allow-empty -m "c$i"; done`)
	cmd.Dir = f.Root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	m := newUI(f)
	press(m, "2")
	if len(m.log.commits) != logPage || !m.log.more {
		t.Fatalf("%d commits, more %v", len(m.log.commits), m.log.more)
	}
	press(m, "G")
	press(m, "G")
	if len(m.log.commits) != 251 || m.log.more || m.logCommit().Subject != "init" {
		t.Errorf("%d commits, more %v, selected %+v", len(m.log.commits), m.log.more, m.logCommit())
	}
	checkScreen(t, m)
}
