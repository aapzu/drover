package engine

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/aapzu/drover/internal/gh"
)

// mergeGh puts a gh on PATH that answers pr view with view, the repository's
// settings with settings and records every pr merge's arguments in the file it
// returns.
func mergeGh(t *testing.T, view, settings string) string {
	t.Helper()
	merges := filepath.Join(t.TempDir(), "merges")
	pathGh(t, `case "$*" in
*"pr merge"*) echo "$@" >> "`+merges+`";;
*"pr view"*) echo '`+view+`';;
*autoMergeAllowed*) echo '`+settings+`';;
*isInMergeQueue*) echo "${FAKE_QUEUE:-false}";;
esac`)
	return merges
}

const (
	squashAuto = `{"autoMergeAllowed":true,"viewerDefaultMergeMethod":"SQUASH"}`
	squashOnly = `{"autoMergeAllowed":false,"viewerDefaultMergeMethod":"SQUASH"}`
)

func prView(state, status, extra string) string {
	return `{"title":"T","headRefName":"b","state":"` + state + `","headRefOid":"abc","mergeStateStatus":"` + status + `"` + extra + `}`
}

func TestRefreshPRRecordsWhatTheMergeKeyWouldDo(t *testing.T) {
	for name, tc := range map[string]struct {
		view, settings string
		wantAction     gh.MergeAction
		wantAuto       bool
	}{
		"clean":                     {prView("OPEN", "CLEAN", ""), squashOnly, "merge", false},
		"blocked and auto allowed":  {prView("OPEN", "BLOCKED", ""), squashAuto, "auto", false},
		"blocked and auto disabled": {prView("OPEN", "BLOCKED", ""), squashOnly, "", false},
		"auto merge on":             {prView("OPEN", "BLOCKED", `,"autoMergeRequest":{"enabledAt":"2026-01-01T00:00:00Z"}`), squashAuto, "disable-auto", true},
		"conflicts":                 {prView("OPEN", "DIRTY", ""), squashAuto, "", false},
	} {
		t.Run(name, func(t *testing.T) {
			mergeGh(t, tc.view, tc.settings)
			e := boardEngine(t, prFlowBoard)
			card := prCard(e)
			e.refreshPR(card.ID)
			if card.PR.MergeAction != tc.wantAction || card.PR.AutoMerge != tc.wantAuto {
				t.Errorf("MergeAction %q, AutoMerge %v; want %q, %v", card.PR.MergeAction, card.PR.AutoMerge, tc.wantAction, tc.wantAuto)
			}
		})
	}
}

func TestRefreshPRClearsTheMergeActionOnceMerged(t *testing.T) {
	mergeGh(t, prView("MERGED", "CLEAN", ""), squashOnly)
	e := boardEngine(t, prFlowBoard)
	card := prCard(e)
	card.PR.MergeAction, card.PR.AutoMerge = gh.MergeAuto, true
	e.refreshPR(card.ID)
	if card.PR.MergeAction != "" || card.PR.AutoMerge {
		t.Errorf("MergeAction %q, AutoMerge %v after the merge", card.PR.MergeAction, card.PR.AutoMerge)
	}
}

func TestRefreshPRClearsTheMergeActionOnceClosedEvenWithAutoMergeStillRequested(t *testing.T) {
	mergeGh(t, prView("CLOSED", "BLOCKED", `,"autoMergeRequest":{"enabledAt":"2026-01-01T00:00:00Z"}`), squashAuto)
	e := boardEngine(t, prFlowBoard)
	card := prCard(e)
	card.PR.MergeAction, card.PR.AutoMerge = gh.MergeCancelAuto, true
	e.refreshPR(card.ID)
	if card.PR.MergeAction != "" || card.PR.AutoMerge {
		t.Errorf("MergeAction %q, AutoMerge %v after the close", card.PR.MergeAction, card.PR.AutoMerge)
	}
}

func TestRefreshPRKeepsTheLastActionOfABlockedPRWhenTheSettingsCannotBeRead(t *testing.T) {
	pathGh(t, `case "$*" in
*"pr view"*) echo '`+prView("OPEN", "BLOCKED", "")+`';;
*autoMergeAllowed*) echo 'no access' >&2; exit 1;;
*isInMergeQueue*) echo false;;
esac`)
	e := boardEngine(t, prFlowBoard)
	card := prCard(e)
	card.PR.MergeAction = gh.MergeAuto
	e.refreshPR(card.ID)
	if card.PR.MergeAction != gh.MergeAuto {
		t.Errorf("MergeAction = %q, want the last one kept", card.PR.MergeAction)
	}
}

func TestRefreshPRMergesAreNotOfferedForAPRInTheMergeQueue(t *testing.T) {
	mergeGh(t, prView("OPEN", "CLEAN", ""), squashOnly)
	t.Setenv("FAKE_QUEUE", "true")
	e := boardEngine(t, prFlowBoard)
	card := prCard(e)
	card.PR.MergeAction = gh.MergeNow
	e.refreshPR(card.ID)
	if card.PR.MergeAction != "" || !card.PR.InMergeQueue {
		t.Errorf("MergeAction %q, queued %v", card.PR.MergeAction, card.PR.InMergeQueue)
	}
	if _, err := e.PlanMerge(card.ID); err == nil || !strings.Contains(err.Error(), "merge queue") {
		t.Errorf("PlanMerge err = %v, want one about the merge queue", err)
	}
}

