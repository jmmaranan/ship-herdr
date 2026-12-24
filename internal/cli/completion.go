package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/control"
)

const completionUsage = `usage: ship completion <bash|zsh|fish>

Generate shell completion scripts for ship.

Examples:
  # Bash (add to ~/.bashrc or /usr/share/bash-completion/completions/ship):
  source <(ship completion bash)

  # Zsh (place in a directory on $fpath as _ship):
  ship completion zsh > "${fpath[1]}/_ship"

  # Fish:
  ship completion fish > ~/.config/fish/completions/ship.fish`

func runCompletion(args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, _ = extractCommonFlags(args, opts)
	if hasHelpFlag(args) {
		fmt.Fprintln(stdout, completionUsage)
		return 0
	}
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: ship completion <bash|zsh|fish>")
		return 2
	}
	if len(args) > 1 {
		fmt.Fprintf(stderr, "ship completion: unexpected argument %q\n", args[1])
		return 2
	}
	script, err := GenerateCompletion(args[0])
	if err != nil {
		fmt.Fprintf(stderr, "ship completion: %v\n", err)
		return 2
	}
	_, _ = io.WriteString(stdout, script)
	return 0
}

// GenerateCompletion renders an idiomatic shell completion script for bash, zsh, or fish.
func GenerateCompletion(shell string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(shell)) {
	case "bash":
		return bashCompletionScript(), nil
	case "zsh":
		return zshCompletionScript(), nil
	case "fish":
		return fishCompletionScript(), nil
	default:
		return "", fmt.Errorf("unsupported shell %q (want bash, zsh, or fish)", shell)
	}
}

func completionDoCommands() []string {
	specs := control.BuiltinCommands()
	out := make([]string, 0, len(specs))
	for _, s := range specs {
		out = append(out, s.Name)
	}
	return out
}

func completionThemes() string {
	return strings.Join(config.BuiltinThemes, " ")
}

