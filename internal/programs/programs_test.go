package programs

import (
	"reflect"
	"strings"
	"testing"

	"github.com/mattn/go-runewidth"

	"github.com/jmmaranan/ship-herdr/internal/hc"
)

func TestAllUnicodeIconsAreSingleCellWidth(t *testing.T) {
	for _, info := range AllCatalog() {
		w := runewidth.RuneWidth(info.UnicodeIcon)
		if w != 1 {
			t.Errorf("program %q UnicodeIcon %q (U+%04X) has width %d, want 1", info.Key, info.UnicodeIcon, info.UnicodeIcon, w)
		}
	}
}

func TestResolveAgentsShellsAndWrappers(t *testing.T) {
	cases := []struct {
		name      string
		term      hc.Terminal
		wantKey   string
		wantAgent bool
	}{
		{
			name:      "osc 7501 app claude-code",
			term:      hc.Terminal{Address: "t1", Reported: true, Status: &hc.Status{State: "working", App: "claude-code"}},
			wantKey:   "claude",
			wantAgent: true,
		},
		{
			name:      "foreground node running codex",
			term:      hc.Terminal{Address: "t2", Foreground: &hc.Foreground{Name: "node", Argv: []string{"node", "/usr/bin/codex.js"}}},
			wantKey:   "codex",
			wantAgent: true,
		},
		{
			name:      "herdr-app shell wrapper launching gemini",
			term:      hc.Terminal{Address: "t3", Argv: []string{"zsh", "-ic", `"$@"; exec "$0" -i`, "zsh", "gemini"}},
			wantKey:   "gemini",
			wantAgent: true,
		},
		{
			name:      "cursor agent alias wins over generic agent",
			term:      hc.Terminal{Address: "t4", Foreground: &hc.Foreground{Name: "agent"}},
			wantKey:   "cursor",
			wantAgent: true,
		},
		{
			name:      "plain zsh shell",
			term:      hc.Terminal{Address: "t5", Foreground: &hc.Foreground{Name: "-zsh"}},
			wantKey:   "shell",
			wantAgent: false,
		},
		{
			name:      "neovim editor",
			term:      hc.Terminal{Address: "t6", Foreground: &hc.Foreground{Name: "nvim"}},
			wantKey:   "nvim",
			wantAgent: false,
		},
		{
			name: "exited agent back in interactive zsh with reported=true",
			term: hc.Terminal{
				Address:    "t7",
				Reported:   true,
				Status:     nil,
				Argv:       []string{"zsh", "-ic", `"$@"; exec "$0" -i`, "zsh", "claude"},
				Foreground: &hc.Foreground{Name: "-zsh", Argv: []string{"-zsh"}},
			},
			wantKey:   "shell",
			wantAgent: false,
		},
		{
			name: "exited agent back in interactive zsh with lingering idle status",
			term: hc.Terminal{
				Address:    "t8",
				Reported:   true,
				Status:     &hc.Status{State: "idle"},
				Argv:       []string{"zsh", "-ic", `"$@"; exec "$0" -i`, "zsh", "gemini"},
				Foreground: &hc.Foreground{Name: "zsh", Argv: []string{"/bin/zsh", "-i"}},
			},
			wantKey:   "shell",
			wantAgent: false,
		},
		{
			name: "exited agent back in interactive bash with stale app+idle status",
			term: hc.Terminal{
				Address:    "t9",
				Reported:   true,
				Status:     &hc.Status{State: "idle", App: "claude"},
				Foreground: &hc.Foreground{Name: "bash", Argv: []string{"-bash"}},
			},
			wantKey:   "shell",
			wantAgent: false,
		},
		{
			name: "active blocked OSC 7501 status on shell stays agent",
			term: hc.Terminal{
				Address:    "t10",
				Reported:   true,
				Status:     &hc.Status{State: "blocked", Message: "Allow tool?"},
				Foreground: &hc.Foreground{Name: "sh", Argv: []string{"/bin/sh"}},
			},
			wantKey:   "agent",
			wantAgent: true,
		},
	}

	for _, tc := range cases {
		got := Resolve(&tc.term)
		if got.Key != tc.wantKey || got.IsAgent != tc.wantAgent {
			t.Errorf("%s: got key=%q isAgent=%v, want key=%q isAgent=%v", tc.name, got.Key, got.IsAgent, tc.wantKey, tc.wantAgent)
		}
		if tc.wantKey == "shell" && (got.UnicodeIcon != '❯' || !got.IsShell) {
			t.Errorf("%s: expected shell icon '❯' and IsShell=true, got %+v", tc.name, got)
		}
	}
}

