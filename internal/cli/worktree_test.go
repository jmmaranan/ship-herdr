package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jmmaranan/ship-herdr/internal/control"
)

func runGitCLIWTTest(t *testing.T, dir string, args ...string) {
	t.Helper()
	full := append([]string{"-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)
	cmd := exec.Command("git", full...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=Ship Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Ship Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestCLIWorktreeHeadlessLifecycleAndProjectConfinement(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	tmp := t.TempDir()
	if real, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = real
	}
	xdgData := filepath.Join(tmp, "xdg-data")
	t.Setenv("XDG_DATA_HOME", xdgData)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "xdg-config"))

	repoDir := filepath.Join(tmp, "myrepo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitCLIWTTest(t, repoDir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// .ship.toml tries an out-of-repo base_dir AND defines an untrusted setup_cmd.
	shipToml := "[worktree]\nbase_dir = \"../escape\"\nsetup_cmd = \"echo ran > .hook\"\n"
	if err := os.WriteFile(filepath.Join(repoDir, ".ship.toml"), []byte(shipToml), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, ".gitignore"), []byte(".hook\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCLIWTTest(t, repoDir, "add", "README.md", ".ship.toml", ".gitignore")
	runGitCLIWTTest(t, repoDir, "commit", "-m", "init")

	if !IsSubcommand("wt") || !IsSubcommand("worktree") {
		t.Fatalf("expected wt and worktree to be recognized by IsSubcommand")
	}
	opts := GlobalOptions{
		ControlSocket: filepath.Join(tmp, "nonexistent.sock"),
		JSON:          true,
	}
	ctx := context.Background()

	// 1. ship wt new without --trust-hooks refuses ../escape (falls back to XDG dedicated) and skips setup_cmd.
	var out, errBuf bytes.Buffer
	code := Run(ctx, []string{"wt", "new", "feat/safe", "--dir", repoDir}, opts, &out, &errBuf)
	if code != 0 {
		t.Fatalf("ship wt new failed (code %d): %s", code, errBuf.String())
	}
	var newRes struct {
		Path                  string   `json:"path"`
		Branch                string   `json:"branch"`
		Layout                string   `json:"layout"`
		SetupRan              bool     `json:"setup_ran"`
		SetupSkippedUntrusted bool     `json:"setup_skipped_untrusted"`
		Warnings              []string `json:"warnings"`
	}
	if err := json.Unmarshal(out.Bytes(), &newRes); err != nil {
		t.Fatalf("decode wt new json: %v\n%s", err, out.String())
	}
	wantDedicated := filepath.Join(xdgData, "ship-herdr", "worktrees", "myrepo", "feat-safe")
	if newRes.Path != wantDedicated || newRes.Layout != "dedicated" {
		t.Errorf("expected fallback to XDG dedicated %q, got path=%q layout=%q", wantDedicated, newRes.Path, newRes.Layout)
	}
	if newRes.SetupRan || !newRes.SetupSkippedUntrusted {
		t.Errorf("expected untrusted setup_cmd to be skipped, got ran=%v skipped=%v", newRes.SetupRan, newRes.SetupSkippedUntrusted)
	}
	if _, err := os.Stat(filepath.Join(newRes.Path, ".hook")); err == nil {
		t.Errorf("expected .hook NOT to exist when setup_cmd untrusted")
	}

	// 2. ship wt ls lists both worktrees.
	out.Reset()
	errBuf.Reset()
	code = Run(ctx, []string{"wt", "ls", "--dir", repoDir}, opts, &out, &errBuf)
	if code != 0 {
		t.Fatalf("ship wt ls failed (code %d): %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "feat/safe") {
		t.Errorf("expected feat/safe in wt ls output:\n%s", out.String())
	}

	// 3. ship wt new with --trust-hooks executes setup_cmd and respects explicit --layout sibling.
	out.Reset()
	errBuf.Reset()
	code = Run(ctx, []string{"wt", "new", "feat/trusted", "--layout", "sibling", "--trust-hooks", "--dir", repoDir}, opts, &out, &errBuf)
	if code != 0 {
		t.Fatalf("ship wt new --trust-hooks failed (code %d): %s", code, errBuf.String())
	}
	var trustedRes struct {
		Path     string `json:"path"`
		Layout   string `json:"layout"`
		SetupRan bool   `json:"setup_ran"`
	}
	if err := json.Unmarshal(out.Bytes(), &trustedRes); err != nil {
		t.Fatalf("decode trusted wt json: %v", err)
	}
	wantSibling := filepath.Join(tmp, ".worktrees", "myrepo-feat-trusted")
	if trustedRes.Path != wantSibling || trustedRes.Layout != "sibling" || !trustedRes.SetupRan {
		t.Errorf("trusted wt = %+v, want path=%q sibling SetupRan=true", trustedRes, wantSibling)
	}
	if _, err := os.Stat(filepath.Join(trustedRes.Path, ".hook")); err != nil {
		t.Errorf("expected .hook created by trusted setup_cmd: %v", err)
	}

	// 4. ship wt rm removes worktree and deletes local branch.
	out.Reset()
	errBuf.Reset()
	code = Run(ctx, []string{"wt", "rm", "feat/safe", "--delete-branch", "--dir", repoDir}, opts, &out, &errBuf)
	if code != 0 {
		t.Fatalf("ship wt rm failed (code %d): %s", code, errBuf.String())
	}
	if _, err := os.Stat(wantDedicated); !os.IsNotExist(err) {
		t.Errorf("expected removed worktree dir %q to be deleted", wantDedicated)
	}
}

func TestCLIWorktreeControlSocketForwarding(t *testing.T) {
	// Keep Unix socket path short for macOS sockaddr_un.sun_path (104-byte limit).
	sockDir, err := os.MkdirTemp("/tmp", "sh-wt-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sock := filepath.Join(sockDir, "ship.sock")
	var gotReq control.Request
	srv, err := control.Listen(sock, func(ctx context.Context, req control.Request) control.Response {
		gotReq = req
		return control.Response{OK: true, Data: map[string]any{
			"path":      "/tmp/.worktrees/app-feat-ai",
			"branch":    "feat/ai",
			"layout":    "dedicated",
			"workspace": "ws-2",
			"name":      "app · feat/ai",
			"terminal":  "t9",
		}}
	})
	if err != nil {
		t.Fatalf("control.Listen: %v", err)
	}
	defer srv.Close()

	var out, errBuf bytes.Buffer
	opts := GlobalOptions{ControlSocket: sock, ForceText: true}
	code := Run(context.Background(), []string{
		"wt", "new", "feat/ai", "--layout", "dedicated", "--no-focus", "claude", "Audit auth",
	}, opts, &out, &errBuf)
	if code != 0 {
		t.Fatalf("ship wt new via control socket failed (%d): %s", code, errBuf.String())
	}
	if gotReq.Command != "worktree.new" {
		t.Fatalf("got command %q, want worktree.new", gotReq.Command)
	}
	if gotReq.Args["branch"] != "feat/ai" || gotReq.Args["layout"] != "dedicated" || gotReq.Args["focus"] != false {
		t.Errorf("unexpected control args: %+v", gotReq.Args)
	}
	if gotReq.Args["task"] != "Audit auth" || gotReq.Args["wrap_agent"] != true {
		t.Errorf("expected agent wrapping + task prompt, got %+v", gotReq.Args)
	}
	if !strings.Contains(out.String(), "created worktree feat/ai (dedicated)") {
		t.Errorf("unexpected text output:\n%s", out.String())
	}
}

func TestCLIWorktreeDoesNotFallbackHeadlessOnPostDialTimeout(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	tmp := t.TempDir()
	if real, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = real
	}
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitCLIWTTest(t, repoDir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "a.txt"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCLIWTTest(t, repoDir, "add", "a.txt")
	runGitCLIWTTest(t, repoDir, "commit", "-m", "init")

	// Keep Unix socket path short for macOS sockaddr_un.sun_path (104-byte limit).
	sockDir, err := os.MkdirTemp("/tmp", "sh-wt-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sock := filepath.Join(sockDir, "slow.sock")
	srv, err := control.Listen(sock, func(ctx context.Context, req control.Request) control.Response {
		// Stall until caller cancels ctx (simulates slow setup_cmd exceeding client deadline).
		<-ctx.Done()
		return control.Response{OK: false, Error: "cancelled"}
	})
	if err != nil {
		t.Fatalf("control.Listen: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	var out, errBuf bytes.Buffer
	opts := GlobalOptions{ControlSocket: sock}
	code := Run(ctx, []string{"wt", "new", "feat/no-race", "--dir", repoDir}, opts, &out, &errBuf)
	if code == 0 {
		t.Fatalf("expected non-zero exit on post-dial timeout, got 0 (out=%q)", out.String())
	}
	// Crucially, headless CreateWorktree must NOT have raced and created the worktree.
	wantSibling := filepath.Join(tmp, ".worktrees", "repo-feat-no-race")
	if _, err := os.Stat(wantSibling); err == nil {
		t.Fatalf("expected NO headless fallback worktree creation after post-dial timeout, but %q exists", wantSibling)
	}
}
