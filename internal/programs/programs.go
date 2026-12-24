package programs

import (
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/hc"
)

// IconStyle controls which icon glyph set is rendered in the TUI.
type IconStyle string

const (
	IconStyleUnicode IconStyle = "unicode" // Universal single-width Unicode glyphs (works in any font)
	IconStyleNerd    IconStyle = "nerd"    // Nerd Font glyphs
	IconStyleOff     IconStyle = "off"     // Hide program/agent icons
)

// Info describes a recognized agent, shell, or CLI program running in a terminal.
type Info struct {
	Key                       string      // canonical key, e.g. "claude", "codex", "gemini", "nvim", "shell"
	Name                      string      // display name, e.g. "Claude Code", "Codex", "Gemini"
	UnicodeIcon               rune        // guaranteed 1-cell-wide Unicode icon
	NerdIcon                  rune        // Nerd Font icon
	Color                     tcell.Color // brand accent color (ColorDefault falls back to theme)
	Run                       []string    // default launch argv for Quick Agent Launcher
	PromptFlag                string      // flag preceding an initial interactive task prompt (empty = positional)
	PromptAliases             []string    // existing trailing flags that already consume the task prompt arg
	SupportsInteractivePrompt bool        // verified to accept an interactive initial prompt (via PromptFlag or positional)
	ModelFlag                 string      // flag preceding an explicit model ID (e.g. "--model")
	ModelAliases              []string    // alternate model flags recognized for dedup/extraction (e.g. "-m")
	Models                    []string    // curated starter model presets for interactive picking
	ResumeArgs                []string    // template argv with "{id}" placeholder for native session resume (e.g. ["--resume", "{id}"])
	ContinueArgs              []string    // sole-pane fallback argv when no exact session ID is known (e.g. ["--continue"])
	IsAgent                   bool
	IsShell                   bool
}

// Icon returns the glyph for style (or 0 when disabled).
func (p Info) Icon(style IconStyle) rune {
	switch style {
	case IconStyleOff:
		return 0
	case IconStyleNerd:
		if p.NerdIcon != 0 {
			return p.NerdIcon
		}
		return p.UnicodeIcon
	default:
		return p.UnicodeIcon
	}
}

type entry struct {
	info  Info
	match []string
}

func rgb(r, g, b int32) tcell.Color {
	return tcell.NewRGBColor(r, g, b)
}

var shells = map[string]bool{
	"zsh": true, "bash": true, "fish": true, "sh": true, "dash": true,
	"nu": true, "pwsh": true, "powershell": true, "cmd": true, "elvish": true,
	"xonsh": true, "tcsh": true, "csh": true, "ksh": true, "ion": true,
}

// IsShellCommand reports whether name (command path, basename, or login-shell `-zsh`) is a known shell.
func IsShellCommand(name string) bool {
	base := strings.TrimPrefix(strings.ToLower(filepath.Base(strings.TrimSpace(name))), "-")
	base = strings.TrimSuffix(base, ".exe")
	return shells[base]
}

// IsInteractiveShellArgv reports whether argv represents a plain interactive/login shell
// (as opposed to a `-c` / script invocation), so exiting via `exit` or Ctrl+D with a non-zero
// `$?` from the previous command still counts as a clean interactive shell exit.
func IsInteractiveShellArgv(argv []string) bool {
	if len(argv) == 0 {
		return true
	}
	if !IsShellCommand(argv[0]) {
		return false
	}
	for _, arg := range argv[1:] {
		if arg == "-l" || arg == "-i" || arg == "-li" || arg == "-il" || arg == "--login" || arg == "--interactive" {
			continue
		}
		return false
	}
	return true
}

var interpreters = map[string]bool{
	"node": true, "bun": true, "bunx": true, "deno": true, "python": true, "python3": true,
	"npx": true, "pnpm": true, "yarn": true, "uv": true, "uvx": true, "ruby": true,
	"bundle": true, "env": true, "sudo": true, "nice": true, "time": true, "watch": true,
	"nodemon": true,
}

