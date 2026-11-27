# ship: drive the running ship-herdr TUI

`ship` arranges workspaces, tabs, and split panes inside the terminal UI.
`herdr-core` (`hc`) runs the actual persistent terminals and keeps them alive
after `ship` detaches.

- Use **`hc`** (`hc --skill`) to start background workers, read output, send
  messages, wait on agents, or run headless commands.
- Use **`ship`** to inspect or change what the human currently sees in the TUI.

Your current terminal address is `$HC_TERMINAL_ID` (it is a terminal address
like `t7`, not a pane ID like `p3`). `ship` reads `$HC_TERMINAL_ID` and
`$HC_SESSION` automatically so commands target your pane/workspace unless you
override them.

Piped output is JSON automatically; pass `--json` to force JSON on a TTY.

## Inspect before acting

```sh
ship ls          # workspaces -> tabs -> panes (pane IDs, terminal addrs, status, sub-agents)
ship status      # active workspace/tab/pane, zoom, sidebar, mode, hc connection
ship commands    # full catalog of `ship do` commands and arguments (works offline)
```

`ship ls` talks to the running TUI when open, and falls back to `herdr-core`
when no TUI is attached. Never launch bare `ship` inside a pane.

## Open tabs, splits, and workspaces

New tabs, splits, and workspaces focus immediately by default. When starting
work the human did not ask to jump to right away, pass `--no-focus`:

```sh
ship tab --name "Tests" --no-focus
ship tab --no-focus claude "Audit the auth middleware"
ship split -v --no-focus codex "Check edge cases in internal/vt"
ship split -h htop
ship ws new ~/code/api --name api --no-focus
```

- First positional arg matching a known coding agent (`claude`, `codex`,
  `gemini`, `pi`, `opencode`, `agy`, `cursor`, `copilot`, `amp`, `aider`, ...)
  automatically wraps the agent in an interactive shell so exiting drops to a
  shell. Pass `--raw` to run the literal command unwrapped.
- `ship split` defaults to vertical (`-v` / side-by-side); pass `-h` for a
  horizontal (stacked) split. When run from inside a `ship` pane, it splits
  your pane (`$HC_TERMINAL_ID`) unless `--pane <p|addr>` overrides it.

## Focus, organize, and notify

```sh
ship focus t7                # jump to terminal t7 (or mount unmounted sub-agent)
ship focus review            # jump by terminal name or pane ID (p4)
ship focus ws:api            # switch workspace
ship focus tab:2             # switch tab by 1-based index or name
ship focus alert             # jump to latest pending notification
ship rename tab "API Logs"   # rename current/caller tab (ws | tab | pane)
ship zoom                    # toggle pane zoom (on | off | toggle)
ship broadcast               # sync keystrokes across all visible splits in active tab (on | off | toggle)
ship sidebar toggle          # show|hide|toggle, --group type|agent|none, --sort attention|updated|name, --dir asc|desc, --attention-only
ship layout auto             # auto | desktop | mobile (responsive mobile Inbox & auto-zoom)
ship recipe list             # list saved workspace layout recipes ([[recipe]] in config.toml)
ship recipe run <name>       # launch recipe (--cwd DIR, --machine M, --here to add tabs here)
ship recipe save <name>      # capture current workspace layout to config.toml (--desc TEXT)
ship toast "Build passed"    # floating toast banner (--error, --ms 4000)
ship pin t7                  # pin agent (--off to unpin)
ship unread t7               # mark agent unread (herdr.seen = turn - 1)
ship close pane --keep       # close pane/tab/ws (--keep leaves terminal alive in hc)
```

## Generic `herdr-app`-style action runner (`ship do`)

Every subcommand maps onto `ship do <command>`, accepting `--arg value` flags
(JSON-typed for bools/numbers/arrays) or a single JSON object:

```sh
ship do tab.new --name "Review" --argv '["claude"]' --task "Review diff" --wrap_agent true --focus false
ship do pane.split '{"direction":"down","pane":"p3","focus":false}'
ship do agent.focus --terminal t7
ship do ui.toast --message "PR ready for review"
```

Run `ship commands` to see every command and its exact arguments.
