# ship-herdr (`ship`)

A Go terminal workspace manager & TUI frontend powered by [`herdr-core`](https://github.com/herdrdev/herdr-core) (`hc`), built with `tcell/v2` and `charmbracelet/x/vt`.

All terminals live inside `herdr-core`'s persistent holders—detaching or restarting `ship` leaves every shell and coding agent running untouched, and workspaces/tabs/splits persist across sessions via `herdr-core`'s `doc.get`/`doc.set` API.

## Features

- **Persistent headless backend (`herdr-core`):** Connects over `hc connect` (or direct Unix socket) using `herdr-core`'s multiplexed framed protocol (`hello {framed:true}`, `events.subscribe`, `terminal.attach` with credit flow control and `AUTOMATIC_INPUT`), with automatic exponential-backoff reconnect on core restart or socket drop.
- **Workspaces, Tabs & BSP Splits:** Create/rename/switch/close workspaces and tabs, vertical/horizontal BSP splits, directional focus (`h/j/k/l`), pane swapping, zoom, resize mode, and `last_pane` jumping. Automatically inherits spaces, tab names, tab ordering, and split layouts from `herdr-app`, live-adopts `herdr.space`/`herdr.tab`-labeled terminals, and syncs `herdr.seen`, `herdr.pinned`, `where`, and `herdr-app` renames bidirectionally.
- **CLI Ergonomics & Live Control (`ship ls`, `tab`, `split`, `focus`, `do`, `--skill`):** Drive a running `ship` TUI from any shell, script, or coding agent over its per-session Unix control socket (auto-targeting `$HC_TERMINAL_ID` when run inside a pane, with `--no-focus` for background spawns, auto-JSON when piped, headless `ship ls` fallback, and an embedded `ship --skill` agent guide).
- **Quick Agent Launcher (`ctrl+b a` or tab-bar `+`):** Fuzzy launcher listing plain `Terminal`, locally/remotely installed coding agents (`1..9` instant launch), and `hc` templates—launch into a new tab (`Enter`), vertical split (`Ctrl+V`), or horizontal split (`Ctrl+S`), optionally attach an initial task prompt (`Tab`), and drop into an interactive shell automatically when an agent exits.
- **Agent-Ready Terminal Ergonomics:** Full Kitty keyboard protocol (`CSI u`) and XTerm `modifyOtherKeys` tracking/encoding so `Shift+Enter` newlines, `Ctrl+Enter`, `Alt+Enter`, and `Shift+Tab` work cleanly in Claude Code, Codex, Gemini, OpenCode, and Pi; automatic & explicit (`ctrl+b V`) clipboard image paste for both local and remote SSH panes.
- **Animated Working Spinner & Focus-Aware Host Alerts:** Smooth Braille spinner for `working` agents (0% idle CPU when no agents are active), plus outer-terminal focus tracking (`tcell` focus events) that pauses `herdr.seen` updates while the terminal window is unfocused and emits desktop/OSC 9/OSC 99 notifications (with tmux passthrough and optional bell) when an unfocused agent finishes, blocks, or errors.
- **Scalable Sidebar Grouping, Sorting & Filtering:** Independently scrollable Workspaces and Agents/Terminals sections (mouse wheel + `ctrl+b w` Navigate mode `Tab` / `↑↓`), 3-way collapsible grouping (`type`: Agents vs Terminals, `agent`: per-agent-type like Claude Code / Gemini / Codex + Terminals, or `none`: flat), 3-way sorting (`attention`, `updated` from both `hc` events & live PTY activity, `name`) × `asc`/`desc`, attention-only filter (`!`), clickable divider badges, recognizable icons for 25+ coding agents/tools, nested sub-agent trees (click to split beside parent), pinned agents (`★`), and OSC 7501 status messages surfaced in the status bar and split pane headers.
- **Tab-Bar Overflow Scaling & Middle-Click Close:** Horizontal tab scrolling with clickable `◀`/`▶` overflow indicators, mouse-wheel scrolling over the tab bar, always-visible `+` launcher button, and middle-click to close tabs.
- **Responsive Mobile / Narrow Display Mode (`--layout auto|desktop|mobile`):** Automatically adapts on phone/narrow viewports (`cols < 80`), switching the pinned sidebar into a full-screen `SPACES` / `HERD` Inbox drawer (toggled via the `▤` top-bar button with attention count or `ctrl+b w`), non-destructively auto-zooming split tabs to the focused pane with a clickable `[1/N]` pane-cycle badge (preserving desktop BSP splits on wide screens), and condensing tab/status bars, modals, and toasts cleanly down to ~36 cols.
- **Symmetric Panel System (`Spaces` ↔ `Code`):** Persistent tab-bar toggle pills (`▤ Spaces` / `Code ▤`, flipping sides when swapped, showing live `•N` attention and `±N` git-dirty badges even while collapsed) control two mirror-consistent panel groups—**`Spaces`** (`SPACES` + `HERD`) and **`Code`** (`FILES` + `CHANGES`). Each group switches independently between **Split** (with draggable dividers) and **Tabbed** (`⊟`/`◫` or `m`), **Swaps** (`ctrl+b B`: Left↔Right or Top↔Bottom), and **Rotates** (`ctrl+b O` / `panel_orientation: auto|horizontal|vertical`) so portrait/vertical desktop monitors (`rows > cols && cols >= 80`) automatically dock panels Top/Bottom keeping terminals full-width. The `Code` panel works over both local workspaces and remote SSH machines via `hc` with `.gitignore`-aware tree, `/` fuzzy filter, `.dot` toggle, git status + `+ins/-del` diffstats, drill-in file preview & colorized unified diff (auto side-by-side when wide `≥72` cols), hunk jumps (`[`/`]`), stage/unstage (`s`), `$EDITOR` at line (`e`), and `@relative/path[:line]` insertion (`@`).
- **Multi-Machine & Templates:** Manage local and SSH remote machines (`prefix+m`) and launch `hc` agent templates (`prefix+t`) directly into panes.
- **Keyboard & Mouse First-Class:** Full `herdr`-compatible prefix (`ctrl+b`) + direct + custom command keybindings, click-to-focus, split-border & sidebar drag-resize, scrollback wheel, and drag-to-select auto-copy.
- **Vim Copy Mode (`prefix+[`) & Scrollback Editor (`prefix+e`):** Navigate scrollback + screen (`h/j/k/l`, `w/b`, `0/^/$`, `gg/G`, `Ctrl+u/d/b/f`), visual/line selection (`v`/`V`), yank (`y` via system clipboard + OSC 52), incremental search (`/` `?` `n` `N`), or open full scrollback in `$EDITOR`.
- **Modals, Interactive Keybinds & Command Palette:** Touch/mouse-friendly modals (backdrop click-to-dismiss, `[✕]` close, wheel scroll, clickable action/target chips), Fuzzy Command Palette (`prefix+space` / `prefix+ctrl+p`), Fuzzy Session Navigator (`prefix+g`, also adopts unmounted live `hc` terminals), Interactive Keybindings Editor (`prefix+?`, live press-to-rebind with conflict checks, reset, and save to `config.toml`), and live Settings (`prefix+s`) with 12 built-in themes (`catppuccin`, `catppuccin_latte`, `tokyo_night`, `tokyo_night_day`, `dracula`, `nord`, `gruvbox`, `gruvbox_light`, `one_dark`, `one_light`, `solarized`, `terminal`), agent icon style (`unicode` / `nerd` / `off`), and status indicators (`dots` / `symbols`).

## Build & Run

Requires Go 1.24+ and [`herdr-core`](https://github.com/herdrdev/herdr-core) (`hc`) on `PATH`.

```sh
go build -o ship ./cmd/ship
./ship
```

### Flags & CLI Subcommands

```sh
ship --session <name>          # target a specific HC_SESSION
ship --socket <path>           # dial a herdr-core Unix socket directly
ship --control-socket <path>   # override live control socket (or SHIP_CONTROL_SOCKET)
ship --theme tokyo_night
ship --layout auto             # auto | desktop | mobile (responsive phone layout)
ship --config ~/.config/ship-herdr/config.toml
ship --skill                   # print the agent skill guide (ship + hc)
ship --version

# Drive a running ship TUI from any shell or agent (auto-JSON when piped, or pass --json):
ship ls                        # workspaces -> tabs -> panes tree (falls back to hc when detached)
ship status                    # current focus, zoom, sidebar, mode & hc connection
ship tab --no-focus claude "Audit auth middleware"
ship split -v codex            # vertical split beside $HC_TERMINAL_ID (-h for horizontal)
ship ws new ~/code/api --name api
ship focus t7                  # focus addr, terminal name, p<id>, ws:<x>, tab:<x>, next, prev, alert
ship rename tab "API Logs"     # rename ws | tab | pane
ship close pane --keep         # close pane | tab | ws (--keep leaves terminal running in hc)
ship zoom [on|off|toggle]
ship broadcast [on|off|toggle]                # sync input across visible splits in active tab
ship sidebar [show|hide|toggle] [--group type|agent|none] [--sort attention|updated|name] [--dir asc|desc] [--attention-only]
ship layout [auto|desktop|mobile]
ship files [open|close|toggle] [--refresh]    # toggle/refresh Files & Changes panel
ship changes [open|close|toggle] [--refresh]  # focus Changes section
ship panels [rotate|swap|--sidebar-mode ...]  # rotate/swap/split-or-tab panel groups
ship toast "Build passed"      # show floating toast banner (--error, --ms N)
ship pin t7 [--off]            # pin/unpin agent (herdr.pinned)
ship unread t7                 # mark agent unread (herdr.seen = turn - 1)
ship do pane.split --direction down --focus false
ship commands                  # list all 'ship do' commands offline
```

### Default Keybindings (`ctrl+b` prefix)

| Keys | Action |
|---|---|
| `ctrl+b space` / `ctrl+b ctrl+p` | Fuzzy Command Palette (actions, themes, layouts, custom commands) |
| `ctrl+b ?` | Interactive Keybindings & Editor (`Enter` rebind, `Ctrl+R` reset, `Ctrl+S` save) |
| `ctrl+b g` | Fuzzy session navigator (workspaces, panes, unmounted live terminals) |
| `ctrl+b w` / `ctrl+b A` | Focus / toggle **Spaces** panel (`w`) or jump directly to **HERD** agents (`A`) (`Tab` section, `↑↓/jk` select, `y/n/r/c/p` quick triage & peek, `Enter` open, `q` close) |
| `ctrl+b s` | Live settings & theme switcher |
| `ctrl+b v` / `ctrl+b -` | Split vertical / horizontal |
| `ctrl+b h/j/k/l` or `←/↓/↑/→` | Focus pane left/down/up/right (stays zoomed if zoomed) |
| `ctrl+b H/J/K/L` | Swap pane left/down/up/right |
| `ctrl+b r` | Interactive resize mode |
| `ctrl+b z` / `ctrl+b Z` | Zoom / unzoom split pane · **Zen mode** (hide `Spaces` & `Code` + zoom active pane, restore on toggle) |
| `ctrl+b b` | Toggle **Broadcast / Sync Panes** for the active tab (`SYNC (N)` badge + tab `⇄` + pane `[SYNC]`) |
| `ctrl+b [` | Vim Copy Mode |
| `ctrl+b e` | Edit focused pane scrollback in `$EDITOR` |
| `ctrl+b a` | Quick Agent Launcher (also tab-bar `+` click) |
| `ctrl+b V` | Paste clipboard image as file path (local & SSH) |
| `ctrl+b c` / `p` / `n` / `1..9` | New / prev / next / jump tab |
| `ctrl+b N` / `W` / `D` | New / rename / close workspace |
| `ctrl+b f` / `ctrl+b d` | Focus / toggle **Files** or **Changes** panel (`Tab` switch section, `m` split/tabbed, `/` filter, `s` stage, `[`/`]` hunks, `@` insert ref, `e` `$EDITOR`, `q` close) |
| `ctrl+b B` / `ctrl+b O` | **Swap** panel sides (Left↔Right / Top↔Bottom) / **Rotate** panel orientation (`auto`/`vertical`/`horizontal` for vertical monitors) |
| `ctrl+b G` / `S` / `F` | Cycle sidebar grouping (`T`/`A`/`≡`), sort (`att`/`upd`/`az` asc/desc), or attention filter (`!`) |
| `ctrl+b m` / `t` / `:` | Machines / Templates / Run custom command |
| `ctrl+b o` / `ctrl+b i` | Jump to latest unread alert · Open **Alert Inbox** notification history & triage modal (`y`/`n`/`r`/`d`/`C`) |
| `ctrl+b *` / `ctrl+b u` / `ctrl+b ctrl+k` | Pin/unpin agent (`herdr.pinned`) / mark unread / toggle `--keep` |
| `ctrl+b q` | Detach (all terminals keep running in `herdr-core`) |

## Testing

```sh
go test -race ./...
```

Live integration tests automatically spin up a completely isolated scratch `HC_SESSION` under `/tmp` and tear it down cleanly on exit without touching your active `hc` session.
