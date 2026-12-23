// Package config loads the board definition and your settings from the global
// and project config files, which live outside the repo.
package config

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aapzu/drover/internal/codex"
	"github.com/aapzu/drover/internal/harness"
	"github.com/aapzu/drover/internal/store"
)

// FileName is the name of both the global and the project config file.
const FileName = "config.json"

const (
	DefaultWorktreesDir  = ".drover/worktrees"
	DefaultMaxConcurrent = 8
	DefaultAgentModel    = "default"
)

// GlobalPath is the config file that applies to every repo.
func GlobalPath() string {
	return filepath.Join(store.XDGDir("XDG_CONFIG_HOME", ".config"), "drover", FileName)
}

// ProjectPath is the config file of one repo, kept in its state directory.
func ProjectPath(root string) string {
	return filepath.Join(store.Dir(root), FileName)
}

// maxArchiveDays keeps a day count inside what a Duration can hold.
const maxArchiveDays = 100 * 365

type Board struct {
	DefaultBaseBranch     string `json:"defaultBaseBranch,omitempty"`
	DefaultPermissionMode string `json:"defaultPermissionMode,omitempty"`
	DefaultModel          string `json:"defaultModel,omitempty"`
	DefaultAgent          string `json:"defaultAgent,omitempty"`
	// Agents holds the default model and effort of each harness but Claude
	// Code, whose defaults are defaultModel and the columns' own.
	Agents             map[string]AgentSettings `json:"agents,omitempty"`
	Helper             *HelperAgent             `json:"helper,omitempty"`
	Assistant          *HelperAgent             `json:"assistant,omitempty"`
	WorktreesDir       string                   `json:"worktreesDir,omitempty"`
	ArchiveDoneAfter   string                   `json:"archiveDoneAfter,omitempty"`
	LinkUntracked      bool                     `json:"linkUntracked,omitempty"`
	LinkFiles          []string                 `json:"linkFiles,omitempty"`
	LinkExclude        []string                 `json:"linkExclude,omitempty"`
	InitScript         string                   `json:"initScript,omitempty"`
	MaxConcurrent      int                      `json:"maxConcurrent,omitempty"`
	IdleTimeoutMinutes int                      `json:"idleTimeoutMinutes,omitempty"`
	Notifications      Notifications            `json:"notifications"`
	AutoName           bool                     `json:"autoName"`
	SplitByPR          bool                     `json:"splitByPR"`
	IssueTracker       string                   `json:"issueTracker,omitempty"`
	QuickWorkdir       string                   `json:"quickWorkdir,omitempty"`
	DisableUpdateCheck bool                     `json:"disableUpdateCheck,omitempty"`
	TeamReviewRequests bool                     `json:"teamReviewRequests,omitempty"`
	ReviewRepos        []string                 `json:"reviewRepos,omitempty"`
	AssistantPlugins   []string                 `json:"assistantPlugins,omitempty"`
	AssistantTools     []string                 `json:"assistantTools,omitempty"`
	LabelColors        map[string]string        `json:"labelColors,omitempty"`
	Columns            []Column                 `json:"columns"`
	PRFlow             *PRFlow                  `json:"prFlow,omitempty"`
	ReviewFlow         *ReviewFlow              `json:"reviewFlow,omitempty"`
	LegacyTodo         []string                 `json:"-"`
}

// Notifications picks the agent events that raise a desktop notification and
// a notice on the board. Each kind repeats at most once per cooldown per agent.
type Notifications struct {
	TurnDone        bool `json:"turnDone"`
	NeedsYou        bool `json:"needsYou"`
	PlanReady       bool `json:"planReady"`
	Exited          bool `json:"exited"`
	CooldownSeconds int  `json:"cooldownSeconds"`
}

func DefaultNotifications() Notifications {
	return Notifications{TurnDone: true, NeedsYou: true, PlanReady: true, Exited: true, CooldownSeconds: 10}
}

// ReviewFlow moves the cards of pull requests you review. Requested is where
// an imported PR awaiting your review lands, Started is where a card goes once
// the agent's first review turn ends, Reviewed once you have submitted a
// review (Approved instead when it approves the PR), Updated when the author
// pushes after it, and Done when the PR merges or closes. Targets are column
// ids or names; an empty one leaves cards where they are.
type ReviewFlow struct {
	Requested string `json:"requested,omitempty"`
	Started   string `json:"started,omitempty"`
	Reviewed  string `json:"reviewed,omitempty"`
	Approved  string `json:"approved,omitempty"`
	Updated   string `json:"updated,omitempty"`
	Done      string `json:"done,omitempty"`
}

