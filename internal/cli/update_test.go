package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmmaranan/ship-herdr/internal/update"
)

func mockUpdateServer(t *testing.T, tag string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "https://github.com/jmmaranan/ship-herdr/releases/tag/"+tag)
		w.WriteHeader(http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func testDetectEnv(home string) *update.DetectEnv {
	return &update.DetectEnv{
		GOOS:    "linux",
		GOARCH:  "amd64",
		HomeDir: home,
		Stat:    func(string) (os.FileInfo, error) { return nil, os.ErrNotExist },
		ReadFile: func(string) ([]byte, error) {
			return nil, os.ErrNotExist
		},
		EvalLinks: func(p string) (string, error) { return p, nil },
		RunCmd:    func(string, ...string) (string, error) { return "", errors.New("not owned") },
	}
}

func TestRunUpdateCheckAndDryRun(t *testing.T) {
	if !IsSubcommand("update") {
		t.Fatal("expected IsSubcommand(\"update\") == true")
	}

	srv := mockUpdateServer(t, "v0.1.12")
	cachePath := filepath.Join(t.TempDir(), "update-cache.json")
	env := testDetectEnv("/home/dev")

	// 1. --check in text mode reports update available without executing.
	ran := false
	opts := GlobalOptions{
		Version:     "0.1.11",
		StdoutIsTTY: true,
		UpdateCheckOpts: &update.CheckOptions{
			CachePath:     cachePath,
			ExecPath:      "/home/dev/.local/bin/ship",
			LatestBaseURL: srv.URL,
			APIBaseURL:    srv.URL,
			HTTPClient:    srv.Client(),
			Env:           env,
		},
		RunUpdateCmd: func(context.Context, string, io.Writer, io.Writer) error {
			ran = true
			return nil
		},
	}

	var out, errBuf bytes.Buffer
	code := Run(context.Background(), []string{"update", "--check"}, opts, &out, &errBuf)
	if code != 0 {
		t.Fatalf("update --check exit %d, stderr=%q", code, errBuf.String())
	}
	if ran {
		t.Fatal("update --check should not execute upgrade command")
	}
	got := out.String()
	for _, want := range []string{"update available: 0.1.11 -> 0.1.12", "Install script", "install.sh | sh"} {
		if !strings.Contains(got, want) {
			t.Errorf("update --check output missing %q:\n%s", want, got)
		}
	}

	// 2. --check --json outputs valid structured report.
	out.Reset()
	errBuf.Reset()
	code = Run(context.Background(), []string{"update", "--check", "--json"}, opts, &out, &errBuf)
	if code != 0 {
		t.Fatalf("update --check --json exit %d, stderr=%q", code, errBuf.String())
	}
	var rep updateReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal update JSON: %v\nraw=%s", err, out.String())
	}
	if !rep.HasUpdate || rep.CurrentVersion != "0.1.11" || rep.TargetVersion != "0.1.12" || rep.TargetTag != "v0.1.12" || !rep.CheckedOnly || rep.Executed {
		t.Fatalf("unexpected update JSON report: %+v", rep)
	}

	// 3. --dry-run with pinned --version injects SHIP_VERSION cleanly without running.
	out.Reset()
	errBuf.Reset()
	code = Run(context.Background(), []string{"update", "--dry-run", "--version", "0.1.10"}, opts, &out, &errBuf)
	if code != 0 {
		t.Fatalf("update --dry-run --version exit %d, stderr=%q", code, errBuf.String())
	}
	if ran {
		t.Fatal("update --dry-run should not execute upgrade command")
	}
	if !strings.Contains(out.String(), "SHIP_VERSION='v0.1.10' sh") || !strings.Contains(out.String(), "would run:") {
		t.Fatalf("unexpected --dry-run --version output:\n%s", out.String())
	}
}

