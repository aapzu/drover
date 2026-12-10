package ui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/aapzu/drover/internal/tmux"
)

// liveExitKey leaves live mode and the assistant panel; it matches tmux.DetachKey.
// Option chords can't be reserved: macOS types them as characters such as å.
const liveExitKey = "ctrl+q"

var tmuxKeyNames = map[string]string{
	"enter":     "Enter",
	"tab":       "Tab",
	"shift+tab": "BTab",
	"backspace": "BSpace",
	"delete":    "DC",
	"esc":       "Escape",
	"up":        "Up",
	"down":      "Down",
	"left":      "Left",
	"right":     "Right",
	"home":      "Home",
	"end":       "End",
	"pgup":      "PPage",
	"pgdown":    "NPage",
	"insert":    "IC",
	" ":         "Space",
}

// tmuxKey translates a key press into either literal text or a tmux key name.
func tmuxKey(msg tea.KeyMsg) (literal, key string) {
	if msg.Type == tea.KeyRunes && !msg.Alt {
		return string(msg.Runes), ""
	}
	if msg.Type == tea.KeySpace && !msg.Alt {
		return " ", ""
	}
	var mods strings.Builder
	s := msg.String()
	for _, p := range []struct{ tea, tmux string }{{"alt+", "M-"}, {"ctrl+", "C-"}, {"shift+", "S-"}} {
		if name, ok := tmuxKeyNames[s]; ok {
			return "", mods.String() + name
		}
		if rest, ok := strings.CutPrefix(s, p.tea); ok {
			mods.WriteString(p.tmux)
			s = rest
		}
	}
	switch {
	case tmuxKeyNames[s] != "":
		s = tmuxKeyNames[s]
	case len(s) >= 2 && s[0] == 'f' && s[1] >= '1' && s[1] <= '9':
		s = "F" + s[1:]
	case len([]rune(s)) != 1:
		return "", ""
	}
	return "", mods.String() + s
}

func keyJobFor(session string, msg tea.KeyMsg) (job keyJob, ok bool) {
	job = keyJob{session: session}
	if msg.Paste {
		job.paste = string(msg.Runes)
		return job, true
	}
	job.literal, job.key = tmuxKey(msg)
	return job, job.literal != "" || job.key != ""
}

const (
	sendWait  = 300 * time.Millisecond
	echoDelay = 15 * time.Millisecond
)

// afterSent runs capture once the keys behind done have reached tmux, so it
// sees their effect however slowly tmux takes them. A nil done runs it at once.
func afterSent(done <-chan struct{}, capture tea.Cmd) tea.Cmd {
	if capture == nil || done == nil {
		return capture
	}
	return func() tea.Msg {
		select {
		case <-done:
		case <-time.After(sendWait):
		}
		time.Sleep(echoDelay)
		return capture()
	}
}

func wheelJob(session string, up bool, x, y int) keyJob {
	code := 65
	if up {
		code = 64
	}
	return sgrMouseJob(session, code, x, y, true)
}

func pageJob(session string, up bool) keyJob {
	if up {
		return keyJob{session: session, key: tmuxKeyNames["pgup"]}
	}
	return keyJob{session: session, key: tmuxKeyNames["pgdown"]}
}

// mouseJob reports a click, release or drag to the agent as an SGR mouse
// sequence at pane cell (x, y), 1-based.
func mouseJob(session string, msg tea.MouseMsg, x, y int) keyJob {
	code := 3
	switch msg.Button {
	case tea.MouseButtonLeft:
		code = 0
	case tea.MouseButtonMiddle:
		code = 1
	case tea.MouseButtonRight:
		code = 2
	}
	if msg.Shift {
		code |= 4
	}
	if msg.Alt {
		code |= 8
	}
	if msg.Ctrl {
		code |= 16
	}
	if msg.Action == tea.MouseActionMotion {
		code |= 32
	}
	return sgrMouseJob(session, code, x, y, msg.Action != tea.MouseActionRelease)
}

func sgrMouseJob(session string, code, x, y int, down bool) keyJob {
	final := "M"
	if !down {
		final = "m"
	}
	return keyJob{session: session, literal: fmt.Sprintf("\x1b[<%d;%d;%d%s", code, x, y, final)}
}

type keyJob struct {
	session, literal, key, paste string
	done                         chan struct{}
}

