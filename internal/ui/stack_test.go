package ui

import (
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/aapzu/drover/internal/store"
)

// linksOf is the stacks among tasks on a board whose default branch is main.
func linksOf(tasks []*store.Task) map[string]stackLink { return stackBoard(tasks).stackLinks() }

func prTask(id string, number int, col, branch, base, decision string) *store.Task {
	return &store.Task{ID: id, Number: number, Title: "task " + id, ColumnID: col,
		PR: &store.PR{Number: number, State: "OPEN", Branch: branch, Base: base, ReviewDecision: decision}}
}

// fakeStack is #413 -> #414 -> #415 on main, with #412 already merged.
func fakeStack() []*store.Task {
	merged := prTask("p412", 412, "c2", "auth-middleware", "main", "APPROVED")
	merged.PR.State = "MERGED"
	queued := prTask("p413", 413, "c2", "token-refresh", "main", "APPROVED")
	queued.PR.InMergeQueue = true
	return []*store.Task{
		prTask("p415", 415, "c0", "sso-callbacks", "signing-keys", ""),
		prTask("p414", 414, "c1", "signing-keys", "token-refresh", "CHANGES_REQUESTED"),
		queued,
		merged,
	}
}

func TestStackLinks(t *testing.T) {
	links := linksOf(fakeStack())
	if _, ok := links["p412"]; ok {
		t.Error("a merged PR is in a stack")
	}
	base, mid, tip := links["p413"], links["p414"], links["p415"]
	if base.parent != nil || !base.ready || base.depth != 0 {
		t.Errorf("base: %+v", base)
	}
	if mid.parent == nil || mid.parent.ID != "p413" || mid.ready || mid.depth != 1 {
		t.Errorf("middle: %+v", mid)
	}
	if tip.parent == nil || tip.parent.ID != "p414" || tip.ready || tip.depth != 2 || tip.root != "p413" {
		t.Errorf("tip: %+v", tip)
	}
}

func TestStackLinksReadyUpTheStack(t *testing.T) {
	tasks := []*store.Task{
		prTask("a", 1, "c0", "a", "main", "APPROVED"),
		prTask("b", 2, "c0", "b", "a", "APPROVED"),
		prTask("c", 3, "c0", "c", "b", ""),
	}
	links := linksOf(tasks)
	if !links["a"].ready || !links["b"].ready || links["c"].ready {
		t.Errorf("ready: a %v b %v c %v", links["a"].ready, links["b"].ready, links["c"].ready)
	}
	tasks[0].PR.ReviewDecision = ""
	links = linksOf(tasks)
	if links["a"].ready || links["b"].ready {
		t.Error("a PR is ready on top of one that isn't")
	}
}

func TestStackLinksDropCyclesAndWhatStandsOnThem(t *testing.T) {
	tasks := []*store.Task{
		prTask("a", 1, "c0", "a", "b", "APPROVED"),
		prTask("b", 2, "c0", "b", "a", "APPROVED"),
		prTask("c", 3, "c0", "c", "a", "APPROVED"),
		prTask("self", 4, "c0", "self", "self", "APPROVED"),
	}
	if links := linksOf(tasks); len(links) != 0 {
		t.Errorf("cards in a cycle are stacked: %+v", links)
	}
	if got := orderStacks(tasks, linksOf(tasks)); !slices.Equal(got, tasks) {
		t.Error("cards in a cycle were reordered")
	}
}

func TestStackLinksOfAForkShareTheirBase(t *testing.T) {
	links := linksOf([]*store.Task{
		prTask("a", 1, "c0", "a", "main", "APPROVED"),
		prTask("b1", 2, "c0", "b1", "a", ""),
		prTask("b2", 3, "c0", "b2", "a", ""),
	})
	for _, id := range []string{"b1", "b2"} {
		if l := links[id]; l.parent == nil || l.parent.ID != "a" || l.depth != 1 || l.root != "a" {
			t.Errorf("%s: %+v", id, l)
		}
	}
	if _, ok := links["a"]; !ok {
		t.Error("the base of a fork is not in the stack")
	}
}

func TestStackLinksIgnoreAPRStackedOnAMergedOne(t *testing.T) {
	tasks := fakeStack()
	tasks = append(tasks, prTask("late", 416, "c0", "late", "auth-middleware", ""))
	if _, ok := linksOf(tasks)["late"]; ok {
		t.Error("a PR on a merged PR's branch is stacked")
	}
}

