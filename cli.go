package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/aapzu/drover/internal/assistant"
	"github.com/aapzu/drover/internal/config"
	"github.com/aapzu/drover/internal/engine"
	"github.com/aapzu/drover/internal/harness"
	"github.com/aapzu/drover/internal/inbox"
	"github.com/aapzu/drover/internal/linear"
	"github.com/aapzu/drover/internal/store"
)

const cliUsage = `Change the board from outside it:
  drover list [--json]                      list the cards
  drover add <title> [-p prompt] [-c column | --review] [--model m] [--agent a] [-l label]...
  drover add --linear <key or url> [-c column | --review] [--model m] [--agent a] [-l label]...
  drover move <number> <column>
  drover label <number> [+label | -label]...  add or remove labels, or list them
  drover edit <number> [--title t] [--prompt p] [--model m]
  drover rm <number> [--force]
  drover suspend <number>                   stop a card's agent, keeping its conversation
  drover resume <number>                    start or resume a card's agent in place
  drover ask [--new] <question>             ask the board's assistant, which can move cards

Cards are addressed by the number list shows. Columns are ids or names. A
prompt of - is read from stdin, as is a question of -. --review adds to the
review lane. --model gives the card its own model in every column, and
edit --model "" hands it back to the columns. --agent runs the card on claude
or codex. It defaults to the calling agent inside a card and the board's
defaultAgent elsewhere. -l adds a label, and can be
repeated. label takes label or +label to add one and -label to remove it.
--force lets rm discard a dirty worktree. Changes go through the open board,
or are applied the next time it opens.
`

// ask is replaced in tests.
var ask = assistant.Ask

// waitForBoard is how long a command waits for the open board to answer.
var waitForBoard = 2 * time.Minute

var cliCommands = map[string]func(root string, args []string) error{
	"list":    cmdList,
	"add":     cmdAdd,
	"move":    cmdMove,
	"edit":    cmdEdit,
	"rm":      cmdRemove,
	"suspend": cmdSuspend,
	"resume":  cmdResume,
	"label":   cmdLabel,
	"ask":     cmdAsk,
}

