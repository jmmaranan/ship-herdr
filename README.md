<div align="center">

# ship-herdr (`ship`)

**A terminal workspace manager & agent-ready TUI for [`herdr-core`](https://github.com/herdrdev/herdr-core) (`hc`).**

[![Release](https://img.shields.io/github/v/release/jmmaranan/ship-herdr?style=flat-square)](https://github.com/jmmaranan/ship-herdr/releases)
[![CI](https://img.shields.io/github/actions/workflow/status/jmmaranan/ship-herdr/ci.yml?branch=main&style=flat-square&label=CI)](https://github.com/jmmaranan/ship-herdr/actions/workflows/ci.yml)
[![Wiki](https://img.shields.io/badge/Docs-Wiki-blue?style=flat-square)](https://github.com/jmmaranan/ship-herdr/wiki)
[![Go](https://img.shields.io/badge/Go-1.26+-00ADD8?style=flat-square&logo=go&logoColor=white)](https://go.dev/)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue?style=flat-square)](LICENSE)

<br>

![ship-herdr workspace preview](assets/preview.png)

</div>

> **Unofficial Community Client:** `ship-herdr` is an independent, unofficial TUI written in Go for `herdr-core` (`hc`) and is not affiliated with or endorsed by the official `herdr` project.

---

## Why `ship-herdr`?

Running multiple shells and coding agents (Claude Code, Codex, Gemini, Antigravity, OpenCode, Pi) across repos, git worktrees, and SSH hosts quickly outgrows plain terminal tabs.

`ship-herdr` pairs a fast, mouse- and keyboard-driven Go TUI (`tcell/v2` + `charm.land/cvt`) with `herdr-core`'s persistent headless backend:

- **Zero lost sessions:** Every terminal lives inside `herdr-core`. Detach (`prefix q`) or restart `ship` at any time—your agents, builds, and shells keep running untouched, and workspaces, tabs, splits, and pins persist automatically.
- **Built for coding agents:** Track live agent states (`working`, `blocked`, `done`, `error`), triage prompts inline from the **HERD** inbox, paste clipboard images over local or SSH panes, and get full Kitty keyboard protocol (`Shift+Enter`, `Ctrl+Enter`, `Shift+Tab`) support.
- **Desktop, portrait, and phone ready:** Symmetric docked drawers on wide screens, auto-rotated Top/Bottom docks on vertical monitors, and a borderless single-pane touch-friendly layout on narrow/mobile viewports.

---

## Highlights

- **Workspaces, Tabs & BSP Splits:** Nested vertical/horizontal splits, tabbed **Stack** tiles (clickable mini-tabs sharing one BSP tile, preserving stacks across layout presets), directional focus (`h/j/k/l`), swap, zoom (`z`), Zen mode (`Z`), broadcast/sync panes (`b`), break/move/join panes (`!` / `M`), layout presets (`E`), and bidirectional sync with `herdr-app`.
- **Symmetric Drawers (`Spaces` & `Code`):** Clean `[SPACES][HERD][⋮]` and `[FILES][CHANGES][⋮]` panels with Split/Tabbed modes, side-swapping (`B`), auto vertical-monitor rotation (`O`), `.gitignore`-aware file tree, colorized unified/side-by-side diffs, hunk jumps, staging, `$EDITOR` launch, and `@file:line` insertion.
- **Always-Visible Pane Headers & Anchored Menus:** Every pane shows `[status icon][agent icon]  title ▾  pane id` with focused-only `▾` dropdowns and anchored desktop popovers for Tabs, Panes, and `⋮` drawer/row menus.
- **Git Worktrees (`ship wt`):** Create, switch, list, remove, and prune linked worktrees locally or over SSH with `sibling`, `dedicated` (XDG), or repo-confined `.ship.toml` layouts, untracked `copy_files`, and SHA-256 trusted `setup_cmd` hooks.
- **HERD Triage & Agent Board:** Collapsible `★ PINNED` & `SHELVED` sections, live elapsed timers, inline quick triage (`y`/`n`/`r`/`R`/`c`/`u`/`*`/`e`/`z`), full-screen Kanban Agent Board (`prefix i`), and focus-aware desktop / OSC 9 / OSC 99 notifications.
- **SPACES Focus Deck & Worktree Clustering:** Pin any workspace (`p`/`*` in `SPACES`, `⋮` row menu, Command Palette, or `ship ws pin`) into a collapsible `★ PINNED (N)` section at the top with Focus Mode when collapsing lower `SPACES (M)` / machine sections. `1`–`9` quick-jump follows top-to-bottom visual order (`PINNED` first); CLI/RPC `ship ws select <N>` stays in storage order for script stability. Linked git worktrees sharing `(Machine, CommonDir)` automatically cluster under their open main checkout with compact `↳ ⎇` prefixes (toggle via `w`).
- **Scriptable CLI & Layout Recipes:** Control any running `ship` session over its Unix socket (`ship ls`, `tab`, `split`, `pane`, `ws`, `wt`, `recipe`, `do`), auto-JSON when piped, plus reusable `[[recipe]]` workspace templates in `config.toml`.
- **Responsive Mobile Mode:** Auto-switches below 80 cols to borderless drawers, a `[≡][«][‹][tab ▾][›][+][»]` top bar, bottom island navigation, auto-zoomed panes with `[‹ x/y ›]` cycling, and touch-drag scrolling.
- **Theming & Customization:** 12 built-in themes, live **Omarchy auto-theming** (`theme = "auto"`), customizable pastel focus accents, interactive Keybindings Editor (`prefix ?`), Vim Copy Mode (`prefix [`), SHIP quick menu (`prefix space`), and Fuzzy Command Palette (`prefix ctrl+p`).

---

## Quick Start

### Prerequisites

- [`herdr-core`](https://github.com/herdrdev/herdr-core) (`hc`) installed and available on your `PATH`

### Install & Run

```sh
curl -fsSL https://raw.githubusercontent.com/jmmaranan/ship-herdr/main/install.sh | sh
ship
```

Once inside `ship` (default `prefix` = `ctrl+b`):

- Press **`prefix space`** to open the **SHIP** quick menu, or **`prefix ctrl+p`** for the Fuzzy Command Palette
- Press **`prefix A`** (or click **`+`**) to launch a terminal or coding agent
- Press **`prefix ?`** to browse or rebind any keybinding
- Press **`prefix q`** to detach cleanly without stopping your terminals

---

## Installation

### Quick Install (`curl | sh`)

Downloads the latest signed release binary (`linux` / `darwin`, `amd64` / `arm64`) with SHA-256 verification into `~/.local/bin` (override with `SHIP_INSTALL_DIR` or pin with `SHIP_VERSION=v0.4.0`):

```sh
curl -fsSL https://raw.githubusercontent.com/jmmaranan/ship-herdr/main/install.sh | sh
```

### Go Install

Requires Go 1.26+:

```sh
go install github.com/jmmaranan/ship-herdr/cmd/ship@latest
```

<details>
<summary><strong>More install methods (GitHub Releases, Arch / Omarchy, Homebrew, Build from Source)</strong></summary>

#### Prebuilt Releases & Linux Packages

Download `.tar.gz` archives (with bundled shell completions) or native packages (`.pkg.tar.zst`, `.deb`, `.rpm`) with Cosign signatures, SLSA provenance, and SPDX SBOMs from [GitHub Releases](https://github.com/jmmaranan/ship-herdr/releases).

#### Arch Linux / Omarchy

Install the prebuilt `.pkg.tar.zst` (`sudo pacman -U ship-herdr_*.pkg.tar.zst`), or build locally using [packaging/arch/PKGBUILD](packaging/arch/PKGBUILD):

```sh
cd packaging/arch
makepkg -si
```

#### Homebrew (macOS / Linux)

Install from the included formula [packaging/homebrew/ship-herdr.rb](packaging/homebrew/ship-herdr.rb):

```sh
brew install --formula packaging/homebrew/ship-herdr.rb
```

#### Build From Source

```sh
go build -ldflags "-s -w -X main.version=0.4.0 -X main.commit=$(git rev-parse --short HEAD) -X main.buildDate=$(date -u +%Y-%m-%d)" -o ship ./cmd/ship
./ship
```

</details>

---

## Documentation (Wiki)

Full guides and field-by-field references live in the [**ship-herdr Wiki**](https://github.com/jmmaranan/ship-herdr/wiki):

- [**Configuration**](https://github.com/jmmaranan/ship-herdr/wiki/Configuration) — `config.toml` options, themes, keybindings, `[agent_models]`, and custom `[agents.<key>]` overrides
- [**Squads & Recipes**](https://github.com/jmmaranan/ship-herdr/wiki/Squads-and-Recipes) — Multi-agent Squad tabs, per-pane model picker, `[[recipe]]` templates & `{{task}}`
- [**Agent Board & HERD**](https://github.com/jmmaranan/ship-herdr/wiki/Agent-Board-and-Herd) — HERD inbox triage, Kanban Board, working timers, pins, snooze & notifications
- [**CLI & Doctor**](https://github.com/jmmaranan/ship-herdr/wiki/CLI-and-Doctor) — Live socket CLI (`ship ls`, `tab`, `split`, `do`, `resume`, `resume-emit`, `hook install`), headless fallbacks, `ship doctor --report` & completions
- **Hybrid Agent Resume (`OSC 7577` + Fallback):** Run `ship hook install all` (or `claude` / `antigravity` / `codex` / `pi`; Codex prompts to trust the new hook on next launch, and Pi >= 1.11 emits `OSC 7577` natively while the `pi` extension adds Layer 2 `hc` labels + Layer 1 on older Pi — run `/reload` inside a live `pi` pane to arm immediately) to emit `herdr-core`'s native `OSC 7577` resume reports (plus owner-validated `ship.resume_*` labels). Configure `resume_agents` (`"prompt"` default, `"auto"`, `"off"` — `"auto"` still prompts with the exact command when only label evidence exists), `resume_delay_ms`, and per-agent `[agents.<key>]` `resume_args` / `continue_args` in `config.toml`; interrupted panes show a `↻` badge in SPACES, HERD, pane headers, and `ship ls`, and can be resumed via Agent Board (`R` / Resume chip), Pane Menu (`R` / Resume), HERD row menu (`m`), Command Palette → *Resume interrupted agents*, or `ship resume` / `ship do agent.resume`. Clear stale resume metadata anytime via `ship resume --clear <terminal>` (or `--all`), `ship do agent.resume_clear`, Command Palette → *Clear resume metadata*, or Pane Menu (`C`, shown when pending resume); toggle `--keep` via Pane Menu (`K`).
- [**Remote SSH & Worktrees**](https://github.com/jmmaranan/ship-herdr/wiki/Remote-SSH-and-Worktrees) — Remote `hc` hosts, `ship wt` layouts, `.ship.toml` trust hooks & clipboard image paste

---

## Usage

### Essential Keybindings

> **Default prefix:** `prefix` = `ctrl+b` (rebindable in `config.toml` or via `prefix ?`)

| Keys | Action |
|---|---|
| `prefix space` | Open **SHIP** quick menu (Spaces, Herd, Files, Changes, Agent Board, Queued Inbox, Updates, Report Issue) |
| `prefix ctrl+p` | Fuzzy Command Palette (actions, recipes, themes, layouts) |
| `prefix ?` | Interactive Keybindings & Editor |
| `prefix A` | Quick Agent / Terminal Launcher |
| `prefix g` | Fuzzy Session Navigator (workspaces, panes, live terminals) |
| `prefix w` / `prefix a` | Focus / toggle **Spaces** panel (`toggle_spaces`) or **HERD** agents (`toggle_herd`) |
| `prefix f` / `prefix d` | Focus / toggle **Files** (`toggle_files`) or **Changes** (`toggle_changes`) drawer |
| `prefix ctrl+w` | Open **Git Worktrees** manager |
| `prefix v` / `prefix -` | Split vertical / horizontal |
| `prefix h/j/k/l` | Spatial focus left / down / up / right across tab panes and outer pinned docks (`SPACES`, `HERD`, `FILES`, `CHANGES`) |
| `prefix .` | Open `⋮` menu for the focused terminal pane, tab widget, or outer dock (`t` `+Stack`, `S` `Stack`, `u` `Unstack`, `[`/`]` `Prev`/`Next`) |
| `prefix z` / `prefix Z` | Zoom pane or focused panel group (`SPACES/HERD`, `FILES/CHANGES`) / Zen mode (or tab-bar `⤢`/`⤡`) |
| `prefix [` / `prefix /` | Vim Copy Mode / Search scrollback |
| `prefix i` / `prefix I` / `prefix o` | Toggle **Agent Board View (Kanban)** (`toggle_board`) / **Queued Messages Inbox** (`[✉ N]`) / Jump to latest unread alert |
| `prefix s` | Live Settings & Theme Switcher |
| `prefix q` | Detach (terminals keep running in `herdr-core`) |

<details>
<summary><strong>Full default keybinding reference</strong></summary>

| Keys | Action |
|---|---|
| `prefix c` / `p` / `n` / `1..9` | New / previous / next / jump tab |
| `prefix N` / `W` / `D` | New (browse or create folder) / rename / close workspace |
| `prefix H/J/K/L` | Swap pane left / down / up / right |
| `prefix !` / `prefix M` / `prefix E` | Break pane to new tab / Move pane picker / Cycle BSP layout presets |
| `prefix ]` (or `}`) / `prefix {` | Next / previous tab in focused BSP **Stack** or outer dock (`stack_next` / `stack_prev`) |
| `prefix r` | Interactive pane / dock resize mode |
| `prefix b` | Toggle Broadcast / Sync Panes for the active tab |
| `prefix B` / `prefix O` | Swap panel sides (Left↔Right / Top↔Bottom) / Rotate panel orientation |
| `prefix G` / `S` / `F` | Cycle sidebar grouping (`type`/`agent`/`none`), sort, or attention filter (`!`) |
| `prefix e` | Open focused pane scrollback in `$EDITOR` |
| `prefix V` | Paste clipboard image as file path (local & SSH) |
| `prefix m` / `t` (or `A`) / `:` | Machines / Agent & Template Launcher / Run custom command |
| `prefix *` / `prefix u` / `prefix ctrl+k` / `prefix ctrl+n` | Pin agent / Toggle read-unread / Toggle `--keep` / Rename agent |
| `^l` / `^a` / `^x` / `^w` *(in Launcher)* | Pick agent model / Queue pane in Multi-Agent Squad tab / Pop pane / Save Squad as `[[recipe]]` |
| `z` *(in SPACES / Files / Changes)* | Zoom / unzoom focused panel group full-width on outer docks, or `tab.Zoomed` on tab-tiled widgets |
| `q` *(in PaneWidgets / docks)* | Close tab-tiled `PaneWidget` leaf, or hide outer dock (same as `prefix x`) |
| `m` / `v` *(in outer docks)* | Toggle Split / Tabbed layout (also inside dock `⋮` menu; ignored inside tab-tiled `PaneWidget`s) |
| `z` / `e` *(in HERD / Board)* | Cycle agent snooze (`+15m` / `+1h` / until change) / Toggle settle into shelf |
| `H` / `/` *(in Changes drawer)* | Toggle **Working ↔ History** commit diff viewer / Filter commits |
| `↵` / `d` / `a` / `c` / `x` *(in Queued Inbox)* | Deliver selected / Deliver all for pane / Copy text / Discard queued `ship send` message |

</details>

### CLI & Live Control

Drive a running `ship` TUI from any shell, script, or coding agent (auto-targets `$HC_TERMINAL_ID`, outputs JSON when piped, and falls back headlessly for `ls`, `wt`, and `recipe list`):

```sh
# Inspect & navigate
ship ls
ship status
ship focus t7

# Launch tabs, splits & workspaces (with optional --model, --task, or --widget)
ship tab --no-focus --model opus claude "Audit auth middleware"
ship tab [new] --widget board --no-focus
ship split -v --model gpt-5.4 codex
ship split -v --widget changes --no-focus
ship split --stack --widget files --no-focus
ship ws new ~/code/api --name api

# Git worktrees (alias: ship worktree)
ship wt ls
ship wt new feat/auth --layout sibling claude "Implement OAuth"
ship wt rm feat/auth --delete-branch
ship wt prune

# Workspace layout & multi-agent Squad recipes (supports per-pane model/args/task + {{task}})
ship recipe save fullstack
ship recipe run fullstack --here --task "Implement OAuth refresh" --cwd ~/code/my-app

# Diagnostics & sanitized bug/crash reporting (in-TUI via Command Palette / Ship Menu, or CLI)
ship doctor --report
ship report --preview          # read-only sanitized Markdown bundle (doctor + recent errors + crash)
ship report --troubleshoot     # launch a local coding agent in a private ship-diag-* folder to triage locally
ship report --crash --gh       # inspect and submit a pending crash report via authenticated gh CLI
```

See [**CLI & Doctor**](https://github.com/jmmaranan/ship-herdr/wiki/CLI-and-Doctor) for full flag reference and headless behavior.

<details>
<summary><strong>All CLI flags & subcommands</strong></summary>

```sh
# TUI startup flags
ship --session <name>          # target a specific HC_SESSION
ship --socket <path>           # dial a herdr-core Unix socket directly
ship --control-socket <path>   # override live control socket (or SHIP_CONTROL_SOCKET)
ship --theme tokyo_night       # theme name or "auto" / "omarchy"
ship --layout auto             # auto | desktop | mobile
ship --config ~/.config/ship-herdr/config.toml
ship --skill                   # print the agent skill guide (ship + hc)
ship --version                 # print version and build metadata

# Additional live control subcommands
ship pane break
ship pane move --to 2 -v
ship pane join t7 -h
ship pane stack --target p2
ship pane unstack -v
ship pane layout main-left     # equalize|even-h|even-v|main-left|main-top|tiled|rotate|cycle
ship rename tab "API Logs"     # ws | tab | pane | agent
ship close pane --keep         # pane | tab | ws
ship zoom [--target pane|sidebar|drawer] [on|off|toggle]
ship broadcast [on|off|toggle]
ship sidebar [show|hide|toggle] [--group type|agent|none] [--sort attention|updated|name] [--dir asc|desc] [--attention-only]
ship layout [auto|desktop|mobile]
ship files [open|close|toggle] [--refresh]
ship changes [open|close|toggle] [--history] [--refresh]
ship history [open|close|toggle] [--refresh]
ship panels [rotate|swap|--sidebar-mode ...]
ship send t85 "Review ready"   # managed FIFO queue + human shield (--list, --admit, --discard, --force, --immediate)
ship toast "Build passed"      # --error, --ms N
ship pin t7 [--off]
ship ws pin [target] [--off]
ship unread t7 [--off|--toggle]
ship do pane.split --direction down --focus false
ship commands                  # list all 'ship do' commands offline
ship doctor [--report|--json]  # check hc daemon, socket, config, terminal & agent health
ship report [--crash|--logs|--preview|--copy|--browser|--gh|--edit|--tui|--troubleshoot [--agent <key>]] # build, inspect logs, troubleshoot, copy, or submit sanitized bug/crash report
ship prompt --title "Tag" "Release version?"   # interactive text prompt in TUI
ship pick --title "Env" dev staging prod       # interactive filterable picker in TUI
ship skill install [--target claude|codex|gemini|agy|agents|all] [--force] # install/update ship-herdr agent skill
ship completion bash|zsh|fish
```

</details>

---

## Configuration

Global settings live in `~/.config/ship-herdr/config.toml` (also editable live via `prefix s` and `prefix ?`).

```toml
theme = "auto" # built-in theme name, or "auto" / "omarchy" for live Omarchy sync
dim_inactive_panes = false
graphics = "auto" # "auto" (local panes on Ghostty/Kitty), "all" (also inline t=d on remote SSH panes — note high-FPS remote streams can saturate slow links), or "off"

[worktree]
layout = "sibling" # "sibling" (<parent>/.worktrees) or "dedicated" ($XDG_DATA_HOME)

# Optional per-agent model picker presets (used by ^l Model in Launcher)
[agent_models]
claude = ["opus", "sonnet", "haiku"]
codex = ["gpt-5.4", "o3"]

# Optional custom coding agents or overrides for built-in CLI flags (no Go rebuild needed)
[agents.mybot]
name = "MyBot"
run = ["mybot", "--interactive"]
model_flag = "--model"
models = ["fast", "deep"]
```

- Full `config.toml` & `[agents.<key>]` reference: [**Configuration**](https://github.com/jmmaranan/ship-herdr/wiki/Configuration)
- **Core widget restore & `[keys]`:** Closed core widgets (`Spaces`, `Herd`, `Files`, `Changes`, `Board`) remain a click away via the `SHIP` quick menu (hotkeys `2–6`, showing open / focused state) and the Command Palette. Remap them via `toggle_spaces`, `toggle_herd`, `toggle_files`, `toggle_changes`, `toggle_board`, and `pane_menu` (`prefix .`) in `[keys]` (legacy `0.3.x` names `workspace_picker`, `focus_herd`, `open_board`, and `open_notifications` migrate automatically without conflicts; custom non-prefix direct bindings also fire inside focused docks except during drawer filter input, returning focus cleanly to the terminal).
- **Widget panes, stacks & recipes:** Embed `spaces`, `herd`, `files`, `changes`, or `board` as native BSP leaves via `ship tab [new] --widget <kind>`, `ship split --widget <kind>`, the Launcher, or `widget = "<kind>"` in `[[recipe]]` panes (mutually exclusive with `agent`/`command`). Group panes into tabbed **Stack** tiles via `ship split --stack`, `ship pane stack [--target ID] [--focus|--no-focus]`, `ship pane unstack [-v|-h] [--focus|--no-focus]`, the Pane Menu (`prefix .`), or `split = "stack"` (aliases `"s"`, `"tab"`) in `[[recipe]]` panes. Set `SHIP_DOC_NAME=<name>` (default `"ship-herdr"`) to isolate layout persistence when running a separate build alongside `v0.3.x` (non-stacked layouts save as `SchemaVersion: 1`; stacked layouts save as `SchemaVersion: 2`, which `v0.3.x` safely ignores and regroups by `herdr-core` labels).
- **Error logs & crash recovery:** Pre-scrubbed diagnostic logs (`errors.jsonl`) and crash traces (`last-crash.md`) are stored locally under `$XDG_STATE_HOME/ship-herdr/logs/` (override with `SHIP_LOG_DIR`, `0700`/`0600`). On the next launch after a panic, `ship` opens the interactive **Report Issue** modal (also available anytime via Command Palette `Report Issue`, Ship Menu `r`, `ship do app.report_issue`, or `ship report`) so you can inspect, edit in `$EDITOR`, copy, open a pre-filled GitHub issue form, submit via your authenticated `gh` CLI (with confirmation), or press **`t`** (`ship report --troubleshoot [--agent <key>]`) to launch a local-only coding agent inside a private `0700` `ship-diag-*` folder for Phase 1 local triage before drafting any issue. No background telemetry is ever sent automatically.
- **Mouse forwarding:** When a pane app enables mouse tracking (`?9`/`?1000`/`?1002`/`?1003` with X10, UTF-8 `?1005`, SGR `?1006`, URXVT `?1015`, or SGR-Pixels `?1016`, e.g. `terminal-browser`, `nvim`, `htop`), clicks, drags, wheel, hover, and non-link `Ctrl+Click` are forwarded to the app; `Ctrl+Click` / `Alt+Click` on URLs, OSC 8 links, and `file:line` refs still open in `ship`, **`Shift+Click` / `Shift+Drag`** bypasses forwarding to select text, and **`Shift+Wheel`** on non-fullscreen panes scrolls `ship`'s pane scrollback.
- Multi-pane `[[recipe]]` & Squad templates: [**Squads & Recipes**](https://github.com/jmmaranan/ship-herdr/wiki/Squads-and-Recipes)
- Per-repository `.ship.toml` worktree hooks (`copy_files`, `setup_cmd`; local `.ship.toml` must live inside the repo — symlinks pointing outside are ignored): [**Remote SSH & Worktrees**](https://github.com/jmmaranan/ship-herdr/wiki/Remote-SSH-and-Worktrees)

---

## Shell Completions

`ship completion` provides dynamic completions for `bash`, `zsh`, and `fish` (subcommands, flags, `ship do` commands, live pane/terminal targets, and saved recipes):

```sh
# Bash
source <(ship completion bash)

# Zsh (with compinit enabled)
ship completion zsh > "${fpath[1]}/_ship"

# Fish
ship completion fish > ~/.config/fish/completions/ship.fish
```

---

## Development & Testing

```sh
# Run static checks and race-enabled test suite across all packages
go vet ./...
go test -race ./...
```

Live integration tests automatically spin up an isolated scratch `HC_SESSION` under `/tmp` and tear it down cleanly on exit without touching your running `hc` session.

### Project Layout

```text
cmd/ship/            CLI entrypoint & version metadata
internal/app/        Event loop, mouse/keyboard input, modals, drawers, worktrees
internal/cli/        Live control CLI subcommands, headless fallbacks, completions
internal/config/     TOML config, keymaps, themes, Omarchy sync, worktree trust store
internal/control/    Per-session Unix domain socket RPC server & client
internal/diag/       Pre-scrubbed local error ring buffer, crash guard & report bundles
internal/hc/         Framed herdr-core protocol client (local & SSH)
internal/layout/     BSP tiling tree & split geometry
internal/programs/   Agent/tool detection, icons & telling-title heuristics
internal/state/      Application, workspace, tab, pane & notification state
internal/ui/         tcell/v2 renderer, Material 3 tokens, drawers & anchored popovers
internal/update/     Non-blocking GitHub release check & install-method detection
internal/vt/         charm.land/cvt wrapper, scrollback, search & link detection
internal/workspace/  Local/SSH file tree, git status/diffs & git worktree operations
```

---

## License

MIT — see [LICENSE](LICENSE).
