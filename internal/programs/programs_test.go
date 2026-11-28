package programs

import (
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
