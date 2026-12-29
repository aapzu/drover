package config

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/aapzu/drover/internal/store"
)

// Layer is one of the two config files a setting can live in.
type Layer int

const (
	// Global is the config file for every repo.
	Global Layer = iota
	// Project is the config file of one repo; it wins over Global.
	Project
)

// Path is the layer's config file for the repo at root.
func (l Layer) Path(root string) string {
	if l == Project {
		return ProjectPath(root)
	}
	return GlobalPath()
}

func (l Layer) String() string {
	if l == Project {
		return "project"
	}
	return "global"
}

// ColumnLayer is the layer that holds the board: the project's when it defines
// columns, otherwise the global one.
func ColumnLayer(root string) Layer {
	if Sets(root, Project, []string{columnsKey}) {
		return Project
	}
	return Global
}

const (
	columnsKey    = "columns"
	prFlowKey     = "prFlow"
	reviewFlowKey = "reviewFlow"
)

// ColumnPath addresses a setting of the column with the given id, for Set,
// Unset and Sets.
func ColumnPath(id string, key ...string) []string {
	return append([]string{columnsKey, id}, key...)
}

// Set writes value at path in the layer's file and keeps the other keys in
// their order; the file is re-indented on write and created if missing. Setting
// a column or flow key in a layer that defines no columns first copies the
// default board into it. If the result no longer loads, the file is restored, or
// removed if it did not exist, and the error is returned.
func Set(root string, layer Layer, path []string, value any) error {
	raw, err := encodeValue(value)
	if err != nil {
		return err
	}
	return edit(root, layer, path, raw)
}

func encodeValue(value any) (json.RawMessage, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(buf.Bytes()), nil
}

// Unset removes path from the layer's file, so the value falls back to the
// other layer or the default.
func Unset(root string, layer Layer, path []string) error {
	return edit(root, layer, path, nil)
}

// Sets reports whether the layer's file sets path itself.
func Sets(root string, layer Layer, path []string) bool {
	data, err := os.ReadFile(layer.Path(root))
	if err != nil {
		return false
	}
	return sets(data, path)
}

func sets(data []byte, path []string) bool {
	members, err := parseObject(data)
	if err != nil || len(path) == 0 {
		return false
	}
	i := findMember(members, path[0])
	switch {
	case i < 0:
		return false
	case len(path) == 1:
		return true
	case path[0] == columnsKey && isArray(members[i].val):
		return setsInColumns(members[i].val, path[1:])
	}
	return sets(members[i].val, path[1:])
}

func setsInColumns(data []byte, path []string) bool {
	var elems []json.RawMessage
	if err := json.Unmarshal(data, &elems); err != nil {
		return false
	}
	j := findElement(elems, path[0])
	return j >= 0 && (len(path) == 1 || sets(elems[j], path[1:]))
}

func edit(root string, layer Layer, path []string, value json.RawMessage) error {
	if layer != Global && layer != Project {
		return fmt.Errorf("unknown layer %d", layer)
	}
	if len(path) == 0 {
		return errors.New("empty path")
	}
	return modify(root, layer, func(members []member) ([]member, error) {
		flow := isFlowKey(path[0]) && len(path) > 1
		if flow && layer == Project && value != nil {
			var err error
			if members, err = inheritFlow(root, members, path[0]); err != nil {
				return nil, err
			}
		}
		if isBoardKey(path[0]) && len(path) > 1 && value != nil && findMember(members, columnsKey) < 0 &&
			!(flow && findMember(members, path[0]) >= 0) {
			var err error
			if members, err = seedDefaultBoard(root, members); err != nil {
				return nil, err
			}
		}
		if slices.Equal(path, changesModePath) || slices.Equal(path, changesMessagePath) {
			return setChanges(members, path, value)
		}
		return setMember(members, path, value)
	})
}

