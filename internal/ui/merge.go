package ui

import (
	"fmt"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/aapzu/drover/internal/engine"
	"github.com/aapzu/drover/internal/gh"
	"github.com/aapzu/drover/internal/store"
)

// cardPlan is what the merge key would do to one card's PR, or why it can't.
type cardPlan struct {
	id     string
	number int
	plan   engine.MergePlan
	err    error
}

// mergePlansMsg carries the plans for several cards' PRs, checked together.
// skipped counts the cards that were busy and so not checked, hidden those
// left out because they are hidden; run carries a plan out.
type mergePlansMsg struct {
	run     func(p cardPlan, b *batch) tea.Cmd
	at      time.Time
	plans   []cardPlan
	skipped int
	hidden  int
	snap    engine.Snapshot
}

// mergeCards checks the cards' PRs and asks once before merging or approving
// them all. hidden counts the marked cards left out because they are hidden.
func (m *Model) mergeCards(cards []*store.Task, hidden int) tea.Cmd {
	if len(cards) == 1 && hidden == 0 {
		return mergeCard(m.eng, m.busy, cards[0].ID)
	}
	return planMerges(m.eng, m.busy, cards, hidden)
}

// planMerges marks the cards busy and plans each card's merge at once.
func planMerges(eng merger, busy map[string]op, cards []*store.Task, hidden int) tea.Cmd {
	msg := mergePlansMsg{at: time.Now(), hidden: hidden, run: func(p cardPlan, b *batch) tea.Cmd {
		return runMerge(eng, busy, p.id, p.number, p.plan, b)
	}}
	for _, t := range cards {
		if _, working := busy[t.ID]; working {
			msg.skipped++
			continue
		}
		busy[t.ID] = op{label: "checking the PR", number: t.Number, at: msg.at}
		msg.plans = append(msg.plans, cardPlan{id: t.ID, number: t.Number})
	}
	return func() tea.Msg {
		var wg sync.WaitGroup
		for i := range msg.plans {
			p := &msg.plans[i]
			wg.Go(func() { p.plan, p.err = eng.PlanMerge(p.id) })
		}
		wg.Wait()
		msg.snap = eng.Snapshot()
		return msg
	}
}

// confirmMerges asks once before carrying out every plan that worked out,
// naming the cards that can't be merged or approved.
func (m *Model) confirmMerges(msg mergePlansMsg) {
	var plans []cardPlan
	var notes []string
	for _, p := range msg.plans {
		if p.err != nil {
			notes = append(notes, fmt.Sprintf("card #%d: %s", p.number, p.err))
			continue
		}
		plans = append(plans, p)
		if p.plan.Note != "" {
			notes = append(notes, p.plan.Note)
		}
	}
	if msg.skipped > 0 {
		notes = append(notes, fmt.Sprintf("%d busy, skipped", msg.skipped))
	}
	if msg.hidden > 0 {
		notes = append(notes, fmt.Sprintf("%s hidden, left out", countCards(msg.hidden)))
	}
	if len(plans) == 0 {
		m.setFlash("Nothing to merge or approve; " + strings.Join(notes, "; "))
		return
	}
	if m.mode == modeReviewLevel || m.mode == modeConfirm {
		m.setFlash(strings.Join(append([]string{"Answer the open question first, then try again"}, notes...), "; "))
		return
	}
	text := mergeQuestion(plans)
	if len(notes) > 0 {
		text += " " + strings.Join(notes, "; ") + "."
	}
	run := msg.run
	m.askOnItsOwn(text+" (y/N)", true, func(m *Model) tea.Cmd {
		jobs := make([]cardJob, 0, len(plans))
		for _, p := range plans {
			t := &store.Task{ID: p.id, Number: p.number}
			jobs = append(jobs, cardJob{task: t, run: func(b *batch) tea.Cmd { return run(p, b) }})
		}
		return m.runJobs(mergeVerb(plans), "", jobs)
	})
}

// mergePrompt asks before carrying out plan on one card, with its note.
func mergePrompt(plan engine.MergePlan) string {
	text := plan.Action.Prompt(plan.Number, plan.Settings.MethodName())
	if plan.Note == "" {
		return text
	}
	question, _ := strings.CutSuffix(text, " (y/N)")
	return question + " " + plan.Note + ". (y/N)"
}

// mergeQuestion asks whether to carry out plans, grouped by action, such as
// "Merge PRs #1, #2 (squash) and approve PR #3?".
func mergeQuestion(plans []cardPlan) string {
	repos := map[string]bool{}
	for _, p := range plans {
		repo, _ := gh.RepoOf(p.plan.URL)
		repos[repo] = true
	}
	var phrases []string
	for _, a := range gh.MergeActions {
		var prs []string
		var method string
		for _, p := range plans {
			if p.plan.Action != a {
				continue
			}
			if m := p.plan.Settings.MethodName(); len(prs) == 0 {
				method = m
			} else if m != method {
				method = ""
			}
			name := fmt.Sprintf("#%d", p.plan.Number)
			if repo, ok := gh.RepoOf(p.plan.URL); ok && len(repos) > 1 {
				name = repo[strings.Index(repo, "/")+1:] + name
			}
			prs = append(prs, name)
		}
		if len(prs) == 0 {
			continue
		}
		what := "PR " + prs[0]
		if len(prs) > 1 {
			what = "PRs " + strings.Join(prs, ", ")
		}
		phrases = append(phrases, a.Phrase(what, method))
	}
	text := phrases[len(phrases)-1]
	if n := len(phrases); n > 1 {
		text = strings.Join(phrases[:n-1], ", ") + " and " + text
	}
	return strings.ToUpper(text[:1]) + text[1:] + "?"
}

// mergeVerb opens the report of plans carried out.
func mergeVerb(plans []cardPlan) string {
	verb := plans[0].plan.Action.Past()
	for _, p := range plans[1:] {
		if p.plan.Action.Past() != verb {
			verb = "Handled"
			break
		}
	}
	return verb + " the PRs of"
}
