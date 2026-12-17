package gh

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func at(s string) time.Time {
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return v
}

func TestChangesRequestedAtIsTheNewestChangesRequestedReview(t *testing.T) {
	pr := PR{LatestReviews: []Review{
		{State: "CHANGES_REQUESTED", SubmittedAt: at("2026-10-01T10:00:00Z")},
		{State: "APPROVED", SubmittedAt: at("2026-10-03T10:00:00Z")},
		{State: "CHANGES_REQUESTED", SubmittedAt: at("2026-10-02T10:00:00Z")},
		{State: "COMMENTED", SubmittedAt: at("2026-10-04T10:00:00Z")},
	}}
	if got := pr.ChangesRequestedAt(); !got.Equal(at("2026-10-02T10:00:00Z")) {
		t.Errorf("ChangesRequestedAt = %v, want the newest changes-requested review", got)
	}
	if got := (PR{}).ChangesRequestedAt(); !got.IsZero() {
		t.Errorf("no reviews: %v", got)
	}
}

func TestReviewedByIsTheLoginsNewestReview(t *testing.T) {
	by := func(login, state, when string) Review {
		return Review{Author: Author{Login: login}, State: state, SubmittedAt: at(when)}
	}
	pr := PR{LatestReviews: []Review{
		by("them", "APPROVED", "2026-10-05T10:00:00Z"),
		by("me", "COMMENTED", "2026-10-01T10:00:00Z"),
		by("me", "CHANGES_REQUESTED", "2026-10-02T10:00:00Z"),
	}}
	if got := pr.ReviewedBy("me"); got.State != "CHANGES_REQUESTED" {
		t.Errorf("ReviewedBy = %+v, want my newest review", got)
	}
	if got := pr.ReviewedBy("nobody"); !got.SubmittedAt.IsZero() {
		t.Errorf("ReviewedBy without a review: %+v", got)
	}
}

func TestMergeOID(t *testing.T) {
	if got := (PR{}).MergeOID(); got != "" {
		t.Errorf("MergeOID without a merge commit = %q", got)
	}
	var merged PR
	merged.MergeCommit = &struct {
		OID string `json:"oid"`
	}{OID: "def"}
	if got := merged.MergeOID(); got != "def" {
		t.Errorf("MergeOID = %q, want def", got)
	}
}

func TestMergeQueueRejectsAnythingButAPullRequestURL(t *testing.T) {
	if _, err := MergeQueue("", "https://github.com/acme/widgets/pull/42/files"); err == nil {
		t.Error("a URL that isn't a pull request should be an error")
	}
}

func TestMergeQueueAsksGraphQLAndReadsTheAnswer(t *testing.T) {
	dir := t.TempDir()
	args := filepath.Join(dir, "args")
	fakeGh(t, `echo "$@" > "$FAKE_ARGS"
cat "$FAKE_OUT"`)
	t.Setenv("FAKE_ARGS", args)
	out := filepath.Join(dir, "out")
	t.Setenv("FAKE_OUT", out)
	for answer, want := range map[string]MergeQueueState{
		`{"isInMergeQueue":true,"isMergeQueueEnabled":true}`:   {Enabled: true, Queued: true},
		`{"isInMergeQueue":false,"isMergeQueueEnabled":true}`:  {Enabled: true},
		`{"isInMergeQueue":false,"isMergeQueueEnabled":false}`: {},
	} {
		os.WriteFile(out, []byte(answer+"\n"), 0o644)
		got, err := MergeQueue(dir, "https://ghe.example.com/acme/widgets/pull/42")
		if err != nil || got != want {
			t.Errorf("answer %q: got %+v, %v", answer, got, err)
		}
	}
	argv, _ := os.ReadFile(args)
	for _, want := range []string{"api graphql", "--hostname ghe.example.com", "o=acme", "r=widgets", "n=42", "isInMergeQueue", "isMergeQueueEnabled"} {
		if !strings.Contains(string(argv), want) {
			t.Errorf("gh was run with %q, which lacks %q", argv, want)
		}
	}
	for _, answer := range []string{"", "null\n", "maybe\n", `{"isInMergeQueue":true}`} {
		os.WriteFile(out, []byte(answer), 0o644)
		if _, err := MergeQueue(dir, "https://github.com/acme/widgets/pull/42"); err == nil {
			t.Errorf("answer %q should be an error", answer)
		}
	}
}

