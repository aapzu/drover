package ui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/aapzu/drover/internal/engine"
	"github.com/aapzu/drover/internal/gh"
	"github.com/aapzu/drover/internal/store"
)

type fakeMerger struct {
	fakeEngine
	plan     engine.MergePlan
	planErr  error
	plans    map[string]engine.MergePlan
	planErrs map[string]error
	mergeErr error
	merged   []engine.MergePlan
}

func (f *fakeMerger) PlanMerge(id string) (engine.MergePlan, error) {
	if err := f.planErrs[id]; err != nil {
		return engine.MergePlan{}, err
	}
	if p, ok := f.plans[id]; ok {
		return p, nil
	}
	return f.plan, f.planErr
}

func (f *fakeMerger) MergePR(id string, plan engine.MergePlan) error {
	f.merged = append(f.merged, plan)
	return f.mergeErr
}

func TestMergeAsksWhatItWillDoThenDoesItOnlyOnYes(t *testing.T) {
	squash := gh.RepoSettings{Method: "SQUASH"}
	for action, tc := range map[gh.MergeAction]struct{ prompt, done string }{
		gh.MergeNow:        {"Merge PR #7 (squash)? (y/N)", "Merging PR #7"},
		gh.MergeAuto:       {"Auto merge PR #7 (squash) once its requirements are met? (y/N)", "PR #7 merges once its requirements are met"},
		gh.MergeCancelAuto: {"Cancel auto merge on PR #7? (y/N)", "Cancelled auto merge on PR #7"},
		gh.MergeApprove:    {"Approve PR #7? (y/N)", "Approved PR #7"},
	} {
		t.Run(string(action), func(t *testing.T) {
			for _, k := range []string{"y", "n"} {
				m := testModel(120, 40, 1, 1)
				eng := &fakeMerger{plan: engine.MergePlan{Number: 7, Action: action, Settings: squash}}
				cmd := mergeCard(eng, m.busy, "c0-t0")
				m, _ = archived(t, m, cmd)
				if m.mode != modeConfirm || m.confirmText != tc.prompt {
					t.Fatalf("mode %v, prompt %q; want %q", m.mode, m.confirmText, tc.prompt)
				}
				if len(eng.merged) != 0 {
					t.Fatal("merged before the answer")
				}
				m, next := update(m, key(k))
				if k == "n" {
					if next != nil || len(eng.merged) != 0 {
						t.Errorf("n merged: %v", eng.merged)
					}
					continue
				}
				m, done := archived(t, m, next)
				if len(eng.merged) != 1 || eng.merged[0].Action != action || done.err != nil || m.flash != tc.done {
					t.Errorf("merged %v, err %v, flash %q; want %q", eng.merged, done.err, m.flash, tc.done)
				}
			}
		})
	}
}

func TestMergeFlashesWhyItCannotMerge(t *testing.T) {
	m := testModel(120, 40, 1, 1)
	eng := &fakeMerger{planErr: errors.New("PR #7 can't be merged: it has merge conflicts")}
	cmd := mergeCard(eng, m.busy, "c0-t0")
	m, _ = archived(t, m, cmd)
	if m.mode == modeConfirm || m.flash != "Error: PR #7 can't be merged: it has merge conflicts" || len(m.busy) != 0 {
		t.Errorf("mode %v, flash %q, busy %v", m.mode, m.flash, m.busy)
	}
}

func TestMergeFlashesAFailedMerge(t *testing.T) {
	m := testModel(120, 40, 1, 1)
	eng := &fakeMerger{plan: engine.MergePlan{Number: 7, Action: gh.MergeNow}, mergeErr: errors.New("gh pr merge: head changed")}
	cmd := runMerge(eng, m.busy, "c0-t0", 0, eng.plan, nil)
	m, done := archived(t, m, cmd)
	if done.err == nil || m.flash != "Error: gh pr merge: head changed" {
		t.Errorf("err %v, flash %q", done.err, m.flash)
	}
}

func TestMergeKeyChecksTheSelectedCardsPR(t *testing.T) {
	m := testModel(120, 40, 1, 1)
	m, cmd := update(m, key(mergeKey))
	if cmd == nil || m.busy["c0-t0"].label != "checking the PR" {
		t.Errorf("busy %v, cmd nil %v", m.busy, cmd == nil)
	}
}