func TestRunUpdateExecuteUpToDateForceSourceAndErrors(t *testing.T) {
	srv := mockUpdateServer(t, "v0.1.12")
	cachePath := filepath.Join(t.TempDir(), "update-cache.json")
	env := testDetectEnv("/home/dev")

	var ranCmd string
	baseOpts := GlobalOptions{
		Version:     "0.1.12",
		StdoutIsTTY: true,
		UpdateCheckOpts: &update.CheckOptions{
			CachePath:     cachePath,
			ExecPath:      "/home/dev/.local/bin/ship",
			LatestBaseURL: srv.URL,
			APIBaseURL:    srv.URL,
			HTTPClient:    srv.Client(),
			Env:           env,
		},
		RunUpdateCmd: func(_ context.Context, cmd string, _ io.Writer, _ io.Writer) error {
			ranCmd = cmd
			return nil
		},
	}

	// 1. Already up to date -> exits 0 without running command.
	var out, errBuf bytes.Buffer
	code := Run(context.Background(), []string{"update"}, baseOpts, &out, &errBuf)
	if code != 0 || ranCmd != "" || !strings.Contains(out.String(), "already up to date") {
		t.Fatalf("up-to-date update: code=%d ranCmd=%q out=%q err=%q", code, ranCmd, out.String(), errBuf.String())
	}

	// 2. --force runs even when already up to date.
	out.Reset()
	errBuf.Reset()
	code = Run(context.Background(), []string{"update", "--force"}, baseOpts, &out, &errBuf)
	if code != 0 || !strings.Contains(ranCmd, "install.sh | sh") {
		t.Fatalf("force update: code=%d ranCmd=%q out=%q err=%q", code, ranCmd, out.String(), errBuf.String())
	}

	// 3. Custom install dir + pinned --version includes both SHIP_VERSION and SHIP_INSTALL_DIR.
	ranCmd = ""
	out.Reset()
	errBuf.Reset()
	customOpts := baseOpts
	customCheck := *baseOpts.UpdateCheckOpts
	customCheck.ExecPath = "/opt/mytools/bin/ship"
	customOpts.UpdateCheckOpts = &customCheck
	code = Run(context.Background(), []string{"update", "-v", "v0.1.11"}, customOpts, &out, &errBuf)
	if code != 0 {
		t.Fatalf("pinned custom-dir update failed: code=%d err=%q", code, errBuf.String())
	}
	if !strings.Contains(ranCmd, "SHIP_VERSION='v0.1.11' SHIP_INSTALL_DIR='/opt/mytools/bin' sh") {
		t.Fatalf("unexpected custom-dir pinned command: %q", ranCmd)
	}

	// 4. Source checkout refuses to auto-run git pull and exits 1 with rebuild instructions.
	ranCmd = ""
	out.Reset()
	errBuf.Reset()
	srcEnv := testDetectEnv("/home/dev")
	srcEnv.Stat = func(p string) (os.FileInfo, error) {
		if p == "/home/dev/repo/.git" {
			return nil, nil
		}
		return nil, os.ErrNotExist
	}
	srcEnv.ReadFile = func(p string) ([]byte, error) {
		if p == "/home/dev/repo/go.mod" {
			return []byte("module github.com/jmmaranan/ship-herdr\n"), nil
		}
		return nil, os.ErrNotExist
	}
	srcOpts := baseOpts
	srcOpts.Version = "0.1.11"
	srcCheck := *baseOpts.UpdateCheckOpts
	srcCheck.ExecPath = "/home/dev/repo/ship"
	srcCheck.Env = srcEnv
	srcOpts.UpdateCheckOpts = &srcCheck
	code = Run(context.Background(), []string{"update"}, srcOpts, &out, &errBuf)
	if code != 1 || ranCmd != "" || !strings.Contains(errBuf.String(), "git pull && go build") {
		t.Fatalf("source update should refuse auto-run: code=%d ranCmd=%q err=%q", code, ranCmd, errBuf.String())
	}

	// 5. Invalid tag or unknown flags return exit code 2.
	for _, bad := range [][]string{
		{"update", "--version", "not-a-semver;rm"},
		{"update", "--version"},
		{"update", "--bogus"},
	} {
		out.Reset()
		errBuf.Reset()
		if c := Run(context.Background(), bad, baseOpts, &out, &errBuf); c != 2 {
			t.Errorf("args %v: got exit %d, want 2 (stderr=%q)", bad, c, errBuf.String())
		}
	}

	// 6. --help exits 0.
	out.Reset()
	errBuf.Reset()
	if c := Run(context.Background(), []string{"update", "--help"}, baseOpts, &out, &errBuf); c != 0 || !strings.Contains(out.String(), "usage: ship update") {
		t.Fatalf("update --help: code=%d out=%q err=%q", c, out.String(), errBuf.String())
	}
}
