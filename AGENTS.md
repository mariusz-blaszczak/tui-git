# Agent notes

## Go is an alias

In the user's zsh, `go` is an alias for `git open`, so `go test` fails with
"unknown switch". Run Go by its full path: `/opt/homebrew/bin/go`.

## Rebuild after every change

The user runs the installed binary, not the source. After changing code and
seeing the tests pass, rebuild it, then mention in your reply that it was
rebuilt:

```sh
/opt/homebrew/bin/go build -o ~/.local/bin/tui-git .
```
