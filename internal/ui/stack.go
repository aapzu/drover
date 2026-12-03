package ui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/aapzu/drover/internal/store"
)

// stackLink is where a card's PR sits in a stack of PRs, each targeting the
// branch of the one below it. parent is nil for the base; ready is whether this
// PR and every one below it is approved or queued; depth counts the PRs below,
// and root is the base's ID.
type stackLink struct {
	parent *store.Task
	ready  bool
	depth  int
	root   string
}

// stackable is whether t is an open PR on the board that you didn't ask the
// agent to review. A PR in a Done column isn't polled, so it may be stale.
func (m Model) stackable(t *store.Task) bool {
	if t.PR == nil || t.PR.State != "OPEN" || t.PR.Error != "" || t.PR.IsReview() || t.Archived || t.Hidden {
		return false
	}
	col, _, ok := m.snap.Board.Column(m.columnOf(t))
	return !ok || !col.IsDone()
}

// stackLinks finds the stacks among the board's tasks: a PR whose base is
// another open PR's head branch sits on top of it. Only cards in a stack get a
// link. A PR from the default branch is never a parent, or it would take every
// PR that targets that branch.
func (m Model) stackLinks() map[string]stackLink {
	tasks, def := m.snap.Tasks, m.snap.Board.DefaultBaseBranch
	byBranch := map[string]*store.Task{}
	for _, t := range tasks {
		if m.stackable(t) && t.PR.Branch != "" && !isDefaultBranch(t.PR.Branch, def) && byBranch[t.PR.Branch] == nil {
			byBranch[t.PR.Branch] = t
		}
	}
	parent := map[string]*store.Task{}
	hasChild := map[string]bool{}
	for _, t := range tasks {
		if !m.stackable(t) || t.PR.Base == "" {
			continue
		}
		if p := byBranch[t.PR.Base]; p != nil && p != t {
			parent[t.ID] = p
			hasChild[p.ID] = true
		}
	}
	if len(parent) == 0 {
		return nil
	}
	links := map[string]stackLink{}
	for _, t := range tasks {
		if parent[t.ID] == nil && !hasChild[t.ID] {
			continue
		}
		l := stackLink{parent: parent[t.ID], ready: true}
		seen := map[string]bool{}
		cyclic := false
		for p := t; ; {
			seen[p.ID] = true
			l.ready = l.ready && readyToMerge(p)
			l.root = p.ID
			next := parent[p.ID]
			if next == nil {
				break
			}
			if seen[next.ID] {
				cyclic = true
				break
			}
			l.depth++
			p = next
		}
		// PRs targeting each other's branches have no base to stack on, so they
		// and any PR stacked on them are drawn as plain cards.
		if cyclic {
			continue
		}
		links[t.ID] = l
	}
	return links
}

func readyToMerge(t *store.Task) bool {
	return t.PR.InMergeQueue || t.PR.ReviewDecision == "APPROVED"
}

// orderStacks gathers the cards of one stack in tasks at the place the first
// of them holds, the tip on top and its base at the bottom, so the rail can
// join them. Pinned and unpinned members are gathered separately, so pinned
// cards stay above the rest. Other cards keep their order.
func orderStacks(tasks []*store.Task, links map[string]stackLink) []*store.Task {
	if !hasStack(tasks, links) {
		return tasks
	}
	type group struct {
		root   string
		pinned bool
	}
	members := map[group][]*store.Task{}
	for _, t := range tasks {
		if l, ok := links[t.ID]; ok {
			g := group{l.root, t.Pinned}
			members[g] = append(members[g], t)
		}
	}
	out := make([]*store.Task, 0, len(tasks))
	for _, t := range tasks {
		l, ok := links[t.ID]
		if !ok {
			out = append(out, t)
			continue
		}
		g := group{l.root, t.Pinned}
		chainOrder(members[g], links)
		out = append(out, members[g]...)
		delete(members, g)
	}
	return out
}