// PRFlow moves the cards of pull requests as they progress on GitHub. Each
// target is a column id or name; an empty one leaves cards where they are.
type PRFlow struct {
	Requested               string `json:"requested,omitempty"`
	Opened                  string `json:"opened,omitempty"`
	ChangesRequested        string `json:"changesRequested,omitempty"`
	ChangesRequestedMessage string `json:"changesRequestedMessage,omitempty"`
	ChangesRequestedMode    string `json:"changesRequestedMode,omitempty"`
	Merged                  string `json:"merged,omitempty"`
	Released                string `json:"released,omitempty"`
	ReleaseBranch           string `json:"releaseBranch,omitempty"`
}

// Issue trackers the import view can list issues from.
const (
	TrackerLinear = "linear"
	TrackerGitHub = "github"
)

const (
	ChangesModePropose = "propose"
	ChangesModeFix     = "fix"
	ChangesModeOff     = "off"
)

const (
	readReviewComments = "PR #{{prNumber}} ({{prUrl}}) got review comments. Read them with `gh pr view {{prUrl}} --comments` " +
		"and the inline ones with `gh api repos/{owner}/{repo}/pulls/{{prNumber}}/comments`"
	proposeChangesMessage = readReviewComments + ". Don't change anything, push or reply yet: " +
		"list each issue with the fix you would make, and ask me which to apply."
	fixChangesMessage = readReviewComments + ", address them, push, and reply to each."
	// ConflictsMessage is what the agent is sent when its PR starts conflicting.
	ConflictsMessage = "PR #{{prNumber}} ({{prUrl}}) has merge conflicts with its base branch. Fetch the base branch, " +
		"merge it into this branch, resolve the conflicts, run the tests, and push (no force push)."
)

const afterReview = `test -n "$DROVER_PRREVIEWEDSHA"`

const reReviewMessage = "Review PR #{{prNumber}} ({{prUrl}}) again. " +
	"Look only at what changed since your last review, and list what is still open."

// Proposes reports whether the agent presents review fixes before applying them.
func (f *PRFlow) Proposes() bool {
	if f == nil {
		return true
	}
	switch f.ChangesRequestedMode {
	case ChangesModePropose:
		return true
	case ChangesModeFix, ChangesModeOff:
		return false
	}
	return f.ChangesRequestedMessage == ""
}

// Off reports whether a review requesting changes leaves the card and agent alone.
func (f *PRFlow) Off() bool {
	return f != nil && f.ChangesRequestedMode == ChangesModeOff
}

// ChangesMessage is what the agent is sent when a review requests changes.
func (f *PRFlow) ChangesMessage() string {
	if f != nil && f.ChangesRequestedMessage != "" {
		return f.ChangesRequestedMessage
	}
	if f.Proposes() {
		return proposeChangesMessage
	}
	return fixChangesMessage
}

// FixesConflicts reports whether merge conflicts on a PR send its agent to
// resolve them, which only the fix mode does.
func (f *PRFlow) FixesConflicts() bool {
	return !f.Proposes() && !f.Off()
}

type Column struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Role           string `json:"role,omitempty"`
	Lane           string `json:"lane,omitempty"`
	Color          string `json:"color,omitempty"`
	AutoSpawn      bool   `json:"autoSpawn,omitempty"`
	KeepAgent      bool   `json:"keepAgent,omitempty"`
	PermissionMode string `json:"permissionMode,omitempty"`
	ModelOverride  string `json:"modelOverride,omitempty"`
	EffortOverride string `json:"effortOverride,omitempty"`
	// AgentOverrides are the model and effort for cards on another harness
	// than Claude Code, which modelOverride and effortOverride are for.
	AgentOverrides map[string]AgentSettings `json:"agentOverrides,omitempty"`
	PlanExitTarget string                   `json:"planExitTarget,omitempty"`
	NoWorktree     bool                     `json:"noWorktree,omitempty"`
	Automations    Automations              `json:"automations,omitzero"`
}

type Automations struct {
	OnEnter   []Automation `json:"onEnter,omitempty"`
	OnTurnEnd []Automation `json:"onTurnEnd,omitempty"`
}