func TestStackLinksIgnoreReviewsAndHiddenCards(t *testing.T) {
	for name, hide := range map[string]func(*store.Task){
		"review":   func(t *store.Task) { t.PR.Review = true },
		"archived": func(t *store.Task) { t.Archived = true },
		"hidden":   func(t *store.Task) { t.Hidden = true },
	} {
		top := prTask("b", 2, "c0", "b", "a", "")
		hide(top)
		if links := linksOf([]*store.Task{prTask("a", 1, "c0", "a", "main", "APPROVED"), top}); len(links) != 0 {
			t.Errorf("%s card is stacked: %+v", name, links)
		}
	}
}

func TestOrderStacksPutsTheTipOnTop(t *testing.T) {
	tasks := fakeStack()
	loose := &store.Task{ID: "x", ColumnID: "c2"}
	got := orderStacks([]*store.Task{tasks[2], loose, tasks[1], tasks[0]}, linksOf(tasks))
	if want := "p415 p414 p413 x"; ids(got) != want {
		t.Errorf("order %s, want %s", ids(got), want)
	}
}

func TestOrderStacksKeepsPinnedCardsOnTop(t *testing.T) {
	base := prTask("a", 1, "c0", "a", "main", "APPROVED")
	tip := prTask("b", 2, "c0", "b", "a", "")
	pinned := &store.Task{ID: "p", ColumnID: "c0", Pinned: true}
	loose := &store.Task{ID: "x", ColumnID: "c0"}
	base.Pinned = true
	got := orderStacks([]*store.Task{base, pinned, loose, tip}, linksOf([]*store.Task{base, tip}))
	if want := "a p x b"; ids(got) != want {
		t.Errorf("order %s, want %s", ids(got), want)
	}
}

func TestOrderStacksOfAForkGathersTheTipsAboveTheBase(t *testing.T) {
	tasks := []*store.Task{
		prTask("a", 1, "c0", "a", "main", "APPROVED"),
		prTask("b1", 2, "c0", "b1", "a", ""),
		prTask("c1", 3, "c0", "c1", "b1", ""),
		prTask("b2", 4, "c0", "b2", "a", ""),
	}
	if got, want := ids(orderStacks(tasks, linksOf(tasks))), "c1 b1 b2 a"; got != want {
		t.Errorf("order %s, want %s", got, want)
	}
}

func stackBoard(tasks []*store.Task) Model {
	m := testModel(120, 40, 3, 0)
	m.snap.Board.DefaultBaseBranch = "main"
	m.snap.Tasks = tasks
	return m
}

// renderedColumn is column i without colour, the selected card's double border
// drawn as the usual rounded one.
func renderedColumn(m Model, i int) string {
	box := colBox{index: i, width: 34, height: 30, slots: 4}
	plain := strings.NewReplacer("║", "│", "╔", "╭", "╗", "╮", "╚", "╰", "╝", "╯", "═", "─")
	return plain.Replace(ansi.Strip(m.renderColumn(box, 30, false)))
}

func TestStackRailAcrossColumns(t *testing.T) {
	m := stackBoard(fakeStack())
	m.snap.Board.Columns[0].Name, m.snap.Board.Columns[1].Name = "In progress", "In review"

	tip := renderedColumn(m, 0)
	for _, want := range []string{"╷╭", "┆│", "╵╰", "▶ #414 · In review"} {
		if !strings.Contains(tip, want) {
			t.Errorf("tip column lacks %q:\n%s", want, tip)
		}
	}
	mid := renderedColumn(m, 1)
	if !strings.Contains(mid, "▶ #413 · Col 2") {
		t.Errorf("middle column lacks the hint to #413:\n%s", mid)
	}
	base := renderedColumn(m, 2)
	for _, want := range []string{"╻╭", "┃│", "┗╰"} {
		if !strings.Contains(base, want) {
			t.Errorf("base column lacks %q:\n%s", want, base)
		}
	}
	if strings.Contains(base, "▶") {
		t.Errorf("base on the default branch shows a hint:\n%s", base)
	}
}

func TestStackRailJoinsAdjacentCards(t *testing.T) {
	m := stackBoard([]*store.Task{
		prTask("b", 2, "c0", "b", "a", ""),
		prTask("a", 1, "c0", "a", "main", "APPROVED"),
	})
	got := renderedColumn(m, 0)
	if strings.Contains(got, "▶") {
		t.Errorf("adjacent PRs show a hint:\n%s", got)
	}
	if strings.Count(got, "╷") != 1 || strings.Count(got, "╻") != 0 || strings.Count(got, "┗") != 1 {
		t.Errorf("caps:\n%s", got)
	}
}

