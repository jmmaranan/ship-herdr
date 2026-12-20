package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jmmaranan/ship-herdr/internal/control"
	"github.com/jmmaranan/ship-herdr/internal/diag"
	"github.com/jmmaranan/ship-herdr/internal/programs"
)

func testReportOpts(t *testing.T, diagDir string) GlobalOptions {
	t.Helper()
	t.Setenv("HC_TERMINAL_ID", "")
	t.Setenv("HC_SESSION", "")
	t.Setenv("HC_SOCKET", "")
	return GlobalOptions{
		Version:       "0.3.15",
		Commit:        "deadbee",
		HCBinary:      filepath.Join(t.TempDir(), "no-hc"),
		ConfigPath:    filepath.Join(t.TempDir(), "nonexistent.toml"),
		ControlSocket: filepath.Join(t.TempDir(), "no-control.sock"),
		DiagDir:       diagDir,
		StdoutIsTTY:   false, // verify default/piped stays Markdown unless --json is explicit
	}
}

func TestReportPreviewJSONCrashAndCopy(t *testing.T) {
	if !IsSubcommand("report") {
		t.Fatalf("expected IsSubcommand(\"report\") == true")
	}

	diagDir := filepath.Join(t.TempDir(), "logs")
	store := diag.NewStore(diag.StoreOptions{Dir: diagDir})
	meta := diag.BuildMeta{Version: "0.3.15", Commit: "deadbee"}
	_ = store.LogError(meta, "hc", "disconnect", errors.New("Authorization: Bearer topsecret1234567890"), nil)

	// 1. Default (piped) prints sanitized Markdown, NOT JSON.
	var stdout, stderr bytes.Buffer
	opts := testReportOpts(t, diagDir)
	code := Run(context.Background(), []string{"report"}, opts, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("ship report exited %d: stderr=%s", code, stderr.String())
	}
	md := stdout.String()
	if !strings.Contains(md, "### Versions") || !strings.Contains(md, "### Recent Errors (1)") {
		t.Fatalf("expected Markdown sections in default output:\n%s", md)
	}
	if strings.Contains(md, "topsecret1234567890") {
		t.Fatalf("secret leaked in report preview:\n%s", md)
	}

	// 2. Explicit --json outputs valid ReportBundle JSON.
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"report", "--json", "--title", "bug: json test"}, opts, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("ship report --json exited %d: stderr=%s", code, stderr.String())
	}
	var bundle diag.ReportBundle
	if err := json.Unmarshal(stdout.Bytes(), &bundle); err != nil {
		t.Fatalf("unmarshal --json output: %v\n%s", err, stdout.String())
	}
	if bundle.Title != "bug: json test" || bundle.ErrorCount != 1 || bundle.HasCrash {
		t.Fatalf("unexpected JSON bundle: %+v", bundle)
	}

	// 3. --crash fails cleanly when no pending crash exists.
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"report", "--crash"}, opts, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "no pending crash") {
		t.Fatalf("expected exit 1 with no pending crash, got code=%d stderr=%q", code, stderr.String())
	}

	// 4. Write a pending crash; --crash now succeeds and includes Crash Trace.
	if err := store.WriteCrash(meta, "panic in test", []byte("goroutine 1:\nmain.go:10\n")); err != nil {
		t.Fatalf("WriteCrash: %v", err)
	}
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"report", "--crash", "--preview"}, opts, &stdout, &stderr)
	if code != 0 || !strings.Contains(stdout.String(), "### Crash Trace") {
		t.Fatalf("ship report --crash --preview failed: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}

	// 5. --copy copies bundle via CopyClipboardFn.
	var copied string
	opts.CopyClipboardFn = func(s string) error {
		copied = s
		return nil
	}
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"report", "--copy"}, opts, &stdout, &stderr)
	if code != 0 || !strings.Contains(copied, "### Crash Trace") {
		t.Fatalf("ship report --copy failed: code=%d copiedLen=%d stderr=%q", code, len(copied), stderr.String())
	}
}

