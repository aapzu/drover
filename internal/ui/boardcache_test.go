package ui

import (
	"reflect"
	"slices"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/aapzu/drover/internal/store"
)

// cachedStackBoard is fakeStack with an archived and a hidden card, on a board
// whose last column is Done, read through a cache.
func cachedStackBoard() Model {
	archived := &store.Task{ID: "archived", ColumnID: "c2", Archived: true}
	hidden := &store.Task{ID: "hidden", ColumnID: "c0", Hidden: true}
	m := stackBoard(append(fakeStack(), archived, hidden))
	m.snap.Board.Columns[2].Role = "done"
	m.cards = &boardCache{}
	return m
}

// checkCache fails unless m's cache gives what a Model without one computes.
func checkCache(t *testing.T, m Model, when string) {
	t.Helper()
	fresh := m
	fresh.cards = nil
	if got, want := m.stackLinks(), fresh.stackLinks(); !reflect.DeepEqual(got, want) {
		t.Errorf("%s: cached links %v, fresh %v", when, got, want)
	}
	for _, col := range m.snap.Board.Columns {
		if got, want := m.tasksIn(col.ID), fresh.tasksIn(col.ID); !slices.Equal(got, want) {
			t.Errorf("%s: cached %s %q, fresh %q", when, col.ID, ids(got), ids(want))
		}
	}
}

func TestBoardCacheFollowsTheBoard(t *testing.T) {
	m := cachedStackBoard()
	m.snap.Board.Columns[1].Role = "done"
	checkCache(t, m, "first fill")
	if _, ok := m.stackLinks()["p415"]; ok {
		t.Fatal("p415 is stacked on a PR in a Done column")
	}

	m.snap.Board.Columns[1].Role = ""
	tasks := append(slices.Clone(m.snap.Tasks), prTask("p416", 416, "c0", "sso-tests", "sso-callbacks", ""))
	m.snap.Tasks = tasks
	checkCache(t, m, "new snapshot")
	if l := m.stackLinks()["p416"]; l.parent == nil || l.parent.ID != "p415" {
		t.Errorf("new snapshot: p416 link %+v", l)
	}

	moved := *m.snap.Tasks[0]
	moved.ColumnID = "c1"
	m.snap.Tasks = slices.Clone(m.snap.Tasks)
	m.snap.Tasks[0] = &moved
	if got := ids(m.tasksIn("c1")); got != "p415 p414" {
		t.Errorf("same-size snapshot: c1 holds %q", got)
	}
	checkCache(t, m, "same-size snapshot")

	m.busy["p414"] = op{label: "moving", column: "c2", at: time.Now()}
	checkCache(t, m, "move started")
	if _, ok := m.stackLinks()["p414"]; ok {
		t.Error("move started: a PR moving to a Done column is in a stack")
	}
	if got := ids(m.tasksIn("c2")); got != "p414 p413 p412" {
		t.Errorf("move started: c2 holds %q", got)
	}

	m.busy["p414"] = op{label: "moving", column: "c0", at: time.Now()}
	checkCache(t, m, "move retargeted")
	m.busy["p413"] = op{label: "committing"}
	checkCache(t, m, "another card busy")
	delete(m.busy, "p414")
	checkCache(t, m, "move finished")
	if _, ok := m.stackLinks()["p414"]; !ok {
		t.Error("move finished: p414 left its stack")
	}

	m.prefs.ShowArchived = true
	checkCache(t, m, "archived shown")
	if !slices.ContainsFunc(m.tasksIn("c2"), func(t *store.Task) bool { return t.ID == "archived" }) {
		t.Error("archived shown: the archived card is missing")
	}
	m.prefs.ShowHidden = true
	checkCache(t, m, "hidden shown")
	if !slices.ContainsFunc(m.tasksIn("c0"), func(t *store.Task) bool { return t.ID == "hidden" }) {
		t.Error("hidden shown: the hidden card is missing")
	}
}

func TestBoardCacheReusesAnUnchangedBoard(t *testing.T) {
	m := cachedStackBoard()
	links, cards := m.stackLinks(), m.tasksIn("c0")
	m.busy["p413"] = op{label: "committing"}
	if again := m.stackLinks(); reflect.ValueOf(again).Pointer() != reflect.ValueOf(links).Pointer() {
		t.Error("links were computed again")
	}
	if again := m.tasksIn("c0"); &again[0] != &cards[0] {
		t.Error("cards were gathered again")
	}
}

func TestBoardCacheCardsSurviveAnAppend(t *testing.T) {
	m := cachedStackBoard()
	m.prefs.ShowArchived = true
	cards := m.tasksIn("c2")
	want := ids(cards)
	a := append(cards, &store.Task{ID: "x"})
	b := append(cards, &store.Task{ID: "y"})
	if a[len(a)-1].ID != "x" || b[len(b)-1].ID != "y" {
		t.Error("two appends share an array")
	}
	if got := ids(m.tasksIn("c2")); got != want {
		t.Errorf("after an append: %q, want %q", got, want)
	}
}

func TestBoardCacheEndsWithTheUpdate(t *testing.T) {
	m := realModel(t, "a")
	m, _ = update(m, tea.KeyMsg{Type: tea.KeyDown})
	if m.cards != nil {
		t.Error("the cache outlived its Update")
	}
}