func bashCompletionScript() string {
	doCmds := strings.Join(completionDoCommands(), " ")
	themes := completionThemes()
	return fmt.Sprintf(`# bash completion for ship (ship-herdr)
# Load with: source <(ship completion bash)

_ship_dynamic_recipes() {
  ship recipe list --text 2>/dev/null | awk '!/^no recipes / && NF {print $1}'
}

_ship_dynamic_targets() {
  ship ls --text 2>/dev/null | awk '
    /^[[:space:]]*[› ]*p[0-9]+[[:space:]]+t[0-9a-z]+/ {
      for (i = 1; i <= NF; i++) {
        if ($i ~ /^(p[0-9]+|t[0-9a-z]+)$/) print $i
      }
    }
    /^[[:space:]]*└[[:space:]]+t[0-9a-z]+/ { print $2 }
  '
}

_ship_dynamic_do_commands() {
  local cmds
  cmds="$(ship commands --text 2>/dev/null | awk '/^[a-z]+\.[a-z_]+/ {print $1}')"
  if [[ -n "$cmds" ]]; then
    printf '%%s\n' "$cmds"
  else
    printf '%%s\n' %s
  fi
}

_ship_completions() {
  local cur prev words cword
  cur="${COMP_WORDS[COMP_CWORD]}"
  prev=""
  if (( COMP_CWORD > 0 )); then
    prev="${COMP_WORDS[COMP_CWORD-1]}"
  fi

  local global_flags="--session --socket --control-socket --hc --config --theme --layout --json --text --nested --takeover --skill --version --help"
  local subcommands="ls status tab split ws workspace wt worktree focus rename close zoom broadcast sidebar layout files changes diff history drawer panels recipe pane send toast pin unread prompt pick skill hook resume resume-emit do commands completion doctor report update help"
  local agents="claude codex gemini opencode pi agy cursor copilot amp aider"
  local themes="%s"

  # Complete values for flags taking arguments anywhere on the line.
  case "$prev" in
    --theme)
      COMPREPLY=( $(compgen -W "$themes" -- "$cur") )
      return 0
      ;;
    --layout)
      COMPREPLY=( $(compgen -W "auto desktop mobile" -- "$cur") )
      return 0
      ;;
    --group)
      COMPREPLY=( $(compgen -W "type agent none" -- "$cur") )
      return 0
      ;;
    --sort)
      COMPREPLY=( $(compgen -W "attention updated name" -- "$cur") )
      return 0
      ;;
    --dir)
      COMPREPLY=( $(compgen -W "asc desc" -- "$cur") )
      return 0
      ;;
    --orientation|-o)
      COMPREPLY=( $(compgen -W "auto horizontal vertical cycle" -- "$cur") )
      return 0
      ;;
    --sidebar-mode|--drawer-mode)
      COMPREPLY=( $(compgen -W "split tabbed toggle" -- "$cur") )
      return 0
      ;;
    --cwd|--folder)
      COMPREPLY=( $(compgen -d -- "$cur") )
      return 0
      ;;
    --config|--socket|--control-socket|--hc)
      COMPREPLY=( $(compgen -f -- "$cur") )
      return 0
      ;;
    --pane|-p)
      COMPREPLY=( $(compgen -W "$(_ship_dynamic_targets)" -- "$cur") )
      return 0
      ;;
  esac

  # Identify the first non-flag subcommand token.
  local sub="" sub_idx=0 i=1
  while (( i < COMP_CWORD )); do
    case "${COMP_WORDS[i]}" in
      --session|--socket|--control-socket|--hc|--config|--theme|--layout)
        (( i += 2 ))
        continue
        ;;
      -*)
        (( i++ ))
        continue
        ;;
      *)
        sub="${COMP_WORDS[i]}"
        sub_idx=$i
        break
        ;;
    esac
  done

  if [[ -z "$sub" ]]; then
    if [[ "$cur" == -* ]]; then
      COMPREPLY=( $(compgen -W "$global_flags" -- "$cur") )
    else
      COMPREPLY=( $(compgen -W "$subcommands" -- "$cur") )
    fi
    return 0
  fi

  local arg_pos=$(( COMP_CWORD - sub_idx ))

  case "$sub" in
    ls|status|commands)
      COMPREPLY=( $(compgen -W "--json --text --session --socket --control-socket --help" -- "$cur") )
      ;;
    tab)
      if [[ "$prev" == "--widget" ]]; then
        COMPREPLY=( $(compgen -W "spaces herd files changes board" -- "$cur") )
      elif [[ "$cur" == -* ]]; then
        COMPREPLY=( $(compgen -W "--name -n --ws --space --cwd --folder --widget --model --task --raw --no-focus --focus --json --help" -- "$cur") )
      else
        COMPREPLY=( $(compgen -W "$agents" -- "$cur") )
      fi
      ;;
    split)
      if [[ "$prev" == "--widget" ]]; then
        COMPREPLY=( $(compgen -W "spaces herd files changes board" -- "$cur") )
      elif [[ "$cur" == -* ]]; then
        COMPREPLY=( $(compgen -W "-v -h --vertical --horizontal --stack --right --down --pane -p --cwd --folder --widget --model --task --raw --no-focus --focus --json --help" -- "$cur") )
      else
        COMPREPLY=( $(compgen -W "$agents" -- "$cur") )
      fi
      ;;
    ws|workspace)
      if (( arg_pos == 1 )); then
        COMPREPLY=( $(compgen -W "new select rename pin close --help" -- "$cur") )
      else
        case "${COMP_WORDS[sub_idx+1]}" in
          new)
            if [[ "$cur" == -* ]]; then
              COMPREPLY=( $(compgen -W "--name -n --on --machine --tab --cwd --folder --model --task --raw --no-focus --focus --json --help" -- "$cur") )
            else
              COMPREPLY=( $(compgen -d -- "$cur") )
            fi
            ;;
          pin)
            COMPREPLY=( $(compgen -W "--off --unpin --help" -- "$cur") )
            ;;
          close)
            COMPREPLY=( $(compgen -W "--keep --help" -- "$cur") )
            ;;
          *)
            COMPREPLY=( $(compgen -W "--help" -- "$cur") )
            ;;
        esac
      fi
      ;;
    focus)
      if [[ "$cur" == -* ]]; then
        COMPREPLY=( $(compgen -W "--json --help" -- "$cur") )
      else
        COMPREPLY=( $(compgen -W "next prev alert $(_ship_dynamic_targets)" -- "$cur") )
      fi
      ;;
    rename)
      if (( arg_pos == 1 )); then
        COMPREPLY=( $(compgen -W "ws tab pane agent --help" -- "$cur") )
      elif [[ "$cur" == -* ]]; then
        COMPREPLY=( $(compgen -W "--help" -- "$cur") )
      fi
      ;;
    close)
      if [[ "$cur" == -* ]]; then
        COMPREPLY=( $(compgen -W "--keep --json --help" -- "$cur") )
      elif (( arg_pos == 1 )); then
        COMPREPLY=( $(compgen -W "pane tab ws $(_ship_dynamic_targets)" -- "$cur") )
      else
        COMPREPLY=( $(compgen -W "$(_ship_dynamic_targets)" -- "$cur") )
      fi
      ;;
    zoom)
      if [[ "$prev" == "--target" ]]; then
        COMPREPLY=( $(compgen -W "pane sidebar drawer" -- "$cur") )
      elif [[ "$cur" == -* ]]; then
        COMPREPLY=( $(compgen -W "--target --json --help" -- "$cur") )
      else
        COMPREPLY=( $(compgen -W "on off toggle" -- "$cur") )
      fi
      ;;
    broadcast)
      if [[ "$cur" == -* ]]; then
        COMPREPLY=( $(compgen -W "--json --help" -- "$cur") )
      else
        COMPREPLY=( $(compgen -W "on off toggle" -- "$cur") )
      fi
      ;;
    sidebar)
      if [[ "$cur" == -* ]]; then
        COMPREPLY=( $(compgen -W "--group --sort --dir --attention-only --json --help" -- "$cur") )
      else
        COMPREPLY=( $(compgen -W "show hide toggle" -- "$cur") )
      fi
      ;;
    layout)
      if [[ "$cur" == -* ]]; then
        COMPREPLY=( $(compgen -W "--json --help" -- "$cur") )
      else
        COMPREPLY=( $(compgen -W "auto desktop mobile" -- "$cur") )
      fi
      ;;
    files|changes|diff|history)
      if [[ "$cur" == -* ]]; then
        COMPREPLY=( $(compgen -W "--refresh -r --history --width -w --open --close --toggle --json --help" -- "$cur") )
      else
        COMPREPLY=( $(compgen -W "open close toggle" -- "$cur") )
      fi
      ;;
    drawer)
      if [[ "$cur" == -* ]]; then
        COMPREPLY=( $(compgen -W "--refresh -r --history --width -w --open --close --toggle --json --help" -- "$cur") )
      else
        COMPREPLY=( $(compgen -W "files changes history open close toggle" -- "$cur") )
      fi
      ;;
    panels)
      if [[ "$cur" == -* ]]; then
        COMPREPLY=( $(compgen -W "--rotate -r --orientation -o --swap -s --sidebar-mode --drawer-mode --json --help" -- "$cur") )
      else
        COMPREPLY=( $(compgen -W "rotate swap auto horizontal vertical" -- "$cur") )
      fi
      ;;
    wt|worktree)
      if (( arg_pos == 1 )); then
        COMPREPLY=( $(compgen -W "ls new rm prune --help" -- "$cur") )
      else
        case "${COMP_WORDS[sub_idx+1]}" in
          new|add|create)
            COMPREPLY=( $(compgen -W "--layout --path --base --name --recipe --copy --no-setup --trust-hooks --no-focus --raw --task --dir --on --json --help" -- "$cur") )
            ;;
          rm|remove|delete)
            COMPREPLY=( $(compgen -W "--delete-branch --keep-branch --force --keep --dir --on --json --help" -- "$cur") )
            ;;
          prune)
            COMPREPLY=( $(compgen -W "--dry-run --close-orphans --dir --on --json --help" -- "$cur") )
            ;;
          *)
            COMPREPLY=( $(compgen -W "--dir --on --no-status --json --text --help" -- "$cur") )
            ;;
        esac
      fi
      ;;
    recipe)
      if (( arg_pos == 1 )); then
        COMPREPLY=( $(compgen -W "list run save --help" -- "$cur") )
      else
        case "${COMP_WORDS[sub_idx+1]}" in
          run|launch)
            if [[ "$cur" == -* ]]; then
              COMPREPLY=( $(compgen -W "--cwd --folder --machine --on --task -t --here --json --help" -- "$cur") )
            else
              COMPREPLY=( $(compgen -W "$(_ship_dynamic_recipes)" -- "$cur") )
            fi
            ;;
          save|capture)
            COMPREPLY=( $(compgen -W "--desc --description -d --json --help" -- "$cur") )
            ;;
          *)
            COMPREPLY=( $(compgen -W "--json --text --help" -- "$cur") )
            ;;
        esac
      fi
      ;;
    pane)
      if (( arg_pos == 1 )); then
        COMPREPLY=( $(compgen -W "break move join stack unstack layout --help" -- "$cur") )
      else
        case "${COMP_WORDS[sub_idx+1]}" in
          layout)
            if [[ "$cur" == -* ]]; then
              COMPREPLY=( $(compgen -W "--json --help" -- "$cur") )
            else
              COMPREPLY=( $(compgen -W "equalize even-horizontal even-vertical main-left main-top tiled rotate-splits cycle" -- "$cur") )
            fi
            ;;
          move)
            if [[ "$cur" == -* ]]; then
              COMPREPLY=( $(compgen -W "--to --space --ws --tab -v -h --vertical --horizontal --new-tab --json --help" -- "$cur") )
            else
              COMPREPLY=( $(compgen -W "$(_ship_dynamic_targets)" -- "$cur") )
            fi
            ;;
          join)
            if [[ "$cur" == -* ]]; then
              COMPREPLY=( $(compgen -W "-v -h --vertical --horizontal --json --help" -- "$cur") )
            else
              COMPREPLY=( $(compgen -W "$(_ship_dynamic_targets)" -- "$cur") )
            fi
            ;;
          stack)
            if [[ "$cur" == -* ]]; then
              COMPREPLY=( $(compgen -W "--pane --target --focus --no-focus --json --help" -- "$cur") )
            else
              COMPREPLY=( $(compgen -W "$(_ship_dynamic_targets)" -- "$cur") )
            fi
            ;;
          unstack)
            if [[ "$cur" == -* ]]; then
              COMPREPLY=( $(compgen -W "--pane -v -h --vertical --horizontal --focus --no-focus --json --help" -- "$cur") )
            else
              COMPREPLY=( $(compgen -W "$(_ship_dynamic_targets)" -- "$cur") )
            fi
            ;;
          break)
            if [[ "$cur" == -* ]]; then
              COMPREPLY=( $(compgen -W "--json --help" -- "$cur") )
            else
              COMPREPLY=( $(compgen -W "$(_ship_dynamic_targets)" -- "$cur") )
            fi
            ;;
        esac
      fi
      ;;
    send)
      if [[ "$cur" == -* ]]; then
        COMPREPLY=( $(compgen -W "--force -f --immediate --list -l --admit --discard --id --all --json --help" -- "$cur") )
      else
        COMPREPLY=( $(compgen -W "$(_ship_dynamic_targets)" -- "$cur") )
      fi
      ;;
    toast)
      COMPREPLY=( $(compgen -W "--error -e --ms --json --help" -- "$cur") )
      ;;
    pin)
      if [[ "$cur" == -* ]]; then
        COMPREPLY=( $(compgen -W "--off --unpin --json --help" -- "$cur") )
      else
        COMPREPLY=( $(compgen -W "$(_ship_dynamic_targets)" -- "$cur") )
      fi
      ;;
    unread)
      if [[ "$cur" == -* ]]; then
        COMPREPLY=( $(compgen -W "--off --read --toggle --json --help" -- "$cur") )
      else
        COMPREPLY=( $(compgen -W "$(_ship_dynamic_targets)" -- "$cur") )
      fi
      ;;
    do)
      if (( arg_pos == 1 )); then
        COMPREPLY=( $(compgen -W "$(_ship_dynamic_do_commands)" -- "$cur") )
      else
        COMPREPLY=( $(compgen -W "--json --help" -- "$cur") )
      fi
      ;;
    completion)
      if [[ "$cur" == -* ]]; then
        COMPREPLY=( $(compgen -W "--help" -- "$cur") )
      else
        COMPREPLY=( $(compgen -W "bash zsh fish" -- "$cur") )
      fi
      ;;
    doctor)
      COMPREPLY=( $(compgen -W "--report --json --text --help" -- "$cur") )
      ;;
    report)
      if [[ "$prev" == "--agent" ]]; then
        COMPREPLY=( $(compgen -W "claude codex gemini agy opencode copilot" -- "$cur") )
      else
        COMPREPLY=( $(compgen -W "--crash --logs --preview --copy --browser --gh --edit --title --tui --troubleshoot --agent --yes -y --json --help" -- "$cur") )
      fi
      ;;
    prompt)
      COMPREPLY=( $(compgen -W "--title --default --timeout --json --text --help" -- "$cur") )
      ;;
    pick)
      COMPREPLY=( $(compgen -W "--title --prompt --timeout --json --text --help" -- "$cur") )
      ;;
    skill)
      if [[ $cword -eq 2 ]]; then
        COMPREPLY=( $(compgen -W "install print path --help" -- "$cur") )
      elif [[ "$prev" == "--target" ]]; then
        COMPREPLY=( $(compgen -W "claude codex gemini agy agents all" -- "$cur") )
      else
        COMPREPLY=( $(compgen -W "--target --dir --force -f --dry-run --json --text --help" -- "$cur") )
      fi
      ;;
    hook)
      if (( arg_pos == 1 )); then
        COMPREPLY=( $(compgen -W "install uninstall status --help" -- "$cur") )
      elif [[ "$prev" == "--settings" ]]; then
        COMPREPLY=( $(compgen -f -- "$cur") )
      elif [[ "$cur" == -* ]]; then
        COMPREPLY=( $(compgen -W "--dry-run --settings --json --text --help" -- "$cur") )
      else
        COMPREPLY=( $(compgen -W "claude antigravity agy codex pi all" -- "$cur") )
      fi
      ;;
    resume)
      if [[ "$cur" == -* ]]; then
        COMPREPLY=( $(compgen -W "--clear --all --json --text --help" -- "$cur") )
      else
        COMPREPLY=( $(compgen -W "$(_ship_dynamic_targets)" -- "$cur") )
      fi
      ;;
    resume-emit)
      if [[ "$prev" == "--cwd" ]]; then
        COMPREPLY=( $(compgen -d -- "$cur") )
      elif [[ "$prev" == "--tty" ]]; then
        COMPREPLY=( $(compgen -f -- "$cur") )
      elif [[ "$prev" == "--agent" ]]; then
        COMPREPLY=( $(compgen -W "claude antigravity agy codex gemini pi" -- "$cur") )
      else
        COMPREPLY=( $(compgen -W "--pid --cwd --agent --session --from-claude-hook --from-agy-hook --from-codex-hook --from-pi-hook --clear --tty --json --text --help" -- "$cur") )
      fi
      ;;
    update)
      COMPREPLY=( $(compgen -W "--check --dry-run --version -v --force -f --json --text --help" -- "$cur") )
      ;;
  esac
}

complete -F _ship_completions ship
`, doCmds, themes)
}

