package engine

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aapzu/drover/internal/gh"
	"github.com/aapzu/drover/internal/store"
)

// mergeGh puts a gh on PATH that answers pr view with view, the repository's
// settings with settings and records every pr merge's arguments in the file it
// returns.
func mergeGh(t *testing.T, view, settings string) string {
	t.Helper()
	merges := filepath.Join(t.TempDir(), "merges")
	pathGh(t, `case "$*" in
*"pr merge"*) echo "$@" >> "`+merges+`";;
*enqueuePullRequest*) echo "$@" >> "`+merges+`"; echo MQE_1;;
*"{id}}}"*) echo PR_kw7;;
*"pr view"*) echo '`+view+`';;
*autoMergeAllowed*) echo '`+settings+`';;
*isInMergeQueue*) echo '{"isInMergeQueue":'"${FAKE_QUEUE:-false}"',"isMergeQueueEnabled":'"${FAKE_QUEUE_ON:-false}"'}';;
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

func TestRefreshPROffersTheMergeQueueOnABranchThatHasOne(t *testing.T) {
	mergeGh(t, prView("OPEN", "UNSTABLE", ""), squashOnly)
	t.Setenv("FAKE_QUEUE_ON", "true")
	e := boardEngine(t, prFlowBoard)
	card := prCard(e)
	e.refreshPR(card.ID)
	if card.PR.MergeAction != gh.MergeEnqueue || card.PR.InMergeQueue {
		t.Errorf("MergeAction %q, queued %v; want an offer to queue it", card.PR.MergeAction, card.PR.InMergeQueue)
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
*isInMergeQueue*) echo '{"isInMergeQueue":false,"isMergeQueueEnabled":false}';;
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

func TestRefreshPROffersToApproveAReviewPRUntilYouApproveItsHead(t *testing.T) {
	for name, tc := range map[string]struct {
		reviews string
		want    gh.MergeAction
	}{
		"unreviewed":        {"", gh.MergeApprove},
		"approved earlier":  {`,"latestReviews":[{"author":{"login":"me"},"state":"APPROVED","submittedAt":"2026-01-01T00:00:00Z","commit":{"oid":"old"}}]`, gh.MergeApprove},
		"approved its head": {approvedByMe, gh.MergeNone},
	} {
		t.Run(name, func(t *testing.T) {
			approveGh(t, prView("OPEN", "CLEAN", `,"author":{"login":"them"}`+tc.reviews))
			e := boardEngine(t, prFlowBoard)
			card := reviewPRCard(e)
			card.PR.AutoMerge = true
			e.refreshPR(card.ID)
			if card.PR.MergeAction != tc.want || card.PR.AutoMerge {
				t.Errorf("MergeAction %q, AutoMerge %v; want %q", card.PR.MergeAction, card.PR.AutoMerge, tc.want)
			}
		})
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

func TestMergePRAddsToTheMergeQueueInsteadOfRunningGhPrMerge(t *testing.T) {
	merges := mergeGh(t, prView("OPEN", "CLEAN", ""), squashOnly)
	t.Setenv("FAKE_QUEUE_ON", "true")
	e := boardEngine(t, prFlowBoard)
	card := prCard(e)
	plan, err := e.PlanMerge(card.ID)
	if err != nil || plan.Action != gh.MergeEnqueue {
		t.Fatalf("plan %+v, %v; want to queue it", plan, err)
	}
	if err := e.MergePR(card.ID, plan); err != nil {
		t.Fatal(err)
	}
	argv, _ := os.ReadFile(merges)
	if got := strings.TrimSpace(string(argv)); !strings.Contains(got, "enqueuePullRequest") || !strings.Contains(got, "sha=abc") || strings.Contains(got, "pr merge") {
		t.Errorf("gh ran %q", got)
	}
	if !hasLog(card, "Added PR #7 to the merge queue") {
		t.Errorf("log = %v", card.Log)
	}
}

func TestPlanMergeStillMergesWhenTheMergeQueueCannotBeRead(t *testing.T) {
	pathGh(t, `case "$*" in
*"pr view"*) echo '`+prView("OPEN", "CLEAN", "")+`';;
*autoMergeAllowed*) echo '`+squashOnly+`';;
*isInMergeQueue*) echo "Field 'isMergeQueueEnabled' doesn't exist" >&2; exit 1;;
esac`)
	e := boardEngine(t, prFlowBoard)
	if plan, err := e.PlanMerge(prCard(e).ID); err != nil || plan.Action != gh.MergeNow {
		t.Errorf("plan %+v, %v; want a plain merge", plan, err)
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

// approveGh puts a gh on PATH that answers pr view with view, the signed-in
// user with "me", and records every approval's arguments in the file it returns.
func approveGh(t *testing.T, view string) string {
	t.Helper()
	approvals := filepath.Join(t.TempDir(), "approvals")
	pathGh(t, `case "$*" in