func TestReportEditBrowserAndGH(t *testing.T) {
	diagDir := filepath.Join(t.TempDir(), "logs")
	store := diag.NewStore(diag.StoreOptions{Dir: diagDir})
	if err := store.WriteCrash(diag.BuildMeta{Version: "0.3.15", Commit: "deadbee"}, "boom", []byte("stack\n")); err != nil {
		t.Fatalf("WriteCrash: %v", err)
	}

	// 1. --edit writes private 0700 dir / 0600 file, reads edits back, and removes dir.
	opts := testReportOpts(t, diagDir)
	var editDir string
	opts.RunEditorCmd = func(path string) error {
		editDir = filepath.Dir(path)
		if runtime.GOOS != "windows" {
			if fi, err := os.Stat(editDir); err != nil || fi.Mode().Perm() != 0o700 {
				t.Errorf("edit temp dir perm = %v err=%v", fi.Mode().Perm(), err)
			}
			if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
				t.Errorf("edit temp file perm = %v err=%v", fi.Mode().Perm(), err)
			}
		}
		return os.WriteFile(path, []byte("### Custom Edited Bundle\n"+strings.Repeat("line 0123456789\n", 300)), 0o600)
	}

	// 2. --browser interactive cancel does not invoke OpenURLFn.
	var openedURL, copied string
	opts.OpenURLFn = func(u string) error {
		openedURL = u
		return nil
	}
	opts.CopyClipboardFn = func(s string) error {
		copied = s
		return nil
	}
	opts.Stdin = strings.NewReader("n\n")
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"report", "--edit", "--browser"}, opts, &stdout, &stderr)
	if code != 0 || openedURL != "" || !strings.Contains(stdout.String(), "Cancelled.") {
		t.Fatalf("expected browser cancel, got code=%d opened=%q stdout=%q stderr=%q", code, openedURL, stdout.String(), stderr.String())
	}
	if _, err := os.Stat(editDir); !os.IsNotExist(err) {
		t.Fatalf("expected edit temp dir cleaned up, stat err=%v", err)
	}

	// 3. --browser --yes with >4096B edited bundle triggers clipboard fallback and opens capped URL.
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"report", "--edit", "--browser", "--yes"}, opts, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("ship report --browser --yes failed: code=%d stderr=%q", code, stderr.String())
	}
	if openedURL == "" || len(openedURL) > diag.MaxBrowserURLLen {
		t.Fatalf("unexpected browser URL len=%d: %q", len(openedURL), openedURL)
	}
	if !strings.Contains(copied, "### Custom Edited Bundle") {
		t.Fatalf("expected >4096B browser fallback to copy edited bundle")
	}

	// 4. --gh fails cleanly when gh is not authenticated.
	opts.RunEditorCmd = nil
	opts.GHSubmitOpts = &diag.GHSubmitOptions{
		LookPath: func(string) (string, error) { return "", errors.New("not found") },
	}
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"report", "--gh", "--yes"}, opts, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "not found") {
		t.Fatalf("expected exit 1 on missing gh, got code=%d stderr=%q", code, stderr.String())
	}

	// 5. --gh interactive cancel skips gh issue create and preserves pending crash.
	submitCalled := false
	opts.GHSubmitOpts = &diag.GHSubmitOptions{
		LookPath: func(string) (string, error) { return "/usr/bin/gh", nil },
		RunCommand: func(_ context.Context, _ string, argv []string) (string, string, error) {
			if len(argv) >= 2 && argv[0] == "auth" && argv[1] == "status" {
				return "Logged in", "", nil
			}
			submitCalled = true
			return "https://github.com/" + diag.GitHubRepoSlug + "/issues/555\n", "", nil
		},
	}
	opts.Stdin = strings.NewReader("n\n")
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"report", "--gh"}, opts, &stdout, &stderr)
	if code != 0 || submitCalled {
		t.Fatalf("expected --gh cancel, code=%d submitCalled=%v", code, submitCalled)
	}
	if rec, err := store.LoadPendingCrash(); err != nil || rec == nil {
		t.Fatalf("expected pending crash preserved on cancel, rec=%+v err=%v", rec, err)
	}

	// 6. --gh -y submits issue, prints URL, and clears last-crash.md.
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"report", "--crash", "--gh", "-y", "--title", "bug: crash"}, opts, &stdout, &stderr)
	if code != 0 || !submitCalled || !strings.Contains(stdout.String(), "https://github.com/"+diag.GitHubRepoSlug+"/issues/555") {
		t.Fatalf("expected --gh -y success, code=%d submitCalled=%v stdout=%q stderr=%q", code, submitCalled, stdout.String(), stderr.String())
	}
	if rec, err := store.LoadPendingCrash(); err != nil || rec != nil {
		t.Fatalf("expected pending crash cleared after --gh submission, rec=%+v err=%v", rec, err)
	}
}

