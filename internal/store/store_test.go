package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDirIsPerRoot(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/state")
	a, b := Dir("/x/repo"), Dir("/y/repo")
	if a == b || filepath.Dir(a) != "/state/drover" {
		t.Fatalf("Dir = %s, %s", a, b)
	}
}

func TestDirIsPerProfile(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/state")
	t.Setenv(ProfileVar, "")
	main := Dir("/x/repo")
	t.Setenv(ProfileVar, "review")
	if got := Dir("/x/repo"); got != main+"+review" || MainDir("/x/repo") != main {
		t.Fatalf("Dir = %s, MainDir = %s, main board = %s", got, MainDir("/x/repo"), main)
	}
}

func TestProfileEnvClearsTheProfileOnTheMainBoard(t *testing.T) {
	t.Setenv(ProfileVar, "")
	if got := ProfileEnv(); !reflect.DeepEqual(got, map[string]string{ProfileVar: ""}) {
		t.Errorf("ProfileEnv = %v", got)
	}
}

func TestCheckProfile(t *testing.T) {
	for _, name := range []string{"", "review", "a1", "my_board-2"} {
		if err := CheckProfile(name); err != nil {
			t.Errorf("%q: %v", name, err)
		}
	}
	for _, name := range []string{"1", "Review", "../x", "a/b", "a b", "-a"} {
		if CheckProfile(name) == nil {
			t.Errorf("%q accepted", name)
		}
	}
}

func TestAgentSessionPrefersMainThenAnyRunning(t *testing.T) {
	main := &Session{Key: MainSession, Status: StatusSuspended}
	other := &Session{Key: "other", Status: StatusRunning}
	idle := &Session{Key: "idle", Status: StatusSuspended}

	if got := (&Task{Sessions: map[string]*Session{MainSession: main, "other": other}}).AgentSession(); got != main {
		t.Errorf("with a main session got %+v", got)
	}
	if got := (&Task{Sessions: map[string]*Session{"idle": idle, "other": other}}).AgentSession(); got != other {
		t.Errorf("without a main session got %+v, want the running one", got)
	}
	if got := (&Task{Sessions: map[string]*Session{"idle": idle}}).AgentSession(); got != nil {
		t.Errorf("with nothing running got %+v", got)
	}
}

func TestSessionMovedFrom(t *testing.T) {
	for _, tc := range []struct {
		cwd, dir string
		want     bool
	}{
		{"", "/wt", false},
		{"/wt", "/wt", false},
		{"/root", "/wt", true},
	} {
		if got := (&Session{Cwd: tc.cwd}).MovedFrom(tc.dir); got != tc.want {
			t.Errorf("Cwd %q MovedFrom(%q) = %v, want %v", tc.cwd, tc.dir, got, tc.want)
		}
	}
}

func TestLoadWithoutAStateFileStartsEmpty(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	s, err := Load("/x/repo")
	if err != nil {
		t.Fatal(err)
	}
	if s.NextNumber != 1 || len(s.Tasks) != 0 {
		t.Errorf("Load = %+v", s)
	}
}

func TestLoadRejectsCorruptState(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	dir := Dir("/x/repo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stateFile(dir), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load("/x/repo"); err == nil {
		t.Fatal("Load accepted corrupt state")
	}
}

func TestLoadRaisesNextNumberToOne(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if err := (&State{}).Save("/x/repo"); err != nil {
		t.Fatal(err)
	}
	s, err := Load("/x/repo")
	if err != nil {
		t.Fatal(err)
	}
	if s.NextNumber != 1 {
		t.Errorf("NextNumber = %d, want 1", s.NextNumber)
	}
}

func TestSaveThenLoadRoundTrips(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	want := &State{NextNumber: 3, Tasks: []*Task{{
		ID: "a", Number: 2, Title: "one", ColumnID: "todo",
		PR:       &PR{Number: 7, Branch: "feature", Base: "parent-feature"},
		Agent:    "codex",
		Sessions: map[string]*Session{MainSession: {Key: MainSession, Status: StatusRunning, Agent: "codex"}},
	}}}
	if err := want.Save("/x/repo"); err != nil {
		t.Fatal(err)
	}
	got, err := Load("/x/repo")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Load = %+v, want %+v", got, want)
	}
	if _, err := os.Stat(stateFile(Dir("/x/repo")) + ".tmp"); !os.IsNotExist(err) {
		t.Errorf("temp file left behind: %v", err)
	}
}

