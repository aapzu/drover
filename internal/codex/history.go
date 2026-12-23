package codex

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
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
	// command is "" for a new session, or resume, fork or agents.
	command string
	args    []string
}

// listProcesses and processDirs ask the system; tests replace them.
var (
	listProcesses = psProcesses
	processDirs   = workingDirs
)

// output runs a command that lists processes. lsof can hang on a dead mount.
func output(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = time.Second
	return cmd.Output()
}

func psProcesses() ([]process, error) {
	out, err := output("ps", "-axww", "-o", "pid=,etime=,args=")
	if err != nil {
		return nil, err
	}
	return parseProcesses(string(out), time.Now()), nil
}

func parseProcesses(out string, now time.Time) []process {
	var procs []process
	for line := range strings.Lines(out) {
		fields := strings.Fields(line)
		if len(fields) < 3 || filepath.Base(fields[2]) != "codex" {
			continue
		}
		command, interactive := subcommand(fields[3:])
		pid, err := strconv.Atoi(fields[0])
		age, ok := parseElapsed(fields[1])
		if !interactive || err != nil || !ok {
			continue
		}
		procs = append(procs, process{pid: pid, started: now.Add(-age), command: command, args: fields[3:]})
	}
	return procs
}

// valueFlags are the global flags followed by a value.
var valueFlags = []string{
	"-c", "--config", "--enable", "--disable", "--remote", "--remote-auth-token-env", "--env", "-i", "--image",
	"-m", "--model", "--local-provider", "-p", "--profile", "-s", "--sandbox", "-C", "--cd", "--add-dir",
	"-a", "--ask-for-approval",
}