func TestRefreshPRLeavesReviewPRsWithoutAMergeAction(t *testing.T) {
	pathGh(t, "case \"$*\" in\n*\"api user\"*) echo me;;\n*\"pr view\"*) echo '"+prView("OPEN", "CLEAN", `,"author":{"login":"them"}`)+"';;\n*isInMergeQueue*) echo false;;\nesac")
	e := boardEngine(t, prFlowBoard)
	card := prCard(e)
	card.PR.Review = true
	card.PR.MergeAction, card.PR.AutoMerge = gh.MergeNow, true
	e.refreshPR(card.ID)
	if card.PR.MergeAction != "" || card.PR.AutoMerge {
		t.Errorf("a PR you review got MergeAction %q, AutoMerge %v", card.PR.MergeAction, card.PR.AutoMerge)
	}
}

func TestPlanMergePicksTheActionFromFreshState(t *testing.T) {
	mergeGh(t, prView("OPEN", "BLOCKED", ""), squashAuto)
	e := boardEngine(t, prFlowBoard)
	card := prCard(e)
	plan, err := e.PlanMerge(card.ID)
	if err != nil || plan.Action != "auto" || plan.Number != 7 || plan.HeadSHA != "abc" || plan.Settings.Flag() != "--squash" {
		t.Errorf("plan %+v, %v; want an auto merge of #7 at abc, squashing", plan, err)
	}
}

func TestPlanMergeSaysWhyThereIsNothingToDo(t *testing.T) {
	for name, tc := range map[string]struct {
		view, settings, want string
		change               func(*Engine)
	}{
		"conflicts":                  {view: prView("OPEN", "DIRTY", ""), settings: squashAuto, want: "merge conflicts"},
		"a draft":                    {view: prView("OPEN", "CLEAN", `,"isDraft":true`), settings: squashAuto, want: "draft"},
		"pending without auto merge": {view: prView("OPEN", "BLOCKED", ""), settings: squashOnly, want: "auto-merge is off"},
		"a review card": {view: prView("OPEN", "CLEAN", ""), settings: squashAuto, want: "reviews a pull request",
			change: func(e *Engine) { e.state.Tasks[0].PR.Review = true }},
		"no PR": {view: prView("OPEN", "CLEAN", ""), settings: squashAuto, want: "no pull request",
			change: func(e *Engine) { e.state.Tasks[0].PR = nil }},
	} {
		t.Run(name, func(t *testing.T) {
			mergeGh(t, tc.view, tc.settings)
			e := boardEngine(t, prFlowBoard)
			card := prCard(e)
			if tc.change != nil {
				tc.change(e)
			}
			if _, err := e.PlanMerge(card.ID); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want one containing %q", err, tc.want)
			}
		})
	}
	e := boardEngine(t, prFlowBoard)
	if _, err := e.PlanMerge("nope"); err == nil {
		t.Error("an unknown card should be an error")
	}
}

func TestMergePRMergesLogsAndMovesTheCardOn(t *testing.T) {
	mergeGh(t, prView("OPEN", "CLEAN", ""), squashOnly)
	e := boardEngine(t, prFlowBoard)
	card := prCard(e)
	plan, err := e.PlanMerge(card.ID)
	if err != nil {
		t.Fatal(err)
	}
	merges := mergeGh(t, prView("MERGED", "CLEAN", `,"mergeCommit":{"oid":"def"}`), squashOnly)
	if err := e.MergePR(card.ID, plan); err != nil {
		t.Fatal(err)
	}
	argv, _ := os.ReadFile(merges)
	if got := strings.TrimSpace(string(argv)); !strings.Contains(got, "pr merge https://github.com/o/r/pull/7 --squash --match-head-commit abc") {
		t.Errorf("gh ran %q", got)
	}
	if !hasLog(card, "Merging PR #7") {
		t.Errorf("log = %v", card.Log)
	}
	if card.PR.State != "MERGED" || card.ColumnID != "done" {
		t.Errorf("state %q in %q, want the card refreshed and moved to done", card.PR.State, card.ColumnID)
	}
}

func TestMergePRReportsAFailedMergeAndLeavesTheCard(t *testing.T) {
	pathGh(t, "echo 'Pull request is not mergeable' >&2\nexit 1")
	e := boardEngine(t, prFlowBoard)
	card := prCard(e)
	err := e.MergePR(card.ID, MergePlan{Number: 7, URL: card.PR.URL, HeadSHA: "abc", Action: gh.MergeNow})
	if err == nil || !strings.Contains(err.Error(), "not mergeable") || card.ColumnID != "review" || hasLog(card, "Merging") {
		t.Errorf("err %v, column %q, log %v", err, card.ColumnID, card.Log)
	}
}

