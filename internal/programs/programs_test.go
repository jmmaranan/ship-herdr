package programs

import (
	"testing"

	"github.com/mattn/go-runewidth"

	"github.com/herdrdev/ship-herdr/internal/hc"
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
	}

	for _, tc := range cases {
		got := Resolve(&tc.term)
		if got.Key != tc.wantKey || got.IsAgent != tc.wantAgent {
			t.Errorf("%s: got key=%q isAgent=%v, want key=%q isAgent=%v", tc.name, got.Key, got.IsAgent, tc.wantKey, tc.wantAgent)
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
