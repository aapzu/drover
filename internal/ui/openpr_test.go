package ui

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/aapzu/drover/internal/store"
)

// stubOpenURL records the URLs opened, failing from call failAt on (never when 0).
func stubOpenURL(t *testing.T, failAt int) *[]string {
	t.Helper()
	var opened []string
	prev := openURL
	openURL = func(url string) error {
		opened = append(opened, url)
		if failAt > 0 && len(opened) >= failAt {
			return errors.New("no browser")
		}
		return nil
	}
	t.Cleanup(func() { openURL = prev })
	return &opened
}

func givePR(t *store.Task, number int) {
	t.PR = &store.PR{Number: number, URL: fmt.Sprintf("https://github.com/acme/app/pull/%d", number)}
}

func markAll(m *Model, cards []*store.Task) {
	for _, c := range cards {
		m.setMarked(c.ID, true)
	}
}

func pressOpenPR(t *testing.T, m Model) Model {
	t.Helper()
	next, cmd := m.updateBoard(key(openPRKey))
	m = next.(Model)
	if cmd != nil {
		m, _ = update(m, cmd())
	}
	return m
}

func TestOpenPROpensTheCursorCardsPR(t *testing.T) {
	opened := stubOpenURL(t, 0)
	m := realModel(t, "a", "b")
	givePR(m.current(), 1)
	m = pressOpenPR(t, m)
	if want := []string{m.current().PR.URL}; !slices.Equal(*opened, want) {
		t.Errorf("opened %v, want %v", *opened, want)
	}
	if m.flash != "Opened PR #1" {
		t.Errorf("flash = %q", m.flash)
	}
}

func TestOpenPROpensEveryMarkedCardsPROnce(t *testing.T) {
	opened := stubOpenURL(t, 0)
	m := realModel(t, "a", "b", "c", "d")
	cards := m.tasksIn(m.columns()[0].ID)
	givePR(cards[0], 1)
	givePR(cards[1], 2)
	cards[2].PR = cards[1].PR
	markAll(&m, cards)
	m = pressOpenPR(t, m)
	if want := []string{cards[0].PR.URL, cards[1].PR.URL}; !slices.Equal(*opened, want) {
		t.Errorf("opened %v, want %v", *opened, want)
	}
	if want := "Opened 2 PRs; 1 card has no PR"; m.flash != want {
		t.Errorf("flash = %q, want %q", m.flash, want)
	}
}

func TestOpenPRWithoutAPROpensNothing(t *testing.T) {
	opened := stubOpenURL(t, 0)
	m := realModel(t, "a", "b")
	m = pressOpenPR(t, m)
	if len(*opened) != 0 || m.flash != "The card has no PR" {
		t.Errorf("opened %v, flash %q", *opened, m.flash)
	}

	markAll(&m, m.tasksIn(m.columns()[0].ID))
	m = pressOpenPR(t, m)
	if len(*opened) != 0 || m.flash != "None of the 2 cards has a PR" {
		t.Errorf("opened %v, flash %q", *opened, m.flash)
	}
}

func TestOpenPRReportsAFailure(t *testing.T) {
	for _, tt := range []struct {
		failAt int
		want   string
	}{
		{1, "Couldn't open PR #1: no browser; 1 card has no PR"},
		{2, "Opened PR #1; couldn't open PR #2: no browser; 1 card has no PR"},
	} {
		opened := stubOpenURL(t, tt.failAt)
		m := realModel(t, "a", "b", "c")
		cards := m.tasksIn(m.columns()[0].ID)
		givePR(cards[0], 1)
		givePR(cards[1], 2)
		markAll(&m, cards)
		m = pressOpenPR(t, m)
		if len(*opened) != tt.failAt || m.flash != tt.want {
			t.Errorf("fail at %d: opened %v, flash %q, want %q", tt.failAt, *opened, m.flash, tt.want)
		}
	}
}

func TestAKeyJustBeforeAPromptOpensDoesNotAnswerIt(t *testing.T) {
	confirmGrace = time.Hour
	t.Cleanup(func() { confirmGrace = 0 })
	m := realModel(t, "a")
	merged := false
	m, _ = update(m, actionDoneMsg{id: m.current().ID, confirmText: "Merge PR #1? (y/N)", confirmExact: true,
		confirm: func() tea.Cmd { merged = true; return nil }})
	m, _ = update(m, key(openPRKey))
	if merged || m.mode != modeConfirm {
		t.Fatalf("y right after the merge prompt opened: merged %v, mode %v", merged, m.mode)
	}

	m.confirmShown = time.Now().Add(-2 * time.Hour)
	update(m, key("y"))
	if !merged {
		t.Error("y after the grace period did not merge")
	}
}
