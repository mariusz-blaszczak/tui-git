package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Commit is one row of the log.
type Commit struct {
	Hash    string
	Parents []string
	Author  string
	Date    time.Time
	Refs    string // branches and tags pointing at the commit, e.g. "HEAD -> main, tag: v1"
	Subject string
}

// CommitDetail is an opened commit: its full message and the files it changed.
type CommitDetail struct {
	Commit
	Email   string
	Message string
	Files   []Entry
}

// The fields of a commit, separated by NUL.
const commitFormat = "%H%x00%P%x00%an%x00%at%x00%D%x00%s%x00%ae%x00%B"

const commitFields = 8

// Log returns up to n commits of HEAD after skipping the first skip. A
// repository without commits has an empty log.
func (r *Repo) Log(skip, n int) ([]Commit, error) {
	if _, err := r.run(nil, "rev-parse", "-q", "--verify", "HEAD"); err != nil {
		return nil, nil
	}
	// %x1e ends each record: a message body may hold any other separator.
	out, err := r.run(nil, "--no-optional-locks", "log", "--no-show-signature", "--no-color",
		"--format="+commitFormat+"%x1e", fmt.Sprintf("--skip=%d", skip), fmt.Sprintf("--max-count=%d", n), "HEAD", "--")
	if err != nil {
		return nil, err
	}
	var commits []Commit
	for _, rec := range strings.Split(out, "\x1e") {
		rec = strings.TrimPrefix(rec, "\n")
		if rec == "" {
			continue
		}
		c, _, err := parseCommit(rec)
		if err != nil {
			return nil, err
		}
		commits = append(commits, c)
	}
	return commits, nil
}

func parseCommit(rec string) (Commit, []string, error) {
	f := strings.SplitN(rec, "\x00", commitFields)
	if len(f) != commitFields {
		return Commit{}, nil, fmt.Errorf("unexpected git log record %q", rec)
	}
	secs, err := strconv.ParseInt(f[3], 10, 64)
	if err != nil {
		return Commit{}, nil, fmt.Errorf("unexpected commit date %q", f[3])
	}
	c := Commit{Hash: f[0], Parents: strings.Fields(f[1]), Author: f[2], Date: time.Unix(secs, 0), Refs: f[4], Subject: f[5]}
	return c, f[6:], nil
}

// CommitDetail loads a commit and the files it changed. A merge is compared
// with its first parent: that shows what the merge brought into the branch.
func (r *Repo) CommitDetail(hash string) (CommitDetail, error) {
	out, err := r.run(nil, "--no-optional-locks", "show", "-s", "--no-show-signature", "--no-color", "--format="+commitFormat, hash, "--")
	if err != nil {
		return CommitDetail{}, err
	}
	c, rest, err := parseCommit(out)
	if err != nil {
		return CommitDetail{}, err
	}
	d := CommitDetail{Commit: c, Email: rest[0], Message: strings.TrimRight(rest[1], "\n")}
	var base string
	if len(c.Parents) > 0 {
		base = c.Parents[0]
	} else if base, err = r.run(nil, "hash-object", "-t", "tree", "/dev/null"); err != nil {
		return CommitDetail{}, err
	}
	base = strings.TrimSpace(base)
	out, err = r.run(nil, "--no-optional-locks", "diff-tree", "-r", "-z", "-M", "--name-status", "--no-commit-id", base, c.Hash, "--")
	if err != nil {
		return CommitDetail{}, err
	}
	d.Files, err = parseNameStatus(out, base, c.Hash)
	return d, err
}

func parseNameStatus(out, base, commit string) ([]Entry, error) {
	var files []Entry
	recs := strings.Split(out, "\x00")
	field := func(i int) (string, error) {
		if i >= len(recs) || recs[i] == "" {
			return "", fmt.Errorf("truncated git diff-tree output")
		}
		return recs[i], nil
	}
	for i := 0; i < len(recs); i++ {
		if recs[i] == "" {
			continue
		}
		e := Entry{Code: recs[i][0], Base: base, Commit: commit}
		var err error
		i++
		if e.Path, err = field(i); err != nil {
			return nil, err
		}
		if e.Code == 'R' || e.Code == 'C' {
			e.Orig = e.Path
			i++
			if e.Path, err = field(i); err != nil {
				return nil, err
			}
		}
		files = append(files, e)
	}
	return files, nil
}

// relTime is a short age: now, 5m, 3h, 2d, 4mo, 1y.
func relTime(t, now time.Time) string {
	d := now.Sub(t)
	day := 24 * time.Hour
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", d/time.Minute)
	case d < day:
		return fmt.Sprintf("%dh", d/time.Hour)
	case d < 30*day:
		return fmt.Sprintf("%dd", d/day)
	case d < 365*day:
		return fmt.Sprintf("%dmo", d/(30*day))
	}
	return fmt.Sprintf("%dy", d/(365*day))
}
