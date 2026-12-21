package ui

import (
	"io"
	"reflect"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/aapzu/drover/internal/harness"
)

const (
	extendedKeysOn = "\x1b[>4;1m"
	// ExtendedKeysOff is written once the program exits.
	ExtendedKeysOff = "\x1b[>4;0m"
)

// enableExtendedKeys is also needed after an attach: tmux resets the mode when
// its client exits.
func enableExtendedKeys() tea.Msg {
	io.WriteString(terminalOut, extendedKeysOn)
	return nil
}

const motionInterval = 16 * time.Millisecond

// NewFilter is FilterKeys plus a drop of mouse motion that follows another by
// less than motionInterval while a card or a divider is being dragged. The
// latest dropped motion is delivered once the interval has passed, so a drag
// that stops still ends where the pointer is.
func NewFilter() func(tea.Model, tea.Msg) tea.Msg {
	return newMotionFilter(time.Now, time.Sleep).filter
}

type motionFilter struct {
	now   func() time.Time
	sleep func(time.Duration)

	mu        sync.Mutex
	last      time.Time
	pending   *tea.MouseMsg
	scheduled bool
}

func newMotionFilter(now func() time.Time, sleep func(time.Duration)) *motionFilter {
	return &motionFilter{now: now, sleep: sleep}
}

func (f *motionFilter) filter(model tea.Model, msg tea.Msg) tea.Msg {
	mouse, ok := msg.(tea.MouseMsg)
	if !ok || mouse.Action != tea.MouseActionMotion {
		return FilterKeys(model, msg)
	}
	if m, ok := model.(Model); !ok || !m.drag.kind.throttled() {
		return msg
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if t := f.now(); t.Sub(f.last) >= motionInterval {
		f.last, f.pending = t, nil
		return msg
	}
	f.pending = &mouse
	if f.scheduled {
		return nil
	}
	f.scheduled = true
	return tea.BatchMsg{f.flush}
}

// flush delivers the latest motion dropped meanwhile, unless a later one has
// passed since.
func (f *motionFilter) flush() tea.Msg {
	f.sleep(motionInterval)
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.pending
	f.pending, f.scheduled = nil, false
	if p == nil {
		return nil
	}
	return *p
}

// FilterKeys turns the shift+enter sequences Bubble Tea doesn't parse into a
// newline shortcut for the running agent, or plain enter on the board.
func FilterKeys(model tea.Model, msg tea.Msg) tea.Msg {
	if !isShiftEnter(msg) {
		return msg
	}
	m, _ := model.(Model)
	if m.mode == modeLive {
		if t := m.current(); t != nil {
			if s := m.sessionFor(t); s != nil && s.Agent == harness.Codex {
				return tea.KeyMsg{Type: tea.KeyCtrlJ}
			}
		}
	}
	return tea.KeyMsg{Type: tea.KeyEnter, Alt: m.mode == modeLive || m.mode == modeAssistant}
}

// isShiftEnter matches by kind because Bubble Tea's unknown-CSI message type
// is unexported.
func isShiftEnter(msg tea.Msg) bool {
	v := reflect.ValueOf(msg)
	if v.Kind() != reflect.Slice || v.Type().Elem().Kind() != reflect.Uint8 {
		return false
	}
	switch string(v.Bytes()) {
	case "\x1b[27;2;13~", "\x1b[13;2u":
		return true
	}
	return false
}
