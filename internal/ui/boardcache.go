package ui

import (
	"slices"
	"sync"
	"time"
	"unsafe"

	"github.com/aapzu/drover/internal/config"
	"github.com/aapzu/drover/internal/store"
)

// boardCache holds the stack links and each column's cards for one Update or
// one View, which ask for them many times over. It refills itself when the
// snapshot, a move in progress or what the board hides changes. It does not
// see a snapshot changed in place, so it must not outlive the call.
type boardCache struct {
	// Commands hold copies of the Model and run off the event loop.
	mu     sync.Mutex
	key    boardKey
	moves  map[string]op
	links  map[string]stackLink
	linked bool
	cards  map[string][]*store.Task
}

// boardKey is what the cached cards were built from, besides the moves.
type boardKey struct {
	tasks                    **store.Task
	n                        int
	board                    *config.Board
	at                       time.Time
	showArchived, showHidden bool
}

func (m Model) boardKey() boardKey {
	return boardKey{
		tasks:        unsafe.SliceData(m.snap.Tasks),
		n:            len(m.snap.Tasks),
		board:        m.snap.Board,
		at:           m.snap.At,
		showArchived: m.prefs.ShowArchived,
		showHidden:   m.prefs.ShowHidden,
	}
}

// sync empties the cache if it was filled from another board than m shows.
func (c *boardCache) sync(m Model) {
	key := m.boardKey()
	if c.cards != nil && c.key == key && c.sameMoves(m.busy) {
		return
	}
	c.key, c.links, c.linked = key, nil, false
	c.cards = map[string][]*store.Task{}
	c.moves = map[string]op{}
	for id, o := range m.busy {
		if o.column != "" {
			c.moves[id] = o
		}
	}
}

// sameMoves is whether busy moves the same cards to the same columns as when
// the cache was filled.
func (c *boardCache) sameMoves(busy map[string]op) bool {
	n := 0
	for id, o := range busy {
		if o.column == "" {
			continue
		}
		was, ok := c.moves[id]
		if !ok || was.column != o.column || !was.at.Equal(o.at) {
			return false
		}
		n++
	}
	return n == len(c.moves)
}

// stackLinks is the links of the board m shows; c must be locked and synced.
func (c *boardCache) stackLinks(m Model) map[string]stackLink {
	if !c.linked {
		c.links, c.linked = m.findStackLinks(), true
	}
	return c.links
}

// stackLinks finds the stacks among the board's tasks: a PR whose base is
// another open PR's head branch sits on top of it. Only cards in a stack get a
// link.
func (m Model) stackLinks() map[string]stackLink {
	c := m.cards
	if c == nil {
		return m.findStackLinks()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sync(m)
	return c.stackLinks(m)
}

// tasksIn is the cards of a column in the order the board shows them. The
// result is shared, so callers must not modify it.
func (m Model) tasksIn(colID string) []*store.Task {
	c := m.cards
	if c == nil {
		return m.sortTasksIn(colID, m.findStackLinks())
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sync(m)
	out, ok := c.cards[colID]
	if !ok {
		out = slices.Clip(m.sortTasksIn(colID, c.stackLinks(m)))
		c.cards[colID] = out
	}
	return out
}