// parseArgs parses flags wherever they appear among args and returns the
// positional ones.
func parseArgs(fs *flag.FlagSet, args []string) ([]string, error) {
	fs.SetOutput(io.Discard)
	var rest []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return rest, nil
		}
		rest = append(rest, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func parseNumber(s string) (int, error) {
	n, err := strconv.Atoi(strings.TrimPrefix(s, "#"))
	if err != nil || n < 1 {
		return 0, fmt.Errorf("%q is not a card number", s)
	}
	return n, nil
}

// send queues req for the board and prints confirm's line once the board has
// applied it. Without an open board the change waits until the next one.
func send(root string, req inbox.Request, confirm func(inbox.Result) string) error {
	if err := validate(root, req); err != nil {
		return err
	}
	id, err := inbox.Send(root, req)
	if err != nil {
		return err
	}
	if !inbox.Running(root) {
		fmt.Println("Queued: drover isn't open for this project, so it is applied when it opens")
		return nil
	}
	res, ok, err := inbox.Wait(root, id, waitForBoard, func() bool { return !inbox.Running(root) })
	switch {
	case err != nil:
		return err
	case !ok && !inbox.Running(root):
		return errors.New("the board closed before answering; the change is applied when it opens again")
	case !ok:
		return fmt.Errorf("no answer from the board after %s; the change may or may not have been applied, so run drover list before retrying", waitForBoard)
	case res.Error != "":
		return errors.New(res.Error)
	}
	fmt.Println(confirm(res))
	return nil
}

// validate rejects an unknown column, card number or Linear reference up front.
func validate(root string, req inbox.Request) error {
	board, _, err := config.Load(root)
	if err != nil {
		return err
	}
	if req.Column != "" {
		if _, ok := board.Find(req.Column); !ok {
			return fmt.Errorf("unknown column %q; columns are %s", req.Column, columnNames(board))
		}
	}
	if req.Linear != "" {
		if _, ok := linear.ParseKey(req.Linear); !ok {
			return fmt.Errorf("%q is not a Linear issue key or URL", req.Linear)
		}
	}
	if req.Number == 0 {
		return nil
	}
	state, err := store.Load(root)
	if err != nil {
		return err
	}
	if state.ByNumber(req.Number) == nil {
		return fmt.Errorf("no card #%d", req.Number)
	}
	return nil
}

func columnNames(b *config.Board) string {
	names := make([]string, len(b.Columns))
	for i, c := range b.Columns {
		names[i] = c.ID
	}
	return strings.Join(names, ", ")
}

// cardPR is a card's pull request as the board last saw it. State is "unknown"
// until gh has answered, Reviewing marks a PR you were asked to review, and
// Error is why the last lookup failed, if it did.
type cardPR struct {
	URL            string `json:"url"`
	Number         int    `json:"number,omitempty"`
	State          string `json:"state"`
	ReviewDecision string `json:"reviewDecision,omitempty"`
	InMergeQueue   bool   `json:"inMergeQueue,omitempty"`
	Released       bool   `json:"released,omitempty"`
	Reviewing      bool   `json:"reviewing,omitempty"`
	Error          string `json:"error,omitempty"`
}

func prInfo(p *store.PR) *cardPR {
	c := &cardPR{URL: p.URL, Number: p.Number, State: "unknown", InMergeQueue: p.InMergeQueue, Released: p.Released, Reviewing: p.IsReview(), Error: errorLine(p.Error)}
	switch p.State {
	case "OPEN", "MERGED", "CLOSED":
		c.State = strings.ToLower(p.State)
	}
	switch p.ReviewDecision {
	case "APPROVED":
		c.ReviewDecision = "approved"
	case "CHANGES_REQUESTED":
		c.ReviewDecision = "changes requested"
	}
	return c
}

// errorLine is the first line of a gh error, cut to a length that fits in a list.
func errorLine(msg string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(msg), "\n")
	if r := []rune(line); len(r) > 200 {
		return string(r[:200]) + "…"
	}
	return line
}

// card is one entry of list's output.
type card struct {
	Number   int      `json:"number"`
	Title    string   `json:"title"`
	Prompt   string   `json:"prompt,omitempty"`
	Column   string   `json:"column"`
	ColumnID string   `json:"columnId"`
	Issue    string   `json:"issue,omitempty"`
	PR       *cardPR  `json:"pr,omitempty"`
	Branch   string   `json:"branch,omitempty"`
	Worktree string   `json:"worktree,omitempty"`
	Agent    string   `json:"agent,omitempty"`
	Session  string   `json:"session,omitempty"`
	Model    string   `json:"model,omitempty"`
	Labels   []string `json:"labels,omitempty"`
	Harness  string   `json:"harness"`
	order    int
}

// ref is the issue and PR link shown in list's table.
func (c card) ref() string {
	if c.PR == nil {
		return c.Issue
	}
	return strings.TrimSpace(c.Issue + " " + c.PR.URL)
}

func cmdList(root string, args []string) error {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "")
	if _, err := parseArgs(fs, args); err != nil {
		return err
	}
	board, _, err := config.Load(root)
	if err != nil {
		return err
	}
	state, err := store.Load(root)
	if err != nil {
		return err
	}
	cards := buildCards(board, slices.Collect(state.All()))
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(cards)
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	for _, c := range cards {
		title := c.Title
		if title == "" {
			title = "(untitled)"
		}
		agent := c.Agent
		if c.Harness != board.AgentName() && agent != "" {
			agent += " (" + c.Harness + ")"
		}
		fmt.Fprintf(w, "#%d\t%s\t%s\t%s\t%s\t%s\t%s\n", c.Number, c.Column, agent, title, c.Session, c.ref(), labelList(c.Labels))
	}
	return w.Flush()
}

