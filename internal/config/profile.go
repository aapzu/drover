package config

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/aapzu/drover/internal/store"
)

// InitProfile gives a new profile's board the main board's settings and
// layout, copied once: after that the two boards are configured separately.
// The main board's cards are not copied.
func InitProfile(root string) error {
	if store.Profile() == "" {
		return nil
	}
	dir := store.Dir(root)
	for _, name := range []string{FileName, store.LayoutFile, "state.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, name := range []string{FileName, store.LayoutFile} {
		data, err := os.ReadFile(filepath.Join(store.MainDir(root), name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err := writeFile(filepath.Join(dir, name), data); err != nil {
			return err
		}
	}
	return nil
}