func TestCleanAndTellingTitle(t *testing.T) {
	claude, _ := lookup("claude")
	if got, ok := IsTellingTitle("⠋ Fix auth race condition", "t1", claude); !ok || got != "Fix auth race condition" {
		t.Fatalf("expected cleaned title, got %q ok=%v", got, ok)
	}
	if _, ok := IsTellingTitle("~/workspace/app", "t1", claude); ok {
		t.Fatalf("path title should not be considered telling")
	}
	if _, ok := IsTellingTitle("user@host: ~/repo", "t1", claude); ok {
		t.Fatalf("user@host title should not be considered telling")
	}
	if _, ok := IsTellingTitle("Claude Code", "t1", claude); ok {
		t.Fatalf("bare program name should not override base")
	}
}

func TestStartableAgentsOrderAndWrapArgv(t *testing.T) {
	agents := StartableAgents()
	if len(agents) < 10 {
		t.Fatalf("expected at least 10 startable agents, got %d", len(agents))
	}
	wantPrefix := []string{"claude", "codex", "antigravity", "gemini", "pi", "opencode"}
	for i, want := range wantPrefix {
		if agents[i].Key != want {
			t.Errorf("agents[%d].Key = %q, want %q", i, agents[i].Key, want)
		}
		if len(agents[i].Run) == 0 || !agents[i].IsAgent {
			t.Errorf("agent %q missing Run or IsAgent", agents[i].Key)
		}
	}

	// Local wrapper preserves task prompt and unwraps cleanly in Resolve.
	wrapped := WrapAgentArgv([]string{"claude"}, "fix the race", "")
	if len(wrapped) < 6 || wrapped[len(wrapped)-1] != "fix the race" {
		t.Fatalf("unexpected local wrapped argv: %#v", wrapped)
	}
	if resolved := Resolve(&hc.Terminal{Argv: wrapped}); resolved.Key != "claude" || !resolved.IsAgent {
		t.Fatalf("expected Resolve to unwrap local wrapper to claude, got %+v", resolved)
	}

	// Remote wrapper uses /bin/sh -lc and unwraps cleanly in Resolve.
	remote := WrapAgentArgv([]string{"codex"}, "", "devbox")
	if len(remote) < 5 || remote[0] != "/bin/sh" || remote[1] != "-lc" {
		t.Fatalf("unexpected remote wrapped argv: %#v", remote)
	}
	if resolved := Resolve(&hc.Terminal{Argv: remote}); resolved.Key != "codex" || !resolved.IsAgent {
		t.Fatalf("expected Resolve to unwrap remote wrapper to codex, got %+v", resolved)
	}

	// Fish wrapper unwraps cleanly too.
	fish := wrapLocalUnixAgentArgv("/usr/bin/fish", []string{"gemini", "hello"}, false)
	if len(fish) < 6 || fish[0] != "/usr/bin/fish" || fish[1] != "-ic" {
		t.Fatalf("unexpected fish wrapped argv: %#v", fish)
	}
	if resolved := Resolve(&hc.Terminal{Argv: fish}); resolved.Key != "gemini" || !resolved.IsAgent {
		t.Fatalf("expected Resolve to unwrap fish wrapper to gemini, got %+v", resolved)
	}
}

