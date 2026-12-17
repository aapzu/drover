package gh

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestMergeActionPicksWhatMergingWouldDo(t *testing.T) {
	for name, tc := range map[string]struct {
		pr          PR
		autoAllowed bool
		queue       bool
		want        MergeAction
		reason      string
	}{
		"a clean PR merges now":                                           {pr: PR{State: "OPEN", MergeStateStatus: "CLEAN"}, want: MergeNow},
		"a clean PR joins the merge queue":                                {pr: PR{State: "OPEN", MergeStateStatus: "CLEAN"}, queue: true, want: MergeEnqueue},
		"failing optional checks join the merge queue":                    {pr: PR{State: "OPEN", MergeStateStatus: "UNSTABLE"}, queue: true, want: MergeEnqueue},
		"a blocked PR auto merges even with a merge queue":                {pr: PR{State: "OPEN", MergeStateStatus: "BLOCKED"}, autoAllowed: true, queue: true, want: MergeAuto},
		"a PR with hooks merges now":                                      {pr: PR{State: "OPEN", MergeStateStatus: "HAS_HOOKS"}, want: MergeNow},
		"failing optional checks still merge":                             {pr: PR{State: "OPEN", MergeStateStatus: "UNSTABLE"}, want: MergeNow},
		"a blocked PR auto merges":                                        {pr: PR{State: "OPEN", MergeStateStatus: "BLOCKED"}, autoAllowed: true, want: MergeAuto},
		"a PR behind its base must be updated":                            {pr: PR{State: "OPEN", MergeStateStatus: "BEHIND"}, autoAllowed: true, reason: "behind its base"},
		"a blocked PR without auto merge":                                 {pr: PR{State: "OPEN", MergeStateStatus: "BLOCKED"}, reason: "auto-merge is off"},
		"auto merge on offers to cancel it":                               {pr: PR{State: "OPEN", MergeStateStatus: "BLOCKED", AutoMergeRequest: &struct{}{}}, autoAllowed: true, want: MergeCancelAuto},
		"auto merge on is cancelled even if the repo no longer allows it": {pr: PR{State: "OPEN", MergeStateStatus: "BLOCKED", AutoMergeRequest: &struct{}{}}, want: MergeCancelAuto},
		"conflicts":                           {pr: PR{State: "OPEN", MergeStateStatus: "DIRTY"}, autoAllowed: true, reason: "merge conflicts"},
		"a draft":                             {pr: PR{State: "OPEN", IsDraft: true, MergeStateStatus: "CLEAN"}, reason: "draft"},
		"a merged PR":                         {pr: PR{State: "MERGED", MergeStateStatus: "CLEAN"}, reason: "merged"},
		"a closed PR":                         {pr: PR{State: "CLOSED"}, reason: "closed"},
		"a status GitHub hasn't computed yet": {pr: PR{State: "OPEN", MergeStateStatus: "UNKNOWN"}, reason: "hasn't worked out"},
		"a PR gh gave no status for":          {pr: PR{State: "OPEN"}, reason: "hasn't worked out"},
	} {
		t.Run(name, func(t *testing.T) {
			got, reason := tc.pr.MergeAction(tc.autoAllowed, tc.queue)
			if got != tc.want || !strings.Contains(reason, tc.reason) {
				t.Errorf("MergeAction = %q, %q; want %q, a reason containing %q", got, reason, tc.want, tc.reason)
			}
		})
	}
}

func TestRepoSettingsNameTheDefaultMergeMethod(t *testing.T) {
	for method, want := range map[string]string{"SQUASH": "squash", "REBASE": "rebase", "MERGE": "merge", "": "merge"} {
		s := RepoSettings{Method: method}
		if got := s.MethodName(); got != want || s.Flag() != "--"+want {
			t.Errorf("%q: MethodName %q, Flag %q; want %q", method, got, s.Flag(), want)
		}
	}
}

