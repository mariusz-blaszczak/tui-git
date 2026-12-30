# tui-git

A small personal terminal UI for reviewing uncommitted changes, staging files and browsing the log.
Go + Bubble Tea, diffs rendered by [delta](https://github.com/dandavison/delta). macOS, light theme only.

Files are shown as a tree, like in gitui: directories that hold only one directory share a row,
and a directory with 8 or more files starts out collapsed. A selected directory stands for all
the files in it.

| Key | Action |
|---|---|
| `1` / `2` | Status tab / Log tab |
| `.` | show all keys in the footer, or only those that fit |
| `j` `k` `g` `G` `Ctrl+d` `Ctrl+u` | move in the lists, or scroll the diff |
| `l` / `h` | focus the diff (full width) / go back to the lists |
| `l` / `h` on a directory | expand / collapse it |
| `w` or `Tab` | switch between unstaged and staged |
| `Enter` | stage / unstage the file or directory |
| `a` | stage all, or unstage all when in the staged list |
| `c` | commit in your git editor |
| `A` | amend the last commit in your git editor, with what is staged; asks first if it is already pushed |
| `D` | discard unstaged changes, with confirmation (new files go to the Trash) |
| `i` | ignore an untracked file or directory: append its path to the root `.gitignore` |
| `y` | copy the file or directory path, relative to the repository root |
| `f` | load the whole diff when it was truncated |
| `q` | quit |

In the Log tab (current branch, read only):

| Key | Action |
|---|---|
| `Enter` or `l` | open the commit: its message, its files and their diffs (a merge is compared with its first parent) |
| `l` / `h` or `Esc` | go one level deeper / back: commits → files → full-width diff |
| `l` / `h` on a directory | expand / collapse it; `h` on a collapsed one goes back |
| `y` | copy the commit hash, or the file path in an opened commit |
| `b` | hide or show branches and tags in the list of commits |
| `f` | load the whole diff when it was truncated |

Build and install, then test:

```sh
/opt/homebrew/bin/go build -o ~/.local/bin/tui-git .
/opt/homebrew/bin/go test ./...
```

Runtime requirements: `git`, `delta`, `/usr/bin/trash`.
