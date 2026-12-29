package ui

import (
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/aapzu/drover/internal/config"
)

var ctrlS = tea.KeyMsg{Type: tea.KeyCtrlS}

func typeConfigBox(t *testing.T, m Model, name, text string) Model {
	t.Helper()
	m = pressConfig(t, selectOption(t, m, name), keyPress("enter"))
	if !m.configEditing {
		t.Fatal("enter didn't start editing")
	}
	m.configBox.SetValue(text)
	return pressConfig(t, m, ctrlS)
}

func TestConfigListIsEditedOnePerLine(t *testing.T) {
	root := newRoot(t)
	m := typeConfigBox(t, configModel(t, root), "More repos to review", "acme/infra\n\n  acme/app \n")
	if got := m.snap.Board.ReviewRepos; !slices.Equal(got, []string{"acme/infra", "acme/app"}) {
		t.Fatalf("reviewRepos = %v, flash %q", got, m.flash)
	}
	m = pressConfig(t, m, keyPress("enter"))
	if got := m.configBox.Value(); got != "acme/infra\nacme/app" {
		t.Errorf("the box starts with %q", got)
	}
	m = pressConfig(t, m, keyPress("esc"))

	m = typeConfigBox(t, m, "More repos to review", "not-a-repo")
	if !strings.Contains(m.flash, "owner/name") || len(m.snap.Board.ReviewRepos) != 2 {
		t.Errorf("an invalid entry was kept: %v, flash %q", m.snap.Board.ReviewRepos, m.flash)
	}
}

func TestConfigEmptyListOverridesTheGlobalOneOnlyInTheProject(t *testing.T) {
	root := newRoot(t)
	path := []string{"reviewRepos"}
	if err := config.Set(root, config.Global, path, []string{"acme/infra"}); err != nil {
		t.Fatal(err)
	}
	m := pressConfig(t, selectOption(t, configModel(t, root), "More repos to review"), keyPress("enter"))
	m = pressConfig(t, m, keyPress("tab"))
	m.configBox.SetValue("")
	m = pressConfig(t, m, ctrlS)
	if !config.Sets(root, config.Project, path) || len(m.snap.Board.ReviewRepos) != 0 {
		t.Fatalf("the project still reviews %v, flash %q", m.snap.Board.ReviewRepos, m.flash)
	}
	m = pressConfig(t, m, key("x"))
	if len(m.snap.Board.ReviewRepos) != 1 {
		t.Errorf("x didn't bring the global list back: %v", m.snap.Board.ReviewRepos)
	}
	m = typeConfigBox(t, m, "More repos to review", "")
	if config.Sets(root, config.Global, path) {
		t.Errorf("an empty global list stayed in the file, flash %q", m.flash)
	}
}

func TestConfigColumnTargetIsPickedAndSavedOnEnter(t *testing.T) {
	root := newRoot(t)
	m := selectOption(t, configModel(t, root), "PR merged")
	m = pressConfig(t, m, keyPress("enter"))
	m = pressConfig(t, m, special(tea.KeyRight))
	if m.snap.Board.PRFlow.Merged != "done" {
		t.Error("stepping through the columns saved already")
	}
	if view := m.renderConfig(); !strings.Contains(view, "‹ Review requested (review) ›") {
		t.Errorf("the picked column isn't shown:\n%s", view)
	}
	m = pressConfig(t, m, keyPress("enter"))
	if m.snap.Board.PRFlow.Merged != "review-requested" {
		t.Fatalf("merged = %q, flash %q", m.snap.Board.PRFlow.Merged, m.flash)
	}
}

func TestConfigColumnTargetNoneTurnsOffTheDefault(t *testing.T) {
	root := newRoot(t)
	m := pressConfig(t, selectOption(t, configModel(t, root), "PR opened"), keyPress("enter"))
	m.configTarget = ""
	m = pressConfig(t, m, keyPress("enter"))
	if m.snap.Board.PRFlow.Opened != "" || m.snap.Board.PRFlow.Merged != "done" {
		t.Errorf("prFlow = %+v, flash %q", m.snap.Board.PRFlow, m.flash)
	}
}

