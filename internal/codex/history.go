package codex

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aapzu/drover/internal/agent"
	"github.com/aapzu/drover/internal/claude"
)

// process is a Codex terminal: a `codex` process that isn't Codex's own server
// or a one-shot command.
type process struct {
	pid     int
	started time.Time
	args    []string
}

// listProcesses and processDirs ask the system; tests replace them.
var (
	listProcesses = psProcesses
	processDirs   = workingDirs
)

func psProcesses() []process {
	out, err := exec.Command("ps", "-axww", "-o", "pid=,etime=,args=").Output()
	if err != nil {
		return nil
	}
	return parseProcesses(string(out), time.Now())
}

func parseProcesses(out string, now time.Time) []process {
	var procs []process
	for line := range strings.Lines(out) {
		fields := strings.Fields(line)
		if len(fields) < 3 || filepath.Base(fields[2]) != "codex" || !interactiveArgs(fields[3:]) {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		age, ok := parseElapsed(fields[1])
		if err != nil || !ok {
			continue
		}
		procs = append(procs, process{pid: pid, started: now.Add(-age), args: fields[3:]})
	}
	return procs
}

// interactiveArgs reports whether codex run with args opens its terminal UI.
func interactiveArgs(args []string) bool {
	if len(args) == 0 {
		return true
	}
	switch args[0] {
	case "app-server", "exec", "e", "review", "mcp", "mcp-server", "login", "logout", "sandbox", "debug", "apply", "a", "cloud", "completion", "features", "update":
		return false
	}
	return true
}

// parseElapsed reads ps's etime, [[dd-]hh:]mm:ss.
func parseElapsed(s string) (time.Duration, bool) {
	var total time.Duration
	if days, rest, ok := strings.Cut(s, "-"); ok {
		n, err := strconv.Atoi(days)
		if err != nil {
			return 0, false
		}
		total, s = time.Duration(n)*24*time.Hour, rest
	}
	var clock time.Duration
	for part := range strings.SplitSeq(s, ":") {
		n, err := strconv.Atoi(part)
		if err != nil {
			return 0, false
		}
		clock = clock*60 + time.Duration(n)*time.Second
	}
	return total + clock, true
}

// workingDirs returns the working directory of each process in pids.
func workingDirs(pids []int) map[int]string {
	dirs := map[int]string{}
	var ask []string
	for _, pid := range pids {
		if dir, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "cwd")); err == nil {
			dirs[pid] = dir
		} else {
			ask = append(ask, strconv.Itoa(pid))
		}
	}
	if len(ask) == 0 {
		return dirs
	}
	// lsof exits with an error when any of the processes is gone, but still
	// prints the others.
	out, _ := exec.Command("lsof", "-a", "-d", "cwd", "-Fpn", "-p", strings.Join(ask, ",")).Output()
	pid := 0
	for line := range strings.Lines(string(out)) {
		line = strings.TrimSuffix(line, "\n")
		switch {
		case strings.HasPrefix(line, "p"):
			pid, _ = strconv.Atoi(line[1:])
		case strings.HasPrefix(line, "n"):
			dirs[pid] = line[1:]
		}
	}
	return dirs
}

var sessionID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// resumes returns the session id in `codex resume <id>`, or "".
func (p process) resumes() string {
	i := slices.Index(p.args, "resume")
	if i < 0 {
		return ""
	}
	if j := slices.IndexFunc(p.args[i:], sessionID.MatchString); j >= 0 {
		return p.args[i+j]
	}
	return ""
}

// onBoard reports whether a drover board runs p, which its hooks give away.
func (p process) onBoard() bool { return slices.ContainsFunc(p.args, isHookArg) }

func isHookArg(arg string) bool { return strings.Contains(arg, "hook-env") }

// TerminalAlive reports whether pid is a Codex terminal.
func TerminalAlive(pid int) bool {
	return agent.ProcessAlive(pid) && slices.ContainsFunc(listProcesses(), func(p process) bool { return p.pid == pid })
}