func withPR(m Model, pr *store.PR) Model {
	m.snap.Tasks[0].PR = pr
	return m
}

func TestFooterShowsWhatTheMergeKeyWouldDo(t *testing.T) {
	for name, tc := range map[string]struct {
		pr   *store.PR
		want string
	}{
		"merge":         {&store.PR{Number: 7, State: "OPEN", MergeAction: "merge"}, "Y merge"},
		"queue":         {&store.PR{Number: 7, State: "OPEN", MergeAction: "queue"}, "Y add to merge queue"},
		"auto merge":    {&store.PR{Number: 7, State: "OPEN", MergeAction: "auto"}, "Y auto merge"},
		"cancel auto":   {&store.PR{Number: 7, State: "OPEN", MergeAction: "disable-auto", AutoMerge: true}, "Y cancel auto merge"},
		"approve":       {&store.PR{Number: 7, State: "OPEN", Review: true, MergeAction: "approve"}, "Y approve"},
		"nothing to do": {&store.PR{Number: 7, State: "OPEN"}, ""},
		"no PR":         {nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			m := withPR(testModel(120, 40, 1, 1), tc.pr)
			footer := ansi.Strip(m.boardFooter())
			if tc.want == "" && strings.Contains(footer, "Y ") || tc.want != "" && !strings.Contains(footer, tc.want+" · ctrl+k") {
				t.Errorf("footer %q, want %q", footer, tc.want)
			}
			if _, _, ok := m.mergeChipSpan(); ok != (tc.want != "") {
				t.Errorf("mergeChipSpan ok = %v, want %v", ok, tc.want != "")
			}
		})
	}
}

func TestClickingTheFooterChipStartsAMerge(t *testing.T) {
	m := withPR(testModel(120, 40, 1, 1), &store.PR{Number: 7, State: "OPEN", MergeAction: "merge"})
	from, to, ok := m.mergeChipSpan()
	if !ok {
		t.Fatal("no chip")
	}
	footer := ansi.Strip(m.boardFooter())
	if got := ansi.Cut(footer, from, to); got != "Y merge" {
		t.Fatalf("chip span holds %q in %q", got, footer)
	}
	row := m.height - 1
	l := m.layout()
	for x, want := range map[int]hitKind{from - 1: hitNone, from: hitMergeChip, to - 1: hitMergeChip, to: hitNone} {
		if got := l.hitTest(m, x, row).kind; got != want {
			t.Errorf("hitTest(%d, %d) = %v, want %v", x, row, got, want)
		}
	}
	if got := l.hitTest(m, from, row-1).kind; got == hitMergeChip {
		t.Error("the row above the footer hit the chip")
	}
	m.flash = "hello"
	if _, _, ok := m.mergeChipSpan(); ok {
		t.Error("the chip is clickable while a flash hides it")
	}
}

func TestCardsShowAutoMergeOn(t *testing.T) {
	m := withPR(testModel(120, 40, 1, 1), &store.PR{Number: 7, State: "OPEN", AutoMerge: true, ReviewDecision: "APPROVED"})
	if got := ansi.Strip(m.cardRef(m.snap.Tasks[0])); !strings.Contains(got, "⇢ auto-merge") || strings.Contains(got, "approved") {
		t.Errorf("cardRef = %q", got)
	}
	m = withPR(m, &store.PR{Number: 7, State: "OPEN", AutoMerge: true, InMergeQueue: true})
	if got := ansi.Strip(m.cardRef(m.snap.Tasks[0])); !strings.Contains(got, "⇉ queued") || strings.Contains(got, "auto-merge") {
		t.Errorf("a queued PR shows %q", got)
	}
}