// Built-in agent & program table mirroring herdr-app/defaults/programs.json,
// using strictly single-cell-width Unicode glyphs + Nerd Font counterparts.
var catalog = []entry{
	// --- AI Coding Agents ---
	// ModelFlag / ModelAliases are populated ONLY for CLIs whose flags are verified
	// (e.g. amp uses `-m` for --mode, aider uses `-m` for --message, crush/kiro top-level reject --model).
	{info: Info{Key: "claude", Name: "Claude Code", UnicodeIcon: '✻', NerdIcon: '\U000f06a9', Color: rgb(217, 119, 87), Run: []string{"claude"}, SupportsInteractivePrompt: true, ModelFlag: "--model", Models: []string{"opus", "sonnet", "haiku"}, ResumeArgs: []string{"--resume", "{id}"}, ContinueArgs: []string{"--continue"}, IsAgent: true}, match: []string{"claude-code"}},
	{info: Info{Key: "codex", Name: "Codex", UnicodeIcon: '◎', NerdIcon: '\U000f06a9', Color: rgb(16, 163, 127), Run: []string{"codex", "--no-daemon"}, SupportsInteractivePrompt: true, ModelFlag: "--model", ModelAliases: []string{"-m"}, ResumeArgs: []string{"resume", "{id}"}, ContinueArgs: []string{"resume", "--last"}, IsAgent: true}},
	{info: Info{Key: "gemini", Name: "Gemini", UnicodeIcon: '✦', NerdIcon: '\U000f04ce', Color: rgb(142, 117, 178), Run: []string{"gemini"}, SupportsInteractivePrompt: true, ModelFlag: "--model", ModelAliases: []string{"-m"}, ResumeArgs: []string{"--resume", "{id}"}, IsAgent: true}, match: []string{"gemini-cli"}},
	{info: Info{Key: "antigravity", Name: "Antigravity", UnicodeIcon: '✧', NerdIcon: '\U000f04ce', Color: rgb(66, 133, 244), Run: []string{"agy"}, PromptFlag: "--prompt-interactive", PromptAliases: []string{"-i", "-p", "--print", "--prompt"}, SupportsInteractivePrompt: true, ModelFlag: "--model", ResumeArgs: []string{"--conversation", "{id}"}, ContinueArgs: []string{"--continue"}, IsAgent: true}, match: []string{"agy"}},
	{info: Info{Key: "opencode", Name: "OpenCode", UnicodeIcon: '◈', NerdIcon: '\U000f06a9', Color: rgb(96, 165, 250), Run: []string{"opencode"}, PromptFlag: "--prompt", SupportsInteractivePrompt: true, ResumeArgs: []string{"--session", "{id}"}, IsAgent: true}},
	{info: Info{Key: "pi", Name: "Pi", UnicodeIcon: 'π', NerdIcon: '\U000f06a9', Color: rgb(245, 158, 11), Run: []string{"pi"}, ModelFlag: "--model", ResumeArgs: []string{"--session", "{id}"}, ContinueArgs: []string{"--continue"}, IsAgent: true}, match: []string{"pi-coding-agent"}},
	{info: Info{Key: "pig", Name: "PiG", UnicodeIcon: 'π', NerdIcon: '\U000f06a9', Color: rgb(244, 114, 182), Run: []string{"pig"}, IsAgent: true}},
	{info: Info{Key: "omp", Name: "oh-my-pi", UnicodeIcon: 'π', NerdIcon: '\U000f06a9', Color: rgb(251, 191, 36), Run: []string{"omp"}, ResumeArgs: []string{"--resume={id}"}, IsAgent: true}, match: []string{"oh-my-pi"}},
	{info: Info{Key: "cursor", Name: "Cursor", UnicodeIcon: '▸', NerdIcon: '\U000f06a9', Color: rgb(229, 231, 235), Run: []string{"agent"}, IsAgent: true}, match: []string{"agent", "cursor-agent"}},
	{info: Info{Key: "copilot", Name: "Copilot", UnicodeIcon: '⌘', NerdIcon: '\uf4b8', Color: rgb(167, 139, 250), Run: []string{"copilot"}, PromptFlag: "--interactive", PromptAliases: []string{"-i", "-p", "--prompt"}, SupportsInteractivePrompt: true, ModelFlag: "--model", ResumeArgs: []string{"--resume={id}"}, IsAgent: true}, match: []string{"github-copilot"}},
	{info: Info{Key: "amp", Name: "Amp", UnicodeIcon: '↯', NerdIcon: '\uf0e7', Color: rgb(251, 191, 36), Run: []string{"amp"}, ModelFlag: "--model", IsAgent: true}},
	{info: Info{Key: "grok", Name: "Grok", UnicodeIcon: '✕', NerdIcon: '\U000f06a9', Color: rgb(226, 232, 240), Run: []string{"grok"}, ModelFlag: "--model", ModelAliases: []string{"-m"}, IsAgent: true}, match: []string{"grok-build"}},
	{info: Info{Key: "goose", Name: "goose", UnicodeIcon: '❖', NerdIcon: '\U000f06a9', Color: rgb(45, 212, 191), Run: []string{"goose"}, IsAgent: true}},
	{info: Info{Key: "kimi", Name: "Kimi", UnicodeIcon: '☾', NerdIcon: '\U000f06a9', Color: rgb(56, 189, 248), Run: []string{"kimi"}, ModelFlag: "--model", ModelAliases: []string{"-m"}, IsAgent: true}, match: []string{"kimi-code", "kimicodecli"}},
	{info: Info{Key: "kiro", Name: "Kiro", UnicodeIcon: '◆', NerdIcon: '\U000f06a9', Color: rgb(168, 85, 247), Run: []string{"kiro-cli"}, IsAgent: true}, match: []string{"kiro-cli"}},
	{info: Info{Key: "hermes", Name: "Hermes", UnicodeIcon: '⟐', NerdIcon: '\U000f06a9', Color: rgb(250, 204, 21), Run: []string{"hermes"}, ModelFlag: "--model", ModelAliases: []string{"-m"}, IsAgent: true}},
	{info: Info{Key: "dsh-tui", Name: "DeepSeek", UnicodeIcon: '◉', NerdIcon: '\U000f06a9', Color: rgb(77, 107, 254), Run: []string{"dsh-tui"}, IsAgent: true}, match: []string{"deepseek"}},
	{info: Info{Key: "mastracode", Name: "Mastra Code", UnicodeIcon: '◇', NerdIcon: '\U000f06a9', Color: rgb(129, 140, 248), IsAgent: true}},
	{info: Info{Key: "qoder", Name: "Qoder", UnicodeIcon: '◎', NerdIcon: '\U000f06a9', Color: rgb(52, 211, 153), Run: []string{"qodercli"}, IsAgent: true}, match: []string{"qodercli"}},
	{info: Info{Key: "muse", Name: "Muse", UnicodeIcon: '♪', NerdIcon: '\U000f06a9', Color: rgb(244, 114, 182), IsAgent: true}},
	{info: Info{Key: "crush", Name: "Crush", UnicodeIcon: '♦', NerdIcon: '\U000f06a9', Color: rgb(236, 72, 153), Run: []string{"crush"}, IsAgent: true}},
	{info: Info{Key: "command-code", Name: "Command Code", UnicodeIcon: '⌘', NerdIcon: '\U000f06a9', Color: rgb(56, 189, 248), IsAgent: true}},
	{info: Info{Key: "prime-agent", Name: "Prime", UnicodeIcon: '▲', NerdIcon: '\U000f06a9', Color: rgb(99, 102, 241), IsAgent: true}},
	{info: Info{Key: "ollama", Name: "Ollama", UnicodeIcon: '◉', NerdIcon: '\U000f06a9', Color: rgb(226, 232, 240), IsAgent: true}},
	{info: Info{Key: "aider", Name: "Aider", UnicodeIcon: '❖', NerdIcon: '\U000f06a9', Color: rgb(74, 222, 128), Run: []string{"aider"}, ModelFlag: "--model", IsAgent: true}},

	// --- Editors & Tools ---
	{info: Info{Key: "nvim", Name: "Neovim", UnicodeIcon: '✎', NerdIcon: '\ue6ae', Color: rgb(87, 161, 67)}},
	{info: Info{Key: "vim", Name: "Vim", UnicodeIcon: '✎', NerdIcon: '\ue62b', Color: rgb(1, 151, 51)}, match: []string{"vi", "view"}},
	{info: Info{Key: "hx", Name: "Helix", UnicodeIcon: '✎', NerdIcon: '\ue6ae', Color: rgb(167, 139, 250)}, match: []string{"helix"}},
	{info: Info{Key: "emacs", Name: "Emacs", UnicodeIcon: 'λ', NerdIcon: '\ue632', Color: rgb(127, 90, 182)}},
	{info: Info{Key: "nano", Name: "nano", UnicodeIcon: '✎', NerdIcon: '\uf044', Color: rgb(214, 216, 219)}},
	{info: Info{Key: "lazygit", Name: "Lazygit", UnicodeIcon: '⎇', NerdIcon: '\ue702', Color: rgb(63, 143, 79)}, match: []string{"gitui", "tig"}},
	{info: Info{Key: "git", Name: "Git", UnicodeIcon: '⎇', NerdIcon: '\ue702', Color: rgb(240, 60, 46)}},
	{info: Info{Key: "gh", Name: "GitHub", UnicodeIcon: '⎇', NerdIcon: '\uf408', Color: rgb(226, 232, 240)}},
	{info: Info{Key: "htop", Name: "Activity", UnicodeIcon: '▤', NerdIcon: '\uf080', Color: rgb(167, 243, 196)}, match: []string{"btop", "top", "btm", "glances"}},
	{info: Info{Key: "ssh", Name: "SSH", UnicodeIcon: '⇄', NerdIcon: '\U000f08c0', Color: rgb(91, 75, 214)}, match: []string{"mosh", "et"}},
	{info: Info{Key: "tmux", Name: "tmux", UnicodeIcon: '⊞', NerdIcon: '\uebc8', Color: rgb(27, 185, 31)}, match: []string{"zellij", "screen"}},
	{info: Info{Key: "docker", Name: "Docker", UnicodeIcon: '⬡', NerdIcon: '\uf308', Color: rgb(36, 150, 237)}, match: []string{"docker-compose", "lazydocker", "podman"}},
	{info: Info{Key: "kubectl", Name: "Kubernetes", UnicodeIcon: '☸', NerdIcon: '\U000f10fe', Color: rgb(50, 108, 229)}, match: []string{"k9s", "helm", "minikube", "kind"}},

	// --- Languages & Runtimes ---
	{info: Info{Key: "go", Name: "Go", UnicodeIcon: '◈', NerdIcon: '\ue65e', Color: rgb(0, 173, 216)}},
	{info: Info{Key: "cargo", Name: "Cargo", UnicodeIcon: '⚙', NerdIcon: '\ue7a8', Color: rgb(247, 118, 142)}, match: []string{"rustc", "rustup"}},
	{info: Info{Key: "zig", Name: "Zig", UnicodeIcon: '↯', NerdIcon: '\ue6a9', Color: rgb(247, 164, 29)}},
	{info: Info{Key: "node", Name: "Node", UnicodeIcon: '⬡', NerdIcon: '\ue718', Color: rgb(95, 160, 78)}},
	{info: Info{Key: "bun", Name: "Bun", UnicodeIcon: '◉', NerdIcon: '\ue76f', Color: rgb(251, 240, 223)}, match: []string{"bunx"}},
	{info: Info{Key: "deno", Name: "Deno", UnicodeIcon: '◈', NerdIcon: '\ue7c0', Color: rgb(226, 232, 240)}},
	{info: Info{Key: "python", Name: "Python", UnicodeIcon: '◈', NerdIcon: '\ue73c', Color: rgb(55, 118, 171)}, match: []string{"python3", "ipython", "pytest", "uv", "uvx"}},
	{info: Info{Key: "npm", Name: "npm", UnicodeIcon: '▪', NerdIcon: '\ue71e', Color: rgb(203, 56, 55)}, match: []string{"npx", "pnpm", "yarn", "vite", "next", "vitest", "jest"}},
	{info: Info{Key: "psql", Name: "PostgreSQL", UnicodeIcon: '⛁', NerdIcon: '\ue76e', Color: rgb(65, 105, 225)}, match: []string{"postgres", "mysql", "sqlite3", "mongosh", "redis-cli"}},
}