func TestMergeSettingsAreLookedUpOncePerRepository(t *testing.T) {
	calls := filepath.Join(t.TempDir(), "calls")
	pathGh(t, `echo x >> "`+calls+`"
echo '`+squashAuto+`'`)
	e := boardEngine(t, prFlowBoard)
	for _, url := range []string{"https://github.com/o/r/pull/1", "https://github.com/o/r/pull/2", "https://github.com/o/other/pull/3"} {
		if s, err := e.repoMergeSettings(url); err != nil || !s.AutoMerge {
			t.Fatalf("%s: %+v, %v", url, s, err)
		}
	}
	if got, _ := os.ReadFile(calls); strings.Count(string(got), "x") != 2 {
		t.Errorf("gh ran %d times for two repositories", strings.Count(string(got), "x"))
	}
}

func TestMergeSettingsFailuresAreRememberedBriefly(t *testing.T) {
	calls := filepath.Join(t.TempDir(), "calls")
	pathGh(t, `echo x >> "`+calls+`"
echo 'no access' >&2
exit 1`)
	e := boardEngine(t, prFlowBoard)
	const url = "https://github.com/o/r/pull/1"
	for range 3 {
		if _, err := e.repoMergeSettings(url); err == nil {
			t.Fatal("a failed lookup was reported as success")
		}
	}
	if got, _ := os.ReadFile(calls); strings.Count(string(got), "x") != 1 {
		t.Errorf("gh ran %d times for repeated failures", strings.Count(string(got), "x"))
	}
	if _, err := e.repoMergeSettings("https://github.com/o/r/pull/1/files"); err == nil {
		t.Error("a URL that isn't a pull request should be an error")
	}
}

func TestMergePRRefreshesTheCardToShowAutoMergeComingOnAndOff(t *testing.T) {
	const autoOn = `,"autoMergeRequest":{"enabledAt":"2026-01-01T00:00:00Z"}`
	for name, tc := range map[string]struct {
		action     gh.MergeAction
		after      string
		wantAuto   bool
		wantAction gh.MergeAction
		wantLog    string
	}{
		"turned on":  {gh.MergeAuto, prView("OPEN", "BLOCKED", autoOn), true, gh.MergeCancelAuto, "PR #7 merges once its requirements are met"},
		"turned off": {gh.MergeCancelAuto, prView("OPEN", "BLOCKED", ""), false, gh.MergeAuto, "Cancelled auto merge on PR #7"},
	} {
		t.Run(name, func(t *testing.T) {
			merges := mergeGh(t, tc.after, squashAuto)
			e := boardEngine(t, prFlowBoard)
			card := prCard(e)
			plan := MergePlan{Number: 7, URL: card.PR.URL, HeadSHA: "abc", Action: tc.action, Settings: gh.RepoSettings{AutoMerge: true, Method: "SQUASH"}}
			if err := e.MergePR(card.ID, plan); err != nil {
				t.Fatal(err)
			}
			if card.PR.AutoMerge != tc.wantAuto || card.PR.MergeAction != tc.wantAction || !hasLog(card, tc.wantLog) {
				t.Errorf("AutoMerge %v, MergeAction %q, log %v", card.PR.AutoMerge, card.PR.MergeAction, card.Log)
			}
			if got, _ := os.ReadFile(merges); len(got) == 0 {
				t.Error("gh pr merge was not run")
			}
		})
	}
}

func TestMergePRRefusesAPlanThatIsNotForTheCardsPR(t *testing.T) {
	merges := mergeGh(t, prView("OPEN", "CLEAN", ""), squashOnly)
	e := boardEngine(t, prFlowBoard)
	card := prCard(e)
	for name, plan := range map[string]MergePlan{
		"an empty plan": {},
		"another PR":    {Number: 9, URL: "https://github.com/o/r/pull/9", HeadSHA: "abc", Action: gh.MergeNow},
		"no action":     {Number: 7, URL: card.PR.URL, HeadSHA: "abc"},
	} {
		if err := e.MergePR(card.ID, plan); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if err := e.MergePR("nope", MergePlan{URL: card.PR.URL, Action: gh.MergeNow}); err == nil {
		t.Error("an unknown card: no error")
	}
	if got, _ := os.ReadFile(merges); len(got) != 0 {
		t.Errorf("gh pr merge ran: %q", got)
	}
}

func TestMergeSettingsAreLookedUpOnceWhenManyPRsAskAtOnce(t *testing.T) {
	calls := filepath.Join(t.TempDir(), "calls")
	pathGh(t, `echo x >> "`+calls+`"
echo '`+squashAuto+`'`)
	e := boardEngine(t, prFlowBoard)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := e.repoMergeSettings("https://github.com/o/r/pull/1"); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if got, _ := os.ReadFile(calls); strings.Count(string(got), "x") != 1 {
		t.Errorf("gh ran %d times", strings.Count(string(got), "x"))
	}
}
