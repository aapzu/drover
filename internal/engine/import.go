package engine

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/aapzu/drover/internal/agent"
	"github.com/aapzu/drover/internal/assistant"
	"github.com/aapzu/drover/internal/claude"
	"github.com/aapzu/drover/internal/config"
	"github.com/aapzu/drover/internal/gh"
	"github.com/aapzu/drover/internal/gitx"
	"github.com/aapzu/drover/internal/harness"
	"github.com/aapzu/drover/internal/linear"
	"github.com/aapzu/drover/internal/store"
)

// ExternalError is returned for actions that would start a second copy of a
// conversation that is still running in another terminal.
type ExternalError struct {
	ID          string
	Number, PID int
}

func (e *ExternalError) Error() string {
	return fmt.Sprintf("#%d is still running in another terminal (pid %d)", e.Number, e.PID)
}

func externalSession(t *store.Task) *store.Session {
	for _, s := range t.Sessions {
		if s.Status == store.StatusExternal {
			return s
		}
	}
	return nil
}

// DiscoverSessions lists each harness's conversations for this project that
// are not on the board yet: running ones first, then up to limit past ones per
// harness. more reports whether older ones were left out.
func (e *Engine) DiscoverSessions(limit int) (found []claude.Found, more bool) {
	skip := map[string]bool{}
	e.mu.Lock()
	for t := range e.state.All() {
		for _, s := range t.Sessions {
			skip[s.AgentSessionID] = true
		}
	}
	e.mu.Unlock()
	for _, dir := range store.BoardDirs(e.Root) {
		if dir == store.Dir(e.Root) {
			continue
		}
		// A board that can't be read only loses its say in what is offered.
		if other, err := store.LoadDir(dir); err == nil {
			for t := range other.All() {
				for _, s := range t.Sessions {
					skip[s.AgentSessionID] = true
				}
			}
		}
	}
	for _, id := range assistant.AllSessionIDs(e.Root) {
		skip[id] = true
	}
	for _, name := range harness.Names {
		all, older := harness.For(name).Discover(e.Root, skip, limit)
		more = more || older
		for _, f := range all {
			if !e.madeByABoard(f.Cwd) {
				f.Agent = name
				found = append(found, f)
			}
		}
	}
	claude.SortFound(found)
	return found, more
}

// importColumn puts a running agent in the work column, so the card shows
// where the work is; others go to the first column.
func importColumn(board *config.Board, running bool) config.Column {
	if c, ok := workColumn(board); running && ok {
		return c
	}
	return board.FirstColumn()
}

// ImportSessions adds a card per conversation not already on the board and
// returns how many cards it added. The conversation stays in its own directory:
// resuming it anywhere else would not find it.
func (e *Engine) ImportSessions(found []claude.Found) int {
	var imported []*store.Task
	for _, f := range found {
		branch := f.Branch
		if current := gitx.CurrentBranch(f.Cwd); current != "" {
			branch = current
		}
		h := harness.For(f.Agent)
		reply := h.LastAssistantText(f.TranscriptPath)
		e.with(func() {
			for t := range e.state.All() {
				for _, s := range t.Sessions {
					if s.AgentSessionID == f.SessionID {
						return
					}
				}
			}
			now := time.Now()
			t := &store.Task{
				ID:           uuid.NewString(),
				Number:       e.state.NextNumber,
				Title:        f.Title,
				Prompt:       f.FirstPrompt,
				Agent:        f.Agent,
				ColumnID:     importColumn(e.board, f.Running).ID,
				Branch:       branch,
				WorktreePath: f.Cwd,
				CreatedAt:    now,
				UpdatedAt:    now,
			}
			e.state.NextNumber++
			s := &store.Session{
				Key:            store.MainSession,
				AgentSessionID: f.SessionID,
				Agent:          f.Agent,
				Tmux:           e.tmuxName(t),
				Status:         store.StatusSuspended,
				Activity:       store.ActivityIdle,
				Started:        true,
				LastReply:      reply,
				Imported:       true,
				TranscriptPath: f.TranscriptPath,
				UpdatedAt:      now,
			}
			if f.Running {
				s.Status, s.PID = store.StatusExternal, f.PID
				if f.Busy {
					s.Activity = store.ActivityThinking
				}
			}
			t.Sessions = map[string]*store.Session{store.MainSession: s}
			t.AddLog(fmt.Sprintf("Imported %s session %s from %s", sessionName(h.Name()), agent.ShortID(f.SessionID), f.Cwd))
			e.state.Tasks = append(e.state.Tasks, t)
			imported = append(imported, t)
		})
	}
	var scans []prScan
	e.mu.Lock()
	for _, t := range imported {
		scans = append(scans, e.prScansOf(t)...)
	}
	e.mu.Unlock()
	return len(imported) + e.scanTranscripts(scans)
}

