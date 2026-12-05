package ui

import (
	"fmt"
	"testing"
	"time"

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
		"cut after the escape":   {[]tea.KeyMsg{{Type: tea.KeyEscape}, runes("[<65;80;47M")}, wheelDown},
		"escape already handled": {[]tea.KeyMsg{runes("[<65;80;47M")}, wheelDown},
		"after another report":   {[]tea.KeyMsg{altBracket, runes("<64;1;1M"), altBracket, runes("<65;80;47M")}, wheelDown},
		"release":                {[]tea.KeyMsg{altBracket, runes("<0;5;3m")}, tea.MouseMsg{X: 4, Y: 2, Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft}},
		"drag with shift":        {[]tea.KeyMsg{altBracket, runes("<38;5;3M")}, tea.MouseMsg{X: 4, Y: 2, Shift: true, Action: tea.MouseActionMotion, Button: tea.MouseButtonRight}},
		"motion ending in m":     {[]tea.KeyMsg{altBracket, runes("<32;5;3m")}, tea.MouseMsg{X: 4, Y: 2, Action: tea.MouseActionMotion, Button: tea.MouseButtonLeft}},
		"motion without buttons": {[]tea.KeyMsg{altBracket, runes("<35;5;3M")}, tea.MouseMsg{X: 4, Y: 2, Action: tea.MouseActionMotion}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			f := mouseFrag{mouseAt: time.Now()}
			var out []tea.Msg
			for _, k := range tc.keys {
				out, _ = f.feed(k)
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
		"escape then a letter":  {{Type: tea.KeyEscape}, runes("a")},
		"escape then alt+[":     {{Type: tea.KeyEscape}, altBracket},
		"alt+[ then enter":      {altBracket, {Type: tea.KeyEnter}},
		"report that goes off":  {altBracket, runes("<65;"), runes("x")},
		"typed bracket and <":   {runes("[<"), runes("b")},
		"plain typing":          {runes("<65;80;47M")},
		"pasted report":         {{Type: tea.KeyRunes, Runes: []rune("[<65;80;47M"), Paste: true}},
		"alt+[ then alt+letter": {altBracket, {Type: tea.KeyRunes, Runes: []rune("<"), Alt: true}},
	}
	for name, keys := range tests {
		t.Run(name, func(t *testing.T) {
			f := mouseFrag{mouseAt: time.Now()}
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

func TestEscapeIsNotHeldUnlessTheMouseJustMoved(t *testing.T) {
	var f mouseFrag
	if out, waiting := f.feed(tea.KeyMsg{Type: tea.KeyEscape}); waiting || len(out) != 1 {
		t.Errorf("out = %+v, waiting = %v; want the escape handled at once", out, waiting)
	}
}

func assistantJobs(m Model) (jobs []keyJob) {
	for {
		job, ok := sentJob(m)
		if !ok {
			return jobs
		}
		jobs = append(jobs, job)
	}
}

func TestSplitReportsReachTheAssistantPanelAsMouseEvents(t *testing.T) {
	fakePanel(t)
	m := open(t, assistantModel(t))
	m.assist.session, m.assist.history = sessionRunning, 100
	l := m.layout()
	wheelUp := tea.MouseMsg{X: l.boardW + 5, Y: l.bodyY + 4, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelUp}
	rest := runes(fmt.Sprintf("<64;%d;%dM", wheelUp.X+1, wheelUp.Y+1))

	send := func(msg tea.Msg) tea.Cmd {
		t.Helper()
		next, cmd := m.Update(msg)
		m = next.(Model)
		return cmd
	}
	if send(altBracket) == nil {
		t.Error("a held key should arm its timeout")
	}
	stale := mouseFragTimeoutMsg{gen: m.frag.gen}
	send(runes(string(rest.Runes[:4])))
	send(stale)
	send(runes(string(rest.Runes[4:])))
	if m.assist.scroll != 3 {
		t.Errorf("scroll = %d, want the wheel to scroll the panel by 3", m.assist.scroll)
	}

	send(wheelUp)
	send(tea.KeyMsg{Type: tea.KeyEscape})
	send(runes("[" + string(rest.Runes)))
	if !m.assist.open || m.assist.scroll != 9 {
		t.Errorf("open = %v, scroll = %d; want the escape of a report not to close the panel", m.assist.open, m.assist.scroll)
	}
	if jobs := assistantJobs(m); len(jobs) != 0 {
		t.Errorf("typed into the assistant: %+v", jobs)
	}
}

func TestHeldKeysAreTypedWhenNoReportFollows(t *testing.T) {
	fakePanel(t)
	m := open(t, assistantModel(t))
	m.assist.session = sessionRunning

	next, _ := m.Update(altBracket)
	m = next.(Model)
	if jobs := assistantJobs(m); len(jobs) != 0 {
		t.Fatalf("alt+[ should wait for what follows, sent %+v", jobs)
	}
	next, _ = m.Update(mouseFragTimeoutMsg{gen: m.frag.gen})
	m = next.(Model)
	if jobs := assistantJobs(m); len(jobs) != 1 || jobs[0].key != "M-[" {
		t.Errorf("jobs = %+v, want alt+[ after the timeout", jobs)
	}

	next, _ = m.Update(altBracket)
	next, _ = next.(Model).Update(runes("a"))
	if jobs := assistantJobs(next.(Model)); len(jobs) != 2 || jobs[0].key != "M-[" || jobs[1].literal != "a" {
		t.Errorf("jobs = %+v, want alt+[ then a", jobs)
	}
}