// populate fills every field with a non-zero value, so a field Clone forgets to
// copy deeply shows up in TestCloneSharesNoMemory without being listed here.
func populate(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		populate(v.Elem())
	case reflect.Struct:
		if v.Type() == reflect.TypeFor[time.Time]() {
			v.Set(reflect.ValueOf(time.Unix(1700000000, 0)))
			return
		}
		for i := range v.NumField() {
			populate(v.Field(i))
		}
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		populate(v.Index(0))
	case reflect.Map:
		v.Set(reflect.MakeMap(v.Type()))
		key, val := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
		populate(key)
		populate(val)
		v.SetMapIndex(key, val)
	case reflect.String:
		v.SetString("x")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(1)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(1)
	case reflect.Float32, reflect.Float64:
		v.SetFloat(1)
	default:
		panic("populate: unsupported kind " + v.Kind().String())
	}
}

// shared returns the path of the first piece of memory a and b both point at.
// a and b must be deeply equal.
func shared(path string, a, b reflect.Value) string {
	switch a.Kind() {
	case reflect.Pointer:
		if a.Pointer() == b.Pointer() {
			return path
		}
		return shared("*"+path, a.Elem(), b.Elem())
	case reflect.Struct:
		if a.Type() == reflect.TypeFor[time.Time]() {
			return ""
		}
		for i := range a.NumField() {
			if p := shared(path+"."+a.Type().Field(i).Name, a.Field(i), b.Field(i)); p != "" {
				return p
			}
		}
	case reflect.Slice:
		if a.Len() > 0 && a.Index(0).Addr().UnsafePointer() == b.Index(0).Addr().UnsafePointer() {
			return path
		}
		for i := range min(a.Len(), b.Len()) {
			if p := shared(path+"[]", a.Index(i), b.Index(i)); p != "" {
				return p
			}
		}
	case reflect.Map:
		if a.Pointer() == b.Pointer() {
			return path
		}
		for _, k := range a.MapKeys() {
			if p := shared(path+"{}", a.MapIndex(k), b.MapIndex(k)); p != "" {
				return p
			}
		}
	}
	return ""
}

func TestCloneSharesNoMemory(t *testing.T) {
	orig := &Task{}
	populate(reflect.ValueOf(orig).Elem())
	c := orig.Clone()
	if !reflect.DeepEqual(orig, c) {
		t.Fatalf("Clone changed values:\n got %+v\nwant %+v", c, orig)
	}
	if p := shared("Task", reflect.ValueOf(orig).Elem(), reflect.ValueOf(c).Elem()); p != "" {
		t.Errorf("Clone still shares memory with the original at %s", p)
	}
}

func TestCloneOfAnEmptyTaskStaysEmpty(t *testing.T) {
	c := (&Task{}).Clone()
	if c.Issue != nil || c.PR != nil || len(c.Sessions) != 0 || len(c.Log) != 0 {
		t.Errorf("Clone invented data: %+v", c)
	}
}

