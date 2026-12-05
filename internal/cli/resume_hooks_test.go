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

func TestWriteOSC7577OwnerTTYFallbackAndSafety(t *testing.T) {
	// 1. Safe TTY device path validation.
	for _, good := range []string{"/dev/pts/0", "/dev/pts/34", "/dev/ttys003", "/dev/tty0"} {
		if !isSafeTTYDevicePath(good) {
			t.Errorf("isSafeTTYDevicePath(%q) = false, want true", good)
		}
	}
	for _, bad := range []string{"", "/dev/tty", "/dev/null", "/dev/ptmx", "/dev/pts/ptmx", "/tmp/tty", "/dev/pts/../null", "/dev/pts/34/../1"} {
		if isSafeTTYDevicePath(bad) {
			t.Errorf("isSafeTTYDevicePath(%q) = true, want false", bad)
		}
	}

	// 2. ps tty name parsing.
	if got := parsePSTTYName("  pts/34 \n"); got != "/dev/pts/34" {
		t.Errorf("parsePSTTYName(pts/34) = %q, want /dev/pts/34", got)
	}
	if got := parsePSTTYName("ttys007"); got != "/dev/ttys007" {
		t.Errorf("parsePSTTYName(ttys007) = %q, want /dev/ttys007", got)
	}
	for _, bad := range []string{"", "?", "??", "/etc/passwd", "../pts/1", "tty"} {
		if got := parsePSTTYName(bad); got != "" {
			t.Errorf("parsePSTTYName(%q) = %q, want empty", bad, got)
		}
	}

	// 3. Detached hook fallback: when default /dev/tty fails (ENXIO), resolves owner PTY and writes there.
	dir := t.TempDir()
	missingTTY := filepath.Join(dir, "missing-dev-tty")
	ownerPTY := filepath.Join(dir, "owner-pty")
	if err := os.WriteFile(ownerPTY, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	called := 0
	wrote, err := writeOSC7577WithResolver(
		context.Background(),
		missingTTY,
		false, // not explicit --tty
		9999,
		nil,
		"\x1b]7577;test\x07",
		func(_ context.Context, pid int) string {
			called++
			if pid != 9999 {
				t.Errorf("resolver pid = %d, want 9999", pid)
			}
			return ownerPTY
		},
	)
	if err != nil || !wrote || called != 1 {
		t.Fatalf("detached owner-PTY fallback failed: wrote=%v err=%v called=%d", wrote, err, called)
	}
	got, _ := os.ReadFile(ownerPTY)
	if string(got) != "\x1b]7577;test\x07" {
		t.Fatalf("ownerPTY content = %q, want OSC 7577 frame", string(got))
	}

	// 4. Explicit --tty must NOT fall back to owner PTY when missing.
	called = 0
	wrote, err = writeOSC7577WithResolver(
		context.Background(),
		missingTTY,
		true, // explicit --tty
		9999,
		nil,
		"\x1b]7577;test\x07",
		func(_ context.Context, _ int) string {
			called++
			return ownerPTY
		},
	)
	if err != nil || wrote || called != 0 {
		t.Fatalf("explicit missing --tty should not invoke owner resolver: wrote=%v err=%v called=%d", wrote, err, called)
	}

	// 5. `ship resume` rejects unknown flags instead of treating them as terminal addresses.
	var out, errBuf bytes.Buffer
	if code := runResume(context.Background(), []string{"--dry-run"}, GlobalOptions{ForceText: true}, &out, &errBuf); code != 2 {
		t.Fatalf("runResume(--dry-run) code = %d, want 2 (err=%q)", code, errBuf.String())
	}
}
