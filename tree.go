package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// collapseAt is how many files a directory holds, counting its
// subdirectories, before it starts out collapsed.
const collapseAt = 8

// treeRow is one row of a file tree: a file, or a directory with the files
// below it.
type treeRow struct {
	depth     int
	name      string // a file name, or directories with nothing else in them joined by /
	path      string // the file path, or the directory path without a trailing /
	dir       bool
	collapsed bool
	entries   []Entry // the file, or every file below the directory
}

// fileTree shows a list of files as a tree, like gitui. Directories that
// hold only one directory are joined into one row.
type fileTree struct {
	entries   []Entry
	rows      []treeRow // the visible rows
	collapsed map[string]bool
}

type treeNode struct {
	name, path string
	entry      *Entry
	kids       []*treeNode
	files      []Entry
}

func (t *fileTree) set(entries []Entry) {
	t.entries = entries
	t.rebuild()
}

// setCollapsed collapses or expands the directory in row i and reports
// whether anything changed. The rows above i keep their places.
func (t *fileTree) setCollapsed(i int, c bool) bool {
	if i >= len(t.rows) || !t.rows[i].dir || t.rows[i].collapsed == c {
		return false
	}
	t.collapsed[t.rows[i].path] = c
	t.rebuild()
	return true
}

func (t *fileTree) rebuild() {
	sorted := slices.Clone(t.entries)
	slices.SortStableFunc(sorted, func(a, b Entry) int { return strings.Compare(a.Path, b.Path) })
	root := &treeNode{}
	for _, e := range sorted {
		// A nested repository is listed as "dir/"; it stays one file.
		parts := strings.Split(strings.TrimSuffix(e.Path, "/"), "/")
		n := root
		n.files = append(n.files, e)
		for i, p := range parts[:len(parts)-1] {
			var next *treeNode
			for _, k := range n.kids {
				if k.entry == nil && k.name == p {
					next = k
				}
			}
			if next == nil {
				next = &treeNode{name: p, path: strings.Join(parts[:i+1], "/")}
				n.kids = append(n.kids, next)
			}
			n = next
			n.files = append(n.files, e)
		}
		name := parts[len(parts)-1]
		if strings.HasSuffix(e.Path, "/") {
			name += "/"
		}
		n.kids = append(n.kids, &treeNode{name: name, path: e.Path, entry: &e})
	}
	old := t.collapsed
	t.collapsed, t.rows = map[string]bool{}, nil
	t.add(root, 0, true, old)
}

// add appends the rows below n. Directories that are not visible still keep
// their state, so expanding a parent brings them back as they were.
func (t *fileTree) add(n *treeNode, depth int, visible bool, old map[string]bool) {
	for _, k := range n.kids {
		if k.entry != nil {
			if visible {
				t.rows = append(t.rows, treeRow{depth: depth, name: k.name, path: k.path, entries: []Entry{*k.entry}})
			}
			continue
		}
		name := k.name
		for len(k.kids) == 1 && k.kids[0].entry == nil {
			k = k.kids[0]
			name += "/" + k.name
		}
		c, ok := old[k.path]
		if !ok {
			c = len(k.files) >= collapseAt
		}
		t.collapsed[k.path] = c
		if visible {
			t.rows = append(t.rows, treeRow{depth: depth, name: name, path: k.path, dir: true, collapsed: c, entries: k.files})
		}
		t.add(k, depth+1, visible && !c, old)
	}
}

// find returns the row showing the same file or directory as r, or -1.
func (t *fileTree) find(r treeRow) int {
	return slices.IndexFunc(t.rows, func(x treeRow) bool { return x.dir == r.dir && x.path == r.path })
}

func (t *fileTree) row(i int) *treeRow {
	if i >= 0 && i < len(t.rows) {
		return &t.rows[i]
	}
	return nil
}

// file is the entry of a file row, nil for a directory.
func (r *treeRow) file() *Entry {
	if r == nil || r.dir {
		return nil
	}
	return &r.entries[0]
}

// dirNote fills the diff panel while a directory is selected.
func dirNote(r *treeRow) string {
	if r == nil || !r.dir {
		return ""
	}
	n := "files"
	if len(r.entries) == 1 {
		n = "file"
	}
	return fmt.Sprintf("%s/ — %d %s", cleanName(r.path), len(r.entries), n)
}

// treeRowView draws a row w cells wide: the status code of a file at the
// left edge, then the indented name.
func treeRowView(r treeRow, w int, selected bool) string {
	codeText, col := "   ", colText
	if e := r.file(); e != nil {
		codeText, col = " "+string(e.Code)+" ", codeColor(e.Code)
	}
	// Deep trees give up indentation before the names.
	indent := r.indent()
	indent = indent[:max(0, min(len(indent), w-3-12))]
	prefix := indent + r.arrow()
	name := cleanName(r.name)
	// Cut long names on the left: the end matters most.
	if over := ansi.StringWidth(prefix+name) - (w - 3); over > 0 {
		name = ansi.TruncateLeft(name, min(over+1, ansi.StringWidth(name)), "…")
	}
	code, text := lipgloss.NewStyle().Foreground(col).Bold(true), lipgloss.NewStyle().Foreground(colText)
	if selected {
		code, text = code.Background(colSel), text.Background(colSel)
	}
	return code.Render(codeText) + text.Render(fit(prefix+name, w-3))
}

func (r treeRow) indent() string { return strings.Repeat("  ", r.depth) }

func (r treeRow) arrow() string {
	switch {
	case !r.dir:
		return ""
	case r.collapsed:
		return "▸"
	}
	return "▾"
}

// width is how many cells the visible rows need to be shown whole.
func (t *fileTree) width() int {
	w := 0
	for _, r := range t.rows {
		w = max(w, 3+ansi.StringWidth(r.indent()+r.arrow()+cleanName(r.name)))
	}
	return w
}

func codeColor(c byte) lipgloss.Color {
	switch c {
	case 'A', '?':
		return colGreen
	case 'D', 'U':
		return colRed
	case 'R', 'C':
		return colAccent
	}
	return colYellow
}