func TestFailedSaveKeepsThePreviousState(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if err := (&State{NextNumber: 2}).Save("/x/repo"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(stateFile(Dir("/x/repo"))+".tmp", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := (&State{NextNumber: 9}).Save("/x/repo"); err == nil {
		t.Fatal("Save succeeded despite the blocked temp file")
	}
	got, err := Load("/x/repo")
	if err != nil {
		t.Fatal(err)
	}
	if got.NextNumber != 2 {
		t.Errorf("NextNumber = %d, want the previously saved 2", got.NextNumber)
	}
}

func TestDirFallsBackToTheHomeStateDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, xdg := range []string{"", "relative/state"} {
		t.Setenv("XDG_STATE_HOME", xdg)
		if got := filepath.Dir(Dir("/x/repo")); got != filepath.Join(home, ".local", "state", "drover") {
			t.Errorf("XDG_STATE_HOME=%q: state dir under %s", xdg, got)
		}
	}
}

func TestByNumber(t *testing.T) {
	two := &Task{Number: 2}
	s := &State{Tasks: []*Task{{Number: 1}, two, {Number: 3, Quick: true}}}
	if got := s.ByNumber(3); got != nil {
		t.Errorf("ByNumber(3) = %+v, want nil for a quick task", got)
	}
	if got := s.ByNumber(2); got != two {
		t.Errorf("ByNumber(2) = %+v", got)
	}
	if got := s.ByNumber(9); got != nil {
		t.Errorf("ByNumber(9) = %+v, want nil", got)
	}
}

func TestOwnerMembersAndDriver(t *testing.T) {
	owner := &Task{ID: "o"}
	a := &Task{ID: "a", GroupID: "o"}
	b := &Task{ID: "b", GroupID: "o"}
	other := &Task{ID: "x"}
	orphan := &Task{ID: "orphan", GroupID: "gone"}
	tasks := []*Task{owner, a, other, b, orphan}

	if got := Owner(tasks, a); got != owner {
		t.Errorf("Owner(a) = %+v", got)
	}
	if got := Owner(tasks, owner); got != owner {
		t.Errorf("Owner(owner) = %+v", got)
	}
	if got := Owner(tasks, orphan); got != orphan {
		t.Errorf("Owner of a card whose owner is gone = %+v, want itself", got)
	}
	if got := Members(tasks, owner); !reflect.DeepEqual(got, []*Task{owner, a, b}) {
		t.Errorf("Members = %+v", got)
	}

	for _, tc := range []struct {
		active string
		want   *Task
	}{
		{"", owner},
		{"b", b},
		{"o", owner},
		{"x", owner},
		{"gone", owner},
	} {
		owner.ActiveCard = tc.active
		if got := Driver(tasks, owner); got != tc.want {
			t.Errorf("ActiveCard %q: Driver = %s, want %s", tc.active, got.ID, tc.want.ID)
		}
	}
}

func TestAddLogKeepsTheNewestEntries(t *testing.T) {
	task := &Task{}
	for i := range maxLog + 5 {
		task.AddLog(fmt.Sprint(i))
	}
	if len(task.Log) != maxLog {
		t.Fatalf("len(Log) = %d, want %d", len(task.Log), maxLog)
	}
	if first, last := task.Log[0].Text, task.Log[maxLog-1].Text; first != "5" || last != fmt.Sprint(maxLog+4) {
		t.Errorf("kept %s..%s", first, last)
	}
}

func TestSetMode(t *testing.T) {
	s := &Session{}
	before := time.Now()
	s.SetMode("plan")
	if s.ModeSetAt.Before(before) {
		t.Errorf("SetMode left ModeSetAt at %v, so an older mode in the transcript would undo it", s.ModeSetAt)
	}
	if s.PermissionMode != "plan" || s.ModeInherited {
		t.Errorf("SetMode(plan) = %q, inherited %v", s.PermissionMode, s.ModeInherited)
	}
	s.SetMode("")
	if s.PermissionMode != "" || !s.ModeInherited {
		t.Errorf("SetMode(\"\") = %q, inherited %v", s.PermissionMode, s.ModeInherited)
	}
}

func TestPRIsReview(t *testing.T) {
	var none *PR
	for _, tc := range []struct {
		pr   *PR
		want bool
	}{{none, false}, {&PR{}, false}, {&PR{Review: true}, true}} {
		if got := tc.pr.IsReview(); got != tc.want {
			t.Errorf("%+v IsReview = %v, want %v", tc.pr, got, tc.want)
		}
	}
}

func TestSaveSkipsTheWriteWhenNothingChanged(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	s := &State{NextNumber: 2, Tasks: []*Task{{ID: "a", Number: 1, Title: "one"}}}
	if err := s.Save("/x/repo"); err != nil {
		t.Fatal(err)
	}
	file := stateFile(Dir("/x/repo"))
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(file, old, old); err != nil {
		t.Fatal(err)
	}
	if err := s.Save("/x/repo"); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(file); !info.ModTime().Equal(old) {
		t.Error("an unchanged state was written again")
	}

	s.Tasks[0].Title = "two"
	if err := s.Save("/x/repo"); err != nil {
		t.Fatal(err)
	}
	if got, _ := Load("/x/repo"); got.Tasks[0].Title != "two" {
		t.Errorf("title = %q after a change", got.Tasks[0].Title)
	}

	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := s.Save("/x/repo"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); err != nil {
		t.Errorf("a deleted state file was not rewritten: %v", err)
	}
}

func TestPRWithoutABaseLoads(t *testing.T) {
	var pr PR
	if err := json.Unmarshal([]byte(`{"url":"u","number":7,"branch":"feature","state":"OPEN"}`), &pr); err != nil {
		t.Fatal(err)
	}
	if pr.Base != "" || pr.Branch != "feature" {
		t.Errorf("pr = %+v", pr)
	}
}

func BenchmarkSaveUnchanged(b *testing.B) {
	b.Setenv("XDG_STATE_HOME", b.TempDir())
	s := &State{NextNumber: 300}
	for i := range 240 {
		s.Tasks = append(s.Tasks, &Task{ID: fmt.Sprint(i), Number: i, Title: "task", Prompt: "a prompt that is long enough to matter"})
	}
	b.ResetTimer()
	for range b.N {
		if err := s.Save("/x/repo"); err != nil {
			b.Fatal(err)
		}
	}
}

func TestSaveWritesAgainWhenTheRootChanges(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	s := &State{NextNumber: 2}
	if err := s.Save("/x/a"); err != nil {
		t.Fatal(err)
	}
	if err := s.Save("/x/b"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stateFile(Dir("/x/b"))); err != nil {
		t.Errorf("unchanged state was not written for a new root: %v", err)
	}
}

func TestLoadedStateIsNotRewrittenUntilItChanges(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if err := (&State{NextNumber: 2, Tasks: []*Task{{ID: "a"}}}).Save("/x/repo"); err != nil {
		t.Fatal(err)
	}
	file := stateFile(Dir("/x/repo"))
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(file, old, old); err != nil {
		t.Fatal(err)
	}
	s, err := Load("/x/repo")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Save("/x/repo"); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(file); !info.ModTime().Equal(old) {
		t.Error("a loaded, unchanged state was rewritten")
	}
}

func TestSaveRetriesAfterAFailedWrite(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	s := &State{NextNumber: 2}
	file := stateFile(Dir("/x/repo"))
	if err := os.MkdirAll(file+".tmp", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := s.Save("/x/repo"); err == nil {
		t.Fatal("Save wrote over a directory")
	}
	if err := os.Remove(file + ".tmp"); err != nil {
		t.Fatal(err)
	}
	if err := s.Save("/x/repo"); err != nil {
		t.Fatal(err)
	}
	if got, err := Load("/x/repo"); err != nil || got.NextNumber != 2 {
		t.Errorf("retry did not write the state: %+v, %v", got, err)
	}
}

func archivedCard(id string, n int) *Task {
	return &Task{ID: id, Number: n, Archived: true}
}

func TestFreezeMovesWholeGroupsToTheArchiveFile(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	s := &State{NextNumber: 6, Tasks: []*Task{
		{ID: "live", Number: 1},
		archivedCard("old", 2),
		archivedCard("owner", 3),
		{ID: "member", Number: 4, GroupID: "owner", Archived: true},
		archivedCard("kept", 5),
	}}
	moved := s.Freeze(func(group []*Task) bool { return group[0].ID != "kept" && group[0].Archived })
	if moved != 3 {
		t.Fatalf("Freeze moved %d cards, want 3", moved)
	}
	if err := s.Save("/x/repo"); err != nil {
		t.Fatal(err)
	}

	got, err := Load("/x/repo")
	if err != nil {
		t.Fatal(err)
	}
	ids := func(tasks []*Task) (out []string) {
		for _, t := range tasks {
			out = append(out, t.ID)
		}
		return out
	}
	if want := []string{"live", "kept"}; !reflect.DeepEqual(ids(got.Tasks), want) {
		t.Errorf("Tasks = %v, want %v", ids(got.Tasks), want)
	}
	if want := []string{"old", "owner", "member"}; !reflect.DeepEqual(ids(got.Archive), want) {
		t.Errorf("Archive = %v, want %v", ids(got.Archive), want)
	}
	if got.ByNumber(4) == nil {
		t.Error("ByNumber doesn't find an archived card")
	}
}

func TestThawMovesCopiesOfTheGroupBack(t *testing.T) {
	owner, member, other := archivedCard("owner", 1), &Task{ID: "member", Number: 2, GroupID: "owner", Archived: true}, archivedCard("other", 3)
	s := &State{Archive: []*Task{owner, member, other}}

	got := s.Thaw("member")
	if got == nil || got == member || got.ID != "member" {
		t.Fatalf("Thaw = %p, want a copy of member", got)
	}
	if len(s.Tasks) != 2 || s.Tasks[0] == owner || s.Tasks[0].ID != "owner" {
		t.Errorf("Tasks = %+v, want copies of the owner and member", s.Tasks)
	}
	if len(s.Archive) != 1 || s.Archive[0] != other {
		t.Errorf("Archive = %+v, want only the other card", s.Archive)
	}
	if s.Thaw("member") != nil {
		t.Error("a card thawed twice")
	}
}

func TestACardInBothFilesLoadsOnceFromTheState(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	s := &State{NextNumber: 2, Archive: []*Task{archivedCard("a", 1)}}
	s.archiveDirty = true
	if err := s.Save("/x/repo"); err != nil {
		t.Fatal(err)
	}
	s.Tasks = []*Task{{ID: "a", Number: 1, Title: "restored"}}
	s.archiveDirty = false
	if err := s.Save("/x/repo"); err != nil {
		t.Fatal(err)
	}

	got, err := Load("/x/repo")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Tasks) != 1 || got.Tasks[0].Title != "restored" || len(got.Archive) != 0 {
		t.Fatalf("Tasks = %+v, Archive = %+v", got.Tasks, got.Archive)
	}
	if err := got.Save("/x/repo"); err != nil {
		t.Fatal(err)
	}
	if ids := archivedIDs(t); len(ids) != 0 {
		t.Errorf("archive.json still holds %v", ids)
	}
}

func TestAnUnchangedArchiveIsNotRewritten(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	s := &State{NextNumber: 2, Tasks: []*Task{archivedCard("a", 1), {ID: "b", Number: 2}}}
	s.Freeze(func(group []*Task) bool { return group[0].Archived })
	if err := s.Save("/x/repo"); err != nil {
		t.Fatal(err)
	}
	file := archiveFile(Dir("/x/repo"))
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(file, old, old); err != nil {
		t.Fatal(err)
	}

	loaded, _ := Load("/x/repo")
	loaded.Tasks[0].Title = "changed"
	if err := loaded.Save("/x/repo"); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(file); !info.ModTime().Equal(old) {
		t.Error("a save that changed only active cards rewrote archive.json")
	}
}

func TestNoArchiveFileWithoutArchivedCards(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	s := &State{NextNumber: 2, Tasks: []*Task{{ID: "a", Number: 1}}}
	if err := s.Save("/x/repo"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(archiveFile(Dir("/x/repo"))); err == nil {
		t.Error("archive.json was written with nothing archived")
	}
}

func TestArchiveSurvivesAMissingStateFile(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	s := &State{NextNumber: 4, Tasks: []*Task{archivedCard("a", 3)}}
	s.Freeze(func(group []*Task) bool { return true })
	if err := s.Save("/x/repo"); err != nil {
		t.Fatal(err)
	}
	dir := Dir("/x/repo")
	if err := os.Remove(stateFile(dir)); err != nil {
		t.Fatal(err)
	}
	got, err := Load("/x/repo")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Archive) != 1 || got.NextNumber != 4 {
		t.Fatalf("Archive = %+v, NextNumber = %d, want the archived card and 4", got.Archive, got.NextNumber)
	}

	if err := os.Remove(archiveFile(dir)); err != nil {
		t.Fatal(err)
	}
	if err := got.Save("/x/repo"); err != nil {
		t.Fatal(err)
	}
	if !exists(archiveFile(dir)) {
		t.Error("a deleted archive.json was not rewritten")
	}
}

func TestAFailedSaveNeverLosesAMovingCard(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	dir := Dir("/x/repo")
	s := &State{NextNumber: 2, Tasks: []*Task{archivedCard("a", 1)}}
	if err := s.Save("/x/repo"); err != nil {
		t.Fatal(err)
	}
	inBothOrEither := func(when string) {
		t.Helper()
		got, err := Load("/x/repo")
		if err != nil || got.ByNumber(1) == nil {
			t.Fatalf("%s: the card was lost: %+v, %v", when, got, err)
		}
	}

	s.Freeze(func([]*Task) bool { return true })
	os.MkdirAll(archiveFile(dir)+".tmp", 0o755)
	if err := s.Save("/x/repo"); err == nil {
		t.Fatal("Save wrote archive.json over a directory")
	}
	inBothOrEither("a failed freeze")
	os.Remove(archiveFile(dir) + ".tmp")
	if err := s.Save("/x/repo"); err != nil {
		t.Fatal(err)
	}
	if got, _ := Load("/x/repo"); len(got.Tasks) != 0 || len(got.Archive) != 1 {
		t.Fatalf("after the retry Tasks = %+v, Archive = %+v", got.Tasks, got.Archive)
	}

	s.Thaw("a")
	os.MkdirAll(stateFile(dir)+".tmp", 0o755)
	if err := s.Save("/x/repo"); err == nil {
		t.Fatal("Save wrote state.json over a directory")
	}
	inBothOrEither("a failed thaw")
	os.Remove(stateFile(dir) + ".tmp")
	if err := s.Save("/x/repo"); err != nil {
		t.Fatal(err)
	}
	if got, _ := Load("/x/repo"); len(got.Tasks) != 1 || len(got.Archive) != 0 {
		t.Fatalf("after the retry Tasks = %+v, Archive = %+v", got.Tasks, got.Archive)
	}
}

// archivedIDs reads archive.json directly, without Load's dedupe.
func archivedIDs(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(archiveFile(Dir("/x/repo")))
	if err != nil {
		t.Fatal(err)
	}
	var a archive
	if err := json.Unmarshal(data, &a); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, task := range a.Tasks {
		ids = append(ids, task.ID)
	}
	return ids
}

// frozenState saves a state with a live card "live" and card "x" in archive.json.
func frozenState(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	s := &State{NextNumber: 3, Tasks: []*Task{{ID: "live", Number: 1}, archivedCard("x", 2)}}
	s.Freeze(func(group []*Task) bool { return group[0].Archived })
	if err := s.Save("/x/repo"); err != nil {
		t.Fatal(err)
	}
}

func mustKeep(t *testing.T, when string) {
	t.Helper()
	got, err := Load("/x/repo")
	if err != nil || got.ByNumber(2) == nil {
		t.Fatalf("%s: card x is in neither file: %+v, %v", when, got, err)
	}
}

func TestAnUnreadableArchiveFailsTheLoadAndIsKept(t *testing.T) {
	for name, content := range map[string]string{"corrupt": `{"tasks":[`, "empty": ""} {
		t.Run(name, func(t *testing.T) {
			frozenState(t)
			file := archiveFile(Dir("/x/repo"))
			os.WriteFile(file, []byte(content), 0o644)
			if _, err := Load("/x/repo"); err == nil || !strings.Contains(err.Error(), file) || !strings.Contains(err.Error(), `{"tasks":[]}`) {
				t.Errorf("Load = %v, want an error naming %s with guidance", err, file)
			}
			if data, _ := os.ReadFile(file); string(data) != content {
				t.Errorf("archive.json was changed to %q", data)
			}
		})
	}
}

func TestAMissingArchiveFailsTheLoad(t *testing.T) {
	frozenState(t)
	os.Remove(archiveFile(Dir("/x/repo")))
	if _, err := Load("/x/repo"); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Errorf("Load = %v, want an error about the missing archive.json", err)
	}
}

