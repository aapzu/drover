package ui

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/aapzu/drover/internal/store"
)

func stubOpenURL(t *testing.T, err error) *[]string {
	t.Helper()
	var opened []string
	prev := openURL
	openURL = func(url string) error {
		opened = append(opened, url)
		return err
	}
	t.Cleanup(func() { openURL = prev })
	return &opened
}

func givePR(t *store.Task, number int) {
	t.PR = &store.PR{Number: number, URL: fmt.Sprintf("https://github.com/acme/app/pull/%d", number)}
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
	opened := stubOpenURL(t, nil)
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
	opened := stubOpenURL(t, nil)
	m := realModel(t, "a", "b", "c", "d")
	cards := m.tasksIn(m.columns()[0].ID)
	givePR(cards[0], 1)
	givePR(cards[1], 2)
	cards[2].PR = cards[1].PR
	for _, c := range cards {
		m.setMarked(c.ID, true)
	}
	m = pressOpenPR(t, m)
	if want := []string{cards[0].PR.URL, cards[1].PR.URL}; !slices.Equal(*opened, want) {
		t.Errorf("opened %v, want %v", *opened, want)
	}
	if want := "Opened 2 PRs; 1 card has no PR"; m.flash != want {
		t.Errorf("flash = %q, want %q", m.flash, want)
	}
}

func TestOpenPRWithoutAPROpensNothing(t *testing.T) {
	opened := stubOpenURL(t, nil)
	m := realModel(t, "a", "b")
	m = pressOpenPR(t, m)
	if len(*opened) != 0 || m.flash != "The card has no PR" {
		t.Errorf("opened %v, flash %q", *opened, m.flash)
	}

	m.setMarked(m.tasksIn(m.columns()[0].ID)[0].ID, true)
	m.setMarked(m.tasksIn(m.columns()[0].ID)[1].ID, true)
	m = pressOpenPR(t, m)
	if len(*opened) != 0 || m.flash != "None of the 2 cards has a PR" {
		t.Errorf("opened %v, flash %q", *opened, m.flash)
	}
}

func TestOpenPRReportsAFailure(t *testing.T) {
	opened := stubOpenURL(t, errors.New("no browser"))
	m := realModel(t, "a", "b")
	cards := m.tasksIn(m.columns()[0].ID)
	givePR(cards[0], 1)
	givePR(cards[1], 2)
	m.setMarked(cards[0].ID, true)
	m.setMarked(cards[1].ID, true)
	m = pressOpenPR(t, m)
	if len(*opened) != 1 || m.flash != "Couldn't open PR #1: no browser" {
		t.Errorf("opened %v, flash %q", *opened, m.flash)
	}
}
