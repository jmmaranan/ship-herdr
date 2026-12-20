package cli

import (
	"bytes"
	"context"
	"os/exec"
	"strings"
	"testing"
)

func TestCompletionGenerationAllShellsAndErrors(t *testing.T) {
	if !IsSubcommand("completion") {
		t.Fatalf("expected IsSubcommand(\"completion\") == true")
	}

	cases := []struct {
		shell    string
		snippets []string
	}{
		{
			shell: "bash",
			snippets: []string{
				"complete -F _ship_completions ship",
				"_ship_dynamic_recipes",
				"ship recipe list --text",
				"recipe",
				"broadcast",
				"pane",
				"completion",
				"update",
				"ui.recipe",
				"t[0-9a-z]+",
			},
		},
		{
			shell: "zsh",
			snippets: []string{
				"#compdef ship",
				"compdef _ship ship",
				"_ship_recipes",
				"ship recipe list --text",
				"'recipe:",
				"'broadcast:",
				"'pane:",
				"'completion:",
				"'update:",
				"'ui.recipe:",
				"t[0-9a-z]+",
				"'rename:Rename a workspace, tab, pane, or agent'",
			},
		},
		{
			shell: "fish",
			snippets: []string{
				"function __ship_recipes",
				"ship recipe list --text",
				"complete -c ship",
				"-a recipe",
				"-a broadcast",
				"-a pane",
				"-a completion",
				"-a update",
				"'ui.recipe'",
				"t[0-9a-z]+",
				"Rename workspace, tab, pane, or agent",
				"-l folder",
				"-l task",
				"-l raw",
			},
		},
	}

	for _, tc := range cases {
		var out, errBuf bytes.Buffer
		code := Run(context.Background(), []string{"completion", tc.shell}, GlobalOptions{StdoutIsTTY: true}, &out, &errBuf)
		if code != 0 {
			t.Fatalf("completion %s failed (exit %d): %s", tc.shell, code, errBuf.String())
		}
		script := out.String()
		if len(script) < 400 {
			t.Fatalf("completion %s script unexpectedly short (%d bytes)", tc.shell, len(script))
		}
		if errBuf.Len() != 0 {
			t.Fatalf("completion %s wrote unexpected stderr: %q", tc.shell, errBuf.String())
		}
		for _, want := range tc.snippets {
			if !strings.Contains(script, want) {
				t.Errorf("completion %s script missing %q", tc.shell, want)
			}
		}

		// Syntax-check generated shell script if the shell interpreter is available locally.
		if bin, err := exec.LookPath(tc.shell); err == nil {
			cmd := exec.Command(bin, "-n")
			cmd.Stdin = strings.NewReader(script)
			if synOut, synErr := cmd.CombinedOutput(); synErr != nil {
				t.Errorf("%s -n syntax check failed: %v\n%s", tc.shell, synErr, string(synOut))
			}
		}
	}

	// Help flag exits 0 on stdout.
	var out, errBuf bytes.Buffer
	if code := Run(context.Background(), []string{"completion", "--help"}, GlobalOptions{StdoutIsTTY: true}, &out, &errBuf); code != 0 {
		t.Fatalf("completion --help exit %d (stderr=%q)", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "usage: ship completion <bash|zsh|fish>") {
		t.Fatalf("completion --help missing usage: %q", out.String())
	}

	// Missing, unknown, or extra arguments exit 2 with error on stderr.
	for _, bad := range [][]string{
		{"completion"},
		{"completion", "powershell"},
		{"completion", "bash", "extra"},
	} {
		out.Reset()
		errBuf.Reset()
		if code := Run(context.Background(), bad, GlobalOptions{StdoutIsTTY: true}, &out, &errBuf); code != 2 {
			t.Errorf("args %v: got exit %d, want 2 (stdout=%q stderr=%q)", bad, code, out.String(), errBuf.String())
		}
		if errBuf.Len() == 0 {
			t.Errorf("args %v: expected error message on stderr", bad)
		}
	}
}

func TestAllSubcommandsHelpConsistency(t *testing.T) {
	helpCases := [][]string{
		{"help"},
		{"--help"},
		{"-h"},
		{"ls", "--help"},
		{"ls", "-h"},
		{"status", "--help"},
		{"tab", "--help"},
		{"split", "--help"},
		{"pane", "--help"},
		{"pane", "break", "--help"},
		{"pane", "move", "--help"},
		{"pane", "join", "--help"},
		{"pane", "layout", "--help"},
		{"ws", "--help"},
		{"ws", "new", "--help"},
		{"ws", "select", "--help"},
		{"ws", "rename", "--help"},
		{"ws", "close", "--help"},
		{"workspace", "--help"},
		{"focus", "--help"},
		{"focus", "-h"},
		{"rename", "--help"},
		{"rename", "-h"},
		{"close", "--help"},
		{"zoom", "--help"},
		{"broadcast", "--help"},
		{"sidebar", "--help"},
		{"layout", "--help"},
		{"files", "--help"},
		{"changes", "--help"},
		{"diff", "--help"},
		{"drawer", "--help"},
		{"panels", "--help"},
		{"recipe", "--help"},
		{"recipe", "run", "--help"},
		{"recipe", "save", "--help"},
		{"send", "--help"},
		{"toast", "--help"},
		{"pin", "--help"},
		{"unread", "--help"},
		{"do", "--help"},
		{"do", "pane.split", "--help"},
		{"commands", "--help"},
		{"completion", "--help"},
	}

	for _, args := range helpCases {
		var out, errBuf bytes.Buffer
		code := Run(context.Background(), args, GlobalOptions{StdoutIsTTY: true}, &out, &errBuf)
		if code != 0 {
			t.Errorf("ship %s: exit %d, want 0 (stderr=%q)", strings.Join(args, " "), code, errBuf.String())
		}
		if errBuf.Len() != 0 {
			t.Errorf("ship %s: unexpected stderr %q", strings.Join(args, " "), errBuf.String())
		}
		if strings.TrimSpace(out.String()) == "" {
			t.Errorf("ship %s: expected non-empty help output on stdout", strings.Join(args, " "))
		}
	}

	// Verify zoom --target completions are present in bash, zsh, and fish scripts.
	for _, sh := range []string{"bash", "zsh", "fish"} {
		var out, errBuf bytes.Buffer
		if code := Run(context.Background(), []string{"completion", sh}, GlobalOptions{StdoutIsTTY: true}, &out, &errBuf); code != 0 {
			t.Fatalf("ship completion %s: exit %d (stderr=%q)", sh, code, errBuf.String())
		}
		if !strings.Contains(out.String(), "pane sidebar drawer") {
			t.Errorf("%s completion missing zoom target choices (pane sidebar drawer)", sh)
		}
		if !strings.Contains(out.String(), "--admit") || !strings.Contains(out.String(), "--discard") {
			t.Errorf("%s completion missing send flags (--admit / --discard)", sh)
		}
	}
}
