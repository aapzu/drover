package gh

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// MergeAction is what merging a pull request would do right now. It is stored
// in the project state, so the values must stay as they are.
type MergeAction string

const (
	MergeNone       MergeAction = ""
	MergeNow        MergeAction = "merge"
	MergeAuto       MergeAction = "auto"
	MergeCancelAuto MergeAction = "disable-auto"
)

var mergeText = map[MergeAction]struct{ label, busy, prompt, done string }{
	MergeNow:        {"merge", "merging", "Merge PR #%[1]d (%[2]s)? (y/N)", "Merging PR #%[1]d"},
	MergeAuto:       {"auto merge", "enabling auto merge", "Auto merge PR #%[1]d (%[2]s) once its requirements are met? (y/N)", "PR #%[1]d merges once its requirements are met"},
	MergeCancelAuto: {"cancel auto merge", "cancelling auto merge", "Cancel auto merge on PR #%[1]d? (y/N)", "Cancelled auto merge on PR #%[1]d"},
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

// AutoMergeEnabled reports whether auto-merge is on for the pull request.
func (p PR) AutoMergeEnabled() bool { return p.AutoMergeRequest != nil }

// MergeAction is what merging the pull request would do, or why nothing can be
// done. autoAllowed is whether the repository allows auto-merge.
func (p PR) MergeAction(autoAllowed bool) (MergeAction, string) {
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
	if (action == MergeNow || action == MergeAuto) && headSHA == "" {
		return errors.New("gh pr merge: no head commit to guard the merge with")
	}
	switch action {
	case MergeNow:
		args = append(args, s.Flag(), "--match-head-commit", headSHA)
	case MergeAuto:
		args = append(args, "--auto", s.Flag(), "--match-head-commit", headSHA)
	case MergeCancelAuto:
		args = append(args, "--disable-auto")
	default:
		return fmt.Errorf("gh pr merge: unknown action %q", action)
	}
	_, err := run(dir, "gh pr merge", args...)
	return err
}