func zshCompletionScript() string {
	doCmds := completionDoCommands()
	doPairs := make([]string, 0, len(doCmds))
	for _, c := range control.BuiltinCommands() {
		desc := strings.ReplaceAll(c.Description, "'", "'\\''")
		desc = strings.ReplaceAll(desc, ":", "\\:")
		doPairs = append(doPairs, fmt.Sprintf("'%s:%s'", c.Name, desc))
	}
	themes := completionThemes()
	return fmt.Sprintf(`#compdef ship
# zsh completion for ship (ship-herdr)
# Install into $fpath as _ship, e.g.: ship completion zsh > "${fpath[1]}/_ship"

_ship_recipes() {
  local -a recipes
  recipes=(${(f)"$(ship recipe list --text 2>/dev/null | awk '!/^no recipes / && NF {print $1}')"})
  if (( ${#recipes[@]} > 0 )); then
    _describe -t recipes 'recipe' recipes
  fi
}

_ship_targets() {
  local -a targets
  targets=(${(f)"$(ship ls --text 2>/dev/null | awk '
    /^[[:space:]]*[› ]*p[0-9]+[[:space:]]+t[0-9a-z]+/ {
      for (i = 1; i <= NF; i++) {
        if ($i ~ /^(p[0-9]+|t[0-9a-z]+)$/) print $i
      }
    }
    /^[[:space:]]*└[[:space:]]+t[0-9a-z]+/ { print $2 }
  ')"})
  if (( ${#targets[@]} > 0 )); then
    _describe -t targets 'pane or terminal' targets
  fi
}

_ship_agents() {
  local -a agents
  agents=(
    'claude:Claude Code'
    'codex:OpenAI Codex'
    'gemini:Gemini CLI'
    'opencode:OpenCode'
    'pi:Pi coding agent'
    'agy:Antigravity CLI'
    'cursor:Cursor Agent'
    'copilot:GitHub Copilot CLI'
    'amp:Amp'
    'aider:Aider'
  )
  _describe -t agents 'agent' agents
}

_ship() {
  local context state state_descr line
  typeset -A opt_args

  local -a subcommands
  subcommands=(
    'ls:List workspaces, tabs, panes, and agents'
    'status:Show live TUI focus, mode, and hc connection status'
    'tab:Open a new tab in the active or target workspace'
    'split:Split a pane vertically or horizontally'
    'ws:Manage workspaces (new, select, rename, pin, close)'
    'workspace:Alias for ws'
    'focus:Focus a pane, terminal, workspace, tab, or alert'
    'rename:Rename a workspace, tab, pane, or agent'
    'close:Close a pane, tab, or workspace'
    'zoom:Zoom or unzoom the active pane'
    'broadcast:Toggle or set per-tab sync input across visible splits'
    'sidebar:Control sidebar visibility, grouping, sorting, and filter'
    'layout:Set or cycle responsive layout mode (auto, desktop, mobile)'
    'files:Toggle or refresh the Files & Changes panel'
    'changes:Open or focus the Changes section in the panel'
    'diff:Alias for changes'
    'history:Open or focus Git History in the Changes panel'
    'drawer:Control the Files & Changes panel'
    'panels:Rotate, swap, or switch split/tabbed panel modes'
    'recipe:List, launch, or capture workspace layout recipes'
    'wt:Manage git worktrees'
    'worktree:Manage git worktrees'
    'pane:Break, move, join panes or apply BSP layout presets'
    'send:Send a message through ship managed FIFO queue and human shield'
    'toast:Show a floating toast banner in the TUI'
    'pin:Pin or unpin an agent (herdr.pinned)'
    'unread:Mark or toggle an agent unread state'
    'do:Execute any ship control command'
    'commands:List all ship do commands offline'
    'completion:Generate shell completion scripts (bash, zsh, fish)'
    'doctor:Check hc daemon, socket, config, terminal and agent health'
    'report:Build, preview, copy, or submit a sanitized bug or crash report'
    'prompt:Prompt the user for text input via TUI modal'
    'pick:Present a filterable picker modal and return the selected item'
    'skill:Install, print, or locate the ship runtime agent skill'
    'hook:Install, uninstall, or inspect agent session-resume hooks'
    'resume:Resume interrupted coding agent(s) after a restart'
    'resume-emit:Emit OSC 7577 resume report and session labels'
    'update:Check for or install ship-herdr updates'
    'help:Show CLI usage and help'
  )

  _arguments -C \
    '--session[Target HC_SESSION]:session:' \
    '--socket[Direct path to herdr-core Unix socket]:socket:_files' \
    '--control-socket[Override ship live control Unix socket]:socket:_files' \
    '--hc[Path to hc executable]:binary:_files' \
    '--config[Path to config.toml]:config:_files' \
    '--theme[Override UI theme]:theme:(%s)' \
    '--layout[Override responsive layout mode]:mode:(auto desktop mobile)' \
    '--json[Force JSON output on TTY]' \
    '--text[Force human-readable text output]' \
    '--nested[Allow launching TUI inside an existing ship pane]' \
    '--skill[Print the agent skill guide and exit]' \
    '--version[Print version and exit]' \
    '(-h --help)'{-h,--help}'[Show help and exit]' \
    '1:command:->cmd' \
    '*::arg:->args'

  case "$state" in
    cmd)
      _describe -t commands 'ship command' subcommands
      ;;
    args)
      case "$line[1]" in
        ls|status|commands)
          _arguments '--json[Force JSON output]' '--text[Force text output]' '(-h --help)'{-h,--help}'[Show help]'
          ;;
        tab)
          _arguments \
            '(-n --name)'{-n,--name}'[Explicit tab name]:name:' \
            '(--ws --space)'{--ws,--space}'[Target workspace]:workspace:' \
            '(--cwd --folder)'{--cwd,--folder}'[Working directory]:dir:_directories' \
            '--widget[Open a native widget pane]:widget:(spaces herd files changes board)' \
            '--model[Model ID for launched agent]:model:' \
            '--task[Initial prompt for launched agent]:prompt:' \
            '--raw[Run command without agent wrapper]' \
            '--no-focus[Keep current focus]' \
            '--focus[Focus new tab]' \
            '--json[Force JSON output]' \
            '(-h --help)'{-h,--help}'[Show help]' \
            '*:agent or command:_ship_agents'
          ;;
        split)
          _arguments \
            '(-v --vertical --right)'{-v,--vertical,--right}'[Split vertically (side-by-side)]' \
            '(-h --horizontal --down)'{-h,--horizontal,--down}'[Split horizontally (stacked)]' \
            '--stack[Add as a mini-tab inside the target tile stack]' \
            '(-p --pane)'{-p,--pane}'[Target pane or terminal]:target:_ship_targets' \
            '(--cwd --folder)'{--cwd,--folder}'[Working directory]:dir:_directories' \
            '--widget[Open a native widget pane]:widget:(spaces herd files changes board)' \
            '--model[Model ID for launched agent]:model:' \
            '--task[Initial prompt for launched agent]:prompt:' \
            '--raw[Run command without agent wrapper]' \
            '--no-focus[Keep current focus]' \
            '--focus[Focus new split]' \
            '--json[Force JSON output]' \
            '--help[Show help]' \
            '*:agent or command:_ship_agents'
          ;;
        ws|workspace)
          local -a ws_cmds
          ws_cmds=('new:Create a new workspace' 'select:Switch workspace' 'rename:Rename workspace' 'pin:Pin or unpin workspace' 'close:Close workspace')
          if (( CURRENT == 2 )); then
            _describe -t ws-commands 'workspace action' ws_cmds
          else
            case "$words[2]" in
              new)
                _arguments \
                  '(-n --name)'{-n,--name}'[Workspace name]:name:' \
                  '(--on --machine)'{--on,--machine}'[Remote machine]:machine:' \
                  '--tab[First tab name]:name:' \
                  '(--cwd --folder)'{--cwd,--folder}'[Working directory]:dir:_directories' \
                  '--model[Model ID for launched agent]:model:' \
                  '--task[Initial prompt]:prompt:' \
                  '--raw[Unwrapped command]' \
                  '--no-focus[Keep current focus]' \
                  '--json[Force JSON output]' \
                  '(-h --help)'{-h,--help}'[Show help]' \
                  '1:directory:_directories'
                ;;
              pin)
                _arguments '(--off --unpin)'{--off,--unpin}'[Unpin workspace]' '(-h --help)'{-h,--help}'[Show help]'
                ;;
              close)
                _arguments '--keep[Leave terminals running in hc]' '(-h --help)'{-h,--help}'[Show help]'
                ;;
            esac
          fi
          ;;
        focus)
          local -a specials
          specials=('next:Next agent' 'prev:Previous agent' 'alert:Latest unread alert')
          _alternative \
            'specials:special target:_describe -t specials "special" specials' \
            'targets:pane or terminal:_ship_targets'
          ;;
        rename)
          if (( CURRENT == 2 )); then
            _values 'target kind' ws tab pane agent
          fi
          ;;
        close)
          _arguments '--keep[Leave terminals running in hc]' '(-h --help)'{-h,--help}'[Show help]' \
            '1:kind or target:(pane tab ws)' '*:target:_ship_targets'
          ;;
        zoom)
          _arguments \
            '--target[Zoom target (pane, sidebar, or drawer)]:target:(pane sidebar drawer)' \
            '--json[Force JSON output]' \
            '(-h --help)'{-h,--help}'[Show help]' \
            '1:mode:(on off toggle)'
          ;;
        broadcast)
          _arguments '(-h --help)'{-h,--help}'[Show help]' '1:mode:(on off toggle)'
          ;;
        sidebar)
          _arguments \
            '--group[Sidebar grouping]:group:(type agent none)' \
            '--sort[Sidebar sort mode]:sort:(attention updated name)' \
            '--dir[Sort direction]:dir:(asc desc)' \
            '--attention-only[Show only agents needing attention]' \
            '--json[Force JSON output]' \
            '(-h --help)'{-h,--help}'[Show help]' \
            '1:mode:(show hide toggle)'
          ;;
        layout)
          _arguments '(-h --help)'{-h,--help}'[Show help]' '1:mode:(auto desktop mobile)'
          ;;
        files|changes|diff|history|drawer)
          _arguments \
            '(-r --refresh)'{-r,--refresh}'[Force reload files and git status]' \
            '--history[Show Git History sub-mode inside Changes]' \
            '(-w --width)'{-w,--width}'[Panel width (28..120)]:width:' \
            '--open[Open panel]' '--close[Close panel]' '--toggle[Toggle panel]' \
            '--json[Force JSON output]' \
            '(-h --help)'{-h,--help}'[Show help]' \
            '*:mode:(files changes history open close toggle)'
          ;;
        panels)
          _arguments \
            '(-r --rotate)'{-r,--rotate}'[Cycle panel orientation]' \
            '(-o --orientation)'{-o,--orientation}'[Panel orientation]:orientation:(auto horizontal vertical cycle)' \
            '(-s --swap)'{-s,--swap}'[Swap panel sides]' \
            '--sidebar-mode[SPACES/HERD panel mode]:mode:(split tabbed toggle)' \
            '--drawer-mode[FILES/CHANGES panel mode]:mode:(split tabbed toggle)' \
            '--json[Force JSON output]' \
            '(-h --help)'{-h,--help}'[Show help]' \
            '*:action:(rotate swap auto horizontal vertical)'
          ;;
        wt|worktree)
          local -a wt_cmds
          wt_cmds=('ls:List git worktrees' 'new:Create a worktree and open a workspace' 'rm:Close workspace and remove worktree' 'prune:Prune stale worktrees')
          if (( CURRENT == 2 )); then
            _describe -t worktree-commands 'worktree action' wt_cmds
          else
            case "$words[2]" in
              new|add|create)
                _arguments \
                  '--layout[Path layout]:layout:(sibling dedicated)' \
                  '--path[Explicit destination dir]:dir:_directories' \
                  '--base[Base branch or ref]:ref:' \
                  '--name[Workspace display name]:name:' \
                  '--recipe[Saved recipe to launch]:recipe:_ship_recipes' \
                  '*--copy[Relative file to copy from main repo]:file:' \
                  '--no-setup[Skip setup_cmd hook]' \
                  '--trust-hooks[Trust .ship.toml setup_cmd for this repo]' \
                  '--no-focus[Do not switch focus]' \
                  '--raw[Run command unwrapped]' \
                  '--task[Initial agent prompt]:prompt:' \
                  '--dir[Source repository directory]:dir:_directories' \
                  '--on[Remote machine]:machine:' \
                  '--json[Force JSON output]' \
                  '(-h --help)'{-h,--help}'[Show help]'
                ;;
              rm|remove|delete)
                _arguments \
                  '--delete-branch[Delete local branch after removing worktree]' \
                  '--keep-branch[Keep local branch]' \
                  '(-f --force)'{-f,--force}'[Force removal even if dirty]' \
                  '--keep[Keep terminals alive in hc]' \
                  '--dir[Repository directory]:dir:_directories' \
                  '--on[Remote machine]:machine:' \
                  '--json[Force JSON output]' \
                  '(-h --help)'{-h,--help}'[Show help]'
                ;;
              prune)
                _arguments \
                  '(-n --dry-run)'{-n,--dry-run}'[Preview stale worktrees]' \
                  '--close-orphans[Close workspaces for pruned worktrees]' \
                  '--dir[Repository directory]:dir:_directories' \
                  '--on[Remote machine]:machine:' \
                  '--json[Force JSON output]' \
                  '(-h --help)'{-h,--help}'[Show help]'
                ;;
              *)
                _arguments '--dir[Repository directory]:dir:_directories' '--on[Remote machine]:machine:' '--no-status[Skip dirty/ahead checks]' '--json[Force JSON output]' '(-h --help)'{-h,--help}'[Show help]'
                ;;
            esac
          fi
          ;;
        recipe)
          local -a rec_cmds
          rec_cmds=('list:List saved workspace recipes' 'run:Launch a workspace recipe' 'save:Capture active workspace as a recipe')
          if (( CURRENT == 2 )); then
            _describe -t recipe-commands 'recipe action' rec_cmds
          else
            case "$words[2]" in
              run|launch)
                _arguments \
                  '(--cwd --folder)'{--cwd,--folder}'[Override working directory]:dir:_directories' \
                  '(--machine --on)'{--machine,--on}'[Override remote machine]:machine:' \
                  '(-t --task)'{-t,--task}'[Task prompt substituted into {{task}} or first agent]:prompt:' \
                  '--here[Append recipe tabs into active workspace]' \
                  '--json[Force JSON output]' \
                  '(-h --help)'{-h,--help}'[Show help]' \
                  '1:recipe:_ship_recipes'
                ;;
              save|capture)
                _arguments \
                  '(-d --desc --description)'{-d,--desc,--description}'[Recipe description]:description:' \
                  '--json[Force JSON output]' \
                  '(-h --help)'{-h,--help}'[Show help]' \
                  '1:name:'
                ;;
              *)
                _arguments '--json[Force JSON output]' '--text[Force text output]' '(-h --help)'{-h,--help}'[Show help]'
                ;;
            esac
          fi
          ;;
        pane)
          local -a pane_cmds
          pane_cmds=(
            'break:Break a split pane out into its own new tab'
            'move:Move a pane to another tab or workspace'
            'join:Pull another pane into the active tab as a split'
            'stack:Stack an existing pane onto a target tile as a mini-tab'
            'unstack:Pull a stacked pane out into a sibling split'
            'layout:Apply or cycle a BSP pane layout preset'
          )
          if (( CURRENT == 2 )); then
            _describe -t pane-commands 'pane action' pane_cmds
          else
            case "$words[2]" in
              layout)
                _arguments '--json[Force JSON output]' '(-h --help)'{-h,--help}'[Show help]' \
                  '1:preset:(equalize even-horizontal even-vertical main-left main-top tiled rotate-splits cycle)'
                ;;
              move)
                _arguments \
                  '--to[Destination tab or workspace]:dest:' \
                  '(--space --ws)'{--space,--ws}'[Destination workspace]:workspace:' \
                  '--tab[Destination tab]:tab:' \
                  '(-v --vertical --right)'{-v,--vertical,--right}'[Split vertically]' \
                  '(-h --horizontal --down)'{-h,--horizontal,--down}'[Split horizontally]' \
                  '--new-tab[Move into a new tab in destination workspace]' \
                  '--json[Force JSON output]' \
                  '--help[Show help]' \
                  '*:target:_ship_targets'
                ;;
              join)
                _arguments \
                  '(-v --vertical --right)'{-v,--vertical,--right}'[Split vertically]' \
                  '(-h --horizontal --down)'{-h,--horizontal,--down}'[Split horizontally]' \
                  '--json[Force JSON output]' \
                  '--help[Show help]' \
                  '1:source:_ship_targets'
                ;;
              stack)
                _arguments \
                  '--pane[Pane to stack]:pane:_ship_targets' \
                  '--target[Target tile to stack onto]:target:_ship_targets' \
                  '--focus[Focus stacked pane]' \
                  '--no-focus[Keep current focus]' \
                  '--json[Force JSON output]' \
                  '--help[Show help]' \
                  '1:pane:_ship_targets'
                ;;
              unstack)
                _arguments \
                  '--pane[Pane to unstack]:pane:_ship_targets' \
                  '(-v --vertical --right)'{-v,--vertical,--right}'[Split vertically]' \
                  '(-h --horizontal --down)'{-h,--horizontal,--down}'[Split horizontally]' \
                  '--focus[Focus unstacked pane]' \
                  '--no-focus[Keep current focus]' \
                  '--json[Force JSON output]' \
                  '--help[Show help]' \
                  '1:pane:_ship_targets'
                ;;
              break)
                _arguments '--json[Force JSON output]' '(-h --help)'{-h,--help}'[Show help]' \
                  '1:target:_ship_targets'
                ;;
            esac
          fi
          ;;
        send)
          _arguments \
            '(-f --force)'{-f,--force}'[Bypass blocked/working guard and human shield]' \
            '--immediate[Bypass focused-pane human shield]' \
            '(-l --list)'{-l,--list}'[List queued messages]' \
            '--admit[Manually admit and deliver queued messages]' \
            '--discard[Discard a queued message by ID or --all]:id:' \
            '--id[Target queued message ID for --admit]:id:' \
            '--all[Apply --admit or --discard to all queued messages]' \
            '--json[Force JSON output]' \
            '(-h --help)'{-h,--help}'[Show help]' \
            '1:terminal:_ship_targets' '*:text:'
          ;;
        toast)
          _arguments \
            '(-e --error)'{-e,--error}'[Render with error highlight]' \
            '--ms[Toast duration in milliseconds]:ms:' \
            '--json[Force JSON output]' \
            '(-h --help)'{-h,--help}'[Show help]' \
            '*:message:'
          ;;
        pin)
          _arguments '--off[Unpin agent]' '--unpin[Unpin agent]' '--json[Force JSON output]' \
            '(-h --help)'{-h,--help}'[Show help]' '1:target:_ship_targets'
          ;;
        unread)
          _arguments '--off[Mark read]' '--read[Mark read]' '--toggle[Toggle unread]' '--json[Force JSON output]' \
            '(-h --help)'{-h,--help}'[Show help]' '1:target:_ship_targets'
          ;;
        do)
          local -a do_cmds
          do_cmds=(
            %s
          )
          if (( CURRENT == 2 )); then
            _describe -t do-commands 'control command' do_cmds
          else
            _arguments '--json[Force JSON output]' '(-h --help)'{-h,--help}'[Show help]'
          fi
          ;;
        completion)
          _arguments '(-h --help)'{-h,--help}'[Show help]' '1:shell:(bash zsh fish)'
          ;;
        doctor)
          _arguments \
            '--report[Print a sanitized Markdown bug-report bundle]' \
            '--json[Force JSON output]' \
            '--text[Force human-readable output]' \
            '(-h --help)'{-h,--help}'[Show help]'
          ;;
        report)
          _arguments \
            '--crash[Include and require a pending crash report]' \
            '--logs[Print recent scrubbed errors from errors.jsonl]' \
            '--preview[Print sanitized Markdown bundle to stdout]' \
            '--copy[Copy sanitized Markdown bundle to clipboard]' \
            '--browser[Open pre-filled GitHub issue form in browser]' \
            '--gh[Submit via authenticated GitHub CLI (labels: bug, triage)]' \
            '--edit[Inspect or edit sanitized bundle in $EDITOR]' \
            '--title[Override issue title]:title:' \
            '--tui[Open interactive Report Issue modal in running ship TUI]' \
            '--troubleshoot[Launch local-only coding agent in private ship-diag-* dir]' \
            '--agent[Local agent key for --troubleshoot]:agent:(claude codex gemini agy opencode copilot)' \
            '(-y --yes)'{-y,--yes}'[Skip interactive confirmation for --gh or --browser]' \
            '--json[Output structured JSON bundle]' \
            '(-h --help)'{-h,--help}'[Show help]'
          ;;
        prompt)
          _arguments \
            '--title[Dialog title]:title:' \
            '--default[Initial pre-filled value]:value:' \
            '--timeout[Timeout duration (e.g. 60s, 5m)]:duration:' \
            '--json[Force JSON output]' \
            '--text[Force human-readable output]' \
            '(-h --help)'{-h,--help}'[Show help]'
          ;;
        pick)
          _arguments \
            '--title[Dialog title]:title:' \
            '--prompt[Filter placeholder text]:hint:' \
            '--timeout[Timeout duration (e.g. 60s, 5m)]:duration:' \
            '--json[Force JSON output]' \
            '--text[Force human-readable output]' \
            '(-h --help)'{-h,--help}'[Show help]'
          ;;
        skill)
          _arguments \
            '1:action:(install print path)' \
            '--target[Target agent skill dir]:target:(claude codex gemini agy agents all)' \
            '--dir[Explicit destination directory or file]:dir:_files -/' \
            '(-f --force)'{-f,--force}'[Overwrite existing non-ship-herdr SKILL.md]' \
            '--dry-run[Show target paths without writing]' \
            '--json[Force JSON output]' \
            '--text[Force human-readable output]' \
            '(-h --help)'{-h,--help}'[Show help]'
          ;;
        hook)
          _arguments \
            '1:action:(install uninstall status)' \
            '2:agent:(claude antigravity agy codex pi all)' \
            '--dry-run[Show planned changes without modifying files]' \
            '--settings[Override agent hook config path (single agent only)]:path:_files' \
            '--json[Force JSON output]' \
            '--text[Force human-readable output]' \
            '(-h --help)'{-h,--help}'[Show help]'
          ;;
        resume)
          _arguments \
            '--clear[Clear saved resume metadata and hc ship.resume_* labels]' \
            '--all[With --clear, clear resume metadata across all panes]' \
            '--json[Force JSON output]' \
            '--text[Force human-readable output]' \
            '(-h --help)'{-h,--help}'[Show help]' \
            '1:target:_ship_targets'
          ;;
        resume-emit)
          _arguments \
            '--pid[Owner process PID]:pid:' \
            '--cwd[Absolute working directory for resume]:dir:_files -/' \
            '--agent[Canonical agent key]:agent:(claude antigravity agy codex gemini pi)' \
            '--session[Native agent session ID]:session:' \
            '--from-claude-hook[Read Claude Code SessionStart JSON from stdin]' \
            '--from-agy-hook[Read Antigravity hook JSON from stdin]' \
            '--from-codex-hook[Read Codex SessionStart JSON from stdin]' \
            '--from-pi-hook[Read Pi extension JSON from stdin]' \
            '--clear[Clear current terminal resume command]' \
            '--tty[Override TTY device path]:tty:_files' \
            '--json[Force JSON output]' \
            '--text[Force human-readable output]' \
            '(-h --help)'{-h,--help}'[Show help]'
          ;;
        update)
          _arguments \
            '--check[Check for updates without installing]' \
            '--dry-run[Print the upgrade command without running it]' \
            '(-v --version)'{-v,--version}'[Install a specific release tag]:tag:' \
            '(-f --force)'{-f,--force}'[Re-run upgrade even if already up to date]' \
            '--json[Force JSON output]' \
            '--text[Force human-readable output]' \
            '(-h --help)'{-h,--help}'[Show help]'
          ;;
      esac
      ;;
  esac
}

compdef _ship ship
`, themes, strings.Join(doPairs, "\n            "))
}

