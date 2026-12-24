# ship: drive the running ship-herdr TUI

`ship` arranges workspaces, tabs, and split panes inside the terminal UI.
`herdr-core` (`hc`) runs the actual persistent terminals and keeps them alive
after `ship` detaches.

- Use **`hc`** (`hc --skill`) to start background workers, read output, send
  messages, wait on agents, or run headless commands.
- Use **`ship`** to inspect or change what the human currently sees in the TUI.

Your current terminal address is `$HC_TERMINAL_ID` (it is a base-36 terminal
address like `t7` or `t3n`, not a pane ID like `p3`). `ship` reads
`$HC_TERMINAL_ID` and `$HC_SESSION` automatically so commands target your
pane/workspace unless you override them.

Piped output is JSON automatically; pass `--json` to force JSON on a TTY or
`--text` to force human-readable text when piped. Every subcommand supports
`--help`.

## Inspect before acting

```sh
ship ls          # workspaces -> tabs -> panes (pane IDs, terminal addrs, status, sub-agents)
ship status      # active workspace/tab/pane, zoom, broadcast, sidebar, drawer, mode, hc connection
ship commands    # full catalog of `ship do` commands and arguments (works offline)
```

`ship ls` talks to the running TUI when open, and falls back to `herdr-core`
when no TUI is attached. Never launch bare `ship` inside a pane.

## Open tabs, splits, workspaces, and recipes

New tabs, splits, and workspaces focus immediately by default. When starting
work the human did not ask to jump to right away, pass `--no-focus`:

```sh
ship tab --name "Tests" --no-focus
ship tab --no-focus --model opus claude "Audit the auth middleware"
ship split -v --no-focus --model gpt-5.4 codex "Check edge cases in internal/vt"
ship split -h htop
ship tab [new] --widget board --no-focus        # native widget tab (spaces|herd|files|changes|board)
ship split -v --widget changes --no-focus       # native widget split (no hc terminal spawned)
ship split --stack --widget files --no-focus    # stack as a mini-tab inside the target tile
ship pane stack --target p2                     # stack focused pane onto another tile
ship pane unstack -v                            # pull active stack member back into a split
  ship ws new ~/code/api --name api --no-focus
  ship wt ls                                      # list git worktrees + linked ship workspaces
  ship wt new feat/auth --no-focus claude "Add OAuth" # create worktree (sibling|dedicated) + open workspace
  ship wt rm feat/auth --delete-branch            # close workspace & remove worktree
  ship recipe list                               # list saved [[recipe]] layouts (works offline)
ship recipe run fullstack --cwd ~/code/api     # launch recipe into a new workspace (--here appends tabs, --task "..." sets {{task}})
ship recipe save fullstack --desc "Agent + tests"
```

- First positional arg matching a known coding agent (`claude`, `codex`,
  `gemini`, `pi`, `opencode`, `agy`, `cursor`, `copilot`, `amp`, `aider`, ...)
  automatically wraps the agent in an interactive shell so exiting drops to a
  shell. Pass `--raw` to run the literal command unwrapped.
- `ship split` defaults to vertical (`-v` / side-by-side); pass `-h` for a
  horizontal (stacked) split or `--stack` to add a mini-tab to the target tile
  (in `[[recipe]]` panes, use `split = "stack"`, aliases `"s"`/`"tab"`). When
  run from inside a `ship` pane, it splits your pane (`$HC_TERMINAL_ID`) unless
  `--pane <p|addr>` overrides it.
- Set `SHIP_DOC_NAME=<name>` (default `ship-herdr`) to isolate layout
  persistence when running a dev/v0.4 build alongside a stable `ship` session.