func TestConfigColumnTargetStartsFromANameAndRollsBackWhenInvalid(t *testing.T) {
	root := newRoot(t)
	writeGlobalConfig(t, `{"columns": [{"id": "a", "name": "Agent", "autoSpawn": true}, {"id": "b", "name": "Plain"}], "prFlow": {"requested": "Agent"}}`)
	m := pressConfig(t, selectOption(t, configModel(t, root), "Agent asked to open a PR"), keyPress("enter"))
	if m.configTarget != "a" {
		t.Errorf("starts from %q", m.configTarget)
	}
	m = pressConfig(t, m, special(tea.KeyRight))
	m = pressConfig(t, m, keyPress("enter"))
	if !strings.Contains(m.flash, "autoSpawn") || m.snap.Board.PRFlow.Requested != "Agent" {
		t.Errorf("requested = %q, flash %q", m.snap.Board.PRFlow.Requested, m.flash)
	}
}

func TestConfigChangesMessageDoesNotTurnOnFixMode(t *testing.T) {
	root := newRoot(t)
	writeGlobalConfig(t, `{"columns": [{"id": "a", "name": "A"}], "prFlow": {"opened": "a"}}`)
	m := typeConfigBox(t, configModel(t, root), "Changes requested message", "Look at {{prUrl}}\nand answer")
	f := m.snap.Board.PRFlow
	if f.ChangesMessage() != "Look at {{prUrl}}\nand answer" || !f.Proposes() || f.Opened != "a" {
		t.Errorf("prFlow = %+v, flash %q", f, m.flash)
	}
}

func TestConfigFlowOptionsRenderWithoutFlows(t *testing.T) {
	root := newRoot(t)
	writeGlobalConfig(t, `{"columns": [{"id": "a", "name": "A"}]}`)
	m := configModel(t, root)
	m.height = 200
	if view := m.renderConfig(); !strings.Contains(view, "PR merged") || !strings.Contains(view, "You approved it") {
		t.Errorf("flow options missing:\n%s", view)
	}
}

func TestColumnsRoleAndLaneCycle(t *testing.T) {
	root := newRoot(t)
	writeGlobalConfig(t, `{"columns": [{"id": "a", "name": "A"}, {"id": "b", "name": "B"}]}`)
	m := openColumn(t, configModel(t, root), "b", "Role")
	m = pressColumns(t, m, keyPress("enter"))
	if c, _, _ := m.snap.Board.Column("b"); !c.IsDone() {
		t.Errorf("role = %q, flash %q", c.Role, m.flash)
	}
	m = pressColumns(t, m, keyPress("enter"))
	if config.Sets(root, config.Global, config.ColumnPath("b", "role")) {
		t.Error("cycling back left the role in the file")
	}
	m = openColumn(t, m, "a", "Lane")
	m = pressColumns(t, m, keyPress("enter"))
	if c, _, _ := m.snap.Board.Column("a"); c.InReviewLane() || !strings.Contains(m.flash, "first column") {
		t.Errorf("the first column went to the review lane, flash %q", m.flash)
	}
}

func TestSettingsFitTheWindowWhileEditing(t *testing.T) {
	m := configModel(t, newRoot(t))
	m.width, m.height = 80, 24
	m = pressConfig(t, selectOption(t, m, "Changes requested message"), keyPress("enter"))
	if n := strings.Count(m.renderConfig(), "\n") + 1; n > m.height-1 {
		t.Errorf("the settings take %d lines of %d", n, m.height)
	}
	m = openColumn(t, m, "executing", "Opening prompt")
	m = pressColumns(t, m, keyPress("enter"))
	if n := strings.Count(m.renderColumns(), "\n") + 1; n > m.height-1 {
		t.Errorf("the column settings take %d lines of %d", n, m.height)
	}
}