// Override defines a user-supplied agent definition or override loaded from config.toml ([agents.<key>]).
// Setting ModelFlag or PromptFlag to "-" explicitly clears an inherited built-in flag.
type Override struct {
	Name          string
	Run           []string
	Aliases       []string
	UnicodeIcon   rune
	NerdIcon      rune
	ColorHex      string
	PromptFlag    string
	PromptAliases []string
	ModelFlag     string
	ModelAliases  []string
	Models        []string
	ResumeArgs    []string
	ContinueArgs  []string
	Disabled      bool
}

type catalogSnapshot struct {
	active   []entry
	byKey    map[string]Info
	byAlias  map[string]Info
	disabled map[string]bool
}

var (
	runtimeCatalog atomic.Pointer[catalogSnapshot]

	genericAgent = Info{Key: "agent", Name: "Agent", UnicodeIcon: '✦', NerdIcon: '\U000f06a9', Color: rgb(137, 180, 250), IsAgent: true}
	genericShell = Info{Key: "shell", Name: "Shell", UnicodeIcon: '❯', NerdIcon: '\uf489', Color: rgb(78, 201, 95), IsShell: true}
	genericProg  = Info{Key: "program", Name: "Terminal", UnicodeIcon: '▪', NerdIcon: '\ue795', Color: tcell.ColorDefault}
)

func init() {
	ApplyOverrides(nil)
}

func cloneInfo(in Info) Info {
	cp := in
	if len(in.Run) > 0 {
		cp.Run = append([]string(nil), in.Run...)
	}
	if len(in.PromptAliases) > 0 {
		cp.PromptAliases = append([]string(nil), in.PromptAliases...)
	}
	if len(in.ModelAliases) > 0 {
		cp.ModelAliases = append([]string(nil), in.ModelAliases...)
	}
	if len(in.Models) > 0 {
		cp.Models = append([]string(nil), in.Models...)
	}
	if len(in.ResumeArgs) > 0 {
		cp.ResumeArgs = append([]string(nil), in.ResumeArgs...)
	}
	if len(in.ContinueArgs) > 0 {
		cp.ContinueArgs = append([]string(nil), in.ContinueArgs...)
	}
	return cp
}

func parseHexColor(raw string) (tcell.Color, bool) {
	s := strings.TrimPrefix(strings.TrimSpace(raw), "#")
	if len(s) != 6 {
		return tcell.ColorDefault, false
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return tcell.ColorDefault, false
	}
	return rgb(int32((v>>16)&0xff), int32((v>>8)&0xff), int32(v&0xff)), true
}