// sessionName is what the log calls a session of harness name.
func sessionName(name string) string {
	if name == harness.Codex {
		return "Codex"
	}
	return "Claude"
}

// externalCheck refuses to start an imported or handed-off conversation that
// is running in another terminal. Sessions the board runs itself are skipped.
// Call without mu held.
func (e *Engine) externalCheck(t *store.Task) error {
	guarded := func(s *store.Session) bool {
		return (s.Imported || s.HandedOff) && s.Status != store.StatusRunning && s.Status != store.StatusQueued
	}
	live := map[string]map[string]claude.Live{}
	external := map[int]harness.Harness{}
	e.mu.Lock()
	for _, s := range t.Sessions {
		if guarded(s) {
			live[s.Agent] = nil
			if s.Status == store.StatusExternal {
				external[s.PID] = harness.For(s.Agent)
			}
		}
	}
	e.mu.Unlock()
	if len(live) == 0 {
		return nil
	}
	for name := range live {
		live[name] = harness.For(name).Running()
	}
	alive := map[int]bool{}
	for pid, h := range external {
		alive[pid] = h.Alive(pid)
	}
	var err error
	e.with(func() {
		for _, s := range t.Sessions {
			if !guarded(s) {
				continue
			}
			l, ok := live[s.Agent][s.AgentSessionID]
			// A guess is no reason to call a conversation external, or to
			// think it moved to another process.
			if ok && l.Guess && (s.Status != store.StatusExternal || s.PID != l.PID) {
				ok = false
			}
			if ok {
				if s.Status != store.StatusExternal {
					t.AddLog(fmt.Sprintf("Session is running in another terminal (pid %d)", l.PID))
				}
				s.Status, s.PID = store.StatusExternal, l.PID
				err = &ExternalError{ID: t.ID, Number: t.Number, PID: l.PID}
			} else if s.Status == store.StatusExternal && alive[s.PID] {
				err = &ExternalError{ID: t.ID, Number: t.Number, PID: s.PID}
			}
		}
	})
	return err
}

// pollExternal mirrors imported agents' status from their harness and releases
// them to the board once their process is gone. Called with mu held;
// transcript reads, and asking a harness that keeps no list of its running
// sessions, are returned as follow-ups to run after unlocking.
func (e *Engine) pollExternal() []func() {
	pids := map[string][]int{}
	for _, t := range e.state.Tasks {
		if s := externalSession(t); s != nil {
			pids[s.Agent] = append(pids[s.Agent], s.PID)
		}
	}
	var out []func()
	for name, pids := range pids {
		h := harness.For(name)
		if h.ListsRunning() {
			out = append(out, e.mirrorExternal(name, h.Running(), h.Alive)...)
			continue
		}
		if !e.pollingExternal.CompareAndSwap(false, true) {
			continue
		}
		out = append(out, func() {
			defer e.pollingExternal.Store(false)
			live := h.Running()
			gone := map[int]bool{}
			for _, l := range live {
				gone[l.PID] = false
			}
			for _, pid := range pids {
				if _, known := gone[pid]; !known {
					gone[pid] = !h.Alive(pid)
				}
			}
			var followUps []func()
			e.with(func() {
				followUps = e.mirrorExternal(name, live, func(pid int) bool { return !gone[pid] })
			})
			for _, fn := range followUps {
				fn()
			}
		})
	}
	return out
}