func TestStackShowsANonDefaultBase(t *testing.T) {
	m := stackBoard([]*store.Task{
		prTask("a", 1, "c0", "a", "release/2.x", "APPROVED"),
		prTask("b", 2, "c0", "b", "a", ""),
	})
	if got := renderedColumn(m, 0); !strings.Contains(got, "▶ release/2.x") {
		t.Errorf("no base on the stack:\n%s", got)
	}
	m.snap.Board.DefaultBaseBranch = "origin/release/2.x"
	if got := renderedColumn(m, 0); strings.Contains(got, "▶") {
		t.Errorf("default base shown:\n%s", got)
	}
}

func TestStackedColumnKeepsCardHeightAndAlignment(t *testing.T) {
	m := stackBoard(append(fakeStack(), &store.Task{ID: "x", Number: 9, Title: "loose", ColumnID: "c0"}))
	links := m.stackLinks()
	states := []struct{ active, dragged bool }{{false, false}, {true, false}, {false, true}}
	for _, d := range []density{densityCompact, densityNormal, densityTall} {
		m.prefs.Density = d
		for col := range 3 {
			tasks := m.tasksForColumn(col)
			for j := range tasks {
				for _, st := range states {
					card := m.railed(m.renderCard(tasks[j], 33, st.active, st.dragged, 0), tasks, j, links)
					if h, w := lipgloss.Height(card), lipgloss.Width(card); h != d.cardHeight() || w != 34 {
						t.Errorf("density %d card %s %+v: %dx%d, want 34x%d", d, tasks[j].ID, st, w, h, d.cardHeight())
					}
				}
			}
		}
	}
	m.prefs.Density = densityNormal
	tasks := m.tasksForColumn(0)
	if tasks[0].ID != "p415" {
		t.Fatalf("first card %s", tasks[0].ID)
	}
	active := ansi.Strip(m.railed(m.renderCard(tasks[0], 33, true, false, 0), tasks, 0, links))
	if !strings.Contains(active, "╚═ ▶ #414 · Col 1") || !strings.HasPrefix(active, "╷╔") {
		t.Errorf("the selected card lost its rail or hint:\n%s", active)
	}
}

func TestClickingAStackedCardOrItsRailFindsTheCardDrawn(t *testing.T) {
	m := mouseModel(t)
	m.snap.Board.DefaultBaseBranch = "main"
	loose := &store.Task{ID: "x", Number: 9, Title: "loose", ColumnID: "c0"}
	base, tip := prTask("a", 1, "c0", "a", "main", "APPROVED"), prTask("b", 2, "c0", "b", "a", "")
	m.snap.Tasks = []*store.Task{loose, base, tip}
	tasks := m.tasksForColumn(0)
	if got := []string{tasks[0].ID, tasks[1].ID, tasks[2].ID}; !slices.Equal(got, []string{"x", "b", "a"}) {
		t.Fatalf("order %v", got)
	}
	l := m.layout()
	box := l.cols[0]
	for i, want := range tasks {
		for _, dx := range []int{0, 1, 5} {
			y := firstCardY(m) - 1 + i*m.prefs.Density.cardHeight() + 1
			if h := l.hitTest(m, box.x+dx, y); h.task != want {
				t.Errorf("card %d at x+%d hit %v, want %s", i, dx, h.task, want.ID)
			}
		}
	}
}

func TestNonDefaultBaseWithoutAConfiguredDefault(t *testing.T) {
	m := stackBoard(nil)
	m.snap.Board.DefaultBaseBranch = ""
	for base, want := range map[string]string{"main": "", "master": "", "origin/main": "", "develop": "develop"} {
		if got := m.nonDefaultBase(prTask("a", 1, "c0", "a", base, "")); got != want {
			t.Errorf("base %q: got %q, want %q", base, got, want)
		}
	}
}

func TestStackHintPointsAtAParentTheFilterHides(t *testing.T) {
	m := stackBoard([]*store.Task{
		prTask("a", 1, "c0", "a", "main", "APPROVED"),
		prTask("b", 2, "c0", "b", "a", ""),
		prTask("c", 3, "c0", "c", "b", ""),
	})
	m.filter = "task c"
	got := renderedColumn(m, 0)
	if !strings.Contains(got, "▶ #2") || strings.Contains(got, "┗") {
		t.Errorf("filtered tip:\n%s", got)
	}
}

