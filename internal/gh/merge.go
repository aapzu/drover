package gh

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// MergeAction is what merging a pull request would do right now, or for a pull
// request you review, what approving it would do. It is stored
// in the project state, so the values must stay as they are.
type MergeAction string

const (
	MergeNone       MergeAction = ""
	MergeNow        MergeAction = "merge"
	MergeAuto       MergeAction = "auto"
	MergeCancelAuto MergeAction = "disable-auto"
	MergeApprove    MergeAction = "approve"
	MergeEnqueue    MergeAction = "queue"
)

// MergeActions are the actions there are, in the order a question names them.
var MergeActions = []MergeAction{MergeNow, MergeEnqueue, MergeAuto, MergeCancelAuto, MergeApprove}

var mergeText = map[MergeAction]struct{ label, busy, prompt, done, verb, past string }{
	MergeNow:        {"merge", "merging", "Merge PR #%[1]d (%[2]s)? (y/N)", "Merging PR #%[1]d", "merge", "Merging"},
	MergeAuto:       {"auto merge", "enabling auto merge", "Auto merge PR #%[1]d (%[2]s) once its requirements are met? (y/N)", "PR #%[1]d merges once its requirements are met", "auto merge", "Enabled auto merge on"},
	MergeCancelAuto: {"cancel auto merge", "cancelling auto merge", "Cancel auto merge on PR #%[1]d? (y/N)", "Cancelled auto merge on PR #%[1]d", "cancel auto merge on", "Cancelled auto merge on"},
	MergeApprove:    {"approve", "approving", "Approve PR #%[1]d? (y/N)", "Approved PR #%[1]d", "approve", "Approved"},
	MergeEnqueue:    {"add to merge queue", "queueing", "Add PR #%[1]d to the merge queue? (y/N)", "Added PR #%[1]d to the merge queue", "queue", "Queued"},
}

// Label is how the action reads in the footer.
func (a MergeAction) Label() string { return mergeText[a].label }

// Busy is what the card shows while the action runs.
func (a MergeAction) Busy() string { return mergeText[a].busy }

// Prompt is the question to ask before carrying the action out.
func (a MergeAction) Prompt(number int, method string) string {
	text, ok := mergeText[a]
	if !ok {
		return ""
	}
	return fmt.Sprintf(text.prompt, number, method)
}

// Done reports the action as carried out.
func (a MergeAction) Done(number int) string {
	text, ok := mergeText[a]
	if !ok {
		return ""
	}
	return fmt.Sprintf(text.done, number)
}

// Phrase is the action on prs as part of a question, such as "merge PRs #1,
// #2 (squash)". method is left out when empty or when the action doesn't merge.
func (a MergeAction) Phrase(prs, method string) string {
	text, ok := mergeText[a]
	if !ok {
		return ""
	}
	if method != "" && (a == MergeNow || a == MergeAuto) {
		prs += " (" + method + ")"
	}
	return text.verb + " " + prs
}

// Past opens the report of the action carried out on several cards.
func (a MergeAction) Past() string { return mergeText[a].past }

// AutoMergeEnabled reports whether auto-merge is on for the pull request.
func (p PR) AutoMergeEnabled() bool { return p.AutoMergeRequest != nil }

// MergeAction is what merging the pull request would do, or why nothing can be
// done. autoAllowed is whether the repository allows auto-merge, and
// queueEnabled whether the base branch merges through a merge queue.
func (p PR) MergeAction(autoAllowed, queueEnabled bool) (MergeAction, string) {
	switch {
	case p.State != "OPEN":
		return MergeNone, "it is " + strings.ToLower(p.State)
	case p.IsDraft:
		return MergeNone, "it is a draft"
	case p.AutoMergeEnabled():
		return MergeCancelAuto, ""
	}
	switch p.MergeStateStatus {
	case "CLEAN", "HAS_HOOKS", "UNSTABLE":
		if queueEnabled {
			return MergeEnqueue, ""
		}
		return MergeNow, ""
	case "BLOCKED":
		if autoAllowed {
			return MergeAuto, ""
		}
		return MergeNone, "it is blocked (required checks or reviews are missing) and auto-merge is off for this repository"
	case "BEHIND":
		return MergeNone, "its branch is behind its base; update it first"
	case "DIRTY":
		return MergeNone, "it has merge conflicts"
	}
	return MergeNone, "GitHub hasn't worked out whether it can merge yet"
}

// ApproveAction is MergeApprove while me can approve the pull request at its
// head, or MergeNone and why not.
func (p PR) ApproveAction(me string) (MergeAction, string) {
	if p.State != "OPEN" {
		return MergeNone, "it is " + strings.ToLower(p.State)
	}
	if r := p.ReviewedBy(me); r.State == "APPROVED" && r.Commit.OID == p.HeadSHA {
		return MergeNone, "you already approved it"
	}
	return MergeApprove, ""
}

