package ui

import (
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/aapzu/drover/internal/harness"
	"github.com/aapzu/drover/internal/store"
)

type csiMsg []byte

func captureTerminal(t *testing.T) *strings.Builder {
	t.Helper()
	var term strings.Builder
	terminalOut = &term
	t.Cleanup(func() { terminalOut = os.Stdout })
	return &term
}

func TestFilterKeysShiftEnter(t *testing.T) {
	cases := []struct {
		name string
		mode mode
		seq  string
		alt  bool
	}{
		{"live modifyOtherKeys", modeLive, "\x1b[27;2;13~", true},
		{"live csi u", modeLive, "\x1b[13;2u", true},
		{"assistant", modeAssistant, "\x1b[27;2;13~", true},
		{"board", modeBoard, "\x1b[27;2;13~", false},
	}
	for _, c := range cases {
		m := testModel(120, 40, 2, 0)
		m.mode = c.mode
		got, ok := FilterKeys(m, csiMsg(c.seq)).(tea.KeyMsg)
		if !ok || got.Type != tea.KeyEnter || got.Alt != c.alt {
			t.Errorf("%s: got %#v", c.name, got)
		}
	}
}

func TestLiveShiftEnterSendsAgentNewline(t *testing.T) {
	for _, tc := range []struct{ agent, want string }{
		{harness.Codex, "C-j"},
		{harness.Claude, "M-Enter"},
	} {
		for _, seq := range []string{"\x1b[27;2;13~", "\x1b[13;2u"} {
			m := liveModel()
			m.current().Sessions = map[string]*store.Session{store.MainSession: {Agent: tc.agent, Status: store.StatusRunning}}
			m, _ = update(m, FilterKeys(m, csiMsg(seq)))
			if job, ok := sentJob(m); !ok || job.key != tc.want {
				t.Errorf("%s %q sent %+v, want %s", tc.agent, seq, job, tc.want)
			}
		}
	}
}

func TestFilterKeysPassesOtherMessages(t *testing.T) {
	m := testModel(120, 40, 2, 0)
	m.mode = modeLive
	if _, ok := FilterKeys(m, csiMsg("\x1b[27;5;13~")).(csiMsg); !ok {
		t.Error("other CSI sequence was rewritten")
	}
	for _, msg := range []tea.Msg{tea.KeyMsg{Type: tea.KeyEnter}, tea.WindowSizeMsg{Width: 1}, "text"} {
		if got := FilterKeys(m, msg); !reflect.DeepEqual(got, msg) {
			t.Errorf("%#v changed to %#v", msg, got)
		}
	}
}

func TestFilterThrottlesDragMotionOnly(t *testing.T) {
	clock := time.Unix(1000, 0)
	filter := newMotionFilter(func() time.Time { return clock }, time.Sleep).filter
	dragging := Model{drag: dragState{kind: dragCard}}
	idle := Model{}

	if filter(dragging, mouseMotion(1, 1)) == nil {
		t.Fatal("the first motion was dropped")
	}
	clock = clock.Add(motionInterval / 2)
	if _, ok := filter(dragging, mouseMotion(2, 1)).(tea.BatchMsg); !ok {
		t.Error("a motion inside the interval passed")
	}
	if filter(dragging, mousePress(2, 1)) == nil || filter(dragging, mouseRelease(2, 1)) == nil {
		t.Error("a press or release was dropped")
	}
	clock = clock.Add(motionInterval)
	if filter(dragging, mouseMotion(3, 1)) == nil {
		t.Error("a motion after the interval was dropped")
	}
	if filter(idle, mouseMotion(3, 1)) == nil || filter(Model{drag: dragState{kind: dragSelect}}, mouseMotion(3, 1)) == nil {
		t.Error("motion outside a followable drag was dropped")
	}
}

func TestFilterDeliversTheLastDroppedMotion(t *testing.T) {
	clock := time.Unix(1000, 0)
	f := newMotionFilter(func() time.Time { return clock }, func(time.Duration) {})
	dragging := Model{drag: dragState{kind: dragCard}}

	f.filter(dragging, mouseMotion(1, 1))
	clock = clock.Add(motionInterval / 4)
	batch, ok := f.filter(dragging, mouseMotion(2, 1)).(tea.BatchMsg)
	if !ok || len(batch) != 1 {
		t.Fatalf("a dropped motion scheduled %#v", batch)
	}
	clock = clock.Add(motionInterval / 4)
	if got := f.filter(dragging, mouseMotion(9, 4)); got != nil {
		t.Errorf("a second dropped motion scheduled another flush: %#v", got)
	}
	if got := batch[0](); !reflect.DeepEqual(got, mouseMotion(9, 4)) {
		t.Errorf("flush delivered %#v, want the latest motion", got)
	}

	f = newMotionFilter(func() time.Time { return clock }, func(time.Duration) {})
	clock = clock.Add(time.Second)
	f.filter(dragging, mouseMotion(1, 1))
	clock = clock.Add(motionInterval / 4)
	batch, _ = f.filter(dragging, mouseMotion(5, 5)).(tea.BatchMsg)
	if len(batch) != 1 {
		t.Fatal("a dropped motion scheduled no flush")
	}
	clock = clock.Add(2 * motionInterval)
	if f.filter(dragging, mouseMotion(6, 6)) == nil {
		t.Fatal("a motion after the interval was dropped")
	}
	if got := batch[0](); got != nil {
		t.Errorf("flush delivered %#v although a newer motion had passed", got)
	}
}

func TestNewFilterStillTurnsShiftEnterIntoEnter(t *testing.T) {
	filter := newMotionFilter(time.Now, time.Sleep).filter
	m := testModel(120, 40, 2, 0)
	m.mode = modeLive
	got, ok := filter(m, csiMsg("\x1b[27;2;13~")).(tea.KeyMsg)
	if !ok || got.Type != tea.KeyEnter || !got.Alt {
		t.Errorf("shift+enter became %#v", got)
	}
	for _, msg := range []tea.Msg{key("x"), mousePress(1, 1), mouse(tea.MouseActionPress, tea.MouseButtonWheelUp, 1, 1)} {
		if got := filter(m, msg); !reflect.DeepEqual(got, msg) {
			t.Errorf("%#v became %#v", msg, got)
		}
	}
}

func TestOnlyDragsThatFollowThePointerAreThrottled(t *testing.T) {
	want := map[dragKind]bool{
		dragPending: true, dragCard: true, dragColumn: true, dragPreview: true, dragLane: true, dragAssistant: true,
		dragNone: false, dragSelect: false, dragForward: false,
	}
	for kind, throttled := range want {
		if kind.throttled() != throttled {
			t.Errorf("dragKind %d throttled = %v, want %v", kind, kind.throttled(), throttled)
		}
	}
}