// ResetOverrides restores the runtime program catalog to built-in defaults.
func ResetOverrides() {
	ApplyOverrides(nil)
}

var runnerSubcommands = map[string]bool{
	"run": true, "exec": true, "x": true, "dlx": true,
	"tool": true, "start": true, "test": true,
}

// autoAliasFromRun derives a safe detection alias from an override's Run argv.
// Never claims a shell, generic interpreter (bash, python3, npx, uv, pnpm, bun, yarn),
// or runner subcommand (run, exec, x, dlx, tool); for interpreter wrappers it scans past
// flags and runner subcommands to the actual target package/binary.
func autoAliasFromRun(run []string) string {
	if len(run) == 0 {
		return ""
	}
	first := strings.ToLower(baseExec(run[0]))
	if first == "" || shells[first] {
		return ""
	}
	if !interpreters[first] {
		return first
	}
	// Interpreter wrapper (e.g. `python3 -m pyagent`, `uv run pyagent`, `uv tool run foo`, `yarn dlx @acme/bot`):
	for _, arg := range run[1:] {
		if arg == "" || arg == "--" || strings.HasPrefix(arg, "-") {
			continue
		}
		cand := strings.ToLower(stripScriptExt(baseExec(arg)))
		if runnerSubcommands[cand] {
			continue
		}
		if cand == "" || shells[cand] || interpreters[cand] {
			return ""
		}
		return cand
	}
	return ""
}

// ApplyOverrides overlays user-configured [agents.<key>] entries onto the built-in catalog.
// Existing entries can be customized or disabled, and new custom agents can be added without modifying Go code.
func ApplyOverrides(overrides map[string]Override) {
	nextCatalog := make([]entry, len(catalog))
	indexByKey := make(map[string]int, len(catalog)+len(overrides))
	claimed := make(map[string]bool, len(catalog)*2)
	for i, e := range catalog {
		nextCatalog[i] = entry{
			info:  cloneInfo(e.info),
			match: append([]string(nil), e.match...),
		}
		k := strings.ToLower(e.info.Key)
		indexByKey[k] = i
		claimed[k] = true
		for _, a := range e.match {
			claimed[strings.ToLower(a)] = true
		}
	}

	nextDisabled := make(map[string]bool)
	if len(overrides) > 0 {
		keys := make([]string, 0, len(overrides))
		for k := range overrides {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, rawKey := range keys {
			k := strings.ToLower(strings.TrimSpace(rawKey))
			if k == "" {
				continue
			}
			ov := overrides[rawKey]
			if ov.Disabled {
				nextDisabled[k] = true
			}
			idx, exists := indexByKey[k]
			var ent entry
			if exists {
				ent = nextCatalog[idx]
			} else {
				ent = entry{
					info: Info{
						Key:         k,
						Name:        strings.TrimSpace(rawKey),
						UnicodeIcon: genericAgent.UnicodeIcon,
						NerdIcon:    genericAgent.NerdIcon,
						Color:       genericAgent.Color,
						IsAgent:     true,
					},
				}
			}
			if name := strings.TrimSpace(ov.Name); name != "" {
				ent.info.Name = name
			}
			if len(ov.Run) > 0 {
				ent.info.Run = append([]string(nil), ov.Run...)
				if bin := autoAliasFromRun(ov.Run); bin != "" && bin != k && !claimed[bin] {
					ent.match = append(ent.match, bin)
					claimed[bin] = true
				}
			}
			if ov.UnicodeIcon != 0 {
				ent.info.UnicodeIcon = ov.UnicodeIcon
			}
			if ov.NerdIcon != 0 {
				ent.info.NerdIcon = ov.NerdIcon
			}
			if col, ok := parseHexColor(ov.ColorHex); ok {
				ent.info.Color = col
			}
			if ov.PromptFlag == "-" {
				ent.info.PromptFlag = ""
				ent.info.PromptAliases = nil
			} else if pf := strings.TrimSpace(ov.PromptFlag); pf != "" {
				ent.info.PromptFlag = pf
			}
			if len(ov.PromptAliases) > 0 {
				ent.info.PromptAliases = append([]string(nil), ov.PromptAliases...)
			}
			if ov.ModelFlag == "-" {
				ent.info.ModelFlag = ""
				ent.info.ModelAliases = nil
			} else if mf := strings.TrimSpace(ov.ModelFlag); mf != "" {
				ent.info.ModelFlag = mf
			}
			if len(ov.ModelAliases) > 0 {
				ent.info.ModelAliases = append([]string(nil), ov.ModelAliases...)
			}
			if len(ov.Models) > 0 {
				ent.info.Models = append([]string(nil), ov.Models...)
			}
			if len(ov.ResumeArgs) == 1 && ov.ResumeArgs[0] == "-" {
				ent.info.ResumeArgs = nil
			} else if len(ov.ResumeArgs) > 0 {
				ent.info.ResumeArgs = append([]string(nil), ov.ResumeArgs...)
			}
			if len(ov.ContinueArgs) == 1 && ov.ContinueArgs[0] == "-" {
				ent.info.ContinueArgs = nil
			} else if len(ov.ContinueArgs) > 0 {
				ent.info.ContinueArgs = append([]string(nil), ov.ContinueArgs...)
			}
			for _, al := range ov.Aliases {
				na := strings.ToLower(strings.TrimSpace(al))
				// Never allow user aliases to hijack shells or generic interpreters.
				if na != "" && !shells[na] && !interpreters[na] {
					ent.match = append(ent.match, na)
					claimed[na] = true
				}
			}
			if exists {
				nextCatalog[idx] = ent
			} else {
				indexByKey[k] = len(nextCatalog)
				claimed[k] = true
				nextCatalog = append(nextCatalog, ent)
			}
		}
	}

	nextByKey := make(map[string]Info, len(nextCatalog))
	nextByAlias := make(map[string]Info, len(nextCatalog)*2)
	for _, e := range nextCatalog {
		k := strings.ToLower(e.info.Key)
		nextByKey[k] = e.info
		for _, a := range e.match {
			nextByAlias[strings.ToLower(a)] = e.info
		}
	}

	runtimeCatalog.Store(&catalogSnapshot{
		active:   nextCatalog,
		byKey:    nextByKey,
		byAlias:  nextByAlias,
		disabled: nextDisabled,
	})
}

// lookup resolves name against the immutable runtime snapshot with zero locks and zero allocations.
func lookup(name string) (Info, bool) {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return Info{}, false
	}
	snap := runtimeCatalog.Load()
	if snap == nil {
		return Info{}, false
	}
	// Cursor's CLI binary is named `agent`: prefer alias match over generic fallback.
	if info, ok := snap.byKey[lower]; ok && lower != "agent" {
		return info, true
	}
	if info, ok := snap.byAlias[lower]; ok {
		return info, true
	}
	return Info{}, false
}