func fakeGh(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestNumber(t *testing.T) {
	for url, want := range map[string]int{
		"https://github.com/acme/widgets/pull/42":       42,
		"https://ghe.example.com/acme/widgets/pull/7":   7,
		"https://github.com/acme/widgets/pull/42/files": 0,
		"https://github.com/acme/widgets/issues/42":     0,
		"https://github.com/acme/widgets/pull/":         0,
		"https://github.com/acme/widgets/pull/42/":      0,
		"https://github.com/acme/widgets/pull/42?x=1":   0,
		"": 0,
	} {
		if got := Number(url); got != want {
			t.Errorf("Number(%q) = %d, want %d", url, got, want)
		}
	}
}

func TestViewParsesThePullRequest(t *testing.T) {
	fakeGh(t, `echo '{"title":"Fix it","headRefName":"fix","baseRefName":"main","state":"MERGED","reviewDecision":"APPROVED","headRefOid":"abc","mergeable":"CONFLICTING","mergeCommit":{"oid":"def"},"author":{"login":"me"},"latestReviews":[{"author":{"login":"them"},"state":"APPROVED"}]}'`)
	pr, err := View(t.TempDir(), "https://github.com/acme/widgets/pull/1")
	if err != nil {
		t.Fatal(err)
	}
	if pr.Title != "Fix it" || pr.Branch != "fix" || pr.Base != "main" || pr.State != "MERGED" || pr.HeadSHA != "abc" || pr.Mergeable != "CONFLICTING" || pr.MergeOID() != "def" || pr.Author.Login != "me" || len(pr.LatestReviews) != 1 {
		t.Errorf("View = %+v", pr)
	}
}

func TestViewOfAnOpenPullRequestHasNoMergeCommitOrReviews(t *testing.T) {
	fakeGh(t, `echo '{"title":"Wip","headRefName":"wip","state":"OPEN","reviewDecision":"","headRefOid":"abc","mergeCommit":null,"author":{"login":"me"}}'`)
	pr, err := View(t.TempDir(), "https://github.com/acme/widgets/pull/2")
	if err != nil {
		t.Fatal(err)
	}
	if pr.MergeOID() != "" || len(pr.LatestReviews) != 0 || !pr.ChangesRequestedAt().IsZero() {
		t.Errorf("View = %+v", pr)
	}
}

func TestViewAndMeErrors(t *testing.T) {
	url := "https://github.com/acme/widgets/pull/1"
	for _, tc := range []struct {
		name    string
		script  string
		call    func() error
		wantErr string
	}{
		{"view carries stderr", "echo 'no such PR' >&2; exit 1", func() error { _, err := View(t.TempDir(), url); return err }, "gh pr view: no such PR"},
		{"view with bad JSON", "echo 'not json'", func() error { _, err := View(t.TempDir(), url); return err }, "invalid"},
		{"me carries stderr", "echo 'not logged in' >&2; exit 1", func() error { _, err := Me(t.TempDir()); return err }, "gh api user: not logged in"},
		{"me without a login", "echo", func() error { _, err := Me(t.TempDir()); return err }, "gh api user: no login"},
		{"silent failure keeps the exit error", "exit 3", func() error { _, err := Me(t.TempDir()); return err }, "exit status 3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeGh(t, tc.script)
			err := tc.call()
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("err = %v, want one containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestMeTrimsTheLogin(t *testing.T) {
	fakeGh(t, `echo ' octocat '`)
	got, err := Me(t.TempDir())
	if err != nil || got != "octocat" {
		t.Errorf("Me = %q, %v", got, err)
	}
}

func TestRunWithoutGhInstalled(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if _, err := Me(t.TempDir()); err == nil {
		t.Error("Me succeeded without gh on PATH")
	}
}

func TestForBranchFindsTheOpenPRWithThatHead(t *testing.T) {
	dir := t.TempDir()
	args := filepath.Join(dir, "args")
	t.Setenv("FAKE_ARGS", args)
	fakeGh(t, `echo "$@" > "$FAKE_ARGS"
echo '[{"number":11,"title":"From a fork","url":"https://github.com/o/r/pull/11","author":{"login":"them"},"isCrossRepository":true},{"number":12,"title":"Fix it","url":"https://github.com/o/r/pull/12","author":{"login":"me"},"isCrossRepository":false}]'`)
	found, ok, err := ForBranch(dir, "me/fix-it")
	if err != nil || !ok || found.Number != 12 || found.Author.Login != "me" {
		t.Fatalf("ForBranch = %+v, %v, %v", found, ok, err)
	}
	argv, _ := os.ReadFile(args)
	if want := "pr list --head me/fix-it --state open --limit 10 --json number,title,url,author,isCrossRepository\n"; string(argv) != want {
		t.Errorf("gh was run with %q, want %q", argv, want)
	}

	fakeGh(t, `echo '[{"number":11,"url":"u","isCrossRepository":true}]'`)
	if _, ok, err := ForBranch(dir, "me/fix-it"); ok || err != nil {
		t.Errorf("only a fork PR: ok %v, err %v", ok, err)
	}
	fakeGh(t, "echo '[]'")
	if _, ok, err := ForBranch(dir, "me/fix-it"); ok || err != nil {
		t.Errorf("no PR: ok %v, err %v", ok, err)
	}
	fakeGh(t, "echo 'no repo' >&2; exit 1")
	if _, _, err := ForBranch(dir, "me/fix-it"); err == nil || !strings.Contains(err.Error(), "gh pr list: no repo") {
		t.Errorf("err = %v", err)
	}
}

func TestSearchScopesToTheReposAndParses(t *testing.T) {
	dir := t.TempDir()
	args := filepath.Join(dir, "args")
	t.Setenv("FAKE_ARGS", args)
	fakeGh(t, `echo "$@" > "$FAKE_ARGS"
echo '[{"number":12,"title":"Fix it","url":"https://github.com/o/r/pull/12","author":{"login":"them","is_bot":false},"isDraft":true}]'`)
	found, err := Search(dir, []string{"o/r", "o/foundation"}, "user-review-requested:@me")
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0].Number != 12 || found[0].Title != "Fix it" || found[0].URL != "https://github.com/o/r/pull/12" || found[0].Author.Login != "them" || !found[0].IsDraft {
		t.Errorf("Search = %+v", found)
	}
	argv, _ := os.ReadFile(args)
	if want := "search prs user-review-requested:@me --repo o/r --repo o/foundation --state open --limit 100 --json number,title,url,author,isDraft,labels\n"; string(argv) != want {
		t.Errorf("gh was run with %q, want %q", argv, want)
	}
	if _, err := Search(dir, nil, "--reviewed-by=@me"); err == nil {
		t.Error("a search without a repository should be an error")
	}
}

func TestRepo(t *testing.T) {
	fakeGh(t, `echo ' o/r '`)
	if got, err := Repo(t.TempDir()); err != nil || got != "o/r" {
		t.Errorf("Repo = %q, %v", got, err)
	}
	fakeGh(t, `echo 'no git remotes found' >&2; exit 1`)
	if _, err := Repo(t.TempDir()); err == nil || !strings.Contains(err.Error(), "gh repo view: no git remotes found") {
		t.Errorf("Repo outside a GitHub repo: %v", err)
	}
}

func TestIsURL(t *testing.T) {
	for url, want := range map[string]bool{
		"https://github.com/o/r/pull/12":       true,
		"https://ghe.example.com/o/r/pull/7":   true,
		"https://github.com/o/r/pull/12/files": false,
		"https://github.com/o/r/issues/12":     false,
		"o/r#12":                               false,
	} {
		if got := IsURL(url); got != want {
			t.Errorf("IsURL(%q) = %v", url, got)
		}
	}
}

func TestRequestedFrom(t *testing.T) {
	fakeGh(t, `echo '{"state":"OPEN","reviewRequests":[{"__typename":"Team","name":"Infra","slug":"infra"},{"__typename":"User","login":"Me"}]}'`)
	pr, err := View(t.TempDir(), "https://github.com/acme/widgets/pull/1")
	if err != nil {
		t.Fatal(err)
	}
	if !pr.RequestedFrom("me") || pr.RequestedFrom("them") || pr.RequestedFrom("") {
		t.Errorf("RequestedFrom with requests %+v", pr.ReviewRequests)
	}
}

func TestIssuesListsYourOpenIssues(t *testing.T) {
	dir := t.TempDir()
	args := filepath.Join(dir, "args")
	t.Setenv("FAKE_ARGS", args)
	fakeGh(t, `echo "$@" > "$FAKE_ARGS"
echo '[{"number":7,"title":"Crash","body":"It breaks","url":"https://github.com/acme/widgets/issues/7","state":"OPEN"}]'`)
	issues, err := Issues(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 1 || issues[0].Number != 7 || issues[0].Title != "Crash" || issues[0].Body != "It breaks" || issues[0].ID() != "acme/widgets#7" {
		t.Errorf("issues = %+v", issues)
	}
	got, _ := os.ReadFile(args)
	for _, want := range []string{"issue list", "--assignee @me", "--state open", "--json number,title,body,url,state,labels"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("gh args %q lack %q", got, want)
		}
	}
}

func TestIssueViewFetchesOneIssue(t *testing.T) {
	dir := t.TempDir()
	args := filepath.Join(dir, "args")
	t.Setenv("FAKE_ARGS", args)
	fakeGh(t, `echo "$@" > "$FAKE_ARGS"
echo '{"number":9,"title":"Slow","body":"","url":"https://ghe.example.com/acme/widgets/issues/9","state":"OPEN"}'`)
	issue, err := IssueView(dir, "9")
	if err != nil {
		t.Fatal(err)
	}
	if issue.Number != 9 || issue.ID() != "acme/widgets#9" {
		t.Errorf("issue = %+v", issue)
	}
	if got, _ := os.ReadFile(args); !strings.Contains(string(got), "issue view 9") {
		t.Errorf("gh args %q", got)
	}
}

func TestIssueIDWithoutAURL(t *testing.T) {
	if got := (Issue{Number: 3}).ID(); got != "#3" {
		t.Errorf("ID = %q", got)
	}
}

func TestParseIssueRef(t *testing.T) {
	for in, want := range map[string]string{
		"42":    "42",
		" #42 ": "42",
		"https://github.com/acme/widgets/issues/42": "https://github.com/acme/widgets/issues/42",
		"https://ghe.example.com/a/b/issues/7":      "https://ghe.example.com/a/b/issues/7",
	} {
		if got, ok := ParseIssueRef(in); !ok || got != want {
			t.Errorf("ParseIssueRef(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "DX-1", "https://github.com/acme/widgets/pull/42", "https://github.com/acme/widgets/issues/42/x", "#"} {
		if _, ok := ParseIssueRef(in); ok {
			t.Errorf("ParseIssueRef(%q) accepted", in)
		}
	}
}