*"/reviews"*) echo "$@" >> "`+approvals+`";;
*"pr view"*) echo '`+view+`';;
*"api user"*) echo me;;
esac`)
	return approvals
}

func reviewPRCard(e *Engine) *store.Task {
	card := prCard(e)
	card.PR.Review = true
	return card
}

const approvedByMe = `,"latestReviews":[{"author":{"login":"me"},"state":"APPROVED","submittedAt":"2026-01-01T00:00:00Z","commit":{"oid":"abc"}}]`

func TestPlanMergeApprovesAReviewPRAtItsHead(t *testing.T) {
	approveGh(t, prView("OPEN", "BLOCKED", ""))
	e := boardEngine(t, prFlowBoard)
	card := reviewPRCard(e)
	plan, err := e.PlanMerge(card.ID)
	if err != nil || plan.Action != gh.MergeApprove || plan.Number != 7 || plan.HeadSHA != "abc" {
		t.Errorf("plan %+v, %v; want approving #7 at abc", plan, err)
	}
}

func TestPlanMergeSaysWhyAReviewPRCannotBeApproved(t *testing.T) {
	for name, tc := range map[string]struct{ view, want string }{
		"closed":           {prView("CLOSED", "CLEAN", ""), "PR #7 can't be approved: it is closed"},
		"approved at head": {prView("OPEN", "CLEAN", approvedByMe), "PR #7 can't be approved: you already approved it"},
	} {
		t.Run(name, func(t *testing.T) {
			approveGh(t, tc.view)
			e := boardEngine(t, prFlowBoard)
			card := reviewPRCard(e)
			if _, err := e.PlanMerge(card.ID); err == nil || err.Error() != tc.want {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestPlanMergeWontApproveCommitsYouHaveNotSeen(t *testing.T) {
	for name, tc := range map[string]struct{ reviewed, shown, want string }{
		"pushed since your review":      {"old", "", "PR #7 has new commits since you reviewed it"},
		"pushed since the board's view": {"", "old", "PR #7 has new commits since the board last showed it"},
	} {
		t.Run(name, func(t *testing.T) {
			approveGh(t, prView("OPEN", "CLEAN", ""))
			e := boardEngine(t, prFlowBoard)
			card := reviewPRCard(e)
			card.PR.ReviewedSHA, card.PR.HeadSHA = tc.reviewed, tc.shown
			if _, err := e.PlanMerge(card.ID); err == nil || err.Error() != tc.want {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
	approveGh(t, prView("OPEN", "CLEAN", ""))
	e := boardEngine(t, prFlowBoard)
	card := reviewPRCard(e)
	card.PR.ReviewedSHA, card.PR.HeadSHA = "abc", "abc"
	if plan, err := e.PlanMerge(card.ID); err != nil || plan.HeadSHA != "abc" || plan.Note != "" {
		t.Errorf("plan %+v, %v; want approving the reviewed head", plan, err)
	}
}

func TestPlanMergeApprovesAPushAfterYourReviewWithANote(t *testing.T) {
	approveGh(t, prView("OPEN", "CLEAN", ""))
	e := boardEngine(t, prFlowBoard)
	card := reviewPRCard(e)
	card.PR.ReviewedSHA, card.PR.HeadSHA = "old", "abc"
	card.PR.MyReview, card.PR.MyReviewAt = "CHANGES_REQUESTED", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	plan, err := e.PlanMerge(card.ID)
	if err != nil || plan.Action != gh.MergeApprove || plan.HeadSHA != "abc" || plan.Note != "PR #7 has new commits since your last review" {
		t.Errorf("plan %+v, %v; want approving abc with a note", plan, err)
	}
}

func TestMergePRApprovesAReviewPRsHeadLogsAndRefreshes(t *testing.T) {
	approvals := approveGh(t, prView("OPEN", "CLEAN", approvedByMe))
	e := boardEngine(t, prFlowBoard)
	card := reviewPRCard(e)
	if err := e.MergePR(card.ID, MergePlan{Number: 7, URL: card.PR.URL, HeadSHA: "abc", Action: gh.MergeApprove}); err != nil {
		t.Fatal(err)
	}
	argv, _ := os.ReadFile(approvals)
	if got := strings.TrimSpace(string(argv)); got != "api --hostname github.com -X POST repos/o/r/pulls/7/reviews -f event=APPROVE -f commit_id=abc" {
		t.Errorf("gh ran %q", got)
	}
	if !hasLog(card, "Approved PR #7") || card.PR.MyReview != "APPROVED" || card.PR.ReviewedSHA != "abc" || card.PR.MergeAction != gh.MergeNone {
		t.Errorf("log %v, MyReview %q at %q, action %q", card.Log, card.PR.MyReview, card.PR.ReviewedSHA, card.PR.MergeAction)
	}
}

func TestMergePRReportsAFailedApprovalAndRefreshes(t *testing.T) {
	pathGh(t, `case "$*" in
*"/reviews"*) echo 'Can not approve your own pull request' >&2; exit 1;;
*"pr view"*) echo '`+prView("OPEN", "CLEAN", "")+`';;
*"api user"*) echo me;;
esac`)
	e := boardEngine(t, prFlowBoard)
	card := reviewPRCard(e)
	err := e.MergePR(card.ID, MergePlan{Number: 7, URL: card.PR.URL, HeadSHA: "abc", Action: gh.MergeApprove})
	if err == nil || !strings.Contains(err.Error(), "Can not approve") || hasLog(card, "Approved") || card.PR.HeadSHA != "abc" {
		t.Errorf("err %v, log %v, head %q; want the error and the card refreshed", err, card.Log, card.PR.HeadSHA)
	}
	if !hasLog(card, "Couldn't approve PR #7: gh api: Can not approve your own pull request") {
		t.Errorf("log = %v, want the failure logged", card.Log)
	}
}
