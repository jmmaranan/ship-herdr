package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jmmaranan/ship-herdr/internal/control"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/resume"
)

func isolateResumeEmitEnv(t *testing.T) {
	t.Helper()
	t.Setenv("HC_TERMINAL_ID", "")
	t.Setenv("HC_TERMINAL_SOCKET", "")
	t.Setenv("HC_SOCKET", "")
	t.Setenv("HC_SESSION", "")
	t.Setenv("HC_SCOPE", "")
	t.Setenv("SHIP_CONTROL_SOCKET", "")
}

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
	isolateResumeEmitEnv(t)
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

func TestHookInstallStatusUninstallAntigravity(t *testing.T) {
	dir := t.TempDir()
	realPath := filepath.Join(dir, "real-hooks.json")
	hooksPath := filepath.Join(dir, "hooks.json")

	seed := `{
  "herdr": {
    "PreInvocation": [
      {
        "command": "bash '/tmp/herdr-agent-state.sh' session",
        "timeout": 10,
        "type": "command"
      }
    ]
  }
}`
	if err := os.WriteFile(realPath, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realPath, hooksPath); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	opts := GlobalOptions{ForceText: true}

	// 1. Initially not installed (via `agy` alias).
	if code := runHook([]string{"status", "agy", "--settings", hooksPath}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("status agy failed: code=%d err=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "antigravity: not installed") {
		t.Fatalf("expected antigravity not installed, got %q", out.String())
	}

	// 2. Dry-run does not modify file.
	out.Reset()
	if code := runHook([]string{"install", "antigravity", "--dry-run", "--settings", hooksPath}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("dry-run install failed: code=%d err=%s", code, errBuf.String())
	}
	if ok, err := agyHookInstalled(hooksPath); err != nil || ok {
		t.Fatalf("dry-run modified hooks.json: ok=%v err=%v", ok, err)
	}

	// 3. Real install adds `"ship"` block with SessionStart + PreInvocation while preserving `"herdr"` and symlink.
	out.Reset()
	if code := runHook([]string{"install", "agy", "--settings", hooksPath}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("install agy failed: code=%d err=%s", code, errBuf.String())
	}
	if ok, err := agyHookInstalled(hooksPath); err != nil || !ok {
		t.Fatalf("expected agy hook installed: ok=%v err=%v", ok, err)
	}
	if fi, err := os.Lstat(hooksPath); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("install broke symlink on hooks.json: fi=%v err=%v", fi, err)
	}
	raw, _ := os.ReadFile(realPath)
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("invalid JSON written: %v", err)
	}
	if parsed["herdr"] == nil || parsed["ship"] == nil {
		t.Fatalf("expected both herdr and ship hook blocks, got %+v", parsed)
	}

	// 4. Re-install is idempotent.
	out.Reset()
	if code := runHook([]string{"install", "antigravity", "--settings", hooksPath}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("re-install failed: code=%d err=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "already installed") {
		t.Fatalf("expected already installed, got %q", out.String())
	}

	// 5. Uninstall removes ONLY `"ship"` and preserves `"herdr"` + symlink.
	out.Reset()
	if code := runHook([]string{"uninstall", "agy", "--settings", hooksPath}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("uninstall agy failed: code=%d err=%s", code, errBuf.String())
	}
	if ok, err := agyHookInstalled(hooksPath); err != nil || ok {
		t.Fatalf("expected agy hook removed: ok=%v err=%v", ok, err)
	}
	if fi, err := os.Lstat(hooksPath); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("uninstall broke symlink on hooks.json: fi=%v err=%v", fi, err)
	}
	raw, _ = os.ReadFile(realPath)
	if !strings.Contains(string(raw), `"herdr"`) || strings.Contains(string(raw), `"ship"`) {
		t.Fatalf("uninstall did not cleanly remove only ship block:\n%s", string(raw))
	}
}