// subcommand returns the subcommand in args that opens Codex's terminal UI, ""
// being a new session. interactive is false for the ones that open none. ps
// doesn't quote, so a prompt that starts with such a word counts as one.
func subcommand(args []string) (command string, interactive bool) {
	for i := 0; i < len(args); i++ {
		if slices.Contains(valueFlags, args[i]) {
			i++
			continue
		}
		if strings.HasPrefix(args[i], "-") {
			continue
		}
		switch args[i] {
		case "resume", "fork", "agents":
			return args[i], true
		case "exec", "e", "review", "login", "logout", "mcp", "mcp-server", "plugin", "app-server", "remote-control",
			"app", "completion", "update", "doctor", "sandbox", "debug", "apply", "a", "cloud", "queue", "archive",
			"delete", "migrate-rollouts", "migrate-nfs-db", "unarchive", "exec-server", "features", "help":
			return "", false
		}
		return "", true
	}
	return "", true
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

// workingDirs returns the working directory of each process, by pid.
func workingDirs(procs []process) map[int]string {
	dirs := map[int]string{}
	var ask []string
	for _, p := range procs {
		pid := strconv.Itoa(p.pid)
		if dir, err := os.Readlink(filepath.Join("/proc", pid, "cwd")); err == nil {
			dirs[p.pid] = dir
		} else {
			ask = append(ask, pid)
		}
	}
	if len(ask) == 0 {
		return dirs
	}
	// lsof exits with an error when any of the processes is gone, but still
	// prints the others.
	out, _ := output("lsof", "-a", "-d", "cwd", "-Fpn", "-p", strings.Join(ask, ","))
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
	if p.command != "resume" {
		return ""
	}
	if i := slices.IndexFunc(p.args, sessionID.MatchString); i >= 0 {
		return p.args[i]
	}
	return ""
}

// onBoard reports whether a drover board runs p, which its hooks give away.
func (p process) onBoard() bool {
	return slices.ContainsFunc(p.args, func(arg string) bool { return strings.Contains(arg, "hook-env") })
}

// TerminalAlive reports whether pid is a Codex terminal, or may be one when
// the processes can't be listed.
func TerminalAlive(pid int) bool {
	if !agent.ProcessAlive(pid) {
		return false
	}
	procs, err := listProcesses()
	return err != nil || slices.ContainsFunc(procs, func(p process) bool { return p.pid == pid })
}

// Running returns the sessions open in Codex terminals outside a drover board,
// by session id. Codex keeps no list of them. `codex resume <id>` names its
// session; any other terminal is taken to run the newest session in its
// directory written since it started. A match is a Guess when the terminal may
// be running another session, as either kind can switch.
func Running() map[string]claude.Live {
	out := map[string]claude.Live{}
	procs, err := listProcesses()
	if err != nil {
		return out
	}
	named := map[string]bool{}
	var terminals []process
	oldest := time.Now()
	for _, p := range procs {
		if id := p.resumes(); id != "" {
			named[id] = true
		}
		if !p.onBoard() {
			terminals = append(terminals, p)
			if p.started.Before(oldest) {
				oldest = p.started
			}
		}
	}
	if len(terminals) == 0 {
		return out
	}

	dirs := processDirs(terminals)
	written := map[string]time.Time{}
	unnamed := map[string]int{}
	for _, p := range terminals {
		id := p.resumes()
		if id == "" {
			unnamed[dirs[p.pid]]++
			continue
		}
		path := RolloutPath(id)
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		if m, ok := readMeta(path); ok {
			out[id], written[id] = live(p.pid, m, path), info.ModTime()
		}
	}

	// terminalOf picks the terminal in dir that may have written a session at
	// mod: the last started one without a session of its own, or else one that
	// has left the session it was started with.
	terminalOf := func(dir string, mod time.Time) (found process) {
		for _, p := range terminals {
			id := p.resumes()
			if dirs[p.pid] != dir || p.started.After(mod) || id != "" && !mod.After(written[id]) {
				continue
			}
			better := p.started.After(found.started)
			if (id == "") != (found.resumes() == "") {
				better = id == ""
			}
			if found.pid == 0 || better {
				found = p
			}
		}
		return found
	}
	guess := func(id string) {
		if l, ok := out[id]; ok {
			l.Guess = true
			out[id] = l
		}
	}
	newest := map[string]string{}
	for _, r := range rollouts() {
		if r.mod.Before(oldest) {
			break
		}
		m, ok := readMeta(r.path)
		if !ok || !m.interactive() || named[m.ID] {
			continue
		}
		p := terminalOf(m.Cwd, r.mod)
		if p.pid == 0 || startedByDrover(r.path) {
			continue
		}
		guess(p.resumes())
		if id, ok := newest[m.Cwd]; ok {
			guess(id)
			continue
		}
		newest[m.Cwd] = m.ID
		l := live(p.pid, m, r.path)
		l.Guess = p.command != "" || unnamed[m.Cwd] > 1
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

// startedByDrover reports whether a drover board started the session at path:
// its instructions come before the first turn's messages.
func startedByDrover(path string) (found bool) {
	n := 0
	scanRollout(path, func(line []byte) bool {
		n++
		var l rolloutLine
		if json.Unmarshal(line, &l) == nil && l.Payload.Role == "developer" {
			found = slices.ContainsFunc(agent.Intros, func(p string) bool { return bytes.Contains(line, []byte(p)) })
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
		var l rolloutLine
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
	agent.ReadLines(filepath.Join(home(), "session_index.jsonl"), 0, func(line []byte) {
		var e struct {
			ID   string `json:"id"`
			Name string `json:"thread_name"`
		}
		if json.Unmarshal(line, &e) == nil && e.Name != "" {
			names[e.ID] = e.Name
		}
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
	past, seen := 0, 0
	for _, r := range rollouts() {
		if more && seen == len(running) {
			break
		}
		m, ok := readMeta(r.path)
		l, isRunning := running[m.ID]
		if isRunning {
			seen++
		}
		if !ok || !m.interactive() || skip[m.ID] || !agent.Within(root, m.Cwd) {
			continue
		}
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