func baseExec(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.LastIndexAny(s, "/\\"); idx >= 0 {
		s = s[idx+1:]
	}
	s = strings.TrimLeft(s, "-")
	if len(s) > 4 && strings.EqualFold(s[len(s)-4:], ".exe") {
		s = s[:len(s)-4]
	}
	return s
}

// interactiveShellForeground reports whether fg is a plain interactive shell
// (not running a command/script via -c or a script file) and returns its executable name.
func interactiveShellForeground(fg *hc.Foreground) (string, bool) {
	if fg == nil {
		return "", false
	}
	first := ""
	if len(fg.Argv) > 0 {
		first = baseExec(fg.Argv[0])
	}
	if first == "" {
		first = baseExec(fg.Name)
	}
	if first == "" || !shells[strings.ToLower(first)] {
		return "", false
	}
	// If argv has non-flag args or a -c / -ic / -lc command flag, the shell is running a command/script.
	if len(fg.Argv) > 1 {
		for _, arg := range fg.Argv[1:] {
			if arg == "" {
				continue
			}
			if strings.HasPrefix(arg, "-") {
				// Single-dash short flag bundle containing 'c' (e.g. -c, -ic, -lc) or --command.
				if arg == "--command" || (!strings.HasPrefix(arg, "--") && strings.ContainsRune(arg[1:], 'c')) {
					return "", false
				}
				continue
			}
			return "", false
		}
	}
	return first, true
}

// isActiveAgentStatus reports whether st represents an actively running/alerting agent state
// (as opposed to nil or a lingering idle/done state left behind after an agent exits back to a shell).
func isActiveAgentStatus(st *hc.Status) bool {
	if st == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(st.State)) {
	case "working", "blocked", "error":
		return true
	default:
		return false
	}
}

// Resolve identifies the running agent or program for a herdr-core Terminal,
// following the same resolution priority as herdr-app/src/programs.rs.
func Resolve(t *hc.Terminal) Info {
	if t == nil {
		return genericShell
	}

	// 0. If the live foreground process is a plain interactive shell and there is no active
	//    working/blocked/error status, revert cleanly to the shell icon/name (e.g. after exiting
	//    an agent harness that left behind `reported=true` or a lingering `idle` status).
	if shellName, ok := interactiveShellForeground(t.Foreground); ok && !isActiveAgentStatus(t.Status) {
		out := genericShell
		out.Name = shellName
		return out
	}

	activeReport := t.Status != nil

	// 1. Authoritative active OSC 7501 `app` self-report.
	if t.Status != nil && strings.TrimSpace(t.Status.App) != "" {
		appName := strings.TrimSpace(t.Status.App)
		if info, ok := lookup(appName); ok {
			return info
		}
		out := genericAgent
		out.Name = appName
		return out
	}

	// 2. Live foreground process argv / name (takes precedence over static launch template/argv
	//    so exiting an agent harness back into zsh/bash immediately reverts to the shell icon/name
	//    instead of staying stuck on generic "Agent" or the exited template).
	if t.Foreground != nil {
		if len(t.Foreground.Argv) > 0 {
			if info, ok := resolveArgv(t.Foreground.Argv, activeReport); ok {
				return info
			}
		}
		if t.Foreground.Name != "" {
			if info, ok := resolveArgv([]string{t.Foreground.Name}, activeReport); ok {
				return info
			}
		}
	}

	// 3. Template name if it maps to a known agent/program (when foreground is absent).
	if t.Template != nil && *t.Template != "" {
		if info, ok := lookup(*t.Template); ok {
			return info
		}
	}

	// 4. Terminal launch argv.
	if len(t.Argv) > 0 {
		if info, ok := resolveArgv(t.Argv, activeReport); ok {
			return info
		}
	}

	// 5. If the program is actively reporting OSC 7501 status without an app name, treat as agent.
	if activeReport {
		return genericAgent
	}
	return genericShell
}