func TestReportTUISocketValidationAndCompletions(t *testing.T) {
	// Short /tmp/sh-* directory to stay well under macOS's 104-byte Unix sun_path limit.
	sockDir, err := os.MkdirTemp("/tmp", "sh-rep-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "ctl.sock")

	var gotReq control.Request
	srv, err := control.Listen(sockPath, func(_ context.Context, req control.Request) control.Response {
		gotReq = req
		return control.Response{OK: true, Data: map[string]any{"modal": "report"}}
	})
	if err != nil {
		t.Fatalf("control.Listen: %v", err)
	}
	defer func() { _ = srv.Close() }()

	opts := testReportOpts(t, filepath.Join(t.TempDir(), "logs"))
	opts.ControlSocket = sockPath
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"report", "--tui", "--crash", "--title=bug: from cli"}, opts, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("ship report --tui exited %d: stderr=%q", code, stderr.String())
	}
	if gotReq.Op != "do" || gotReq.Command != "app.report_issue" {
		t.Fatalf("unexpected control request: %+v", gotReq)
	}
	if gotReq.Args["crash"] != true || gotReq.Args["title"] != "bug: from cli" {
		t.Fatalf("unexpected control args: %+v", gotReq.Args)
	}

	// Conflicting & invalid flag combinations exit 2.
	invalidCases := [][]string{
		{"report", "--gh", "--browser"},
		{"report", "--tui", "--copy"},
		{"report", "--json", "--copy"},
		{"report", "--title"},
		{"report", "--agent"},
		{"report", "--agent", "claude"},
		{"report", "--troubleshoot", "--gh"},
		{"report", "--troubleshoot", "--json"},
		{"report", "--bogus"},
	}
	for _, argv := range invalidCases {
		stdout.Reset()
		stderr.Reset()
		if got := Run(context.Background(), argv, opts, &stdout, &stderr); got != 2 {
			t.Errorf("Run(%v) = %d, want 2 (stderr=%q)", argv, got, stderr.String())
		}
	}

	// Shell completions include report subcommand, --troubleshoot/--agent, and app.report_issue.
	for _, sh := range []string{"bash", "zsh", "fish"} {
		script, err := GenerateCompletion(sh)
		if err != nil {
			t.Fatalf("GenerateCompletion(%s): %v", sh, err)
		}
		wants := []string{"report", "--crash", "--browser", "--gh", "--tui", "--troubleshoot", "--agent", "app.report_issue"}
		if sh == "fish" {
			wants = []string{"report", "-l crash", "-l browser", "-l gh", "-l tui", "-l troubleshoot", "-l agent", "app.report_issue"}
		}
		for _, want := range wants {
			if !strings.Contains(script, want) {
				t.Errorf("%s completion missing %q", sh, want)
			}
		}
	}

	// Verify skill.md enforces read-only agent guard for ship report AND app.report_issue (M2/M3).
	skill := SkillText()
	for _, want := range []string{
		"NEVER run `ship report --gh`",
		"`ship report --browser`",
		"`ship report --troubleshoot`",
		"`ship do app.report_issue` with `troubleshoot` or `agent`",
		"`--yes`",
	} {
		if !strings.Contains(skill, want) {
			t.Errorf("skill.md missing report safety guard %q", want)
		}
	}

	// Verify CLI editor resolution respects config.toml editor + POSIX quoting and does NOT inject "--" (L1).
	cfgFile := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(cfgFile, []byte("editor = \"omarchy-launch-editor --inline --title 'Ship Report'\"\n"), 0o600); err != nil {
		t.Fatalf("write config.toml: %v", err)
	}
	argv := resolveCLIEditorArgv(cfgFile, "/tmp/ship-report-edit/report.md")
	wantArgv := []string{"omarchy-launch-editor", "--inline", "--title", "Ship Report", "/tmp/ship-report-edit/report.md"}
	if strings.Join(argv, "\x00") != strings.Join(wantArgv, "\x00") {
		t.Fatalf("resolveCLIEditorArgv = %q, want %q", argv, wantArgv)
	}

	// Verify CLI URL opener rejects non-web / unsafe URLs via shared ValidateOpenURL (L2).
	for _, bad := range []string{"javascript:alert(1)", "mailto:a@b.com", "-flag", "file:///etc/passwd"} {
		if err := openReportURLCLI(bad, opts); err == nil {
			t.Errorf("openReportURLCLI(%q) unexpectedly succeeded", bad)
		}
	}
}

