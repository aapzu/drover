package engine

import (
	"errors"
	"fmt"
	"time"

	"github.com/aapzu/drover/internal/gh"
)

const (
	settingsTTL   = 10 * time.Minute
	settingsRetry = 30 * time.Second
)

type cachedSettings struct {
	settings gh.RepoSettings
	err      error
	at       time.Time
}

// repoMergeSettings is what the repository of the PR at url allows when merging.
func (e *Engine) repoMergeSettings(url string) (gh.RepoSettings, error) {
	key, ok := gh.RepoOf(url)
	if !ok {
		return gh.RepoSettings{}, fmt.Errorf("%q is not a pull request URL", url)
	}
	e.settingsMu.Lock()
	defer e.settingsMu.Unlock()
	if c, ok := e.settings[key]; ok {
		ttl := settingsTTL
		if c.err != nil {
			ttl = settingsRetry
		}
		if time.Since(c.at) < ttl {
			return c.settings, c.err
		}
	}
	s, err := gh.RepoMergeSettings(e.Root, url)
	if e.settings == nil {
		e.settings = map[string]cachedSettings{}
	}
	e.settings[key] = cachedSettings{s, err, time.Now()}
	return s, err
}

// MergePlan is what merging, or approving, a card's PR will do.
type MergePlan struct {
	Number   int
	URL      string
	HeadSHA  string
	Action   gh.MergeAction
	Settings gh.RepoSettings
	// Note is a warning to show before asking, such as commits pushed since
	// your last review.
	Note string
}

// PlanMerge looks at the card's PR as GitHub has it now, with the repository's
// merge settings as last read, and says what merging it would do, or why
// nothing can be done. For a PR you review, the plan is to approve it, but only
// at the commit the board shows, and with a note when it moved since your last
// review.
func (e *Engine) PlanMerge(id string) (MergePlan, error) {
	e.mu.Lock()
	t := e.find(id)
	if t == nil {
		e.mu.Unlock()
		return MergePlan{}, errors.New("task not found")
	}
	if t.PR == nil {
		e.mu.Unlock()
		return MergePlan{}, errors.New("this card has no pull request")
	}
	url, number, queued, review := t.PR.URL, t.PR.Number, t.PR.InMergeQueue, t.PR.Review
	shown, reviewed, reviewedAt := t.PR.HeadSHA, t.PR.ReviewedSHA, t.PR.MyReviewAt
	e.mu.Unlock()
	if queued {
		return MergePlan{}, fmt.Errorf("PR #%d is already in the merge queue", number)
	}

	queue := make(chan gh.MergeQueueState, 1)
	if !review {
		go func() {
			q, _ := gh.MergeQueue(e.Root, url)
			queue <- q
		}()
	}
	info, err := gh.ViewForAction(e.Root, url)
	if err != nil {
		return MergePlan{}, err
	}
	if review {
		me, err := e.login()
		if err != nil {
			return MergePlan{}, err
		}
		action, reason := info.ApproveAction(me)
		var note string
		switch {
		case action == gh.MergeNone:
			return MergePlan{}, fmt.Errorf("PR #%d can't be approved: %s", number, reason)
		case shown != "" && info.HeadSHA != shown:
			e.refreshPR(id)
			return MergePlan{}, fmt.Errorf("PR #%d has new commits since the board last showed it", number)
		case reviewed != "" && info.HeadSHA != reviewed && reviewedAt.IsZero():
			return MergePlan{}, fmt.Errorf("PR #%d has new commits since you reviewed it", number)
		case reviewed != "" && info.HeadSHA != reviewed:
			note = fmt.Sprintf("PR #%d has new commits since your last review", number)
		}
		return MergePlan{Number: number, URL: url, HeadSHA: info.HeadSHA, Action: action, Note: note}, nil
	}
	settings, err := e.repoMergeSettings(url)
	if err != nil {
		return MergePlan{}, err
	}
	action, reason := info.MergeAction(settings.AutoMerge, (<-queue).Enabled)
	if action == gh.MergeNone {
		return MergePlan{}, fmt.Errorf("PR #%d can't be merged: %s", number, reason)
	}
	return MergePlan{Number: number, URL: url, HeadSHA: info.HeadSHA, Action: action, Settings: settings}, nil
}

// MergePR carries out a plan from PlanMerge on the card's PR, then refreshes
// the PR, even if the merge failed, so the card shows what GitHub has.
func (e *Engine) MergePR(id string, plan MergePlan) error {
	e.mu.Lock()
	t := e.find(id)
	var url string
	if t != nil && t.PR != nil {
		url = t.PR.URL
	}
	e.mu.Unlock()
	if url == "" || url != plan.URL || plan.Action == gh.MergeNone {
		return errors.New("the plan is not for this card's pull request")
	}
	if err := gh.Merge(e.Root, plan.URL, plan.Action, plan.Settings, plan.HeadSHA); err != nil {
		e.logf(t, "Couldn't %s PR #%d: %v", plan.Action.Label(), plan.Number, err)
		e.refreshPR(id)
		return err
	}
	e.logf(t, "%s", plan.Action.Done(plan.Number))
	e.refreshPR(id)
	return nil
}