type Automation struct {
	Name            string `json:"name,omitempty"`
	Type            string `json:"type"`
	Message         string `json:"message,omitempty"`
	TargetColumn    string `json:"targetColumn,omitempty"`
	Condition       string `json:"condition,omitempty"`
	ConditionScript string `json:"conditionScript,omitempty"`
	Script          string `json:"script,omitempty"`
	TimeoutMinutes  int    `json:"timeoutMinutes,omitempty"`
	Body            string `json:"body,omitempty"`
	Title           string `json:"title,omitempty"`
}

// Conditional reports whether the row is gated.
func (a Automation) Conditional() bool { return a.Condition != "" || a.ConditionScript != "" }

// AgentSettings are the model and effort a harness runs with.
type AgentSettings struct {
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
}

// HelperAgent is the harness and model of drover's own calls: the assistant
// panel, or the summaries, automation conditions and card names.
type HelperAgent struct {
	Agent string `json:"agent,omitempty"`
	Model string `json:"model,omitempty"`
}

// OpensAgent reports whether the row can be the first prompt of a new agent.
func (a Automation) OpensAgent() bool { return a.Type == "send_message" && !a.Conditional() }

func (c Column) IsDone() bool { return c.Role == "done" }

const LaneReview = "review"

// InReviewLane reports whether the column belongs to the review lane.
func (c Column) InReviewLane() bool { return c.Lane == LaneReview }

// IsAgent columns run an agent for the cards in them.
func (c Column) IsAgent() bool { return c.AutoSpawn && !c.IsDone() }

// Load builds the board from the global config file, then the project one on
// top of it. found is false when neither defines columns, and the default
// board is used.
func Load(root string) (board *Board, found bool, err error) {
	board = &Board{Notifications: DefaultNotifications(), AutoName: true, SplitByPR: true}
	for _, layer := range []Layer{Global, Project} {
		if err := board.applyLayer(layer.Path(root)); err != nil {
			return nil, false, err
		}
	}
	found = board.Columns != nil
	if !found {
		board.useDefaultBoard()
	}
	board.dropTodo()
	if err := board.validate(); err != nil {
		return nil, found, err
	}
	// A worktrees dir holding the checkout itself would make it look board-owned.
	if rel, err := filepath.Rel(board.WorktreesPath(root), root); err == nil && (rel == "." || filepath.IsLocal(rel)) {
		return nil, found, fmt.Errorf("worktreesDir %q must not contain the repo root", board.WorktreesDir)
	}
	board.defaultModel()
	board.upgradeWaitingForYou()
	board.defaultWaitingForYou()
	board.defaultTriage()
	return board, found, nil
}

// applyLayer overlays the keys the file sets. A key it leaves out keeps the
// value from the layer below, except that columns, prFlow and reviewFlow are
// replaced whole.
func (b *Board) applyLayer(path string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	columns, prFlow, reviewFlow, colors, agents := b.Columns, b.PRFlow, b.ReviewFlow, b.LabelColors, b.Agents
	b.Columns, b.PRFlow, b.ReviewFlow, b.LabelColors, b.Agents = nil, nil, nil, nil, nil
	if err := json.Unmarshal(data, b); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	if b.LabelColors, err = mergeLabelColors(colors, b.LabelColors); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	b.Agents = mergeAgents(agents, b.Agents)
	if b.Columns == nil {
		b.Columns = columns
	}
	if b.PRFlow == nil {
		b.PRFlow = prFlow
	}
	if b.ReviewFlow == nil {
		b.ReviewFlow = reviewFlow
	}
	return nil
}

// mergeAgents overlays the agents settings of a layer on those below, field
// by field.
func mergeAgents(below, layer map[string]AgentSettings) map[string]AgentSettings {
	if layer == nil {
		return below
	}
	out := maps.Clone(below)
	if out == nil {
		out = map[string]AgentSettings{}
	}
	for name, a := range layer {
		base := out[name]
		base.Model = cmp.Or(a.Model, base.Model)
		base.Effort = cmp.Or(a.Effort, base.Effort)
		out[name] = base
	}
	return out
}

