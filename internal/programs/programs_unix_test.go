//go:build unix

package programs

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestWrapLocalUnixAgentArgvDistinctFallbackPIDAndExitCode(t *testing.T) {
	type shellCase struct {
		name   string
		rcPath func(home string) string
		rcBody string
	}
	cases := []shellCase{
		{
			name:   "bash",
			rcPath: func(home string) string { return filepath.Join(home, ".bashrc") },
			rcBody: "printf 'SHIP_RC_PID=%s\\n' \"$$\"\n",
		},
		{
			name:   "zsh",
			rcPath: func(home string) string { return filepath.Join(home, ".zshrc") },
			rcBody: "printf 'SHIP_RC_PID=%s\\n' \"$$\"\n",
		},
		{
			name:   "fish",
			rcPath: func(home string) string { return filepath.Join(home, ".config", "fish", "config.fish") },
			rcBody: "if status is-interactive; printf 'SHIP_RC_PID=%s\\n' $fish_pid; end\n",
		},
	}

	tested := 0
	for _, tc := range cases {
		shPath, err := exec.LookPath(tc.name)
		if err != nil {
			continue
		}
		tested++
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			rc := tc.rcPath(home)
			if err := os.MkdirAll(filepath.Dir(rc), 0o700); err != nil {
				t.Fatalf("mkdir rc dir: %v", err)
			}
			if err := os.WriteFile(rc, []byte(tc.rcBody), 0o600); err != nil {
				t.Fatalf("write rc: %v", err)
			}

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			argv := wrapLocalUnixAgentArgv(shPath, []string{"true"}, false)
			cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
			cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			cmd.Stdin = strings.NewReader("exit 7\n")
			cmd.Env = []string{
				"HOME=" + home,
				"ZDOTDIR=" + home,
				"XDG_CONFIG_HOME=" + filepath.Join(home, ".config"),
				"PATH=" + os.Getenv("PATH"),
				"TERM=dumb",
			}
			var out bytes.Buffer
			cmd.Stdout = &out
			cmd.Stderr = &out

			err := cmd.Run()
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != 7 {
				t.Fatalf("expected fallback shell exit code 7, got err=%v output=%q", err, out.String())
			}

			var pids []string
			for _, line := range strings.Split(out.String(), "\n") {
				if idx := strings.Index(line, "SHIP_RC_PID="); idx >= 0 {
					pid := strings.TrimSpace(line[idx+len("SHIP_RC_PID="):])
					if pid != "" {
						pids = append(pids, pid)
					}
				}
			}
			if len(pids) != 2 {
				t.Fatalf("expected rc to run twice (outer + fallback), got pids=%v output=%q", pids, out.String())
			}
			if pids[0] == pids[1] {
				t.Fatalf("fallback interactive shell reused outer shell PID %s (implicit tail-call exec); output=%q", pids[0], out.String())
			}
		})
	}
	if tested == 0 {
		t.Skip("no supported interactive shell found on PATH")
	}
}
