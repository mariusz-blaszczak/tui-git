// tui-git is a small terminal UI for reviewing and staging uncommitted changes.
package main

import (
	"fmt"
	"os"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "tui-git:", err)
		os.Exit(1)
	}
}

func run() error {
	if err := checkTools(); err != nil {
		return err
	}
	repo, err := OpenRepo(".")
	if err != nil {
		return err
	}
	lipgloss.SetColorProfile(termenv.TrueColor)
	_, err = tea.NewProgram(newModel(repo), tea.WithAltScreen()).Run()
	return err
}
