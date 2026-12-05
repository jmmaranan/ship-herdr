package resume

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestFormatOSC7577MatchesHerdrCoreVectors(t *testing.T) {
	// Published test vectors from herdr-core/crates/herdr-core/src/resume/protocol.rs.
	const token = "dummy-token-replace-me"
	ts := time.Unix(1795543200, 0)

	cases := []struct {
		name string
		pid  int
		argv []string
		cwd  string
		want string
	}{
		{
			name: "nvim",
			pid:  74877,
			argv: []string{"nvim", "-S", "/home/user/.local/state/nvim/sessions/8f2c1d.vim"},
			want: "\x1b]7577;pid=74877:time=1795543200:argv=bnZpbQ==,LVM=,L2hvbWUvdXNlci8ubG9jYWwvc3RhdGUvbnZpbS9zZXNzaW9ucy84ZjJjMWQudmlt:mac=9dbb99bfb856749a87563839d7ce9062818d78cf25909db93f309e0cd3b1909b\x07",
		},
		{
			name: "lazygit with cwd",
			pid:  74877,
			argv: []string{"lazygit"},
			cwd:  "/home/user/src/project",
			want: "\x1b]7577;pid=74877:time=1795543200:argv=bGF6eWdpdA==:cwd=L2hvbWUvdXNlci9zcmMvcHJvamVjdA==:mac=35cb909805c380336efd3689a125acc774a9dec8422a1d21492ebec06ca758e1\x07",
		},
		{
			name: "resume-wrap",
			pid:  90412,
			argv: []string{"resume-wrap", "ssh", "devbox"},
			want: "\x1b]7577;pid=90412:time=1795543200:argv=cmVzdW1lLXdyYXA=,c3No,ZGV2Ym94:mac=e76149d0ba54a83570ffab0583867dacdfa23928ba9d18604f0badea88b62b65\x07",
		},
	}

	for _, tc := range cases {
		got, err := FormatSet(tc.pid, ts, tc.argv, tc.cwd, token)
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", tc.name, err)
		}
		if got != tc.want {
			t.Errorf("%s:\n got: %q\nwant: %q", tc.name, got, tc.want)
		}
	}

	gotClear, err := FormatClear(74877, ts, token)
	if err != nil {
		t.Fatalf("clear: unexpected error: %v", err)
	}
	wantClear := "\x1b]7577;pid=74877:time=1795543200:clear=1:mac=c30603369f98fef581a4098be889175b0c74f0641e49f8b25f4326cb38f97c93\x07"
	if gotClear != wantClear {
		t.Errorf("clear:\n got: %q\nwant: %q", gotClear, wantClear)
	}
}

func TestFormatOSC7577RejectsInvalidInputs(t *testing.T) {
	ts := time.Unix(1795543200, 0)
	if _, err := FormatSet(0, ts, []string{"claude"}, "", "tok"); err == nil {
		t.Error("expected error for pid=0")
	}
	if _, err := FormatSet(10, ts, nil, "", "tok"); err == nil {
		t.Error("expected error for empty argv")
	}
	if _, err := FormatSet(10, ts, []string{"-a"}, "", "tok"); err == nil {
		t.Error("expected error for leading dash command")
	}
	if _, err := FormatSet(10, ts, []string{"./a"}, "", "tok"); err == nil {
		t.Error("expected error for relative path command")
	}
	if _, err := FormatSet(10, ts, []string{"claude", "bad\narg"}, "", "tok"); err == nil {
		t.Error("expected error for control char in arg")
	}
	if _, err := FormatSet(10, ts, []string{"claude"}, "relative/dir", "tok"); err == nil {
		t.Error("expected error for relative cwd")
	}
	if _, err := FormatSet(10, ts, []string{"claude"}, "", ""); err == nil {
		t.Error("expected error for empty token")
	}
	tooMany := make([]string, 65)
	for i := range tooMany {
		tooMany[i] = "a"
	}
	if _, err := FormatSet(10, ts, tooMany, "", "tok"); err == nil {
		t.Error("expected error for >64 args")
	}
	if _, err := FormatSet(10, ts, []string{"claude", strings.Repeat("x", 7000)}, "", "tok"); err == nil {
		t.Error("expected error for >8192-byte frame")
	}
}