func TestRemoteDetectScriptAndParseOutput(t *testing.T) {
	agents := StartableAgents()
	script := BuildRemoteDetectScript(agents)
	if len(script) == 0 {
		t.Fatalf("empty detect script")
	}

	stdout := "herdr-has:claude\nherdr-has:gemini\nherdr-check-complete\n"
	found, ok := ParseRemoteDetectOutput(agents, stdout)
	if !ok {
		t.Fatalf("expected ParseRemoteDetectOutput ok=true")
	}
	if !found["claude"] || !found["gemini"] || found["codex"] {
		t.Fatalf("unexpected detected set: %#v", found)
	}

	if _, ok := ParseRemoteDetectOutput(agents, "herdr-has:claude\n"); ok {
		t.Fatalf("expected incomplete output without marker to return ok=false")
	}
}

func TestAppendTaskPromptAndAgentFlags(t *testing.T) {
	cases := []struct {
		name string
		argv []string
		task string
		want []string
	}{
		{
			name: "agy inserts --prompt-interactive",
			argv: []string{"agy"},
			task: "Any other herdr-core tui clients",
			want: []string{"agy", "--prompt-interactive", "Any other herdr-core tui clients"},
		},
		{
			name: "agy with path and extra flags inserts --prompt-interactive",
			argv: []string{"/usr/local/bin/agy", "--model", "gemini"},
			task: "Audit diff",
			want: []string{"/usr/local/bin/agy", "--model", "gemini", "--prompt-interactive", "Audit diff"},
		},
		{
			name: "agy wrapped via env inserts --prompt-interactive",
			argv: []string{"env", "FOO=1", "agy"},
			task: "Check race",
			want: []string{"env", "FOO=1", "agy", "--prompt-interactive", "Check race"},
		},
		{
			name: "agy already ending in -i does not duplicate flag",
			argv: []string{"agy", "-i"},
			task: "Check race",
			want: []string{"agy", "-i", "Check race"},
		},
		{
			name: "agy already ending in --prompt-interactive does not duplicate flag",
			argv: []string{"agy", "--prompt-interactive"},
			task: "Check race",
			want: []string{"agy", "--prompt-interactive", "Check race"},
		},
		{
			name: "agy already ending in --prompt does not append --prompt-interactive",
			argv: []string{"agy", "--prompt"},
			task: "Check race",
			want: []string{"agy", "--prompt", "Check race"},
		},
		{
			name: "agy already ending in -p does not append --prompt-interactive",
			argv: []string{"agy", "-p"},
			task: "Check race",
			want: []string{"agy", "-p", "Check race"},
		},
		{
			name: "copilot inserts --interactive",
			argv: []string{"copilot"},
			task: "Fix bug",
			want: []string{"copilot", "--interactive", "Fix bug"},
		},
		{
			name: "copilot already ending in -i does not duplicate flag",
			argv: []string{"copilot", "-i"},
			task: "Fix bug",
			want: []string{"copilot", "-i", "Fix bug"},
		},
		{
			name: "opencode inserts --prompt",
			argv: []string{"opencode"},
			task: "Summarize repo",
			want: []string{"opencode", "--prompt", "Summarize repo"},
		},
		{
			name: "opencode already ending in --prompt does not duplicate flag",
			argv: []string{"opencode", "--prompt"},
			task: "Summarize repo",
			want: []string{"opencode", "--prompt", "Summarize repo"},
		},
		{
			name: "claude keeps positional prompt",
			argv: []string{"claude"},
			task: "Fix tests",
			want: []string{"claude", "Fix tests"},
		},
		{
			name: "codex keeps positional prompt",
			argv: []string{"codex", "--no-daemon"},
			task: "Fix tests",
			want: []string{"codex", "--no-daemon", "Fix tests"},
		},
		{
			name: "empty or whitespace task leaves argv untouched",
			argv: []string{"agy"},
			task: "   ",
			want: []string{"agy"},
		},
		{
			name: "empty argv returns nil",
			argv: nil,
			task: "hello",
			want: nil,
		},
	}

	for _, tc := range cases {
		orig := append([]string(nil), tc.argv...)
		got := AppendTaskPrompt(tc.argv, tc.task)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: AppendTaskPrompt(%#v, %q) = %#v, want %#v", tc.name, tc.argv, tc.task, got, tc.want)
		}
		if !reflect.DeepEqual(tc.argv, orig) {
			t.Errorf("%s: AppendTaskPrompt mutated input slice: got %#v, want %#v", tc.name, tc.argv, orig)
		}
	}
}