func resolveArgv(argv []string, reported bool) (Info, bool) {
	if len(argv) == 0 {
		return Info{}, false
	}
	first := baseExec(argv[0])
	if first == "" {
		return Info{}, false
	}

	// Unwrap herdr-app shell wrappers: `zsh -ic '"$@"; exec "$0" -i' zsh <cmd>...`
	if len(argv) > 4 && shells[strings.ToLower(first)] && strings.HasPrefix(argv[1], "-") && strings.HasSuffix(argv[1], "c") &&
		(strings.Contains(argv[2], `"$@"`) || strings.Contains(argv[2], "$argv[2..]")) {
		return resolveArgv(argv[4:], reported)
	}

	// Unwrap command wrappers (`env FOO=1 ...`, `sudo -u bob ...`, `nice -n 10 ...`, `time ...`, `watch -n 2 ...`).
	firstLow := strings.ToLower(first)
	if commandWrappers[firstLow] {
		skipNext := false
		for i, arg := range argv[1:] {
			if skipNext {
				skipNext = false
				continue
			}
			if arg == "--" {
				if i+2 < len(argv) {
					return resolveArgv(argv[i+2:], reported)
				}
				break
			}
			if strings.HasPrefix(arg, "-") {
				if takesFlagValue(firstLow, arg) {
					skipNext = true
				}
				continue
			}
			if firstLow == "env" && strings.Contains(arg, "=") {
				continue
			}
			return resolveArgv(argv[i+1:], reported)
		}
	}

	// Unwrap interpreters (`node .../claude.js`, `npx codex`, `uvx --from aider-chat aider`, `python3 -X utf8 -m aider`).
	// Skip value-taking flags and runner subcommands; stop on inline-code flags (`-c`, `-e`/`--eval`/`-p`),
	// after a `-m <module>` target, or once we hit an unmatched script path/file so positional arguments
	// passed to user scripts (`python3 manage.py agent`, `python3 -m pytest tests/agent`, `node -e 1 codex`) never false-match.
	if interpreters[firstLow] {
		skipNext := false
		breakAfterNext := false
		for _, arg := range argv[1:] {
			if skipNext {
				skipNext = false
				continue
			}
			if arg == "--" {
				continue
			}
			if strings.HasPrefix(arg, "-") {
				if isInlineCodeFlag(firstLow, arg) {
					break
				}
				if (firstLow == "python" || firstLow == "python3") && arg == "-m" {
					breakAfterNext = true
					continue
				}
				if takesFlagValue(firstLow, arg) {
					skipNext = true
				}
				continue
			}
			b := baseExec(arg)
			stem := stripScriptExt(b)
			if !breakAfterNext && runnerSubcommands[strings.ToLower(b)] && !strings.ContainsAny(arg, `/\`) {
				continue
			}
			if info, ok := lookup(stem); ok && !interpreters[strings.ToLower(info.Key)] {
				return info, true
			}
			// Check top-level package dir inside package-install roots (`.../node_modules/@anthropic-ai/claude-code/...`).
			if info, ok := matchPackageInstallSegment(arg); ok {
				return info, true
			}
			if breakAfterNext || strings.ContainsAny(arg, `/\`) || stem != b {
				break
			}
		}
	}

	if info, ok := lookup(first); ok {
		return info, true
	}
	if shells[strings.ToLower(first)] {
		if reported {
			return genericAgent, true
		}
		out := genericShell
		out.Name = first
		return out, true
	}
	if reported {
		out := genericAgent
		out.Name = first
		return out, true
	}
	out := genericProg
	out.Key = strings.ToLower(first)
	out.Name = first
	return out, true
}

var commandWrappers = map[string]bool{
	"env": true, "sudo": true, "nice": true, "time": true, "watch": true,
}

// flagValueArgs lists flags that consume the next argv token as their value
// for command wrappers and script interpreters. `--flag=value` forms do not consume
// a separate token and are handled by checking for '='.
var flagValueArgs = map[string]map[string]bool{
	"sudo":    {"-u": true, "-g": true, "-h": true, "-p": true, "-C": true, "-D": true, "-r": true, "-t": true, "-U": true},
	"nice":    {"-n": true},
	"env":     {"-u": true, "-C": true, "-S": true},
	"watch":   {"-n": true},
	"time":    {"-f": true, "-o": true},
	"uv":      {"--from": true, "--with": true, "--with-requirements": true, "--python": true, "-p": true, "--index": true, "--extra-index-url": true},
	"uvx":     {"--from": true, "--with": true, "--with-requirements": true, "--python": true, "-p": true, "--index": true, "--extra-index-url": true},
	"npx":     {"-p": true, "--package": true},
	"pnpm":    {"-p": true, "--package": true},
	"bunx":    {"-p": true, "--package": true},
	"python":  {"-X": true, "-W": true},
	"python3": {"-X": true, "-W": true},
	"node":    {"-r": true, "--require": true, "--import": true, "--loader": true, "--experimental-loader": true},
	"bun":     {"-r": true, "--require": true, "--import": true, "--loader": true, "--experimental-loader": true},
	"deno":    {"-r": true, "--require": true, "--import": true, "--loader": true, "--experimental-loader": true},
}

func takesFlagValue(cmd, flag string) bool {
	if strings.Contains(flag, "=") {
		return false
	}
	return flagValueArgs[cmd][flag]
}

func isInlineCodeFlag(cmd, flag string) bool {
	if i := strings.IndexByte(flag, '='); i >= 0 {
		flag = flag[:i]
	}
	switch cmd {
	case "python", "python3":
		return flag == "-c"
	case "node", "bun", "deno":
		return flag == "-e" || flag == "--eval" || flag == "-p" || flag == "--print"
	}
	return false
}

// matchPackageInstallSegment matches ONLY the top-level package directory immediately
// following a known package-install root (node_modules, site-packages, dist-packages,
// .bun/install, .npm/_npx, pipx/venvs, uv/tools) — handling `@scope/pkg` and nested
// pnpm `node_modules` while preventing deeper library subdirectories (e.g.
// `node_modules/some-lib/agent/x.js`) or user folders (`~/workspace/gemini/...`) from matching.
func matchPackageInstallSegment(arg string) (Info, bool) {
	if !strings.ContainsAny(arg, `/\`) {
		return Info{}, false
	}
	segs := strings.Split(strings.ReplaceAll(arg, "\\", "/"), "/")
	for i, seg := range segs {
		low := strings.ToLower(seg)
		isRoot := false
		switch low {
		case "node_modules", "site-packages", "dist-packages":
			isRoot = true
		case "install":
			isRoot = i > 0 && strings.ToLower(segs[i-1]) == ".bun"
		case "_npx":
			isRoot = i > 0 && strings.ToLower(segs[i-1]) == ".npm"
		case "venvs":
			isRoot = i > 0 && strings.ToLower(segs[i-1]) == "pipx"
		case "tools":
			isRoot = i > 0 && strings.ToLower(segs[i-1]) == "uv"
		}
		if !isRoot || i+1 >= len(segs) {
			continue
		}
		pkgIdx := i + 1
		if strings.HasPrefix(segs[pkgIdx], "@") {
			pkgIdx++
			if pkgIdx >= len(segs) {
				continue
			}
		}
		if info, ok := lookup(stripScriptExt(segs[pkgIdx])); ok && info.IsAgent {
			return info, true
		}
	}
	return Info{}, false
}

func stripScriptExt(name string) string {
	ext := strings.ToLower(path.Ext(name))
	switch ext {
	case ".js", ".mjs", ".cjs", ".ts", ".py", ".rb":
		return name[:len(name)-len(ext)]
	default:
		return name
	}
}

// CleanTitle strips leading status/spinner glyphs (Braille spinners, bullets, "[!] ")
// from an OSC terminal title while preserving brackets and quotes, matching herdr-app.
func CleanTitle(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	runes := []rune(s)
	i := 0
	for i < len(runes) {
		r := runes[i]
		if unicode.IsLetter(r) || unicode.IsNumber(r) || r == '[' || r == '(' || r == '"' || r == '\'' || r == '`' {
			break
		}
		i++
	}
	s = strings.TrimSpace(string(runes[i:]))
	if strings.HasPrefix(s, "[ ! ] ") || strings.HasPrefix(s, "[ . ] ") {
		s = strings.TrimSpace(s[6:])
	}
	return s
}

// IsTellingTitle reports whether a terminal's OSC title adds useful context over a
// bare path, user@host prompt, terminal address, or bare program name.
func IsTellingTitle(rawTitle, addr string, prog Info) (string, bool) {
	cleaned := CleanTitle(rawTitle)
	if cleaned == "" {
		return "", false
	}
	// Strip only leading spinner/status glyphs (keeping ~/ or /) to detect shell path titles.
	trimmed := strings.TrimLeftFunc(strings.TrimSpace(rawTitle), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r) && r != '~' && r != '/'
	})
	if strings.HasPrefix(trimmed, "~/") || strings.HasPrefix(trimmed, "/") ||
		(len(trimmed) >= 3 && unicode.IsLetter(rune(trimmed[0])) && trimmed[1] == ':' && (trimmed[2] == '\\' || trimmed[2] == '/')) {
		return "", false
	}
	if strings.Contains(cleaned, "@") {
		return "", false
	}
	if cleaned == addr || strings.EqualFold(cleaned, prog.Name) || strings.EqualFold(cleaned, prog.Key) {
		return "", false
	}
	return cleaned, true
}

