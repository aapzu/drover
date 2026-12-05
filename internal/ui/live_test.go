package ui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func liveModel() Model {
	m := testModel(120, 40, 2, 1)
	m.keys = &keySender{jobs: make(chan keyJob, 4)}
	m.snap.Live = map[string]string{"c0-t0": "sess"}
	m.mode = modeLive
	return m
}

func TestLiveModeSendsTypedKeysToTheCardsAgent(t *testing.T) {
	m := liveModel()
	m.previewScroll = 5
	m, cmd := update(m, key("x"))
	job, ok := sentJob(m)
	if !ok || job.session != "sess" || job.literal != "x" {
		t.Errorf("job = %+v, %v", job, ok)
	}
	if m.previewScroll != 0 || cmd == nil {
		t.Errorf("previewScroll = %d, cmd nil = %v", m.previewScroll, cmd == nil)
	}

	m, _ = update(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a\nb"), Paste: true})
	if job, _ := sentJob(m); job.paste != "a\nb" {
		t.Errorf("paste job = %+v", job)
	}
}

func TestLiveModeWithoutARunningAgentSaysSoAndLeaves(t *testing.T) {
	m := liveModel()
	m.snap.Live = map[string]string{}
	m, _ = update(m, key("x"))
	if _, ok := sentJob(m); ok || !strings.Contains(m.flash, "No running agent") {
		t.Errorf("flash %q", m.flash)
	}
	m, _ = update(m, tea.KeyMsg{Type: tea.KeyCtrlQ})
	if m.mode != modeBoard {
		t.Errorf("mode = %v after ctrl+q", m.mode)
	}
}

func TestLiveModeSendsNamedKeys(t *testing.T) {
	for _, tt := range []struct {
		msg tea.KeyMsg
		key string
	}{
		{tea.KeyMsg{Type: tea.KeyEsc}, "Escape"},
		{tea.KeyMsg{Type: tea.KeyEnter}, "Enter"},
		{tea.KeyMsg{Type: tea.KeyCtrlC}, "C-c"},
	} {
		m, _ := update(liveModel(), tt.msg)
		if job, ok := sentJob(m); !ok || job.key != tt.key || job.session != "sess" {
			t.Errorf("%q: job = %+v, %v", tt.msg.String(), job, ok)
		}
		if m.mode != modeLive {
			t.Errorf("%q left live mode", tt.msg.String())
		}
	}
}

func TestLiveModeDropsKeysItCannotSend(t *testing.T) {
	for name, msg := range map[string]tea.KeyMsg{
		"ctrl+z":                       {Type: tea.KeyCtrlZ},
		"a chord tmux has no name for": {Type: tea.KeyRunes, Runes: []rune("ab"), Alt: true},
	} {
		t.Run(name, func(t *testing.T) {
			m, cmd := update(liveModel(), msg)
			if _, ok := sentJob(m); ok || cmd != nil || m.mode != modeLive {
				t.Errorf("sent %v, cmd nil %v, mode %v", ok, cmd == nil, m.mode)
			}
		})
	}
}

func TestCtrlQLeavesLiveModeAndDiscardsAnUntouchedCard(t *testing.T) {
	m := liveCard(t, "")
	m.mode = modeLive
	m.keys = &keySender{jobs: make(chan keyJob, 4)}
	m, cmd := update(m, tea.KeyMsg{Type: tea.KeyCtrlQ})
	if m.mode != modeBoard || cmd == nil || m.busy[m.current().ID].label != "discarding" {
		t.Errorf("mode %v cmd nil %v busy %v", m.mode, cmd == nil, m.busy)
	}
	if _, ok := sentJob(m); ok {
		t.Error("ctrl+q was sent to the agent")
	}

	titled := liveCard(t, "named")
	titled.mode = modeLive
	titled, cmd = update(titled, tea.KeyMsg{Type: tea.KeyCtrlQ})
	if titled.mode != modeBoard || cmd != nil {
		t.Errorf("a titled card: mode %v cmd nil %v", titled.mode, cmd == nil)
	}

	empty := liveModel()
	empty.snap.Tasks = nil
	empty, cmd = update(empty, tea.KeyMsg{Type: tea.KeyCtrlQ})
	if empty.mode != modeBoard || cmd != nil {
		t.Errorf("no card: mode %v cmd nil %v", empty.mode, cmd == nil)
	}
}

func TestCtrlKInLiveModeOpensThePaletteWithoutReachingTheAgent(t *testing.T) {
	m := liveModel()
	m.paletteInput = newPaletteInput()
	m, cmd := update(m, tea.KeyMsg{Type: tea.KeyCtrlK})
	if m.mode != modePalette || cmd == nil {
		t.Errorf("mode %v cmd nil %v", m.mode, cmd == nil)
	}
	if _, ok := sentJob(m); ok {
		t.Error("ctrl+k was sent to the agent")
	}
	m, _ = update(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.mode != modeBoard {
		t.Errorf("esc in the palette: mode %v", m.mode)
	}
}

func TestCtrlKInLiveModeDiscardsAnUntouchedCard(t *testing.T) {
	m := liveCard(t, "")
	m.mode = modeLive
	m.keys = &keySender{jobs: make(chan keyJob, 4)}
	m.paletteInput = newPaletteInput()
	m, cmd := update(m, tea.KeyMsg{Type: tea.KeyCtrlK})
	if m.mode != modePalette || cmd == nil || m.busy[m.current().ID].label != "discarding" {
		t.Errorf("mode %v cmd nil %v busy %v", m.mode, cmd == nil, m.busy)
	}
}

func TestLiveModeWithoutACardIgnoresKeys(t *testing.T) {
	m := liveModel()
	m.snap.Tasks = nil
	m, cmd := update(m, key("x"))
	if _, ok := sentJob(m); ok || cmd != nil || m.mode != modeLive {
		t.Errorf("sent %v cmd nil %v mode %v", ok, cmd == nil, m.mode)
	}
}

func TestStartLiveBeginsAGenerationAndCapturesRightAway(t *testing.T) {
	m := liveCard(t, "a")
	m.prefs.HidePreview = true
	m, cmd := m.startLive()
	if m.mode != modeLive || m.liveGen != 1 || m.prefs.HidePreview || cmd == nil {
		t.Fatalf("mode %v gen %d hidePreview %v", m.mode, m.liveGen, m.prefs.HidePreview)
	}
	var tick, capture bool
	for _, msg := range runCmds(cmd) {
		switch msg := msg.(type) {
		case liveTickMsg:
			tick = msg.gen == 1
		case previewMsg:
			capture = true
		}
	}
	if !tick || !capture {
		t.Errorf("tick for this generation %v, capture %v; want both", tick, capture)
	}
	if again, _ := m.startLive(); again.liveGen != 2 {
		t.Errorf("a second start reused generation %d", again.liveGen)
	}

	noCard, cmd := realModel(t).startLive()
	if noCard.mode != modeBoard || cmd != nil || noCard.liveGen != 0 {
		t.Errorf("no card: mode %v gen %d", noCard.mode, noCard.liveGen)
	}
}

func TestAfterSentCapturesOnceTheKeysHaveReachedTmux(t *testing.T) {
	capture := func() tea.Msg { return previewMsg{taskID: "x"} }
	if afterSent(make(chan struct{}), nil) != nil {
		t.Error("afterSent invented a command")
	}
	if got := afterSent(nil, capture)(); got.(previewMsg).taskID != "x" {
		t.Errorf("without keys to wait for, got %v", got)
	}

	done := make(chan struct{})
	captured := make(chan tea.Msg, 1)
	go func() { captured <- afterSent(done, capture)() }()
	select {
	case <-captured:
		t.Fatal("captured before the keys were sent")
	case <-time.After(50 * time.Millisecond):
	}
	close(done)
	select {
	case got := <-captured:
		if p, ok := got.(previewMsg); !ok || p.taskID != "x" {
			t.Errorf("afterSent returned %v", got)
		}
	case <-time.After(sendWait):
		t.Fatal("no capture after the keys were sent")
	}
}

func TestKeySenderClosesDoneForEveryJobMergedIntoASend(t *testing.T) {
	delivered := make(chan keyJob, 4)
	release := make(chan struct{})
	s := newKeySenderWith(func(j keyJob) error {
		<-release
		delivered <- j
		return nil
	})
	first := s.send(keyJob{session: "s", literal: "a"})
	second := s.send(keyJob{session: "s", literal: "b"})
	go s.loop()
	for _, done := range []<-chan struct{}{first, second} {
		select {
		case <-done:
			t.Fatal("done closed before delivery")
		case <-time.After(20 * time.Millisecond):
		}
	}
	close(release)
	for i, done := range []<-chan struct{}{first, second} {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("job %d: done never closed", i)
		}
	}
	if got := (<-delivered).literal; got != "ab" {
		t.Errorf("delivered %q, want the merged \"ab\"", got)
	}
}

func TestKeySenderReportsFailedSends(t *testing.T) {
	s := newKeySender()
	for _, job := range []keyJob{
		{session: "drover-no-such-session", literal: "hi"},
		{session: "drover-no-such-session", key: "Enter"},
		{session: "drover-no-such-session", paste: "a\nb"},
	} {
		s.send(job)
		select {
		case err := <-s.errs:
			if err == nil {
				t.Errorf("%+v: nil error reported", job)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%+v: no error reported", job)
		}
	}
}

func TestKeySenderKeepsOrderAndMergesOnlyTypedTextForOneSession(t *testing.T) {
	typed := func(session, text string) keyJob { return keyJob{session: session, literal: text} }
	tests := []struct {
		name string
		jobs []keyJob
		want []keyJob
	}{
		{"merges typed text", []keyJob{typed("s", "a"), typed("s", "b"), typed("s", "c")}, []keyJob{typed("s", "abc")}},
		{"a named key ends the run", []keyJob{typed("s", "a"), typed("s", "b"), {session: "s", key: "Enter"}, typed("s", "c")},
			[]keyJob{typed("s", "ab"), {session: "s", key: "Enter"}, typed("s", "c")}},
		{"another session's text is sent on its own", []keyJob{typed("s1", "a"), typed("s2", "b"), typed("s1", "c")},
			[]keyJob{typed("s1", "a"), typed("s2", "b"), typed("s1", "c")}},
		{"a paste is never merged", []keyJob{typed("s", "a"), {session: "s", paste: "p\nq"}, typed("s", "b")},
			[]keyJob{typed("s", "a"), {session: "s", paste: "p\nq"}, typed("s", "b")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			delivered := make(chan keyJob, len(tt.jobs))
			s := newKeySenderWith(func(j keyJob) error {
				j.done = nil
				delivered <- j
				return nil
			})
			for _, j := range tt.jobs {
				s.send(j)
			}
			go s.loop()

			for i, want := range tt.want {
				select {
				case got := <-delivered:
					if got != want {
						t.Errorf("send %d = %+v, want %+v", i, got, want)
					}
				case <-time.After(5 * time.Second):
					t.Fatalf("send %d never happened, want %+v", i, want)
				}
			}
			select {
			case extra := <-delivered:
				t.Errorf("unexpected extra send %+v", extra)
			case <-time.After(50 * time.Millisecond):
			}
		})
	}
}

func TestKeySenderReportsTheFirstFailureAndKeepsSending(t *testing.T) {
	delivered := make(chan keyJob, 4)
	s := newKeySenderWith(func(j keyJob) error {
		delivered <- j
		return errors.New("tmux is gone")
	})
	s.send(keyJob{session: "s", key: "Enter"})
	s.send(keyJob{session: "s", key: "Tab"})
	s.send(keyJob{session: "s", key: "Up"})
	go s.loop()

	for range 3 {
		select {
		case <-delivered:
		case <-time.After(5 * time.Second):
			t.Fatal("a failed send stopped the rest")
		}
	}
	select {
	case err := <-s.errs:
		if err == nil {
			t.Error("nil error reported")
		}
	default:
		t.Error("no error reported")
	}
}

func TestLiveTickSkipsCapturesWhileScrolledUp(t *testing.T) {
	captures := func(m Model) bool {
		_, cmd := update(m, liveTickMsg{gen: 2})
		return hasMsg(msgTypes(cmd), "previewMsg")
	}
	m := liveCard(t, "a")
	m.mode, m.liveGen = modeLive, 2
	if !captures(m) {
		t.Fatal("a tick at the bottom didn't capture")
	}
	m.previewScroll = 10
	if captures(m) {
		t.Error("a tick captured while scrolled up")
	}
}

func TestLiveTickSlowsDownWhileTheCaptureIsUnchanged(t *testing.T) {
	m := liveCard(t, "a")
	m.mode, m.liveGen = modeLive, 2
	m, _ = update(m, previewMsg{taskID: m.current().ID, at: time.Now(), content: "same"})
	m, _ = update(m, previewMsg{taskID: m.current().ID, at: time.Now(), content: "same"})
	if !m.previewSame {
		t.Fatal("an identical capture wasn't noticed")
	}
	m, _ = update(m, previewMsg{taskID: m.current().ID, at: time.Now(), content: "new"})
	if m.previewSame {
		t.Error("a changed capture still counts as unchanged")
	}
}

func TestDroppableJobsNeverBlockOnAFullQueue(t *testing.T) {
	s := &keySender{jobs: make(chan keyJob, 1)}
	s.sendDroppable(keyJob{literal: "a"})
	done := make(chan struct{})
	go func() { s.sendDroppable(keyJob{literal: "b"}); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("sendDroppable blocked on a full queue")
	}
	if j := <-s.jobs; j.literal != "a" {
		t.Errorf("queued job = %+v, want the first", j)
	}
}

func TestMovingTheSelectionCapturesTheNewCardAtOnce(t *testing.T) {
	m := testModel(120, 40, 1, 3)
	m.snap.Live = map[string]string{"c0-t0": "s0", "c0-t1": "s1"}

	m, cmd := update(m, key("j"))
	if m.current().ID != "c0-t1" || cmd == nil || !m.previewBusy {
		t.Fatalf("current %v, cmd nil %v, busy %v", m.current().ID, cmd == nil, m.previewBusy)
	}
	if p, ok := cmd().(previewMsg); !ok || p.taskID != "c0-t1" {
		t.Errorf("capture is for %+v", p)
	}

	if _, cmd := update(m, key("k")); cmd != nil {
		t.Error("a capture was started while one was running")
	}

	m.prefs.HidePreview = true
	m.previewBusy = false
	if _, cmd := update(m, key("j")); cmd != nil {
		t.Error("captured with the preview hidden")
	}
}

func TestStayingOnTheSameCardStartsNoCapture(t *testing.T) {
	m := testModel(120, 40, 1, 1)
	m.snap.Live = map[string]string{"c0-t0": "s0"}
	if m, cmd := update(m, key("j")); cmd != nil || m.previewBusy {
		t.Errorf("cmd nil %v, busy %v", cmd == nil, m.previewBusy)
	}
}

func TestACaptureWantedWhileOneRunsWaitsForTheKeysSentMeanwhile(t *testing.T) {
	m := liveModel()
	m.previewBusy = true
	sent := make(chan struct{})
	if cmd := m.requestPreview(sent); cmd != nil || !m.previewWanted || m.previewSent != sent {
		t.Fatalf("cmd nil %v, wanted %v", cmd == nil, m.previewWanted)
	}
	m, cmd := update(m, previewMsg{taskID: "c0-t0", at: time.Now()})
	if cmd == nil || m.previewSent != nil || m.previewWanted {
		t.Fatalf("cmd nil %v, sent %v, wanted %v", cmd == nil, m.previewSent, m.previewWanted)
	}
	got := make(chan tea.Msg, 1)
	go func() { got <- cmd() }()
	select {
	case <-got:
		t.Fatal("the follow-up capture did not wait for the keys")
	case <-time.After(50 * time.Millisecond):
	}
	close(sent)
	select {
	case <-got:
	case <-time.After(sendWait):
		t.Fatal("no follow-up capture after the keys were sent")
	}
}