// useDefaultBoard fills in the built-in board, keeping what the files set.
func (b *Board) useDefaultBoard() {
	def := Default()
	b.Columns = def.Columns
	if b.PRFlow == nil {
		b.PRFlow = def.PRFlow
	}
	if b.ReviewFlow == nil {
		b.ReviewFlow = def.ReviewFlow
	}
	if b.ArchiveDoneAfter == "" {
		b.ArchiveDoneAfter = def.ArchiveDoneAfter
	}
}

// dropTodo removes columns with the "todo" role, which no longer exists, and
// remembers their ids in LegacyTodo, plus "todo", the id the default board used.
func (b *Board) dropTodo() {
	b.Columns = slices.DeleteFunc(b.Columns, func(c Column) bool {
		if c.Role != "todo" {
			return false
		}
		b.LegacyTodo = append(b.LegacyTodo, c.ID)
		return true
	})
	if _, _, ok := b.Column("todo"); !ok && !slices.Contains(b.LegacyTodo, "todo") {
		b.LegacyTodo = append(b.LegacyTodo, "todo")
	}
}

// defaultModel gives every column without a modelOverride the board's
// defaultModel.
func (b *Board) defaultModel() {
	if b.DefaultModel == "" {
		b.DefaultModel = DefaultAgentModel
	}
	for i := range b.Columns {
		if b.Columns[i].ModelOverride == "" {
			b.Columns[i].ModelOverride = b.DefaultModel
		}
	}
}

const (
	waitingName       = "Waiting for you"
	legacyWaitingName = "Waiting for me"
	waitingCondition  = "The reply ends by asking me for something and the agent waits for it before going on: a decision, my opinion, an answer, my approval, or a step only I can take. " +
		"The ask may be a question or not. A report of finished work, of checks that passed, or of something still running such as CI or a deploy doesn't count, nor does an offer of optional extra work"
	legacyWaitingCondition = "The reply ends by asking me for a decision or input, or by handing the work back for me to review or approve before anything continues"
)

// upgradeWaitingForYou renames the Waiting for me column and turn-end rows to
// Waiting for you and gives those rows the current condition, leaving names and
// conditions you changed alone.
func (b *Board) upgradeWaitingForYou() {
	_, taken := b.Find(waitingName)
	for i := range b.Columns {
		c := &b.Columns[i]
		if !taken && strings.EqualFold(c.Name, legacyWaitingName) {
			c.Name = waitingName
		}
		for j := range c.Automations.OnTurnEnd {
			row := &c.Automations.OnTurnEnd[j]
			if strings.EqualFold(row.Name, legacyWaitingName) {
				row.Name = waitingName
			}
			if row.Condition == legacyWaitingCondition {
				row.Condition = waitingCondition
			}
		}
	}
}

// defaultWaitingForYou gives an Executing column with no onTurnEnd key the default
// turn-end row, when a Waiting for you (or Waiting) column exists to move to. The
// first of waiting-for-me, Waiting for you and waiting that resolves is the
// target. An explicit "onTurnEnd": [] keeps it off.
func (b *Board) defaultWaitingForYou() {
	_, i, ok := b.Column("executing")
	if !ok || b.Columns[i].Automations.OnTurnEnd != nil {
		return
	}
	for _, ref := range []string{"waiting-for-me", waitingName, legacyWaitingName, "waiting"} {
		if target, ok := b.Find(ref); ok {
			b.Columns[i].Automations.OnTurnEnd = []Automation{waitingForYou(target.ID)}
			return
		}
	}
}

// defaultTriage gives the reviewFlow's updated column with no onTurnEnd key the
// row that moves a re-reviewed card on to the started column, so a board saved
// before that row existed still triages. An explicit "onTurnEnd": [] keeps it off.
func (b *Board) defaultTriage() {
	f := b.ReviewFlow
	if f == nil {
		return
	}
	updated, ok := b.Find(f.Updated)
	started, startedOK := b.Find(f.Started)
	if !ok || !startedOK || updated.ID == started.ID || !updated.IsAgent() || updated.Automations.OnTurnEnd != nil {
		return
	}
	_, i, _ := b.Column(updated.ID)
	b.Columns[i].Automations.OnTurnEnd = []Automation{triageAfterReview(started.ID)}
}

// triageAfterReview is the turn-end row that moves a card on to target once
// the agent has re-reviewed a PR you already reviewed.
func triageAfterReview(target string) Automation {
	return Automation{Name: "Triage", Type: "move_to_column", TargetColumn: target, ConditionScript: afterReview}
}