func TestEachActionReadsAsAHintPromptAndReport(t *testing.T) {
	for a, want := range map[MergeAction][4]string{
		MergeNow:        {"merge", "merging", "Merge PR #7 (squash)? (y/N)", "Merging PR #7"},
		MergeAuto:       {"auto merge", "enabling auto merge", "Auto merge PR #7 (squash) once its requirements are met? (y/N)", "PR #7 merges once its requirements are met"},
		MergeCancelAuto: {"cancel auto merge", "cancelling auto merge", "Cancel auto merge on PR #7? (y/N)", "Cancelled auto merge on PR #7"},
		MergeEnqueue:    {"add to merge queue", "queueing", "Add PR #7 to the merge queue? (y/N)", "Added PR #7 to the merge queue"},
	} {
		got := [4]string{a.Label(), a.Busy(), a.Prompt(7, "squash"), a.Done(7)}
		if got != want {
			t.Errorf("%q reads %q, want %q", a, got, want)
		}
	}
	if got := MergeAction("").Label(); got != "" {
		t.Errorf("no action has the label %q", got)
	}
}

func TestRepoMergeSettingsAsksGraphQLAndParsesTheAnswer(t *testing.T) {
	dir := t.TempDir()
	args := filepath.Join(dir, "args")
	fakeGh(t, `echo "$@" > "$FAKE_ARGS"
echo '{"autoMergeAllowed":true,"viewerDefaultMergeMethod":"SQUASH"}'`)
	t.Setenv("FAKE_ARGS", args)
	got, err := RepoMergeSettings(dir, "https://ghe.example.com/acme/widgets/pull/42")
	if err != nil || got != (RepoSettings{AutoMerge: true, Method: "SQUASH"}) {
		t.Fatalf("settings %+v, %v", got, err)
	}
	argv, _ := os.ReadFile(args)
	for _, want := range []string{"api graphql", "--hostname ghe.example.com", "o=acme", "r=widgets", "autoMergeAllowed", "viewerDefaultMergeMethod"} {
		if !strings.Contains(string(argv), want) {
			t.Errorf("gh was run with %q, which lacks %q", argv, want)
		}
	}
	if _, err := RepoMergeSettings(dir, "https://github.com/acme/widgets/pull/42/files"); err == nil {
		t.Error("a URL that isn't a pull request should be an error")
	}
}

func TestMergeRunsGhPrMergeWithTheRightFlags(t *testing.T) {
	const url = "https://github.com/acme/widgets/pull/42"
	squash := RepoSettings{Method: "SQUASH"}
	for name, tc := range map[string]struct {
		action MergeAction
		head   string
		want   []string
	}{
		"merge now":            {MergeNow, "abc", []string{"pr", "merge", url, "--squash", "--match-head-commit", "abc"}},
		"auto merge":           {MergeAuto, "abc", []string{"pr", "merge", url, "--auto", "--squash", "--match-head-commit", "abc"}},
		"cancel auto":          {MergeCancelAuto, "abc", []string{"pr", "merge", url, "--disable-auto"}},
		"cancel needs no head": {MergeCancelAuto, "", []string{"pr", "merge", url, "--disable-auto"}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			args := filepath.Join(dir, "args")
			fakeGh(t, `echo "$@" > "$FAKE_ARGS"`)
			t.Setenv("FAKE_ARGS", args)
			if err := Merge(dir, url, tc.action, squash, tc.head); err != nil {
				t.Fatal(err)
			}
			argv, _ := os.ReadFile(args)
			if got := strings.Fields(string(argv)); !slices.Equal(got, tc.want) {
				t.Errorf("gh was run with %v, want %v", got, tc.want)
			}
		})
	}
}

func TestMergeEnqueuesThroughGraphQL(t *testing.T) {
	dir := t.TempDir()
	args := filepath.Join(dir, "args")
	fakeGh(t, `echo "$@" >> "$FAKE_ARGS"
case "$*" in
*enqueuePullRequest*) echo "$FAKE_ENTRY";;
*) echo PR_kw42;;
esac`)
	t.Setenv("FAKE_ARGS", args)
	t.Setenv("FAKE_ENTRY", "MQE_1")
	if err := Merge(dir, "https://ghe.example.com/acme/widgets/pull/42", MergeEnqueue, RepoSettings{}, "abc"); err != nil {
		t.Fatal(err)
	}
	argv, _ := os.ReadFile(args)
	for _, want := range []string{"n=42", "enqueuePullRequest", "--hostname ghe.example.com", "id=PR_kw42", "sha=abc"} {
		if !strings.Contains(string(argv), want) {
			t.Errorf("gh was run with %q, which lacks %q", argv, want)
		}
	}
	if strings.Contains(string(argv), "pr merge") {
		t.Errorf("gh pr merge was run: %q", argv)
	}
	t.Setenv("FAKE_ENTRY", "null")
	if err := Merge(dir, "https://github.com/acme/widgets/pull/42", MergeEnqueue, RepoSettings{}, "abc"); err == nil || !strings.Contains(err.Error(), "merge queue") {
		t.Errorf("no queue entry should be an error, got %v", err)
	}
}