func TestClickingTheFooterChipThroughTheMouseHandlerChecksThePR(t *testing.T) {
	model := func(pr *store.PR) Model { return withPR(testModel(120, 40, 1, 1), pr) }
	withChip := &store.PR{Number: 7, State: "OPEN", MergeAction: gh.MergeNow}
	from, to, _ := model(withChip).mergeChipSpan()
	click := func(m Model, x int) (busy map[string]op, started bool) {
		next, cmd := m.updateMouse(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: x, Y: m.height - 1})
		return next.(Model).busy, cmd != nil
	}

	if busy, started := click(model(withChip), from); !started || busy["c0-t0"].label != "checking the PR" {
		t.Errorf("a click on the chip: started %v, busy %v", started, busy)
	}
	if busy, started := click(model(withChip), to); started || len(busy) != 0 {
		t.Errorf("a click beside the chip: started %v, busy %v", started, busy)
	}
	flashed := model(withChip)
	flashed.flash = "hello"
	if busy, started := click(flashed, from); started || len(busy) != 0 {
		t.Errorf("a click while a flash covers the footer: started %v, busy %v", started, busy)
	}
	if busy, started := click(model(&store.PR{Number: 7, State: "OPEN"}), from); started || len(busy) != 0 {
		t.Errorf("a click on a footer with no chip: started %v, busy %v", started, busy)
	}
}

func TestTheChipIsNotShownWhereTheFooterDoesNotFit(t *testing.T) {
	m := withPR(testModel(10, 40, 1, 1), &store.PR{Number: 7, State: "OPEN", MergeAction: gh.MergeNow})
	if _, _, ok := m.mergeChipSpan(); ok {
		t.Error("a chip wider than the terminal is clickable")
	}
	m = withPR(testModel(120, 40, 1, 1), &store.PR{Number: 7, State: "OPEN", MergeAction: gh.MergeNow})
	m.updateTag = "v9.9.9"
	from, to, ok := m.mergeChipSpan()
	if !ok || ansi.Cut(ansi.Strip(m.boardFooter()), from, to) != "Y merge" {
		t.Errorf("with an update notice the chip span is %d-%d, ok %v", from, to, ok)
	}
}

func TestAHeldYCannotAnswerTheMergePrompt(t *testing.T) {
	m := testModel(120, 40, 1, 1)
	eng := &fakeMerger{plan: engine.MergePlan{Number: 7, Action: gh.MergeNow, Settings: gh.RepoSettings{Method: "SQUASH"}}}
	m, _ = archived(t, m, mergeCard(eng, m.busy, "c0-t0"))

	m, cmd := update(m, key("Y"))
	if cmd != nil || len(eng.merged) != 0 || m.mode != modeConfirm {
		t.Fatalf("Y answered or closed the merge prompt: cmd nil %v, merged %v, mode %v", cmd == nil, eng.merged, m.mode)
	}
	if !strings.Contains(m.flash, "lowercase y") {
		t.Errorf("flash = %q, want a hint to press y", m.flash)
	}
	if _, cmd := update(m, key("y")); cmd == nil {
		t.Error("y did not answer the merge prompt")
	}
}

func TestDismissingTheMergePromptSaysSo(t *testing.T) {
	m := testModel(120, 40, 1, 1)
	eng := &fakeMerger{plan: engine.MergePlan{Number: 7, Action: gh.MergeApprove}}
	m, _ = archived(t, m, mergeCard(eng, m.busy, "c0-t0"))
	m, cmd := update(m, key("n"))
	if cmd != nil || m.mode != modeBoard || m.flash != "Cancelled" {
		t.Errorf("after n: cmd nil %v, mode %v, flash %q", cmd == nil, m.mode, m.flash)
	}
}

func TestAMergePromptArrivingOverAnotherPromptSaysSo(t *testing.T) {
	m := testModel(120, 40, 1, 1)
	m.mode, m.confirmText = modeConfirm, "Something else? (y/N)"
	eng := &fakeMerger{plan: engine.MergePlan{Number: 7, Action: gh.MergeApprove}}
	m, _ = archived(t, m, mergeCard(eng, m.busy, "c0-t0"))
	if m.confirmText != "Something else? (y/N)" || !strings.Contains(m.flash, "try again") {
		t.Errorf("confirm %q, flash %q", m.confirmText, m.flash)
	}
}

func TestAnotherPromptStillTakesACapitalY(t *testing.T) {
	m := testModel(120, 40, 1, 1)
	eng := &fakeMerger{plan: engine.MergePlan{Number: 7, Action: gh.MergeNow}}
	m, _ = archived(t, m, mergeCard(eng, m.busy, "c0-t0"))
	m, _ = update(m, key("n"))
	m.mode, m.confirmText = modeConfirm, "Delete? (y/N)"
	m.confirmAction = func(*Model) tea.Cmd { return func() tea.Msg { return nil } }
	if _, cmd := update(m, key("Y")); cmd == nil {
		t.Error("a capital Y no longer answers other prompts")
	}
}