// waitingForYou is the turn-end row that moves an Executing card to the column
// where it waits for you.
func waitingForYou(target string) Automation {
	return Automation{
		Name: waitingName, Type: "move_to_column", TargetColumn: target,
		Condition: waitingCondition,
	}
}

// Stamp changes whenever the global or the project config file does.
func Stamp(root string) string {
	var stamp string
	for _, layer := range []Layer{Global, Project} {
		if info, err := os.Stat(layer.Path(root)); err == nil {
			stamp += info.ModTime().String() + fmt.Sprint(info.Size())
		}
		stamp += "|"
	}
	return stamp
}

// Tracker is the issue tracker the import view lists issues from: Linear
// unless the board asks for GitHub.
func (b *Board) Tracker() string {
	if b != nil && b.IssueTracker == TrackerGitHub {
		return TrackerGitHub
	}
	return TrackerLinear
}

const (
	QuickWorktree = "worktree"
	QuickRoot     = "root"
)

// QuickDir is where quick tasks run: a worktree of their own unless the board
// asks for the main checkout.
func (b *Board) QuickDir() string {
	if b != nil && b.QuickWorkdir == QuickRoot {
		return QuickRoot
	}
	return QuickWorktree
}

// QuickColumn is the column a quick task's agent runs under. It is not on the
// board and has no automations; it only carries the agent's settings.
func (b *Board) QuickColumn() Column {
	return Column{Name: "Quick", AutoSpawn: true, NoWorktree: b.QuickDir() == QuickRoot, ModelOverride: cmp.Or(b.DefaultModel, DefaultAgentModel)}
}

// Limit is how many agents may run at once.
func (b *Board) Limit() int {
	if b.MaxConcurrent > 0 {
		return b.MaxConcurrent
	}
	return DefaultMaxConcurrent
}

// parseAge reads a duration such as "36h" or "7d"; Go's own syntax has no
// days, so those are whole numbers.
func parseAge(s string) (time.Duration, error) {
	var d time.Duration
	var err error
	if days, ok := strings.CutSuffix(s, "d"); ok {
		var n int
		if n, err = strconv.Atoi(days); err == nil && n > 0 && n < maxArchiveDays {
			d = time.Duration(n) * 24 * time.Hour
		}
	} else {
		d, err = time.ParseDuration(s)
	}
	if err != nil || d < time.Minute {
		return 0, fmt.Errorf("%q is not a duration of a minute or more, like 7d or 36h", s)
	}
	return d, nil
}

// ArchiveAfter is how long a card may sit in Done before it is archived;
// zero when archiveDoneAfter is unset.
func (b *Board) ArchiveAfter() time.Duration {
	d, _ := parseAge(b.ArchiveDoneAfter)
	return d
}

var hexColor = regexp.MustCompile(`^#([0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`)

// ValidColor reports whether c is #rgb, #rrggbb or an ANSI number 0-255.
func ValidColor(c string) bool {
	if n, err := strconv.Atoi(c); err == nil {
		return n >= 0 && n <= 255
	}
	return hexColor.MatchString(c)
}

// mergeLabelColors adds layer's labelColors to base, replacing base's entry
// for the same label in any case. Names keep their spelling.
func mergeLabelColors(base, layer map[string]string) (map[string]string, error) {
	if len(layer) == 0 {
		return base, nil
	}
	out := make(map[string]string, len(base)+len(layer))
	maps.Copy(out, base)
	var seen []string
	for name, c := range layer {
		key := labelColorKey(name)
		switch {
		case key == "":
			return nil, errors.New("labelColors has a blank label name")
		case store.HasLabel(seen, key):
			return nil, fmt.Errorf("labelColors names %q twice, ignoring case", strings.ToLower(key))
		}
		seen = append(seen, key)
		maps.DeleteFunc(out, func(k, _ string) bool { return strings.EqualFold(k, key) })
		out[key] = c
	}
	return out, nil
}

// LabelColor is the color labelColors pins for label, or "" when it pins none.
func (b *Board) LabelColor(label string) string {
	label = labelColorKey(label)
	for name, c := range b.LabelColors {
		if strings.EqualFold(name, label) {
			return c
		}
	}
	return ""
}

func labelColorKey(label string) string {
	return strings.Join(store.NormalizeLabels([]string{label}), "")
}

