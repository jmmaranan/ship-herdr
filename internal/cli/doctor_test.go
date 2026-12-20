package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmmaranan/ship-herdr/internal/control"
	"github.com/jmmaranan/ship-herdr/internal/programs"
)

func TestDoctorTextJSONReportAndRedaction(t *testing.T) {
	defer programs.ResetOverrides()
	tmpDir, err := os.MkdirTemp("/tmp", "sh-doc-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmpDir) })
	cfgPath := filepath.Join(tmpDir, "config.toml")
	// Include a deliberate keybind conflict so doctor flags it cleanly.
	rawCfg := `theme = "catppuccin"
[keys]
zoom = ["prefix+z"]
open_board = ["prefix+z"]

[agents.custombot]
name = "CustomBot"
run = ["custombot"]
model_flag = "--model"
`
	if err := os.WriteFile(cfgPath, []byte(rawCfg), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	opts := GlobalOptions{
		Version:       "0.3.6-test",
		ConfigPath:    cfgPath,
		ControlSocket: filepath.Join(tmpDir, "nonexistent.sock"),
		HCBinary:      "nonexistent-hc-binary-for-doctor-test",
		StdoutIsTTY:   true,
	}

	// 1. Human text output reports missing hc as error (exit 1) and flags key conflict.
	var out, errBuf bytes.Buffer
	code := Run(context.Background(), []string{"doctor"}, opts, &out, &errBuf)
	if code != 1 {
		t.Fatalf("expected exit code 1 when hc binary is missing, got %d (out=%q err=%q)", code, out.String(), errBuf.String())
	}
	txt := out.String()
	for _, want := range []string{"ship-herdr doctor", "herdr-core", "config", "Keybind conflicts", "agents=1"} {
		if !strings.Contains(txt, want) {
			t.Errorf("doctor text output missing %q:\n%s", want, txt)
		}
	}

	// 2. JSON output decodes into DoctorReport cleanly.
	out.Reset()
	errBuf.Reset()
	code = Run(context.Background(), []string{"doctor", "--json"}, opts, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected --json writePrettyJSON exit 0, got %d err=%q", code, errBuf.String())
	}
	var rep DoctorReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("decode doctor json: %v\nraw=%s", err, out.String())
	}
	if rep.ShipVersion != "0.3.6-test" || len(rep.KeyConflicts) == 0 || len(rep.Checks) < 4 {
		t.Fatalf("unexpected DoctorReport: %+v", rep)
	}

	// 3. --report outputs sanitized Markdown table ready for GitHub issue forms.
	out.Reset()
	errBuf.Reset()
	_ = Run(context.Background(), []string{"doctor", "--report"}, opts, &out, &errBuf)
	md := out.String()
	for _, want := range []string{"### Diagnostics (`ship doctor --report`)", "| Check | Status | Detail |", "**Config / Keybind warnings:**"} {
		if !strings.Contains(md, want) {
			t.Errorf("doctor --report output missing %q:\n%s", want, md)
		}
	}

	// 4. --help exits 0 and unknown arg exits 2.
	out.Reset()
	errBuf.Reset()
	if code := Run(context.Background(), []string{"doctor", "--help"}, opts, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "--report") {
		t.Fatalf("unexpected doctor --help: code=%d out=%q", code, out.String())
	}
	if code := Run(context.Background(), []string{"doctor", "--bogus"}, opts, &out, &errBuf); code != 2 {
		t.Fatalf("expected exit 2 on unknown flag, got %d", code)
	}

	// 5. All three shell completion scripts include `doctor`.
	for _, sh := range []string{"bash", "zsh", "fish"} {
		script, err := GenerateCompletion(sh)
		if err != nil || !strings.Contains(script, "doctor") {
			t.Errorf("%s completion missing doctor (err=%v)", sh, err)
		}
	}
}

func TestDoctorControlStatusDefaultSessionAndReportRedaction(t *testing.T) {
	defer programs.ResetOverrides()
	tmpDir, err := os.MkdirTemp("/tmp", "sh-doc-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmpDir) })
	fakeHome := filepath.Join(tmpDir, "secret-user-home")
	if err := os.MkdirAll(fakeHome, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", fakeHome)
	t.Setenv("HC_SESSION", "")

	// 1. Broken config.toml inside fakeHome must NOT leak fakeHome in --report.
	badCfg := filepath.Join(fakeHome, "config.toml")
	if err := os.WriteFile(badCfg, []byte("theme = [broken\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 2. Live control socket answering Op="status" reports LiveTUI=true with status="ok" (no --takeover hint).
	ctrlSock := filepath.Join(tmpDir, "ctrl.sock")
	srv, err := control.Listen(ctrlSock, func(_ context.Context, req control.Request) control.Response {
		if req.Op != "status" {
			return control.Response{OK: false, Error: "unexpected op: " + req.Op}
		}
		data, _ := json.Marshal(control.StatusSnapshot{
			Mode:           "NORMAL",
			WorkspaceCount: 2,
			CoreConnected:  true,
		})
		return control.Response{OK: true, Data: data}
	})
	if err != nil {
		t.Fatalf("control.Listen: %v", err)
	}
	defer srv.Close()

	// 3. Default session socket under temp XDG_RUNTIME_DIR/herdr-core/default.sock is discovered when HC_SESSION="".
	xdgDir := filepath.Join(tmpDir, "xdg")
	hcDir := filepath.Join(xdgDir, "herdr-core")
	if err := os.MkdirAll(hcDir, 0o700); err != nil {
		t.Fatal(err)
	}
	defSock := filepath.Join(hcDir, "default.sock")
	ln, err := net.Listen("unix", defSock)
	if err != nil {
		t.Fatalf("listen fake default.sock: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	t.Setenv("XDG_RUNTIME_DIR", xdgDir)

	// Put a dummy executable named "hc" on PATH so doctor exercises the live default.sock dial path.
	binDir := filepath.Join(tmpDir, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	fakeHC := filepath.Join(binDir, "hc")
	if err := os.WriteFile(fakeHC, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	opts := GlobalOptions{
		Version:       "0.3.6-test",
		ConfigPath:    badCfg,
		ControlSocket: ctrlSock,
		HCBinary:      fakeHC,
		StdoutIsTTY:   true,
	}
	rep := CollectDoctorReport(context.Background(), opts)
	if !rep.LiveTUI {
		t.Fatalf("expected LiveTUI=true against live status control server, got checks=%+v", rep.Checks)
	}
	for _, c := range rep.Checks {
		if c.Name == "control-socket" && (c.Status != "ok" || strings.Contains(c.Hint, "--takeover")) {
			t.Fatalf("unexpected control-socket check: %+v", c)
		}
		if c.Name == "herdr-core" && strings.Contains(c.Detail, "no live daemon socket found") {
			t.Fatalf("expected default.sock to be discovered when HC_SESSION is unset, got: %+v", c)
		}
	}

	// Verify local sanitizeDoctorText keeps remote addresses addressable while scrubbing HOME/tokens.
	if got := sanitizeDoctorText("client-prod/t3"); got != "client-prod/t3" {
		t.Fatalf("local sanitizeDoctorText should keep remote address addressable, got %q", got)
	}

	// Verify --report redacts fakeHome everywhere and masks remote machine names consistently.
	rep.Terminals = []DoctorTerminalRow{
		{Address: "client-prod/t3", State: "live", Status: "working", Reported: true, Turn: 4, Program: "claude", Foreground: fakeHome + "/bin/claude"},
		{Address: "staging-box/t4", State: "live", Status: "idle", Reported: false, Turn: 1, Program: "shell", Foreground: "bash"},
	}
	var md bytes.Buffer
	formatDoctorMarkdown(&md, rep)
	out := md.String()
	if strings.Contains(out, fakeHome) {
		t.Fatalf("doctor --report leaked HOME path %q:\n%s", fakeHome, out)
	}
	if strings.Contains(out, "client-prod") || !strings.Contains(out, "`remote-1/t3`") {
		t.Fatalf("doctor --report did not mask remote machine prefix:\n%s", out)
	}
	if strings.Contains(out, "staging-box") || !strings.Contains(out, "`remote-2/t4`") {
		t.Fatalf("doctor --report did not assign remote-2 for second machine:\n%s", out)
	}
}