func TestReportTroubleshootTUIAndHeadless(t *testing.T) {
	byKey := make(map[string]programs.Info)
	for _, ag := range programs.StartableAgents() {
		byKey[ag.Key] = ag
	}

	// 1. Live TUI reachable: ship report --troubleshoot --agent agy dispatches app.report_issue.
	sockDir, err := os.MkdirTemp("/tmp", "sh-trb-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "ctl.sock")

	var gotReq control.Request
	pickerResp := false
	srv, err := control.Listen(sockPath, func(_ context.Context, req control.Request) control.Response {
		gotReq = req
		return control.Response{OK: true, Data: map[string]any{
			"picking_agent": pickerResp,
			"launched":      !pickerResp,
			"modal":         "",
		}}
	})
	if err != nil {
		t.Fatalf("control.Listen: %v", err)
	}
	defer func() { _ = srv.Close() }()

	opts := testReportOpts(t, filepath.Join(t.TempDir(), "logs"))
	opts.ControlSocket = sockPath
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"report", "--troubleshoot", "--agent", "agy"}, opts, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("ship report --troubleshoot (TUI) exited %d: stderr=%q", code, stderr.String())
	}
	if gotReq.Op != "do" || gotReq.Command != "app.report_issue" || gotReq.Args["troubleshoot"] != true || gotReq.Args["agent"] != "agy" {
		t.Fatalf("unexpected TUI control request: %+v", gotReq)
	}
	if !strings.Contains(stdout.String(), "Started local troubleshooting session") {
		t.Fatalf("unexpected stdout for direct TUI launch: %q", stdout.String())
	}

	// 1b. When TUI opens the inline agent picker, CLI prints picker message (L2).
	pickerResp = true
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"report", "--troubleshoot"}, opts, &stdout, &stderr)
	if code != 0 || !strings.Contains(stdout.String(), "agent picker") {
		t.Fatalf("expected picker message, got code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}

	// 1c. Post-connect timeout / non-dial error MUST NOT fall back to headless launch (L1).
	slowSockDir, err := os.MkdirTemp("/tmp", "sh-slw-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(slowSockDir) })
	slowSock := filepath.Join(slowSockDir, "ctl.sock")
	unblock := make(chan struct{})
	slowSrv, err := control.Listen(slowSock, func(_ context.Context, _ control.Request) control.Response {
		<-unblock
		return control.Response{OK: true}
	})
	if err != nil {
		t.Fatalf("control.Listen slow: %v", err)
	}
	t.Cleanup(func() {
		close(unblock)
		_ = slowSrv.Close()
	})
	headlessCalled := false
	slowOpts := opts
	slowOpts.ControlSocket = slowSock
	slowOpts.DetectAgentsFn = func() []programs.Info { return []programs.Info{byKey["claude"]} }
	slowOpts.RunTroubleshootCmd = func(context.Context, string, []string) error {
		headlessCalled = true
		return nil
	}
	shortCtx, cancelShort := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancelShort()
	stdout.Reset()
	stderr.Reset()
	code = Run(shortCtx, []string{"report", "--troubleshoot"}, slowOpts, &stdout, &stderr)
	if code != 1 || headlessCalled {
		t.Fatalf("expected exit 1 WITHOUT headless fallback on post-connect timeout, got code=%d headlessCalled=%v stderr=%q", code, headlessCalled, stderr.String())
	}

	// 2. Headless fallback (no live TUI): 0 agents -> exit 1 with guidance.
	opts.ControlSocket = filepath.Join(t.TempDir(), "missing.sock")
	opts.TroubleshootBaseDir = t.TempDir()
	opts.DetectAgentsFn = func() []programs.Info { return nil }
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"report", "--troubleshoot"}, opts, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "no local coding agent") {
		t.Fatalf("expected exit 1 for 0 local agents, got code=%d stderr=%q", code, stderr.String())
	}

	// 3. Headless fallback with multiple agents + unknown --agent -> exit 1 listing installed.
	opts.DetectAgentsFn = func() []programs.Info {
		return []programs.Info{byKey["claude"], byKey["opencode"]}
	}
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"report", "--troubleshoot", "--agent=unknown"}, opts, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "claude, opencode") {
		t.Fatalf("expected exit 1 listing installed agents, got code=%d stderr=%q", code, stderr.String())
	}

	// 4. Headless fallback with explicit --agent opencode -> creates 0700 dir with 0600 BRIEF.md & diagnostics.md.
	var gotDir string
	var gotArgv []string
	opts.RunTroubleshootCmd = func(_ context.Context, dir string, argv []string) error {
		gotDir = dir
		gotArgv = append([]string(nil), argv...)
		return nil
	}
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"report", "--troubleshoot", "--agent", "opencode"}, opts, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("headless --troubleshoot --agent opencode exited %d: stderr=%q", code, stderr.String())
	}
	if len(gotArgv) != 3 || gotArgv[0] != "opencode" || gotArgv[1] != "--prompt" {
		t.Fatalf("unexpected headless opencode argv: %#v", gotArgv)
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(gotDir); err != nil || fi.Mode().Perm() != 0o700 {
			t.Fatalf("headless diag dir perm = %v err=%v, want 0700", fi.Mode().Perm(), err)
		}
		for _, fn := range []string{"diagnostics.md", "BRIEF.md"} {
			if fi, err := os.Stat(filepath.Join(gotDir, fn)); err != nil || fi.Mode().Perm() != 0o600 {
				t.Fatalf("headless %s perm = %v err=%v, want 0600", fn, fi.Mode().Perm(), err)
			}
		}
	}

	// 5. Headless fallback without --agent picks first installed and notes other available agents.
	gotArgv = nil
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"report", "--troubleshoot"}, opts, &stdout, &stderr)
	if code != 0 || len(gotArgv) != 2 || gotArgv[0] != "claude" {
		t.Fatalf("headless default agent failed: code=%d argv=%#v stderr=%q", code, gotArgv, stderr.String())
	}
	if !strings.Contains(stdout.String(), "opencode") {
		t.Fatalf("expected stdout to mention other available agent opencode, got %q", stdout.String())
	}
}