// mirrorExternal applies live to the external sessions of the harness
// agentName. Called with mu held; transcript reads are returned as follow-ups.
func (e *Engine) mirrorExternal(agentName string, live map[string]claude.Live, alive func(pid int) bool) []func() {
	h := harness.For(agentName)
	byPID := map[int]claude.Live{}
	for _, l := range live {
		if !l.Guess {
			byPID[l.PID] = l
		}
	}
	var out []func()
	refreshReply := func(s *store.Session) {
		path := s.TranscriptPath
		out = append(out, func() {
			reply := h.LastAssistantText(path)
			e.with(func() {
				s.LastReply, s.Summary = reply, ""
				s.ClearAsksYou()
			})
		})
	}
	for _, t := range e.state.Tasks {
		s := externalSession(t)
		if s == nil || s.Agent != agentName {
			continue
		}
		l, ok := live[s.AgentSessionID]
		if !ok {
			if l, ok = byPID[s.PID]; ok {
				// /clear keeps the process but starts a new conversation id.
				s.AgentSessionID = l.SessionID
				if s.TranscriptPath != "" {
					s.TranscriptPath = h.Transcript(s.TranscriptPath, l.SessionID, l.Cwd)
				}
				e.touch()
			}
		} else if s.PID != l.PID {
			// A guess doesn't move the conversation to another process: its own
			// is still there, or it has exited.
			if l.Guess {
				ok = alive(s.PID)
			} else {
				s.PID = l.PID
				e.touch()
			}
		}
		if !ok {
			// The list may be mid-write, a guess gone wrong, or not have a
			// just-backgrounded session yet; only a vanished process means the
			// agent really exited.
			if alive(s.PID) || (s.PID == 0 && time.Since(s.UpdatedAt) < 30*time.Second) {
				continue
			}
			s.Status, s.Activity = store.StatusSuspended, store.ActivityIdle
			e.touch()
			refreshReply(s)
			t.AddLog("Agent exited in its own terminal; press r to resume it on the board")
			e.notify("#%d exited in its terminal. Press r to resume it here.", t.Number)
			continue
		}
		activity := store.ActivityIdle
		if l.Busy() {
			activity = store.ActivityThinking
		}
		if s.Activity == activity {
			continue
		}
		if s.Activity == store.ActivityThinking && activity == store.ActivityIdle {
			refreshReply(s)
		}
		s.Activity = activity
		e.touch()
	}
	return out
}

var errNoLinear = errors.New("set LINEAR_API_KEY to import Linear issues")

// Issue is a tracker issue that can become a card.
type Issue struct {
	Provider    string
	ID          string
	Key         string
	Title       string
	Description string
	URL         string
	Branch      string
	State       string
	TeamID      string
	Labels      []string
}

func fromLinear(i linear.Issue) Issue {
	return Issue{
		Provider: config.TrackerLinear, ID: i.ID, Key: i.Identifier, Title: i.Title, Description: i.Description,
		URL: i.URL, Branch: i.BranchName, State: i.State.Name, TeamID: i.Team.ID, Labels: i.LabelNames(),
	}
}

func fromGitHub(i gh.Issue) Issue {
	return Issue{
		Provider: config.TrackerGitHub, ID: i.ID(), Key: fmt.Sprintf("GH-%d", i.Number), Title: i.Title,
		Description: i.Body, URL: i.URL, State: strings.ToLower(i.State), Labels: gh.LabelNames(i.Labels),
	}
}