func TestScrolledStackColumnContinuesTheRailPastTheTop(t *testing.T) {
	m := stackBoard([]*store.Task{
		prTask("a", 1, "c0", "a", "main", "APPROVED"),
		prTask("b", 2, "c0", "b", "a", ""),
		prTask("c", 3, "c0", "c", "b", ""),
	})
	box := colBox{index: 0, width: 34, height: 30, first: 1, slots: 1}
	got := ansi.Strip(m.renderColumn(box, 30, false))
	if strings.Contains(got, "╷") || !strings.Contains(got, "┆╭") {
		t.Errorf("a card whose child is scrolled off gets a cap:\n%s", got)
	}
	if strings.Contains(got, "▶") {
		t.Errorf("the card above its parent shows a hint:\n%s", got)
	}
}

func TestArchivedCardInAStackColumnGetsABlankGutter(t *testing.T) {
	loose := &store.Task{ID: "x", Number: 9, Title: "loose", ColumnID: "c0", Archived: true}
	m := stackBoard([]*store.Task{
		prTask("a", 1, "c0", "a", "main", "APPROVED"),
		prTask("b", 2, "c0", "b", "a", ""),
		loose,
	})
	got := renderedColumn(m, 0)
	if !strings.Contains(got, "\n │ #9 loose") {
		t.Errorf("archived card is not aligned:\n%s", got)
	}
}

func TestAPRFromTheDefaultBranchIsNoParent(t *testing.T) {
	promo := prTask("promo", 1, "c0", "main", "production", "APPROVED")
	tasks := []*store.Task{promo, prTask("a", 2, "c0", "a", "main", "APPROVED"), prTask("b", 3, "c0", "b", "main", "")}
	if links := linksOf(tasks); len(links) != 0 {
		t.Errorf("PRs on the default branch are stacked: %+v", links)
	}
	m := stackBoard(tasks)
	m.snap.Board.DefaultBaseBranch = "origin/main"
	if links := m.stackLinks(); len(links) != 0 {
		t.Errorf("with a configured default: %+v", links)
	}
}

func TestStackLinksIgnoreStalePRs(t *testing.T) {
	tasks := fakeStack()
	m := stackBoard(tasks)
	m.snap.Board.Columns[2].Role = "done"
	links := m.stackLinks()
	if _, ok := links["p413"]; ok {
		t.Error("a PR in a Done column is stacked")
	}
	if l := links["p414"]; l.parent != nil {
		t.Errorf("#414 is stacked on a PR in a Done column: %+v", l)
	}
	m = stackBoard(fakeStack())
	m.snap.Tasks[2].PR.Error = "gh failed"
	if _, ok := m.stackLinks()["p413"]; ok {
		t.Error("a PR whose refresh failed is stacked")
	}
}

func TestStackRailOfAForkDoesNotJoinSiblings(t *testing.T) {
	m := stackBoard([]*store.Task{
		prTask("b1", 2, "c0", "b1", "a", ""),
		prTask("b2", 3, "c0", "b2", "a", ""),
		prTask("a", 1, "c0", "a", "main", "APPROVED"),
	})
	var gutter []rune
	for _, line := range strings.Split(renderedColumn(m, 0), "\n") {
		if r := []rune(line); len(r) > 0 && strings.ContainsRune("╷┆╵┃╻┗└╹", r[0]) {
			gutter = append(gutter, r[0])
		}
	}
	// b1 ends in a cap, b2 runs into the base below it, and the base is ready.
	if got, want := string(gutter), "╷┆┆┆┆╵"+"╷┆┆┆┆┆"+"┃┃┃┃┃┗"; got != want {
		t.Errorf("gutter %s, want %s:\n%s", got, want, renderedColumn(m, 0))
	}
	got := renderedColumn(m, 0)
	if strings.Count(got, "▶ #1") != 1 {
		t.Errorf("only the tip not next to its base shows a hint:\n%s", got)
	}
}

func TestOrderStacksKeepsEachBranchOfAForkWhole(t *testing.T) {
	tasks := []*store.Task{
		prTask("a", 1, "c0", "a", "main", "APPROVED"),
		prTask("b", 2, "c0", "b", "a", ""),
		prTask("c", 3, "c0", "c", "b", ""),
		prTask("d", 4, "c0", "d", "a", ""),
		prTask("e", 5, "c0", "e", "d", ""),
	}
	if got, want := ids(orderStacks(tasks, linksOf(tasks))), "c b e d a"; got != want {
		t.Errorf("order %s, want %s", got, want)
	}
}