func TestExtractSessionIDAndBuildResumeArgv(t *testing.T) {
	cases := []struct {
		name         string
		runCmd       []string
		resumeArgs   []string
		continueArgs []string
		argv         []string
		wantID       string
		wantExact    []string
		wantContinue []string
	}{
		{
			name:         "antigravity flag",
			runCmd:       []string{"agy"},
			resumeArgs:   []string{"--conversation", "{id}"},
			continueArgs: []string{"--continue"},
			argv:         []string{"/usr/bin/agy", "--conversation", "4ebb373a-53d7-48c9-8e4c-aa9946b7ee66"},
			wantID:       "4ebb373a-53d7-48c9-8e4c-aa9946b7ee66",
			wantExact:    []string{"agy", "--conversation", "4ebb373a-53d7-48c9-8e4c-aa9946b7ee66"},
			wantContinue: []string{"agy", "--continue"},
		},
		{
			name:         "claude equals form",
			runCmd:       []string{"claude"},
			resumeArgs:   []string{"--resume", "{id}"},
			continueArgs: []string{"--continue"},
			argv:         []string{"claude", "--model", "opus", "--resume=sess-123"},
			wantID:       "sess-123",
			wantExact:    []string{"claude", "--resume", "sess-123"},
			wantContinue: []string{"claude", "--continue"},
		},
		{
			name:         "codex subcommand",
			runCmd:       []string{"codex", "--no-daemon"},
			resumeArgs:   []string{"resume", "{id}"},
			continueArgs: []string{"resume", "--last"},
			argv:         []string{"codex", "resume", "abc-999"},
			wantID:       "abc-999",
			wantExact:    []string{"codex", "resume", "abc-999"},
			wantContinue: []string{"codex", "resume", "--last"},
		},
		{
			name:         "codex --last ignored as ID",
			runCmd:       []string{"codex"},
			resumeArgs:   []string{"resume", "{id}"},
			continueArgs: []string{"resume", "--last"},
			argv:         []string{"codex", "resume", "--last"},
			wantID:       "",
			wantExact:    nil,
			wantContinue: []string{"codex", "resume", "--last"},
		},
		{
			name:         "inline template --resume={id}",
			runCmd:       []string{"copilot"},
			resumeArgs:   []string{"--resume={id}"},
			continueArgs: nil,
			argv:         []string{"copilot", "--resume=cp-42"},
			wantID:       "cp-42",
			wantExact:    []string{"copilot", "--resume=cp-42"},
			wantContinue: nil,
		},
	}

	for _, tc := range cases {
		gotID := ExtractSessionIDFromArgv(tc.resumeArgs, tc.argv)
		if gotID != tc.wantID {
			t.Errorf("%s: ExtractSessionIDFromArgv=%q, want %q", tc.name, gotID, tc.wantID)
		}
		gotExact := BuildResumeArgv(tc.runCmd, tc.resumeArgs, tc.continueArgs, gotID, false)
		if !slices.Equal(gotExact, tc.wantExact) {
			t.Errorf("%s: exact argv=%v, want %v", tc.name, gotExact, tc.wantExact)
		}
		gotCont := BuildResumeArgv(tc.runCmd, tc.resumeArgs, tc.continueArgs, "", true)
		if !slices.Equal(gotCont, tc.wantContinue) {
			t.Errorf("%s: continue argv=%v, want %v", tc.name, gotCont, tc.wantContinue)
		}
	}
}

func TestShellCommandFromArgv(t *testing.T) {
	cmd, err := ShellCommandFromArgv([]string{"claude", "--resume", "abc-123"})
	if err != nil || cmd != "claude --resume abc-123" {
		t.Fatalf("got (%q, %v), want (%q, nil)", cmd, err, "claude --resume abc-123")
	}
	cmd, err = ShellCommandFromArgv([]string{"pi", "--session", "/tmp/my session/a'b.json"})
	if err != nil || cmd != `pi --session '/tmp/my session/a'\''b.json'` {
		t.Fatalf("quoted got (%q, %v)", cmd, err)
	}
	if _, err := ShellCommandFromArgv([]string{"claude", "bad\x1bseq"}); err == nil {
		t.Error("expected error for escape sequence in arg")
	}
}