func TestWrapAgentArgvAvoidsSamePIDDoubleInteractiveExec(t *testing.T) {
	for _, tc := range []struct {
		sh    string
		login bool
		want  string
	}{
		{sh: "/usr/bin/bash", login: false, want: `"$@"; "$0" -i; exit $?`},
		{sh: "/bin/zsh", login: true, want: `"$@"; "$0" -li; exit $?`},
		{sh: "/usr/bin/fish", login: false, want: "command $argv[2..]; $argv[1] -i; exit $status"},
		{sh: "/usr/bin/fish", login: true, want: "command $argv[2..]; $argv[1] -li; exit $status"},
	} {
		got := wrapLocalUnixAgentArgv(tc.sh, []string{"agy", "--prompt-interactive", "hello"}, tc.login)
		if len(got) < 7 {
			t.Fatalf("%s: unexpected wrapped argv %#v", tc.sh, got)
		}
		if got[2] != tc.want {
			t.Errorf("%s (login=%v): script = %q, want %q", tc.sh, tc.login, got[2], tc.want)
		}
		if strings.Contains(got[2], "exec ") {
			t.Errorf("%s (login=%v): script must not exec in place after -ic/-lic (re-runs interactive hooks in same PID): %q", tc.sh, tc.login, got[2])
		}
		if resolved := Resolve(&hc.Terminal{Argv: got}); resolved.Key != "antigravity" || !resolved.IsAgent {
			t.Errorf("%s: expected Resolve to unwrap to antigravity, got %+v", tc.sh, resolved)
		}
	}

	// Verify WrapAgentArgv passes --prompt-interactive for agy on both local and remote.
	for _, machine := range []string{"", "devbox"} {
		wrapped := WrapAgentArgv([]string{"agy"}, "Any other herdr-core tui clients", machine)
		n := len(wrapped)
		if n < 7 || wrapped[n-3] != "agy" || wrapped[n-2] != "--prompt-interactive" || wrapped[n-1] != "Any other herdr-core tui clients" {
			t.Fatalf("machine=%q: unexpected wrapped agy argv: %#v", machine, wrapped)
		}
		if resolved := Resolve(&hc.Terminal{Argv: wrapped}); resolved.Key != "antigravity" || !resolved.IsAgent {
			t.Fatalf("machine=%q: expected Resolve to unwrap to antigravity, got %+v", machine, resolved)
		}
	}
}