// Tracker is the issue tracker the board imports from, per its settings.
func (e *Engine) Tracker() string { return e.Board().Tracker() }

// TrackerName is Tracker as the import view labels it.
func (e *Engine) TrackerName() string {
	if e.Tracker() == config.TrackerGitHub {
		return "GitHub issues"
	}
	return "Linear"
}

// TrackerReady reports whether the tracker's credentials or tooling are there.
func (e *Engine) TrackerReady() bool {
	if e.Tracker() == config.TrackerGitHub {
		_, err := exec.LookPath("gh")
		return err == nil
	}
	return e.linear != nil
}

// IssueList lists your open issues in the board's tracker that are not on the
// board, and how many more are already there.
func (e *Engine) IssueList(ctx context.Context) ([]Issue, int, error) {
	var issues []Issue
	if e.Tracker() == config.TrackerGitHub {
		found, err := gh.Issues(e.Root)
		if err != nil {
			return nil, 0, err
		}
		for _, i := range found {
			issues = append(issues, fromGitHub(i))
		}
	} else {
		if e.linear == nil {
			return nil, 0, errNoLinear
		}
		found, err := e.linear.MyIssues(ctx)
		if err != nil {
			return nil, 0, err
		}
		for _, i := range found {
			issues = append(issues, fromLinear(i))
		}
	}
	fresh := e.withoutImported(issues)
	return fresh, len(issues) - len(fresh), nil
}

// IssueByRef fetches one issue of the board's tracker by key, number or URL.
func (e *Engine) IssueByRef(ctx context.Context, ref string) (Issue, error) {
	if e.Tracker() != config.TrackerGitHub {
		return e.LinearIssue(ctx, ref)
	}
	arg, ok := gh.ParseIssueRef(ref)
	if !ok {
		return Issue{}, fmt.Errorf("%q is not a GitHub issue number or URL", ref)
	}
	issue, err := gh.IssueView(e.Root, arg)
	if err != nil {
		return Issue{}, err
	}
	return fromGitHub(issue), nil
}

// LinearIssue fetches one Linear issue by key or URL.
func (e *Engine) LinearIssue(ctx context.Context, ref string) (Issue, error) {
	if e.linear == nil {
		return Issue{}, errNoLinear
	}
	key, ok := linear.ParseKey(ref)
	if !ok {
		return Issue{}, fmt.Errorf("%q is not a Linear issue key or URL", ref)
	}
	issue, err := e.linear.Issue(ctx, key)
	if err != nil {
		return Issue{}, err
	}
	return fromLinear(issue), nil
}

func (e *Engine) withoutImported(issues []Issue) []Issue {
	e.mu.Lock()
	defer e.mu.Unlock()
	have := map[string]bool{}
	for t := range e.state.All() {
		if t.Issue != nil {
			have[t.Issue.ID] = true
		}
	}
	var out []Issue
	for _, i := range issues {
		if !have[i.ID] {
			out = append(out, i)
		}
	}
	return out
}

func providerName(provider string) string {
	if provider == config.TrackerGitHub {
		return "GitHub"
	}
	return "Linear"
}

// ImportIssues adds a card per issue not already on the board, in the first
// column without an agent, and returns the cards it added.
func (e *Engine) ImportIssues(issues []Issue) []*store.Task {
	var added []*store.Task
	for _, i := range issues {
		e.with(func() {
			for t := range e.state.All() {
				if t.Issue != nil && t.Issue.ID == i.ID {
					return
				}
			}
			now := time.Now()
			prompt := strings.TrimSpace(i.Description)
			if prompt != "" {
				prompt += "\n\n"
			}
			name := providerName(i.Provider)
			prompt += fmt.Sprintf("%s issue %s: %s", name, i.Key, i.URL)
			t := &store.Task{
				ID:        uuid.NewString(),
				Number:    e.state.NextNumber,
				Title:     i.Title,
				Prompt:    prompt,
				ColumnID:  e.board.FirstColumn().ID,
				Agent:     e.board.AgentName(),
				Branch:    i.Branch,
				Labels:    store.NormalizeLabels(i.Labels),
				CreatedAt: now,
				UpdatedAt: now,
				Issue: &store.Issue{
					Provider: i.Provider, ID: i.ID, Key: i.Key, URL: i.URL,
					TeamID: i.TeamID, State: i.State,
				},
			}
			e.state.NextNumber++
			t.AddLog(fmt.Sprintf("Imported %s issue %s", name, i.Key))
			e.state.Tasks = append(e.state.Tasks, t)
			added = append(added, t)
		})
	}
	return added
}

