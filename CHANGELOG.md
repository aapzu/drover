# Changelog

Release notes are generated from the files in `changelog.d/`; see its README.

## [0.56.0](https://github.com/aapzu/drover/compare/v0.55.0...v0.56.0) - 2026-12-29

- The settings view (`o`) now edits every setting, including `changesRequestedMessage`, the PR and review flow columns, and lists such as `reviewRepos`.

## [0.55.0](https://github.com/aapzu/drover/compare/v0.54.1...v0.55.0) - 2026-12-28

- Settings has a Labels section (`o`, then `l`) to add, rename, recolor and remove labels, with a color picker

## [0.54.1](https://github.com/aapzu/drover/compare/v0.54.0...v0.54.1) - 2026-12-28

- Codex cards now track subagents as background tasks: the background badge shows and moves that restart the agent wait for them to finish.

## [0.54.0](https://github.com/aapzu/drover/compare/v0.53.0...v0.54.0) - 2026-12-23

- Codex cards show how full their context is, and `$` lists their model.

## [0.53.0](https://github.com/aapzu/drover/compare/v0.52.0...v0.53.0) - 2026-12-23

- Import (`I`) lists Codex sessions, running and past, next to Claude Code's.

## [0.52.0](https://github.com/aapzu/drover/compare/v0.51.1...v0.52.0) - 2026-12-23

- Codex cards recover when hook events go missing, switch permission mode without restarting, and start again in `default` mode, which newer Codex versions refused

## [0.51.1](https://github.com/aapzu/drover/compare/v0.51.0...v0.51.1) - 2026-12-23

- Codex cards regain workspace write access when moved from Planning to a column without a permission mode.

## [0.51.0](https://github.com/aapzu/drover/compare/v0.50.3...v0.51.0) - 2026-12-23

- Codex cards plan in Codex's Plan mode, and approving the plan moves the card to the column's plan exit target, as on Claude Code; prompted Codex cards no longer stay starting

## [0.50.3](https://github.com/aapzu/drover/compare/v0.50.2...v0.50.3) - 2026-12-23

- Closing drover no longer hangs when a git fetch is stuck

## [0.50.2](https://github.com/aapzu/drover/compare/v0.50.1...v0.50.2) - 2026-12-21

- Make Shift+Enter insert a newline in live Codex cards.

## [0.50.1](https://github.com/aapzu/drover/compare/v0.50.0...v0.50.1) - 2026-12-21

- `drover add` inside a card now uses the running agent by default. Pass `--agent` to choose another.

## [0.50.0](https://github.com/aapzu/drover/compare/v0.49.1...v0.50.0) - 2026-12-21

- The assistant (`:` panel and `drover ask`) runs on Codex too, with `assistant.agent` or `defaultAgent`, read-only to the repo through Codex's sandbox

## [0.49.1](https://github.com/aapzu/drover/compare/v0.49.0...v0.49.1) - 2026-12-21

- Moving a review card to Done, with m or drover move, keeps it in the review lane's Done column

## [0.49.0](https://github.com/aapzu/drover/compare/v0.48.0...v0.49.0) - 2026-12-21

- A Codex card that waits on its first-run questions now says "trust folder" or "trust hooks" within a second, and drover offers to trust the board's repo for Codex so you don't have to attach.

## [0.48.0](https://github.com/aapzu/drover/compare/v0.47.0...v0.48.0) - 2026-12-18

- `Y` merges or approves the PRs of every selected card, asking once.

## [0.47.0](https://github.com/aapzu/drover/compare/v0.46.0...v0.47.0) - 2026-12-18

- When the board is already open in another window, drover names its process and terminal and offers to close it and open here.

## [0.46.0](https://github.com/aapzu/drover/compare/v0.45.2...v0.46.0) - 2026-12-17

- Cards can run on OpenAI's Codex: pick it with `defaultAgent`, in `K`'s new card dialog, which lists each agent's models and completes labels as you type, or with `drover add --agent codex`

## [0.45.2](https://github.com/aapzu/drover/compare/v0.45.1...v0.45.2) - 2026-12-17

- drover's background GitHub checks wait up to a minute before they time out, instead of 20 seconds.

## [0.45.1](https://github.com/aapzu/drover/compare/v0.45.0...v0.45.1) - 2026-12-17

- Messages drover sends to an agent, such as the plan-approved message, no longer sometimes stay unsent in its prompt with a newline instead of being submitted.