func TestApplyAgentOptionsAndExtractModel(t *testing.T) {
	// 1. Applies --model, extra args, and agent-specific interactive prompt flag without mutating input.
	base := []string{"agy"}
	got := ApplyAgentOptions(base, "gemini-3.1-pro", []string{"--yolo"}, "Implement OAuth")
	want := []string{"agy", "--model", "gemini-3.1-pro", "--yolo", "--prompt-interactive", "Implement OAuth"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ApplyAgentOptions(agy) = %#v, want %#v", got, want)
	}
	if len(base) != 1 {
		t.Fatalf("ApplyAgentOptions mutated base slice: %#v", base)
	}

	// 2. Does not duplicate --model if caller already passed --model or -m.
	withExisting := ApplyAgentOptions([]string{"claude", "--model", "sonnet"}, "opus", nil, "Review diff")
	wantExisting := []string{"claude", "--model", "sonnet", "Review diff"}
	if !reflect.DeepEqual(withExisting, wantExisting) {
		t.Fatalf("ApplyAgentOptions dedup = %#v, want %#v", withExisting, wantExisting)
	}
	withShort := ApplyAgentOptions([]string{"codex", "-m=o3"}, "gpt-5.4", nil, "")
	if !reflect.DeepEqual(withShort, []string{"codex", "-m=o3"}) {
		t.Fatalf("ApplyAgentOptions short -m dedup = %#v", withShort)
	}

	// 3. ExtractModelFromArgv extracts from bare argv and shell-wrapped argv.
	wrapped := WrapAgentArgvWithOptions([]string{"claude"}, "opus", nil, "audit", "devbox")
	if m := ExtractModelFromArgv(wrapped); m != "opus" {
		t.Fatalf("ExtractModelFromArgv(wrapped) = %q, want %q", m, "opus")
	}
	if m := ExtractModelFromArgv([]string{"codex", "-m=gpt-5.4"}); m != "gpt-5.4" {
		t.Fatalf("ExtractModelFromArgv(-m=) = %q, want %q", m, "gpt-5.4")
	}
	if m := ExtractModelFromArgv([]string{"claude", "--", "--model", "ignored"}); m != "" {
		t.Fatalf("ExtractModelFromArgv after -- should be empty, got %q", m)
	}

	// 4. Non-model `-m` flags (amp -m rush = --mode, aider -m = --message) must NOT be misparsed or block --model.
	if m := ExtractModelFromArgv([]string{"amp", "-m", "rush"}); m != "" {
		t.Fatalf("amp -m rush is --mode, not --model; got %q", m)
	}
	if m := ExtractModelFromArgv(WrapAgentArgv([]string{"amp", "-m", "rush"}, "", "devbox")); m != "" {
		t.Fatalf("wrapped amp -m rush must not extract model; got %q", m)
	}
	if m := ExtractModelFromArgv([]string{"aider", "-m", "fix the bug"}); m != "" {
		t.Fatalf("aider -m is --message, not --model; got %q", m)
	}
	ampGot := ApplyAgentOptions([]string{"amp", "-m", "rush"}, "opus", nil, "")
	if !reflect.DeepEqual(ampGot, []string{"amp", "-m", "rush", "--model", "opus"}) {
		t.Fatalf("ApplyAgentOptions(amp -m rush, opus) = %#v, want --model appended", ampGot)
	}

	// 5. Unknown/non-model programs (htop, crush, kiro-cli) must NEVER receive --model.
	for _, argv := range [][]string{{"htop"}, {"bash"}, {"crush"}, {"kiro-cli"}} {
		if SupportsModelFlag(argv) {
			t.Errorf("SupportsModelFlag(%#v) = true, want false", argv)
		}
		if got := ApplyAgentOptions(argv, "opus", nil, ""); !reflect.DeepEqual(got, argv) {
			t.Errorf("ApplyAgentOptions(%#v, opus) = %#v, want unchanged", argv, got)
		}
	}
}