// Running returns the sessions open in Codex terminals outside a drover board,
// by session id. Codex keeps no list of them. `codex resume <id>` names its
// session; any other terminal is taken to run the newest session in its
// directory written since it started, a Guess when that isn't the only
// possible pair.
func Running() map[string]claude.Live {
	out := map[string]claude.Live{}
	claimed := map[string]bool{}
	var unnamed []process
	var pids []int
	for _, p := range listProcesses() {
		id := p.resumes()
		if id != "" {
			claimed[id] = true
		}
		switch {
		case p.onBoard():
		case id == "":
			unnamed = append(unnamed, p)
			pids = append(pids, p.pid)
		default:
			if path := RolloutPath(id); path != "" {
				if m, ok := readMeta(path); ok {
					out[id] = live(p.pid, m, path)
				}
			}
		}
	}
	if len(unnamed) == 0 {
		return out
	}

	dirs := processDirs(pids)
	terminals := map[string][]process{}
	oldest := time.Now()
	for _, p := range unnamed {
		if dir := dirs[p.pid]; dir != "" {
			terminals[dir] = append(terminals[dir], p)
			if p.started.Before(oldest) {
				oldest = p.started
			}
		}
	}
	matched := map[string]string{}
	for _, r := range rollouts() {
		if r.mod.Before(oldest) {
			break
		}
		m, ok := readMeta(r.path)
		if !ok || !m.interactive() || claimed[m.ID] {
			continue
		}
		var p process
		for _, t := range terminals[m.Cwd] {
			if !t.started.After(r.mod) && t.started.After(p.started) {
				p = t
			}
		}
		if p.pid == 0 || startedByDrover(r.path) {
			continue
		}
		if newest, ok := matched[m.Cwd]; ok {
			l := out[newest]
			l.Guess = true
			out[newest] = l
			continue
		}
		matched[m.Cwd] = m.ID
		l := live(p.pid, m, r.path)
		l.Guess = len(terminals[m.Cwd]) > 1
		out[m.ID] = l
	}
	return out
}

func live(pid int, m meta, path string) claude.Live {
	l := claude.Live{PID: pid, SessionID: m.ID, Cwd: m.Cwd, Status: "idle"}
	if midTurn(path) {
		l.Status = "busy"
	}
	return l
}

type rollout struct {
	path string
	mod  time.Time
}

// rollouts are the unarchived sessions' files, the last written first.
func rollouts() []rollout {
	h := home()
	if h == "" {
		return nil
	}
	files, _ := filepath.Glob(filepath.Join(h, "sessions", "*", "*", "*", "rollout-*.jsonl"))
	var out []rollout
	for _, f := range files {
		if info, err := os.Stat(f); err == nil {
			out = append(out, rollout{f, info.ModTime()})
		}
	}
	slices.SortFunc(out, func(a, b rollout) int { return b.mod.Compare(a.mod) })
	return out
}

// meta is the session_meta payload a rollout starts with.
type meta struct {
	ID  string `json:"id"`
	Cwd string `json:"cwd"`
	// Source is a string for a session you started and an object for a
	// subagent.
	Source json.RawMessage `json:"source"`
	Git    struct {
		Branch string `json:"branch"`
	} `json:"git"`
}

// interactive reports whether you started the session, rather than another
// agent or `codex exec`. Terminals connected to Codex's server say vscode.
func (m meta) interactive() bool {
	return string(m.Source) == `"cli"` || string(m.Source) == `"vscode"`
}

// scanRollout calls fn with each line of the rollout at path until it returns
// false.
func scanRollout(path string, fn func(line []byte) bool) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() && fn(sc.Bytes()) {
	}
}

