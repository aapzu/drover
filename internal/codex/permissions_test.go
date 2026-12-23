package codex

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func screenFile(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestMenuPreset(t *testing.T) {
	menu, inPlan := screenFile(t, "permissions"), screenFile(t, "permissions-plan")
	for name, tc := range map[string]struct {
		screen, mode, key string
		current           bool
	}{
		"asks you":                       {menu, "acceptEdits", "1", false},
		"current":                        {menu, "auto", "2", true},
		"full access":                    {menu, "bypassPermissions", "3", false},
		"plan":                           {menu, "plan", "4", false},
		"current in plan mode":           {inPlan, "bypassPermissions", "3", true},
		"no menu":                        {screenFile(t, "approval"), "acceptEdits", "", false},
		"a menu quoted above the prompt": {menu + "\n› Ask Codex to do anything\n  ? for shortcuts\n", "auto", "", false},
	} {
		label, _ := Preset(tc.mode)
		if key, current := menuPreset(tc.screen, label); key != tc.key || current != tc.current {
			t.Errorf("%s: %q is key %q, current %v; want %q, %v", name, label, key, current, tc.key, tc.current)
		}
	}
	if m := confirmRow.FindStringSubmatch(screenFile(t, "full-access")); m == nil || m[1] != "1" {
		t.Errorf("full access confirmation: %q, want key 1", m)
	}
}

func TestScreenAsks(t *testing.T) {
	approval := screenFile(t, "approval")
	if !ScreenAsks(approval) {
		t.Error("an approval prompt asks you")
	}
	network := strings.Replace(approval, "Would you like to run the following command?", `Do you want to approve network access to "example.com"?`, 1)
	if network == approval || !ScreenAsks(network) {
		t.Error("a network access prompt asks you")
	}
	for _, name := range []string{"permissions", "permissions-plan", "full-access"} {
		if ScreenAsks(screenFile(t, name)) {
			t.Errorf("%s isn't an approval prompt", name)
		}
	}
	if ScreenAsks(strings.TrimSpace(approval) + "\n• Working\n") {
		t.Error("a question scrolled past isn't waiting any more")
	}
}