func TestTwoProcessesNeverLoseAThawedCard(t *testing.T) {
	frozenState(t)
	a, _ := Load("/x/repo")
	b, _ := Load("/x/repo")
	if b.Thaw("x") == nil {
		t.Fatal("x was not archived")
	}
	if err := b.Save("/x/repo"); err != nil {
		t.Fatal(err)
	}
	a.Tasks[0].Title = "changed"
	if err := a.Save("/x/repo"); err != nil {
		t.Fatal(err)
	}
	mustKeep(t, "a stale process saved after another thawed x")
}

func TestAThawBeforeAFailedFirstSaveKeepsTheCard(t *testing.T) {
	frozenState(t)
	s, _ := Load("/x/repo")
	s.Tasks = append(s.Tasks, archivedCard("y", 3))
	s.Freeze(func(group []*Task) bool { return group[0].ID == "y" })
	s.Thaw("x")
	tmp := stateFile(Dir("/x/repo")) + ".tmp"
	os.MkdirAll(tmp, 0o755)
	if err := s.Save("/x/repo"); err == nil {
		t.Fatal("Save wrote state.json over a directory")
	}
	os.Remove(tmp)
	mustKeep(t, "a thaw while archive.json was due first")
}

func TestADeletedThawedCardLeavesTheArchive(t *testing.T) {
	frozenState(t)
	s, _ := Load("/x/repo")
	s.Thaw("x")
	if err := s.Save("/x/repo"); err != nil {
		t.Fatal(err)
	}
	if ids := archivedIDs(t); !reflect.DeepEqual(ids, []string{"x"}) {
		t.Fatalf("archive.json = %v, want x kept until the next start", ids)
	}
	s.Tasks = slices.DeleteFunc(s.Tasks, func(t *Task) bool { return t.ID == "x" })
	if err := s.Save("/x/repo"); err != nil {
		t.Fatal(err)
	}
	if ids := archivedIDs(t); len(ids) != 0 {
		t.Errorf("archive.json = %v after x was deleted", ids)
	}
	if got, _ := Load("/x/repo"); got.ByNumber(2) != nil {
		t.Error("the deleted card came back")
	}
}