func readMeta(path string) (m meta, ok bool) {
	scanRollout(path, func(line []byte) bool {
		var l struct {
			Type    string `json:"type"`
			Payload meta   `json:"payload"`
		}
		if json.Unmarshal(line, &l) == nil && l.Type == "session_meta" {
			m, ok = l.Payload, l.Payload.ID != "" && l.Payload.Cwd != ""
		}
		return false
	})
	return m, ok
}

// droverPrompts are how the instructions drover gives its own agents start.
var droverPrompts = []string{
	"You are running as an agent on a drover kanban board",
	"You are running as a quick task in drover",
	"You are the assistant of a drover kanban board",
}

// startedByDrover reports whether a drover board started the session at path:
// its instructions come before the first turn's messages.
func startedByDrover(path string) (found bool) {
	n := 0
	scanRollout(path, func(line []byte) bool {
		n++
		var l rolloutLine
		if json.Unmarshal(line, &l) == nil && l.Payload.Role == "developer" {
			found = slices.ContainsFunc(droverPrompts, func(p string) bool { return bytes.Contains(line, []byte(p)) })
		}
		return !found && n < 20
	})
	return found
}

// firstPrompt returns the first message you typed in the rollout at path.
func firstPrompt(path string) (prompt string) {
	scanRollout(path, func(line []byte) bool {
		if !bytes.Contains(line, []byte(`"UserMessage"`)) && !bytes.Contains(line, []byte(`"user_message"`)) {
			return true
		}
		var l struct {
			Type    string `json:"type"`
			Payload struct {
				Type    string `json:"type"`
				Message string `json:"message"`
				Item    struct {
					Type    string `json:"type"`
					Content []struct {
						Text string `json:"text"`
					} `json:"content"`
				} `json:"item"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &l) != nil || l.Type != "event_msg" {
			return true
		}
		switch {
		case l.Payload.Type == "user_message":
			prompt = strings.TrimSpace(l.Payload.Message)
		case l.Payload.Type == "item_completed" && l.Payload.Item.Type == "UserMessage":
			for _, c := range l.Payload.Item.Content {
				if prompt = strings.TrimSpace(c.Text); prompt != "" {
					break
				}
			}
		}
		return prompt == ""
	})
	return prompt
}

// threadNames are the titles Codex gave its sessions, by id.
func threadNames() map[string]string {
	names := map[string]string{}
	scanRollout(filepath.Join(home(), "session_index.jsonl"), func(line []byte) bool {
		var e struct {
			ID   string `json:"id"`
			Name string `json:"thread_name"`
		}
		if json.Unmarshal(line, &e) == nil && e.Name != "" {
			names[e.ID] = e.Name
		}
		return true
	})
	return names
}

// Discover lists the sessions you started in root or any directory below it,
// running ones first, then the most recent limit past ones. skip holds session
// ids that are already on the board. more reports whether older ones were left
// out.
func Discover(root string, skip map[string]bool, limit int) (found []claude.Found, more bool) {
	running := Running()
	names := threadNames()
	past := 0
	for _, r := range rollouts() {
		m, ok := readMeta(r.path)
		if !ok || !m.interactive() || skip[m.ID] || !agent.Within(root, m.Cwd) {
			continue
		}
		l, isRunning := running[m.ID]
		if !isRunning && past >= limit {
			more = true
			continue
		}
		prompt := firstPrompt(r.path)
		if !isRunning {
			if prompt == "" && names[m.ID] == "" {
				continue
			}
			past++
		}
		found = append(found, claude.Found{
			SessionID:      m.ID,
			Title:          cmp.Or(names[m.ID], agent.FirstLine(prompt), "Session "+agent.ShortID(m.ID)),
			FirstPrompt:    prompt,
			Cwd:            m.Cwd,
			Branch:         m.Git.Branch,
			TranscriptPath: r.path,
			Updated:        r.mod,
			Running:        isRunning,
			PID:            l.PID,
			Busy:           l.Busy(),
		})
	}
	claude.SortFound(found)
	return found, more
}