// prCards is a board of n cards in one column, each with a PR.
func prCards(n int) (Model, []*store.Task) {
	m := testModel(120, 40, 1, n)
	for _, c := range m.snap.Tasks {
		c.PR = &store.PR{Number: 100 + c.Number, State: "OPEN"}
	}
	return m, m.snap.Tasks
}

// planned plans the cards' merges on eng and hands the plans to the board.
func planned(t *testing.T, m Model, eng merger, cards []*store.Task) Model {
	t.Helper()
	msg, ok := planMerges(eng, m.busy, cards, 0)().(mergePlansMsg)
	if !ok {
		t.Fatal("planMerges returned no plans")
	}
	m, _ = update(m, msg)
	return m
}

// runAll runs cmd and every command it batches, handing each result to m.
func runAll(m Model, cmd tea.Cmd) Model {
	if cmd == nil {
		return m
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, c := range batch {
			m = runAll(m, c)
		}
		return m
	}
	m, _ = update(m, msg)
	return m
}

func TestTheMergeKeyChecksEveryMarkedCardsPR(t *testing.T) {
	m, cards := prCards(3)
	m.setMarked(cards[0].ID, true)
	m.setMarked(cards[1].ID, true)
	m, cmd := update(m, key(mergeKey))
	if cmd == nil || m.busy[cards[0].ID].label != "checking the PR" || m.busy[cards[1].ID].label != "checking the PR" {
		t.Fatalf("busy %v, cmd nil %v", m.busy, cmd == nil)
	}
	if _, busy := m.busy[cards[2].ID]; busy {
		t.Error("the unmarked card was checked")
	}
}

func TestMergingSeveralCardsAsksOnceThenDoesEach(t *testing.T) {
	squash := gh.RepoSettings{Method: "SQUASH"}
	for _, k := range []string{"y", "n"} {
		m, cards := prCards(4)
		eng := &fakeMerger{plans: map[string]engine.MergePlan{
			cards[0].ID: {Number: 11, Action: gh.MergeNow, Settings: squash},
			cards[1].ID: {Number: 12, Action: gh.MergeNow, Settings: squash},
			cards[2].ID: {Number: 13, Action: gh.MergeApprove},
			cards[3].ID: {Number: 14, Action: gh.MergeAuto, Settings: squash},
		}}
		m = planned(t, m, eng, cards)
		want := "Merge PRs #11, #12 (squash), auto merge PR #14 (squash) and approve PR #13? (y/N)"
		if m.mode != modeConfirm || m.confirmText != want || len(m.busy) != 0 {
			t.Fatalf("mode %v, prompt %q, busy %v; want %q", m.mode, m.confirmText, m.busy, want)
		}
		m, cmd := update(m, key(k))
		if k == "n" {
			if cmd != nil || len(eng.merged) != 0 {
				t.Errorf("n merged %v", eng.merged)
			}
			continue
		}
		m = runAll(m, cmd)
		if len(eng.merged) != 4 || m.flash != "Handled the PRs of 4 cards" {
			t.Errorf("merged %v, flash %q", eng.merged, m.flash)
		}
	}
}

func TestMergingSeveralCardsNamesThoseThatCannotBeMerged(t *testing.T) {
	m, cards := prCards(3)
	m.busy[cards[2].ID] = op{label: "committing"}
	eng := &fakeMerger{
		plan:     engine.MergePlan{Number: 11, Action: gh.MergeApprove},
		planErrs: map[string]error{cards[1].ID: errors.New("PR #12 can't be merged: it is a draft")},
	}
	m = planned(t, m, eng, cards)
	want := "Approve PR #11? card #2: PR #12 can't be merged: it is a draft; 1 busy, skipped. (y/N)"
	if m.confirmText != want {
		t.Fatalf("prompt %q, want %q", m.confirmText, want)
	}
	m = runAll(m, m.confirmAction(&m))
	if len(eng.merged) != 1 || m.flash != "Approved PR #11" {
		t.Errorf("merged %v, flash %q", eng.merged, m.flash)
	}
}