func TestMergeReportsGhsError(t *testing.T) {
	fakeGh(t, "echo 'Pull request is not mergeable' >&2\nexit 1")
	err := Merge(t.TempDir(), "https://github.com/acme/widgets/pull/42", MergeNow, RepoSettings{}, "abc")
	if err == nil || err.Error() != "gh pr merge: Pull request is not mergeable" {
		t.Errorf("err = %v", err)
	}
	if err := Merge(t.TempDir(), "https://github.com/acme/widgets/pull/42", "", RepoSettings{}, ""); err == nil {
		t.Error("an unknown action should be an error")
	}
}

func TestMergeRefusesToMergeWithoutAHeadCommitToGuardIt(t *testing.T) {
	fakeGh(t, "exit 0")
	for _, a := range []MergeAction{MergeNow, MergeAuto, MergeEnqueue} {
		err := Merge(t.TempDir(), "https://github.com/acme/widgets/pull/42", a, RepoSettings{}, "")
		if err == nil || !strings.Contains(err.Error(), "no head commit") {
			t.Errorf("%q without a head: err = %v", a, err)
		}
	}
}

func TestRepoMergeSettingsRejectsAnAnswerWithoutAMergeMethod(t *testing.T) {
	fakeGh(t, "echo null")
	if _, err := RepoMergeSettings(t.TempDir(), "https://github.com/acme/widgets/pull/42"); err == nil {
		t.Error("an empty repository answer should be an error")
	}
}

func TestEveryActionHasItsWordsAndUnknownOnesHaveNone(t *testing.T) {
	for _, a := range MergeActions {
		text := mergeText[a]
		if text.label == "" || text.busy == "" || text.prompt == "" || text.done == "" || text.verb == "" || text.past == "" {
			t.Errorf("%q has missing text: %+v", a, text)
		}
	}
	for _, a := range []MergeAction{MergeNone, "bogus"} {
		if a.Prompt(7, "squash") != "" || a.Done(7) != "" || a.Label() != "" || a.Busy() != "" || a.Phrase("PR #7", "squash") != "" || a.Past() != "" {
			t.Errorf("%q should read as nothing", a)
		}
	}
}

func TestViewReadsWhatMergingWouldDo(t *testing.T) {
	fakeGh(t, `echo '{"isDraft":true,"mergeStateStatus":"BLOCKED","autoMergeRequest":{"enabledAt":"2026-01-01T00:00:00Z"}}'`)
	pr, err := View(t.TempDir(), "https://github.com/acme/widgets/pull/42")
	if err != nil || !pr.IsDraft || pr.MergeStateStatus != "BLOCKED" || !pr.AutoMergeEnabled() {
		t.Errorf("pr %+v, %v", pr, err)
	}
	fakeGh(t, `echo '{"autoMergeRequest":null}'`)
	if pr, _ := View(t.TempDir(), "https://github.com/acme/widgets/pull/42"); pr.AutoMergeEnabled() {
		t.Error("a null autoMergeRequest means auto-merge is off")
	}
}

func TestAPhraseNamesTheMethodOnlyWhenItMerges(t *testing.T) {
	for a, want := range map[MergeAction]string{
		MergeNow:        "merge PRs #1, #2 (squash)",
		MergeAuto:       "auto merge PRs #1, #2 (squash)",
		MergeCancelAuto: "cancel auto merge on PRs #1, #2",
		MergeApprove:    "approve PRs #1, #2",
		MergeEnqueue:    "queue PRs #1, #2",
	} {
		if got := a.Phrase("PRs #1, #2", "squash"); got != want {
			t.Errorf("%q: %q, want %q", a, got, want)
		}
	}
	if got := MergeNow.Phrase("PR #1", ""); got != "merge PR #1" {
		t.Errorf("without a method: %q", got)
	}
}
