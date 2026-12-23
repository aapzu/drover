package ui

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/aapzu/drover/internal/config"
)

// labelModel opens the label settings of a board with a card per entry of
// labels, which holds that card's label.
func labelModel(t *testing.T, labels ...string) Model {
	t.Helper()
	m := realModel(t, labels...)
	for _, task := range m.eng.Snapshot().Tasks {
		if _, err := m.eng.SetLabels(task.ID, []string{task.Title}, nil); err != nil {
			t.Fatal(err)
		}
	}
	m.applySnap(m.eng.Snapshot())
	return pressAll(m, key("o"), key("l"))
}

func pressAll(m Model, keys ...tea.KeyMsg) Model {
	for _, k := range keys {
		m, _ = update(m, k)
	}
	return m
}

func labelView(m Model) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(ansi.Strip(m.renderLabelSettings()), "│", " ")), " ")
}

var (
	enter = special(tea.KeyEnter)
	down  = special(tea.KeyDown)
)

func TestLabelSettingsOpenAndClose(t *testing.T) {
	m := realModel(t, "a")
	m = pressAll(m, key("o"))
	for range len(configOptions) + 3 {
		m = pressAll(m, down)
	}
	if m = pressAll(m, enter); m.mode != modeLabelSettings {
		t.Fatalf("the Labels… row opened mode %v", m.mode)
	}
	if m = pressAll(m, special(tea.KeyEsc)); m.mode != modeConfig {
		t.Errorf("esc went to mode %v, want the settings", m.mode)
	}
	m = pressAll(realModel(t, "a"), special(tea.KeyCtrlK), key("remove labels and their colors"), enter)
	if m.mode != modeLabelSettings {
		t.Fatalf("the palette opened mode %v", m.mode)
	}
	if m = pressAll(m, special(tea.KeyEsc)); m.mode != modeBoard {
		t.Errorf("esc went to mode %v, want the board", m.mode)
	}
}

func TestLabelSettingsAddALabel(t *testing.T) {
	m := pressAll(labelModel(t), key("a"), key("bug"), down, special(tea.KeyRight), enter)
	if got := m.snap.Board.LabelColor("bug"); got != string(labelSwatches[1]) {
		t.Errorf("color %q, want the second swatch (flash %q)", got, m.flash)
	}
	if !config.SetsLabel(m.eng.Root, config.Global, "bug") || !strings.Contains(labelView(m), "global 0 cards") {
		t.Errorf("the label isn't in the global config:\n%s", labelView(m))
	}
	m = pressAll(m, key("a"), key("docs"), special(tea.KeyTab), enter)
	if !config.SetsLabel(m.eng.Root, config.Project, "docs") || config.SetsLabel(m.eng.Root, config.Global, "docs") {
		t.Error("tab didn't pick the project config")
	}
	if m = pressAll(m, key("a"), key("BUG"), enter); !m.labelSet.editing || !strings.Contains(m.flash, "already") {
		t.Errorf("a duplicate name was accepted: flash %q", m.flash)
	}
}

func TestLabelSettingsRecolorALabelInUse(t *testing.T) {
	m := pressAll(labelModel(t, "bug"), enter)
	if view := labelView(m); !strings.Contains(view, "⚠ In use on 1 card.") {
		t.Errorf("no warning:\n%s", view)
	}
	m = pressAll(m, down, down, key("red"), enter)
	if !m.labelSet.editing || !strings.Contains(m.flash, "Color must be") {
		t.Fatalf("a bad color was accepted: flash %q", m.flash)
	}
	m.labelSet.color.SetValue("255, 0,16")
	if m = pressAll(m, enter); m.snap.Board.LabelColor("bug") != "#ff0010" || m.labelSet.confirm != "" {
		t.Errorf("color %q confirm %q", m.snap.Board.LabelColor("bug"), m.labelSet.confirm)
	}
}

func TestLabelSettingsRenameAsksAndChangesTheCards(t *testing.T) {
	m := pressAll(labelModel(t, "bug"), enter, key("gy"), enter)
	if view := labelView(m); !strings.Contains(view, "⚠ Rename bug to buggy on 1 card? (y/N)") {
		t.Fatalf("no question:\n%s", view)
	}
	m = pressAll(m, key("n"))
	if !m.labelSet.editing || m.labelSet.name.Value() != "buggy" || !slices.Equal(m.boardLabels(), []string{"bug"}) {
		t.Fatalf("n didn't return to the form unchanged: labels %q", m.boardLabels())
	}
	m = pressAll(m, enter, key("y"))
	if got := m.current().Labels; !slices.Equal(got, []string{"buggy"}) || m.labelSet.sel != "buggy" {
		t.Errorf("card labels %q selected %q", got, m.labelSet.sel)
	}
	if m.snap.Board.LabelColor("buggy") != "" {
		t.Error("the rename pinned an automatic color")
	}
}