- In the TUI, spatial `prefix+h/j/k/l` crosses seamlessly between tab panes and
  outer docks (`SPACES`, `HERD`, `FILES`, `CHANGES`); `prefix+.` (`pane_menu`)
  opens the contextual `⋮` menu for the focused pane, tab widget, or dock;
  `prefix+]`/`prefix+}` (`stack_next`) and `prefix+{` (`stack_prev`) cycle tabs
  in both focused BSP `Stack` tiles and outer docks; `prefix+x` closes the
  focused tab pane or hides the focused outer dock; `prefix+r` resizes the
  focused pane or dock; `toggle_spaces`, `toggle_herd`, `toggle_files`,
  `toggle_changes`, and `toggle_board` remap core widget restore toggles in
  `[keys]`.

## Focus, panels, triage, and notify

```sh
ship focus t7                # jump to terminal t7 (or mount unmounted sub-agent)
ship focus review            # jump by terminal name or pane ID (p4)
ship focus ws:api            # switch workspace
ship focus tab:2             # switch tab by 1-based index or name
ship focus alert             # jump to latest pending notification
ship rename tab "API Logs"   # rename current/caller target (ws | tab | pane | agent)
ship zoom [--target pane|sidebar|drawer] # toggle pane or panel group zoom (on | off | toggle)
ship pane break              # break split pane out into its own tab (preserves terminal)
ship pane move --to 2 -v     # move pane to another tab or workspace (--new-tab for new tab)
ship pane join t7 -h         # pull another pane into active tab as vertical (-v) or horizontal (-h) split
ship pane stack p3 --target p2 --no-focus  # stack pane into target tile as mini-tab (focus defaults to false for background panes)
ship pane unstack p3 -v --no-focus         # pull stacked pane out into a sibling split
ship pane layout main-left   # apply BSP preset (equalize|even-h|even-v|main-left|main-top|tiled|rotate|cycle; preserves stack tiles)
ship broadcast               # sync keystrokes across visible splits in active tab (on | off | toggle)
ship sidebar toggle          # show|hide|toggle, --group type|agent|none, --sort attention|updated|name, --dir asc|desc, --attention-only
ship layout auto             # auto | desktop | mobile (responsive mobile Inbox & auto-zoom)
ship files [open|close|toggle] [--refresh]    # toggle/refresh Files & Changes panel
ship changes [open|close|toggle] [--history] [--refresh]  # focus Changes or Git History
ship history [open|close|toggle] [--refresh]  # open/focus Git History inside Changes
ship panels [rotate|swap|--sidebar-mode split|tabbed|--drawer-mode split|tabbed]
ship toast "Build passed"    # floating toast banner (--error, --ms 4000)
ship send t85 "Review ready" # managed FIFO queue + human shield (--list, --admit, --discard, --immediate, --force; use -- before flag-like text)
ship pin t7                  # pin agent (--off to unpin)
ship ws pin [target] [--off] # pin/unpin workspace into SPACES PINNED focus group (note: CLI/RPC indices stay in storage order)
ship unread t7               # mark agent unread (--off / --read to mark read, --toggle to toggle)
ship close pane --keep       # close pane/tab/ws (--keep leaves terminal alive in hc)
ship completion zsh          # generate bash | zsh | fish shell completions
ship update [--check]        # check for or install ship-herdr updates
```

## Multi-agent delegation & review loops (`ship` + `hc`)

To delegate a task or code review to a peer agent that stays visible in the TUI:

```sh
# 1. Spawn a peer agent tab without stealing the human's focus (JSON returns its terminal address):
ship tab --no-focus --name review --json agy "Review git diff for races and edge cases"

# 2. Check progress, read output, and iterate across rounds (prefer `ship send` over raw `hc send`
#    so inbound peer messages never clobber an open human /model picker or unsent draft):
hc ls
hc read t3n --lines 200
ship send t3n "Round 2 ready — fixed both blockers, please re-verify."
ship send --list             # inspect any held/queued messages across panes
```

**Safety rule for `ship send`:** Peer agents must NEVER use `--admit`, `--force`, or `--immediate` (or `ship do agent.inbox --action deliver` / `ship do agent.send --force true --immediate true`) to bypass a human hold or open slash picker. If `ship send` reports `queued`/`held` (including `manual admit required`), report that status to the human and move on; `--admit` is for humans (or only after the human explicitly asks you to admit it).

