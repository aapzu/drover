package ui

import (
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/aapzu/drover/internal/config"
)

// run applies cmd's message to m, as the program would.
func run(m Model, cmd tea.Cmd) Model {
	if cmd == nil {
		return m
	}
	if msg := cmd(); msg != nil {
		m, _ = update(m, msg)
	}
	return m
}

func TestLabelPickerAddsAndRemovesALabel(t *testing.T) {
	m := realModel(t, "Fix login")
	m, _ = update(m, key(labelKey))
	if m.mode != modeLabels {
		t.Fatalf("mode %v, want the label picker", m.mode)
	}
	if view := ansi.Strip(m.renderLabelPicker()); !strings.Contains(view, "Labels of #1") || !strings.Contains(view, "No labels yet") {
		t.Errorf("empty picker:\n%s", view)
	}
	m, _ = update(m, key("bug"))
	if view := ansi.Strip(m.renderLabelPicker()); !strings.Contains(view, "[+]  bug  new") {
		t.Errorf("picker offers no new label:\n%s", view)
	}
	m, cmd := update(m, tea.KeyMsg{Type: tea.KeyEnter})
	m = run(m, cmd)
	if got := m.current().Labels; !slices.Equal(got, []string{"bug"}) {
		t.Fatalf("labels %q, want bug", got)
	}
	if m.mode != modeLabels || m.labelInput.Value() != "" {
		t.Errorf("mode %v input %q, want the picker open and cleared", m.mode, m.labelInput.Value())
	}
	if view := ansi.Strip(m.renderLabelPicker()); !strings.Contains(view, "▸ [x]  bug") {
		t.Errorf("picker doesn't show the label as set:\n%s", view)
	}
	m, cmd = update(m, tea.KeyMsg{Type: tea.KeyEnter})
	m = run(m, cmd)
	if got := m.current().Labels; len(got) != 0 {
		t.Errorf("labels %q, want none", got)
	}
	m, _ = update(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.mode != modeBoard {
		t.Errorf("esc left mode %v", m.mode)
	}
}

func TestLabelPickerOffersANewLabelAfterTheMatches(t *testing.T) {
	m := realModel(t, "a")
	if _, err := m.eng.SetLabels(m.current().ID, []string{"frontend"}, nil); err != nil {
		t.Fatal(err)
	}
	m, _ = update(m, snapMsg(m.eng.Snapshot()))
	m, _ = update(m, key(labelKey))
	m, _ = update(m, key("f"))
	if rows := m.labelRows(); !slices.Equal(rows, []string{"frontend", "f"}) || m.labelCursor(rows) != 0 {
		t.Errorf("rows %q selected %d, want frontend selected and f last", rows, m.labelCursor(rows))
	}
	m, _ = update(m, key("rontend"))
	if rows := m.labelRows(); !slices.Equal(rows, []string{"frontend"}) {
		t.Errorf("an exact name offered a new label: %q", rows)
	}
}

func TestLabelPickerEnterWithNoLabelDoesNothing(t *testing.T) {
	m := realModel(t, "a")
	m, _ = update(m, key(labelKey))
	for _, typed := range []string{"", "   ", ", ,"} {
		m.labelInput.SetValue(typed)
		m, cmd := update(m, tea.KeyMsg{Type: tea.KeyEnter})
		m = run(m, cmd)
		if m.mode != modeLabels || len(m.current().Labels) != 0 {
			t.Errorf("enter on %q: mode %v labels %q", typed, m.mode, m.current().Labels)
		}
	}
}

func TestLabelPickerNormalizesWhatYouType(t *testing.T) {
	m := realModel(t, "a")
	m, _ = update(m, key(labelKey))
	m, _ = update(m, key("a,b"))
	m, cmd := update(m, tea.KeyMsg{Type: tea.KeyEnter})
	m = run(m, cmd)
	if got := m.current().Labels; !slices.Equal(got, []string{"a b"}) || m.flash != "Added a b to #1" {
		t.Fatalf("labels %q flash %q, want a b", got, m.flash)
	}
	m, _ = update(m, key("a,b"))
	if rows := m.labelRows(); !slices.Equal(rows, []string{"a b"}) {
		t.Errorf("rows %q offer the label again as new", rows)
	}
	m, cmd = update(m, tea.KeyMsg{Type: tea.KeyEnter})
	m = run(m, cmd)
	if got := m.current().Labels; len(got) != 0 {
		t.Errorf("labels %q, want a b removed", got)
	}
}

func TestLabelPickerKeepsTheHighlightedLabelAcrossSnapshots(t *testing.T) {
	m := realModel(t, "a")
	if _, err := m.eng.SetLabels(m.current().ID, []string{"bug", "docs"}, nil); err != nil {
		t.Fatal(err)
	}
	m, _ = update(m, snapMsg(m.eng.Snapshot()))
	m, _ = update(m, key(labelKey))
	m, _ = update(m, tea.KeyMsg{Type: tea.KeyDown})
	if m.labelCur != "docs" {
		t.Fatalf("highlighted %q, want docs", m.labelCur)
	}
	if _, err := m.eng.SetLabels(m.current().ID, []string{"api"}, nil); err != nil {
		t.Fatal(err)
	}
	m, _ = update(m, snapMsg(m.eng.Snapshot()))
	m, cmd := update(m, tea.KeyMsg{Type: tea.KeyEnter})
	m = run(m, cmd)
	if got := m.current().Labels; !slices.Equal(got, []string{"bug", "api"}) {
		t.Errorf("labels %q, want docs removed", got)
	}
}

func TestLabelPickerOffersConfigLabelsAsWritten(t *testing.T) {
	m := realModel(t, "a")
	m.snap.Board.LabelColors = map[string]string{"Needs Review": "#f00"}
	if got := m.boardLabels(); !slices.Equal(got, []string{"Needs Review"}) {
		t.Errorf("board labels %q", got)
	}
}

func TestLabelPickerLabelsEveryMarkedCard(t *testing.T) {
	m := realModel(t, "a", "b")
	a, b := m.snap.Tasks[0], m.snap.Tasks[1]
	if _, err := m.eng.SetLabels(a.ID, []string{"bug"}, nil); err != nil {
		t.Fatal(err)
	}
	m, _ = update(m, snapMsg(m.eng.Snapshot()))
	m.marked = map[string]bool{a.ID: true, b.ID: true}
	m, _ = update(m, key(labelKey))
	if view := ansi.Strip(m.renderLabelPicker()); !strings.Contains(view, "Labels of 2 cards") || !strings.Contains(view, "[-]  bug") {
		t.Fatalf("picker:\n%s", view)
	}
	m, cmd := update(m, tea.KeyMsg{Type: tea.KeyEnter})
	m = run(m, cmd)
	for _, c := range m.snap.Tasks {
		if !slices.Equal(c.Labels, []string{"bug"}) {
			t.Errorf("#%d labels %q, want bug on every marked card", c.Number, c.Labels)
		}
	}
}

func TestLabelPickerClosesWhenItsCardGoes(t *testing.T) {
	m := realModel(t, "a")
	m, _ = update(m, key(labelKey))
	if err := m.eng.DeleteTask(m.current().ID); err != nil {
		t.Fatal(err)
	}
	m, _ = update(m, snapMsg(m.eng.Snapshot()))
	if m.mode != modeBoard {
		t.Errorf("mode %v, want the board once the card is gone", m.mode)
	}
}

func TestCardsShowLabelsExceptWhenCompact(t *testing.T) {
	m := realModel(t, "Fix login")
	task := m.current()
	task.Labels = []string{"bug", "ui"}
	if card := ansi.Strip(m.renderCard(task, 60, false, false, 0)); !strings.Contains(card, " bug   ui ") {
		t.Errorf("card has no label chips:\n%s", card)
	}
	m.prefs.Density = densityCompact
	if card := ansi.Strip(m.renderCard(task, 60, false, false, 0)); strings.Contains(card, "bug") {
		t.Errorf("compact card shows labels:\n%s", card)
	}
	if detail := ansi.Strip(m.renderDetail(task)); !strings.Contains(detail, "Labels") || !strings.Contains(detail, "bug") {
		t.Errorf("details lack the labels:\n%s", detail)
	}
	if !matches(task, "UI") || matches(task, "docs") {
		t.Error("the filter should match a card by its labels")
	}
}

func TestLabelColorUsesTheConfigElseTheName(t *testing.T) {
	m := realModel(t)
	m.snap.Board = &config.Board{LabelColors: map[string]string{"bug": "#ff0000"}}
	if got := m.labelColor("Bug"); got != "#ff0000" {
		t.Errorf("configured color = %q", got)
	}
	if m.labelColor("docs") != m.labelColor("DOCS") || !slices.Contains(labelColors, m.labelColor("docs")) {
		t.Error("an unconfigured label should get a palette color from its name, ignoring case")
	}
}

func TestNewCardOptionsStartACardWithAModelAndLabels(t *testing.T) {
	m := realModel(t, "a")
	if _, err := m.eng.SetLabels(m.current().ID, []string{"frontend"}, nil); err != nil {
		t.Fatal(err)
	}
	m, _ = update(m, snapMsg(m.eng.Snapshot()))
	m, _ = update(m, key(newModelKey))
	m, _ = update(m, key("haiku"))
	m, _ = update(m, tea.KeyMsg{Type: tea.KeyTab})
	if !m.labelsFocus {
		t.Fatal("tab on a typed model stayed on the model")
	}
	m, _ = update(m, key("bug,fr"))
	if got := m.newLabels.CurrentSuggestion(); got != "bug,frontend" {
		t.Errorf("suggestion %q, want bug,frontend", got)
	}
	m, _ = update(m, tea.KeyMsg{Type: tea.KeyTab})
	if !m.labelsFocus || m.newLabels.Value() != "bug,frontend" {
		t.Errorf("tab didn't complete the label: value %q", m.newLabels.Value())
	}
	m, cmd := update(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.mode != modeBoard || cmd == nil || m.flash != "Starting a new session on haiku labelled bug, frontend…" {
		t.Errorf("mode %v flash %q cmd nil %v", m.mode, m.flash, cmd == nil)
	}
}

func TestNewCardOptionsWithOnlyLabels(t *testing.T) {
	m := realModel(t, "a")
	m, _ = update(m, key(newModelKey))
	m, _ = update(m, tea.KeyMsg{Type: tea.KeyShiftTab})
	m, _ = update(m, key("bug"))
	m, cmd := update(m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil || m.flash != "Starting a new session labelled bug…" {
		t.Errorf("flash %q cmd nil %v", m.flash, cmd == nil)
	}
}