func fishCompletionScript() string {
	var doLines strings.Builder
	for _, c := range control.BuiltinCommands() {
		desc := strings.ReplaceAll(c.Description, "'", "\\'")
		fmt.Fprintf(&doLines, "complete -c ship -n '__fish_seen_subcommand_from do' -a '%s' -d '%s'\n", c.Name, desc)
	}
	themes := completionThemes()
	return fmt.Sprintf(`# fish completion for ship (ship-herdr)
# Install with: ship completion fish > ~/.config/fish/completions/ship.fish

function __ship_recipes
  ship recipe list --text 2>/dev/null | awk '!/^no recipes / && NF {print $1}'
end

function __ship_targets
  ship ls --text 2>/dev/null | awk '
    /^[[:space:]]*[› ]*p[0-9]+[[:space:]]+t[0-9a-z]+/ {
      for (i = 1; i <= NF; i++) {
        if ($i ~ /^(p[0-9]+|t[0-9a-z]+)$/) print $i
      }
    }
    /^[[:space:]]*└[[:space:]]+t[0-9a-z]+/ { print $2 }
  '
end

set -l __ship_subcmds ls status tab split ws workspace wt worktree focus rename close zoom broadcast sidebar layout files changes diff history drawer panels recipe pane send toast pin unread prompt pick skill hook resume resume-emit do commands completion doctor report update help
set -l __ship_agents claude codex gemini opencode pi agy cursor copilot amp aider

complete -c ship -f

# Global flags
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -l session -r -d 'Target HC_SESSION'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -l socket -r -F -d 'Direct path to herdr-core Unix socket'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -l control-socket -r -F -d 'Override ship live control Unix socket'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -l hc -r -F -d 'Path to hc executable'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -l config -r -F -d 'Path to config.toml'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -l theme -r -a '%s' -d 'Override UI theme'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -l layout -r -a 'auto desktop mobile' -d 'Override responsive layout mode'
complete -c ship -l json -d 'Force JSON output on TTY'
complete -c ship -l text -d 'Force human-readable text output'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -l nested -d 'Allow launching TUI inside an existing ship pane'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -l skill -d 'Print the agent skill guide'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -l version -d 'Print version'
complete -c ship -s h -l help -d 'Show help'

# Top-level subcommands
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a ls -d 'List workspaces, tabs, panes & agents'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a status -d 'Show live TUI focus, mode & hc connection'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a tab -d 'Open a new tab'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a split -d 'Split a pane vertically or horizontally'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a ws -d 'Manage workspaces'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a workspace -d 'Manage workspaces (alias for ws)'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a focus -d 'Focus pane, terminal, workspace, tab, or alert'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a rename -d 'Rename workspace, tab, pane, or agent'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a close -d 'Close pane, tab, or workspace'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a zoom -d 'Zoom or unzoom active pane'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a broadcast -d 'Toggle or set sync input across visible splits'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a sidebar -d 'Control sidebar visibility, grouping, sorting & filter'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a layout -d 'Set or cycle responsive layout mode'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a files -d 'Toggle or refresh Files & Changes panel'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a changes -d 'Open/focus Changes section'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a diff -d 'Alias for changes'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a history -d 'Open/focus Git History'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a drawer -d 'Control Files & Changes panel'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a panels -d 'Rotate, swap, or switch split/tabbed panels'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a recipe -d 'List, launch, or capture workspace layout recipes'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a wt -d 'Manage git worktrees'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a worktree -d 'Manage git worktrees'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a pane -d 'Break, move, join panes or apply BSP layout presets'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a send -d 'Send a message through ship FIFO queue & human shield'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a toast -d 'Show floating toast banner'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a pin -d 'Pin or unpin an agent'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a unread -d 'Mark or toggle an agent unread'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a do -d 'Run any ship control command'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a commands -d 'List all ship do commands offline'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a completion -d 'Generate shell completions (bash, zsh, fish)'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a doctor -d 'Check hc daemon, socket, config, terminal and agent health'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a report -d 'Build, preview, copy, or submit a sanitized bug or crash report'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a prompt -d 'Prompt the user for text input via TUI modal'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a pick -d 'Present a filterable picker modal'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a skill -d 'Install or print the ship runtime agent skill'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a hook -d 'Manage agent session-resume hooks'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a resume -d 'Resume interrupted coding agent(s) after a restart'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a resume-emit -d 'Emit OSC 7577 resume report and session labels'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a update -d 'Check for or install ship updates'
complete -c ship -n "not __fish_seen_subcommand_from $__ship_subcmds" -a help -d 'Show help'

# tab & split
complete -c ship -n '__fish_seen_subcommand_from tab' -s n -l name -r -d 'Explicit tab name'
complete -c ship -n '__fish_seen_subcommand_from tab' -l ws -r -d 'Target workspace'
complete -c ship -n '__fish_seen_subcommand_from tab' -l space -r -d 'Target workspace'
complete -c ship -n '__fish_seen_subcommand_from tab split' -l cwd -r -a '(__fish_complete_directories)' -d 'Working directory'
complete -c ship -n '__fish_seen_subcommand_from tab split' -l folder -r -a '(__fish_complete_directories)' -d 'Working directory'
complete -c ship -n '__fish_seen_subcommand_from tab split' -l widget -r -a 'spaces herd files changes board' -d 'Open a native widget pane'
complete -c ship -n '__fish_seen_subcommand_from tab split' -l model -r -d 'Model ID for launched agent'
complete -c ship -n '__fish_seen_subcommand_from tab split' -l task -r -d 'Initial prompt for launched agent'
complete -c ship -n '__fish_seen_subcommand_from tab split' -l raw -d 'Run literal command without agent wrapper'
complete -c ship -n '__fish_seen_subcommand_from tab split' -l no-focus -d 'Keep current focus'
complete -c ship -n '__fish_seen_subcommand_from tab split' -l focus -d 'Focus new tab/split'
complete -c ship -n '__fish_seen_subcommand_from tab split' -a "$__ship_agents" -d 'Coding agent'
complete -c ship -n '__fish_seen_subcommand_from split' -s v -l vertical -d 'Split vertically (side-by-side)'
complete -c ship -n '__fish_seen_subcommand_from split' -l stack -d 'Add as a mini-tab inside the target tile stack'
complete -c ship -n '__fish_seen_subcommand_from split' -l right -d 'Split vertically (right)'
complete -c ship -n '__fish_seen_subcommand_from split' -s h -l horizontal -d 'Split horizontally (stacked)'
complete -c ship -n '__fish_seen_subcommand_from split' -l down -d 'Split horizontally (down)'
complete -c ship -n '__fish_seen_subcommand_from split' -s p -l pane -r -a '(__ship_targets)' -d 'Target pane or terminal'

# ws / workspace
complete -c ship -n '__fish_seen_subcommand_from ws workspace; and not __fish_seen_subcommand_from new select rename pin close' -a 'new select rename pin close'
complete -c ship -n '__fish_seen_subcommand_from ws workspace; and __fish_seen_subcommand_from new' -s n -l name -r -d 'Workspace name'
complete -c ship -n '__fish_seen_subcommand_from ws workspace; and __fish_seen_subcommand_from new' -l on -r -d 'Remote machine'
complete -c ship -n '__fish_seen_subcommand_from ws workspace; and __fish_seen_subcommand_from new' -l machine -r -d 'Remote machine'
complete -c ship -n '__fish_seen_subcommand_from ws workspace; and __fish_seen_subcommand_from new' -l tab -r -d 'First tab name'
complete -c ship -n '__fish_seen_subcommand_from ws workspace; and __fish_seen_subcommand_from new' -l cwd -r -a '(__fish_complete_directories)' -d 'Working directory'
complete -c ship -n '__fish_seen_subcommand_from ws workspace; and __fish_seen_subcommand_from new' -l folder -r -a '(__fish_complete_directories)' -d 'Working directory'
complete -c ship -n '__fish_seen_subcommand_from ws workspace; and __fish_seen_subcommand_from new' -l model -r -d 'Model ID for launched agent'
complete -c ship -n '__fish_seen_subcommand_from ws workspace; and __fish_seen_subcommand_from new' -l task -r -d 'Initial prompt for launched agent'
complete -c ship -n '__fish_seen_subcommand_from ws workspace; and __fish_seen_subcommand_from new' -l raw -d 'Run literal command without agent wrapper'
complete -c ship -n '__fish_seen_subcommand_from ws workspace; and __fish_seen_subcommand_from new' -l no-focus -d 'Keep current focus'
complete -c ship -n '__fish_seen_subcommand_from ws workspace; and __fish_seen_subcommand_from new' -l focus -d 'Focus new workspace'
complete -c ship -n '__fish_seen_subcommand_from ws workspace; and __fish_seen_subcommand_from pin' -l off -d 'Unpin workspace'
complete -c ship -n '__fish_seen_subcommand_from ws workspace; and __fish_seen_subcommand_from pin' -l unpin -d 'Unpin workspace'
complete -c ship -n '__fish_seen_subcommand_from ws workspace; and __fish_seen_subcommand_from close' -l keep -d 'Leave terminals alive in hc'

# focus / rename / close / zoom / broadcast
complete -c ship -n '__fish_seen_subcommand_from focus' -a 'next prev alert (__ship_targets)'
complete -c ship -n '__fish_seen_subcommand_from rename; and not __fish_seen_subcommand_from ws tab pane agent' -a 'ws tab pane agent'
complete -c ship -n '__fish_seen_subcommand_from close' -l keep -d 'Leave terminals alive in hc'
complete -c ship -n '__fish_seen_subcommand_from close' -a 'pane tab ws (__ship_targets)'
complete -c ship -n '__fish_seen_subcommand_from zoom' -l target -r -a 'pane sidebar drawer' -d 'Zoom target (pane, sidebar, or drawer)'
complete -c ship -n '__fish_seen_subcommand_from zoom broadcast' -a 'on off toggle'

# sidebar / layout / files / changes / drawer / panels
complete -c ship -n '__fish_seen_subcommand_from sidebar' -a 'show hide toggle'
complete -c ship -n '__fish_seen_subcommand_from sidebar' -l group -r -a 'type agent none' -d 'Sidebar grouping'
complete -c ship -n '__fish_seen_subcommand_from sidebar' -l sort -r -a 'attention updated name' -d 'Sidebar sort'
complete -c ship -n '__fish_seen_subcommand_from sidebar' -l dir -r -a 'asc desc' -d 'Sort direction'
complete -c ship -n '__fish_seen_subcommand_from sidebar' -l attention-only -d 'Filter to attention items'
complete -c ship -n '__fish_seen_subcommand_from layout' -a 'auto desktop mobile'
complete -c ship -n '__fish_seen_subcommand_from files changes diff history drawer' -s r -l refresh -d 'Force reload files & git status'
complete -c ship -n '__fish_seen_subcommand_from files changes diff history drawer' -l history -d 'Show Git History inside Changes'
complete -c ship -n '__fish_seen_subcommand_from files changes diff history drawer' -s w -l width -r -d 'Panel width (28..120)'
complete -c ship -n '__fish_seen_subcommand_from files changes diff history' -a 'open close toggle'
complete -c ship -n '__fish_seen_subcommand_from drawer' -a 'files changes history open close toggle'
complete -c ship -n '__fish_seen_subcommand_from panels' -s r -l rotate -d 'Cycle panel orientation'
complete -c ship -n '__fish_seen_subcommand_from panels' -s o -l orientation -r -a 'auto horizontal vertical cycle' -d 'Panel orientation'
complete -c ship -n '__fish_seen_subcommand_from panels' -s s -l swap -d 'Swap panel sides'
complete -c ship -n '__fish_seen_subcommand_from panels' -l sidebar-mode -r -a 'split tabbed toggle' -d 'Spaces/Herd panel mode'
complete -c ship -n '__fish_seen_subcommand_from panels' -l drawer-mode -r -a 'split tabbed toggle' -d 'Files/Changes panel mode'
complete -c ship -n '__fish_seen_subcommand_from panels' -a 'rotate swap auto horizontal vertical'

# worktree / wt
complete -c ship -n '__fish_seen_subcommand_from wt worktree; and not __fish_seen_subcommand_from ls list new add create rm remove delete prune' -a 'ls new rm prune'
complete -c ship -n '__fish_seen_subcommand_from wt worktree; and __fish_seen_subcommand_from new add create' -l layout -r -a 'sibling dedicated' -d 'Worktree path layout'
complete -c ship -n '__fish_seen_subcommand_from wt worktree; and __fish_seen_subcommand_from new add create' -l path -r -a '(__fish_complete_directories)' -d 'Explicit destination directory'
complete -c ship -n '__fish_seen_subcommand_from wt worktree; and __fish_seen_subcommand_from new add create' -l base -r -d 'Base branch or ref'
complete -c ship -n '__fish_seen_subcommand_from wt worktree; and __fish_seen_subcommand_from new add create' -l name -r -d 'Workspace display name'
complete -c ship -n '__fish_seen_subcommand_from wt worktree; and __fish_seen_subcommand_from new add create' -l recipe -r -a '(__ship_recipes)' -d 'Recipe to launch'
complete -c ship -n '__fish_seen_subcommand_from wt worktree; and __fish_seen_subcommand_from new add create' -l no-setup -d 'Skip setup_cmd hook'
complete -c ship -n '__fish_seen_subcommand_from wt worktree; and __fish_seen_subcommand_from new add create' -l trust-hooks -d 'Trust .ship.toml setup_cmd'
complete -c ship -n '__fish_seen_subcommand_from wt worktree; and __fish_seen_subcommand_from new add create' -l no-focus -d 'Do not focus new workspace'
complete -c ship -n '__fish_seen_subcommand_from wt worktree; and __fish_seen_subcommand_from rm remove delete' -l delete-branch -d 'Delete local branch'
complete -c ship -n '__fish_seen_subcommand_from wt worktree; and __fish_seen_subcommand_from rm remove delete' -s f -l force -d 'Force removal even if dirty'
complete -c ship -n '__fish_seen_subcommand_from wt worktree; and __fish_seen_subcommand_from prune' -s n -l dry-run -d 'Preview stale worktrees'
complete -c ship -n '__fish_seen_subcommand_from wt worktree; and __fish_seen_subcommand_from prune' -l close-orphans -d 'Close orphaned workspaces'

# recipe (with dynamic recipe name completion)
complete -c ship -n '__fish_seen_subcommand_from recipe; and not __fish_seen_subcommand_from list ls run launch save capture' -a 'list run save'
complete -c ship -n '__fish_seen_subcommand_from recipe; and __fish_seen_subcommand_from run launch' -l cwd -r -a '(__fish_complete_directories)' -d 'Override working directory'
complete -c ship -n '__fish_seen_subcommand_from recipe; and __fish_seen_subcommand_from run launch' -l folder -r -a '(__fish_complete_directories)' -d 'Override working directory'
complete -c ship -n '__fish_seen_subcommand_from recipe; and __fish_seen_subcommand_from run launch' -l machine -r -d 'Override remote machine'
complete -c ship -n '__fish_seen_subcommand_from recipe; and __fish_seen_subcommand_from run launch' -l on -r -d 'Override remote machine'
complete -c ship -n '__fish_seen_subcommand_from recipe; and __fish_seen_subcommand_from run launch' -s t -l task -r -d 'Task prompt for {{task}} or first agent'
complete -c ship -n '__fish_seen_subcommand_from recipe; and __fish_seen_subcommand_from run launch' -l here -d 'Append tabs into current workspace'
complete -c ship -n '__fish_seen_subcommand_from recipe; and __fish_seen_subcommand_from run launch' -a '(__ship_recipes)' -d 'Saved workspace recipe'
complete -c ship -n '__fish_seen_subcommand_from recipe; and __fish_seen_subcommand_from save capture' -s d -l desc -r -d 'Recipe description'

# pane
complete -c ship -n '__fish_seen_subcommand_from pane; and not __fish_seen_subcommand_from break move join stack unstack layout' -a 'break move join stack unstack layout'
complete -c ship -n '__fish_seen_subcommand_from pane; and __fish_seen_subcommand_from layout' -a 'equalize even-horizontal even-vertical main-left main-top tiled rotate-splits cycle'
complete -c ship -n '__fish_seen_subcommand_from pane; and __fish_seen_subcommand_from move' -l to -r -d 'Destination tab or workspace'
complete -c ship -n '__fish_seen_subcommand_from pane; and __fish_seen_subcommand_from move' -l space -r -d 'Destination workspace'
complete -c ship -n '__fish_seen_subcommand_from pane; and __fish_seen_subcommand_from move' -l ws -r -d 'Destination workspace'
complete -c ship -n '__fish_seen_subcommand_from pane; and __fish_seen_subcommand_from move' -l tab -r -d 'Destination tab'
complete -c ship -n '__fish_seen_subcommand_from pane; and __fish_seen_subcommand_from move' -l new-tab -d 'Place into a new tab in destination workspace'
complete -c ship -n '__fish_seen_subcommand_from pane; and __fish_seen_subcommand_from move join unstack' -s v -l vertical -d 'Split vertically'
complete -c ship -n '__fish_seen_subcommand_from pane; and __fish_seen_subcommand_from move join unstack' -s h -l horizontal -d 'Split horizontally'
complete -c ship -n '__fish_seen_subcommand_from pane; and __fish_seen_subcommand_from stack unstack' -l pane -r -d 'Target pane to stack or unstack'
complete -c ship -n '__fish_seen_subcommand_from pane; and __fish_seen_subcommand_from stack' -l target -r -d 'Target tile to stack onto'
complete -c ship -n '__fish_seen_subcommand_from pane; and __fish_seen_subcommand_from stack unstack' -l focus -d 'Focus moved pane'
complete -c ship -n '__fish_seen_subcommand_from pane; and __fish_seen_subcommand_from stack unstack' -l no-focus -d 'Keep current focus'
complete -c ship -n '__fish_seen_subcommand_from pane; and __fish_seen_subcommand_from stack unstack' -l json -d 'Force JSON output'
complete -c ship -n '__fish_seen_subcommand_from pane; and __fish_seen_subcommand_from break move join stack unstack' -a '(__ship_targets)' -d 'Target pane or terminal'

# send / toast / pin / unread / do / completion
complete -c ship -n '__fish_seen_subcommand_from send' -s f -l force -d 'Bypass blocked/working guard and human shield'
complete -c ship -n '__fish_seen_subcommand_from send' -l immediate -d 'Bypass focused-pane human shield'
complete -c ship -n '__fish_seen_subcommand_from send' -s l -l list -d 'List queued messages'
complete -c ship -n '__fish_seen_subcommand_from send' -l admit -d 'Deliver queued messages for target'
complete -c ship -n '__fish_seen_subcommand_from send' -l discard -r -d 'Discard queued message ID (or --all)'
complete -c ship -n '__fish_seen_subcommand_from send' -l id -r -d 'Queued message ID for --admit'
complete -c ship -n '__fish_seen_subcommand_from send' -l all -d 'Apply --admit or --discard to all queued messages'
complete -c ship -n '__fish_seen_subcommand_from send' -a '(__ship_targets)'
complete -c ship -n '__fish_seen_subcommand_from toast' -s e -l error -d 'Error highlight'
complete -c ship -n '__fish_seen_subcommand_from toast' -l ms -r -d 'Duration in milliseconds'
complete -c ship -n '__fish_seen_subcommand_from pin' -l off -d 'Unpin agent'
complete -c ship -n '__fish_seen_subcommand_from pin' -l unpin -d 'Unpin agent'
complete -c ship -n '__fish_seen_subcommand_from pin unread' -a '(__ship_targets)' -d 'Target terminal or pane'
complete -c ship -n '__fish_seen_subcommand_from unread' -l off -d 'Mark read'
complete -c ship -n '__fish_seen_subcommand_from unread' -l read -d 'Mark read'
complete -c ship -n '__fish_seen_subcommand_from unread' -l toggle -d 'Toggle unread state'
%scomplete -c ship -n '__fish_seen_subcommand_from completion' -a 'bash zsh fish' -d 'Target shell'
complete -c ship -n '__fish_seen_subcommand_from doctor' -l report -d 'Print sanitized Markdown bug-report bundle'
complete -c ship -n '__fish_seen_subcommand_from doctor' -l json -d 'Force JSON output'
complete -c ship -n '__fish_seen_subcommand_from doctor' -l text -d 'Force human-readable output'
complete -c ship -n '__fish_seen_subcommand_from report' -l crash -d 'Include and require a pending crash report'
complete -c ship -n '__fish_seen_subcommand_from report' -l preview -d 'Print sanitized Markdown bundle to stdout'
complete -c ship -n '__fish_seen_subcommand_from report' -l copy -d 'Copy sanitized Markdown bundle to clipboard'
complete -c ship -n '__fish_seen_subcommand_from report' -l browser -d 'Open pre-filled GitHub issue form in browser'
complete -c ship -n '__fish_seen_subcommand_from report' -l gh -d 'Submit via authenticated GitHub CLI (labels: bug, triage)'
complete -c ship -n '__fish_seen_subcommand_from report' -l edit -d 'Inspect or edit sanitized bundle in $EDITOR'
complete -c ship -n '__fish_seen_subcommand_from report' -l title -r -d 'Override issue title'
complete -c ship -n '__fish_seen_subcommand_from report' -l tui -d 'Open interactive Report Issue modal in running ship TUI'
complete -c ship -n '__fish_seen_subcommand_from report' -l logs -d 'Print recent scrubbed errors from errors.jsonl'
complete -c ship -n '__fish_seen_subcommand_from report' -l troubleshoot -d 'Launch local-only coding agent in private ship-diag-* dir'
complete -c ship -n '__fish_seen_subcommand_from report' -l agent -r -a 'claude codex gemini agy opencode copilot' -d 'Local agent key for --troubleshoot'
complete -c ship -n '__fish_seen_subcommand_from report' -s y -l yes -d 'Skip interactive confirmation for --gh or --browser'
complete -c ship -n '__fish_seen_subcommand_from report' -l json -d 'Output structured JSON bundle'
complete -c ship -n '__fish_seen_subcommand_from prompt' -l title -r -d 'Dialog title'
complete -c ship -n '__fish_seen_subcommand_from prompt' -l default -r -d 'Initial value'
complete -c ship -n '__fish_seen_subcommand_from prompt' -l timeout -r -d 'Timeout duration'
complete -c ship -n '__fish_seen_subcommand_from prompt' -l json -d 'Force JSON output'
complete -c ship -n '__fish_seen_subcommand_from pick' -l title -r -d 'Dialog title'
complete -c ship -n '__fish_seen_subcommand_from pick' -l prompt -r -d 'Filter hint'
complete -c ship -n '__fish_seen_subcommand_from pick' -l timeout -r -d 'Timeout duration'
complete -c ship -n '__fish_seen_subcommand_from pick' -l json -d 'Force JSON output'
complete -c ship -n '__fish_seen_subcommand_from skill' -a 'install print path' -d 'Skill action'
complete -c ship -n '__fish_seen_subcommand_from skill' -l target -r -a 'claude codex gemini agy agents all' -d 'Target agent directory'
complete -c ship -n '__fish_seen_subcommand_from skill' -l dir -r -d 'Explicit destination directory'
complete -c ship -n '__fish_seen_subcommand_from skill' -s f -l force -d 'Overwrite existing non-ship-herdr SKILL.md'
complete -c ship -n '__fish_seen_subcommand_from skill' -l dry-run -d 'Preview target paths without writing'
complete -c ship -n '__fish_seen_subcommand_from hook; and not __fish_seen_subcommand_from install uninstall status' -a 'install uninstall status' -d 'Hook action'
complete -c ship -n '__fish_seen_subcommand_from hook; and __fish_seen_subcommand_from install uninstall status' -a 'claude antigravity agy codex pi all' -d 'Target agent'
complete -c ship -n '__fish_seen_subcommand_from hook' -l dry-run -d 'Preview hook changes without writing'
complete -c ship -n '__fish_seen_subcommand_from hook' -l settings -r -F -d 'Override hook config file path (single agent)'
complete -c ship -n '__fish_seen_subcommand_from resume' -l clear -d 'Clear saved resume metadata and hc ship.resume_* labels'
complete -c ship -n '__fish_seen_subcommand_from resume' -l all -d 'With --clear, clear resume metadata across all panes'
complete -c ship -n '__fish_seen_subcommand_from resume' -a '(__ship_targets)' -d 'Target terminal to resume or clear'
complete -c ship -n '__fish_seen_subcommand_from resume-emit' -l pid -r -d 'Owner process PID'
complete -c ship -n '__fish_seen_subcommand_from resume-emit' -l cwd -r -a '(__fish_complete_directories)' -d 'Working directory'
complete -c ship -n '__fish_seen_subcommand_from resume-emit' -l agent -r -a 'claude antigravity agy codex gemini pi' -d 'Canonical agent key'
complete -c ship -n '__fish_seen_subcommand_from resume-emit' -l session -r -d 'Native session ID'
complete -c ship -n '__fish_seen_subcommand_from resume-emit' -l from-claude-hook -d 'Read Claude SessionStart JSON from stdin'
complete -c ship -n '__fish_seen_subcommand_from resume-emit' -l from-agy-hook -d 'Read Antigravity hook JSON from stdin'
complete -c ship -n '__fish_seen_subcommand_from resume-emit' -l from-codex-hook -d 'Read Codex SessionStart JSON from stdin'
complete -c ship -n '__fish_seen_subcommand_from resume-emit' -l from-pi-hook -d 'Read Pi extension JSON from stdin'
complete -c ship -n '__fish_seen_subcommand_from resume-emit' -l clear -d 'Clear terminal resume command'
complete -c ship -n '__fish_seen_subcommand_from resume-emit' -l tty -r -F -d 'Override TTY device path'
complete -c ship -n '__fish_seen_subcommand_from update' -l check -d 'Check for updates without installing'
complete -c ship -n '__fish_seen_subcommand_from update' -l dry-run -d 'Print upgrade command without running it'
complete -c ship -n '__fish_seen_subcommand_from update' -s v -l version -r -d 'Install a specific release tag'
complete -c ship -n '__fish_seen_subcommand_from update' -s f -l force -d 'Re-run upgrade even if up to date'
`, themes, doLines.String())
}