// buildCards lists the cards in board order, leaving out quick tasks, which the
// assistant must not see. A card split off a session that opened several PRs
// reports the branch, worktree, agent and session of the card that owns them.
func buildCards(board *config.Board, tasks []*store.Task) []card {
	cards := make([]card, 0, len(tasks))
	for _, t := range tasks {
		if t.Quick {
			continue
		}
		col, idx, ok := board.Column(t.ColumnID)
		if !ok {
			col, idx = config.Column{ID: t.ColumnID, Name: t.ColumnID}, len(board.Columns)
		}
		owner := store.Owner(tasks, t)
		c := card{Number: t.Number, Title: t.Title, Prompt: t.Prompt, Column: col.Name, ColumnID: col.ID, Branch: owner.Branch, Worktree: owner.WorktreePath, Agent: agentState(owner, col), Model: owner.Model, Labels: t.Labels, Harness: harness.For(owner.Agent).Name(), order: idx}
		if s := owner.AgentSession(); s != nil {
			c.Harness = harness.For(s.Agent).Name()
			if s.Started {
				c.Session = s.AgentSessionID
			}
		}
		if t.Issue != nil {
			c.Issue = t.Issue.Key
		}
		if t.PR != nil {
			c.PR = prInfo(t.PR)
		}
		cards = append(cards, c)
	}
	slices.SortFunc(cards, func(a, b card) int {
		if a.order != b.order {
			return a.order - b.order
		}
		return a.Number - b.Number
	})
	return cards
}

// agentState says what the agent of an owner card is doing: "not started" for a
// card in an agent column that never had one, or "" when it has none.
func agentState(owner *store.Task, col config.Column) string {
	s := owner.AgentSession()
	if s == nil {
		if col.IsAgent() {
			return "not started"
		}
		return ""
	}
	if s.Status != store.StatusRunning && s.Status != store.StatusExternal {
		return string(s.Status)
	}
	switch s.Activity {
	case store.ActivityThinking:
		return "working"
	case store.ActivityPermission:
		return "needs you"
	case store.ActivityIdle:
		if s.HasBackground() {
			return "background"
		}
		if s.WaitingForYou() {
			return "waiting for you"
		}
	}
	return string(s.Activity)
}

func cmdAdd(root string, args []string) error {
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	var prompt, column, issue, model, agent string
	var labels labelFlag
	review := fs.Bool("review", false, "")
	fs.Var(&labels, "l", "")
	fs.Var(&labels, "label", "")
	fs.StringVar(&prompt, "p", "", "")
	fs.StringVar(&prompt, "prompt", "", "")
	fs.StringVar(&column, "c", "", "")
	fs.StringVar(&column, "column", "", "")
	fs.StringVar(&issue, "linear", "", "")
	fs.StringVar(&model, "model", "", "")
	fs.StringVar(&agent, "agent", os.Getenv("DROVER_TASK_AGENT"), "")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if err := modelArg(fs, model); err != nil {
		return err
	}
	if !harness.Valid(agent) {
		return fmt.Errorf("--agent must be one of %s", strings.Join(harness.Names, ", "))
	}
	if *review {
		if column != "" {
			return errors.New("--review and -c both pick the column")
		}
		board, _, err := config.Load(root)
		if err != nil {
			return err
		}
		entry, ok := board.ReviewEntry()
		if !ok {
			return config.ErrNoReviewLane
		}
		column = entry.ID
	}
	req := inbox.Request{Op: inbox.OpAdd, Column: column, Linear: issue, Agent: agent, Labels: labels}
	switch {
	case issue != "" && (len(rest) > 0 || prompt != ""):
		return errors.New("--linear takes the title and prompt from the issue")
	case issue == "" && (len(rest) != 1 || strings.TrimSpace(rest[0]) == ""):
		return errors.New("usage: drover add <title> [-p prompt] [-c column | --review] [--model m] [--agent a] [-l label]...")
	}
	if len(rest) == 1 {
		req.Title = &rest[0]
	}
	if model = strings.TrimSpace(model); model != "" {
		req.Model = &model
	}
	if prompt, err = promptArg(prompt); err != nil {
		return err
	}
	if prompt != "" {
		req.Prompt = &prompt
	}
	var stale error
	err = send(root, req, func(r inbox.Result) string {
		if len(labels) > 0 && len(r.Labels) == 0 {
			stale = fmt.Errorf("added #%d, but the open board is too old to label it; restart drover and run drover label %d %s", r.Number, r.Number, labelArgs(labels))
		}
		return fmt.Sprintf("Added #%d %s (%s)", r.Number, r.Title, r.Column)
	})
	return cmp.Or(err, stale)
}