// ReviewPR is an open pull request by someone else that you could import to
// review. Reviewed is set when you have reviewed it and it doesn't await
// your review again.
type ReviewPR struct {
	gh.Found
	Reviewed bool
}

// ReviewPRs lists the open pull requests in this repo and reviewRepos that
// await your review, then the ones you have reviewed, leaving out your own
// and those on the board. With teamReviewRequests on, requests to your teams
// count too.
func (e *Engine) ReviewPRs() ([]ReviewPR, error) {
	e.mu.Lock()
	extra, teams := slices.Clone(e.board.ReviewRepos), e.board.TeamReviewRequests
	e.mu.Unlock()
	me, err := e.login()
	if err != nil {
		return nil, err
	}
	repo, err := gh.Repo(e.Root)
	if err != nil {
		return nil, err
	}
	repos := []string{repo}
	for _, r := range extra {
		if !slices.ContainsFunc(repos, func(have string) bool { return strings.EqualFold(have, r) }) {
			repos = append(repos, r)
		}
	}
	requested := []string{"user-review-requested:@me"}
	if teams {
		requested = []string{"--review-requested=@me"}
	}
	var asked, reviewed []gh.Found
	var askErr, reviewErr error
	var wg sync.WaitGroup
	wg.Go(func() { asked, askErr = gh.Search(e.Root, repos, requested...) })
	wg.Go(func() { reviewed, reviewErr = gh.Search(e.Root, repos, "--reviewed-by=@me") })
	wg.Wait()
	if err := errors.Join(askErr, reviewErr); err != nil {
		return nil, err
	}
	return e.withoutReviewing(me, asked, reviewed), nil
}

// withoutReviewing lists requested and then reviewed as ReviewPRs, once each
// and without your own or those already on the board.
func (e *Engine) withoutReviewing(me string, requested, reviewed []gh.Found) []ReviewPR {
	e.mu.Lock()
	defer e.mu.Unlock()
	skip := map[string]bool{}
	for t := range e.state.All() {
		if t.PR != nil {
			skip[t.PR.URL] = true
		}
	}
	var out []ReviewPR
	add := func(found []gh.Found, done bool) {
		for _, f := range found {
			if skip[f.URL] || strings.EqualFold(f.Author.Login, me) {
				continue
			}
			skip[f.URL] = true
			out = append(out, ReviewPR{Found: f, Reviewed: done})
		}
	}
	add(requested, false)
	add(reviewed, true)
	return out
}

// ReviewPRByURL fetches one open pull request by someone else by its URL.
func (e *Engine) ReviewPRByURL(ref string) (ReviewPR, error) {
	url := strings.TrimSpace(ref)
	if !gh.IsURL(url) {
		return ReviewPR{}, fmt.Errorf("%q is not a pull request URL", ref)
	}
	me, err := e.login()
	if err != nil {
		return ReviewPR{}, err
	}
	info, err := gh.View(e.Root, url)
	switch {
	case err != nil:
		return ReviewPR{}, err
	case strings.EqualFold(info.Author.Login, me):
		return ReviewPR{}, fmt.Errorf("PR #%d is yours", gh.Number(url))
	case info.State != "OPEN":
		return ReviewPR{}, fmt.Errorf("PR #%d is %s", gh.Number(url), strings.ToLower(info.State))
	}
	found := gh.Found{Number: gh.Number(url), Title: info.Title, URL: url, Author: info.Author, Labels: info.Labels}
	return ReviewPR{Found: found, Reviewed: !info.ReviewedBy(me).SubmittedAt.IsZero()}, nil
}