func TestHookInstallStatusUninstallCodex(t *testing.T) {
	dir := t.TempDir()
	hooksPath := filepath.Join(dir, "hooks.json")
	cfgPath := filepath.Join(dir, "config.toml")

	seedHooks := `{
  "hooks": {
    "SessionStart": [
      {"hooks": [{"type": "command", "command": "echo existing-codex-hook", "timeout": 10}]}
    ]
  }
}`
	seedCfg := `# top comment
[projects."/srv/app"]
trust_level = "trusted"

[features]
other_flag = true
hooks = false

[hooks.state."x"]
trusted_hash = "sha256:abc"
`
	if err := os.WriteFile(hooksPath, []byte(seedHooks), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte(seedCfg), 0o600); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	opts := GlobalOptions{ForceText: true}

	// 1. Install updates hooks.json AND flips [features] hooks = false -> true without losing comments/sections.
	if code := runHook([]string{"install", "codex", "--settings", hooksPath}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("install codex failed: code=%d err=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "trust the new hook") {
		t.Errorf("expected codex install trust note in stdout, got %q", out.String())
	}
	ok, note, err := codexHookStatus(hooksPath)
	if err != nil || !ok || note != "" {
		t.Fatalf("codexHookStatus after install = (%v, %q, %v), want (true, \"\", nil)", ok, note, err)
	}
	gotCfg, _ := os.ReadFile(cfgPath)
	cfgStr := string(gotCfg)
	for _, want := range []string{"# top comment", `trust_level = "trusted"`, "other_flag = true", "hooks = true", `trusted_hash = "sha256:abc"`} {
		if !strings.Contains(cfgStr, want) {
			t.Errorf("config.toml missing %q after codex install:\n%s", want, cfgStr)
		}
	}
	if strings.Contains(cfgStr, "hooks = false") {
		t.Errorf("config.toml still has hooks = false:\n%s", cfgStr)
	}

	// 2. Re-install is idempotent.
	out.Reset()
	if code := runHook([]string{"install", "codex", "--settings", hooksPath}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("re-install codex failed: code=%d err=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "already installed") {
		t.Fatalf("expected already installed, got %q", out.String())
	}

	// 3. Uninstall removes ONLY ship's hook entry and leaves existing hook + config.toml intact.
	// Ship's hook was the last entry, so no index-shift re-trust note is emitted.
	out.Reset()
	if code := runHook([]string{"uninstall", "codex", "--settings", hooksPath}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("uninstall codex failed: code=%d err=%s", code, errBuf.String())
	}
	if strings.Contains(out.String(), "re-trust") {
		t.Errorf("removing last SessionStart entry should not emit index-shift note, got %q", out.String())
	}
	rawHooks, _ := os.ReadFile(hooksPath)
	if !strings.Contains(string(rawHooks), "existing-codex-hook") || strings.Contains(string(rawHooks), codexHookCommand) {
		t.Fatalf("codex uninstall did not preserve existing hook:\n%s", string(rawHooks))
	}
	gotCfgAfter, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(gotCfgAfter), "hooks = true") {
		t.Fatalf("codex uninstall should leave config.toml untouched:\n%s", string(gotCfgAfter))
	}

	// 3b. Uninstall when ship's hook precedes another SessionStart entry emits the index-shift re-trust note.
	shiftedSeed := `{
  "hooks": {
    "SessionStart": [
      {"hooks": [{"type": "command", "command": "` + codexHookCommand + `", "timeout": 10}]},
      {"hooks": [{"type": "command", "command": "echo later-hook", "timeout": 10}]}
    ]
  }
}`
	if err := os.WriteFile(hooksPath, []byte(shiftedSeed), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code := runHook([]string{"uninstall", "codex", "--settings", hooksPath}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("uninstall codex (shifted) failed: code=%d err=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "re-trust") {
		t.Errorf("removing non-last SessionStart entry should emit re-trust note, got %q", out.String())
	}

	// 4. Status warns when hooks.json has ship hook but config.toml lacks [features] hooks = true.
	if err := os.WriteFile(cfgPath, []byte("[projects.\"/a\"]\ntrust_level = \"trusted\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := setSessionStartHook(hooksPath, codexHookCommand, 10, true, false); err != nil {
		t.Fatal(err)
	}
	ok, note, err = codexHookStatus(hooksPath)
	if err != nil || !ok || !strings.Contains(note, "config.toml") {
		t.Fatalf("expected config.toml note when [features] hooks missing, got (%v, %q, %v)", ok, note, err)
	}
}

func TestCodexFeaturesHooksTOMLEdgeCases(t *testing.T) {
	// M2 regression: spaced headers, quoted headers, inline tables, dotted keys,
	// and [features] inside multi-line strings must never produce invalid TOML
	// or be misclassified by codexFeaturesHooksEnabled.
	unsafeEditCases := []struct {
		name string
		toml string
	}{
		{
			name: "spaced_header",
			toml: "[ features ]\nweb_search = true\n",
		},
		{
			name: "quoted_header",
			toml: "[\"features\"]\nweb_search = true\n",
		},
		{
			name: "inline_table",
			toml: "features = { web_search = true }\n",
		},
		{
			name: "dotted_key",
			toml: "features.web_search = true\n",
		},
	}
	for _, tc := range unsafeEditCases {
		t.Run("refuse_unsafe_"+tc.name, func(t *testing.T) {
			dir := t.TempDir()
			cfgPath := filepath.Join(dir, "config.toml")
			hooksPath := filepath.Join(dir, "hooks.json")
			if err := os.WriteFile(cfgPath, []byte(tc.toml), 0o600); err != nil {
				t.Fatal(err)
			}
			if enabled, err := codexFeaturesHooksEnabled(cfgPath); err != nil || enabled {
				t.Fatalf("codexFeaturesHooksEnabled = (%v, %v), want (false, nil)", enabled, err)
			}
			changed, err := ensureCodexFeaturesHooks(cfgPath, false)
			if err == nil || changed {
				t.Fatalf("expected safe refusal for %s, got changed=%v err=%v", tc.name, changed, err)
			}
			if !strings.Contains(err.Error(), "could not safely edit") {
				t.Errorf("unexpected error text: %v", err)
			}
			after, _ := os.ReadFile(cfgPath)
			if string(after) != tc.toml {
				t.Fatalf("config.toml was mutated on refused edit:\ngot:\n%s\nwant:\n%s", string(after), tc.toml)
			}
			// setCodexHook preflight must also abort without writing hooks.json.
			if _, _, err := setCodexHook(hooksPath, true, false); err == nil {
				t.Fatalf("expected setCodexHook to fail cleanly on %s", tc.name)
			}
			if _, err := os.Stat(hooksPath); !os.IsNotExist(err) {
				t.Fatalf("hooks.json should not be created when config.toml preflight fails")
			}
		})
	}

	alreadyEnabledCases := []struct {
		name string
		toml string
	}{
		{name: "spaced_header_true", toml: "[ features ]\nhooks = true\n"},
		{name: "quoted_header_true", toml: "[\"features\"]\nhooks = true\n"},
		{name: "inline_table_true", toml: "features = { hooks = true }\n"},
		{name: "dotted_key_true", toml: "features.hooks = true\n"},
	}
	for _, tc := range alreadyEnabledCases {
		t.Run("detect_enabled_"+tc.name, func(t *testing.T) {
			cfgPath := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(cfgPath, []byte(tc.toml), 0o600); err != nil {
				t.Fatal(err)
			}
			if enabled, err := codexFeaturesHooksEnabled(cfgPath); err != nil || !enabled {
				t.Fatalf("codexFeaturesHooksEnabled(%s) = (%v, %v), want (true, nil)", tc.name, enabled, err)
			}
			if changed, err := ensureCodexFeaturesHooks(cfgPath, false); err != nil || changed {
				t.Fatalf("ensureCodexFeaturesHooks(%s) = (%v, %v), want (false, nil)", tc.name, changed, err)
			}
		})
	}

	t.Run("multiline_string_containing_features_header", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "config.toml")
		seed := "prompt = \"\"\"\n[features]\nhooks = true\n\"\"\"\n"
		if err := os.WriteFile(cfgPath, []byte(seed), 0o600); err != nil {
			t.Fatal(err)
		}
		// Must NOT mistake the header/key inside """...""" for real [features].
		if enabled, err := codexFeaturesHooksEnabled(cfgPath); err != nil || enabled {
			t.Fatalf("codexFeaturesHooksEnabled inside multiline string = (%v, %v), want (false, nil)", enabled, err)
		}
		changed, err := ensureCodexFeaturesHooks(cfgPath, false)
		if err != nil || !changed {
			t.Fatalf("ensureCodexFeaturesHooks failed on multiline string: changed=%v err=%v", changed, err)
		}
		if enabled, err := codexFeaturesHooksEnabled(cfgPath); err != nil || !enabled {
			t.Fatalf("expected enabled after appending real [features], got (%v, %v)", enabled, err)
		}
		got, _ := os.ReadFile(cfgPath)
		if !strings.HasPrefix(string(got), seed) {
			t.Fatalf("multiline string was corrupted:\n%s", string(got))
		}
	})
}

func TestHookAllTargetSkipsMissingDirs(t *testing.T) {
	base := t.TempDir()
	claudeDir := filepath.Join(base, "claude")
	agyDir := filepath.Join(base, "agy")
	missingCodexDir := filepath.Join(base, "codex-missing")
	missingPiDir := filepath.Join(base, "pi-missing")
	if err := os.MkdirAll(claudeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(agyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", agyDir)
	t.Setenv("CODEX_HOME", missingCodexDir)
	t.Setenv("PI_CODING_AGENT_DIR", missingPiDir)

	var out, errBuf bytes.Buffer
	if code := runHook([]string{"install", "all", "--json"}, GlobalOptions{JSON: true}, &out, &errBuf); code != 0 {
		t.Fatalf("install all failed: code=%d err=%s", code, errBuf.String())
	}
	var payload struct {
		Hooks []hookResult `json:"hooks"`
	}
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("decode install all json: %v\n%s", err, out.String())
	}
	if len(payload.Hooks) != 4 {
		t.Fatalf("expected 4 hook results, got %+v", payload.Hooks)
	}
	if !payload.Hooks[0].Installed || !payload.Hooks[1].Installed || !payload.Hooks[2].Skipped || !payload.Hooks[3].Skipped {
		t.Fatalf("expected claude+antigravity installed and codex+pi skipped, got %+v", payload.Hooks)
	}
	if _, err := os.Stat(missingCodexDir); !os.IsNotExist(err) {
		t.Fatalf("install all should not create missing codex dir %s", missingCodexDir)
	}
	if _, err := os.Stat(missingPiDir); !os.IsNotExist(err) {
		t.Fatalf("install all should not create missing pi dir %s", missingPiDir)
	}

	// When ~/.pi/agent exists WITHOUT an extensions/ subdir yet, `ship hook install all` MUST install pi (not skip!).
	presentPiDir := filepath.Join(base, "pi-present")
	if err := os.MkdirAll(presentPiDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PI_CODING_AGENT_DIR", presentPiDir)
	out.Reset()
	errBuf.Reset()
	if code := runHook([]string{"install", "all", "--json"}, GlobalOptions{JSON: true}, &out, &errBuf); code != 0 {
		t.Fatalf("install all with present pi dir failed: code=%d err=%s", code, errBuf.String())
	}
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("decode install all (pi present): %v", err)
	}
	if len(payload.Hooks) != 4 || !payload.Hooks[3].Installed || !payload.Hooks[3].Changed {
		t.Fatalf("expected pi hook installed when agent dir exists without extensions/ subdir, got %+v", payload.Hooks)
	}
	if _, err := os.Stat(filepath.Join(presentPiDir, "extensions", "ship-resume.ts")); err != nil {
		t.Fatalf("expected ship-resume.ts created: %v", err)
	}

	// --settings with `all` is rejected.
	out.Reset()
	errBuf.Reset()
	if code := runHook([]string{"install", "all", "--settings", filepath.Join(base, "x.json")}, GlobalOptions{ForceText: true}, &out, &errBuf); code != 2 {
		t.Fatalf("expected exit 2 for --settings with all, got %d", code)
	}
}

func TestResumeEmitFromAgyAndCodexHooks(t *testing.T) {
	isolateResumeEmitEnv(t)
	t.Setenv(resume.TokenEnv, "test-secret-token")

	t.Run("agy_session_start_and_pre_invocation", func(t *testing.T) {
		ttyFile := filepath.Join(t.TempDir(), "tty.out")
		if err := os.WriteFile(ttyFile, nil, 0o600); err != nil {
			t.Fatal(err)
		}

		// SessionStart emits OSC 7577 and prints `{}` to stdout.
		var out, errBuf bytes.Buffer
		code := runResumeEmitWithIO(
			context.Background(),
			[]string{"--from-agy-hook", "--pid", "5151", "--tty", ttyFile},
			GlobalOptions{ForceText: true},
			strings.NewReader(`{"conversationId":"conv-agy-123","workspacePaths":["/tmp"],"hookEventName":"SessionStart"}`),
			&out,
			&errBuf,
		)
		if code != 0 {
			t.Fatalf("agy SessionStart failed: code=%d err=%s", code, errBuf.String())
		}
		if strings.TrimSpace(out.String()) != "{}" {
			t.Fatalf("agy hook stdout = %q, want {}", out.String())
		}
		got, _ := os.ReadFile(ttyFile)
		if !strings.HasPrefix(string(got), "\x1b]7577;pid=5151:time=") || !strings.HasSuffix(string(got), "\x07") {
			t.Fatalf("unexpected agy OSC 7577 sequence: %q", string(got))
		}

		// PreInvocation with invocationNum > 0 skips TTY write but STILL prints `{}`.
		if err := os.WriteFile(ttyFile, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		code = runResumeEmitWithIO(
			context.Background(),
			[]string{"--from-agy-hook", "--pid", "5151", "--tty", ttyFile},
			GlobalOptions{ForceText: true},
			strings.NewReader(`{"conversationId":"conv-agy-123","cwd":"/tmp","hookEventName":"PreInvocation","invocationNum":2}`),
			&out,
			&errBuf,
		)
		if code != 0 || strings.TrimSpace(out.String()) != "{}" {
			t.Fatalf("agy PreInvocation(n=2): code=%d out=%q", code, out.String())
		}
		if got, _ = os.ReadFile(ttyFile); len(got) != 0 {
			t.Fatalf("agy PreInvocation(n=2) should not write TTY, got %q", string(got))
		}

		// PreInvocation with invocationNum == 0 emits OSC 7577 + `{}`.
		out.Reset()
		code = runResumeEmitWithIO(
			context.Background(),
			[]string{"--from-agy-hook", "--pid", "5151", "--tty", ttyFile},
			GlobalOptions{ForceText: true},
			strings.NewReader(`{"conversationId":"conv-agy-123","cwd":"/tmp","hookEventName":"PreInvocation","invocationNum":0}`),
			&out,
			&errBuf,
		)
		if code != 0 || strings.TrimSpace(out.String()) != "{}" {
			t.Fatalf("agy PreInvocation(n=0): code=%d out=%q", code, out.String())
		}
		if got, _ = os.ReadFile(ttyFile); len(got) == 0 {
			t.Fatalf("agy PreInvocation(n=0) expected OSC 7577 on TTY")
		}

		// Invalid JSON still fails open with exit 0 and `{}` on stdout.
		out.Reset()
		code = runResumeEmitWithIO(
			context.Background(),
			[]string{"--from-agy-hook", "--pid", "5151", "--tty", ttyFile},
			GlobalOptions{ForceText: true},
			strings.NewReader(`{not-json`),
			&out,
			&errBuf,
		)
		if code != 0 || strings.TrimSpace(out.String()) != "{}" {
			t.Fatalf("agy invalid JSON should fail open with {}, got code=%d out=%q", code, out.String())
		}

		// Even malformed flags in --from-agy-hook mode still print `{}` on stdout.
		out.Reset()
		errBuf.Reset()
		code = runResumeEmitWithIO(
			context.Background(),
			[]string{"--from-agy-hook", "--bogus-flag"},
			GlobalOptions{ForceText: true},
			strings.NewReader(`{}`),
			&out,
			&errBuf,
		)
		if code != 2 || strings.TrimSpace(out.String()) != "{}" {
			t.Fatalf("agy bad flag should still emit {}, got code=%d out=%q", code, out.String())
		}
	})

	t.Run("hook_argv_uses_registry_and_config_overrides", func(t *testing.T) {
		// Default codex argv comes from programs registry + resume.BuildResumeArgv (identical to Layer 2).
		cfgPath := filepath.Join(t.TempDir(), "config.toml")
		gotDefault := buildHookResumeArgv(cfgPath, "codex", "sess-1")
		wantDefault := []string{"codex", "resume", "sess-1"}
		if strings.Join(gotDefault, "|") != strings.Join(wantDefault, "|") {
			t.Fatalf("default codex hook argv = %v, want %v", gotDefault, wantDefault)
		}

		// Custom [agents.codex] override in config.toml is honored identically to Layer 2,
		// even when config.Load reports non-fatal diagnostics (e.g. an invalid keybind).
		customCfg := "[keys]\nfocus_left = \"not-a-valid-key\"\n\n[agents.codex]\nrun = [\"my-codex\"]\nresume_args = [\"resume\", \"--id\", \"{id}\"]\n"
		if err := os.WriteFile(cfgPath, []byte(customCfg), 0o600); err != nil {
			t.Fatal(err)
		}
		gotOverride := buildHookResumeArgv(cfgPath, "codex", "sess-2")
		wantOverride := []string{"my-codex", "resume", "--id", "sess-2"}
		if strings.Join(gotOverride, "|") != strings.Join(wantOverride, "|") {
			t.Fatalf("overridden codex hook argv = %v, want %v", gotOverride, wantOverride)
		}
	})

	t.Run("codex_session_start_and_subagent_guard", func(t *testing.T) {
		ttyFile := filepath.Join(t.TempDir(), "tty.out")
		if err := os.WriteFile(ttyFile, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		var out, errBuf bytes.Buffer
		code := runResumeEmitWithIO(
			context.Background(),
			[]string{"--from-codex-hook", "--pid", "6161", "--tty", ttyFile},
			GlobalOptions{ForceText: true},
			strings.NewReader(`{"hook_event_name":"SessionStart","session_id":"codex-sess-42","cwd":"/tmp"}`),
			&out,
			&errBuf,
		)
		if code != 0 || out.Len() != 0 {
			t.Fatalf("codex SessionStart: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
		got, _ := os.ReadFile(ttyFile)
		if !strings.HasPrefix(string(got), "\x1b]7577;pid=6161:time=") || !strings.HasSuffix(string(got), "\x07") {
			t.Fatalf("unexpected codex OSC 7577 sequence: %q", string(got))
		}

		// Nested subagent with mismatched CODEX_THREAD_ID is skipped.
		t.Setenv("CODEX_THREAD_ID", "parent-thread-1")
		if err := os.WriteFile(ttyFile, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		code = runResumeEmitWithIO(
			context.Background(),
			[]string{"--from-codex-hook", "--pid", "6161", "--tty", ttyFile},
			GlobalOptions{ForceText: true},
			strings.NewReader(`{"hook_event_name":"SessionStart","session_id":"child-thread-2","cwd":"/tmp"}`),
			&out,
			&errBuf,
		)
		if code != 0 {
			t.Fatalf("codex subagent guard returned code=%d", code)
		}
		if got, _ = os.ReadFile(ttyFile); len(got) != 0 {
			t.Fatalf("codex subagent should not emit OSC 7577, got %q", string(got))
		}
	})

	t.Run("claude_subagent_guard_and_mutual_exclusion", func(t *testing.T) {
		ttyFile := filepath.Join(t.TempDir(), "tty.out")
		if err := os.WriteFile(ttyFile, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		var out, errBuf bytes.Buffer
		code := runResumeEmitWithIO(
			context.Background(),
			[]string{"--from-claude-hook", "--pid", "7171", "--tty", ttyFile},
			GlobalOptions{ForceText: true},
			strings.NewReader(`{"hook_event_name":"SessionStart","session_id":"sub-1","agent_id":"subagent-a","cwd":"/tmp"}`),
			&out,
			&errBuf,
		)
		if code != 0 {
			t.Fatalf("claude subagent returned code=%d", code)
		}
		if got, _ := os.ReadFile(ttyFile); len(got) != 0 {
			t.Fatalf("claude subagent should not emit OSC 7577, got %q", string(got))
		}

		// Combining two --from-*-hook flags fails with exit code 2.
		code = runResumeEmitWithIO(
			context.Background(),
			[]string{"--from-claude-hook", "--from-agy-hook"},
			GlobalOptions{ForceText: true},
			strings.NewReader(`{}`),
			&out,
			&errBuf,
		)
		if code != 2 {
			t.Fatalf("expected exit 2 on conflicting --from-*-hook flags, got %d", code)
		}
	})
}

func TestResumeEmitDoesNotConnectOrLabelWithoutCallerTerminal(t *testing.T) {
	isolateResumeEmitEnv(t)
	t.Setenv(resume.TokenEnv, "test-secret-token")

	// Allocate a short /tmp dir to stay well under macOS's 104-byte Unix sun_path limit.
	sockDir, err := os.MkdirTemp("/tmp", "sh-emit-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })

	sockPath := filepath.Join(sockDir, "hc.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen %s: %v", sockPath, err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	var connCount atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			connCount.Add(1)
			_ = c.Close()
		}
	}()

	// Point HC_SOCKET at our fake daemon while HC_TERMINAL_ID is empty:
	// none of the hook emitters may attempt to dial or label any terminal.
	t.Setenv("HC_SOCKET", sockPath)
	ttyFile := filepath.Join(t.TempDir(), "tty.out")
	if err := os.WriteFile(ttyFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		flag  string
		input string
	}{
		{"--from-claude-hook", `{"session_id":"sess-iso-1","cwd":"/tmp"}`},
		{"--from-agy-hook", `{"conversationId":"conv-iso-2","workspacePaths":["/tmp"],"hookEventName":"SessionStart"}`},
		{"--from-codex-hook", `{"hook_event_name":"SessionStart","session_id":"codex-iso-3","cwd":"/tmp"}`},
		{"--from-pi-hook", `{"hook_event_name":"session_start","mode":"tui","session_id":"pi-iso-4","cwd":"/tmp"}`},
	}
	for _, tc := range cases {
		var out, errBuf bytes.Buffer
		code := runResumeEmitWithIO(
			context.Background(),
			[]string{tc.flag, "--pid", "8181", "--tty", ttyFile},
			GlobalOptions{ForceText: true, Socket: sockPath},
			strings.NewReader(tc.input),
			&out,
			&errBuf,
		)
		if code != 0 {
			t.Fatalf("%s failed: code=%d err=%s", tc.flag, code, errBuf.String())
		}
	}
	if got := connCount.Load(); got != 0 {
		t.Fatalf("resume-emit dialed hc socket %d time(s) without CallerTerminal/HC_TERMINAL_ID; want 0", got)
	}

	// Sanity check: when CallerTerminal IS explicitly set, Layer 2 does dial the configured socket.
	var out, errBuf bytes.Buffer
	_ = runResumeEmitWithIO(
		context.Background(),
		[]string{"--from-claude-hook", "--pid", "8181", "--tty", ttyFile},
		GlobalOptions{ForceText: true, CallerTerminal: "t9z", Socket: sockPath},
		strings.NewReader(`{"session_id":"sess-iso-4","cwd":"/tmp"}`),
		&out,
		&errBuf,
	)
	if got := connCount.Load(); got == 0 {
		t.Fatalf("expected explicit CallerTerminal to dial configured hc socket, got 0 connections")
	}
}

func TestResumeEmitStampsAndClearsOwnerPIDLabel(t *testing.T) {
	isolateResumeEmitEnv(t)

	sockDir, err := os.MkdirTemp("/tmp", "sh-own-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })

	sockPath := filepath.Join(sockDir, "hc.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen %s: %v", sockPath, err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	var mu sync.Mutex
	var captured []map[string]string
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				br := bufio.NewReader(c)
				if _, err := br.ReadBytes('\n'); err != nil {
					return
				}
				_, _ = c.Write([]byte(`{"jsonrpc":"2.0","id":0,"result":{"version":"0.1.23","framed":true}}` + "\n"))
				for {
					f, err := hc.ReadFrame(br)
					if err != nil {
						return
					}
					var req struct {
						ID     uint64          `json:"id"`
						Method string          `json:"method"`
						Params json.RawMessage `json:"params"`
					}
					if err := json.Unmarshal(f.Payload, &req); err != nil {
						return
					}
					var result any
					switch req.Method {
					case "terminal.get":
						result = map[string]any{"address": "t9a", "state": "live", "pid": 4242}
					case "terminal.label":
						var p struct {
							Labels map[string]string `json:"labels"`
						}
						if json.Unmarshal(req.Params, &p) == nil {
							mu.Lock()
							captured = append(captured, p.Labels)
							mu.Unlock()
						}
						result = map[string]any{}
					}
					respRaw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
					_, _ = c.Write(hc.EncodeFrame(0, hc.FrameData, respRaw))
				}
			}(conn)
		}
	}()

	var out, errBuf bytes.Buffer
	code := runResumeEmitWithIO(
		context.Background(),
		[]string{"--from-claude-hook", "--pid", "7777"},
		GlobalOptions{ForceText: true, CallerTerminal: "t9a", Socket: sockPath},
		strings.NewReader(`{"hook_event_name":"SessionStart","session_id":"sess-own-1","cwd":"/tmp"}`),
		&out,
		&errBuf,
	)
	if code != 0 {
		t.Fatalf("resume-emit emit failed: code=%d err=%s", code, errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	code = runResumeEmitWithIO(
		context.Background(),
		[]string{"--clear"},
		GlobalOptions{ForceText: true, CallerTerminal: "t9a", Socket: sockPath},
		strings.NewReader(""),
		&out,
		&errBuf,
	)
	if code != 0 {
		t.Fatalf("resume-emit --clear failed: code=%d err=%s", code, errBuf.String())
	}

	mu.Lock()
	defer mu.Unlock()
	if len(captured) != 2 {
		t.Fatalf("expected 2 terminal.label calls, got %d (%+v)", len(captured), captured)
	}
	emitLabels := captured[0]
	if emitLabels["ship.resume_agent"] != "claude" ||
		emitLabels["ship.resume_id"] != "sess-own-1" ||
		emitLabels["ship.resume_shell_pid"] != "4242" ||
		emitLabels["ship.resume_owner_pid"] != "7777" {
		t.Fatalf("unexpected emit labels: %+v", emitLabels)
	}
	clearLabels := captured[1]
	for _, k := range []string{"ship.resume_agent", "ship.resume_id", "ship.resume_argv", "ship.resume_shell_pid", "ship.resume_owner_pid"} {
		v, ok := clearLabels[k]
		if !ok || v != "" {
			t.Fatalf("--clear missing empty key %q: %+v", k, clearLabels)
		}
	}
}

func TestResumeClearCLIAndCompletions(t *testing.T) {
	isolateResumeEmitEnv(t)

	sockDir, err := os.MkdirTemp("/tmp", "sh-rc-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "ctrl.sock")

	var gotReqs []control.Request
	srv, err := control.Listen(sockPath, func(_ context.Context, req control.Request) control.Response {
		gotReqs = append(gotReqs, req)
		term, _ := req.Args["terminal"].(string)
		cleared := []string{"t1", "t2"}
		if term != "" {
			cleared = []string{term}
		}
		return control.Response{OK: true, Data: map[string]any{"cleared": cleared}}
	})
	if err != nil {
		t.Fatalf("control.Listen: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	var out, errBuf bytes.Buffer
	// Bare `ship resume --clear`, `--all` without `--clear`, and `--clear --all t7p` must all fail with exit 2 without dialing.
	for _, badArgs := range [][]string{{"--clear"}, {"--all"}, {"--clear", "--all", "t7p"}} {
		out.Reset()
		errBuf.Reset()
		if code := runResume(context.Background(), badArgs, GlobalOptions{ControlSocket: sockPath, ForceText: true}, &out, &errBuf); code != 2 {
			t.Fatalf("ship resume %v: code=%d want 2 (err=%q)", badArgs, code, errBuf.String())
		}
	}
	if len(gotReqs) != 0 {
		t.Fatalf("invalid resume --clear flags should not dial control socket, got %+v", gotReqs)
	}

	out.Reset()
	errBuf.Reset()
	code := runResume(context.Background(), []string{"--clear", "t7p"}, GlobalOptions{ControlSocket: sockPath, ForceText: true}, &out, &errBuf)
	if code != 0 || !strings.Contains(out.String(), "cleared resume metadata for t7p") {
		t.Fatalf("ship resume --clear t7p: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	code = runResume(context.Background(), []string{"--clear", "--all", "--json"}, GlobalOptions{ControlSocket: sockPath}, &out, &errBuf)
	if code != 0 || !strings.Contains(out.String(), `"t1"`) || !strings.Contains(out.String(), `"t2"`) {
		t.Fatalf("ship resume --clear --all --json: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
	if len(gotReqs) != 2 || gotReqs[0].Command != "agent.resume_clear" || gotReqs[0].Args["terminal"] != "t7p" ||
		gotReqs[1].Command != "agent.resume_clear" || gotReqs[1].Args["terminal"] != nil || gotReqs[1].Args["all"] != true {
		t.Fatalf("unexpected control requests: %+v", gotReqs)
	}

	// Verify bash, zsh, and fish completions advertise --clear and --all for `ship resume`.
	for _, shell := range []string{"bash", "zsh", "fish"} {
		var compOut, compErr bytes.Buffer
		if rc := runCompletion([]string{shell}, GlobalOptions{}, &compOut, &compErr); rc != 0 {
			t.Fatalf("runCompletion(%s): rc=%d err=%s", shell, rc, compErr.String())
		}
		script := compOut.String()
		if !strings.Contains(script, "--clear") && !strings.Contains(script, "-l clear") {
			t.Errorf("%s completion script missing --clear for resume", shell)
		}
		if !strings.Contains(script, "--all") && !strings.Contains(script, "-l all") {
			t.Errorf("%s completion script missing --all for resume", shell)
		}
		if !strings.Contains(script, "--from-pi-hook") && !strings.Contains(script, "-l from-pi-hook") {
			t.Errorf("%s completion script missing --from-pi-hook for resume-emit", shell)
		}
		if !strings.Contains(script, "codex pi all") {
			t.Errorf("%s completion script missing pi in hook agent targets", shell)
		}
	}
}

func TestHookInstallStatusUninstallPi(t *testing.T) {
	base := t.TempDir()
	agentDir := filepath.Join(base, "pi-agent")
	t.Setenv("PI_CODING_AGENT_DIR", agentDir)

	var out, errBuf bytes.Buffer
	opts := GlobalOptions{ForceText: true}

	// 1. Status when agent dir does not exist reports not installed + config dir not found.
	if code := runHook([]string{"status", "pi"}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("status pi failed: code=%d err=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "not installed") || !strings.Contains(out.String(), "config dir not found") {
		t.Fatalf("expected not installed [config dir not found], got %q", out.String())
	}

	extPath := filepath.Join(agentDir, "extensions", "ship-resume.ts")

	// 2. Dry-run leaves disk untouched.
	out.Reset()
	if code := runHook([]string{"install", "pi", "--dry-run"}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("dry-run install pi failed: code=%d err=%s", code, errBuf.String())
	}
	if _, err := os.Stat(extPath); !os.IsNotExist(err) {
		t.Fatalf("dry-run created %s", extPath)
	}

	// 3. Real install creates 0600 managed ship-resume.ts with @ts-nocheck + marker + version header.
	out.Reset()
	if code := runHook([]string{"install", "pi"}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("install pi failed: code=%d err=%s", code, errBuf.String())
	}
	fi, err := os.Stat(extPath)
	if err != nil {
		t.Fatalf("stat %s: %v", extPath, err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("ship-resume.ts mode = %o, want 0600", fi.Mode().Perm())
	}
	raw, err := os.ReadFile(extPath)
	if err != nil {
		t.Fatal(err)
	}
	content := string(raw)
	for _, want := range []string{"// @ts-nocheck", piHookManagedMarker, piHookVersionHeader, `"--from-pi-hook"`, "windowsHide: true", "shell: false"} {
		if !strings.Contains(content, want) {
			t.Errorf("ship-resume.ts missing %q", want)
		}
	}

	// 4. Re-install is idempotent; status reports installed cleanly.
	out.Reset()
	if code := runHook([]string{"install", "pi"}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("re-install pi failed: code=%d err=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "already installed") {
		t.Fatalf("expected already installed, got %q", out.String())
	}
	out.Reset()
	if code := runHook([]string{"status", "pi"}, opts, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "pi: installed (") {
		t.Fatalf("status pi after install: code=%d out=%q", code, out.String())
	}

	// 5. Outdated managed file is reported by status and cleanly upgraded by install.
	outdated := "// @ts-nocheck\n" + piHookManagedMarker + "\n// ship-herdr-hook-version: 0\nexport default function () {}\n"
	if err := os.WriteFile(extPath, []byte(outdated), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code := runHook([]string{"status", "pi"}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("status outdated pi failed: %d", code)
	}
	if !strings.Contains(out.String(), "installed") || !strings.Contains(out.String(), "outdated managed hook") {
		t.Fatalf("expected outdated managed hook note, got %q", out.String())
	}
	out.Reset()
	if code := runHook([]string{"install", "pi"}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("upgrade pi failed: code=%d err=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "upgraded outdated managed hook") {
		t.Fatalf("expected upgraded note, got %q", out.String())
	}
	upgradedRaw, _ := os.ReadFile(extPath)
	if string(upgradedRaw) != piHookScript {
		t.Fatalf("upgraded content does not match current piHookScript")
	}

	// 6. Uninstall removes managed file cleanly; second uninstall is a no-op.
	out.Reset()
	if code := runHook([]string{"uninstall", "pi"}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("uninstall pi failed: code=%d err=%s", code, errBuf.String())
	}
	if _, err := os.Stat(extPath); !os.IsNotExist(err) {
		t.Fatalf("expected %s removed on uninstall, err=%v", extPath, err)
	}
	out.Reset()
	if code := runHook([]string{"uninstall", "pi"}, opts, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "not present") {
		t.Fatalf("second uninstall pi: code=%d out=%q", code, out.String())
	}

	// 7. Foreign/unmanaged file protection: status warns, install & uninstall both refuse without modifying it.
	foreign := "// custom user extension\nexport default function (pi) {}\n"
	if err := os.WriteFile(extPath, []byte(foreign), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	if code := runHook([]string{"status", "pi"}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("status foreign pi failed: %d", code)
	}
	if !strings.Contains(out.String(), "not installed") || !strings.Contains(out.String(), "unmanaged file exists") {
		t.Fatalf("expected unmanaged file warning in status, got %q", out.String())
	}
	out.Reset()
	errBuf.Reset()
	if code := runHook([]string{"install", "pi"}, opts, &out, &errBuf); code == 0 || !strings.Contains(errBuf.String(), "refusing to overwrite unmanaged file") {
		t.Fatalf("expected install to refuse overwriting unmanaged file: code=%d err=%q", code, errBuf.String())
	}
	out.Reset()
	errBuf.Reset()
	if code := runHook([]string{"uninstall", "pi"}, opts, &out, &errBuf); code == 0 || !strings.Contains(errBuf.String(), "refusing to remove unmanaged file") {
		t.Fatalf("expected uninstall to refuse removing unmanaged file: code=%d err=%q", code, errBuf.String())
	}
	if gotForeign, _ := os.ReadFile(extPath); string(gotForeign) != foreign {
		t.Fatalf("foreign file was modified: %q", string(gotForeign))
	}

	// 8. Symlink target preservation with --settings override.
	dotDir := filepath.Join(base, "dotfiles")
	if err := os.MkdirAll(dotDir, 0o700); err != nil {
		t.Fatal(err)
	}
	realTarget := filepath.Join(dotDir, "ship-resume.ts")
	linkPath := filepath.Join(base, "custom-link.ts")
	if err := os.Symlink(realTarget, linkPath); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	// Dangling unmanaged symlink refused on uninstall.
	out.Reset()
	errBuf.Reset()
	if code := runHook([]string{"uninstall", "pi", "--settings", linkPath}, opts, &out, &errBuf); code == 0 || !strings.Contains(errBuf.String(), "refusing to remove unmanaged symlink") {
		t.Fatalf("expected uninstall to refuse dangling symlink: code=%d err=%q", code, errBuf.String())
	}
	// Install populates realTarget through symlink while preserving linkPath as a symlink.
	out.Reset()
	errBuf.Reset()
	if code := runHook([]string{"install", "pi", "--settings", linkPath}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("install through symlink failed: code=%d err=%s", code, errBuf.String())
	}
	if lfi, err := os.Lstat(linkPath); err != nil || lfi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("install replaced symlink instead of preserving it: fi=%v err=%v", lfi, err)
	}
	if gotTarget, _ := os.ReadFile(realTarget); string(gotTarget) != piHookScript {
		t.Fatalf("symlink target was not populated with piHookScript")
	}

	// 9. Tilde expansion in PI_CODING_AGENT_DIR (`~/custom-pi`) resolves under HOME (never touching real ~/.pi).
	fakeHome := filepath.Join(base, "fake-home")
	if err := os.MkdirAll(fakeHome, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", fakeHome)
	t.Setenv("USERPROFILE", fakeHome)
	t.Setenv("PI_CODING_AGENT_DIR", "~/custom-pi")
	out.Reset()
	errBuf.Reset()
	if code := runHook([]string{"install", "pi"}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("tilde PI_CODING_AGENT_DIR install failed: code=%d err=%s", code, errBuf.String())
	}
	if _, err := os.Stat(filepath.Join(fakeHome, "custom-pi", "extensions", "ship-resume.ts")); err != nil {
		t.Fatalf("expected ~/custom-pi/extensions/ship-resume.ts created under fakeHome: %v", err)
	}
}

func TestResumeEmitFromPiHook(t *testing.T) {
	isolateResumeEmitEnv(t)
	t.Setenv(resume.TokenEnv, "test-secret-token")

	sockDir, err := os.MkdirTemp("/tmp", "sh-pi-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "hc.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen %s: %v", sockPath, err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	var mu sync.Mutex
	var captured []map[string]string
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				br := bufio.NewReader(c)
				if _, err := br.ReadBytes('\n'); err != nil {
					return
				}
				_, _ = c.Write([]byte(`{"jsonrpc":"2.0","id":0,"result":{"version":"0.1.23","framed":true}}` + "\n"))
				for {
					f, err := hc.ReadFrame(br)
					if err != nil {
						return
					}
					var req struct {
						ID     uint64          `json:"id"`
						Method string          `json:"method"`
						Params json.RawMessage `json:"params"`
					}
					if json.Unmarshal(f.Payload, &req) != nil {
						return
					}
					var result any
					switch req.Method {
					case "terminal.get":
						result = map[string]any{"address": "tpi", "state": "live", "pid": 3131}
					case "terminal.label":
						var p struct {
							Labels map[string]string `json:"labels"`
						}
						if json.Unmarshal(req.Params, &p) == nil {
							mu.Lock()
							captured = append(captured, p.Labels)
							mu.Unlock()
						}
						result = map[string]any{}
					}
					respRaw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
					_, _ = c.Write(hc.EncodeFrame(0, hc.FrameData, respRaw))
				}
			}(conn)
		}
	}()

	ttyFile := filepath.Join(t.TempDir(), "tty.out")
	resetTTY := func() {
		if err := os.WriteFile(ttyFile, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// 1. session_start prefers absolute session_file (including paths with spaces) over session_id AND ignores untrusted stdin "pid".
	resetTTY()
	var out, errBuf bytes.Buffer
	code := runResumeEmitWithIO(
		context.Background(),
		[]string{"--from-pi-hook", "--tty", ttyFile},
		GlobalOptions{ForceText: true, CallerTerminal: "tpi", Socket: sockPath},
		strings.NewReader(`{"hook_event_name":"session_start","reason":"startup","mode":"tui","session_file":"/tmp/my project/pi sess 1.jsonl","session_id":"uuid-fallback","cwd":"/tmp","pid":99999999}`),
		&out,
		&errBuf,
	)
	if code != 0 || out.Len() != 0 || errBuf.Len() != 0 {
		t.Fatalf("pi session_start: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
	gotTTY, _ := os.ReadFile(ttyFile)
	if !strings.HasPrefix(string(gotTTY), "\x1b]7577;pid=") || strings.Contains(string(gotTTY), "pid=99999999:") {
		t.Fatalf("expected OSC 7577 using parent/resolved owner PID (never untrusted stdin pid), got %q", string(gotTTY))
	}
	mu.Lock()
	if len(captured) != 1 || captured[0]["ship.resume_agent"] != "pi" || captured[0]["ship.resume_id"] != "/tmp/my project/pi sess 1.jsonl" || captured[0]["ship.resume_argv"] != `["pi","--session","/tmp/my project/pi sess 1.jsonl"]` || captured[0]["ship.resume_owner_pid"] == "99999999" {
		t.Fatalf("unexpected pi labels after session_start: %+v", captured)
	}
	mu.Unlock()
	if quoted, err := resume.ShellCommandFromArgv([]string{"pi", "--session", "/tmp/my project/pi sess 1.jsonl"}); err != nil || quoted != "pi --session '/tmp/my project/pi sess 1.jsonl'" {
		t.Fatalf("expected spaces preserved and POSIX-quoted in ShellCommandFromArgv, got %q err=%v", quoted, err)
	}

	// 2. Fallback to session_id when session_file is empty or relative, and honor config.toml [agents.pi] overrides.
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(cfgPath, []byte("[agents.pi]\nrun = [\"custom-pi\"]\nresume_args = [\"--session={id}\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	resetTTY()
	code = runResumeEmitWithIO(
		context.Background(),
		[]string{"--from-pi-hook", "--pid", "5252", "--tty", ttyFile},
		GlobalOptions{ForceText: true, ConfigPath: cfgPath, CallerTerminal: "tpi", Socket: sockPath},
		strings.NewReader(`{"hook_event_name":"agent_start","mode":"tui","session_file":"relative/path.jsonl","session_id":"uuid-only-42","cwd":"/tmp"}`),
		&out,
		&errBuf,
	)
	if code != 0 || out.Len() != 0 || errBuf.Len() != 0 {
		t.Fatalf("pi agent_start fallback: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
	mu.Lock()
	if len(captured) != 2 || captured[1]["ship.resume_id"] != "uuid-only-42" || captured[1]["ship.resume_argv"] != `["custom-pi","--session=uuid-only-42"]` {
		t.Fatalf("expected fallback session_id + config override, got %+v", captured)
	}
	mu.Unlock()

	// 3. Ignored cases: non-TUI modes, persisted=false, ALL session_shutdown reasons (including quit,
	//    so SIGTERM/SIGHUP reboot never clears resume!), malformed JSON, empty session, >64KiB stdin, missing TTY.
	ignoredInputs := []string{
		`{"hook_event_name":"session_start","mode":"print","session_id":"x","cwd":"/tmp"}`,
		`{"hook_event_name":"session_start","mode":"json","session_id":"x","cwd":"/tmp"}`,
		`{"hook_event_name":"session_start","mode":"rpc","session_id":"x","cwd":"/tmp"}`,
		`{"hook_event_name":"session_start","mode":"","session_id":"x","cwd":"/tmp"}`,
		`{"hook_event_name":"session_start","mode":"tui","persisted":false,"session_id":"x","cwd":"/tmp"}`,
		`{"hook_event_name":"session_shutdown","reason":"quit","mode":"tui"}`,
		`{"hook_event_name":"session_shutdown","reason":"reload","mode":"tui"}`,
		`{"hook_event_name":"session_shutdown","reason":"new","mode":"tui"}`,
		`{"hook_event_name":"session_shutdown","reason":"resume","mode":"tui"}`,
		`{"hook_event_name":"session_shutdown","reason":"fork","mode":"tui"}`,
		`{"hook_event_name":"unknown_event","mode":"tui","session_id":"x"}`,
		`{"hook_event_name":"session_start","mode":"tui","session_file":"","session_id":""}`,
		`{malformed-json`,
		strings.Repeat(" ", (64<<10)+10),
	}
	for i, rawIn := range ignoredInputs {
		resetTTY()
		out.Reset()
		errBuf.Reset()
		rc := runResumeEmitWithIO(
			context.Background(),
			[]string{"--from-pi-hook", "--pid", "5252", "--tty", ttyFile},
			GlobalOptions{ForceText: true, CallerTerminal: "tpi", Socket: sockPath},
			strings.NewReader(rawIn),
			&out,
			&errBuf,
		)
		if rc != 0 || out.Len() != 0 || errBuf.Len() != 0 {
			t.Fatalf("case %d: expected silent exit 0, got rc=%d out=%q err=%q", i, rc, out.String(), errBuf.String())
		}
		if b, _ := os.ReadFile(ttyFile); len(b) != 0 {
			t.Fatalf("case %d: expected 0 TTY bytes written, got %q", i, string(b))
		}
	}
	mu.Lock()
	if len(captured) != 2 {
		t.Fatalf("ignored pi hook inputs must not label hc, got %d calls", len(captured))
	}
	mu.Unlock()

	// Missing TTY device never leaks OSC 7577 to stdout or errors to stderr.
	out.Reset()
	errBuf.Reset()
	if rc := runResumeEmitWithIO(
		context.Background(),
		[]string{"--from-pi-hook", "--pid", "5252", "--tty", filepath.Join(t.TempDir(), "no-such-tty")},
		GlobalOptions{ForceText: true},
		strings.NewReader(`{"hook_event_name":"session_start","mode":"tui","session_id":"uuid-1","cwd":"/tmp"}`),
		&out,
		&errBuf,
	); rc != 0 || out.Len() != 0 || errBuf.Len() != 0 {
		t.Fatalf("missing tty should exit 0 silently: rc=%d out=%q err=%q", rc, out.String(), errBuf.String())
	}

	// 4. Pi >= 1.11 version split: when OSC7577_TOKEN was taken/deleted by native Pi,
	//    --from-pi-hook writes 0 OSC 7577 bytes and updates ONLY Layer 2 hc labels.
	t.Setenv(resume.TokenEnv, "")
	resetTTY()
	code = runResumeEmitWithIO(
		context.Background(),
		[]string{"--from-pi-hook", "--pid", "5252", "--tty", ttyFile},
		GlobalOptions{ForceText: true, CallerTerminal: "tpi", Socket: sockPath},
		strings.NewReader(`{"hook_event_name":"session_start","reason":"fork","mode":"tui","session_file":"/tmp/pi-fork.jsonl","cwd":"/tmp"}`),
		&out,
		&errBuf,
	)
	if code != 0 || out.Len() != 0 || errBuf.Len() != 0 {
		t.Fatalf("pi >= 1.11 Layer-2-only emit failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
	if gotNoToken, _ := os.ReadFile(ttyFile); len(gotNoToken) != 0 {
		t.Fatalf("expected 0 OSC 7577 bytes when OSC7577_TOKEN is absent (Pi >= 1.11), got %q", string(gotNoToken))
	}
	mu.Lock()
	if len(captured) != 3 || captured[2]["ship.resume_id"] != "/tmp/pi-fork.jsonl" {
		t.Fatalf("expected Layer 2 ship.resume_id updated to /tmp/pi-fork.jsonl, got %+v", captured)
	}
	mu.Unlock()

	// 5. Defense-in-depth non-interactive Pi argv helper + mutual exclusion with other --from-*-hook flags.
	for _, nonInt := range [][]string{
		{"pi", "-p", "hi"},
		{"node", "/opt/pi/dist/cli.js", "--print"},
		{"pi", "--no-session"},
		{"pi", "--mode", "json"},
		{"pi", "--mode=rpc"},
	} {
		if !isNonInteractivePiArgv(nonInt) {
			t.Errorf("expected isNonInteractivePiArgv(%v) == true", nonInt)
		}
	}
	for _, inter := range [][]string{
		{"pi"},
		{"pi", "--continue"},
		{"pi", "--session", "/tmp/s.jsonl"},
		{"pi", "--mode", "tui"},
		{"pi", "--", "-p"},
	} {
		if isNonInteractivePiArgv(inter) {
			t.Errorf("expected isNonInteractivePiArgv(%v) == false", inter)
		}
	}
	if rc := runResumeEmitWithIO(context.Background(), []string{"--from-pi-hook", "--from-codex-hook"}, GlobalOptions{ForceText: true}, strings.NewReader(`{}`), &out, &errBuf); rc != 2 {
		t.Fatalf("expected exit 2 on conflicting hook flags, got %d", rc)
	}
}

func TestPiExtensionScriptLifecycleUnderNode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ship wrapper test runs on Unix")
	}
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}

	dir := t.TempDir()
	extTS := filepath.Join(dir, "ship-resume.ts")
	var out, errBuf bytes.Buffer
	if code := runHook([]string{"install", "pi", "--settings", extTS}, GlobalOptions{ForceText: true}, &out, &errBuf); code != 0 {
		t.Fatalf("install pi failed: code=%d err=%s", code, errBuf.String())
	}
	// Copy exact installed bytes to .mjs so Node 18/20/22/24/26 all import it natively without TS loader flags.
	rawTS, err := os.ReadFile(extTS)
	if err != nil {
		t.Fatal(err)
	}
	extMJS := filepath.Join(dir, "ship-resume.mjs")
	if err := os.WriteFile(extMJS, rawTS, 0o600); err != nil {
		t.Fatal(err)
	}

	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	logFile := filepath.Join(dir, "invocations.jsonl")
	fakeShip := filepath.Join(binDir, "ship")
	fakeShipScript := "#!/bin/sh\n" +
		"if [ \"$1\" != \"resume-emit\" ] || [ \"$2\" != \"--from-pi-hook\" ] || [ $# -ne 2 ]; then\n" +
		"  exit 9\n" +
		"fi\n" +
		"payload=$(cat)\n" +
		"printf '%s\\n' \"$payload\" >> \"" + logFile + "\"\n"
	if err := os.WriteFile(fakeShip, []byte(fakeShipScript), 0o700); err != nil {
		t.Fatal(err)
	}

	driver := filepath.Join(dir, "driver.mjs")
	driverSrc := `import ext from ` + strconvQuote(extMJS) + `;

const handlers = {};
const pi = {
  on(ev, fn) {
    handlers[ev] = fn;
  },
};
ext(pi);

if ("session_shutdown" in handlers) {
  throw new Error("ship-resume.ts must NOT hook session_shutdown (SIGTERM/SIGHUP emits reason=quit)");
}

let mode = "tui";
let persisted = true;
let sessionFile = "";
let sessionId = "id-1";
let cwd = "/srv/proj";
const ctx = () => ({
  mode,
  cwd,
  sessionManager: {
    isPersisted: () => persisted,
    getSessionFile: () => sessionFile,
    getSessionId: () => sessionId,
  },
});

const flush = () => new Promise((r) => setTimeout(r, 120));

// 1. No herdr env -> no-op.
delete process.env.OSC7577_TOKEN;
delete process.env.HC_TERMINAL_ID;
delete process.env.HC_TERMINAL;
handlers.session_start({ reason: "startup" }, ctx());
await flush();

// 2. Pi >= 1.11 env (OSC7577_TOKEN deleted, HC_TERMINAL_ID set), but non-tui mode -> no-op.
process.env.HC_TERMINAL_ID = "t7p";
mode = "rpc";
handlers.session_start({ reason: "startup" }, ctx());
await flush();

// 3. TUI mode, persisted=false -> no-op.
mode = "tui";
persisted = false;
handlers.session_start({ reason: "startup" }, ctx());
await flush();

// 4. TUI mode, persisted=true, startup with sessionId only -> emits session_start (#1).
persisted = true;
handlers.session_start({ reason: "startup" }, ctx());
await flush();

// 5. agent_start with unchanged ref & cwd -> deduped (0 spawns).
handlers.agent_start({}, ctx());
await flush();

// 6. Lazy session file created before prompt -> agent_start re-emits (#2).
sessionFile = "/srv/proj/sess-1.jsonl";
handlers.agent_start({}, ctx());
await flush();

// 7. Repeat agent_start unchanged -> deduped (0 spawns).
handlers.agent_start({}, ctx());
await flush();

// 8. /reload on live session -> session_start(reload) ALWAYS re-emits (#3).
handlers.session_start({ reason: "reload" }, ctx());
await flush();

// 9. /fork to a new session -> session_start(fork) updates Layer 2 immediately (#4).
sessionFile = "/srv/proj/sess-fork-2.jsonl";
sessionId = "id-fork-2";
handlers.session_start({ reason: "fork" }, ctx());
await flush();

// 10. Switch to unpersisted session -> disarms without emitting clear; ENOENT PATH never throws.
persisted = false;
handlers.session_start({ reason: "new" }, ctx());
const savedPath = process.env.PATH;
process.env.PATH = "/nonexistent-ship-bin-dir";
persisted = true;
sessionFile = "/srv/proj/sess-enoent.jsonl";
handlers.session_start({ reason: "new" }, ctx());
await flush();
process.env.PATH = savedPath;
`
	if err := os.WriteFile(driver, []byte(driverSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(nodeBin, driver)
	cmd.Env = append(os.Environ(), "PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if outBytes, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("node driver failed: %v\n%s", err, string(outBytes))
	}

	rawLog, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read invocation log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(rawLog)), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected exactly 4 hook invocations, got %d:\n%s", len(lines), string(rawLog))
	}
	wantEvents := []struct {
		ev     string
		reason string
		file   string
		id     string
	}{
		{"session_start", "startup", "", "id-1"},
		{"agent_start", "", "/srv/proj/sess-1.jsonl", "id-1"},
		{"session_start", "reload", "/srv/proj/sess-1.jsonl", "id-1"},
		{"session_start", "fork", "/srv/proj/sess-fork-2.jsonl", "id-fork-2"},
	}
	for i, w := range wantEvents {
		var got struct {
			Ev     string `json:"hook_event_name"`
			Reason string `json:"reason"`
			File   string `json:"session_file"`
			ID     string `json:"session_id"`
		}
		if err := json.Unmarshal([]byte(lines[i]), &got); err != nil {
			t.Fatalf("parse log line %d (%s): %v", i, lines[i], err)
		}
		if got.Ev != w.ev || got.Reason != w.reason || got.File != w.file || got.ID != w.id {
			t.Fatalf("invocation %d = %+v, want %+v", i, got, w)
		}
	}
}

func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