// AllCatalog returns all active program entries (for tests & verification).
func AllCatalog() []Info {
	snap := runtimeCatalog.Load()
	if snap == nil {
		return []Info{genericAgent, genericShell, genericProg}
	}
	out := make([]Info, 0, len(snap.active)+3)
	for _, e := range snap.active {
		out = append(out, cloneInfo(e.info))
	}
	out = append(out, genericAgent, genericShell, genericProg)
	return out
}

// ShellInfo returns the generic shell program metadata (used in Quick Agent Launcher).
func ShellInfo() Info {
	return genericShell
}

// LookupByName resolves a template or agent name to its catalog Info (falling back to genericAgent).
func LookupByName(name string) Info {
	if info, ok := lookup(name); ok {
		return info
	}
	out := genericAgent
	if s := strings.TrimSpace(name); s != "" {
		out.Name = s
	}
	return out
}

var agentsFirstOrder = []string{
	"claude", "codex", "antigravity", "gemini", "pi", "opencode",
	"cursor", "copilot", "amp", "aider", "grok", "goose",
}

func agentOrderRank(key string) int {
	for i, k := range agentsFirstOrder {
		if k == key {
			return i
		}
	}
	return len(agentsFirstOrder)
}

// StartableAgents returns every enabled agent in the catalog with a launch command,
// ordered with the most common agents first (matching herdr-app's new-menu).
func StartableAgents() []Info {
	snap := runtimeCatalog.Load()
	var out []Info
	if snap != nil {
		for _, e := range snap.active {
			if e.info.IsAgent && len(e.info.Run) > 0 && !snap.disabled[strings.ToLower(e.info.Key)] {
				out = append(out, cloneInfo(e.info))
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := agentOrderRank(out[i].Key), agentOrderRank(out[j].Key)
		if ri != rj {
			return ri < rj
		}
		return out[i].Key < out[j].Key
	})
	return out
}

// TroubleshootAgents returns the subset of StartableAgents verified to accept an
// interactive initial prompt (either via SupportsInteractivePrompt or an explicit PromptFlag).
// Agents whose CLIs interpret bare arguments as subcommands or filenames (e.g. amp, crush,
// aider, goose, kiro) are excluded so local troubleshooting launches never fail on argv parsing.
func TroubleshootAgents() []Info {
	all := StartableAgents()
	out := make([]Info, 0, len(all))
	for _, a := range all {
		if a.SupportsInteractivePrompt || strings.TrimSpace(a.PromptFlag) != "" {
			out = append(out, a)
		}
	}
	return out
}

// DetectLocalInstalled checks which startable agents are available on local PATH.
func DetectLocalInstalled(agents []Info) map[string]bool {
	found := make(map[string]bool, len(agents))
	for _, a := range agents {
		if len(a.Run) == 0 || a.Run[0] == "" {
			continue
		}
		if _, err := exec.LookPath(a.Run[0]); err == nil {
			found[a.Key] = true
		}
	}
	return found
}

// BuildRemoteDetectScript builds a POSIX shell script to check agent binaries on a remote machine
// via `hc`'s `machine.exec`.
func BuildRemoteDetectScript(agents []Info) string {
	var bins []string
	seen := make(map[string]bool)
	for _, a := range agents {
		if len(a.Run) == 0 || a.Run[0] == "" {
			continue
		}
		b := a.Run[0]
		if !seen[b] {
			seen[b] = true
			bins = append(bins, shellSingleQuote(b))
		}
	}
	if len(bins) == 0 {
		return "echo herdr-check-complete"
	}
	return "for c in " + strings.Join(bins, " ") + "; do command -v \"$c\" >/dev/null 2>&1 && printf 'herdr-has:%s\\n' \"$c\"; done; echo herdr-check-complete"
}

// ParseRemoteDetectOutput parses stdout from BuildRemoteDetectScript into an agent-key map.
func ParseRemoteDetectOutput(agents []Info, stdout string) (map[string]bool, bool) {
	complete := false
	hasBin := make(map[string]bool)
	for _, line := range strings.Split(stdout, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "herdr-check-complete" {
			complete = true
			continue
		}
		if idx := strings.Index(trimmed, "herdr-has:"); idx >= 0 {
			rest := trimmed[idx+len("herdr-has:"):]
			fields := strings.Fields(rest)
			if len(fields) > 0 {
				hasBin[fields[0]] = true
			}
		}
	}
	if !complete {
		return nil, false
	}
	found := make(map[string]bool)
	for _, a := range agents {
		if len(a.Run) > 0 && hasBin[a.Run[0]] {
			found[a.Key] = true
		}
	}
	return found, true
}

// LookupAgent resolves a catalog entry by canonical key or binary/alias (e.g. "agy", "claude").
func LookupAgent(keyOrBin string) (Info, bool) {
	info, ok := lookup(keyOrBin)
	if !ok || !info.IsAgent {
		return Info{}, false
	}
	return info, true
}

// unwrapAgentWrapper strips ship's interactive shell wrapper (`sh -ic '"$@"; ...' sh <cmd...>`)
// so flag inspection and model extraction operate on the underlying agent argv.
func unwrapAgentWrapper(argv []string) []string {
	for len(argv) > 4 {
		first := baseExec(argv[0])
		if shells[strings.ToLower(first)] && strings.HasPrefix(argv[1], "-") && strings.HasSuffix(argv[1], "c") &&
			(strings.Contains(argv[2], `"$@"`) || strings.Contains(argv[2], "$argv[2..]")) {
			argv = argv[4:]
			continue
		}
		break
	}
	return argv
}

func modelFlagsForArgv(argv []string) (flag string, aliases []string) {
	if info, ok := resolveArgv(argv, false); ok && info.ModelFlag != "" {
		return info.ModelFlag, info.ModelAliases
	}
	return "", nil
}

// SupportsModelFlag reports whether argv resolves to a known agent with a verified model CLI flag.
func SupportsModelFlag(argv []string) bool {
	flag, _ := modelFlagsForArgv(argv)
	return flag != ""
}

func argvHasModelFlag(argv []string, flag string, aliases []string) bool {
	isFlag := func(a string) bool {
		if a == flag || strings.HasPrefix(a, flag+"=") {
			return true
		}
		for _, al := range aliases {
			if a == al || strings.HasPrefix(a, al+"=") {
				return true
			}
		}
		return false
	}
	for _, a := range argv[1:] {
		if a == "--" {
			break
		}
		if isFlag(a) {
			return true
		}
	}
	return false
}

// ExtractModelFromArgv extracts the verified model flag value from a (possibly shell-wrapped) agent argv.
func ExtractModelFromArgv(argv []string) string {
	cmd := unwrapAgentWrapper(argv)
	if len(cmd) < 2 {
		return ""
	}
	flag, aliases := modelFlagsForArgv(cmd)
	if flag == "" {
		return ""
	}
	flags := append([]string{flag}, aliases...)
	for i := 1; i < len(cmd); i++ {
		a := cmd[i]
		if a == "--" {
			break
		}
		for _, f := range flags {
			if a == f && i+1 < len(cmd) {
				return strings.TrimSpace(cmd[i+1])
			}
			if strings.HasPrefix(a, f+"=") {
				return strings.TrimSpace(strings.TrimPrefix(a, f+"="))
			}
		}
	}
	return ""
}

// ApplyAgentOptions returns a copy of argv with an optional model flag (`--model <model>`),
// extra CLI arguments, and initial interactive task prompt appended without mutating argv.
func ApplyAgentOptions(argv []string, model string, extraArgs []string, task string) []string {
	if len(argv) == 0 {
		return nil
	}
	cmd := make([]string, 0, len(argv)+len(extraArgs)+4)
	cmd = append(cmd, argv...)
	if m := strings.TrimSpace(model); m != "" {
		flag, aliases := modelFlagsForArgv(cmd)
		if flag != "" && !argvHasModelFlag(cmd, flag, aliases) {
			cmd = append(cmd, flag, m)
		}
	}
	for _, a := range extraArgs {
		if t := strings.TrimSpace(a); t != "" {
			cmd = append(cmd, t)
		}
	}
	return AppendTaskPrompt(cmd, task)
}

// AppendTaskPrompt appends an initial interactive task prompt to an agent argv,
// inserting the agent's interactive prompt flag (e.g. `--prompt-interactive` for `agy`,
// `--interactive` for `copilot`, `--prompt` for `opencode`) when required.
func AppendTaskPrompt(argv []string, task string) []string {
	if len(argv) == 0 {
		return nil
	}
	cmd := make([]string, 0, len(argv)+2)
	cmd = append(cmd, argv...)
	t := strings.TrimSpace(task)
	if t == "" {
		return cmd
	}
	if info, ok := resolveArgv(argv, false); ok && info.PromptFlag != "" {
		last := argv[len(argv)-1]
		alreadyFlagged := last == info.PromptFlag || slices.Contains(info.PromptAliases, last)
		if !alreadyFlagged {
			cmd = append(cmd, info.PromptFlag)
		}
	}
	cmd = append(cmd, t)
	return cmd
}

// WrapAgentArgv wraps an agent command in an interactive shell so exiting the agent drops into
// a live shell in the same directory (matching herdr-app's unix_agent_argv), optionally passing
// an initial task prompt. `resolveArgv` unwraps this wrapper transparently.
func WrapAgentArgv(argv []string, task, machine string) []string {
	return WrapAgentArgvWithOptions(argv, "", nil, task, machine)
}

// WrapAgentArgvWithOptions wraps an agent command with optional model, extra args, and initial task prompt.
func WrapAgentArgvWithOptions(argv []string, model string, extraArgs []string, task, machine string) []string {
	cmd := ApplyAgentOptions(argv, model, extraArgs, task)
	if len(cmd) == 0 {
		return nil
	}
	if machine != "" {
		out := []string{"/bin/sh", "-lc", `"$@"; exec "${SHELL:-/bin/sh}" -i`, "/bin/sh"}
		return append(out, cmd...)
	}
	return wrapLocalUnixAgentArgv(os.Getenv("SHELL"), cmd, runtime.GOOS == "darwin")
}

func wrapLocalUnixAgentArgv(sh string, cmd []string, login bool) []string {
	sh = strings.TrimSpace(sh)
	if sh == "" {
		sh = "/bin/sh"
	}
	base := strings.ToLower(filepath.Base(sh))
	// Launch the fallback interactive shell as a child process rather than `exec`ing
	// in place after `-ic`/`-lic`: replacing the same PID re-runs interactive rc hooks
	// (such as tirith's protocol-v3 receipt registration) in a process that already
	// registered once during startup. The trailing `exit $?` / `exit $status` disables
	// bash/zsh/dash implicit tail-call exec optimization while preserving the child's
	// exit status.
	switch base {
	case "fish":
		mode := "-ic"
		script := "command $argv[2..]; $argv[1] -i; exit $status"
		if login {
			mode = "-lic"
			script = "command $argv[2..]; $argv[1] -li; exit $status"
		}
		out := []string{sh, mode, script, sh}
		return append(out, cmd...)
	case "sh", "bash", "zsh", "dash", "ksh":
		mode := "-ic"
		script := `"$@"; "$0" -i; exit $?`
		if login {
			mode = "-lic"
			script = `"$@"; "$0" -li; exit $?`
		}
		out := []string{sh, mode, script, sh}
		return append(out, cmd...)
	default:
		out := []string{"/bin/sh", "-c", `"$@"; exec "$0" -i`, sh}
		return append(out, cmd...)
	}
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}