// ImportReviews adds a review card per pull request not already on the board
// and returns the cards it added. A PR awaiting your review lands in the
// reviewFlow's requested column, one you have reviewed in its reviewed column.
// No agent starts; the prompt reviews the PR once you start one. The PR's
// state stays empty, so its first refresh only records a review already
// there and moves nothing.
func (e *Engine) ImportReviews(prs []ReviewPR) []*store.Task {
	var added []*store.Task
	for _, p := range prs {
		e.with(func() {
			if e.claimed(p.URL) {
				return
			}
			now := time.Now()
			t := &store.Task{
				ID:        uuid.NewString(),
				Number:    e.state.NextNumber,
				Title:     "Review: " + p.Title,
				Prompt:    "/code-review " + p.URL,
				ColumnID:  e.board.ReviewImport(p.Reviewed).ID,
				Agent:     e.board.AgentName(),
				PR:        &store.PR{URL: p.URL, Number: p.Number, Title: p.Title, Author: p.Author.Login, Review: true},
				Labels:    store.NormalizeLabels(gh.LabelNames(p.Labels)),
				CreatedAt: now,
				UpdatedAt: now,
			}
			e.state.NextNumber++
			t.AddLog(fmt.Sprintf("Imported PR #%d to review", p.Number))
			e.state.Tasks = append(e.state.Tasks, t)
			added = append(added, t)
		})
	}
	return added
}

// ReviewLevels are the levels /code-review takes before its target.
var ReviewLevels = []string{"low", "medium", "high", "xhigh", "max"}

var unleveledReview = regexp.MustCompile(`^/code-review (https?://\S+)$`)

// UnleveledReview reports whether t is a review card whose agent never started
// and whose prompt runs /code-review without a level, so starting it should
// ask for one.
func UnleveledReview(t *store.Task) bool {
	return t.PR.IsReview() && t.GroupID == "" && len(t.Sessions) == 0 && unleveledReview.MatchString(t.Prompt)
}

// SetReviewLevel puts level into the /code-review prompt of an imported
// review card that hasn't started.
func (e *Engine) SetReviewLevel(id, level string) error {
	if !slices.Contains(ReviewLevels, level) {
		return fmt.Errorf("%q is not a review level", level)
	}
	var err error
	e.with(func() {
		t := e.find(id)
		if t == nil || !UnleveledReview(t) {
			err = errors.New("the review has started already")
			return
		}
		url := unleveledReview.FindStringSubmatch(t.Prompt)[1]
		t.Prompt = fmt.Sprintf("/code-review %s %s", level, url)
		t.AddLog(fmt.Sprintf("Review level: %s", level))
	})
	return err
}

// syncIssueStarted moves the task's Linear issue to a started state when an
// agent starts on it. Opt-in with DROVER_LINEAR_SYNC=1.
func (e *Engine) syncIssueStarted(t *store.Task) {
	e.mu.Lock()
	var issueID, key string
	if t.Issue != nil && t.Issue.Provider == "linear" {
		issueID, key = t.Issue.ID, t.Issue.Key
	}
	e.mu.Unlock()
	if issueID == "" || e.linear == nil || !linear.SyncEnabled() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		state, err := e.linear.Start(ctx, issueID)
		switch {
		case err != nil:
			e.logf(t, "Linear: could not update %s: %v", key, err)
		case state != "":
			e.with(func() {
				t.Issue.State = state
				t.AddLog(fmt.Sprintf("Linear: moved %s to %s", key, state))
			})
		}
	}()
}