func TestMergingSeveralCardsThatAllFailSaysWhyWithoutAsking(t *testing.T) {
	m, cards := prCards(2)
	eng := &fakeMerger{planErr: errors.New("it has merge conflicts")}
	m = planned(t, m, eng, cards)
	want := "Nothing to merge or approve; card #1: it has merge conflicts; card #2: it has merge conflicts"
	if m.mode == modeConfirm || m.flash != want {
		t.Errorf("mode %v, flash %q; want %q", m.mode, m.flash, want)
	}
}

func TestABatchMergeReportsEachFailure(t *testing.T) {
	m, cards := prCards(2)
	eng := &fakeMerger{plan: engine.MergePlan{Number: 11, Action: gh.MergeNow}, mergeErr: errors.New("head changed")}
	m = planned(t, m, eng, cards)
	m = runAll(m, m.confirmAction(&m))
	if want := "Merging the PRs of 0 cards; 2 failed: #1: head changed (also #2)"; m.flash != want {
		t.Errorf("flash %q, want %q", m.flash, want)
	}
}

func TestAPromptAlreadyOpenFlashesWhyCardsCannotBeMerged(t *testing.T) {
	for name, tc := range map[string]struct {
		errs map[string]error
		want string
	}{
		"every plan worked": {nil, "Answer the open question first, then try again"},
		"one plan failed":   {map[string]error{"c0-t1": errors.New("it is a draft")}, "Answer the open question first, then try again; card #2: it is a draft"},
	} {
		t.Run(name, func(t *testing.T) {
			m, cards := prCards(2)
			m.mode, m.confirmText = modeConfirm, "Delete? (y/N)"
			eng := &fakeMerger{plan: engine.MergePlan{Number: 11, Action: gh.MergeNow}, planErrs: tc.errs}
			m = planned(t, m, eng, cards)
			if m.confirmText != "Delete? (y/N)" || m.flash != tc.want || len(m.busy) != 0 {
				t.Errorf("prompt %q, flash %q, busy %v; want flash %q", m.confirmText, m.flash, m.busy, tc.want)
			}
		})
	}
}

func TestMarkedCardsAFilterHidesAreLeftOutOfAMerge(t *testing.T) {
	m, cards := prCards(3)
	cards[2].Title = "other"
	for _, c := range cards {
		m.setMarked(c.ID, true)
	}
	m.filter = "task"
	m, cmd := update(m, key(mergeKey))
	if cmd == nil {
		t.Fatal("no command")
	}
	if _, busy := m.busy[cards[2].ID]; busy || len(m.busy) != 2 {
		t.Fatalf("busy %v, want only the two shown cards checked", m.busy)
	}
	m.busy = map[string]op{}
	eng := &fakeMerger{plan: engine.MergePlan{Number: 11, Action: gh.MergeApprove}}
	m, _ = update(m, planMerges(eng, m.busy, cards[:1], 2)())
	if want := "Approve PR #11? 2 cards hidden, left out. (y/N)"; m.confirmText != want {
		t.Errorf("prompt %q, want %q", m.confirmText, want)
	}
}

func TestLatePlansLeaveANewerOpsBusyMarkAlone(t *testing.T) {
	m, cards := prCards(2)
	eng := &fakeMerger{plan: engine.MergePlan{Number: 11, Action: gh.MergeNow}}
	msg := planMerges(eng, m.busy, cards, 0)().(mergePlansMsg)
	m.busy[cards[0].ID] = op{label: "committing", at: msg.at.Add(time.Second)}
	m, _ = update(m, msg)
	if m.busy[cards[0].ID].label != "committing" {
		t.Errorf("busy %v, want the newer op kept", m.busy)
	}
	if _, busy := m.busy[cards[1].ID]; busy {
		t.Error("the planned card is still busy")
	}
}

func TestABatchAcrossReposNamesEachPRsRepo(t *testing.T) {
	m, cards := prCards(2)
	eng := &fakeMerger{plans: map[string]engine.MergePlan{
		cards[0].ID: {Number: 11, URL: "https://github.com/o/a/pull/11", Action: gh.MergeApprove},
		cards[1].ID: {Number: 11, URL: "https://github.com/o/b/pull/11", Action: gh.MergeApprove},
	}}
	m = planned(t, m, eng, cards)
	if want := "Approve PRs o/a#11, o/b#11? (y/N)"; m.confirmText != want {
		t.Errorf("prompt %q, want %q", m.confirmText, want)
	}
}

