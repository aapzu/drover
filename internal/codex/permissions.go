package codex

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/aapzu/drover/internal/tmux"
)

// Preset is the row of Codex's /permissions menu that gives mode the settings
// modeArgs launches it with.
func Preset(mode string) (label string, ok bool) {
	switch mode {
	case "plan":
		return "Read Only", true
	case "default", "acceptEdits":
		return "Ask for approval", true
	case "auto":
		return "Approve for me", true
	case "bypassPermissions":
		return "Full Access", true
	}
	return "", false
}

const (
	menuTitle   = "Update Model Permissions"
	fullConfirm = "Yes, continue anyway"
)

var (
	menuRow    = regexp.MustCompile(`^[›\s]*(\d)\. (.+?)( \(current\))?(?:\s{2,}|$)`)
	confirmRow = regexp.MustCompile(`(\d)\. ` + fullConfirm)
)

// menuPreset finds label in the /permissions menu open on screen: the key that
// picks it, and whether it is the current one. key is "" when it isn't there.
func menuPreset(screen, label string) (key string, current bool) {
	_, menu, ok := cutLast(screen, menuTitle)
	if !ok || Composing(menu) {
		return "", false
	}
	for line := range strings.Lines(menu) {
		if m := menuRow.FindStringSubmatch(strings.TrimRight(line, "\n ")); m != nil && m[2] == label {
			return m[1], m[3] != ""
		}
	}
	return "", false
}

func cutLast(s, sep string) (before, after string, ok bool) {
	if i := strings.LastIndex(s, sep); i >= 0 {
		return s[:i], s[i+len(sep):], true
	}
	return s, "", false
}

// menuWait is how long SwitchPreset waits for each screen of the menu.
var menuWait = 5 * time.Second

// SwitchPreset gives the Codex waiting at its prompt in the tmux session name
// the permissions of mode's preset, through /permissions as you would. It
// reopens the menu after picking, until the menu shows the preset as current.
func SwitchPreset(name, mode string) error {
	label, ok := Preset(mode)
	if !ok {
		return fmt.Errorf("Codex has no preset for %s", mode)
	}
	for range 2 {
		if _, err := awaitScreen(name, Composing); err != nil {
			return errors.New("it shows something other than its prompt")
		}
		if err := tmux.SendText(name, "/permissions"); err != nil {
			return err
		}
		screen, err := awaitScreen(name, func(s string) bool { key, _ := menuPreset(s, label); return key != "" })
		if err != nil {
			tmux.SendKey(name, "Escape")
			return fmt.Errorf("its /permissions menu doesn't show %q", label)
		}
		key, current := menuPreset(screen, label)
		if current {
			if err := tmux.SendKey(name, "Escape"); err != nil {
				return err
			}
			_, err := awaitScreen(name, Composing)
			return err
		}
		if err := tmux.SendLiteral(name, key); err != nil {
			return err
		}
		screen, err = awaitScreen(name, func(s string) bool {
			return confirmRow.MatchString(s) || !strings.Contains(s, menuTitle) && Composing(s)
		})
		if err != nil {
			tmux.SendKey(name, "Escape")
			return err
		}
		if m := confirmRow.FindStringSubmatch(screen); m != nil {
			if err := tmux.SendLiteral(name, m[1]); err != nil {
				return err
			}
			if _, err := awaitScreen(name, func(s string) bool { return !confirmRow.MatchString(s) }); err != nil {
				tmux.SendKey(name, "Escape")
				return err
			}
		}
	}
	return fmt.Errorf("its /permissions menu doesn't show %q as current", label)
}

// awaitScreen returns the first screen of name that shows what ready looks for.
func awaitScreen(name string, ready func(string) bool) (string, error) {
	deadline := time.Now().Add(menuWait)
	for {
		screen, err := tmux.Screen(name)
		if err != nil {
			return "", err
		}
		if ready(screen) {
			return screen, nil
		}
		if time.Now().After(deadline) {
			return "", errors.New("its screen didn't change")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// ScreenAsks reports whether screen shows Codex asking you to approve
// something, such as a command, which its rollout doesn't record.
func ScreenAsks(screen string) bool {
	screen = strings.TrimSpace(screen)
	return strings.Contains(screen, "Would you like to ") &&
		strings.Contains(screen[strings.LastIndexByte(screen, '\n')+1:], "esc to cancel")
}
