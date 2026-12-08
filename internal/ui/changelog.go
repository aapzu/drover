package ui

import (
	"regexp"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var (
	releaseHeading = regexp.MustCompile(`^## \[([^\]]+)\](?:\([^)]*\))?(?: - (\S+))?`)
	markdownLink   = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
)

func (m Model) openChangelog() (tea.Model, tea.Cmd) {
	m.mode = modeChangelog
	m.detail.SetContent(m.renderChangelog())
	m.detail.GotoTop()
	return m, nil
}

// renderChangelog is CHANGELOG.md as release headings and wrapped bullets,
// marking the installed release.
func (m Model) renderChangelog() string {
	width := max(20, m.detail.Width-2)
	lines := []string{bold.Render("Changelog")}
	for line := range strings.SplitSeq(m.changelog, "\n") {
		line = strings.TrimRight(line, " \r")
		switch {
		case strings.HasPrefix(line, "## "):
			heading := strings.TrimPrefix(line, "## ")
			installed := false
			if h := releaseHeading.FindStringSubmatch(line); h != nil {
				heading = h[1]
				if h[2] != "" {
					heading += "  " + dim.Render(h[2])
				}
				installed = h[1] == strings.TrimPrefix(m.version, "v")
			}
			heading = bold.Render(heading)
			if installed {
				heading += "  " + lipgloss.NewStyle().Foreground(accent).Render("(installed)")
			}
			lines = append(lines, "", heading)
		case strings.HasPrefix(line, "- "):
			text := markdownLink.ReplaceAllString(strings.TrimPrefix(line, "- "), "$1")
			wrapped := strings.Split(ansi.Wordwrap(text, width-2, ""), "\n")
			lines = append(lines, "• "+wrapped[0])
			for _, w := range wrapped[1:] {
				lines = append(lines, "  "+w)
			}
		}
	}
	if len(lines) == 1 {
		lines = append(lines, "", dim.Render("No changelog in this build"))
	}
	return strings.Join(lines, "\n")
}