func (b *Board) validate() error {
	if len(b.Columns) == 0 {
		return errors.New("config has no columns")
	}
	if b.ArchiveDoneAfter != "" {
		if _, err := parseAge(b.ArchiveDoneAfter); err != nil {
			return fmt.Errorf("config: archiveDoneAfter %w", err)
		}
	}
	for _, id := range b.AssistantPlugins {
		if strings.TrimSpace(id) == "" {
			return fmt.Errorf("config: assistantPlugins must not hold an empty id")
		}
	}
	for _, r := range b.ReviewRepos {
		if owner, name, ok := strings.Cut(r, "/"); !ok || owner == "" || name == "" || strings.Contains(name, "/") {
			return fmt.Errorf("config: reviewRepos entry %q must be owner/name", r)
		}
	}
	for _, t := range b.AssistantTools {
		if !strings.HasPrefix(t, "mcp__") || len(t) == len("mcp__") {
			return fmt.Errorf("config: assistantTools entry %q must be an MCP tool pattern starting with mcp__", t)
		}
	}
	names := strings.Join(harness.Names, ", ")
	if !harness.Valid(b.DefaultAgent) {
		return fmt.Errorf("config: defaultAgent %q must be one of %s", b.DefaultAgent, names)
	}
	if err := validAgents("agents", "defaultModel", b.Agents); err != nil {
		return err
	}
	if b.Helper != nil && !harness.Valid(b.Helper.Agent) {
		return fmt.Errorf("config: helper.agent %q must be one of %s", b.Helper.Agent, names)
	}
	if b.Assistant != nil && !harness.Valid(b.Assistant.Agent) {
		return fmt.Errorf("config: assistant.agent %q must be one of %s", b.Assistant.Agent, names)
	}
	if HelperOf(b.Assistant, b.AgentName(), "").Agent == harness.Codex {
		for _, t := range b.AssistantTools {
			if _, tool := codex.SplitTool(t); strings.Contains(tool, "*") {
				return fmt.Errorf("config: assistantTools entry %q: the assistant runs on codex, which takes a whole server (mcp__<server>__*) or exact tool names", t)
			}
		}
	}
	for name, c := range b.LabelColors {
		if !ValidColor(c) {
			return fmt.Errorf("config: labelColors entry %q has color %q, which must be #rgb, #rrggbb or an ANSI number 0-255", name, c)
		}
	}
	if b.Columns[0].InReviewLane() {
		return fmt.Errorf("config: the first column must not be in the %s lane, since new cards land there", LaneReview)
	}
	seen := map[string]bool{}
	for _, c := range b.Columns {
		if c.ID == "" || c.Name == "" {
			return errors.New("config: every column needs an id and a name")
		}
		if seen[c.ID] {
			return fmt.Errorf("config: duplicate column id %s", c.ID)
		}
		seen[c.ID] = true
		if c.Lane != "" && !c.InReviewLane() {
			return fmt.Errorf("config: column %s has unknown lane %q, only %q is supported", c.ID, c.Lane, LaneReview)
		}
		if err := validAgents("column "+c.ID+" agentOverrides", "modelOverride and effortOverride", c.AgentOverrides); err != nil {
			return err
		}
		if c.KeepAgent && (c.AutoSpawn || c.IsDone()) {
			return fmt.Errorf("config: keepAgent column %s must not be autoSpawn or Done", c.ID)
		}
	}
	if t := b.IssueTracker; t != "" && t != TrackerLinear && t != TrackerGitHub {
		return fmt.Errorf("config: issueTracker must be %q or %q, not %q", TrackerLinear, TrackerGitHub, t)
	}
	if d := b.QuickWorkdir; d != "" && d != QuickWorktree && d != QuickRoot {
		return fmt.Errorf("config: quickWorkdir must be %q or %q, not %q", QuickWorktree, QuickRoot, d)
	}
	if f := b.PRFlow; f != nil {
		if err := b.checkColumns("prFlow", f.Requested, f.Opened, f.ChangesRequested, f.Merged, f.Released); err != nil {
			return err
		}
		if c, _ := b.Find(f.Requested); f.Requested != "" && !c.IsAgent() {
			return errors.New("config: prFlow.requested must be an autoSpawn column")
		}
		if m := f.ChangesRequestedMode; m != "" && m != ChangesModePropose && m != ChangesModeFix && m != ChangesModeOff {
			return fmt.Errorf("config: prFlow.changesRequestedMode must be %q, %q or %q, not %q", ChangesModePropose, ChangesModeFix, ChangesModeOff, m)
		}
	}
	if f := b.ReviewFlow; f != nil {
		return b.checkColumns("reviewFlow", f.Requested, f.Started, f.Reviewed, f.Approved, f.Updated, f.Done)
	}
	return nil
}