// labelFlag collects the labels of a repeated -l.
type labelFlag []string

func (l *labelFlag) String() string { return strings.Join(*l, ",") }

func (l *labelFlag) Set(s string) error {
	if len(store.NormalizeLabels([]string{s})) == 0 {
		return errors.New("-l needs a label")
	}
	*l = append(*l, s)
	return nil
}

// labelArgs are the drover label arguments that add labels, quoted for a shell.
func labelArgs(labels []string) string {
	labels = store.NormalizeLabels(labels)
	args := make([]string, len(labels))
	for i, l := range labels {
		args[i] = "+" + l
		if strings.IndexFunc(l, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("+-._/:@=%^", r)
		}) >= 0 {
			args[i] = "'" + strings.ReplaceAll(args[i], "'", `'\''`) + "'"
		}
	}
	return strings.Join(args, " ")
}

// labelList shows labels in list's table, like "[bug, ui]".
func labelList(labels []string) string {
	if len(labels) == 0 {
		return ""
	}
	return "[" + strings.Join(labels, ", ") + "]"
}

// cmdLabel parses its own arguments, since -label is not a flag.
func cmdLabel(root string, args []string) error {
	const usage = "usage: drover label <number> [+label | -label]..."
	if len(args) == 0 {
		return errors.New(usage)
	}
	n, err := parseNumber(args[0])
	if err != nil {
		return err
	}
	req := inbox.Request{Op: inbox.OpLabel, Number: n}
	for _, a := range args[1:] {
		if strings.HasPrefix(a, "--") {
			return fmt.Errorf("unknown flag %s; %s", a, usage)
		}
		name, remove := strings.CutPrefix(a, "-")
		if !remove {
			name = strings.TrimPrefix(a, "+")
		}
		if len(store.NormalizeLabels([]string{name})) == 0 {
			return errors.New(usage)
		}
		if remove {
			req.Unlabels = append(req.Unlabels, name)
		} else {
			req.Labels = append(req.Labels, name)
		}
	}
	if len(req.Labels) == 0 && len(req.Unlabels) == 0 {
		return printLabels(root, n)
	}
	err = send(root, req, func(r inbox.Result) string {
		if len(r.Labels) == 0 {
			return fmt.Sprintf("#%d has no labels", r.Number)
		}
		return fmt.Sprintf("#%d labels: %s", r.Number, strings.Join(r.Labels, ", "))
	})
	if err != nil && err.Error() == fmt.Sprintf("unknown request %q", inbox.OpLabel) {
		return errors.New("the open board is too old for labels; restart drover and run the command again")
	}
	return err
}

func printLabels(root string, n int) error {
	state, err := store.Load(root)
	if err != nil {
		return err
	}
	t := state.ByNumber(n)
	if t == nil {
		return fmt.Errorf("no card #%d", n)
	}
	for _, l := range t.Labels {
		fmt.Println(l)
	}
	return nil
}

// modelArg rejects a --model that was given but is blank.
func modelArg(fs *flag.FlagSet, model string) error {
	var err error
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "model" && strings.TrimSpace(model) == "" {
			err = errors.New("--model needs a model; leave it out to follow the columns")
		}
	})
	return err
}

// promptArg returns s, or what stdin holds when s is -.
func promptArg(s string) (string, error) {
	if s != "-" {
		return s, nil
	}
	data, err := io.ReadAll(os.Stdin)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(string(data)) == "" {
		return "", errors.New("the prompt on stdin is empty")
	}
	return string(data), nil
}