// inheritFlow copies the global flow into a project config that has none: a
// layer holds a flow whole, so setting one key would drop its other targets.
func inheritFlow(root string, members []member, key string) ([]member, error) {
	if findMember(members, key) >= 0 {
		return members, nil
	}
	global, err := readMembers(root, Global)
	if err != nil {
		return nil, err
	}
	if i := findMember(global, key); i >= 0 {
		members = append(members, global[i])
	}
	return members, nil
}

var (
	changesModePath    = []string{prFlowKey, "changesRequestedMode"}
	changesMessagePath = []string{prFlowKey, "changesRequestedMessage"}
)

// setChanges sets the changes requested mode or message. A message without a
// mode means fix, so it spells out the default mode rather than turn that on.
func setChanges(members []member, path []string, value json.RawMessage) ([]member, error) {
	var flow PRFlow
	if i := findMember(members, prFlowKey); i >= 0 {
		if err := json.Unmarshal(members[i].val, &flow); err != nil {
			return nil, fmt.Errorf("%s: %w", prFlowKey, err)
		}
	}
	propose, err := encodeValue(ChangesModePropose)
	if err != nil {
		return nil, err
	}
	switch message := slices.Equal(path, changesMessagePath); {
	case message && value != nil && flow.Proposes():
		if members, err = setMember(members, changesModePath, propose); err != nil {
			return nil, err
		}
	case !message && value == nil && flow.ChangesRequestedMode != "" && flow.ChangesRequestedMessage != "":
		value = propose
	}
	return setMember(members, path, value)
}

