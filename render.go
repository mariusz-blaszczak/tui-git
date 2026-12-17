package main

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"regexp"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

var deltaArgs = []string{
	"--no-gitconfig", "--paging=never", "--light", "--true-color=always",
	"--syntax-theme=GitHub", "--tabs=4", "--width=80",
	"--line-fill-method=ansi", "--file-style=omit",
	"--hunk-header-style=#1e66f5 #e6e9ef", "--hunk-header-decoration-style=omit",
	"--minus-style=syntax #ffebe9", "--minus-emph-style=syntax #ffb3ad",
	"--plus-style=syntax #e2f7e6", "--plus-emph-style=syntax #9be0aa",
	"--minus-empty-line-marker-style=normal #ffebe9",
	"--plus-empty-line-marker-style=normal #e2f7e6",
}

// renderDiff turns a raw patch into coloured lines. Patches without text
// changes become a short explanation.
func renderDiff(ctx context.Context, e Entry, raw []byte) ([]string, error) {
	if note := diffNote(e, raw); note != "" {
		return []string{note}, nil
	}
	cmd := exec.CommandContext(ctx, "delta", deltaArgs...)
	cmd.Stdin = bytes.NewReader(labelHunks(sanitize(raw)))
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			err = errors.New("delta: " + msg)
		}
		return nil, err
	}
	return strings.Split(strings.Trim(stdout.String(), "\n"), "\n"), nil
}

// diffNote describes patches that have no hunks: binary files, mode changes,
// pure renames, empty files.
func diffNote(e Entry, raw []byte) string {
	if e.NestedRepo() {
		return "Separate git repository"
	}
	var oldMode, newMode string
	for _, line := range strings.Split(string(raw), "\n") {
		switch {
		case strings.HasPrefix(line, "@@"):
			return ""
		case strings.HasPrefix(line, "Binary files "), line == "GIT binary patch":
			return "Binary file"
		case strings.HasPrefix(line, "old mode "):
			oldMode = line[9:]
		case strings.HasPrefix(line, "new mode "):
			newMode = line[9:]
		}
	}
	switch {
	case oldMode != "":
		return "File mode changed: " + oldMode + " → " + newMode
	case e.Orig != "":
		return "Renamed without changes"
	case e.Untracked() || e.Code == 'A' || e.Code == 'D':
		return "Empty file"
	}
	return "No changes to show"
}

var bareHunkRe = regexp.MustCompile(`(?m)^@@+ -.* @@+$`)

// labelHunks marks the gap before hunks for which git names no enclosing
// function. Without it the gap would look like an empty line of the file.
func labelHunks(raw []byte) []byte {
	return bareHunkRe.ReplaceAllFunc(raw, func(h []byte) []byte {
		for _, start := range []string{" -0,0 ", " -1,", " -1 ", " +0,0 "} { // nothing is skipped
			if bytes.Contains(h, []byte(start)) {
				return h
			}
		}
		return append(bytes.Clone(h), " ⋯"...)
	})
}

// sanitize removes control characters that could corrupt the screen.
func sanitize(b []byte) []byte {
	b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
	return bytes.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && (r < 0x20 || (r >= 0x7f && r < 0xa0)) {
			return '·'
		}
		return r
	}, b)
}

func cleanName(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || (r >= 0x7f && r < 0xa0) {
			return '·'
		}
		return r
	}, s)
}

var (
	fillRe  = regexp.MustCompile(`(\x1b\[48;[0-9;]*m)\x1b\[0?K`)
	eraseRe = regexp.MustCompile(`\x1b\[[0-9]*K`)
)

// layoutLines wraps delta output to width. Each row carries its own colours and
// is exactly width cells wide.
func layoutLines(lines []string, width int) []string {
	if width < 1 {
		return nil
	}
	rows := make([]string, 0, len(lines))
	for _, line := range lines {
		fill := ""
		if m := fillRe.FindStringSubmatch(line); m != nil {
			fill = m[1]
		}
		line = eraseRe.ReplaceAllString(line, "")
		total := ansi.StringWidth(line)
		for start, first := 0, true; first || start < total; first = false {
			part := ansi.Cut(line, start, start+width)
			pw := ansi.StringWidth(part)
			if pw == 0 && start < total {
				break // a wide character that cannot fit
			}
			pad := max(0, width-pw)
			rows = append(rows, part+"\x1b[0m"+fill+strings.Repeat(" ", pad)+"\x1b[0m")
			start += pw
		}
	}
	return rows
}