Use `ship wt new <branch> --no-focus --json [agent "prompt"]` (or `--layout sibling|dedicated`)
when running parallel agents in isolated worktrees on the same repository, and `ship wt rm <branch>` when done.

## Generic `herdr-app`-style action runner (`ship do`)

Every subcommand maps onto `ship do <command>`, accepting `--arg value` flags
(JSON-typed for bools/numbers/arrays) or a single JSON object:

```sh
ship do tab.new --name "Review" --argv '["claude"]' --task "Review diff" --wrap_agent true --focus false
ship do pane.split '{"direction":"down","pane":"p3","focus":false}'
ship do agent.focus --terminal t7
ship do ui.notifications --action list --filter unread
ship do ui.toast --message "PR ready for review"
```

## Agent Session Resume Across Restarts (OSC 7577 + Fallback)

`ship` supports hybrid agent recovery across reboots and `herdr-core` restarts:
- **Layer 1 (Native OSC 7577):** `ship resume-emit [--pid <pid>] [--cwd <dir>] [--agent <key>] [--session <id>] [--from-claude-hook|--from-agy-hook|--from-codex-hook|--from-pi-hook] [--clear] [-- <argv...>]` signs and writes `herdr-core`'s OSC 7577 sequence when `$OSC7577_TOKEN` is set (so `hc` resumes the agent natively via `hc __resume`) and also tags `ship.resume_*` labels (including `ship.resume_shell_pid` and `ship.resume_owner_pid`) on the terminal.
- **Hook installer:** `ship hook install [claude|antigravity|agy|codex|pi|all]` (or `uninstall` / `status`, `--dry-run`) installs native resume hooks for Claude Code (`~/.claude/settings.json`), Antigravity (`~/.gemini/config/hooks.json`), Codex (`~/.codex/hooks.json` + `[features] hooks = true`; Codex prompts to trust the new hook on next start), and Pi (`~/.pi/agent/extensions/ship-resume.ts` or `$PI_CODING_AGENT_DIR/extensions/ship-resume.ts`; Pi >= 1.11 emits `OSC 7577` natively while the hook adds Layer 2 `hc` labels + Layer 1 on older Pi, and `/reload` in a live `pi` pane arms resume immediately).
- **Layer 2 (Fallback & Reset):** `ship resume [terminal]` (or Command Palette → *Resume interrupted agents* / `ship do agent.resume`) resumes interrupted panes that came back at a bare shell (marked with `↻` in SPACES, HERD, pane headers, and `ship ls`), using config-driven `resume_args` / `continue_args` templates under `[agents.<key>]` (default `resume_agents = "prompt"`; set `"auto"` or `"off"` in `config.toml`; `"auto"` still prompts with the exact command when only label evidence exists). Use `ship resume --clear <terminal>` or `ship resume --clear --all` (or `ship do agent.resume_clear --terminal <id>` / `--all true`, Command Palette → *Clear resume metadata*, or Pane Menu `C` when pending resume) to clear saved resume metadata and `hc` `ship.resume_*` labels; toggle `--keep` in the Pane Menu with `K`.

Run `ship commands` (or `ship do <command> --help`) to inspect every command and its exact arguments, `ship doctor [--report|--json]` to verify `hc` daemon, control socket, config, and agent health, `ship report [--crash|--preview|--json|--copy]` (or `ship do app.report_issue` to open the TUI review modal for the user) to inspect sanitized bug/crash diagnostics, `ship prompt` / `ship pick` for interactive user prompts, and `ship skill install` to install or update this skill file.

**Safety rule for `ship report`:** Agents may ONLY run read-only `ship report --logs`, `ship report --preview`, `ship report --json`, or `ship report --copy`, or open the review modal via `ship do app.report_issue` **without** `troubleshoot` or `agent` arguments. NEVER run `ship report --gh`, `ship report --browser`, `ship report --troubleshoot`, `ship do app.report_issue` with `troubleshoot` or `agent`, pass `--yes`/`-y`, or pipe `y` into `ship report` without the user's explicit approval in the conversation.