// readMembers is what the layer's file holds; nothing when it doesn't exist.
func readMembers(root string, layer Layer) ([]member, error) {
	file := layer.Path(root)
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	members, err := parseObject(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return members, nil
}

// isBoardKey is a key of the board definition, which a layer holds whole.
func isBoardKey(key string) bool {
	return key == columnsKey || isFlowKey(key)
}

func isFlowKey(key string) bool { return key == prFlowKey || key == reviewFlowKey }

const labelColorsKey = "labelColors"

// SetsLabel reports whether the layer's file pins a color for label, ignoring
// case.
func SetsLabel(root string, layer Layer, label string) bool {
	key, err := labelKey(root, layer, label)
	return err == nil && key != ""
}

// labelKey is label as the layer's labelColors spells it, or "" when the layer
// doesn't pin it.
func labelKey(root string, layer Layer, label string) (string, error) {
	members, err := readMembers(root, layer)
	if err != nil {
		return "", err
	}
	i := findMember(members, labelColorsKey)
	if i < 0 {
		return "", nil
	}
	colors, err := parseObject(members[i].val)
	if err != nil {
		return "", fmt.Errorf("%s: %s: %w", layer.Path(root), labelColorsKey, err)
	}
	for _, c := range colors {
		if strings.EqualFold(store.NormalizeLabel(c.key), store.NormalizeLabel(label)) {
			return c.key, nil
		}
	}
	return "", nil
}

// SetLabelColor pins label's color in the layer's file, replacing an entry
// that spells the label in another case.
func SetLabelColor(root string, layer Layer, label, color string) error {
	key, err := labelKey(root, layer, label)
	if err != nil {
		return err
	}
	return Set(root, layer, []string{labelColorsKey, cmp.Or(key, store.NormalizeLabel(label))}, color)
}

// RenameLabel renames label's entry in both layers, or in neither when one
// can't be changed.
func RenameLabel(root, label, name string) error {
	return editLabel(root, label, func(layer Layer, key string) error {
		return modify(root, layer, func(members []member) ([]member, error) {
			i := findMember(members, labelColorsKey)
			if i < 0 {
				return members, nil
			}
			colors, err := parseObject(members[i].val)
			if err != nil {
				return nil, err
			}
			if j := findMember(colors, key); j >= 0 {
				colors[j].key = store.NormalizeLabel(name)
			}
			members[i].val, err = encodeObject(colors)
			return members, err
		})
	})
}

// RemoveLabel removes label's entry from both layers, or from neither when one
// can't be changed.
func RemoveLabel(root, label string) error {
	return editLabel(root, label, func(layer Layer, key string) error {
		return Unset(root, layer, []string{labelColorsKey, key})
	})
}

func editLabel(root, label string, change func(layer Layer, key string) error) error {
	global, err := labelKey(root, Global, label)
	if err != nil {
		return err
	}
	project, err := labelKey(root, Project, label)
	if err != nil {
		return err
	}
	if global == "" && project == "" {
		return nil
	}
	if project == "" {
		return change(Global, global)
	}
	file := Project.Path(root)
	old, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if err := change(Project, project); err != nil || global == "" {
		return err
	}
	if err := change(Global, global); err != nil {
		if undo := writeFile(file, old); undo != nil {
			return fmt.Errorf("%w (and restoring %s failed: %v)", err, file, undo)
		}
		return err
	}
	return nil
}

// WriteDefaultBoard copies the built-in board into the layer's file, unless it
// already defines columns.
func WriteDefaultBoard(root string, layer Layer) error {
	return modify(root, layer, func(members []member) ([]member, error) {
		if findMember(members, columnsKey) >= 0 {
			return members, nil
		}
		return seedDefaultBoard(root, members)
	})
}

// seedDefaultBoard adds the built-in columns, flows and archive setting the
// members lack. It refuses when the other layer already defines the columns,
// since a copy of the default would replace them.
func seedDefaultBoard(root string, members []member) ([]member, error) {
	for _, other := range []Layer{Global, Project} {
		if Sets(root, other, []string{columnsKey}) && findMember(members, columnsKey) < 0 {
			return nil, fmt.Errorf("the columns are defined in the %s config; edit them there", other)
		}
	}
	def := Default()
	for _, kv := range []struct {
		key string
		val any
	}{{columnsKey, def.Columns}, {prFlowKey, def.PRFlow}, {reviewFlowKey, def.ReviewFlow}, {"archiveDoneAfter", def.ArchiveDoneAfter}} {
		if findMember(members, kv.key) >= 0 {
			continue
		}
		raw, err := encodeValue(kv.val)
		if err != nil {
			return nil, err
		}
		members = append(members, member{kv.key, raw})
	}
	return members, nil
}

// modify rewrites the layer's file with change and restores it if the board no
// longer loads.
func modify(root string, layer Layer, change func([]member) ([]member, error)) error {
	file := layer.Path(root)
	old, err := os.ReadFile(file)
	missing := errors.Is(err, os.ErrNotExist)
	if err != nil && !missing {
		return err
	}
	members, err := parseObject(old)
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	members, err = change(members)
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	if missing && len(members) == 0 {
		return nil
	}
	data, err := formatFile(members)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	if err := writeFile(file, data); err != nil {
		return err
	}
	if _, _, err := Load(root); err != nil {
		var undo error
		if missing {
			undo = os.Remove(file)
		} else {
			undo = writeFile(file, old)
		}
		if undo != nil {
			return fmt.Errorf("%w (and restoring %s failed: %v)", err, file, undo)
		}
		return err
	}
	return nil
}

func writeFile(path string, data []byte) error {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// member is one key of a JSON object with its value left as raw bytes.
type member struct {
	key string
	val json.RawMessage
}

// parseObject splits a JSON object into its members. Empty input is an empty object.
func parseObject(data []byte) ([]member, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if tok != json.Delim('{') {
		return nil, errors.New("not a JSON object")
	}
	var members []member
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := tok.(string)
		if !ok {
			return nil, errors.New("object key is not a string")
		}
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return nil, err
		}
		members = append(members, member{key, val})
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("unexpected data after the JSON object")
	}
	return members, nil
}

