package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/aapzu/drover/internal/agent"
	"github.com/aapzu/drover/internal/store"
)

func TestUsageViewListsCostsAndTotal(t *testing.T) {
	m := realModel(t, "cheap", "pricey", "idle")
	withUsage := func(u agent.Usage) map[string]*store.Session {
		return map[string]*store.Session{store.MainSession: {Usage: u}}
	}
	m.snap.Tasks[0].Sessions = withUsage(agent.Usage{Model: "claude-opus-5-5", Context: 420_000, Cost: 1.2})
	m.snap.Tasks[1].Sessions = withUsage(agent.Usage{Model: "claude-opus-5-5", Context: 100_000, Cost: 3.5})

	m.snap.Tasks[2].GroupID = m.snap.Tasks[0].ID

	got := ansi.Strip(m.renderUsage())
	for _, want := range []string{"Total", "$4.70", "#1", "$1.20", "#2", "$3.50", "42%"} {
		if !strings.Contains(got, want) {
			t.Errorf("usage view misses %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "idle") {
		t.Errorf("usage view lists a split-off card under its owner's session:\n%s", got)
	}
	if strings.Index(got, "pricey") > strings.Index(got, "cheap") {
		t.Errorf("rows are not sorted by cost:\n%s", got)
	}
}

func TestUsageViewListsACardWithoutACost(t *testing.T) {
	m := realModel(t, "codex")
	m.snap.Tasks[0].Sessions = map[string]*store.Session{
		store.MainSession: {Usage: agent.Usage{Model: "gpt-5.6-sol", Context: 129_200, Window: 258_400}},
	}
	for _, line := range strings.Split(ansi.Strip(m.renderUsage()), "\n") {
		if !strings.Contains(line, "#1") {
			continue
		}
		if !strings.Contains(line, "gpt-5.6-sol") || !strings.Contains(line, "50%") || strings.Contains(line, "$") {
			t.Errorf("row = %q, want the model and context without a cost", line)
		}
		return
	}
	t.Error("usage view misses a card that has a context but no cost")
}

func TestCardShowsCostWhenToggled(t *testing.T) {
	m := realModel(t, "a", "b")
	m.snap.Tasks[0].Sessions = map[string]*store.Session{
		store.MainSession: {
			Usage:     agent.Usage{Model: "claude-opus-5-5", Context: 420_000, Cost: 1.2},
			Summary:   "owner summary",
			LastReply: "owner reply",
		},
	}
	m.snap.Tasks[1].GroupID = m.snap.Tasks[0].ID
	card := func(i, width int) string { return ansi.Strip(m.renderCard(m.snap.Tasks[i], width, false, false, 0)) }
	if got := card(0, 60); strings.Contains(got, "$1.20") || !strings.Contains(got, "42%") {
		t.Errorf("card by default:\n%s", got)
	}
	narrow := 10
	for ; narrow < 60 && !strings.Contains(card(0, narrow), "42%"); narrow++ {
	}

	m.prefs.ShowCost = true
	for i := range 2 {
		if got := card(i, 60); !strings.Contains(got, "$1.20 42%") || !strings.Contains(got, "owner summary") {
			t.Errorf("card %d with cost shown:\n%s", i, got)
		}
	}
	got := card(0, narrow)
	if strings.Contains(got, "$") || !strings.Contains(got, "42%") {
		t.Errorf("narrow card with cost shown keeps only the context:\n%s", got)
	}
	for _, line := range strings.Split(got, "\n") {
		if ansi.StringWidth(line) > narrow {
			t.Errorf("line %q is wider than the card's %d", line, narrow)
		}
	}

	m.prefs.Density = densityTall
	if got := card(1, 60); !strings.Contains(got, "owner reply") {
		t.Errorf("split-off card misses its owner's last reply:\n%s", got)
	}
}

func TestUsageViewWithoutUsage(t *testing.T) {
	m := realModel(t, "a")
	if got := ansi.Strip(m.renderUsage()); !strings.Contains(got, "No usage recorded yet") {
		t.Errorf("empty usage view = %q", got)
	}
}