// checkColumns rejects a flow target that names no column. Empty ones are fine.
func (b *Board) checkColumns(flow string, refs ...string) error {
	for _, ref := range refs {
		if _, ok := b.Find(ref); ref != "" && !ok {
			return fmt.Errorf("config: %s names unknown column %q", flow, ref)
		}
	}
	return nil
}

// WorktreesPath is where task worktrees live: worktreesDir resolved against
// the repo root, or .drover/worktrees when unset.
func (b *Board) WorktreesPath(root string) string {
	dir := b.WorktreesDir
	if dir == "" {
		dir = DefaultWorktreesDir
	}
	if filepath.IsAbs(dir) {
		return filepath.Clean(dir)
	}
	return filepath.Join(root, dir)
}

func (b *Board) Column(id string) (Column, int, bool) {
	for i, c := range b.Columns {
		if c.ID == id {
			return c, i, true
		}
	}
	return Column{}, -1, false
}

// Find resolves a column by id or by case-insensitive name, as automation
// targets may use either.
func (b *Board) Find(ref string) (Column, bool) {
	if c, _, ok := b.Column(ref); ok {
		return c, true
	}
	for _, c := range b.Columns {
		if strings.EqualFold(c.Name, ref) {
			return c, true
		}
	}
	if strings.EqualFold(ref, legacyWaitingName) {
		return b.Find(waitingName)
	}
	return Column{}, false
}

// AgentName is the harness of new cards.
func (b *Board) AgentName() string { return cmp.Or(b.DefaultAgent, harness.Claude) }

// AgentSettings are the model and effort agent runs with in c.
func (b *Board) AgentSettings(c Column, agent string) AgentSettings {
	if agent == "" || agent == harness.Claude {
		return AgentSettings{Model: c.ModelOverride, Effort: c.EffortOverride}
	}
	col, def := c.AgentOverrides[agent], b.Agents[agent]
	return AgentSettings{Model: cmp.Or(col.Model, def.Model), Effort: cmp.Or(col.Effort, def.Effort)}
}

// validAgents checks the settings under key, which hold every harness but
// Claude Code, whose settings are claudeKeys. Codex is the only one, so the
// efforts are its.
func validAgents(key, claudeKeys string, agents map[string]AgentSettings) error {
	for name, a := range agents {
		if name == "" || name == harness.Claude || !harness.Valid(name) {
			return fmt.Errorf("config: %s key %q must be one of %s; Claude Code uses %s", key, name, strings.Join(harness.Names[1:], ", "), claudeKeys)
		}
		if a.Effort != "" && !slices.Contains(codex.Efforts, a.Effort) {
			return fmt.Errorf("config: %s.%s.effort %q must be one of %s", key, name, a.Effort, strings.Join(codex.Efforts, ", "))
		}
	}
	return nil
}

// HelperOf is helper with the defaults of drover's calls filled in: harness
// agent, or Claude Code, on model when that is Claude Code and on the
// harness's own default otherwise.
func HelperOf(h *HelperAgent, agent, model string) HelperAgent {
	var out HelperAgent
	if h != nil {
		out = *h
	}
	out.Agent = cmp.Or(out.Agent, agent, harness.Claude)
	if out.Model == "" && out.Agent == harness.Claude {
		out.Model = model
	}
	return out
}

// FindFrom is Find for a card in column from: a name that columns in both
// lanes share, like "Done", resolves to the one in from's lane.
func (b *Board) FindFrom(ref string, from Column) (Column, bool) {
	if c, _, ok := b.Column(ref); ok {
		return c, true
	}
	var first Column
	found := false
	for _, c := range b.Columns {
		if !strings.EqualFold(c.Name, ref) {
			continue
		}
		if c.Lane == from.Lane {
			return c, true
		}
		if !found {
			first, found = c, true
		}
	}
	return first, found
}