func encodeObject(members []member) (json.RawMessage, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, m := range members {
		if i > 0 {
			buf.WriteByte(',')
		}
		key, err := json.Marshal(m.key)
		if err != nil {
			return nil, err
		}
		buf.Write(key)
		buf.WriteByte(':')
		buf.Write(m.val)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// formatFile writes the members with a two-space indent and a trailing
// newline.
func formatFile(members []member) ([]byte, error) {
	obj, err := encodeObject(members)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, obj, "", "  "); err != nil {
		return nil, err
	}
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}

// setMember sets the value at path, creating parent objects as needed. A nil
// value removes the key, and a parent left empty by that goes too.
func setMember(members []member, path []string, value json.RawMessage) ([]member, error) {
	i := findMember(members, path[0])
	if len(path) == 1 {
		if value == nil {
			return removeMember(members, i), nil
		}
		return upsert(members, i, path[0], value), nil
	}
	if path[0] == columnsKey && (i < 0 || isArray(members[i].val)) {
		var raw json.RawMessage
		if i >= 0 {
			raw = members[i].val
		}
		elems, err := setColumn(raw, path[1:], value)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path[0], err)
		}
		if elems == nil {
			return removeMember(members, i), nil
		}
		return upsert(members, i, path[0], elems), nil
	}
	var child []member
	if i >= 0 {
		var err error
		if child, err = parseObject(members[i].val); err != nil {
			return nil, fmt.Errorf("%s: %w", path[0], err)
		}
	}
	child, err := setMember(child, path[1:], value)
	if err != nil {
		return nil, err
	}
	if value == nil && len(child) == 0 {
		return removeMember(members, i), nil
	}
	obj, err := encodeObject(child)
	if err != nil {
		return nil, err
	}
	return upsert(members, i, path[0], obj), nil
}

// setColumn sets the value at path inside the columns element whose id is
// path[0]. The column must already exist and is never dropped.
func setColumn(raw json.RawMessage, path []string, value json.RawMessage) (json.RawMessage, error) {
	if len(path) < 2 {
		return nil, errors.New("address a setting of the column, not the whole column")
	}
	var elems []json.RawMessage
	if raw != nil {
		if err := json.Unmarshal(raw, &elems); err != nil {
			return nil, err
		}
	}
	j := -1
	for i, e := range elems {
		var el struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(e, &el); err != nil {
			return nil, fmt.Errorf("column %d is not an object with a string id", i)
		}
		if j < 0 && el.ID == path[0] {
			j = i
		}
	}
	var child []member
	switch {
	case j >= 0:
		var err error
		if child, err = parseObject(elems[j]); err != nil {
			return nil, fmt.Errorf("%s: %w", path[0], err)
		}
	case value == nil:
		return raw, nil
	default:
		return nil, fmt.Errorf("no column %q", path[0])
	}
	child, err := setMember(child, path[1:], value)
	if err != nil {
		return nil, err
	}
	obj, err := encodeObject(child)
	if err != nil {
		return nil, err
	}
	elems[j] = obj
	var buf bytes.Buffer
	buf.WriteByte('[')
	for i, e := range elems {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.Write(e)
	}
	buf.WriteByte(']')
	return buf.Bytes(), nil
}

func isArray(val json.RawMessage) bool {
	return bytes.HasPrefix(bytes.TrimSpace(val), []byte("["))
}

// findElement is the index of the element whose "id" is id, or -1.
func findElement(elems []json.RawMessage, id string) int {
	return slices.IndexFunc(elems, func(e json.RawMessage) bool {
		var el struct {
			ID string `json:"id"`
		}
		return json.Unmarshal(e, &el) == nil && el.ID == id
	})
}

func findMember(members []member, key string) int {
	return slices.IndexFunc(members, func(m member) bool { return m.key == key })
}

func removeMember(members []member, i int) []member {
	if i < 0 {
		return members
	}
	return slices.Delete(members, i, i+1)
}

func upsert(members []member, i int, key string, val json.RawMessage) []member {
	if i >= 0 {
		members[i].val = val
		return members
	}
	return append(members, member{key, val})
}
