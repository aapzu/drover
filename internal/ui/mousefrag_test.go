package ui

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func runes(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }

var altBracket = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("["), Alt: true}

func TestSplitMouseReportBecomesAMouseEvent(t *testing.T) {
	wheelDown := tea.MouseMsg{X: 79, Y: 46, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown}
	tests := map[string]struct {
		keys []tea.KeyMsg
		want tea.MouseMsg
	}{
		"cut after the bracket":  {[]tea.KeyMsg{altBracket, runes("<65;80;47M")}, wheelDown},
		"cut twice":              {[]tea.KeyMsg{altBracket, runes("<65;8"), runes("0;47M")}, wheelDown},
		"cut after the escape":   {[]tea.KeyMsg{runes("[<65;80;47M")}, wheelDown},
		"release":                {[]tea.KeyMsg{altBracket, runes("<0;5;3m")}, tea.MouseMsg{X: 4, Y: 2, Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft}},
		"drag with shift":        {[]tea.KeyMsg{altBracket, runes("<38;5;3M")}, tea.MouseMsg{X: 4, Y: 2, Shift: true, Action: tea.MouseActionMotion, Button: tea.MouseButtonRight}},
		"motion without buttons": {[]tea.KeyMsg{altBracket, runes("<35;5;3M")}, tea.MouseMsg{X: 4, Y: 2, Action: tea.MouseActionMotion}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var f mouseFrag
			var out []tea.Msg
			for i, k := range tc.keys {
				var waiting bool
				out, waiting = f.feed(k)
				if last := i == len(tc.keys)-1; waiting == last {
					t.Fatalf("key %d: waiting = %v", i, waiting)
				}
			}
			if len(out) != 1 || out[0] != tc.want {
				t.Errorf("got %+v, want %+v", out, tc.want)
			}
		})
	}
}

func TestKeysThatAreNotAMouseReportAreTypedInOrder(t *testing.T) {
	tests := map[string][]tea.KeyMsg{
		"alt+[ then a letter":   {altBracket, runes("a")},
		"alt+[ then enter":      {altBracket, {Type: tea.KeyEnter}},
		"report that goes off":  {altBracket, runes("<65;"), runes("x")},
		"typed bracket and <":   {runes("[<"), runes("b")},
		"plain typing":          {runes("<65;80;47M")},
		"pasted report":         {{Type: tea.KeyRunes, Runes: []rune("[<65;80;47M"), Paste: true}},
		"alt+[ then alt+letter": {altBracket, {Type: tea.KeyRunes, Runes: []rune("<"), Alt: true}},
	}
	for name, keys := range tests {
		t.Run(name, func(t *testing.T) {
			var f mouseFrag
			var got []tea.Msg
			for _, k := range keys {
				out, _ := f.feed(k)
				got = append(got, out...)
			}
			if len(got) != len(keys) {
				t.Fatalf("got %d messages, want %d: %+v", len(got), len(keys), got)
			}
			for i, k := range keys {
				if g, ok := got[i].(tea.KeyMsg); !ok || g.String() != k.String() || g.Paste != k.Paste {
					t.Errorf("message %d = %+v, want %+v", i, got[i], k)
				}
			}
		})
	}
}

func TestSplitWheelReportIsNotTypedIntoTheAssistant(t *testing.T) {
	fakePanel(t)
	m := open(t, assistantModel(t))
	m.assist.session = sessionRunning

	next, cmd := m.Update(altBracket)
	if cmd == nil {
		t.Error("a held key should arm its timeout")
	}
	next, _ = next.(Model).Update(runes("<65;80;47M"))
	if job, ok := sentJob(next.(Model)); ok {
		t.Errorf("the report was typed into the assistant: %+v", job)
	}
}

func TestHeldKeyIsTypedWhenNoReportFollows(t *testing.T) {
	fakePanel(t)
	m := open(t, assistantModel(t))
	m.assist.session = sessionRunning

	next, _ := m.Update(altBracket)
	m = next.(Model)
	if _, ok := sentJob(m); ok {
		t.Fatal("alt+[ should wait for what follows")
	}
	next, _ = m.Update(mouseFragTimeoutMsg{gen: m.frag.gen - 1})
	if _, ok := sentJob(next.(Model)); ok {
		t.Fatal("a stale timeout should not release the key")
	}
	next, _ = m.Update(mouseFragTimeoutMsg{gen: m.frag.gen})
	if job, ok := sentJob(next.(Model)); !ok || job.key != "M-[" {
		t.Errorf("job = %+v, %v; want alt+[ sent to the assistant", job, ok)
	}
}