// PermissionMode is the column's own mode, else the board default, else ""
// to leave the choice to Claude Code.
func (b *Board) PermissionMode(c Column) string {
	switch {
	case c.PermissionMode != "":
		return c.PermissionMode
	case b.DefaultPermissionMode != "":
		return b.DefaultPermissionMode
	default:
		return ""
	}
}

// FirstColumn is where new and imported cards land.
func (b *Board) FirstColumn() Column { return b.Columns[0] }

// ErrNoReviewLane is what starting a review on a board without a review lane
// reports.
var ErrNoReviewLane = errors.New(`no review lane: give columns "lane": "review" in your config`)

// ReviewEntry is where a card you review starts: the review lane's first agent
// column, else its first column. It reports false when the board has no review
// lane.
func (b *Board) ReviewEntry() (Column, bool) {
	var first *Column
	for i, c := range b.Columns {
		switch {
		case !c.InReviewLane():
		case c.IsAgent():
			return c, true
		case first == nil:
			first = &b.Columns[i]
		}
	}
	if first == nil {
		return Column{}, false
	}
	return *first, true
}

// ReviewImport is where an imported PR to review lands: the reviewFlow's
// reviewed column once you have reviewed it, else its requested column.
// Without that column it is the review lane's first column without an agent,
// else the first column.
func (b *Board) ReviewImport(reviewed bool) Column {
	if f := b.ReviewFlow; f != nil {
		ref := f.Requested
		if reviewed {
			ref = f.Reviewed
		}
		if c, ok := b.Find(ref); ok && ref != "" {
			return c
		}
	}
	for _, c := range b.Columns {
		if c.InReviewLane() && !c.IsAgent() && !c.IsDone() {
			return c
		}
	}
	return b.FirstColumn()
}

// DoneColumn is the first column with the done role, or the zero Column.
func (b *Board) DoneColumn() Column {
	for _, c := range b.Columns {
		if c.IsDone() {
			return c
		}
	}
	return Column{}
}

func Default() *Board {
	return &Board{
		ArchiveDoneAfter: "7d",
		Notifications:    DefaultNotifications(),
		AutoName:         true,
		SplitByPR:        true,
		Columns: []Column{
			{ID: "planning", Name: "Planning", Color: "#8b5cf6", AutoSpawn: true, PermissionMode: "plan", PlanExitTarget: "Executing", NoWorktree: true},
			{ID: "executing", Name: "Executing", Color: "#3b82f6", AutoSpawn: true, Automations: Automations{OnTurnEnd: []Automation{waitingForYou("waiting-for-me")}}},
			{ID: "waiting-for-me", Name: waitingName, Color: "#06b6d4", AutoSpawn: true},
			{ID: "in-review", Name: "In review", Color: "#f59e0b", AutoSpawn: true,
				Automations: Automations{OnEnter: []Automation{{Name: "Review", Type: "send_message", Message: "/pr-review-toolkit:review-pr"}}}},
			{ID: "done", Name: "Done", Role: "done", Color: "#10b981"},
			{ID: "review-requested", Name: "Review requested", Lane: LaneReview, Color: "#a855f7"},
			{ID: "reviewing", Name: "Reviewing", Lane: LaneReview, Color: "#ec4899", AutoSpawn: true, EffortOverride: "high",
				Automations: Automations{
					OnEnter:   []Automation{{Name: "Re-review", Type: "send_message", Message: reReviewMessage, ConditionScript: afterReview}},
					OnTurnEnd: []Automation{triageAfterReview("triage")},
				}},
			{ID: "triage", Name: "Triage findings", Lane: LaneReview, Color: "#f97316", AutoSpawn: true},
			{ID: "waiting-on-author", Name: "Waiting on author", Lane: LaneReview, Color: "#64748b"},
			{ID: "review-done", Name: "Done", Role: "done", Lane: LaneReview, Color: "#10b981"},
		},
		ReviewFlow: &ReviewFlow{
			Requested: "review-requested",
			Started:   "triage",
			Reviewed:  "waiting-on-author",
			Approved:  "review-done",
			Updated:   "reviewing",
			Done:      "review-done",
		},
		PRFlow: &PRFlow{
			Requested:            "waiting-for-me",
			Opened:               "in-review",
			ChangesRequested:     "executing",
			ChangesRequestedMode: ChangesModePropose,
			Merged:               "done",
			Released:             "done",
		},
	}
}