func TestACardGoneBeforeTheAnswerIsStillTriedSoItsErrorShows(t *testing.T) {
	m, cards := prCards(3)
	eng := &fakeMerger{plan: engine.MergePlan{Number: 11, Action: gh.MergeApprove}}
	m = planned(t, m, eng, cards)
	m.snap.Tasks = m.snap.Tasks[:2]
	m = runAll(m, m.confirmAction(&m))
	if len(eng.merged) != 3 {
		t.Errorf("merged %d plans, want all 3 tried", len(eng.merged))
	}
}

func TestAHeldYCannotAnswerTheBatchMergePrompt(t *testing.T) {
	m, cards := prCards(2)
	eng := &fakeMerger{plan: engine.MergePlan{Number: 11, Action: gh.MergeNow}}
	m = planned(t, m, eng, cards)
	if _, cmd := update(m, key("Y")); cmd != nil || len(eng.merged) != 0 {
		t.Errorf("Y answered the batch merge prompt: merged %v", eng.merged)
	}
}

func TestTheMergeKeyActsOnALoneMarkedCardNotTheCursor(t *testing.T) {
	m, cards := prCards(2)
	m.setMarked(cards[1].ID, true)
	m, _ = update(m, key(mergeKey))
	if _, ok := m.busy[cards[1].ID]; !ok || len(m.busy) != 1 {
		t.Errorf("busy %v, want only the marked card", m.busy)
	}
}

func TestABatchMergeNamesTheMethodOnlyWhenItsPRsShareOne(t *testing.T) {
	m, cards := prCards(2)
	eng := &fakeMerger{plans: map[string]engine.MergePlan{
		cards[0].ID: {Number: 11, Action: gh.MergeNow, Settings: gh.RepoSettings{Method: "SQUASH"}},
		cards[1].ID: {Number: 12, Action: gh.MergeNow, Settings: gh.RepoSettings{Method: "REBASE"}},
	}}
	m = planned(t, m, eng, cards)
	if want := "Merge PRs #11, #12? (y/N)"; m.confirmText != want {
		t.Errorf("prompt %q, want %q", m.confirmText, want)
	}
}

func TestABatchOfOneActionReportsItByName(t *testing.T) {
	m, cards := prCards(2)
	eng := &fakeMerger{plan: engine.MergePlan{Number: 11, Action: gh.MergeApprove}}
	m = planned(t, m, eng, cards)
	m = runAll(m, m.confirmAction(&m))
	if want := "Approved the PRs of 2 cards"; m.flash != want {
		t.Errorf("flash %q, want %q", m.flash, want)
	}
}

func TestAKeyJustBeforeTheBatchMergePromptOpensDoesNotAnswerIt(t *testing.T) {
	confirmGrace = time.Hour
	t.Cleanup(func() { confirmGrace = 0 })
	m, cards := prCards(2)
	eng := &fakeMerger{plan: engine.MergePlan{Number: 11, Action: gh.MergeNow}}
	m = planned(t, m, eng, cards)
	m, cmd := update(m, key("y"))
	if cmd != nil || m.mode != modeConfirm || len(eng.merged) != 0 {
		t.Fatalf("y right after the batch prompt opened: mode %v, merged %v", m.mode, eng.merged)
	}
	m.confirmShown = time.Now().Add(-2 * time.Hour)
	if _, cmd := update(m, key("y")); cmd == nil {
		t.Error("y after the grace period did not answer the batch prompt")
	}
}

func TestAPlansNoteIsShownBeforeAsking(t *testing.T) {
	note := "PR #11 has new commits since your last review"
	m := testModel(120, 40, 1, 1)
	eng := &fakeMerger{plan: engine.MergePlan{Number: 11, Action: gh.MergeApprove, Note: note}}
	m, _ = archived(t, m, mergeCard(eng, m.busy, "c0-t0"))
	if want := "Approve PR #11? " + note + ". (y/N)"; m.confirmText != want {
		t.Errorf("prompt %q, want %q", m.confirmText, want)
	}

	m, cards := prCards(2)
	eng.plans = map[string]engine.MergePlan{cards[1].ID: {Number: 12, Action: gh.MergeApprove}}
	m = planned(t, m, eng, cards)
	if want := "Approve PRs #11, #12? " + note + ". (y/N)"; m.confirmText != want {
		t.Errorf("batch prompt %q, want %q", m.confirmText, want)
	}
}
