package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// Section tells which list an entry belongs to.
type Section int

const (
	Unstaged Section = iota
	Staged
)

// Entry is one file in the unstaged or staged list, or in a commit.
type Entry struct {
	Section   Section
	Path      string
	Orig      string // previous path of a rename/copy, otherwise empty
	Code      byte   // M, A, D, R, C, T, '?' (untracked) or 'U' (conflict)
	Submodule bool
	// A file of a commit is shown as the diff Base..Commit; both are empty for
	// a file of the working tree.
	Base, Commit string
}

func (e Entry) Untracked() bool { return e.Code == '?' }
func (e Entry) Conflict() bool  { return e.Code == 'U' }

// NestedRepo reports an untracked directory that is a git repository itself.
func (e Entry) NestedRepo() bool { return e.Untracked() && strings.HasSuffix(e.Path, "/") }

func (e Entry) paths() []string {
	if e.Orig != "" {
		return []string{e.Path, e.Orig}
	}
	return []string{e.Path}
}

type Status struct {
	Branch   string
	Unstaged []Entry
	Staged   []Entry
}

// Repo runs git commands in the root of a working tree.
type Repo struct{ Root string }

func OpenRepo(dir string) (*Repo, error) {
	cmd := exec.Command("git", "rev-parse", "--show-toplevel")
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, errors.New(msg)
		}
		return nil, err
	}
	root := strings.TrimSuffix(string(out), "\n")
	if root == "" {
		return nil, errors.New("not inside a git working tree")
	}
	return &Repo{Root: root}, nil
}

func (r *Repo) command(ctx context.Context, args ...string) *exec.Cmd {
	// Literal pathspecs: file names such as "*.go" or ":x" must never act as patterns.
	base := []string{"--literal-pathspecs", "-c", "core.quotepath=false"}
	cmd := exec.CommandContext(ctx, "git", append(base, args...)...)
	cmd.Dir = r.Root
	return cmd
}

func (r *Repo) run(stdin io.Reader, args ...string) (string, error) {
	cmd := r.command(context.Background(), args...)
	cmd.Stdin = stdin
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", args[0], msg)
	}
	return stdout.String(), nil
}

func (r *Repo) Status() (Status, error) {
	// No optional locks: background polling must not disturb other git processes.
	out, err := r.run(nil, "--no-optional-locks", "status", "--porcelain=v2", "--branch", "-z", "--untracked-files=all")
	if err != nil {
		return Status{}, err
	}
	return parseStatus(out)
}

func parseStatus(out string) (Status, error) {
	var st Status
	recs := strings.Split(out, "\x00")
	for i := 0; i < len(recs); i++ {
		rec := recs[i]
		if rec == "" {
			continue
		}
		switch rec[0] {
		case '#':
			if b, ok := strings.CutPrefix(rec, "# branch.head "); ok {
				st.Branch = b
			}
		case '?':
			st.Unstaged = append(st.Unstaged, Entry{Section: Unstaged, Path: rec[2:], Code: '?'})
		case 'u':
			f := strings.SplitN(rec, " ", 11)
			if len(f) != 11 {
				return st, fmt.Errorf("unexpected git status record %q", rec)
			}
			st.Unstaged = append(st.Unstaged, Entry{Section: Unstaged, Path: f[10], Code: 'U'})
		case '1', '2':
			n := 9
			if rec[0] == '2' {
				n = 10
			}
			f := strings.SplitN(rec, " ", n)
			if len(f) != n {
				return st, fmt.Errorf("unexpected git status record %q", rec)
			}
			orig := ""
			if rec[0] == '2' {
				i++
				if i >= len(recs) {
					return st, fmt.Errorf("truncated git status output")
				}
				orig = recs[i]
			}
			add := func(list *[]Entry, s Section, code byte) {
				if code == '.' {
					return
				}
				e := Entry{Section: s, Path: f[n-1], Code: code, Submodule: f[2][0] == 'S'}
				if code == 'R' || code == 'C' {
					e.Orig = orig
				}
				*list = append(*list, e)
			}
			add(&st.Staged, Staged, f[1][0])
			add(&st.Unstaged, Unstaged, f[1][1])
		}
	}
	return st, nil
}

func stageBlocker(e Entry) error {
	switch {
	case e.Conflict():
		return errors.New("this file has a merge conflict; resolve it outside tui-git")
	case e.NestedRepo():
		return errors.New("this is a separate git repository; staging it is not supported")
	}
	return nil
}

// checkAll returns the first error of check among es. With more than one
// entry the error names its file.
func checkAll(es []Entry, check func(Entry) error) error {
	for _, e := range es {
		if err := check(e); err != nil {
			if len(es) > 1 {
				return fmt.Errorf("%s: %w", e.Path, err)
			}
			return err
		}
	}
	return nil
}

