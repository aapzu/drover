package ui

import (
	"fmt"
	"os/exec"
	"runtime"
	"slices"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/aapzu/drover/internal/store"
)

const openPRKey = "y"

var openURL = func(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "linux":
		cmd = exec.Command("xdg-open", url)
	default:
		return fmt.Errorf("can't open a browser on %s", runtime.GOOS)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

type prsOpenedMsg struct {
	numbers []int
	noPR    int
	failed  int
	err     error
}

// openPRs opens the PR of each card in the browser, once per PR.
func (m *Model) openPRs(cards []*store.Task) tea.Cmd {
	var urls []string
	msg := prsOpenedMsg{}
	for _, t := range cards {
		switch {
		case t.PR == nil || t.PR.URL == "":
			msg.noPR++
		case !slices.Contains(urls, t.PR.URL):
			urls = append(urls, t.PR.URL)
			msg.numbers = append(msg.numbers, t.PR.Number)
		}
	}
	if len(urls) == 0 {
		if len(cards) > 0 {
			m.setFlash(msg.flash())
		}
		return nil
	}
	return func() tea.Msg {
		for i, url := range urls {
			if err := openURL(url); err != nil {
				msg.failed, msg.err = msg.numbers[i], err
				break
			}
		}
		return msg
	}
}

func (msg prsOpenedMsg) flash() string {
	var s string
	switch n := len(msg.numbers); {
	case msg.err != nil:
		return fmt.Sprintf("Couldn't open PR #%d: %s", msg.failed, msg.err)
	case n == 0 && msg.noPR == 1:
		return "The card has no PR"
	case n == 0:
		return fmt.Sprintf("None of the %s has a PR", countCards(msg.noPR))
	case n == 1:
		s = fmt.Sprintf("Opened PR #%d", msg.numbers[0])
	default:
		s = fmt.Sprintf("Opened %d PRs", n)
	}
	switch msg.noPR {
	case 0:
		return s
	case 1:
		return s + "; 1 card has no PR"
	}
	return fmt.Sprintf("%s; %d cards have no PR", s, msg.noPR)
}