func TestApplyOverridesCustomAndBuiltIn(t *testing.T) {
	defer ResetOverrides()

	ApplyOverrides(map[string]Override{
		"mybot": {
			Name:         "MyBot",
			Run:          []string{"mybot-cli", "--chat"},
			Aliases:      []string{"mb"},
			UnicodeIcon:  '★',
			ColorHex:     "#ff8800",
			ModelFlag:    "--model",
			ModelAliases: []string{"-m"},
			PromptFlag:   "--task",
			Models:       []string{"fast", "deep"},
		},
		"claude": {
			ModelFlag: "-", // explicitly disable built-in --model
		},
		"aider": {
			Disabled: true, // hide from StartableAgents
		},
	})

	// Custom agent resolves by key, alias, and Run binary, and supports --model / --task.
	info, ok := LookupAgent("mybot")
	if !ok || info.Name != "MyBot" || info.UnicodeIcon != '★' || info.ModelFlag != "--model" {
		t.Fatalf("LookupAgent(mybot) = %+v ok=%v", info, ok)
	}
	if byBin, ok := LookupAgent("mybot-cli"); !ok || byBin.Key != "mybot" {
		t.Fatalf("LookupAgent(mybot-cli) = %+v ok=%v", byBin, ok)
	}
	if byAl, ok := LookupAgent("mb"); !ok || byAl.Key != "mybot" {
		t.Fatalf("LookupAgent(mb) = %+v ok=%v", byAl, ok)
	}
	argv := ApplyAgentOptions([]string{"mybot-cli"}, "deep", nil, "audit")
	if !reflect.DeepEqual(argv, []string{"mybot-cli", "--model", "deep", "--task", "audit"}) {
		t.Fatalf("ApplyAgentOptions(mybot-cli) = %#v", argv)
	}
	if got := ExtractModelFromArgv([]string{"mybot-cli", "-m", "fast"}); got != "fast" {
		t.Fatalf("ExtractModelFromArgv(mybot-cli -m fast) = %q, want fast", got)
	}

	// Built-in claude ModelFlag disabled via "-".
	if SupportsModelFlag([]string{"claude"}) {
		t.Fatalf("expected claude SupportsModelFlag == false when overridden with '-'")
	}

	// Disabled aider omitted from StartableAgents; custom mybot included.
	foundMyBot, foundAider := false, false
	for _, ag := range StartableAgents() {
		if ag.Key == "mybot" {
			foundMyBot = true
		}
		if ag.Key == "aider" {
			foundAider = true
		}
	}
	if !foundMyBot || foundAider {
		t.Fatalf("StartableAgents: foundMyBot=%v foundAider=%v", foundMyBot, foundAider)
	}

	// ResetOverrides restores defaults cleanly.
	ResetOverrides()
	if !SupportsModelFlag([]string{"claude"}) {
		t.Fatalf("expected ResetOverrides to restore claude ModelFlag")
	}
	if _, ok := LookupAgent("mybot"); ok {
		t.Fatalf("expected ResetOverrides to remove custom mybot")
	}
}

