package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestChangelogRendersReleases(t *testing.T) {
	m := paletteModel().WithVersion("v1.2.0").WithChangelog("# Changelog\n\nIntro.\n\n" +
		"## Unreleased\n\n- Pending\n\n" +
		"## [1.3.0]\n\n- New thing\n\n" +
		"## [1.2.0](https://example.com/compare) - 2026-01-01\n\n" +
		"- Fix a bug that made the board very slow when many cards had long titles ([#12](https://example.com/pull/12))\n")
	m.detail.Width = 40
	got := ansi.Strip(m.renderChangelog())
	for _, want := range []string{"Unreleased\n• Pending", "1.3.0\n• New thing", "1.2.0  2026-01-01  (installed)", "(#12)"} {
		if !strings.Contains(got, want) {
			t.Errorf("changelog misses %q:\n%s", want, got)
		}
	}
	for _, bad := range []string{"Intro", "https://", "1.3.0  (installed)"} {
		if strings.Contains(got, bad) {
			t.Errorf("changelog shows %q:\n%s", bad, got)
		}
	}
	for _, line := range strings.Split(got, "\n") {
		if w := ansi.StringWidth(line); w > 38 {
			t.Errorf("line is %d wide, want at most 38: %q", w, line)
		}
	}
}

func TestChangelogWithoutContent(t *testing.T) {
	if got := ansi.Strip(paletteModel().renderChangelog()); !strings.Contains(got, "No changelog in this build") {
		t.Errorf("empty changelog shows:\n%s", got)
	}
}

func TestChangelogOpensAtTheTopAndCloses(t *testing.T) {
	m := paletteModel().WithChangelog("## [1.0.0]\n\n" + strings.Repeat("- Line\n", 100))
	m.detail.SetContent(strings.Repeat("x\n", 100))
	m.detail.SetYOffset(50)
	next, _ := m.openChangelog()
	m = next.(Model)
	if m.mode != modeChangelog || m.detail.YOffset != 0 {
		t.Fatalf("mode = %v at offset %d, want the changelog at the top", m.mode, m.detail.YOffset)
	}
	next, _ = m.updateDetail(tea.KeyMsg{Type: tea.KeyEsc})
	if got := next.(Model).mode; got != modeBoard {
		t.Errorf("esc left mode %v, want the board", got)
	}
}