func TestLabelSettingsRemove(t *testing.T) {
	m := labelModel(t, "bug")
	m = pressAll(m, enter, down, down, key("#f00"), enter, key("x"))
	if view := labelView(m); !strings.Contains(view, "⚠ bug is in use on 1 card. Remove it from all of them? It is in the global config") {
		t.Errorf("no warning:\n%s", view)
	}
	if m = pressAll(m, enter); len(m.current().Labels) != 1 {
		t.Fatal("enter removed the label")
	}
	m = pressAll(m, key("x"), key("y"))
	if len(m.boardLabels()) != 0 || config.SetsLabel(m.eng.Root, config.Global, "bug") {
		t.Errorf("labels %q left (flash %q)", m.boardLabels(), m.flash)
	}

	m = pressAll(m, key("a"), key("idle"), special(tea.KeyTab), enter, key("x"))
	if view := labelView(m); !strings.Contains(view, "Remove idle? (y/N)") {
		t.Errorf("an unused label got a warning:\n%s", view)
	}
}

func TestLabelSettingsScroll(t *testing.T) {
	var labels []string
	for i := range 40 {
		labels = append(labels, fmt.Sprintf("label%02d", i))
	}
	m := labelModel(t, labels...)
	m, _ = update(m, tea.WindowSizeMsg{Width: 80, Height: 24})
	for range labels {
		m = pressAll(m, down)
	}
	if view := m.View(); !strings.Contains(ansi.Strip(view), "label39") {
		t.Errorf("the last label is out of view:\n%s", view)
	}
	fits(t, "labels", m.View(), 80, 24)
}

func TestLabelSettingsLeaveTheCardsAloneWhenTheConfigIsBroken(t *testing.T) {
	m := labelModel(t, "bug")
	m = pressAll(m, enter, down, down, key("#f00"), enter)
	if err := os.WriteFile(config.Global.Path(m.eng.Root), []byte(`{"labelColors":{"bug":"#f00"},}`), 0o644); err != nil {
		t.Fatal(err)
	}
	renamed := pressAll(m, enter, key("gy"), enter, key("y"))
	if got := renamed.current().Labels; !slices.Equal(got, []string{"bug"}) || !strings.HasPrefix(renamed.flash, "Error") {
		t.Errorf("rename: labels %q flash %q", got, renamed.flash)
	}
	removed := pressAll(m, key("x"), key("y"))
	if got := removed.current().Labels; !slices.Equal(got, []string{"bug"}) || !strings.HasPrefix(removed.flash, "Error") {
		t.Errorf("remove: labels %q flash %q", got, removed.flash)
	}
}

func TestLabelSettingsKeepALongName(t *testing.T) {
	long := strings.Repeat("x", 60)
	m := pressAll(labelModel(t, long), enter, enter)
	if m.labelSet.confirm != "" || !slices.Equal(m.current().Labels, []string{long}) {
		t.Errorf("saving without edits changed the name: %q %q", m.labelSet.confirm, m.current().Labels)
	}
}

func TestLabelSettingsRenameAndRecolorAPinnedLabel(t *testing.T) {
	m := labelModel(t, "bug")
	m = pressAll(m, enter, down, down, key("#f00"), enter)
	m = pressAll(m, enter, key("gy"), down, down, special(tea.KeyCtrlU), key("#0f0"), enter)
	if view := labelView(m); !strings.Contains(view, "Rename bug to buggy on 1 card? It is in the global config") {
		t.Errorf("no global config note:\n%s", view)
	}
	m = pressAll(m, key("y"))
	if got := m.snap.Board.LabelColors; len(got) != 1 || got["buggy"] != "#0f0" {
		t.Errorf("labelColors %v, want only buggy as #0f0", got)
	}
}

func TestLabelSettingsCheckTheNewName(t *testing.T) {
	m := labelModel(t, "bug", "ui")
	m = pressAll(m, enter, special(tea.KeyCtrlU), key("UI"), enter)
	if !m.labelSet.editing || m.labelSet.confirm != "" || !strings.Contains(m.flash, "already") {
		t.Errorf("a rename onto another label was accepted: flash %q", m.flash)
	}
	m = pressAll(m, special(tea.KeyCtrlU), key("Bug"), enter, key("y"))
	if got := m.boardLabels(); !slices.Equal(got, []string{"Bug", "ui"}) {
		t.Errorf("labels %q after changing the case", got)
	}
}

func TestLabelSettingsSaveAPinnedLabelWhereItIsDefined(t *testing.T) {
	m := labelModel(t)
	m = pressAll(m, key("a"), key("bug"), special(tea.KeyTab), enter)
	m = pressAll(m, enter, special(tea.KeyTab), down, special(tea.KeyRight), enter)
	if config.SetsLabel(m.eng.Root, config.Global, "bug") || m.snap.Board.LabelColor("bug") != string(labelSwatches[1]) {
		t.Errorf("the recolor didn't stay in the project config: %v", m.snap.Board.LabelColors)
	}
}

func TestLabelSettingsCountArchivedCards(t *testing.T) {
	m := labelModel(t, "bug")
	m.current().Archived = true
	if got := m.labelUseText("bug"); got != "1 card (1 archived)" {
		t.Errorf("use %q", got)
	}
}