// withPaths runs git with the paths of es, passed on stdin so that any number
// of them fits.
func (r *Repo) withPaths(es []Entry, args ...string) error {
	var list strings.Builder
	for _, e := range es {
		for _, p := range e.paths() {
			list.WriteString(p + "\x00")
		}
	}
	if list.Len() == 0 {
		return nil
	}
	_, err := r.run(strings.NewReader(list.String()), append(args, "--pathspec-from-file=-", "--pathspec-file-nul")...)
	return err
}

// Stage stages the files; if any of them cannot be staged, none is.
func (r *Repo) Stage(es ...Entry) error {
	if err := checkAll(es, stageBlocker); err != nil {
		return err
	}
	return r.withPaths(es, "add", "-A")
}

// StageAll stages everything except conflicts and nested repositories.
func (r *Repo) StageAll() error {
	st, err := r.Status()
	if err != nil {
		return err
	}
	var es []Entry
	for _, e := range st.Unstaged {
		if stageBlocker(e) == nil {
			es = append(es, e)
		}
	}
	return r.withPaths(es, "add", "-A")
}

func (r *Repo) Unstage(es ...Entry) error { return r.withPaths(es, "reset", "-q") }

// UnstageAll unstages every listed file. Paths are passed explicitly because a
// plain `git reset` would also abort a merge in progress.
func (r *Repo) UnstageAll() error {
	st, err := r.Status()
	if err != nil {
		return err
	}
	return r.Unstage(st.Staged...)
}

func discardBlocker(e Entry) error {
	switch {
	case e.Section == Staged:
		return errors.New("unstage the file before discarding it")
	case e.Conflict():
		return errors.New("this file has a merge conflict; resolve it outside tui-git")
	case e.NestedRepo(), e.Submodule:
		return errors.New("discarding a nested repository or submodule is not supported")
	case e.Orig != "":
		return errors.New("discarding an unstaged rename is not supported")
	}
	return nil
}

// trashes reports whether discarding e moves the file to the Trash. 'A' in the
// unstaged list is `git add -N`: the index holds no content to restore from.
func (e Entry) trashes() bool { return e.Untracked() || e.Code == 'A' }

// Discard drops unstaged changes. Files without a version in git go to the
// Trash. If any of the files cannot be discarded, none is.
func (r *Repo) Discard(es ...Entry) error {
	if err := checkAll(es, discardBlocker); err != nil {
		return err
	}
	// The files may have changed state while the confirmation was open.
	st, err := r.Status()
	if err != nil {
		return err
	}
	var restore, trash []Entry
	for _, e := range es {
		if !slices.Contains(st.Unstaged, e) {
			if len(es) > 1 {
				return fmt.Errorf("%s changed state in the meantime; nothing was discarded", e.Path)
			}
			return errors.New("the file changed state in the meantime; nothing was discarded")
		}
		if e.trashes() {
			trash = append(trash, e)
		} else {
			restore = append(restore, e)
		}
	}
	if err := r.withPaths(restore, "restore", "--worktree"); err != nil {
		return err
	}
	for _, e := range trash {
		if err := moveToTrash(filepath.Join(r.Root, e.Path)); err != nil {
			return err
		}
		if e.Code == 'A' {
			if err := r.Unstage(e); err != nil {
				return err
			}
		}
	}
	return nil
}

func ignoreBlocker(e Entry) error {
	switch {
	case e.Section == Staged || !e.Untracked():
		return errors.New("only untracked files can be ignored; git keeps tracking a file that is already in the index")
	case e.Path == ".gitignore":
		return errors.New("ignoring .gitignore itself is not supported")
	case strings.ContainsAny(e.Path, "\n\r"):
		return errors.New("a file name with a line break cannot be written to .gitignore")
	}
	return nil
}

// ignorePattern matches exactly path, relative to the repository root: the
// leading slash anchors it, and characters with a meaning in .gitignore are
// escaped.
func ignorePattern(path string) string {
	var b strings.Builder
	b.WriteByte('/')
	for _, c := range path {
		if strings.ContainsRune(`\*?[]!#`, c) {
			b.WriteByte('\\')
		}
		b.WriteRune(c)
	}
	s := b.String()
	if t := strings.TrimRight(s, " "); t != s {
		s = t + strings.Repeat(`\ `, len(s)-len(t)) // trailing spaces are dropped unless escaped
	}
	return s
}

// Ignore appends the path of an untracked file to the .gitignore in the
// repository root.
func (r *Repo) Ignore(e Entry) error {
	if err := ignoreBlocker(e); err != nil {
		return err
	}
	return r.appendIgnore(ignorePattern(e.Path))
}

