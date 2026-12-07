package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/aapzu/drover/internal/store"
)

func TestInitProfileCopiesMainSettingsOnce(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	root := "/x/repo"
	main := store.MainDir(root)
	os.MkdirAll(main, 0o755)
	for name, data := range map[string]string{FileName: `{"maxConcurrent":3}`, "ui.json": `{"density":1}`, "state.json": `{"nextNumber":9}`} {
		os.WriteFile(filepath.Join(main, name), []byte(data), 0o644)
	}

	t.Setenv(store.ProfileVar, "review")
	if err := InitProfile(root); err != nil {
		t.Fatal(err)
	}
	dir := store.Dir(root)
	for name, want := range map[string]string{FileName: `{"maxConcurrent":3}`, "ui.json": `{"density":1}`} {
		if got, _ := os.ReadFile(filepath.Join(dir, name)); string(got) != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "state.json")); !os.IsNotExist(err) {
		t.Errorf("the main board's cards were copied: %v", err)
	}

	os.WriteFile(filepath.Join(dir, FileName), []byte(`{"maxConcurrent":1}`), 0o644)
	if err := InitProfile(root); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, FileName)); string(got) != `{"maxConcurrent":1}` {
		t.Errorf("the profile's own settings were overwritten: %s", got)
	}
}

func TestInitProfileLeavesTheMainBoardAlone(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv(store.ProfileVar, "")
	if err := InitProfile("/x/repo"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(store.Dir("/x/repo")); !os.IsNotExist(err) {
		t.Errorf("state dir created: %v", err)
	}
}

func TestInitProfileKeepsTheProfilesLayout(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	root := "/x/repo"
	os.MkdirAll(store.MainDir(root), 0o755)
	os.WriteFile(filepath.Join(store.MainDir(root), "ui.json"), []byte(`{"density":1}`), 0o644)

	t.Setenv(store.ProfileVar, "review")
	if err := InitProfile(root); err != nil {
		t.Fatal(err)
	}
	layout := filepath.Join(store.Dir(root), "ui.json")
	os.WriteFile(layout, []byte(`{"density":2}`), 0o644)
	if err := InitProfile(root); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(layout); string(got) != `{"density":2}` {
		t.Errorf("the profile's layout was overwritten: %s", got)
	}
}
