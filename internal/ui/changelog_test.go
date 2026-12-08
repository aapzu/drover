package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestChangelogRendersReleases(t *testing.T) {
	m := paletteModel().WithVersion("v1.2.0").WithChangelog("# Changelog\n\nIntro.\n\n" +
		"## [1.3.0]\n\n- New thing\n\n" +
		"## [1.2.0](https://example.com/compare) - 2026-01-01\n\n" +
		"- Fix a bug that made the board very slow when many cards had long titles ([#12](https://example.com/pull/12))\n")
	m.detail.Width = 40
	got := ansi.Strip(m.renderChangelog())
	for _, want := range []string{"1.3.0\n• New thing", "1.2.0  2026-01-01  (installed)", "(#12)"} {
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

func TestChangelogCloses(t *testing.T) {
	next, _ := paletteModel().openChangelog()
	m := next.(Model)
	if m.mode != modeChangelog {
		t.Fatalf("mode = %v, want the changelog", m.mode)
	}
	next, _ = m.updateDetail(tea.KeyMsg{Type: tea.KeyEsc})
	if got := next.(Model).mode; got != modeBoard {
		t.Errorf("esc left mode %v, want the board", got)
	}
}

func TestEveryKeylessPaletteCommandHasAnAction(t *testing.T) {
	for _, c := range paletteCommands {
		if c.key == "" && paletteActions[c.name] == nil {
			t.Errorf("%q has neither a key nor an action", c.name)
		}
	}
}