// keySender sends keystrokes to tmux one at a time, in order, merging runs
// of typed text into one send-keys call.
type keySender struct {
	jobs    chan keyJob
	errs    chan error
	deliver func(keyJob) error
}

func newKeySender() *keySender {
	s := newKeySenderWith(deliverToTmux)
	go s.loop()
	return s
}

func newKeySenderWith(deliver func(keyJob) error) *keySender {
	return &keySender{jobs: make(chan keyJob, 512), errs: make(chan error, 1), deliver: deliver}
}

func deliverToTmux(j keyJob) error {
	switch {
	case j.paste != "":
		return tmux.Paste(j.session, j.paste)
	case j.literal != "":
		return tmux.SendLiteral(j.session, j.literal)
	}
	return tmux.SendKey(j.session, j.key)
}

// send queues j and returns a channel that closes once tmux has it.
func (s *keySender) send(j keyJob) <-chan struct{} {
	j.done = make(chan struct{})
	s.jobs <- j
	return j.done
}

// sendDroppable queues a job that may be lost, like a pointer motion, so a
// slow tmux never stalls the UI behind a full queue.
func (s *keySender) sendDroppable(j keyJob) {
	select {
	case s.jobs <- j:
	default:
	}
}

func (s *keySender) loop() {
	if s.deliver == nil {
		s.deliver = deliverToTmux
	}
	var next *keyJob
	for {
		var j keyJob
		if next != nil {
			j, next = *next, nil
		} else {
			j = <-s.jobs
		}
		waiting := []chan struct{}{j.done}
	merge:
		for j.literal != "" {
			select {
			case n := <-s.jobs:
				if n.literal != "" && n.session == j.session {
					j.literal += n.literal
					waiting = append(waiting, n.done)
					continue
				}
				next = &n
				break merge
			default:
				break merge
			}
		}
		if err := s.deliver(j); err != nil {
			select {
			case s.errs <- err:
			default:
			}
		}
		for _, d := range waiting {
			if d != nil {
				close(d)
			}
		}
	}
}

// liveTickMsg carries the live-mode session it was started for, so a loop left
// over from an earlier session stops.
type liveTickMsg struct{ gen int }

const (
	liveTickFast = 100 * time.Millisecond
	liveTickSlow = 250 * time.Millisecond
)

func liveTick(gen int, every time.Duration) tea.Cmd {
	return tea.Tick(every, func(time.Time) tea.Msg { return liveTickMsg{gen} })
}

// syncFocus tells the engine which card you're attached to or typing into
// in live mode.
func (m *Model) syncFocus() {
	want := m.attached
	if m.mode == modeLive {
		if t := m.current(); t != nil {
			want = t.ID
		}
	}
	if want != m.focused {
		m.focused = want
		m.eng.SetFocused(want)
	}
}

func (m Model) startLive() (Model, tea.Cmd) {
	t := m.current()
	if t == nil {
		return m, nil
	}
	if _, ok := m.liveSession(t.ID); !ok {
		m.setFlash("No running agent to type into. Press r to start or resume it.")
		return m, nil
	}
	m.liveQuick = m.mode == modeQuick
	m.mode = modeLive
	m.liveGen++
	m.previewSame = false
	if m.prefs.HidePreview {
		m.prefs.HidePreview = false
		m.savePrefs()
	}
	cmd := m.requestPreview(nil)
	return m, tea.Batch(liveTick(m.liveGen, liveTickFast), cmd)
}

func (m Model) leaveLiveCmd() tea.Cmd {
	if t := m.current(); t != nil {
		return m.discardSilent(t.ID)
	}
	return nil
}

func (m Model) updateLive(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case liveExitKey:
		cmd := m.leaveLiveCmd()
		m.mode = modeBoard
		if m.liveQuick {
			m.mode = modeQuick
		}
		return m, cmd
	case paletteKey:
		return m, tea.Batch(m.leaveLiveCmd(), m.openPalette())
	}
	if msg.Type == tea.KeyCtrlZ {
		return m, nil
	}
	t := m.current()
	if t == nil {
		return m, nil
	}
	name, ok := m.liveSession(t.ID)
	if !ok {
		m.setFlash("No running agent here. Ctrl-q returns to the board.")
		return m, nil
	}
	job, ok := keyJobFor(name, msg)
	if !ok {
		return m, nil
	}
	done := m.keys.send(job)
	m.previewScroll = 0
	cmd := m.requestPreview(done)
	return m, cmd
}
