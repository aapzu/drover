package ui

import (
	"fmt"
	"os/exec"
	"runtime"
	"slices"
	"strings"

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
	err     error
}

// openPRs opens the PR of each card in the browser, once per PR.
func openPRs(cards []*store.Task) tea.Cmd {
	if len(cards) == 0 {
		return nil
	}
	var prs []*store.PR
	msg := prsOpenedMsg{}
	for _, t := range cards {
		switch {
		case t.PR == nil || t.PR.URL == "":
			msg.noPR++
		case !slices.ContainsFunc(prs, func(p *store.PR) bool { return p.URL == t.PR.URL }):
			prs = append(prs, t.PR)
		}
	}
	return func() tea.Msg {
		for _, pr := range prs {
			if err := openURL(pr.URL); err != nil {
				msg.err = fmt.Errorf("couldn't open PR #%d: %w", pr.Number, err)
				break
			}
			msg.numbers = append(msg.numbers, pr.Number)
		}
		return msg
	}
}

func (msg prsOpenedMsg) flash() string {
	if len(msg.numbers) == 0 && msg.err == nil {
		if msg.noPR == 1 {
			return "The card has no PR"
		}
		return fmt.Sprintf("None of the %s has a PR", countCards(msg.noPR))
	}
	var parts []string
	switch n := len(msg.numbers); {
	case n == 1:
		parts = append(parts, fmt.Sprintf("opened PR #%d", msg.numbers[0]))
	case n > 1:
		parts = append(parts, fmt.Sprintf("opened %d PRs", n))
	}
	if msg.err != nil {
		parts = append(parts, msg.err.Error())
	}
	switch {
	case msg.noPR == 1:
		parts = append(parts, "1 card has no PR")
	case msg.noPR > 1:
		parts = append(parts, fmt.Sprintf("%d cards have no PR", msg.noPR))
	}
	s := strings.Join(parts, "; ")
	return strings.ToUpper(s[:1]) + s[1:]
}
