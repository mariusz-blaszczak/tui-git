# tui-git

A small personal terminal UI for reviewing uncommitted changes, staging files and browsing the log.
Go + Bubble Tea, diffs rendered by [delta](https://github.com/dandavison/delta). macOS, light theme only.

| Key | Action |
|---|---|
| `1` / `2` | Status tab / Log tab |
| `.` | show all keys in the footer, or only those that fit |
| `j` `k` `g` `G` `Ctrl+d` `Ctrl+u` | move in the lists, or scroll the diff |
| `l` / `h` | focus the diff (full width) / go back to the lists |
| `w` or `Tab` | switch between unstaged and staged |
| `Enter` | stage / unstage the file |
| `a` | stage all, or unstage all when in the staged list |
| `c` | commit in your git editor |
| `D` | discard unstaged changes, with confirmation (new files go to the Trash) |
| `i` | ignore an untracked file: append its path to the root `.gitignore` |
| `y` | copy the file path, relative to the repository root |
| `f` | load the whole diff when it was truncated |
| `q` | quit |

In the Log tab (current branch, read only):

| Key | Action |
|---|---|
| `Enter` or `l` | open the commit: its message, its files and their diffs (a merge is compared with its first parent) |
| `l` / `h` or `Esc` | go one level deeper / back: commits → files → full-width diff |
| `y` | copy the commit hash, or the file path in an opened commit |
| `b` | hide or show branches and tags in the list of commits |
| `f` | load the whole diff when it was truncated |

Build and install, then test:

```sh
/opt/homebrew/bin/go build -o ~/.local/bin/tui-git .
/opt/homebrew/bin/go test ./...
```

Runtime requirements: `git`, `delta`, `/usr/bin/trash`.
