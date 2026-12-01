# ship-herdr (`ship`)

An **unofficial** terminal workspace manager & TUI written in Go for [`herdr-core`](https://github.com/herdrdev/herdr-core) (`hc`), built with `tcell/v2` and `charmbracelet/x/vt`.

> **Note:** `ship-herdr` is an independent, unofficial community TUI client for `herdr-core` and is not affiliated with or endorsed by the official `herdr` project.

![ship-herdr workspace preview](assets/preview.png)

All terminals live inside `herdr-core`'s persistent holders—detaching or restarting `ship` leaves every shell and coding agent running untouched, and workspaces/tabs/splits persist across sessions via `herdr-core`'s `doc.get`/`doc.set` API.

## Features

- **Persistent headless backend (`herdr-core`):** Connects over `hc connect` (or direct Unix socket) using `herdr-core`'s multiplexed framed protocol (`hello {framed:true}`, `events.subscribe`, `terminal.attach` with credit flow control and `AUTOMATIC_INPUT`), with automatic exponential-backoff reconnect on core restart or socket drop.
- **Workspaces, Tabs & Advanced BSP Splits:** Create/rename/switch/close workspaces and tabs, vertical/horizontal BSP splits, directional focus (`h/j/k/l`), pane swapping, **break pane to new tab** (`ctrl+b !`), **interactive Move / Join pane picker** (`ctrl+b M` / Command Palette), **BSP layout presets** (`ctrl+b E`: `equalize`, `main-left`, `main-top`, `tiled`, `even-horizontal`, `even-vertical`, `rotate-splits`), zoom (`ctrl+b z`), **Zen mode** (`ctrl+b Z` hides both `Spaces` & `Code` panels and zooms the active pane, restoring on toggle), resize mode, and `last_pane` jumping. Automatically inherits spaces, tab names, tab ordering, and split layouts from `herdr-app`, live-adopts `herdr.space`/`herdr.tab`-labeled terminals, syncs `herdr.seen`, `herdr.pinned`, `where`, and `herdr-app` renames bidirectionally, and synchronously persists layout & panel state across restarts.
- **Focus-First Symmetric Panel System (`Spaces` ↔ `Code`):** Clean symmetric drawer headers (`[SPACES][HERD][⋮]` and `[FILES][CHANGES][⋮]`) with `⋮` overflow menus (New, Split↔Tabbed, Wrap, Refresh), bottom-inner collapse buttons (`«`/`»` or `▴`/`▾` on vertical monitors), and edge TabBar expand buttons (showing live `•N` attention and `±N` git-dirty badges when collapsed). Opening or pressing a panel shortcut focuses that panel first before toggling closed; pressing `ctrl+b a` jumps straight into `HERD`. Each group switches independently between **Split** (with draggable dividers) and **Tabbed** (`m` or `⋮`), **Swaps** (`ctrl+b B`: Left↔Right or Top↔Bottom), and **Rotates** (`ctrl+b O` / `panel_orientation: auto|horizontal|vertical`) so portrait/vertical desktop monitors (`rows > cols && cols >= 80`) automatically dock panels Top/Bottom keeping terminals full-width. The `Code` panel works over both local workspaces and remote SSH machines via `hc` with `.gitignore`-aware tree, `/` fuzzy filter, `.dot` toggle, git status + `+ins/-del` diffstats, drill-in file preview & colorized unified diff (auto side-by-side when wide `≥72` cols), hunk jumps (`[`/`]`), stage/unstage (`s`), `$EDITOR` at line (`e`), and `@relative/path[:line]` insertion (`@`).
- **Git Worktrees (`ship worktree` / `ship wt` & `ctrl+b ctrl+w`):** Create, switch, list, remove, and prune linked git worktrees as first-class workspaces across both local repositories and remote SSH machines via `hc`. Supports `sibling`, `dedicated` (XDG), and repo-confined `.ship.toml` layouts, automatic untracked `copy_files` syncing, SHA-256 trusted `setup_cmd` hooks (`--trust-hooks`), optional recipe/agent launch into the new worktree, and `⎇` worktree badges in `SPACES` and the tab bar.
- **Agent Triage, Pinned HERD Section, Alert Inbox & Broadcast:**
  - **HERD Triage & `PINNED` Section (`ctrl+b w` / `ctrl+b a`):** Dedicated collapsible `★ PINNED` section at the top of `HERD` (`*` pin/unpin via shared `herdr.pinned`), live compact elapsed-time timers (`12s`, `4m`, `2h`) colored by status urgency, and direct quick-triage right from `HERD` (`y` approve, `n` deny, `r` quick reply, `R` rename agent, `c` send Ctrl+C, `u` toggle read/unread).
  - **Alert Inbox (`ctrl+b i`):** Persistent in-session notification history modal (deduplicated per agent terminal) with `All`/`Unread`/`Blocked` filtering and inline triage (`y`/`n`/`r`/`d`/`C`), also scriptable via `ship do ui.notifications`.
  - **Broadcast / Sync Panes (`ctrl+b b` / `ship broadcast`):** Per-tab synchronized keyboard input across all visible split panes (`SYNC (N)` status badge, tab `⇄`, pane `[SYNC]`).
- **Live Async Git Context & Workspace Layout Recipes:**
  - **Live Git Context:** Lightweight async `git status --porcelain=v2 --branch` polling (local and remote SSH via `hc`, with in-flight dedupe and zero idle spin) displays compact `⎇ branch ±N ↑A ↓B` badges in the desktop tab bar and compact dirty/branch hints in `SPACES` rows.
  - **Workspace Layout Recipes (`[[recipe]]` in `config.toml`):** Capture any multi-tab, nested BSP split workspace (preserving ratios, pane names, working directories, commands, and coding agents) via Command Palette (`Save current workspace as recipe`) or `ship recipe save <name>`, and relaunch it anywhere via Command Palette or `ship recipe run <name> [--cwd DIR] [--machine M] [--here]`.
- **CLI Ergonomics, Shell Completions & Live Control:** Drive a running `ship` TUI from any shell, script, or coding agent over its per-session Unix control socket (`ship ls`, `status`, `tab`, `split`, `pane`, `ws`, `wt`/`worktree`, `focus`, `rename`, `close`, `zoom`, `broadcast`, `sidebar`, `layout`, `files`, `changes`, `panels`, `recipe`, `toast`, `pin`, `unread`, `do`, `commands`, `completion`, `--skill`). Auto-targets `$HC_TERMINAL_ID`, defaults to JSON when piped (`--json` / `--text`), falls back to headless execution for `ls`, `wt`, and local `recipe list`, and ships dynamic `bash`/`zsh`/`fish` completions.
- **Quick Agent Launcher (`ctrl+b A` or tab-bar `+`):** Fuzzy launcher listing plain `Terminal`, locally/remotely installed coding agents (`1..9` instant launch), and `hc` templates—launch into a new tab (`Enter`), vertical split (`Ctrl+V`), or horizontal split (`Ctrl+S`), optionally attach an initial task prompt (`Tab` / `Ctrl+K`), and drop into an interactive shell automatically when an agent exits.
- **Agent-Ready Terminal Ergonomics:** Full Kitty keyboard protocol (`CSI u`) and XTerm `modifyOtherKeys` tracking/encoding so `Shift+Enter`, `Ctrl+Enter`, `Alt+Enter`, and `Shift+Tab` work cleanly in Claude Code, Codex, Gemini, OpenCode, and Pi; OSC 8 hyperlink & `file:line` detection; automatic & explicit (`ctrl+b V`) clipboard image paste for local and remote SSH panes.
- **Animated Working Spinner & Focus-Aware Host Alerts:** Smooth Braille spinner for `working` agents (0% idle CPU when idle), plus outer-terminal focus tracking (`tcell` focus events) that pauses `herdr.seen` updates while unfocused and emits desktop/OSC 9/OSC 99 notifications (with tmux passthrough and optional bell) when an unfocused agent finishes, blocks, or errors.
- **Scalable Sidebar Grouping, Sorting & Filtering:** Independently scrollable Workspaces and Agents/Terminals sections, 3-way collapsible grouping (`type`, `agent`, `none`), 3-way sorting (`attention`, `updated`, `name`) × `asc`/`desc`, attention-only filter (`!`), icons for 25+ coding agents/tools, nested sub-agent trees, pinned agents (`★`), and OSC 7501 status messages.
- **Responsive Mobile / Narrow Display Mode (`--layout auto|desktop|mobile`):** Automatically adapts on phone/narrow viewports (`cols < 80`) with borderless full-screen `SPACES`, `HERD`, `FILES`, and `CHANGES` drawers, a compact single-tab top bar (`[≡][«][‹][tab ▾][›][+][»]`) with an interactive Tab List picker, 3-step `«`/`»` sidebar/drawer focus cycles, a bottom island navigation bar, non-destructive auto-zoom for split tabs with a clickable `[1/N]` pane-cycle badge, auto-fit dialogs, universal touch-drag & wheel scrolling, and consistent `/` filter boxes down to ~36 cols.
- **Vim Copy Mode (`ctrl+b [`), Modals, Interactive Keybinds, Update Notifications & Command Palette:** Vim scrollback navigation, visual/line selection, regex/incremental search (`/` `?` `n` `N` with match counter), `$EDITOR` scrollback (`ctrl+b e`), Fuzzy Command Palette (`ctrl+b space` / `ctrl+b ctrl+p`, including `Check for updates`), Fuzzy Session Navigator (`ctrl+b g`), Interactive Keybindings Editor (`ctrl+b ?`), non-blocking release update indicator (`↑X.Y.Z`) & install-method-aware upgrade popup (auto-detects `install.sh`, Homebrew, `pacman`, `dpkg`, `rpm`, `go install`, or source build; disable via `check_updates = false` or `SHIP_NO_UPDATE_CHECK=1`), and live Settings (`ctrl+b s`) with **Omarchy native auto-theming** (`theme = "auto"` / `"omarchy"` reads `$XDG_STATE_HOME/omarchy/current/theme/colors.toml` and hot-reloads live on `omarchy theme set`), 12 built-in themes, and customizable pastel panel focus colors (`theme_focus` / `#RRGGBB`).

## Installation

Requires [`herdr-core`](https://github.com/herdrdev/herdr-core) (`hc`) on `PATH`.

### Quick Install (`curl | sh`)

Installs the latest prebuilt `ship` binary (`linux` / `darwin`, `amd64` / `arm64`) with SHA-256 verification into `~/.local/bin` (override with `SHIP_INSTALL_DIR` or pin with `SHIP_VERSION=v0.1.0`):

```sh
curl -fsSL https://raw.githubusercontent.com/jmmaranan/ship-herdr/main/install.sh | sh
```

### Prebuilt Releases & Packages (GitHub / GoReleaser)

Download tarballs (`.tar.gz` with bundled `completions/`) or native Linux packages (`.pkg.tar.zst` for Arch/Omarchy, `.deb` for Debian/Ubuntu, `.rpm` for Fedora/RHEL) from [GitHub Releases](https://github.com/jmmaranan/ship-herdr/releases).

### Arch Linux / Omarchy

Install the prebuilt `.pkg.tar.zst` from [GitHub Releases](https://github.com/jmmaranan/ship-herdr/releases) (`sudo pacman -U ship-herdr_*.pkg.tar.zst`), or build from source using the included [PKGBUILD](packaging/arch/PKGBUILD) (automatically installs `ship` plus `bash`, `zsh`, and `fish` completions):

```sh
cd packaging/arch
makepkg -si
```

### Homebrew (macOS / Linux)

Install using the included Homebrew formula template [packaging/homebrew/ship-herdr.rb](packaging/homebrew/ship-herdr.rb) (installs `ship` and generates shell completions):

```sh
brew install --formula packaging/homebrew/ship-herdr.rb
```

### Go Install

Requires Go 1.24.2+:

```sh
go install github.com/jmmaranan/ship-herdr/cmd/ship@latest
```

### Build From Source

```sh
go build -ldflags "-s -w -X main.version=0.1.0 -X main.commit=$(git rev-parse --short HEAD) -X main.buildDate=$(date -u +%Y-%m-%d)" -o ship ./cmd/ship
./ship
```

## Shell Completions

`ship completion` generates completions for `bash`, `zsh`, and `fish` covering all subcommands, flags, `ship do` control commands, live pane/terminal targets, and saved recipe names:

```sh
# Bash (add to ~/.bashrc, or install to /usr/share/bash-completion/completions/ship)
source <(ship completion bash)

# Zsh (ensure compinit is enabled and save to a directory in $fpath)
ship completion zsh > "${fpath[1]}/_ship"

# Fish
ship completion fish > ~/.config/fish/completions/ship.fish
```

## Flags & CLI Subcommands

```sh
ship --session <name>          # target a specific HC_SESSION
ship --socket <path>           # dial a herdr-core Unix socket directly
ship --control-socket <path>   # override live control socket (or SHIP_CONTROL_SOCKET)
ship --theme tokyo_night
ship --layout auto             # auto | desktop | mobile (responsive phone layout)
ship --config ~/.config/ship-herdr/config.toml
ship --skill                   # print the agent skill guide (ship + hc)
ship --version                 # print version (and commit/build date when injected)

# Drive a running ship TUI from any shell or agent (auto-JSON when piped, or pass --json / --text):
ship ls                        # workspaces -> tabs -> panes tree (falls back to hc when detached)
ship status                    # current focus, zoom, broadcast, sidebar, drawer, mode & hc connection
ship tab --no-focus claude "Audit auth middleware"
ship split -v codex            # vertical split beside $HC_TERMINAL_ID (-h for horizontal)
ship pane break                # break split pane out into its own new tab
ship pane move --to 2 -v       # move pane to tab/workspace (-v|-h|--new-tab)
ship pane join t7 -h           # pull pane from another tab/workspace as a split
ship pane layout main-left     # apply or cycle BSP layout preset (equalize|even-h|even-v|main-left|main-top|tiled|rotate|cycle)
ship ws new ~/code/api --name api
ship wt ls                                    # list git worktrees (alias: ship worktree)
ship wt new feat/auth --layout sibling claude # create worktree + workspace (supports --trust-hooks)
ship wt rm feat/auth --delete-branch          # remove worktree (add --force if dirty)
ship wt prune                                 # prune stale git worktree metadata
ship focus t7                  # focus addr, terminal name, p<id>, ws:<x>, tab:<x>, next, prev, alert
ship rename tab "API Logs"     # rename ws | tab | pane | agent (agent persists via ship.name label)
ship close pane --keep         # close pane | tab | ws (--keep leaves terminal running in hc)
ship zoom [on|off|toggle]
ship broadcast [on|off|toggle] # sync input across visible splits in active tab
ship sidebar [show|hide|toggle] [--group type|agent|none] [--sort attention|updated|name] [--dir asc|desc] [--attention-only]
ship layout [auto|desktop|mobile]
ship files [open|close|toggle] [--refresh]    # toggle/refresh Files & Changes panel
ship changes [open|close|toggle] [--refresh]  # focus Changes section
ship panels [rotate|swap|--sidebar-mode ...]  # rotate/swap/split-or-tab panel groups
ship recipe list                              # list saved [[recipe]] layouts (works offline)
ship recipe run <name> [--cwd DIR] [--machine M] [--here]
ship recipe save <name> [--desc TEXT]         # capture active workspace layout to config.toml
ship toast "Build passed"      # show floating toast banner (--error, --ms N)
ship pin t7 [--off]            # pin/unpin agent (herdr.pinned)
ship unread t7 [--off|--toggle] # mark agent unread, read (--off/--read), or toggle (herdr.seen)
ship do pane.split --direction down --focus false
ship commands                  # list all 'ship do' commands offline
ship completion bash|zsh|fish  # generate shell completion script
```

## Workspace Layout Recipes (`config.toml`)

Save the current workspace with `ship recipe save <name>` or `ctrl+b space` → `Save current workspace as recipe`, or author `[[recipe]]` blocks directly in `~/.config/ship-herdr/config.toml`:

```toml
[[recipe]]
name = "fullstack"
description = "Claude + test watcher + logs"
cwd = "~/code/my-app"

[[recipe.tabs]]
name = "Code"

[[recipe.tabs.panes]]
name = "Agent"
agent = "claude"

[[recipe.tabs.panes]]
name = "Tests"
command = "go test ./..."
split = "vertical"
ratio = 0.65
target = 0

[[recipe.tabs.panes]]
name = "Logs"
command = "tail -f dev.log"
split = "horizontal"
ratio = 0.50
target = 1
```

## Default Keybindings (`ctrl+b` prefix)

| Keys | Action |
|---|---|
| `ctrl+b space` / `ctrl+b ctrl+p` | Fuzzy Command Palette (actions, recipes, themes, focus colors, layouts, custom commands) |
| `ctrl+b ?` | Interactive Keybindings & Editor (`Enter` rebind, `Ctrl+R` reset, `Ctrl+S` save) |
| `ctrl+b g` | Fuzzy session navigator (workspaces, panes, unmounted live terminals) |
| `ctrl+b w` / `ctrl+b a` | Focus / toggle **Spaces** panel (`w`) or jump directly to **HERD** agents (`a`) (`Tab` section, `↑↓/jk` select, `y/n/r/R/c/u/*` triage, rename, read/pin, `Enter` open, `q` close) |
| `ctrl+b s` | Live settings & theme switcher |
| `ctrl+b v` / `ctrl+b -` | Split vertical / horizontal |
| `ctrl+b !` / `ctrl+b M` / `ctrl+b E` | **Break pane** to new tab / **Move pane** picker (`Tab` split dir) / **Cycle BSP layout presets** |
| `ctrl+b h/j/k/l` or `←/↓/↑/→` | Focus pane left/down/up/right (stays zoomed if zoomed) |
| `ctrl+b H/J/K/L` | Swap pane left/down/up/right |
| `ctrl+b r` | Interactive resize mode |
| `ctrl+b z` / `ctrl+b Z` | Zoom / unzoom split pane · **Zen mode** (hide `Spaces` & `Code` + zoom active pane, restore on toggle) |
| `ctrl+b b` | Toggle **Broadcast / Sync Panes** for the active tab (`SYNC (N)` badge + tab `⇄` + pane `[SYNC]`) |
| `ctrl+b [` / `ctrl+b /` | Vim Copy Mode · Search scrollback directly |
| `ctrl+b e` | Edit focused pane scrollback in `$EDITOR` |
| `ctrl+b A` | Quick Agent Launcher (also tab-bar `+` click) |
| `ctrl+b V` | Paste clipboard image as file path (local & SSH) |
| `ctrl+b c` / `p` / `n` / `1..9` | New / prev / next / jump tab |
| `ctrl+b N` / `W` / `D` | New / rename / close workspace |
| `ctrl+b ctrl+w` | Open **Git Worktrees** manager (create, switch, remove, prune local & SSH worktrees) |
| `ctrl+b f` / `ctrl+b d` | Focus / toggle **Files** or **Changes** panel (`Tab` switch section, `m` split/tabbed, `/` filter, `s` stage, `[`/`]` hunks, `@` insert ref, `e` `$EDITOR`, `q` close) |
| `ctrl+b B` / `ctrl+b O` | **Swap** panel sides (Left↔Right / Top↔Bottom) / **Rotate** panel orientation (`auto`/`vertical`/`horizontal` for vertical monitors) |
| `ctrl+b G` / `S` / `F` | Cycle sidebar grouping (`T`/`A`/`≡`), sort (`stat`/`new`/`A-Z` asc/desc), or attention filter (`!`) |
| `ctrl+b m` / `t` / `:` | Machines / Templates / Run custom command |
| `ctrl+b o` / `ctrl+b i` | Jump to latest unread alert · Open **Alert Inbox** notification history & triage modal (`y`/`n`/`r`/`d`/`C`) |
| `ctrl+b *` / `ctrl+b u` / `ctrl+b ctrl+k` | Pin/unpin agent (`herdr.pinned`) / toggle agent read/unread (`herdr.seen`) / toggle `--keep` |
| `ctrl+b q` | Detach (all terminals keep running in `herdr-core`) |

## Testing

```sh
go test -race ./...
```

Live integration tests automatically spin up a completely isolated scratch `HC_SESSION` under `/tmp` and tear it down cleanly on exit without touching your active `hc` session.
