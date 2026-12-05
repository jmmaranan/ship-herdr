package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmmaranan/ship-herdr/internal/resume"
)

func TestHookInstallStatusUninstallClaude(t *testing.T) {
	dir := t.TempDir()
	settingsPath := filepath.Join(dir, "settings.json")

	// Seed existing unrelated settings, large 64-bit integer, and shell metachars (&&, >) to verify lossless round-trip (L1).
	seed := `{
  "theme": "dark",
  "big_id": 12345678901234567890,
  "hooks": {
    "PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "echo a && echo b > /tmp/x"}]}]
  }
}`
	if err := os.WriteFile(settingsPath, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	opts := GlobalOptions{ForceText: true}

	// 1. Initially not installed.
	if code := runHook([]string{"status", "claude", "--settings", settingsPath}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("status failed: code=%d err=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "not installed") {
		t.Fatalf("expected not installed, got %q", out.String())
	}

	// 2. Dry-run does not modify file.
	out.Reset()
	if code := runHook([]string{"install", "claude", "--dry-run", "--settings", settingsPath}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("dry-run install failed: code=%d err=%s", code, errBuf.String())
	}
	if installed, err := claudeHookInstalled(settingsPath); err != nil || installed {
		t.Fatalf("dry-run modified settings: installed=%v err=%v", installed, err)
	}

	// 3. Real install succeeds and preserves existing settings + PreToolUse hook.
	out.Reset()
	if code := runHook([]string{"install", "claude", "--settings", settingsPath}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("install failed: code=%d err=%s", code, errBuf.String())
	}
	if installed, err := claudeHookInstalled(settingsPath); err != nil || !installed {
		t.Fatalf("expected hook installed, got installed=%v err=%v", installed, err)
	}
	raw, _ := os.ReadFile(settingsPath)
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("invalid JSON written: %v", err)
	}
	if parsed["theme"] != "dark" {
		t.Errorf("existing theme key lost: %+v", parsed)
	}
	hooksMap, _ := parsed["hooks"].(map[string]any)
	if hooksMap["PreToolUse"] == nil {
		t.Errorf("existing PreToolUse hook lost: %+v", hooksMap)
	}
	rawStr := string(raw)
	if !strings.Contains(rawStr, "12345678901234567890") {
		t.Errorf("L1 regression: large integer lost precision:\n%s", rawStr)
	}
	if !strings.Contains(rawStr, "echo a && echo b > /tmp/x") || strings.Contains(rawStr, `\u0026`) || strings.Contains(rawStr, `\u003e`) {
		t.Errorf("L1 regression: HTML escaping mangled shell command:\n%s", rawStr)
	}

	// 4. Re-install is idempotent.
	out.Reset()
	if code := runHook([]string{"install", "claude", "--settings", settingsPath}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("re-install failed: code=%d err=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "already installed") {
		t.Fatalf("expected already installed, got %q", out.String())
	}

	// 5. Uninstall removes only ship's hook and preserves PreToolUse.
	out.Reset()
	if code := runHook([]string{"uninstall", "claude", "--settings", settingsPath}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("uninstall failed: code=%d err=%s", code, errBuf.String())
	}
	if installed, err := claudeHookInstalled(settingsPath); err != nil || installed {
		t.Fatalf("expected hook removed, got installed=%v err=%v", installed, err)
	}
	raw, _ = os.ReadFile(settingsPath)
	if !strings.Contains(string(raw), "PreToolUse") || !strings.Contains(string(raw), `"theme": "dark"`) {
		t.Errorf("uninstall clobbered existing settings:\n%s", string(raw))
	}
}

func TestResumeEmitFromClaudeHookWritesOSC7577(t *testing.T) {
	t.Setenv(resume.TokenEnv, "test-secret-token")
	ttyFile := filepath.Join(t.TempDir(), "tty.out")
	if err := os.WriteFile(ttyFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	stdin := strings.NewReader(`{"session_id":"sess-xyz-99","cwd":"/tmp"}`)
	var out, errBuf bytes.Buffer
	code := runResumeEmitWithIO(
		context.Background(),
		[]string{"--from-claude-hook", "--pid", "4242", "--tty", ttyFile},
		GlobalOptions{ForceText: true},
		stdin,
		&out,
		&errBuf,
	)
	if code != 0 {
		t.Fatalf("resume-emit failed: code=%d err=%s", code, errBuf.String())
	}
	got, err := os.ReadFile(ttyFile)
	if err != nil {
		t.Fatal(err)
	}
	seq := string(got)
	if !strings.HasPrefix(seq, "\x1b]7577;pid=4242:time=") || !strings.Contains(seq, ":mac=") || !strings.HasSuffix(seq, "\x07") {
		t.Fatalf("unexpected OSC 7577 sequence: %q", seq)
	}

	// Verify --from-claude-hook never leaks escape sequence to stdout when tty is unavailable.
	out.Reset()
	errBuf.Reset()
	code = runResumeEmitWithIO(
		context.Background(),
		[]string{"--from-claude-hook", "--pid", "4242", "--tty", filepath.Join(t.TempDir(), "missing-tty")},
		GlobalOptions{ForceText: true},
		strings.NewReader(`{"session_id":"sess-xyz-99","cwd":"/tmp"}`),
		&out,
		&errBuf,
	)
	if code != 0 {
		t.Fatalf("missing tty in claude hook mode should succeed cleanly, got code=%d err=%s", code, errBuf.String())
	}
	if out.Len() != 0 {
		t.Fatalf("claude hook mode leaked OSC 7577 to stdout: %q", out.String())
	}
}