// IgnoreDir appends a directory to the .gitignore in the repository root;
// es are the files in it, which must all be untracked.
func (r *Repo) IgnoreDir(dir string, es []Entry) error {
	if err := checkAll(es, ignoreBlocker); err != nil {
		return err
	}
	return r.appendIgnore(ignorePattern(dir) + "/")
}

func (r *Repo) appendIgnore(pattern string) error {
	name := filepath.Join(r.Root, ".gitignore")
	old, err := os.ReadFile(name)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	line := pattern + "\n"
	if len(old) > 0 && old[len(old)-1] != '\n' {
		line = "\n" + line
	}
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(line)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// moveToTrash is a variable so that tests do not fill the real Trash.
var moveToTrash = func(path string) error {
	out, err := exec.Command("/usr/bin/trash", path).CombinedOutput()
	if err != nil {
		return fmt.Errorf("moving to Trash failed: %s %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}

// copyToClipboard is a variable so that tests do not touch the real clipboard.
var copyToClipboard = func(text string) error {
	cmd := exec.Command("/usr/bin/pbcopy")
	cmd.Env = append(os.Environ(), "LC_ALL=en_US.UTF-8") // otherwise non-ASCII text may get mangled
	cmd.Stdin = strings.NewReader(text)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("copying to the clipboard failed: %w", err)
	}
	return nil
}

func (r *Repo) Merging() bool {
	_, err := r.run(nil, "rev-parse", "-q", "--verify", "MERGE_HEAD")
	return err == nil
}

// HasCommits reports whether HEAD points at a commit.
func (r *Repo) HasCommits() bool {
	_, err := r.run(nil, "rev-parse", "-q", "--verify", "HEAD^{commit}")
	return err == nil
}

// PushedTo returns the upstream branch when HEAD is already on it.
func (r *Repo) PushedTo() (string, bool) {
	up, err := r.run(nil, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}")
	if err != nil {
		return "", false
	}
	if _, err := r.run(nil, "merge-base", "--is-ancestor", "HEAD", "@{upstream}"); err != nil {
		return "", false
	}
	return strings.TrimSpace(up), true
}

// CommitCommand opens the user's git editor, so it needs the terminal.
func (r *Repo) CommitCommand(amend bool) *exec.Cmd {
	args := []string{"commit"}
	if amend {
		args = append(args, "--amend")
	}
	cmd := exec.Command("git", args...)
	cmd.Dir = r.Root
	return cmd
}

const (
	previewLines = 5000
	previewBytes = 1 << 20
)

// RawDiff returns the patch of one entry. Unless full is set it stops at the
// preview limits and reports truncated.
func (r *Repo) RawDiff(ctx context.Context, e Entry, full bool) (raw []byte, truncated bool, err error) {
	if e.NestedRepo() {
		return nil, false, nil
	}
	args := []string{"--no-optional-locks", "diff", "--no-color", "--no-ext-diff", "--src-prefix=a/", "--dst-prefix=b/"}
	switch {
	case e.Commit != "":
		args = append(append(args, "-M", e.Base, e.Commit, "--"), e.paths()...)
	case e.Untracked():
		args = append(args, "--no-index", "--", "/dev/null", e.Path)
	case e.Section == Staged:
		args = append(append(args, "--cached", "-M", "--"), e.paths()...)
	default:
		args = append(append(args, "-M", "--"), e.paths()...)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := r.command(ctx, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	var buf bytes.Buffer
	rd := bufio.NewReaderSize(pipe, 64<<10)
	for lines := 0; ; {
		chunk, rerr := rd.ReadSlice('\n')
		buf.Write(chunk)
		if rerr == nil {
			lines++
		} else if rerr != bufio.ErrBufferFull {
			break
		}
		if !full && (lines >= previewLines || buf.Len() >= previewBytes) {
			if _, perr := rd.Peek(1); perr == nil {
				truncated = true
			}
			break
		}
	}
	if truncated {
		cancel()
		_ = cmd.Wait()
		return buf.Bytes(), true, nil
	}
	err = cmd.Wait()
	var exit *exec.ExitError
	if e.Untracked() && errors.As(err, &exit) && exit.ExitCode() == 1 {
		err = nil // --no-index exits with 1 when files differ
	}
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			err = errors.New(msg)
		}
		return nil, false, err
	}
	return buf.Bytes(), false, nil
}

func checkTools() error {
	for _, t := range []string{"git", "delta"} {
		if _, err := exec.LookPath(t); err != nil {
			hint := t
			if t == "delta" {
				hint = "git-delta"
			}
			return fmt.Errorf("%s not found; install it with: brew install %s", t, hint)
		}
	}
	if _, err := os.Stat("/usr/bin/trash"); err != nil {
		return errors.New("/usr/bin/trash not found (requires macOS 15 or newer)")
	}
	return nil
}