func TestApplyOverridesNeverHijacksShellsOrInterpreters(t *testing.T) {
	defer ResetOverrides()

	ApplyOverrides(map[string]Override{
		"pyagent": {
			Name:    "PyAgent",
			Run:     []string{"python3", "-m", "pyagent"},
			Aliases: []string{"python3"}, // must be ignored
		},
		"wrap": {
			Name:    "WrapTool",
			Run:     []string{"bash", "-lc", "my-tool"},
			Aliases: []string{"bash"}, // must be ignored
		},
		"myagent": {
			Name: "MyAgent",
			Run:  []string{"npx", "my-agent"},
		},
		"uvbot": {
			Name: "UVBot",
			Run:  []string{"uv", "run", "uvbot-cli"},
		},
		"dlxbot": {
			Name: "DlxBot",
			Run:  []string{"yarn", "dlx", "@acme/dlx-bot"},
		},
		"toolbot": {
			Name: "ToolBot",
			Run:  []string{"uv", "tool", "run", "tool-bot"},
		},
	})

	// Plain python, bash, unrelated npx/uv/pnpm/bun/yarn commands must NOT be hijacked.
	if got := Resolve(&hc.Terminal{Foreground: &hc.Foreground{Name: "python3", Argv: []string{"python3", "manage.py", "runserver"}}}); got.Key != "python" || got.IsAgent {
		t.Fatalf("python3 manage.py hijacked: got %+v", got)
	}
	if got := Resolve(&hc.Terminal{Argv: []string{"bash"}}); got.Key != "shell" || got.IsAgent {
		t.Fatalf("bash hijacked: got %+v", got)
	}
	if got := Resolve(&hc.Terminal{Foreground: &hc.Foreground{Name: "npx", Argv: []string{"npx", "some-other-tool"}}}); got.Key == "myagent" || got.IsAgent {
		t.Fatalf("npx some-other-tool hijacked: got %+v", got)
	}
	if got := Resolve(&hc.Terminal{Foreground: &hc.Foreground{Name: "uv", Argv: []string{"uv", "run", "pytest"}}}); got.Key != "python" || got.IsAgent {
		t.Fatalf("uv run pytest hijacked: got %+v", got)
	}
	if got := Resolve(&hc.Terminal{Foreground: &hc.Foreground{Name: "pnpm", Argv: []string{"pnpm", "run", "build"}}}); got.Key != "npm" || got.IsAgent {
		t.Fatalf("pnpm run build hijacked: got %+v", got)
	}
	if got := Resolve(&hc.Terminal{Foreground: &hc.Foreground{Name: "bun", Argv: []string{"bun", "run", "dev"}}}); got.Key != "bun" || got.IsAgent {
		t.Fatalf("bun run dev hijacked: got %+v", got)
	}
	if got := Resolve(&hc.Terminal{Foreground: &hc.Foreground{Name: "yarn", Argv: []string{"yarn", "dlx", "create-vite"}}}); got.Key != "npm" || got.IsAgent {
		t.Fatalf("yarn dlx create-vite hijacked: got %+v", got)
	}

	// Actual wrapper targets still resolve to their custom agents.
	if got := Resolve(&hc.Terminal{Foreground: &hc.Foreground{Name: "npx", Argv: []string{"npx", "my-agent"}}}); got.Key != "myagent" || !got.IsAgent {
		t.Fatalf("expected npx my-agent -> myagent, got %+v", got)
	}
	if got := Resolve(&hc.Terminal{Foreground: &hc.Foreground{Name: "python3", Argv: []string{"python3", "-m", "pyagent"}}}); got.Key != "pyagent" || !got.IsAgent {
		t.Fatalf("expected python3 -m pyagent -> pyagent, got %+v", got)
	}
	if got := Resolve(&hc.Terminal{Foreground: &hc.Foreground{Name: "uv", Argv: []string{"uv", "run", "uvbot-cli"}}}); got.Key != "uvbot" || !got.IsAgent {
		t.Fatalf("expected uv run uvbot-cli -> uvbot, got %+v", got)
	}
	if got := Resolve(&hc.Terminal{Foreground: &hc.Foreground{Name: "uv", Argv: []string{"uv", "tool", "run", "tool-bot"}}}); got.Key != "toolbot" || !got.IsAgent {
		t.Fatalf("expected uv tool run tool-bot -> toolbot, got %+v", got)
	}
	if got := Resolve(&hc.Terminal{Foreground: &hc.Foreground{Name: "yarn", Argv: []string{"yarn", "dlx", "@acme/dlx-bot"}}}); got.Key != "dlxbot" || !got.IsAgent {
		t.Fatalf("expected yarn dlx @acme/dlx-bot -> dlxbot, got %+v", got)
	}
}

