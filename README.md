# tui-git

A small personal terminal UI for reviewing uncommitted changes and staging files.
Go + Bubble Tea, diffs rendered by [delta](https://github.com/dandavison/delta). macOS, light theme only.

| Key | Action |
|---|---|
| `j` `k` `g` `G` `Ctrl+d` `Ctrl+u` | move in the lists, or scroll the diff |
| `l` / `h` | focus the diff (full width) / go back to the lists |
| `w` or `Tab` | switch between unstaged and staged |
| `Enter` | stage / unstage the file |
| `a` | stage all, or unstage all when in the staged list |
| `c` | commit in your git editor |
| `D` | discard unstaged changes, with confirmation (new files go to the Trash) |
| `y` | copy the file path, relative to the repository root |
| `f` | load the whole diff when it was truncated |
| `q` | quit |

Build and install, then test:

```sh
/opt/homebrew/bin/go build -o ~/.local/bin/tui-git .
/opt/homebrew/bin/go test ./...
```

Runtime requirements: `git`, `delta`, `/usr/bin/trash`.