func cmdMove(root string, args []string) error {
	fs := flag.NewFlagSet("move", flag.ContinueOnError)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 2 {
		return errors.New("usage: drover move <number> <column>")
	}
	n, err := parseNumber(rest[0])
	if err != nil {
		return err
	}
	return send(root, inbox.Request{Op: inbox.OpMove, Number: n, Column: rest[1]}, func(r inbox.Result) string {
		return fmt.Sprintf("Moved #%d to %s", r.Number, r.Column)
	})
}

func cmdEdit(root string, args []string) error {
	fs := flag.NewFlagSet("edit", flag.ContinueOnError)
	title := fs.String("title", "", "")
	prompt := fs.String("prompt", "", "")
	model := fs.String("model", "", "")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return errors.New("usage: drover edit <number> [--title t] [--prompt p] [--model m]")
	}
	n, err := parseNumber(rest[0])
	if err != nil {
		return err
	}
	req := inbox.Request{Op: inbox.OpEdit, Number: n}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "title":
			req.Title = title
		case "prompt":
			req.Prompt = prompt
		case "model":
			*model = strings.TrimSpace(*model)
			req.Model = model
		}
	})
	if req.Title == nil && req.Prompt == nil && req.Model == nil {
		return errors.New("nothing to change: pass --title, --prompt or --model")
	}
	if req.Title != nil && strings.TrimSpace(*req.Title) == "" {
		return errors.New("a card needs a title")
	}
	if req.Prompt != nil {
		if *req.Prompt, err = promptArg(*req.Prompt); err != nil {
			return err
		}
	}
	return send(root, req, func(r inbox.Result) string { return fmt.Sprintf("Updated #%d", r.Number) })
}

func cmdRemove(root string, args []string) error {
	fs := flag.NewFlagSet("rm", flag.ContinueOnError)
	force := fs.Bool("force", false, "")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return errors.New("usage: drover rm <number> [--force]")
	}
	n, err := parseNumber(rest[0])
	if err != nil {
		return err
	}
	return send(root, inbox.Request{Op: inbox.OpRemove, Number: n, Force: *force}, func(r inbox.Result) string {
		return fmt.Sprintf("Deleted #%d", r.Number)
	})
}

func cmdSuspend(root string, args []string) error {
	n, err := cardArg("suspend", args)
	if err != nil {
		return err
	}
	return send(root, inbox.Request{Op: inbox.OpSuspend, Number: n}, func(r inbox.Result) string {
		return fmt.Sprintf("Suspended #%d", r.Number)
	})
}

func cmdResume(root string, args []string) error {
	n, err := cardArg("resume", args)
	if err != nil {
		return err
	}
	return send(root, inbox.Request{Op: inbox.OpResume, Number: n}, func(r inbox.Result) string {
		if r.Queued {
			return fmt.Sprintf("Queued #%d (%s): every agent slot is taken, so it starts when one frees up", r.Number, r.Column)
		}
		return fmt.Sprintf("Resumed #%d (%s)", r.Number, r.Column)
	})
}

// cardArg parses the single card number of command name.
func cardArg(name string, args []string) (int, error) {
	rest, err := parseArgs(flag.NewFlagSet(name, flag.ContinueOnError), args)
	if err != nil {
		return 0, err
	}
	if len(rest) != 1 {
		return 0, fmt.Errorf("usage: drover %s <number>", name)
	}
	return parseNumber(rest[0])
}

func cmdAsk(root string, args []string) error {
	fs := flag.NewFlagSet("ask", flag.ContinueOnError)
	fresh := fs.Bool("new", false, "")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	question, err := promptArg(strings.Join(rest, " "))
	if err != nil {
		return err
	}
	if strings.TrimSpace(question) == "" {
		if !*fresh {
			return errors.New("usage: drover ask [--new] <question>")
		}
		if err := assistant.Reset(root); err != nil {
			return err
		}
		fmt.Println("Started a new conversation")
		return nil
	}
	exe, err := engine.Executable()
	if err != nil {
		return err
	}
	answer, err := ask(context.Background(), root, exe, question, *fresh)
	if answer != "" {
		fmt.Println(answer)
	}
	return err
}