// chainOrder sorts one stack's cards in place into chains, each from its tip
// down toward the base, one after another in the order their tips appear. A
// card on several chains goes with the last, so a fork's branches stay whole.
func chainOrder(members []*store.Task, links map[string]stackLink) {
	hasChild := map[*store.Task]bool{}
	for _, t := range members {
		if p := links[t.ID].parent; p != nil {
			hasChild[p] = true
		}
	}
	chain, n := map[*store.Task]int{}, 0
	for _, t := range members {
		if hasChild[t] {
			continue
		}
		for p := t; p != nil; p = links[p.ID].parent {
			chain[p] = n
		}
		n++
	}
	slices.SortStableFunc(members, func(a, b *store.Task) int {
		return cmp.Or(chain[a]-chain[b], links[b.ID].depth-links[a.ID].depth)
	})
}

// hasStack is whether any of tasks is in a stack.
func hasStack(tasks []*store.Task, links map[string]stackLink) bool {
	return slices.ContainsFunc(tasks, func(t *store.Task) bool { _, ok := links[t.ID]; return ok })
}

// railed adds the stack rail to the left of tasks[j]'s card, which is the
// card already drawn one cell narrower than the column. Cards in no stack get
// a blank gutter so the column stays aligned.
func (m Model) railed(card string, tasks []*store.Task, j int, links map[string]stackLink) string {
	rows := strings.Split(card, "\n")
	gutter := func(int) string { return " " }
	if l, ok := links[tasks[j].ID]; ok {
		var above, below *store.Task
		if j > 0 {
			above = tasks[j-1]
		}
		if j+1 < len(tasks) {
			below = tasks[j+1]
		}
		last := len(rows) - 1
		w := ansi.StringWidth(rows[last])
		// The hint goes in the bottom border, not a row of its own: mouse
		// hit-testing assumes every card is cardHeight rows. Cards too narrow
		// to keep the far corner and an ellipsis go without.
		if hint := m.stackHint(tasks[j], l, below); hint != "" && w >= 8 {
			label := " " + ansi.Truncate(hint, w-6, "…") + " "
			end := 2 + ansi.StringWidth(label)
			rows[last] = ansi.Cut(rows[last], 0, 2) + dim.Render(label) + ansi.Cut(rows[last], end, w)
		}
		style, rail, top, base, end := dim, "┆", "╷", "└", "╵"
		if l.ready {
			style, rail, top, base, end = idle, "┃", "╻", "┗", "╹"
		}
		startsHere := above == nil || links[above.ID].parent != tasks[j]
		gutter = func(i int) string {
			switch {
			case i == 0 && startsHere:
				return style.Render(top)
			case i == last && l.parent == nil:
				return style.Render(base)
			case i == last && below != l.parent:
				return style.Render(end)
			}
			return style.Render(rail)
		}
	}
	for i := range rows {
		rows[i] = gutter(i) + rows[i]
	}
	return strings.Join(rows, "\n")
}

// stackHint is what the bottom border of a stacked card says: where the stack
// carries on when the PR below isn't the next card, or the branch the base of
// the stack targets when that isn't the default.
func (m Model) stackHint(t *store.Task, l stackLink, below *store.Task) string {
	if l.parent != nil {
		if l.parent == below {
			return ""
		}
		hint := fmt.Sprintf("▶ #%d", l.parent.PR.Number)
		if parentCol := m.columnOf(l.parent); parentCol != m.columnOf(t) {
			if col, _, ok := m.snap.Board.Column(parentCol); ok {
				hint += " · " + col.Name
			}
		}
		return hint
	}
	if base := m.nonDefaultBase(t); base != "" {
		return "▶ " + base
	}
	return ""
}

// nonDefaultBase is the branch t's PR targets, or "" when that is the
// board's default base branch.
func (m Model) nonDefaultBase(t *store.Task) string {
	if t.PR.Base == "" || isDefaultBranch(t.PR.Base, m.snap.Board.DefaultBaseBranch) {
		return ""
	}
	return t.PR.Base
}

// isDefaultBranch is whether branch is def, the board's default base branch.
// With none set, main and master count as default.
func isDefaultBranch(branch, def string) bool {
	branch, def = strings.TrimPrefix(branch, "origin/"), strings.TrimPrefix(def, "origin/")
	return branch == def || def == "" && (branch == "main" || branch == "master")
}
