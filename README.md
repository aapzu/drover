# drover

A kanban board for AI coding agents, in your terminal. Move a card, an agent
starts.

```
 ▦ drover     my-app on main                                              ⠧ 1 working  ◆ 1 need you
 1 Planning 1            2 Executing 1           3 Code Review 1
 plan · opus · xhigh     auto · opus · xhigh · ⚡2 auto · ⚡2
╭──────────────────────╮╭──────────────────────╮╭──────────────────────╮
│ #3 Upgrade React     ││ #1 Fix the login bug ││ #2 Add dark mode     │
│ ○ not started        ││ ◆ needs you fix-the… ││ ⠧ working add-dark…  │
╰──────────────────────╯╰──────────────────────╯╰──────────────────────╯
╭─ #1 Fix the login bug · enter to attach, Ctrl-q inside to return ───────────────────────────╮
│ live view of the agent's terminal …                                                          │
```

## Requirements

- `tmux` and `git`
- [Claude Code](https://claude.com/claude-code) (`claude`) on your `PATH`, signed in
- Optionally [Codex](https://github.com/openai/codex) (`codex`), signed in, to run
  cards on it; see [Codex](#codex)

## Install

```sh
go install github.com/aapzu/drover@latest
# or, from a checkout:
go build -o ~/.local/bin/drover .
```

Or download a macOS or Linux binary from the
[Releases](https://github.com/aapzu/drover/releases) page. `drover --version`
prints the version.

Install the binary somewhere permanent. Claude's hooks call it to report
activity, so don't run it with `go run`.

### Updating

When the board opens it checks GitHub for a newer release, at most once a day,
and says so in the footer. That startup check is the only one that is cached.
Press `V` to check for updates right now, or `U` to look up the newest release
and install it: both always ask GitHub. Installing verifies the checksum and
replaces the binary, then offers to restart the board on it. `drover update`
does the same from the shell, and `drover update --check` only reports.

Local builds and `go install` of a commit never check; `go install ...@latest` does, and `U` replaces that binary too. Turn the check off with
`disableUpdateCheck` or `DROVER_NO_UPDATE_CHECK=1`.

To see what each release changed, press `ctrl+k` and pick "Changelog". It shows
the notes built into your binary, so it lists releases up to the one you have.

## Use

```sh
cd your-repo
drover
```

Then bring in the work you already have:

1. Press `I` to import your Claude Code and Codex sessions. Running agents
   become cards in the first agent column, and past sessions land in the first
   column, ready to resume. See
   [Importing agents and sessions](#importing-agents-and-sessions). `tab`
   switches to [Linear](#linear) or [GitHub](#github-issues) issues and
   [PRs to review](#importing-prs-to-review).
2. Or press `n` to start a new card with an agent, or `ctrl+n` to start one
   in the [review lane](#the-review-lane). `K` starts a card with options: its
   agent, Claude Code or [Codex](#codex), a model it keeps in every column, and
   [labels](#labels). For a throwaway session with no
   card, column or PR, press `w` and then `n` to start a
   [quick task](#quick-tasks).

Press `?` for every shortcut, or `ctrl+k` to search cards (enter opens one full screen) or run a command.

With the mouse on (`M` toggles it), drag a card onto another column to move it, ctrl+click
cards (or shift+click for the block of cards from the selected card to the clicked one, across columns) and drag any of them to move
them all, double-click a card to attach, drag a column's right edge, the preview's top border or the review lane's
divider to resize, click the preview to type into the agent, click the assistant
panel to type into it, and click a row of the quick tasks panel to select it
(double-click attaches). Dragging over the preview or the assistant panel
selects text and copies it, without the panes' borders; double click selects a
word, triple click a line, and dragging after either extends the selection by
words or lines. While you type into an agent that reads mouse reports,
clicks go to it instead. To select text anywhere else with the
terminal's own selection, hold Option on macOS or Shift elsewhere while
dragging. Terminals often keep Shift and Ctrl clicks for themselves, so `space` also
selects the card under the cursor, `shift+↑↓` (or shift+scroll) extends the selection,
`ctrl+a` selects every card in the column (or unselects them if all are) and `esc` clears it.
`H`/`L`, `m`, `s`, `r`, `S`, `u`, `A`, `b`, `P`, `#` and `x` act on every selected card.
`s`, `r`, `S` and `u` run once per agent when cards share one, and `s` skips cards with
no running agent. `A`, `b` and `P` undo themselves when every selected card already has
the flag, and `x`, `A` and `b` leave out selected cards that a filter, a fold or a hidden
lane keeps off the screen. A quick task always acts alone. Layout is saved in `ui.json`
in the project's state directory.

In live mode (`tab` or a click on the preview) every key goes to the agent,
`esc` and `ctrl+c` included, except `ctrl+z`, which is ignored so it can't stop
the agent. `ctrl+q` returns to the board, and `ctrl+k` opens the command palette.
`shift+enter` inserts a newline in terminals that report it (iTerm2, xterm);
elsewhere use `alt+enter`.

The mouse wheel over the preview scrolls the agent's history, as do `pgup` /
`pgdown` on the board. When the agent has no history and doesn't read mouse
reports, the wheel sends it `pgup` /
`pgdown`. Typing in live mode jumps back to the bottom.

## Columns

A board is a row of columns defined in your [config](#where-settings-live).
Each card sits in one of them, and where it sits decides what happens to its
agent and worktree. Each of `columns`, `prFlow` and
`reviewFlow` comes whole from the highest config that sets it. `O` edits column
settings in the config that holds the columns; see
[Settings view](#how-it-works).

Every column is one of three kinds:

| Kind | Set with | Agent | Enter automations | Worktree |
| --- | --- | --- | --- | --- |
| **Agent** | `"autoSpawn": true` | started or resumed with the column's settings | every row runs | created on entry if missing, unless `noWorktree` |
| **Plain** | neither | none; a running agent is suspended, unless `keepAgent` is set | `send_message` is skipped, `run_script` and `notify` run | kept |
| **Done** | `"role": "done"` | suspended on entry; `r` resumes it in place | none | kept until the card is archived |

- **Agent** columns do the work. Moving a card in starts its agent, and a
  card going to Done or to a plain column suspends it. Turn-end automations
  run after each of its turns. A move never removes a worktree or resets the
  conversation; deleting or archiving a card does.
- **The first column** is where new cards land: `drover add`, the assistant,
  Linear or GitHub issues and imported past sessions. They start no agent. In the default
  board that is Planning, where a card reads `○ not started` until you press
  `enter` or `r` on it, or move it to another agent column. A card whose agent
  was stopped reads `⏸ suspended` or `■ exited` instead, and resumes its
  conversation when started. If agents were running when the board last
  closed and are gone when it opens, as after a restart or crash, the board
  offers to resume them all; one that died mid-turn is told to continue its
  work. A card that hasn't started holds no slot toward
  `maxConcurrent`; starting it takes one, suspending the longest-idle agent
  if all are busy or queueing behind them.
- **Plain** columns are for waiting, such as "In review" or "Verify in
  develop". Their automations can ping you with `notify` or run a check with
  `run_script`, for example `go test ./...` as a `conditionScript` on a
  `move_to_column` row. With `keepAgent` set, a running agent stays running when
  a card moves in; the column starts none, and its agent keeps its model, effort
  and permission mode, unless a move into its worktree is already pending. The
  idle timeout and slot evictions skip that agent, though it still counts toward
  `maxConcurrent`.
- **Done** cards can be archived; `archiveDoneAfter` does it automatically.
  See [How it works](#how-it-works).

Each column takes these fields:

| Field | Meaning |
| --- | --- |
| `id` | Unique. Used in targets such as `prFlow` and `planExitTarget`. |
| `name` | Shown on the board. Targets and the CLI also accept it, case-insensitively. |
| `lane` | `review` puts the column in the [review lane](#the-review-lane). Not allowed on the first column. |
| `role` | `done`. Leave it out for other columns. A `todo` role from older versions is dropped when the board loads, and its cards move to the first column. |
| `color` | Header color, such as `"#3b82f6"`. |
| `autoSpawn` | Makes an agent column. |
| `keepAgent` | On a plain column: keeps a running agent when a card moves in, instead of suspending it. Not allowed with `autoSpawn` or Done. |
| `permissionMode` | Passed as `claude --permission-mode`. Without it, the board's `defaultPermissionMode`, or Claude Code's own default. |
| `modelOverride` | Passed as `claude --model`. Without it, the board's `defaultModel`, which defaults to `default`: Claude Code's own default model, as in `/model`. A card started on a model of its own (`K`, `drover add --model`) keeps it in every column. |
| `effortOverride` | Passed as `claude --effort`. |
| `planExitTarget` | Where a card goes once its plan is approved. Only meaningful in a column with `permissionMode` `plan`. |
| `noWorktree` | On an agent column: runs the agent in the project root until the card has a worktree. The default Planning column sets it, so a new session starts without waiting for one. Moving the card into an agent column without it creates the worktree and resumes the conversation there (for a review-lane column, in the background; see [The review lane](#the-review-lane)). Use it only for agents that don't edit files, such as plan mode. |
| `automations` | `onEnter` and `onTurnEnd` rows; see [Automations](#automations). |

A model or effort change respawns the agent with `--resume`. A permission
change switches it in place while it is idle, and respawns it when that fails
or the new mode is left to Claude Code. A respawn, or a suspend on a move into
a plain column, waits until the agent's background tasks (subagents, background
shells) finish, since stopping the agent would kill them. A move to Done or a
suspend you ask for stops it at once, and the card log notes any background
tasks that were lost. A card keeps one conversation across every column.

```json
{
  "columns": [
    { "id": "planning", "name": "Planning", "autoSpawn": true, "permissionMode": "plan", "planExitTarget": "Executing", "noWorktree": true },
    { "id": "executing", "name": "Executing", "autoSpawn": true },
    { "id": "in-review", "name": "In review",
      "automations": { "onEnter": [ { "name": "Ping", "type": "notify", "body": "PR #{{prNumber}} is in review" } ] } },
    { "id": "done", "name": "Done", "role": "done" }
  ]
}
```

With no columns in either config, the board uses this default, with `prFlow`
moving a card to Waiting for you when an agent is asked to open a PR, to In
review once it is open, and to Done once it merges:

| Column | Kind |
| --- | --- |
| Planning | Agent, in `plan` mode; approved plans go to Executing |
| Executing | Agent |
| Waiting for you | Agent |
| In review | Agent; on entry it runs `/pr-review-toolkit:review-pr` |
| Done | Done |
| Review requested | Plain, in the review lane; [imported](#importing-prs-to-review) PRs awaiting your review land here |
| Reviewing | Agent, in the review lane, at `high` effort; on entry after a review of yours it asks for a re-review of the new commits |
| Triage findings | Agent, in the review lane |
| Waiting on author | Plain, in the review lane; the agent is suspended |
| Done | Done, in the review lane |

The last five are the [review lane](#the-review-lane) and come with a
`reviewFlow` that moves the cards of PRs you review through them.

When an Executing agent finishes a turn and its reply asks you for something it waits on, such as a decision, your opinion, an approval or a step only you can take, the card moves to Waiting for you. A report of finished work or of something still running, such as CI, doesn't move it. Each turn end on Executing costs one short Haiku check. A custom board gets this row by default when its `executing` column has no `onTurnEnd` and the board has a column with id or name `waiting-for-me`, `Waiting for you` or `waiting`; set `"onTurnEnd": []` to turn it off.

## How it works

- **Settings live outside the repo.** Only the one-time import of old
  `drover.json` files reads the repo. See
  [Where settings live](#where-settings-live). With no columns in either
  config the board uses a built-in default (Planning, Executing, Waiting for
  me, In review, Done, and the review lane); press `W` to write it to the
  project config. `worktreesDir` (default `.drover/worktrees`) is where
  worktrees go, relative to the repo root or absolute, e.g. `.claude/worktrees`.
  `splitByPR`, `teamReviewRequests`, `reviewRepos` (see
  [Importing PRs to review](#importing-prs-to-review)) and those under
  [Agents and notifications](#agents-and-notifications) work in either config.
- **Archiving Done.** `archiveDoneAfter` (e.g. `"7d"`, `"36h"`) hides cards
  that have sat in Done that long. Archived cards stay in the state file and
  the column header shows how many are hidden (`Done 4 +37`). The built-in
  board uses `7d`; with the setting missing from a board you wrote nothing is
  archived automatically. Archiving
  removes the card's worktree; a worktree shared by several cards goes once all
  of them are archived. `A` on one card asks before deleting uncommitted
  changes; with several selected it doesn't ask, and a card with uncommitted changes
  fails with "archive it alone to force". `C` and the automatic archive keep such a worktree.
- **Card order.** A column lists the card that entered it last first. `P` pins
  the selected card above the rest (`⚑`) and unpins it again. The pin stays
  when the card moves.
- **Settings view.** `o` changes the settings. Each row shows where its value
  comes from: `project`, `global` or `default`. Enter edits, Tab picks the
  global or the project config, and `x` removes the override. `/` searches the
  options by name or JSON key (esc clears the search). Every setting is there.
  Lists such as `reviewRepos` and long texts such as `changesRequestedMessage`
  open a multi-line box (one entry per line for a list, Ctrl+S saves); an empty
  list in the project config turns off the global one. For a setting that names
  a column, `←` `→` pick the column or `—` for none, and Enter saves. Per-repo
  options (`worktreesDir`, `defaultBaseBranch`, `initScript`, `linkUntracked`,
  `linkFiles`, `linkExclude`, `issueTracker`, `quickWorkdir`) default to the
  project config and the rest to the global one. `prFlow` and `reviewFlow`
  options edit the config that holds the columns. The `Columns…` row at the
  bottom, or `c` (`O` on the board), opens a column's settings: pick a column,
  then its name, color, permission mode, model and effort (for Claude Code and
  for Codex), `role`, `lane`, `autoSpawn`, `keepAgent`, opening prompt,
  `planExitTarget` or `noWorktree`. These save to the config that holds the
  columns. If neither does, the first edit copies the default board into the
  global config, so press `W` first to keep it per repo. The opening prompt
  is the first `onEnter` row, when it is a `send_message` without a condition:
  Enter edits it in a multi-line box (Ctrl+S saves, an empty prompt removes the
  row) and adds the row if the column has none. Columns can't be added, removed
  or reordered there, and other automations are edited by hand in that file.
- **Label settings.** The `Labels…` row in the settings, or `l` there, lists the
  board's labels: `a` adds one, Enter edits its name and color, `x` removes it.
  See [labels](#labels).
- **New cards.** `n` adds a card to the first column and starts its agent on
  that column's settings (the default board uses Planning in `plan` mode), in
  the project root when the column sets `noWorktree`, as Planning does by
  default, and otherwise in the card's own worktree. Your first message becomes
  the card's title, which Claude Haiku then shortens to a few words unless
  `autoName` is `false`. The
  branch is named from the card when its worktree is created, so a card that
  still has no title then gets `task-<id8>`. Leaving the session without typing
  anything deletes the card, and its worktree and that unused branch if it has
  any.
- **Worktree per task.** Entering an agent column without `noWorktree` creates
  `.drover/worktrees/drover-<N>` on branch `<slug>-<id8>` from the base branch
  (the configured `defaultBaseBranch`, else `main`, `master` or the branch
  checked out in the project root).
  Moving a card never removes it: Done suspends the agent and keeps the
  worktree, and archiving the card suspends the agent again and removes it,
  asking first if there are uncommitted changes. To reopen a finished card,
  press `r` on it in Done (or run `drover resume`): its agent resumes there,
  and the card is restored if it was archived. `archiveDoneAfter` skips a card
  while its agent runs. Branches are never deleted, except the unused one of a
  new session left empty.
- **Worktree setup.** With `"linkUntracked": true`, each new worktree gets
  symlinks to what git doesn't track in the main checkout, gitignored files
  such as `.env` included, so edits show in both places. `linkFiles` limits
  that to the paths it lists, and then `linkExclude` is ignored; otherwise
  everything is linked except the paths in `linkExclude`. `.claude`,
  `.drover`, the worktrees directory, every `node_modules` and any directory
  holding a `.git`, such as another tool's worktree, are never linked. The
  links never count as uncommitted changes, but links to files git doesn't
  ignore show as untracked there, so stage by path rather than with
  `git add -A`. Build output and caches are linked too, so a build in one
  worktree writes into the main checkout; list them in `linkExclude`.
  `initScript` then runs with `sh -c` in the new worktree before the agent
  starts, for example `pnpm i`. If it fails, so does the move, and the next
  start runs it again. [Quick tasks](#quick-tasks) skip it. Moving an agent
  that is already working in the project root into a review-lane column is the
  exception: the move doesn't wait for setup and succeeds even if it fails; see
  [The review lane](#the-review-lane).
- **Keeping up with the base branch.** `u` fetches the card's base branch and
  fast-forwards the worktree to it. When the branch has commits of its own,
  a running agent is asked to merge it instead. `u` refuses while the agent
  is working or the worktree has uncommitted changes.
- **Column settings.** Each column's agent settings become Claude Code flags.
  See [Columns](#columns) for what each one does.
- **Automations.** Columns run rows when a card enters them or an agent's
  turn ends; see [Automations](#automations). `planExitTarget` moves a card
  once its plan is approved.
- **Context and cost.** After each turn the board reads the conversation's
  transcript. Cards show how full the agent's context is, like `42%`. Press
  `$` for each card's estimated cost at list prices and the board's total,
  or `d` to show each card's cost on the board too. Codex cards show their
  context but no cost.
- **Agents know the board.** Each agent gets `--append-system-prompt` telling
  it that it runs on a drover board, that its card number is in its
  `$DROVER_TASK_NUMBER` environment variable, its labels in
  `$DROVER_TASK_LABELS`, and how to use `drover move`, `drover label` and
  `drover list`, so "move this card to In review" works in a conversation.
  Moves behave as when you make them: a column without an agent suspends it.
  This is not the `$DROVER_TASKNUMBER` that automation scripts get.
- **Activity.** A `--settings` file adds Claude Code hooks that append events
  to `sessions/…/events.jsonl` in the state directory. The board reads them
  to show working, idle and needs-you states and to run turn-end automations.

## Labels

Labels sort cards into kinds, such as `bug` or `frontend`. They show as
colored chips on a row of their own, or as colored dots on compact cards, and
`/` and `ctrl+k` find cards by them.

- `#` opens the label picker for the card, or for every selected card. Type to
  filter, enter adds or removes the label under the cursor, and enter on a name
  no card has yet creates it. `esc` closes it.
- `K` starts a card with labels: type one and press `enter` or `,`; the board's
  labels complete as you type, and `backspace` removes the last one.
- `drover label 4 +bug -wip` adds and removes labels from a shell, and
  `drover add -l bug` adds a card with one. See [Command line](#command-line).
- Importing a [Linear](#linear) or [GitHub](#github-issues) issue or a
  [PR to review](#importing-prs-to-review) copies its labels once. They aren't
  synced afterwards.
- Labels are compared ignoring case, and a comma in one becomes a space.
- An agent gets its card's labels, comma-separated, in `$DROVER_TASK_LABELS`.
  A change reaches it the next time it starts, and `drover label <number>` prints
  the current ones.
- Each label gets a color from its name. `labelColors` in a
  [config file](#where-settings-live) pins one by name, ignoring case, as
  `#rrggbb`, `#rgb` or an ANSI color number:
  `"labelColors": {"bug": "#f87171", "docs": "8"}`. Project entries add to
  global ones.
- `Labels…` in the settings (`o`, then `l`) adds, renames, recolors and removes
  labels. Pick one of ten colors, or type one as `#rrggbb`, `#rgb`, `r,g,b` or
  an ANSI number. A new label goes in the global config; Tab picks the project
  one. Renaming or removing a label changes every card on this board that has
  it, archived ones too, and asks first. Cards of other repos keep the old name.

## Agents and notifications

These settings work in the global and the project config. Both files are
reloaded while the board runs.

```json
{
  "maxConcurrent": 8,
  "idleTimeoutMinutes": 0,
  "notifications": { "turnDone": true, "needsYou": true, "planReady": true, "exited": true, "cooldownSeconds": 10 },
  "autoName": true,
  "disableUpdateCheck": false
}
```

- **`maxConcurrent`** (default 8) caps running agents. Further starts queue,
  except that a start you make suspends the agent that has been idle longest,
  but never one in a `keepAgent` column or one with runs scheduled.
- **`idleTimeoutMinutes`** suspends an agent once it has been idle that long,
  except one in a `keepAgent` column or one with runs scheduled (see
  [Polling agents](#polling-agents)). `r` resumes it. 0, the default, never does.
- **`notifications`** shows a desktop notification and a notice on the board
  when an agent finishes a turn and stays idle, asks for a permission, has a
  plan for you to approve, or exits by itself. Each is on by default and fires
  at most once per `cooldownSeconds` for each agent.
- The agent you're attached to or typing into neither notifies you nor times
  out.
- **`autoName`** titles a new session's card with a short summary of your
  first message, written with `claude -p --model haiku`. A title you edit is
  never replaced.
- `E` renames the selected card: the input starts with its current title and
  swaps in a suggestion made the same way as `autoName`'s, unless you've started
  typing. It works whether or not `autoName` is on.
- **`disableUpdateCheck`** (default `false`) stops the board from checking
  GitHub for a newer release when it opens. See [Updating](#updating).
- **`issueTracker`** (`"linear"`, the default, or `"github"`) picks the issue
  tracker the import view lists. See [Linear](#linear) and
  [GitHub issues](#github-issues).
- **`quickWorkdir`** (`"worktree"`, the default, or `"root"`) picks where
  [quick tasks](#quick-tasks) run: in a worktree of their own, or in the main
  checkout.
- **`assistantPlugins`** and **`assistantTools`** (both empty by default) give
  the assistant MCP tools, such as Slack's, so you can ask it to read a source and
  turn what it finds into cards. `assistantPlugins` lists Claude Code plugin ids
  to enable, like `"slack@claude-plugins-official"`; `assistantTools` lists the
  tool patterns it may use without asking, each starting with `mcp__`, like
  `"mcp__plugin_slack_slack__slack_read_*"`. On Codex, see
  [the Codex assistant](#the-assistant-on-codex). Allow only read tools unless you
  want it to write. A value in the project config replaces the global one.
  What those tools return can come from anyone, so the assistant is told to
  treat it as data and to ask before adding cards from it. An enabled plugin
  runs as a whole, hooks included, and those aren't limited by the
  assistant's tool rules, so list only plugins you trust.

### Polling agents

An agent that sets up its own runs, with `/loop`, `ScheduleWakeup` or
`CronCreate`, is polling. The board reads those calls from the agent's hooks and
its conversation, so it also finds runs that were set up before drover noticed
the agent, and shows the wait instead of plain idle:

- The card shows `⏲ in 4m12s`, the time to the agent's next run, and `+N` when
  it has more runs scheduled. The header counts polling agents apart from idle
  ones.
- `i` lists the card's runs: when, wakeup or cron, how often it ran, and why.
- `T` opens a timeline with a row for each polling card and a mark where each
  run falls in the next hour, six hours or day (`←` `→` change the span, `enter`
  goes to the card).
- An agent with runs scheduled is not suspended by `idleTimeoutMinutes` or to
  free a slot, because Claude Code loses its runs when the agent stops. They are
  dropped from the board when the agent stops running.
- A conversation you resume, with `r` or `/resume`, gets back the crons Claude
  Code restores for it, so the board shows them too.

## Codex

Cards run on Claude Code unless you pick Codex. `defaultAgent` sets the harness
of new cards, and a card keeps the one it started on in every column, because a
conversation can't move between them. `K` picks the agent and model of
one card from a list: Codex's are the ones `codex debug models` lists, and you can
type any other. `drover add --agent codex` does the same from the shell.
Inside a card, `drover add` defaults to the running agent via
`$DROVER_TASK_AGENT`. An explicit `--agent` takes precedence. Outside a
card, the board's `defaultAgent` applies.

```json
{
  "defaultAgent": "claude",
  "agents": { "codex": { "model": "gpt-5.6-sol", "effort": "high" } },
  "columns": [
    {"id": "exec", "name": "Executing", "autoSpawn": true, "agentOverrides": {"codex": {"effort": "xhigh"}}}
  ],
  "helper": { "agent": "claude", "model": "haiku" },
  "assistant": { "agent": "claude", "model": "sonnet" }
}
```

- **`agents.codex`** holds Codex's default `model` and `effort`. A column's
  `modelOverride` and `effortOverride` are Claude Code's; `agentOverrides.codex`
  sets them for Codex cards. Without either, Codex uses its own config.
- **Permission modes** keep Claude Code's names and map onto Codex's sandbox and
  approvals: `plan` runs read-only, `default` and `acceptEdits` both let it
  write the workspace and ask you when it needs more, `auto` hands approvals to
  Codex's auto-reviewer, `dontAsk` never asks and `bypassPermissions` turns off
  sandbox and approvals. Moving a card to a column with another mode switches
  Codex in place through its `/permissions` menu. The menu has nothing for
  `dontAsk`, so that resumes Codex in a new process, as does a column without a
  mode, another model or effort, or a menu drover can't read. A menu
  choice you make in Codex yourself shows on the card when it matches a mode.
- **Missed hooks**: when Codex's hooks stop reporting, drover corrects the card
  from Codex's session file, and from its screen when Codex asks for your
  approval.
- **Plan mode**: Codex has no plan launch flag, so in a `plan` column drover
  types `/plan` once Codex shows its prompt, and Shift+Tab takes a resumed
  conversation out of Plan mode in other columns. When you approve a plan, with
  either "Yes" option, drover holds Codex in its hook, moves the card to
  `planExitTarget` and resumes Codex there with the target's sandbox, in its
  worktree.
- **Hooks**: drover passes its hooks to Codex with `-c` on every launch. The
  first time, Codex asks you to review them: the card shows `◆ trust hooks`, so
  attach and choose to trust them all. The command is the same for every card,
  so Codex asks again only when drover's path or its hooks change. In drover's
  sessions these hooks replace hooks for the same events that you define inline
  in `config.toml`.
- **Folder trust**: Codex asks before it works in a repository it doesn't trust
  yet. It saves the answer for the whole repository, worktrees included, so only
  the first card asks. The card shows `◆ trust folder` and drover offers to
  answer for you when the folder is the board's repository; otherwise attach and
  answer it.
- **Start**: Codex reports its session only with its first prompt, so drover
  types that prompt once Codex shows its prompt box. When a Codex card shows no
  prompt box and no question drover knows for 20 seconds, drover tells you that
  it waits for you.
- **Panes**: drover runs Codex without its workspace (`--disable
  tui_workspace`), so the agents list and the side panes don't open in a card.
- **Instructions**: drover gives Codex its board prompt as
  `developer_instructions`, after the `developer_instructions` in your
  `config.toml`.
- **`helper`** picks the harness and model of drover's own calls: summaries,
  automation conditions and card names. It defaults to `defaultAgent`: Claude
  Code on `haiku`, or `codex exec` on Codex's default model. `helper.model` is
  a model of that harness, so set `helper.agent` with it.
- **`assistant`** picks the harness and model of the
  [assistant](#asking-the-board). It defaults to `defaultAgent`: Claude Code on
  `sonnet`, or Codex on its default model. `assistant.model` is a model of that
  harness, so set `assistant.agent` with it. See
  [the Codex assistant](#the-assistant-on-codex).

Not on Codex yet: background tasks. A Codex card never [polls](#polling-agents):
Codex has no tool to schedule its own runs, and its scheduled tasks run in the
Codex app. drover also can't tell when you resume a Codex session outside the
board, so after `drover` hands one off, quit it before you start the card again,
or two processes share the conversation.

## Automations

A column's `automations` has two lists of rows. `onEnter` runs when a card
enters the column, `onTurnEnd` each time the agent there finishes a turn. Rows
run top to bottom, and a failing row is logged on the card without stopping
the rest; `move_to_column` ends the list either way. Nothing runs when a card enters Done.

| Type | Does | Fields |
| --- | --- | --- |
| `send_message` | types `message` into the agent, or queues it until the agent is idle | `message` |
| `run_script` | runs `script` with `sh -c` in the worktree, killed after `timeoutMinutes` (default 10) | `script`, `timeoutMinutes` |
| `notify` | shows a desktop notification and a notice on the board | `title` (default `{{title}}`), `body` (default `{{toColumn}}`) |
| `move_to_column` | moves the card, `onTurnEnd` only | `targetColumn` (default: the next column), `message` (sent after the move) |

- **Columns without an agent** run `run_script` and `notify` rows and skip
  `send_message`.
- **A fresh agent** starts with an `onEnter` group's first `send_message`,
  if it has no `condition` or `conditionScript`, instead of the task prompt, so a
  review column can open with `/code-review`.
- **`condition`** on any row asks `claude -p --model haiku` whether it holds
  for the agent's last reply. The row is skipped unless the answer is yes, and
  if the check itself fails a skipped `move_to_column` raises a notice.
- **`conditionScript`** on any row runs with `sh -c` in the worktree, with the
  same placeholders, `$DROVER_*` variables and `timeoutMinutes` (default 10) as
  `run_script`. The row is skipped unless it exits 0. Exits 1 to 125 are logged
  as not met. Anything else, such as 127 for a missing command, a script that
  can't start or a timeout, is logged as an error, and a skipped
  `move_to_column` then also raises a notice. A row with both a
  `condition` and a `conditionScript` needs both, and the script runs first. It
  runs before a `move_to_column` moves the card, so there `{{toColumn}}` is the
  current column, and only the row's `message` sees the target. To move on only
  when tests pass:
  `{ "type": "move_to_column", "conditionScript": "go test ./... >/dev/null 2>&1" }`.
- **Placeholders** in `message`, `script`, `conditionScript`, `title` and
  `body`: `{{title}}`, `{{description}}`, `{{taskNumber}}`, `{{taskId}}`, `{{branchName}}`,
  `{{baseBranch}}`, `{{worktreePath}}`, `{{projectPath}}`, `{{projectName}}`,
  `{{prUrl}}`, `{{prNumber}}`, `{{prTitle}}`, `{{prBranch}}`,
  `{{prReviewedSha}}` (the commit your latest review of the PR was on, empty
  before you review it), `{{issueKey}}`,
  `{{issueUrl}}`, `{{fromColumn}}`, `{{toColumn}}`, `{{trigger}}` and
  `{{agentReply}}`. In a `script` or `conditionScript` they are shell-quoted,
  and each is also set as an environment variable such as `$DROVER_TASKNUMBER`.

This repo's own board cleans up, simplifies, reviews and builds on entering
In review. At the end of each agent turn it asks for fixes if the review
reported issues, or has the agent open the PR once none remain (only on a card
with no PR yet). It also asks the agent to merge the base branch and resolve
the conflicts when the PR has any. The In review column notifies you when the
PR is in review.
The column's automations, trimmed to the review and PR steps:

```json
"automations": {
  "onEnter": [
    { "name": "Remove extra comments", "type": "send_message", "message": "Run comment-destroyer subagent unless you already ran it on the current diff." },
    { "name": "Simplify", "type": "send_message", "message": "Run /simplify unless you already ran it on the current diff." },
    { "name": "Review", "type": "send_message", "message": "Run /pr-review-toolkit:review-pr unless you already ran it on the current diff." },
    { "name": "Build", "type": "run_script", "script": "go build ./... && go vet ./..." },
    { "name": "Ping", "type": "notify", "title": "{{title}}", "body": "PR #{{prNumber}} is in review" }
  ],
  "onTurnEnd": [
    { "name": "Apply fixes", "type": "send_message",
      "message": "Apply the fixes the review found, then run go test ./...",
      "condition": "The message lists at least one specific review finding that is still open. Answer NO if it says nothing is left to apply, or lists findings only as skipped, declined, deferred or already fixed" },
    { "name": "Open PR", "type": "send_message",
      "message": "Commit the changes, push the branch and open the PR with gh pr create, then watch its checks.",
      "condition": "The message is a reply to the code review or to applying its fixes, and lists no review findings left to fix. Missing tests and uncommitted changes don't count as findings",
      "conditionScript": "test -z \"$DROVER_PRNUMBER\"" }
  ]
}
```

## One card per pull request

The first pull request an agent opens (`gh pr create` or `gh stack`) stays on
the session's own card, which moves to the `prFlow` opened column once the
agent's turn ends. Every further PR gets its own card (unless `splitByPR` is
off), so one session can ship several. The cards are marked `⧉ 1/3`, `⧉ 2/3`
and so on, and the marker has the same color on every card of the group. `f`
folds the current column to one card per session (`⧉ 1/3 +2` stands for two
more in that column), so a pile of merged PRs doesn't fill Done.

- The cards share one agent, worktree and conversation. `enter`, `tab`, `s`
  and the preview all reach the same agent from any of them.
- Moving a card into an agent column points the agent at that card: it takes
  that column's settings and runs its automations with the card's PR. Turn-end
  automations act only on the card the agent is working for.
- The agent stops once no card in the group is in an agent column. The
  worktree goes once every card is archived.
- Deleting a card removes only that card while others remain.
- **`splitByPR`** (default `true`): `false` in either config stops further
  PRs, opened or sent for review, from getting cards. Only the first stays on the session's own card; the rest are noted in
  its log and not tracked. A review you ask for in a session that has moved on
  from the first column gets no card at all. Existing split cards stay.
- `{{prUrl}}`, `{{prNumber}}`, `{{prTitle}}` and `{{prBranch}}` work in
  automations. `{{branchName}}` is the PR's branch when known.
- A card with a branch and no PR picks up the open PR on the branch its
  worktree is on now (one you opened by hand, or after the agent renamed the
  branch) and moves like one the agent opened. It is looked up once a minute and
  right after the card's turn ends, and a failed lookup shows a notice.
- `gh pr view` refreshes every open PR's card once a minute. Cards
  show `⚠ conflicts` (merge conflicts with the base branch), `✓ approved`,
  `✗ changes`, `⇉ queued` (in the merge queue), `⇢ auto-merge` (auto-merge is
  on), `merged` and `released`.
- Cards whose PRs are stacked (each targets the branch of the one below) sit
  together in a column with the tip on top, joined by a rail: solid green while
  every PR up to that card is approved or queued, dotted otherwise. When the PR
  below is in another column, the card's bottom border says where
  (`▶ #414 · In review`); a base other than the default branch is named there too.
- `Y` (or a click on it in the footer) merges the selected card's PR with your
  default merge method on the repository, after asking. The footer says what it
  will do: `Y merge`, `Y auto merge` when the PR is blocked and the repository
  allows auto-merge, or `Y cancel auto merge` while it's on. It shows nothing
  when the PR can't be merged or auto-merged, say a draft, one with conflicts or
  one behind its base. The footer follows the once-a-minute refresh; the key
  checks the PR again and says why if there is nothing to do. After it runs,
  Drover refreshes the card at once rather than at the next refresh.
  On a review card, `Y approve` approves the PR's head commit instead, after
  asking; it's hidden once you've approved that commit. It refuses when commits
  were pushed since the board last showed the PR, and warns when they were
  pushed since your last review.
  With several cards selected, `Y` checks each card's PR, asks once (naming the
  PRs it can't merge or approve and why), then merges or approves the rest.
  Selected cards hidden by a filter, fold or hidden lane are left out.
- `y` opens the selected card's PR in the browser, or the PR of every selected
  card when several are selected.

### Following a PR to release

`prFlow` moves PR cards as their PR progresses. Targets are
column ids or names; leave one out to keep cards where they are. The default
board uses:

```json
"prFlow": {
  "requested": "waiting-for-me",
  "opened": "in-review",
  "changesRequested": "executing",
  "changesRequestedMode": "propose",
  "merged": "done",
  "released": "done"
}
```

- **requested:** a prompt asking the agent to open a PR, like "open a PR" or
  "create pull requests", moves its card here from an earlier agent column.
  Negated asks ("don't open a PR yet") are ignored. The column must have
  `autoSpawn`. Its enter automations are skipped, as the agent is already on
  it, but its turn-end automations run when that turn ends.
- **opened:** where the session card goes once its first PR is open, and where
  each further PR's card starts.
- **changesRequested:** a new review requesting changes moves a card from
  `opened` here and sends the agent a message about the review. In `fix` mode,
  once the agent has pushed a new head and is idle, the card goes back to
  `opened`. In `fix` mode, a PR in `opened` with merge conflicts does the
  same, with a message asking the agent to merge the base branch and resolve
  them, once per head commit; in the other modes conflicts are only logged and
  notified.
- **changesRequestedMode:** `propose` (the default) has the agent list each
  review issue with the fix it would make and ask you which to apply, without
  changing, pushing or replying. Turn-end automations such as moving to
  Waiting for you run as usual, and the card stays where you leave it. `fix`
  has it address the comments, push and reply on its own. `off` leaves the
  card and the agent alone; the review is only logged and notified. The
  Settings view (`o`) cycles the mode.
  **changesRequestedMessage** replaces the built-in message in either mode; a
  board with a message and no mode keeps fixing. Setting the message in the
  Settings view keeps the mode in effect.
- **merged:** where a merged PR card goes, for example to verify it in a
  develop environment.
- A PR closed without merging moves a card in `opened` to Done, if the board
  has a Done column.
- **released:** once the merge commit reaches `releaseBranch` on origin
  (default `master`, else `main`), a card in `merged` moves here.

Moves only happen when the PR changes, so a card you move by hand stays put,
including before the session card's move to `opened`. You get a notice once all
the session's PRs are released.

## Reviewing other people's PRs

Ask an agent to review a PR by its URL, for example
`/code-review https://github.com/o/r/pull/12`, and its card tracks that PR.
Any URL after a slash command with `review` in its name counts. In a plain
prompt a URL counts when "review" or "reviewing" comes shortly before it in the
same sentence, unless it is negated ("don't review") or reads "review
comments". `gh` then confirms the PR isn't yours. If it is, drover forgets it
again.

A card still in the first column whose agent is told to review with a slash
command that names no PR, like `/code-review`, moves to `reviewFlow`'s
`started` column, else the review lane's first column, as soon as the prompt is
sent.

A session that is still in the first column takes the PR on its own card. One
already working on something gets a separate card for it.

drover itself never posts a review. Nothing stops the agent from posting if you
ask it to, for example with `--comment`.

The card shows `review PR #12 @author` once gh has confirmed it, and
`✓ you approved`, `✗ you requested changes` or `✓ you reviewed` once you have
reviewed it. `↻ new commits` replaces that when the author has pushed since.
`reviewFlow` moves the card as the PR changes, with the
same column targets as `prFlow`:

```json
"reviewFlow": {
  "requested": "review-requested",
  "started": "reviewing",
  "reviewed": "waiting-on-author",
  "approved": "review-done",
  "updated": "reviewing",
  "done": "review-done"
}
```

- **requested:** where an [imported](#importing-prs-to-review) PR awaiting
  your review lands. Without it, imports land in the lane's first column
  without an agent, else in the first column. A card in `reviewed` or
  `approved` also comes back here when your review is requested again.
- **started:** where the card goes once the agent's turn ends and gh has
  confirmed the PR isn't yours, from an agent column.
- **reviewed:** where it goes, from any column, when a review of yours shows up
  on the PR once the agent is idle. A review already there when drover first
  sees the PR is only recorded. A card you move here yourself, without a review
  of yours, is treated as reviewed at the commit it was waiting on, so a push or
  a new request still brings it back.
- **approved:** where it goes instead of `reviewed` when your review approves
  the PR. A review card in a Done column is still refreshed while its PR is
  open and you have reviewed it, so a push or a new request brings it back,
  until it is archived.
- **updated:** you get a notice when the author pushes after your review. A
  card in `reviewed` or `approved` also moves here, as it does when your
  approval is dismissed or the PR gets merge conflicts after you approved it.
  If this column has no `onTurnEnd`, it gets a row that moves the card on to
  `started` once the agent's re-review turn ends; `"onTurnEnd": []` turns that off.
- **done:** where it goes once the PR merges or closes. A PR that was already
  merged or closed when drover first sees it moves nothing.

Your own review is never sent to the agent as feedback to address, and review
cards don't follow a PR to release.

### Importing PRs to review

`I`, then `tab` to Reviews, lists open PRs by others in this repo in two
groups:

- **Requested from me:** PRs whose review is requested from you personally
  (`user-review-requested:@me`). They land in `reviewFlow.requested`.
- **Reviewed by me, still open:** PRs you have reviewed (`--reviewed-by=@me`).
  They land in `reviewFlow.reviewed`.

A PR in both is listed once, as requested. PRs already on the board are left
out. `/` fetches any open PR by URL, from any repo.

- Importing starts no agent. The prompt is `/code-review <url>`, so `enter`,
  `r`, or moving the card into an agent column, reviews the PR. Once that
  first turn ends, the card moves to `reviewFlow.started`, also from the
  requested column.
- Starting it on the board first asks for the `/code-review` level (`low` to
  `max`, `high` preselected), which goes into the prompt as
  `/code-review <level> <url>`. `esc` cancels the start. A card started any
  other way, such as by `reviewFlow` or `drover move`, runs without a level.
- The card then follows `reviewFlow` like any review card. A review of yours
  already on the PR is only recorded, so the card stays where it landed.
- **`teamReviewRequests`** (default `false`): `true` in either config also
  lists PRs requested from your teams
  (`--review-requested=@me`). With CODEOWNERS that can be many.
- **`reviewRepos`**: more repos to search, as `owner/name`, for example
  `["acme/infra"]`. A value in the project config replaces the global one.
  The agent still runs in this repo; `/code-review` reads the PR from GitHub.

### The review lane

Reviewing is a loop that waits on someone else, so the default board keeps it in
a lane of its own: a second row of columns below the main ones. Give a column
`"lane": "review"` to put it there; the first column can't be in it. The lane
shows while it holds cards. `R` hides it or shows it again and remembers the
choice per repo; the header counts the cards in a hidden lane. `h` and `l` walk
from Done into the lane, and skip it while it is hidden. `H` and `L` move a
card within its lane only; use `m` to move it between them. Drag the divider
above the lane or press `[` and `]` to resize it; `0` resets the layout. `X`
hides the main columns so only the review lane shows, and remembers it per repo
too; the header counts the hidden cards. `X` brings the main columns back; `R`
does too, and hides the review lane.

The default lane is Review requested, Reviewing, Triage findings, Waiting on
author and its own Done (id `review-done`), with a `reviewFlow` that lands
imported PRs (`requested`) in Review requested, sends `started` to Triage
findings, `reviewed` to Waiting on author (`approved` goes to the lane's Done
instead when you approve), `updated` back to Reviewing when the author pushes,
your approval is dismissed or the PR gets conflicts, and `done` to the lane's
Done. Reviewing sends the card on to Triage findings once a re-review turn
ends. A board you
define keeps its own columns; add the lane columns and `reviewFlow` to
get it, or press `W` to write out the default board.

Moving a card whose agent is already working in the project root, such as one
from Planning, into the lane doesn't wait for its worktree: the move returns at
once and the agent keeps working in the root while the worktree and
`initScript` run, so anything it edits meanwhile lands in the main checkout.
The agent then resumes in the worktree with the lane column's settings, right
away if it is idle and when its turn ends otherwise. If the setup fails, the
agent stays in the root and the next move into a worktree column builds it
again.

`ctrl+n` starts a card with an agent straight in the lane, in its first
agent column, and shows the lane if you had hidden it. `drover add --review`
does the same from the [command line](#command-line).

## Quick tasks

A quick task is an agent session with no lifecycle: no card on the board, no
column, no automations and no PR handling. It can still edit code. Use it for
"try this", "explain that" or a scratch fix you don't want a card for.

`w` shows the quick tasks panel beside the board and moves the keyboard to it
(it stays hidden on a terminal too narrow for it). In the panel `w` hides it
and `esc` returns to the board, leaving it showing; `w` on the board focuses it
again. There `n` starts a quick task and attaches to it, `↑↓` select, `enter`
attaches, `tab` types into it from the preview, `r` resumes, `S` suspends, `s`
sends a message, `E` renames and `x` deletes one, as on cards; the last three
and `x` return the keyboard to the board. The first message you type becomes its
title, and leaving a new one without typing discards it.

The assistant never sees quick tasks: `drover list` leaves them out and
`drover move`, `edit` and `rm` refuse their numbers. Their agent is told not to
open a pull request, and drover doesn't watch for one. They count against
`maxConcurrent` and `idleTimeoutMinutes` like any agent, and use
`defaultPermissionMode` and `defaultModel`.

**`quickWorkdir`** (`"worktree"`, the default, or `"root"`) says where they run.
`worktree` gives each its own worktree and branch, so its edits never touch your
checkout; closing the task removes the worktree and keeps the branch, as
deleting a card does. That worktree doesn't run `initScript`, so a quick task
starts without waiting for it; its agent installs dependencies itself if it
needs them. `root` runs them in the main checkout, which starts faster but
shares your uncommitted changes.

## Importing agents and sessions

`I` lists Claude Code and Codex conversations started in this repo or any directory
below it, such as worktrees. Sessions are grouped by directory, directories
with running agents first. Within a directory, running agents come first and
are preselected, then past sessions, newest first. Only past Claude Code
sessions that `claude agents` still lists are shown; terminal sessions it never
tracked and agents you dismissed there are hidden. Codex sessions are shown
until you archive them, without the ones subagents or `codex exec` started. The
list loads the 40 newest past sessions of each; `m` loads 40 more while older
ones remain.

`space` on a directory header selects its sessions, or clears them if all are
selected. `a` does the same for every loaded session.

- **Running agents** land in the first agent column. The card mirrors the
  agent's working or idle status, and the preview shows its latest reply.
  While it runs in its own terminal, the board won't start a second copy of
  it, and moves to Done are refused. Once you exit it there, press
  `r` and the board resumes the conversation with `claude --resume` or
  `codex resume` in the agent's original directory.
- **Running Codex sessions** are a best guess, since Codex keeps no list of
  them. A terminal started with `codex resume <id>` is known; any other is
  matched to the newest session written in its directory since it started. When
  several could match, only the newest is shown as running, and the board won't
  stop the terminal for you: quit it yourself.
- **Past sessions** land in the first column. Press `enter` or `r` on one, or
  move it into an agent column, to resume it.
- **Sessions that opened several PRs** are split into a card per PR as they
  are imported; the first PR stays on the session's own card.
- **Board conversations you resume yourself**, for example with the commands
  `Q` (suspend every agent and quit) prints, are tracked the same way. The board won't start them again
  until you exit them.
- The board never deletes a directory it didn't create. Imported sessions
  that live in the main checkout or in another tool's worktree keep their
  directory.

## Linear

Set `LINEAR_API_KEY` to a personal API key (Linear → Settings → Security &
access). Then `I`, followed by `tab`, lists your open assigned issues. `/`
fetches any issue by key or URL.

- Imported issues land in the first column, with no agent. The issue description becomes the prompt.
- The worktree uses Linear's branch name (for example
  `you/dx-123-fix-login`), so pull requests link back to the issue.
- `{{issueKey}}` and `{{issueUrl}}` work in automations.
- With `DROVER_LINEAR_SYNC=1`, starting an agent on an unstarted issue
  moves it to the team's first "started" state, such as In Progress.

## GitHub issues

Set `issueTracker` to `"github"` (in the settings view, `o`, or in a
[config file](#where-settings-live)) to import GitHub issues instead of
Linear ones. It needs the GitHub CLI signed in (`gh auth login`). Then `I`,
followed by `tab`, lists the open issues in this repository that are assigned
to you. `/` fetches any issue by number (`123` or `#123`) or URL.

- Imported issues land in the first column, with no agent. The issue body becomes the prompt.
- The card shows the issue as `GH-123`, which `{{issueKey}}` also gives in
  automations along with `{{issueUrl}}`.
- The branch is named from the title, as for any card, and nothing is synced
  back to the issue.

## Command line

Scripts, hooks and agents can change the board from a shell. Run these from
the repo or any of its worktrees:

```sh
drover list [--json]
drover add "Fix the login bug" -p "Steps to reproduce…" -c planning
drover add --linear DX-123
drover add "Review PR 123" --review
drover add "Try the refactor" --model haiku
drover edit 4 --model sonnet
drover add "Fix the crash" -l bug -l crash
drover label 4 +frontend -wip
drover move 4 "In review"
drover edit 4 --title "Fix signup" --prompt "…"
drover rm 4
drover suspend 4
drover resume 4
drover ask "which cards are waiting on review?"
```

- Put `--profile <name>` (or `-p <name>`) first (`drover -p review list`), or
  `--profile <name>` after the command (`drover list --profile review`), to reach a
  [profile's](#profiles) board.
- Cards are addressed by the number `list` shows (`4`; quote it as `'#4'` if you
  write the `#`). Columns are ids or names. A prompt of `-` is read from stdin.
- `add --model` and `edit --model` give the card a model of its own, used
  instead of every column's `modelOverride`, and the card's log records it.
  A running agent switches once it is idle. `edit --model ""` hands the card
  back to the columns' models. `list --json` shows the card's own model.
- `label` adds the labels it's given as `name` or `+name` and removes the ones
  given as `-name`, ignoring case. Without any, it prints the card's labels.
  `add -l` (or `--label`) can be repeated. `list` shows the labels last, and
  `list --json` gives them as `labels`.
- Without `--force`, `rm` fails when the card's worktree has uncommitted
  changes. `--force` discards them. The branch is kept.
- `add` puts the card in the first column and starts no agent. `add -c` creates
  the card in that column instead, and an agent column starts the agent. If
  that fails no card is left and the command says why. `add --linear -c` still
  imports into the first column and moves the card, which stays there if the
  move fails. `add --review` is `-c`
  with the review lane's entry column; it can't be combined with `-c`.
- `add --linear` imports the issue, so the board needs `LINEAR_API_KEY`. The
  title and prompt come from the issue, and one already on the board is refused.
- The open board applies requests one at a time and the command prints the
  result. If the board doesn't answer within two minutes, the command fails but
  the change may still be applied, so run `list` before retrying.
- With no board open, the change is queued and applied the next time one opens.
  Errors then show up on the board, not in your shell. `list` reads the saved
  state, so it shows applied changes only.
- `suspend` stops a card's agent and keeps its conversation, like `S`; it fails
  when no agent is running. `resume` starts or resumes the agent of the card's
  column in place, like `enter`, without moving the card. When every agent
  slot is taken it says the agent is queued.
- `list`, `add`, `move`, `edit`, `label`, `rm`, `suspend`, `resume` and `ask` are
  commands, so a directory with one of those names needs `./`.
- `list` shows each card's agent state after its column, and its Claude session
  id before its issue and PR. The session id is blank until the agent has
  recorded a conversation, because `claude --resume` can't open the id before
  then.
- `list --json` also gives each card's `branch`, `worktree`, `agent` state
  (`not started`, `working`, `idle`, `needs you`, `waiting for you`,
  `starting`, `queued`, `suspended`, `exited`) and Claude `session` id, left
  out when empty. Cards that share one agent report the same four.
- `list --json` gives a card's pull request as `pr`: its `url`, `number`,
  `state` (`open`, `merged`, `closed`, or `unknown` until gh has answered),
  `reviewDecision` (`approved` or `changes requested`), `inMergeQueue`,
  `released`, `reviewing`
  for a PR you were asked to review, and `error` when a lookup failed. It is the state the board last saved: it polls open
  pull requests about once a minute while it runs, and never polls a merged or
  closed one again, or a card in Done.

### Asking the board

`:` opens a side panel next to the board that runs the real Claude Code or
Codex interface as the board's assistant, as `assistant.agent` or else
`defaultAgent` picks. It knows the repo, the board's columns, and
every card's column, branch, worktree, agent state and pull request state, and
can move, add, edit and delete cards when you tell it to, and answer questions
about the code and its history. When a card in the column your PRs wait in (In
review by default) has a merged or closed pull request of its own, it offers to move the
card on, to the merged column of your `prFlow` or to Done, and waits for you to
agree. It runs the commands above, so changes go through the open board like
any other.
It also knows drover's own docs, so you can ask it how to do something ("how do
I hide a card?") and it names the feature and its key.
It takes no agent slot and isn't a card, so `idleTimeoutMinutes` and slot
evictions never suspend it.

- The panel needs a terminal at least 100 columns wide and 8 rows tall. `:`
  focuses it, so every key, `esc` and `ctrl+c` included, goes to the assistant except
  `ctrl+q`, which returns to the board and hides the panel, and `ctrl+k`, which
  opens the command palette over it. You can also click the
  panel to focus it, and use the mouse wheel to scroll it.
- From the board, `Z` (or a click on the panel's top border) makes the panel
  fill the whole screen. Click the border again or press `ctrl+q` to put it
  back beside the board; `ctrl+q` once more hides it. Fullscreen needs only
  40 columns and the same 8 rows.
- It is the `claude --model sonnet` (or `codex`) TUI in a session on the private tmux server
  (`tmux -L drover ls`), started in the repo. It stops when the board that
  opened it quits or its terminal closes, and the conversation resumes the next
  time you open the panel.
- One conversation per project. `N` (or the palette's "Start a new assistant
  conversation") opens the panel on a new conversation. Claude keeps the
  conversation itself; drover keeps only its id, in `assistant-session` in the
  project's state directory, so a conversation switched inside Claude with
  `/clear` or `/resume` isn't tracked. Codex picks its own ids: the panel's
  SessionStart hook reports them, so a new conversation started inside Codex
  is tracked. Claude and Codex each keep their own conversation, and `N` or
  `--new` forgets both.

What follows is the assistant on Claude Code; on Codex, see
[below](#the-assistant-on-codex).

What the assistant may do is the same in the panel and in `drover ask`:

- Besides read-only git (below) and `gh`, it may only run `drover list`,
  `move`, `add`, `edit` and `rm`, and never `--force`. Anything else is denied
  in `drover ask`, and the panel asks you first. It is told to ask you before
  deleting a card, which removes its worktree. In a one-off `drover ask` you
  answer that in the next question.
- Apart from `gh` (below), the repo is read-only to it, enforced in the tool
  permissions: Read, Grep and Glob, which Claude limits to the repo, and the
  git subcommands `status`, `log`, `show`, `diff`, `blame`, `ls-files`,
  `ls-tree`, `shortlog`, `rev-parse`, `describe` and `cat-file`. Everything
  else is refused in `drover ask`, and the panel asks you first: other shell
  commands, git subcommands that change the repo, a branch or a worktree, and
  reads outside the repo. The edit and write tools are denied in both.
- `gh` is allowed without prompting: it reads live pull request state, checks,
  reviews, runs and issues, and could also merge, comment or close. It is told
  to change GitHub only when you ask, but nothing enforces it. Its sandbox
  allows `api.github.com`, `github.com` and `*.githubusercontent.com`; a
  `deniedHosts` entry in managed settings still wins over that. The `gh`
  commands that change the local checkout or run programs (`pr checkout`,
  `repo clone` and `sync`, `run download`, `alias`, `extension`, `config`,
  `pr merge --delete-branch`) are denied.
- Asked for a change, it offers a card with a title and prompt and runs
  `drover add` once you agree. That is an instruction to it, not a restriction.
- It ignores your user, project and local Claude settings, so none of your allow
  rules or `env` apply, but CLAUDE.md files still load. Only the plugins and
  tools in `assistantPlugins` and `assistantTools` are added. Managed settings still
  apply. If they auto-allow sandboxed Bash commands, the permission rules no
  longer limit what it runs; the sandbox does, and drover denies it writes to
  the repo there.
- These limits are on the assistant's tools. In the panel you are typing into a
  real Claude Code session, so what you run yourself (`!` commands, slash
  commands) isn't limited by them.

`drover ask <question>` asks the same assistant from your shell, as a headless
`claude -p` (or `codex exec`) session on the same conversation:

```sh
drover ask "what needs me right now?"
drover ask "move #4 and #7 to In review"
drover ask "where does the card state get saved?"
drover ask --new "start over: what's in Planning?"
```

- It refuses while the board's assistant session is running, which is from the
  first time you open the panel until the board that opened it quits or Claude
  exits (hiding the panel doesn't stop it), since two Claudes must not share a
  conversation. The error names the `tmux -L drover kill-session` command that
  ends the session, for when a board died without quitting. `--new` forgets the
  conversation, but is refused too while the session runs (press `N` on the
  board instead).
- A question of `-` is read from stdin. A question that gets no answer within
  ten minutes fails, and the board may have been partly changed. A saved
  conversation whose transcript is gone starts over by itself. If `claude`
  still can't resume one that has a transcript, every question fails until you
  use `--new`.

#### The assistant on Codex

With `assistant.agent` (or `defaultAgent`) set to `codex`, the panel runs
`codex` and `drover ask` runs `codex exec`, with the same instructions, docs and
conversation rules. Codex has no per-command allow list, so its limits are its
sandbox instead:

- A permission profile lets it read everything but write only the board's
  state directory (where `drover move`, `add` and the rest leave their
  requests) and the temp directories. The repo is read-only whatever command
  it runs; git commands that write fail.
- Its network reaches only `api.github.com`, `github.com` and
  `*.githubusercontent.com`, through Codex's network proxy (an experimental
  Codex feature), so `gh` works. As on Claude, it is told to change GitHub only
  when you ask.
- In the panel, Codex asks you before it runs a command outside the sandbox;
  `drover ask` never asks, so such a command fails. drover sets
  `approvals_reviewer` to you, so an auto-reviewer in your `config.toml`
  doesn't approve for it.
- Web search, apps, plugins, browser and computer use, image generation,
  memories and goals are off. Of the MCP servers in your `config.toml`, it
  gets only the tools `assistantTools` names, as `mcp__<server>__<tool>`
  (`mcp__<server>__*` for all of a server's tools); the other servers there and
  in the repo's `.codex/config.toml` are off. Servers from other config layers,
  such as a profile or managed config, aren't turned off.
  Codex takes exact tool names, so a pattern like `mcp__slack__read_*` is
  refused there. `assistantPlugins` are Claude Code plugins, which Codex
  ignores.
- The first time, the panel asks you to trust drover's SessionStart hook and
  the repo directory, as a card does. Until you trust the hook, drover can't
  learn the panel's conversation, and the next panel starts a new one.
- `drover ask` reads the conversation id from `codex exec --json`, so it needs
  no hook.

## Where settings live

Settings are personal, so drover keeps them outside the repo, in two JSON files
that share one schema:

| Config | Path | Applies to |
| --- | --- | --- |
| Global | `$XDG_CONFIG_HOME/drover/config.json` (default `~/.config/drover/config.json`) | every repo |
| Project | `config.json` in the repo's state directory, `$XDG_STATE_HOME/drover/<repo>-<hash>/` (default `~/.local/state`) | one repo |

The project config wins over the global one, which wins over the built-in
default. A key a file leaves out keeps the value from below; `columns`,
`prFlow` and `reviewFlow` are taken whole from the highest config that sets
them. The project directory is keyed by the repo's absolute path, so moving
the repo leaves its project config behind, as it does its tasks.

### Profiles

To run a second board on the same repo, start it with a profile:
`drover --profile review` (or `drover -p review`, or set
`DROVER_PROFILE=review`). The flag goes before the project directory. A profile has its
own cards, settings and layout in `<repo>-<hash>+<profile>/` next to the main
board's state directory. The first time it opens, it copies the main board's
`config.json` and `ui.json`; after that the two boards are configured
separately. Its worktrees are named `drover-<profile>-<N>`, so they never
clash with the main board's `drover-<N>`. Agents, card shells and the
assistant inherit the profile, and the commands their instructions give carry
`--profile <name>`, so `drover move` and `drover list` run inside them reach the
board they belong to; elsewhere, add `--profile <name>` before or after the
command. Each board counts `maxConcurrent` on its own, and the same PR or
issue can be imported on both.

Older versions read `drover.json` and `drover.local.json` from the repo root.
The first time a repo with either opens and has no project config, drover
copies them into it: `drover.json` as is, then `drover.local.json` on top.
The repo files are never read again or deleted; remove them yourself.

## Notes

- Tasks live in `$XDG_STATE_HOME/drover/<repo>-<hash>/state.json`
  (default `~/.local/state`), outside the repo so they can't be committed.
  Every worktree of a repo opens the same board.
- Agents run in a private tmux server (`tmux -L drover ls`) and keep
  running after you quit; the session the panel opened does not, once that
  board quits or its terminal closes. Automations only run while the board is
  open. Events that arrive while it's closed are processed when you reopen it.
- `DROVER_PPROF=/tmp/drover.pprof drover` writes a CPU profile until you quit;
  read it with `go tool pprof -top $(which drover) /tmp/drover.pprof`.
  `DROVER_MEMPROFILE=/tmp/drover.mprof` writes the allocations made until you
  quit; read it with `go tool pprof -sample_index=alloc_space -top …`.
- Only Claude Code is supported. Issues import from Linear or GitHub, as `issueTracker` says.

## Releases

Every pull request merged to `main` publishes a release with binaries. Label
each PR with exactly one of `patch`, `minor`, `major` or `no-release` (a CI
check requires it); `no-release` skips the release.

Add a file under [changelog.d/](changelog.d/README.md) in each PR that isn't
labelled `no-release`, so PRs never conflict on [CHANGELOG.md](CHANGELOG.md).