func TestAnEmptyArchiveReplacesAnUnreadableOrMissingOne(t *testing.T) {
	for name, damage := range map[string]func(file string){
		"corrupt": func(file string) { os.WriteFile(file, []byte(`{"tasks":[`), 0o644) },
		"missing": func(file string) { os.Remove(file) },
	} {
		t.Run(name, func(t *testing.T) {
			frozenState(t)
			file := archiveFile(Dir("/x/repo"))
			damage(file)
			if _, err := Load("/x/repo"); err == nil {
				t.Fatal("Load accepted the damaged archive")
			}
			os.WriteFile(file, []byte(`{"tasks":[]}`), 0o644)
			got, err := Load("/x/repo")
			if err != nil || len(got.Archive) != 0 || got.ByNumber(1) == nil {
				t.Fatalf("Load with an empty archive.json = %+v, %v", got, err)
			}
		})
	}
}

func TestTheLoadDedupeWritesTheStateBeforeShrinkingTheArchive(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	s := &State{NextNumber: 4, Tasks: []*Task{archivedCard("x", 2), archivedCard("z", 3)}}
	s.Freeze(func(group []*Task) bool { return true })
	s.Thaw("x")
	if err := s.Save("/x/repo"); err != nil {
		t.Fatal(err)
	}

	restarted, _ := Load("/x/repo")
	tmp := stateFile(Dir("/x/repo")) + ".tmp"
	os.MkdirAll(tmp, 0o755)
	if err := restarted.Save("/x/repo"); err == nil {
		t.Fatal("the dedupe's save skipped the unchanged state.json")
	}
	if ids := archivedIDs(t); !slices.Contains(ids, "x") {
		t.Errorf("archive.json = %v, dropped x before state.json was written", ids)
	}
	os.Remove(tmp)
	if err := restarted.Save("/x/repo"); err != nil {
		t.Fatal(err)
	}
	if ids := archivedIDs(t); slices.Contains(ids, "x") {
		t.Errorf("archive.json = %v, still holds x after the retry", ids)
	}
}
