package ui

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/aapzu/drover/internal/config"
	"github.com/aapzu/drover/internal/harness"
)

// notInTheLists are the config keys with a screen of their own, or that stay
// in the file on purpose.
var notInTheLists = map[string]string{
	"labelColors":  "the Labels… screen edits it",
	"columns.*.id": "cards and flows refer to a column by its id, so it is fixed",
}

func init() {
	for _, field := range []string{"name", "type", "message", "targetColumn", "condition", "conditionScript", "script", "timeoutMinutes", "body", "title"} {
		for _, rows := range []string{"onEnter", "onTurnEnd"} {
			notInTheLists["columns.*.automations."+rows+".*."+field] = "only the opening prompt is editable"
		}
	}
}

// configKeys lists the JSON path of every setting in a config struct. A "*"
// stands for each element of an array.
func configKeys(t *testing.T, typ reflect.Type, path string) []string {
	t.Helper()
	join := func(key string) string { return strings.TrimPrefix(path+"."+key, ".") }
	switch typ.Kind() {
	case reflect.Pointer:
		return configKeys(t, typ.Elem(), path)
	case reflect.Struct:
		var keys []string
		for f := range typ.Fields() {
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			switch name {
			case "-":
			case "":
				t.Fatalf("%s.%s has no json name", typ, f.Name)
			default:
				keys = append(keys, configKeys(t, f.Type, join(name))...)
			}
		}
		return keys
	case reflect.Slice:
		if typ.Elem().Kind() == reflect.Struct {
			return configKeys(t, typ.Elem(), join("*"))
		}
	case reflect.Map:
		if typ.Elem() == reflect.TypeFor[config.AgentSettings]() {
			var keys []string
			for _, name := range harness.Names[1:] {
				keys = append(keys, configKeys(t, typ.Elem(), join(name))...)
			}
			return keys
		}
	}
	if typ.Kind() == reflect.Slice || typ.Kind() == reflect.Map {
		if k := typ.Elem().Kind(); k != reflect.String {
			t.Fatalf("%s is a %s, which configKeys can't look into: teach it to", path, typ)
		}
	}
	return []string{path}
}

func editableKeys() []string {
	var keys []string
	for _, opt := range configOptions {
		keys = append(keys, strings.Join(opt.path, "."))
	}
	for _, opt := range columnOptions {
		if opt.kind != optPrompt {
			keys = append(keys, strings.Join(config.ColumnPath("*", opt.key...), "."))
		}
	}
	return keys
}

func TestEveryConfigKeyIsEditable(t *testing.T) {
	keys := configKeys(t, reflect.TypeFor[config.Board](), "")
	editable := editableKeys()
	for _, key := range keys {
		if !slices.Contains(editable, key) && notInTheLists[key] == "" {
			t.Errorf("config key %s can't be changed in the settings view: add it to the options in config.go or columns.go, or say why not in notInTheLists", key)
		}
		if slices.Contains(editable, key) && notInTheLists[key] != "" {
			t.Errorf("%s is in both the options and notInTheLists", key)
		}
	}
	for _, key := range editable {
		if !slices.Contains(keys, key) {
			t.Errorf("the settings view edits %s, which is not a config key", key)
		}
	}
	for key := range notInTheLists {
		if !slices.Contains(keys, key) {
			t.Errorf("notInTheLists has %s, which is not a config key", key)
		}
	}
}

// samples are the values for keys that don't take just any text.
var samples = map[string]any{
	"archiveDoneAfter": "30d",
	"reviewRepos":      []string{"acme/infra", "acme/app"},
	"assistantTools":   []string{"mcp__slack__read"},
	"color":            "#112233",
	"effort":           "high",
	"effortOverride":   "high",
	"permissionMode":   "auto",
}

// sampleValue is a value for a setting that differs from its current one.
func sampleValue(t *testing.T, path []string, kind optKind, choices []string, current any) any {
	t.Helper()
	if v, ok := samples[path[len(path)-1]]; ok {
		return v
	}
	switch kind {
	case optToggle:
		return !current.(bool)
	case optNumber:
		return current.(int) + 3
	case optChoice:
		return nextChoice(choices, current.(string))
	case optLines:
		return []string{"one", "two"}
	case optColumn:
		if current == "waiting-for-me" {
			return "executing"
		}
		return "waiting-for-me"
	}
	return "sample"
}

// typeSample puts v in the input of the setting being edited and returns the
// key that saves it.
func typeSample(m *Model, kind optKind, v any) tea.KeyMsg {
	switch {
	case kind == optColumn:
		m.configTarget = v.(string)
	case kind.boxed():
		m.configBox.SetValue(configText(v))
		return ctrlS
	default:
		m.configInput.SetValue(configText(v))
	}
	return keyPress("enter")
}

func TestConfigOptionsReadBackWhatTheySave(t *testing.T) {
	for _, opt := range configOptions {
		t.Run(opt.name, func(t *testing.T) {
			root := newRoot(t)
			m := selectOption(t, configModel(t, root), opt.name)
			want := sampleValue(t, opt.path, opt.kind, opt.choices, opt.get(m.snap.Board))
			m = pressConfig(t, m, keyPress("enter"))
			if m.configEditing {
				save := typeSample(&m, opt.kind, want)
				m = pressConfig(t, m, save)
			}
			board, _, err := config.Load(root)
			if err != nil {
				t.Fatal(err)
			}
			if got := opt.get(board); !reflect.DeepEqual(got, want) {
				t.Errorf("read %v after saving %v, flash %q", got, want, m.flash)
			}
		})
	}
}

func TestColumnOptionsReadBackWhatTheySave(t *testing.T) {
	for _, opt := range columnOptions {
		t.Run(opt.name, func(t *testing.T) {
			root := newRoot(t)
			writeGlobalConfig(t, `{"columns": [{"id": "first", "name": "First"}, {"id": "c", "name": "C"}, {"id": "executing", "name": "E"}, {"id": "waiting-for-me", "name": "W"}]}`)
			m := openColumn(t, configModel(t, root), "c", opt.name)
			col, _, _ := m.snap.Board.Column("c")
			want := sampleValue(t, opt.key, opt.kind, opt.values, opt.get(col))
			m = pressColumns(t, m, keyPress("enter"))
			if m.columnEditing {
				save := typeSample(&m, opt.kind, want)
				m = pressColumns(t, m, save)
			}
			board, _, err := config.Load(root)
			if err != nil {
				t.Fatal(err)
			}
			col, _, _ = board.Column("c")
			if got := opt.get(col); !reflect.DeepEqual(got, want) {
				t.Errorf("read %v after saving %v, flash %q", got, want, m.flash)
			}
		})
	}
}

func TestConfigBoardOptionsComeLast(t *testing.T) {
	flow := ""
	for _, opt := range configOptions {
		switch {
		case opt.board && flowHeadings[opt.path[0]] == "":
			t.Errorf("%s: flow %s has no heading", opt.name, opt.path[0])
		case opt.board:
			flow = opt.path[0]
		case flow != "":
			t.Errorf("%s: flow options must come last, renderConfig groups them by position", opt.name)
		}
	}
}
