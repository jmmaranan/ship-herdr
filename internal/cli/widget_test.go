package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestCLIWidgetFlagValidationAndCompletions(t *testing.T) {
	ctx := context.Background()
	cases := [][]string{
		{"tab", "--widget", "bogus"},
		{"tab", "new", "--widget", "files", "--task", "hi"},
		{"tab", "--widget", "files", "nvim"},
		{"split", "--widget", "bogus"},
		{"split", "--widget", "changes", "--model", "opus"},
		{"split", "--widget", "board", "--raw", "echo"},
	}
	for _, argv := range cases {
		var out, errBuf bytes.Buffer
		rc := Run(ctx, argv, GlobalOptions{}, &out, &errBuf)
		if rc != 2 {
			t.Fatalf("argv %v: expected exit 2, got %d (stderr=%q)", argv, rc, errBuf.String())
		}
		if errBuf.Len() == 0 {
			t.Fatalf("argv %v: expected error message on stderr", argv)
		}
	}

	for _, shell := range []string{"bash", "zsh", "fish"} {
		script, err := GenerateCompletion(shell)
		if err != nil {
			t.Fatalf("CompletionScript(%q): %v", shell, err)
		}
		if !strings.Contains(script, "--widget") && !strings.Contains(script, "-l widget") {
			t.Fatalf("%s completion missing widget flag", shell)
		}
		for _, wk := range []string{"spaces", "herd", "files", "changes", "board"} {
			if !strings.Contains(script, wk) {
				t.Fatalf("%s completion missing widget kind %q", shell, wk)
			}
		}
	}
}