func TestResolveArgvGenericPathSegmentsDoNotFalseMatchAgents(t *testing.T) {
	// Ordinary project/user directory names and script positional args must not hijack unrelated scripts.
	nonAgents := []struct {
		argv    []string
		wantKey string
	}{
		{[]string{"node", "/opt/agent/bin/myjs.js"}, "node"},
		{[]string{"python3", "/home/alice/work/agent/run.py"}, "python"},
		{[]string{"node", `C:\work\agent\server.js`}, "node"},
		{[]string{"python3", "/home/pi/app.py"}, "python"},
		{[]string{"node", "/home/dev/workspace/gemini/ship-herdr/scripts/build.js"}, "node"},
		{[]string{"python3", "/home/dev/src/claude/tools/lint.py"}, "python"},
		{[]string{"node", "/home/dev/src/codex/scripts/gen.js"}, "node"},
		{[]string{"python3", "/home/goose/app.py"}, "python"},
		{[]string{"python3", "manage.py", "agent"}, "python"},
		{[]string{"node", "cli.js", "codex"}, "node"},
		{[]string{"python3", "run.py", "claude", "--help"}, "python"},
		{[]string{"node", "/home/dev/proj/node_modules/some-lib/agent/x.js"}, "node"},
		{[]string{"python3", "-m", "pytest", "tests/agent"}, "python"},
		{[]string{"python3", "-m", "pytest", "-k", "codex"}, "python"},
		{[]string{"python3", "-c", "print(1)", "claude"}, "python"},
		{[]string{"node", "-e", "1", "codex"}, "node"},
		{[]string{"bun", "--eval", "console.log(1)", "claude"}, "bun"},
	}
	for _, tc := range nonAgents {
		got := Resolve(&hc.Terminal{Foreground: &hc.Foreground{Name: tc.argv[0], Argv: tc.argv}})
		if got.IsAgent || got.Key != tc.wantKey {
			t.Errorf("Resolve(%v) = {Key:%q IsAgent:%v}, want {Key:%q IsAgent:false}", tc.argv, got.Key, got.IsAgent, tc.wantKey)
		}
	}

	// Explicit executable basenames, wrapper/value-flag invocations, and package-install paths still resolve to agents.
	agents := []struct {
		argv    []string
		wantKey string
	}{
		{[]string{"agent"}, "cursor"},
		{[]string{"/usr/local/bin/agent"}, "cursor"},
		{[]string{"cursor-agent"}, "cursor"},
		{[]string{"node", "/opt/tools/bin/agent.js"}, "cursor"},
		{[]string{"pi"}, "pi"},
		{[]string{"node", "/usr/lib/node_modules/@earendil-works/pi-coding-agent/dist/cli.js"}, "pi"},
		{[]string{"env", "NODE_ENV=prod", "node", "/usr/lib/node_modules/@anthropic-ai/claude-code/cli.js"}, "claude"},
		{[]string{"node", "/usr/lib/node_modules/@anthropic-ai/claude-code/cli.js"}, "claude"},
		{[]string{"node", "/usr/lib/node_modules/@google/gemini-cli/dist/index.js"}, "gemini"},
		{[]string{"uvx", "--from", "aider-chat", "aider"}, "aider"},
		{[]string{"uv", "run", "--with", "rich", "aider"}, "aider"},
		{[]string{"uv", "tool", "run", "--python", "3.12", "aider"}, "aider"},
		{[]string{"python3", "-X", "utf8", "-m", "aider"}, "aider"},
		{[]string{"node", "--require", "dotenv/config", "/usr/lib/node_modules/@anthropic-ai/claude-code/cli.js"}, "claude"},
		{[]string{"sudo", "-u", "bob", "claude"}, "claude"},
		{[]string{"nice", "-n", "10", "codex"}, "codex"},
		{[]string{"env", "-u", "FOO", "claude"}, "claude"},
		{[]string{"watch", "-n", "2", "codex"}, "codex"},
	}
	for _, tc := range agents {
		got := Resolve(&hc.Terminal{Foreground: &hc.Foreground{Name: tc.argv[0], Argv: tc.argv}})
		if !got.IsAgent || got.Key != tc.wantKey {
			t.Errorf("Resolve(%v) = {Key:%q IsAgent:%v}, want {Key:%q IsAgent:true}", tc.argv, got.Key, got.IsAgent, tc.wantKey)
		}
	}

	piInfo := LookupByName("pi")
	if piInfo.Key != "pi" || !reflect.DeepEqual(piInfo.ResumeArgs, []string{"--session", "{id}"}) || !reflect.DeepEqual(piInfo.ContinueArgs, []string{"--continue"}) {
		t.Fatalf("unexpected pi ResumeArgs/ContinueArgs: %+v", piInfo)
	}
	if alias := LookupByName("pi-coding-agent"); alias.Key != "pi" {
		t.Fatalf("expected pi-coding-agent alias to resolve to pi, got %+v", alias)
	}
}