## [0.45.0](https://github.com/aapzu/drover/compare/v0.44.5...v0.45.0) - 2026-12-17

- `y` opens the card's PR in the browser, or the PRs of every selected card. Prompts that open on their own, like the merge prompt after `Y`, ignore keys for a moment so a key meant for the board can't answer them.

## [0.44.5](https://github.com/aapzu/drover/compare/v0.44.4...v0.44.5) - 2026-12-17

- Card labels get their own row on normal and tall cards, and show as colored dots on compact cards.

## [0.44.4](https://github.com/aapzu/drover/compare/v0.44.3...v0.44.4) - 2026-12-17

- Approving or merging a PR waits up to 2 minutes for gh, so a prompt asking you to allow it can be answered in time, logs a failure on the card, and says so when Y is pressed at the prompt or the prompt is dismissed.

## [0.44.3](https://github.com/aapzu/drover/compare/v0.44.2...v0.44.3) - 2026-12-17

- Show the timers of a conversation you resume, in quick tasks and on cards.

## [0.44.2](https://github.com/aapzu/drover/compare/v0.44.1...v0.44.2) - 2026-12-16

- On a branch with a merge queue, the merge key now adds the PR to the queue. It used to report success without queueing it.

## [0.44.1](https://github.com/aapzu/drover/compare/v0.44.0...v0.44.1) - 2026-12-16

- A review card moved to Waiting on author without a review of yours now comes back to Reviewing when the author pushes

## [0.44.0](https://github.com/aapzu/drover/compare/v0.43.1...v0.44.0) - 2026-12-16

- Press `d` to show each card's estimated cost on the board.

## [0.43.1](https://github.com/aapzu/drover/compare/v0.43.0...v0.43.1) - 2026-12-16

- Selected cards no longer show a linked PR's raw URL in their title.

## [0.43.0](https://github.com/aapzu/drover/compare/v0.42.1...v0.43.0) - 2026-12-15

- Label cards: `#` adds and removes labels, `K` starts a card with a model and labels, `drover label` changes them from a shell, imports copy Linear and GitHub labels, and agents get theirs in `$DROVER_TASK_LABELS`.

## [0.42.1](https://github.com/aapzu/drover/compare/v0.42.0...v0.42.1) - 2026-12-15

- Hiding, archiving or deleting a card keeps the selection next to it instead of jumping to the top of the column

## [0.42.0](https://github.com/aapzu/drover/compare/v0.41.1...v0.42.0) - 2026-12-14

- Y on a review card approves its PR, after asking, and the footer offers it

## [0.41.1](https://github.com/aapzu/drover/compare/v0.41.0...v0.41.1) - 2026-12-14

- Messages sent to an agent that is still starting, such as "The plan is approved" after it moves into its worktree, now submit instead of leaving a newline in the prompt.

## [0.41.0](https://github.com/aapzu/drover/compare/v0.40.0...v0.41.0) - 2026-12-14

- Start a card on a model of your choice with `K`, the command palette or `drover add --model`, and change or clear it with `drover edit --model`; the card keeps that model in every column.

## [0.40.0](https://github.com/aapzu/drover/compare/v0.39.2...v0.40.0) - 2026-12-14

- `ctrl+a` selects every card in the column, and shift+scroll extends the selection like `shift+↑↓`.

## [0.39.2](https://github.com/aapzu/drover/compare/v0.39.1...v0.39.2) - 2026-12-14

- The board filter also matches a PR author written as @login, as review cards show it.

## [0.39.1](https://github.com/aapzu/drover/compare/v0.39.0...v0.39.1) - 2026-12-14

- Quick tasks no longer run the board's init script, so they start without waiting for it.

## [0.39.0](https://github.com/aapzu/drover/compare/v0.38.4...v0.39.0) - 2026-12-14

- Agents and the assistant run drover commands with their board's profile, and `--profile` also works after a command, as in `drover list --profile review`.

## [0.38.4](https://github.com/aapzu/drover/compare/v0.38.3...v0.38.4) - 2026-12-14

- The board header highlights the profile's name, so a profile's board is easy to tell from the main one.

## [0.38.3](https://github.com/aapzu/drover/compare/v0.38.2...v0.38.3) - 2026-12-14

- `drover -p <name>` opens a profile's board, and drover refuses an unknown flag or a missing project directory instead of starting agents in the wrong directory.