// RepoSettings is how merging works in a repository.
type RepoSettings struct {
	AutoMerge bool   `json:"autoMergeAllowed"`
	Method    string `json:"viewerDefaultMergeMethod"`
}

// Flag is the gh pr merge flag for the default merge method, --merge if it is unknown.
func (s RepoSettings) Flag() string {
	switch s.Method {
	case "SQUASH":
		return "--squash"
	case "REBASE":
		return "--rebase"
	}
	return "--merge"
}

// MethodName is the default merge method in words.
func (s RepoSettings) MethodName() string {
	return strings.TrimPrefix(s.Flag(), "--")
}

const repoSettingsQuery = `query($o:String!,$r:String!){repository(owner:$o,name:$r){autoMergeAllowed viewerDefaultMergeMethod}}`

// RepoMergeSettings reads whether the pull request's repository allows
// auto-merge and which merge method it defaults to.
func RepoMergeSettings(dir, url string) (RepoSettings, error) {
	out, err := repoGraphQL(dir, url, repoSettingsQuery, ".data.repository")
	if err != nil {
		return RepoSettings{}, err
	}
	var s RepoSettings
	if err := json.Unmarshal(out, &s); err != nil {
		return RepoSettings{}, fmt.Errorf("gh api graphql: %w", err)
	}
	if s.Method == "" {
		return RepoSettings{}, errors.New("gh api graphql: the repository reported no merge method")
	}
	return s, nil
}

// Merge carries out action on the pull request at url, merging with the
// settings' default method.
func Merge(dir, url string, action MergeAction, s RepoSettings, headSHA string) error {
	args := []string{"pr", "merge", url}
	if (action == MergeNow || action == MergeAuto || action == MergeEnqueue) && headSHA == "" {
		return errors.New("gh pr merge: no head commit to guard the merge with")
	}
	switch action {
	case MergeApprove:
		return approve(dir, url, headSHA)
	case MergeNow:
		args = append(args, s.Flag(), "--match-head-commit", headSHA)
	case MergeEnqueue:
		return enqueue(dir, url, headSHA)
	case MergeAuto:
		args = append(args, "--auto", s.Flag(), "--match-head-commit", headSHA)
	case MergeCancelAuto:
		args = append(args, "--disable-auto")
	default:
		return fmt.Errorf("gh pr merge: unknown action %q", action)
	}
	_, err := runFor(ActionTimeout, dir, "gh pr merge", args...)
	return err
}

const (
	prIDQuery    = `query($o:String!,$r:String!,$n:Int!){repository(owner:$o,name:$r){pullRequest(number:$n){id}}}`
	enqueueQuery = `mutation($id:ID!,$sha:GitObjectID!){enqueuePullRequest(input:{pullRequestId:$id,expectedHeadOid:$sha}){mergeQueueEntry{id}}}`
)

// enqueue adds the pull request at url to its base branch's merge queue as of
// headSHA. gh pr merge can't be used for this: on a merge queue branch it asks
// for auto-merge, which does nothing in a repository that has auto-merge off,
// and still reports success.
func enqueue(dir, url, headSHA string) error {
	id, err := repoGraphQL(dir, url, prIDQuery, ".data.repository.pullRequest.id", "-F", "n="+strconv.Itoa(Number(url)))
	if err != nil {
		return err
	}
	prID := strings.TrimSpace(string(id))
	if prID == "" || prID == "null" {
		return errors.New("gh api graphql: GitHub found no such pull request")
	}
	host := prURL.FindStringSubmatch(url)[1]
	out, err := runFor(ActionTimeout, dir, "gh api graphql", "api", "graphql", "--hostname", host, "-f", "query="+enqueueQuery,
		"-f", "id="+prID, "-f", "sha="+headSHA, "--jq", ".data.enqueuePullRequest.mergeQueueEntry.id")
	if err != nil {
		return err
	}
	if s := strings.TrimSpace(string(out)); s == "" || s == "null" {
		return errors.New("gh api graphql: GitHub didn't add the pull request to the merge queue")
	}
	return nil
}

// approve approves the pull request at url as of headSHA, so a commit pushed
// since then is not approved with it.
func approve(dir, url, headSHA string) error {
	m := prURL.FindStringSubmatch(url)
	if m == nil {
		return fmt.Errorf("gh api: %q is not a pull request URL", url)
	}
	if headSHA == "" {
		return errors.New("gh api: no head commit to approve")
	}
	path := fmt.Sprintf("repos/%s/%s/pulls/%d/reviews", m[2], m[3], Number(url))
	_, err := runFor(ActionTimeout, dir, "gh api", "api", "--hostname", m[1], "-X", "POST", path, "-f", "event=APPROVE", "-f", "commit_id="+headSHA)
	return err
}
