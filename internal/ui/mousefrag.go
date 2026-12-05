package ui

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// mouseFrag puts back together SGR mouse reports that a terminal read cut in
// two. Bubble Tea parses each read on its own, so such a report arrives as
// alt+[ followed by the rest as typed text, which would otherwise be typed
// into the agent.
type mouseFrag struct {
	held []tea.KeyMsg
	buf  string
	gen  int
	// afterEsc is set while the only held key is an escape, whose report
	// continues with a typed "[".
	afterEsc bool
	mouseAt  time.Time
}

type mouseFragTimeoutMsg struct{ gen int }

// mouseFragTimeout is how long a key that could start a report waits for the rest.
const mouseFragTimeout = 50 * time.Millisecond

// mouseBurst is how long after a mouse event an escape may be the start of
// the next report. Any other escape is handled at once.
const mouseBurst = 200 * time.Millisecond

var (
	sgrReport        = regexp.MustCompile(`^<(\d+);(\d+);(\d+)([Mm])$`)
	sgrReportPartial = regexp.MustCompile(`^(<(\d+(;(\d+(;\d*)?)?)?)?)?$`)
)

// feed takes a key press and returns the messages to handle now. waiting
// means the key was held back as a possible piece of a mouse report.
func (f *mouseFrag) feed(msg tea.KeyMsg) (out []tea.Msg, waiting bool) {
	text := string(msg.Runes)
	typed := msg.Type == tea.KeyRunes && !msg.Paste
	switch {
	case len(f.held) == 0 && msg.Type == tea.KeyEscape && !msg.Alt && time.Since(f.mouseAt) < mouseBurst:
		f.afterEsc = true
	case f.afterEsc && typed && !msg.Alt && strings.HasPrefix(text, "["):
		f.afterEsc = false
		text = text[1:]
	case f.afterEsc:
		return append(f.flush(), msg), false
	case len(f.held) == 0 && typed && msg.Alt && text == "[":
		text = ""
	case len(f.held) == 0 && typed && !msg.Alt && strings.HasPrefix(text, "[<"):
		text = text[1:]
	case len(f.held) > 0 && typed && !msg.Alt:
	default:
		return append(f.flush(), msg), false
	}
	f.held = append(f.held, msg)
	f.buf += text
	if report := sgrReport.FindStringSubmatch(f.buf); report != nil {
		f.held, f.buf, f.mouseAt = nil, "", time.Now()
		return []tea.Msg{sgrMouseMsg(report)}, false
	}
	if sgrReportPartial.MatchString(f.buf) {
		return nil, true
	}
	return f.flush(), false
}

// flush gives back the held keys as the typing they turned out to be.
func (f *mouseFrag) flush() []tea.Msg {
	out := make([]tea.Msg, len(f.held))
	for i, k := range f.held {
		out[i] = k
	}
	f.held, f.buf, f.afterEsc = nil, "", false
	return out
}

// sgrMouseMsg decodes a report matched by sgrReport the way Bubble Tea does.
func sgrMouseMsg(report []string) tea.MouseMsg {
	code, _ := strconv.Atoi(report[1])
	x, _ := strconv.Atoi(report[2])
	y, _ := strconv.Atoi(report[3])
	msg := tea.MouseMsg{
		X: x - 1, Y: y - 1,
		Shift: code&4 != 0, Alt: code&8 != 0, Ctrl: code&16 != 0,
		Action: tea.MouseActionPress,
	}
	button := tea.MouseButton(code & 3)
	wheel := false
	switch {
	case code&128 != 0:
		msg.Button = tea.MouseButtonBackward + button
	case code&64 != 0:
		msg.Button = tea.MouseButtonWheelUp + button
		wheel = true
	case button == 3:
		msg.Action = tea.MouseActionRelease
	default:
		msg.Button = tea.MouseButtonLeft + button
	}
	switch {
	case wheel:
	case code&32 != 0:
		msg.Action = tea.MouseActionMotion
	case report[4] == "m":
		msg.Action = tea.MouseActionRelease
	}
	return msg
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var msgs []tea.Msg
	switch msg := msg.(type) {
	case tea.KeyMsg:
		var waiting bool
		msgs, waiting = m.frag.feed(msg)
		if waiting {
			m.frag.gen++
			gen := m.frag.gen
			return m, tea.Tick(mouseFragTimeout, func(time.Time) tea.Msg { return mouseFragTimeoutMsg{gen} })
		}
	case mouseFragTimeoutMsg:
		if msg.gen != m.frag.gen {
			return m, nil
		}
		msgs = m.frag.flush()
	case tea.MouseMsg:
		m.frag.mouseAt = time.Now()
		return m.update(msg)
	default:
		return m.update(msg)
	}
	if len(msgs) == 1 {
		return m.update(msgs[0])
	}
	var cmds []tea.Cmd
	for _, msg := range msgs {
		next, cmd := m.update(msg)
		m = next.(Model)
		cmds = append(cmds, cmd)
	}
	return m, tea.Batch(cmds...)
}