## [0.38.2](https://github.com/aapzu/drover/compare/v0.38.1...v0.38.2) - 2026-12-10

- Waiting for me is now Waiting for you. Cards move there only when the agent waits for your answer, and show needs you only while a prompt is open.

## [0.38.1](https://github.com/aapzu/drover/compare/v0.38.0...v0.38.1) - 2026-12-10

- Stop showing finished agents as waiting for you, and heal missed hook events ([#235](https://github.com/aapzu/drover/pull/235))

## [0.38.0](https://github.com/aapzu/drover/compare/v0.37.1...v0.38.0) - 2026-12-10

- After a restart or crash, the board offers to resume the agents that were running, and tells the ones cut off mid-turn to continue.

## [0.37.1](https://github.com/aapzu/drover/compare/v0.37.0...v0.37.1) - 2026-12-10

- Clicking a card in a scrolled column no longer scrolls the column, so double clicks land on the card you clicked

## [0.37.0](https://github.com/aapzu/drover/compare/v0.36.1...v0.37.0) - 2026-12-10

- Press r, enter or a on a card in Done (or run drover resume) to resume its agent there; entering Done still suspends it.

## [0.36.1](https://github.com/aapzu/drover/compare/v0.36.0...v0.36.1) - 2026-12-09

- Ctrl+clicking a card now adds it to the card you had selected instead of starting a new selection

## [0.36.0](https://github.com/aapzu/drover/compare/v0.35.0...v0.36.0) - 2026-12-09

- See what each release changed with the "Changelog" command in the `ctrl+k` palette.

## [0.35.0](https://github.com/aapzu/drover/compare/v0.34.0...v0.35.0) - 2026-12-08

- Cards show "waiting for you" when the agent's last reply asks you for an answer or approval, in any column.

## [0.34.0](https://github.com/aapzu/drover/compare/v0.33.0...v0.34.0) - 2026-12-08

- PR cards show `⚠ conflicts` when their PR conflicts with its base, and in the `fix` review mode the agent is sent to resolve them.

## [0.33.0](https://github.com/aapzu/drover/compare/v0.32.0...v0.33.0) - 2026-12-08

- New `drover suspend` and `drover resume` commands stop and resume a card's agent, and `drover list` shows each card's agent state

## [0.32.0](https://github.com/aapzu/drover/compare/v0.31.13...v0.32.0) - 2026-12-08

- Run a second board for the same repo with `drover --profile <name>`, seeded with the main board's settings

## [0.31.13](https://github.com/aapzu/drover/compare/v0.31.12...v0.31.13) - 2026-12-07

- Boards with many archived cards stay fast: archived cards move to archive.json at startup, so saving and refreshing the board only touch active cards. A second drover on the same project now refuses to start instead of overwriting the first one's state.

## [0.31.12](https://github.com/aapzu/drover/compare/v0.31.11...v0.31.12) - 2026-12-07

- An idle board no longer copies every card several times a second, so it allocates and garbage-collects far less

## [0.31.11](https://github.com/aapzu/drover/compare/v0.31.10...v0.31.11) - 2026-12-07

- Sending a message with s resumes a suspended agent first, also when it is one of several selected cards

## [0.31.10](https://github.com/aapzu/drover/compare/v0.31.9...v0.31.10) - 2026-12-07

- An idle board uses less CPU: drover saves its state only when something changed, instead of re-encoding it every 400 ms.

## [0.31.9](https://github.com/aapzu/drover/compare/v0.31.8...v0.31.9) - 2026-12-07

- Scrolling fast in live mode no longer types pieces of mouse reports into the agent.

## [0.31.8](https://github.com/aapzu/drover/compare/v0.31.7...v0.31.8) - 2026-12-07

- The board no longer stalls when it has many cards with open PRs

## [0.31.7](https://github.com/aapzu/drover/compare/v0.31.6...v0.31.7) - 2026-12-05

- Stop split mouse reports from being typed into agents ([#218](https://github.com/aapzu/drover/pull/218))

## [0.31.6](https://github.com/aapzu/drover/compare/v0.31.5...v0.31.6) - 2026-12-05

- Drover uses much less CPU when idle, scrolling the live view or dragging a card, and `DROVER_PPROF=<file>` writes a CPU profile

## [0.31.5](https://github.com/aapzu/drover/compare/v0.31.4...v0.31.5) - 2026-12-04

- Stop mouse-scroll reports leaking into agent input ([#216](https://github.com/aapzu/drover/pull/216))

## [0.31.4](https://github.com/aapzu/drover/compare/v0.31.3...v0.31.4) - 2026-12-04

- Find already-existing polls from the agent's transcript ([#215](https://github.com/aapzu/drover/pull/215))

## [0.31.3](https://github.com/aapzu/drover/compare/v0.31.2...v0.31.3) - 2026-12-04

- Typing in the live view echoes sooner, the preview follows the selected card straight away, and an idle board stops rewriting its state file, which helps most when running in a container

## [0.31.2](https://github.com/aapzu/drover/compare/v0.31.1...v0.31.2) - 2026-12-04

- Make the update check find the newest release ([#213](https://github.com/aapzu/drover/pull/213))

## [0.31.1](https://github.com/aapzu/drover/compare/v0.31.0...v0.31.1) - 2026-12-04

- The live view shows the agent's cursor

## [0.31.0](https://github.com/aapzu/drover/compare/v0.30.0...v0.31.0) - 2026-12-04

- Shift+click now selects the block of cards between the selected card and the clicked one, across columns

## [0.30.0](https://github.com/aapzu/drover/compare/v0.29.0...v0.30.0) - 2026-12-03

- Merge a card's PR with `Y`, or turn auto merge on or off; the footer shows which, and cards show `⇢ auto-merge` while it is on

## [0.29.0](https://github.com/aapzu/drover/compare/v0.28.0...v0.29.0) - 2026-12-03

- Cards whose PRs are stacked on each other are joined by a rail: solid green while every PR up to that card is approved or queued, dotted otherwise, with a hint to where the stack continues in another column

## [0.28.0](https://github.com/aapzu/drover/compare/v0.27.0...v0.28.0) - 2026-12-03

- `drover list` shows each card's Claude session id, and `--json` gives it as `session`

## [0.27.0](https://github.com/aapzu/drover/compare/v0.26.0...v0.27.0) - 2026-12-03

- Send a message to, start, suspend, update, delete, archive, hide or pin all the selected cards at once

## [0.26.0](https://github.com/aapzu/drover/compare/v0.25.0...v0.26.0) - 2026-12-03

- Remove the `disableMouse` setting; agents and the assistant always get the mouse

## [0.25.0](https://github.com/aapzu/drover/compare/v0.24.1...v0.25.0) - 2026-12-02

- A card's PR opened outside drover is found right after its agent's turn ends, and a failed PR lookup now shows a notice

## [0.24.1](https://github.com/aapzu/drover/compare/v0.24.0...v0.24.1) - 2026-12-02

- Link the PR numbers in card titles to their pull requests ([#204](https://github.com/aapzu/drover/pull/204))

## [0.24.0](https://github.com/aapzu/drover/compare/v0.23.0...v0.24.0) - 2026-12-02

- Select several cards (ctrl/shift+click, or space and shift+up/down) and drag or move them together
- PR numbers in a card title, like `PR 123` or `PR #123`, are links to the pull request

## [0.23.0](https://github.com/aapzu/drover/compare/v0.22.7...v0.23.0) - 2026-12-02

- `[` and `]` make the review lane shorter or taller from the keyboard

## [0.22.7](https://github.com/aapzu/drover/compare/v0.22.6...v0.22.7) - 2026-12-02

- The issue import says when your assigned issues are already on the board instead of "No open issues assigned to you"

## [0.22.6](https://github.com/aapzu/drover/compare/v0.22.5...v0.22.6) - 2026-12-02

- Keyboard navigation skips empty columns, and clicking an empty column no longer moves the focus

## [0.22.5](https://github.com/aapzu/drover/compare/v0.22.4...v0.22.5) - 2026-12-02

- Moving a card no longer kills its agent's background tasks: the restart or suspend waits until they finish

## [0.22.4](https://github.com/aapzu/drover/compare/v0.22.3...v0.22.4) - 2026-12-01

- Find a card's PR on its renamed branch and move it to In review ([#195](https://github.com/aapzu/drover/pull/195))

## [0.22.3](https://github.com/aapzu/drover/compare/v0.22.2...v0.22.3) - 2026-12-01

- Show in the card's activity log and the alert why an agent exited when it was killed or failed, with its last output
- Cards whose agent renamed the branch now find their PR and move to the opened column

## [0.22.2](https://github.com/aapzu/drover/compare/v0.22.1...v0.22.2) - 2026-12-01

- Send esc to the agent in live mode and the assistant panel again; ctrl+q is the only way back to the board

## [0.22.1](https://github.com/aapzu/drover/compare/v0.22.0...v0.22.1) - 2026-12-01

- Worktrees branch from the project's checked-out branch when it has no `main` or `master`, instead of failing and interrupting the agent after you approve a plan

- The update check now always finds the newest release, even when several shipped since your version

- Agents that were already polling are found from their conversation, even if they set up their runs before drover noticed them

- Fixed stray `<65;…M` text appearing in an agent's input while scrolling

- Scrolling fast no longer types pieces of mouse sequences such as `<65;80;47M` into the assistant or a live agent

## [0.22.0](https://github.com/aapzu/drover/compare/v0.21.1...v0.22.0) - 2026-11-27

- Cards pick up a PR that is already open on their branch, so you can search for it by number

## [0.21.1](https://github.com/aapzu/drover/compare/v0.21.0...v0.21.1) - 2026-11-27

- `drover add -c` creates the card directly in that column instead of moving it out of the first one

## [0.21.0](https://github.com/aapzu/drover/compare/v0.20.2...v0.21.0) - 2026-11-27

- Separate Check for updates and Install update commands ([#193](https://github.com/aapzu/drover/pull/193))

## [0.20.2](https://github.com/aapzu/drover/compare/v0.20.1...v0.20.2) - 2026-11-27

- Installing an update with `U` now offers to restart the board on the new version
- Add a Check for updates command (`V`), and make Install update (`U`) look up the newest release instead of trusting the daily startup check

## [0.20.1](https://github.com/aapzu/drover/compare/v0.20.0...v0.20.1) - 2026-11-26

- Turn off Claude Code's agent view in drover agents, so ← on an empty prompt no longer leaves the card's session

## [0.20.0](https://github.com/aapzu/drover/compare/v0.19.2...v0.20.0) - 2026-11-26

- Add quick tasks: agent sessions with no card, column or PR, opened with `w`; the Quick tasks run in setting picks a worktree or the main checkout

## [0.19.2](https://github.com/aapzu/drover/compare/v0.19.1...v0.19.2) - 2026-11-25

- Fix the import view overflowing the screen when there are many sessions, issues or PRs; it now scrolls with the cursor

## [0.19.1](https://github.com/aapzu/drover/compare/v0.19.0...v0.19.1) - 2026-11-25

- ctrl+k card search also finds cards in a lane the board is not showing, and opens that lane when you pick one
- Review cards sent back to Reviewing move on to Triage findings after the re-review, also on boards saved before that existed
- Import GitHub issues from the import view; the new Issue tracker setting switches it between Linear and GitHub
- The board checks for a newer release when it opens and offers to install it with `U`; `drover update` does the same from the shell
- Settings now live in `~/.config/drover/config.json` and a per-repo config in the state directory instead of `drover.json` and `drover.local.json`; old repo files are imported once
- A new card whose first prompt is a review command with no PR, like `/code-review`, moves to the review lane

## [0.15.3](https://github.com/aapzu/drover/compare/v0.15.2...v0.15.3) - 2026-11-24

- Search more card fields in the board filter ([#175](https://github.com/aapzu/drover/pull/175))

## [0.15.2](https://github.com/aapzu/drover/compare/v0.15.1...v0.15.2) - 2026-11-24

- Send esc and ctrl+k to the board from live mode ([#176](https://github.com/aapzu/drover/pull/176))

## [0.15.1](https://github.com/aapzu/drover/compare/v0.15.0...v0.15.1) - 2026-11-24

- Audit tests: drop restating and duplicate tests, cover untested behaviour ([#174](https://github.com/aapzu/drover/pull/174))

## [0.15.0](https://github.com/aapzu/drover/compare/v0.14.2...v0.15.0) - 2026-11-24

- Search cards from the ctrl+k palette ([#173](https://github.com/aapzu/drover/pull/173))

## [0.14.2](https://github.com/aapzu/drover/compare/v0.14.1...v0.14.2) - 2026-11-24

- Show the hidden review lane while a filter only matches there ([#172](https://github.com/aapzu/drover/pull/172))

## [0.14.1](https://github.com/aapzu/drover/compare/v0.14.0...v0.14.1) - 2026-11-23

- Treat a Stop-hook loop as the agent waiting for you ([#171](https://github.com/aapzu/drover/pull/171))

## [0.14.0](https://github.com/aapzu/drover/compare/v0.13.1...v0.14.0) - 2026-11-23

- Pin cards to the top of a column, list newest first ([#170](https://github.com/aapzu/drover/pull/170))

## [0.13.1](https://github.com/aapzu/drover/compare/v0.13.0...v0.13.1) - 2026-11-23

- Stop the agent when its turn ends if its card is moved mid-turn ([#169](https://github.com/aapzu/drover/pull/169))

## [0.13.0](https://github.com/aapzu/drover/compare/v0.12.6...v0.13.0) - 2026-11-19

- Send approved review cards back to Reviewing on dismissal or conflicts ([#168](https://github.com/aapzu/drover/pull/168))

## [0.12.6](https://github.com/aapzu/drover/compare/v0.12.5...v0.12.6) - 2026-11-19

- Build the worktree in the background when a running agent enters the review lane ([#165](https://github.com/aapzu/drover/pull/165))

## [0.12.5](https://github.com/aapzu/drover/compare/v0.12.4...v0.12.5) - 2026-11-19

- Remove the doubled caret in the filter and send bars ([#167](https://github.com/aapzu/drover/pull/167))

## [0.12.4](https://github.com/aapzu/drover/compare/v0.12.3...v0.12.4) - 2026-11-19

- Wait for the agent's screen to settle before sending a message ([#166](https://github.com/aapzu/drover/pull/166))

## [0.12.3](https://github.com/aapzu/drover/compare/v0.12.2...v0.12.3) - 2026-11-19

- Make shift+enter insert a newline in the live view ([#164](https://github.com/aapzu/drover/pull/164))

## [0.12.2](https://github.com/aapzu/drover/compare/v0.12.1...v0.12.2) - 2026-11-17

- Add a changelog that the release workflow keeps up to date ([#163](https://github.com/aapzu/drover/pull/163))

## [0.12.1](https://github.com/aapzu/drover/compare/v0.12.0...v0.12.1) - 2026-11-17

- Start new review cards in the review lane's first agent column ([#162](https://github.com/aapzu/drover/pull/162))

## [0.12.0](https://github.com/aapzu/drover/compare/v0.11.6...v0.12.0) - 2026-11-16

- Import open PRs you review into the review lane ([#159](https://github.com/aapzu/drover/pull/159))

## [0.11.6](https://github.com/aapzu/drover/compare/v0.11.5...v0.11.6) - 2026-11-16

- Hide prices from the board; show cost in a usage view ([#160](https://github.com/aapzu/drover/pull/160))

## [0.11.5](https://github.com/aapzu/drover/compare/v0.11.4...v0.11.5) - 2026-11-16

- Test reviewFlow.approved with its own column ([#161](https://github.com/aapzu/drover/pull/161))

## [0.11.4](https://github.com/aapzu/drover/compare/v0.11.3...v0.11.4) - 2026-11-16

- Add a rename command that suggests a title ([#158](https://github.com/aapzu/drover/pull/158))

## [0.11.3](https://github.com/aapzu/drover/compare/v0.11.2...v0.11.3) - 2026-11-16

- Show the review lane while ctrl+n starts a review ([#157](https://github.com/aapzu/drover/pull/157))

## [0.11.2](https://github.com/aapzu/drover/compare/v0.11.1...v0.11.2) - 2026-11-16

- Move PRs you approve to Done ([#154](https://github.com/aapzu/drover/pull/154))

## [0.11.1](https://github.com/aapzu/drover/compare/v0.11.0...v0.11.1) - 2026-11-16

- Add X key to hide the main lane ([#156](https://github.com/aapzu/drover/pull/156))

## [0.11.0](https://github.com/aapzu/drover/compare/v0.10.2...v0.11.0) - 2026-11-16

- Track and show the runs agents schedule for themselves ([#155](https://github.com/aapzu/drover/pull/155))

## [0.10.2](https://github.com/aapzu/drover/compare/v0.10.1...v0.10.2) - 2026-11-16

- Make the assistant pane fullscreenable ([#148](https://github.com/aapzu/drover/pull/148))

## [0.10.1](https://github.com/aapzu/drover/compare/v0.10.0...v0.10.1) - 2026-11-16

- Add cards straight to the review lane ([#151](https://github.com/aapzu/drover/pull/151))

## [0.10.0](https://github.com/aapzu/drover/compare/v0.9.5...v0.10.0) - 2026-11-16

- Let the board assistant use MCP plugin tools ([#152](https://github.com/aapzu/drover/pull/152))

## [0.9.5](https://github.com/aapzu/drover/compare/v0.9.4...v0.9.5) - 2026-11-16

- Have the In review column fix PR merge conflicts ([#153](https://github.com/aapzu/drover/pull/153))
- Select text in the assistant panel, with double and triple click ([#149](https://github.com/aapzu/drover/pull/149))

## [0.9.4](https://github.com/aapzu/drover/compare/v0.9.3...v0.9.4) - 2026-11-16

- Add a Done column to the review lane ([#150](https://github.com/aapzu/drover/pull/150))

## [0.9.3](https://github.com/aapzu/drover/compare/v0.9.2...v0.9.3) - 2026-11-16

- Let the assistant's gh reach GitHub and the panel ask about unlisted commands ([#147](https://github.com/aapzu/drover/pull/147))

## [0.9.2](https://github.com/aapzu/drover/compare/v0.9.1...v0.9.2) - 2026-11-13

- Let the rightmost column narrow when every column is resized ([#146](https://github.com/aapzu/drover/pull/146))

## [0.9.1](https://github.com/aapzu/drover/compare/v0.9.0...v0.9.1) - 2026-11-13

- Turn tmux's mouse mode off when disableMouse is set ([#145](https://github.com/aapzu/drover/pull/145))

## [0.9.0](https://github.com/aapzu/drover/compare/v0.8.3...v0.9.0) - 2026-11-13

- Let the board assistant run gh ([#143](https://github.com/aapzu/drover/pull/143))

## [0.8.3](https://github.com/aapzu/drover/compare/v0.8.2...v0.8.3) - 2026-11-13

- Move ClaudeEnv so dropTodo keeps its doc comment ([#144](https://github.com/aapzu/drover/pull/144))
- Search the settings with / ([#138](https://github.com/aapzu/drover/pull/138))

## [0.8.2](https://github.com/aapzu/drover/compare/v0.8.1...v0.8.2) - 2026-11-13

- Ignore background agent notifications when detecting PR requests ([#142](https://github.com/aapzu/drover/pull/142))

## [0.8.1](https://github.com/aapzu/drover/compare/v0.8.0...v0.8.1) - 2026-11-13

- Page live agents with the mouse wheel when nothing else can scroll ([#140](https://github.com/aapzu/drover/pull/140))
- Make the review lane resizable ([#139](https://github.com/aapzu/drover/pull/139))

## [0.8.0](https://github.com/aapzu/drover/compare/v0.7.1...v0.8.0) - 2026-11-13

- Edit a column's opening prompt in the columns view ([#141](https://github.com/aapzu/drover/pull/141))

## [0.7.1](https://github.com/aapzu/drover/compare/v0.7.0...v0.7.1) - 2026-11-13

- Show the cursor in the assistant panel ([#137](https://github.com/aapzu/drover/pull/137))

## [0.7.0](https://github.com/aapzu/drover/compare/v0.6.0...v0.7.0) - 2026-11-12

- Let the assistant answer how-to questions from drover's own docs ([#136](https://github.com/aapzu/drover/pull/136))

## [0.6.0](https://github.com/aapzu/drover/compare/v0.5.0...v0.6.0) - 2026-11-12

- Add disableMouse option for claude sessions ([#135](https://github.com/aapzu/drover/pull/135))

## [0.5.0](https://github.com/aapzu/drover/compare/v0.4.0...v0.5.0) - 2026-11-12

- Add a hideable review lane for PRs you review ([#134](https://github.com/aapzu/drover/pull/134))

## [0.4.0](https://github.com/aapzu/drover/compare/v0.3.1...v0.4.0) - 2026-11-12

- Forward focused assistant panel clicks to claude ([#132](https://github.com/aapzu/drover/pull/132))

## [0.3.1](https://github.com/aapzu/drover/compare/v0.3.0...v0.3.1) - 2026-11-11

- Move a card to Done when its PR is closed without merging ([#133](https://github.com/aapzu/drover/pull/133))

## [0.3.0](https://github.com/aapzu/drover/compare/v0.2.1...v0.3.0) - 2026-11-11

- Forward live-view clicks to agents that track the mouse ([#131](https://github.com/aapzu/drover/pull/131))

## [0.2.1](https://github.com/aapzu/drover/compare/v0.2.0...v0.2.1) - 2026-11-11

- Fold cards only in the current column ([#130](https://github.com/aapzu/drover/pull/130))

## [0.2.0](https://github.com/aapzu/drover/compare/v0.1.0...v0.2.0) - 2026-11-06

- Show one card per session with f ([#129](https://github.com/aapzu/drover/pull/129))

## [0.1.0](https://github.com/aapzu/drover/commits/v0.1.0) - 2026-11-06

The first tagged release, summarised by theme. The [release notes](https://github.com/aapzu/drover/releases/tag/v0.1.0) list all of its pull requests.

- Board: cards for Claude sessions that move through Planning, Executing, In review and Done, with a command palette (ctrl+k), `/` filtering, hidden and archived cards, and a settings view for `drover.json` and `drover.local.json` ([#52](https://github.com/aapzu/drover/pull/52), [#39](https://github.com/aapzu/drover/pull/39), [#95](https://github.com/aapzu/drover/pull/95), [#26](https://github.com/aapzu/drover/pull/26), [#98](https://github.com/aapzu/drover/pull/98))
- Pull requests: cards follow their PR through review, merge and release, show queued and merged state, and move to Done when the PR merges ([#2](https://github.com/aapzu/drover/pull/2), [#108](https://github.com/aapzu/drover/pull/108), [#118](https://github.com/aapzu/drover/pull/118))
- Review flow: the board reviews a PR, proposes fixes before applying them, and opens the PR once the review comes back clean ([#71](https://github.com/aapzu/drover/pull/71), [#105](https://github.com/aapzu/drover/pull/105))
- Agents: suspend all agents and hand them off to native Claude, open or take over agents running outside the board, cap and suspend idle agents, and notify about them ([#1](https://github.com/aapzu/drover/pull/1), [#12](https://github.com/aapzu/drover/pull/12), [#36](https://github.com/aapzu/drover/pull/36))
- Sessions: import Claude sessions, start a new one with `n`, title cards with a Haiku summary, and start Sessions cards in plan mode ([#28](https://github.com/aapzu/drover/pull/28), [#4](https://github.com/aapzu/drover/pull/4), [#40](https://github.com/aapzu/drover/pull/40), [#77](https://github.com/aapzu/drover/pull/77))
- Worktrees: one per card under `.claude/worktrees`, set up on creation, with a shell and base-branch update per card ([#32](https://github.com/aapzu/drover/pull/32), [#37](https://github.com/aapzu/drover/pull/37))
- Cards show context fill and estimated cost, and the board footer shows the selected card's state ([#38](https://github.com/aapzu/drover/pull/38), [#100](https://github.com/aapzu/drover/pull/100))
- Columns and automations: `run_script`, `notify` and `condition` automations, `keepAgent` columns, `conditionScript`, and column settings you edit from the UI ([#35](https://github.com/aapzu/drover/pull/35), [#73](https://github.com/aapzu/drover/pull/73), [#51](https://github.com/aapzu/drover/pull/51), [#116](https://github.com/aapzu/drover/pull/116))
- Board assistant: `drover ask` and the `:` side panel running the Claude Code TUI, resizable by mouse ([#56](https://github.com/aapzu/drover/pull/56), [#66](https://github.com/aapzu/drover/pull/66), [#91](https://github.com/aapzu/drover/pull/91))
- CLI: change the board from outside it ([#27](https://github.com/aapzu/drover/pull/27))
- Live view: forward wheel scrolling to agents on the alternate screen, pass Shift+Enter through to agents in tmux, and keep attached agent terminals from being resized by the preview ([#29](https://github.com/aapzu/drover/pull/29), [#7](https://github.com/aapzu/drover/pull/7), [#96](https://github.com/aapzu/drover/pull/96))
- Board state lives outside the repo, one board per repo ([#6](https://github.com/aapzu/drover/pull/6))
- CI workflow for build, vet and tests, and version numbers with automatic releases ([#53](https://github.com/aapzu/drover/pull/53), [#127](https://github.com/aapzu/drover/pull/127))