func TestCLIReportLogsTextJSONAndEmpty(t *testing.T) {
	logDir := filepath.Join(t.TempDir(), "logs")
	opts := testReportOpts(t, logDir)
	var stdout, stderr bytes.Buffer

	// 1. Empty store prints clear message.
	if code := Run(context.Background(), []string{"report", "--logs"}, opts, &stdout, &stderr); code != 0 || !strings.Contains(stdout.String(), "No recent errors logged.") {
		t.Fatalf("expected empty logs msg, got code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}

	// 2. Conflicting action flags exit 2 (including --agent, --title, --yes, --preview).
	for _, argv := range [][]string{
		{"report", "--logs", "--crash"},
		{"report", "--logs", "--agent", "claude"},
		{"report", "--logs", "--title", "x"},
		{"report", "--logs", "--yes"},
		{"report", "--logs", "--preview"},
	} {
		stdout.Reset()
		stderr.Reset()
		if code := Run(context.Background(), argv, opts, &stdout, &stderr); code != 2 {
			t.Fatalf("expected exit 2 for %v, got %d (stderr=%q)", argv, code, stderr.String())
		}
	}

	// 3. Populated store outputs scrubbed lines in text and JSON modes.
	home := t.TempDir()
	t.Setenv("HOME", home)
	store := diag.NewStore(diag.StoreOptions{Dir: logDir})
	_ = store.LogError(diag.BuildMeta{Version: "0.3.16", Commit: "abc"}, "editor", "open editor failed ("+home+"/bin/nvim)", errors.New("not found"), nil)

	stdout.Reset()
	stderr.Reset()
	if code := Run(context.Background(), []string{"report", "--logs"}, opts, &stdout, &stderr); code != 0 {
		t.Fatalf("report --logs failed: code=%d stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "[editor]") || !strings.Contains(stdout.String(), "open editor failed") || strings.Contains(stdout.String(), home) {
		t.Fatalf("unexpected --logs output: %q", stdout.String())
	}

	jsonOpts := opts
	jsonOpts.JSON = true
	stdout.Reset()
	stderr.Reset()
	if code := Run(context.Background(), []string{"report", "--logs", "--json"}, jsonOpts, &stdout, &stderr); code != 0 {
		t.Fatalf("report --logs --json failed: code=%d stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"count": 1`) || !strings.Contains(stdout.String(), `"editor"`) || strings.Contains(stdout.String(), home) {
		t.Fatalf("unexpected --logs --json output: %q", stdout.String())
	}

	// 4. Completions include --logs.
	for _, sh := range []string{"bash", "zsh", "fish"} {
		script, err := GenerateCompletion(sh)
		if err != nil {
			t.Fatalf("GenerateCompletion(%s): %v", sh, err)
		}
		want := "--logs"
		if sh == "fish" {
			want = "-l logs"
		}
		if !strings.Contains(script, want) {
			t.Errorf("%s completion missing %q", sh, want)
		}
	}
}
