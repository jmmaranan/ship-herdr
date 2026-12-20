//go:build darwin

package app

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDarwinOpenCommandUsesOptionTerminator(t *testing.T) {
	cmd, err := buildOpenURLCommand("https://example.com")
	if err != nil {
		t.Fatalf("buildOpenURLCommand: %v", err)
	}
	if len(cmd.Args) != 3 || cmd.Args[0] != "open" || cmd.Args[1] != "--" || cmd.Args[2] != "https://example.com" {
		t.Fatalf("buildOpenURLCommand args = %v, want [open -- https://example.com]", cmd.Args)
	}

	tmpFile := filepath.Join(t.TempDir(), "probe.txt")
	if err := os.WriteFile(tmpFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	pcmd, err := buildOpenPathCommand(tmpFile)
	if err != nil {
		t.Fatalf("buildOpenPathCommand: %v", err)
	}
	if len(pcmd.Args) != 3 || pcmd.Args[0] != "open" || pcmd.Args[1] != "--" || pcmd.Args[2] != tmpFile {
		t.Fatalf("buildOpenPathCommand args = %v, want [open -- %s]", pcmd.Args, tmpFile)
	}
}

func TestDarwinOpenOptionTerminatorProbe(t *testing.T) {
	// Verify real macOS /usr/bin/open parses `--` as end-of-options without launching any GUI app
	// by probing nonexistent paths and a nonexistent file:// URL.
	cases := []struct {
		name      string
		target    string
		wantSub   string
		forbidSub []string
	}{
		{
			name:      "nonexistent_abs_path",
			target:    "/nonexistent-ship-herdr-open-probe",
			wantSub:   "nonexistent-ship-herdr-open-probe",
			forbidSub: []string{"/--", " -- ", "usage: open", "invalid option"},
		},
		{
			name:      "nonexistent_flag_like_target",
			target:    "-nonexistent-ship-herdr-flag-probe",
			wantSub:   "nonexistent-ship-herdr-flag-probe",
			forbidSub: []string{"usage: open", "invalid option", "unrecognized option"},
		},
		{
			name:      "nonexistent_file_url",
			target:    "file:///nonexistent-ship-herdr-url-probe",
			wantSub:   "nonexistent-ship-herdr-url-probe",
			forbidSub: []string{"/--", " -- ", "usage: open", "invalid option"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			// #nosec G204 -- constant /usr/bin/open test probe on nonexistent targets
			cmd := exec.CommandContext(ctx, "/usr/bin/open", "--", tc.target)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			err := cmd.Run()
			errOut := strings.TrimSpace(stderr.String())
			t.Logf("open -- %s -> err=%v stderr=%q", tc.target, err, errOut)
			if err == nil {
				t.Fatalf("expected /usr/bin/open -- %s to fail on nonexistent probe target", tc.target)
			}
			lower := strings.ToLower(errOut)
			if !strings.Contains(lower, strings.ToLower(tc.wantSub)) {
				t.Fatalf("expected stderr to reference probe target %q, got %q", tc.wantSub, errOut)
			}
			for _, bad := range tc.forbidSub {
				if strings.Contains(lower, strings.ToLower(bad)) {
					t.Fatalf("macOS open rejected or misparsed `--` (matched %q in stderr %q)", bad, errOut)
				}
			}
		})
	}
}
