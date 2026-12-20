package diag

import (
	"context"
	"errors"
	"net/url"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestBuildReportBundleScrubsAndFormatsSections(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = "/home/tester"
	}
	t.Setenv("HOME", home)
	t.Setenv("USER", "alice_dev")

	crashTime := time.Date(2026, 12, 19, 15, 4, 5, 0, time.UTC)
	bundle := BuildReportBundle(ReportInput{
		ShipVersion: "0.3.15",
		Commit:      "abcdef1",
		OS:          "linux",
		Arch:        "amd64",
		HCVersion:   "0.1.23",
		HCLive:      true,
		Term:        "xterm-ghostty",
		ColorTerm:   "truecolor",
		TermProgram: "ghostty",
		TrueColor:   true,
		ConfigPath:  home + "/.config/ship-herdr/config.toml",
		ConfigDiags: []string{"unknown key @alice in " + home + "/.config/ship-herdr/config.toml"},
		KeyConflicts: []string{
			"ctrl+b: prefix conflicts with other",
		},
		Checks: []ReportCheck{
			{Name: "remote", Status: "ok", Detail: "prod-box.internal/t12 at 10.20.30.40 token=ghp_1234567890abcdef1234567890abcdef1234"},
		},
		RecentErrors: []ErrorEntry{
			{
				Timestamp: "2026-12-19T15:00:00Z",
				Component: "hc",
				Message:   "stream closed on prod-box.internal/t99",
				Error:     "\x1b[31mAuthorization: Bearer supersecret999\x1b[0m <!-- hidden -->",
			},
		},
		Crash: &CrashRecord{
			Timestamp: crashTime,
			Body: "# ship-herdr crash report\n\n" +
				"- **Panic:** `nil deref at " + home + "/work/file.go on prod-box.internal/t12`\n\n" +
				"```text\ngoroutine 1 [running]:\nmain.go:42 sk-ant-api03-secretvalue1234567890\n```injected\n```",
		},
	})

	if !bundle.HasCrash {
		t.Fatalf("expected HasCrash=true")
	}
	if bundle.CrashTime != "2026-12-19T15:04:05Z" {
		t.Fatalf("CrashTime = %q, want 2026-12-19T15:04:05Z", bundle.CrashTime)
	}
	if bundle.ErrorCount != 1 {
		t.Fatalf("ErrorCount = %d, want 1", bundle.ErrorCount)
	}
	if !strings.HasPrefix(bundle.Title, "bug: crash — ") {
		t.Fatalf("expected auto-derived crash title, got %q", bundle.Title)
	}
	if strings.Contains(bundle.Title, home) || strings.Contains(bundle.Title, "prod-box.internal") {
		t.Fatalf("title leaked raw home/remote host: %q", bundle.Title)
	}
	if bundle.Versions != "ship-herdr 0.3.15 (abcdef1) / hc 0.1.23" {
		t.Fatalf("Versions = %q", bundle.Versions)
	}
	if !strings.Contains(bundle.Env, "linux/amd64") || !strings.Contains(bundle.Env, "ghostty") || !strings.Contains(bundle.Env, "truecolor") {
		t.Fatalf("unexpected Env = %q", bundle.Env)
	}

	md := bundle.Markdown
	for _, secret := range []string{
		home,
		"prod-box.internal",
		"10.20.30.40",
		"ghp_1234567890abcdef1234567890abcdef1234",
		"supersecret999",
		"sk-ant-api03-secretvalue1234567890",
		"<!-- hidden -->",
		"\x1b[31m",
	} {
		if strings.Contains(md, secret) {
			t.Errorf("bundle markdown leaked %q:\n%s", secret, md)
		}
	}
	for _, want := range []string{
		"### Versions",
		"### OS & Terminal",
		"### Diagnostics",
		"**Config / Keybind warnings:**\n\n```text\n",
		"### Recent Errors (1)",
		"### Crash Trace",
		"#### ship-herdr crash report",
		"remote-1/t12",
		"remote-1/t99",
		"~/.config/ship-herdr/config.toml",
		"```text\ngoroutine 1 [running]:",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("bundle markdown missing %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, "\n# ship-herdr crash report") {
		t.Errorf("embedded H1 heading was not demoted:\n%s", md)
	}
	if hasOpenCodeFence(md) {
		t.Errorf("bundle markdown left an unclosed code fence:\n%s", md)
	}
}

func TestBuildReportBundleTruncationClosesCodeFence(t *testing.T) {
	hugeStack := strings.Repeat("frame.go:123 panic line with context\n", 200)
	bundle := BuildReportBundle(ReportInput{
		ShipVersion: "0.3.15",
		MaxBytes:    1024,
		Crash: &CrashRecord{
			Body: "# crash\n\n```text\n" + hugeStack + "\n```",
		},
	})
	if !bundle.Truncated {
		t.Fatalf("expected Truncated=true")
	}
	if len(bundle.Markdown) > 1024 {
		t.Fatalf("len(Markdown) = %d, want <= 1024", len(bundle.Markdown))
	}
	if !strings.HasSuffix(bundle.Markdown, "...[truncated]\n") {
		t.Fatalf("expected truncation suffix, got tail %q", bundle.Markdown[max(0, len(bundle.Markdown)-40):])
	}
	if hasOpenCodeFence(bundle.Markdown) {
		t.Fatalf("truncated bundle left an open code fence:\n%s", bundle.Markdown)
	}
}

func TestBuildGitHubIssueURLUnderAndOverCap(t *testing.T) {
	small := ReportBundle{
		Title:    "bug: sidebar glitch",
		Versions: "ship-herdr 0.3.15 / hc 0.1.23",
		Env:      "linux/amd64 / ghostty",
		Markdown: "### Diagnostics\n\nAll good.",
	}
	rawURL, fallback := BuildGitHubIssueURL(small)
	if fallback {
		t.Fatalf("expected no clipboard fallback for small bundle (len=%d)", len(rawURL))
	}
	if len(rawURL) > MaxBrowserURLLen {
		t.Fatalf("small URL exceeded cap: %d", len(rawURL))
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse: %v", err)
	}
	if u.Scheme != "https" || u.Host != "github.com" || u.Path != "/"+GitHubRepoSlug+"/issues/new" {
		t.Fatalf("unexpected URL base: %s", rawURL)
	}
	q := u.Query()
	if q.Get("template") != BugReportTemplate {
		t.Fatalf("template = %q, want %q", q.Get("template"), BugReportTemplate)
	}
	if q.Get("title") != small.Title || q.Get("versions") != small.Versions || q.Get("env") != small.Env || q.Get("extra") != small.Markdown {
		t.Fatalf("unexpected query params: %v", q)
	}

	large := small
	large.Markdown = strings.Repeat("diagnostic line with stack trace details 0123456789\n", 150)
	largeURL, fallback := BuildGitHubIssueURL(large)
	if !fallback {
		t.Fatalf("expected clipboard fallback for large bundle")
	}
	if len(largeURL) > MaxBrowserURLLen {
		t.Fatalf("fallback URL exceeded cap: %d > %d", len(largeURL), MaxBrowserURLLen)
	}
	lu, err := url.Parse(largeURL)
	if err != nil {
		t.Fatalf("url.Parse(largeURL): %v", err)
	}
	if lu.Query().Get("extra") != clipboardFallbackNotice {
		t.Fatalf("fallback extra = %q, want %q", lu.Query().Get("extra"), clipboardFallbackNotice)
	}
}

func TestValidateGitHubIssueURL(t *testing.T) {
	valid := "https://github.com/" + GitHubRepoSlug + "/issues/58"
	got, err := ValidateGitHubIssueURL("  " + valid + "\n")
	if err != nil || got != valid {
		t.Fatalf("ValidateGitHubIssueURL(%q) = (%q, %v), want (%q, nil)", valid, got, err, valid)
	}

	bad := []string{
		"",
		"javascript:alert(1)",
		"file:///etc/passwd",
		"http://github.com/" + GitHubRepoSlug + "/issues/58",
		"https://evil.example/" + GitHubRepoSlug + "/issues/58",
		"https://github.com/other/repo/issues/58",
		"https://github.com/" + GitHubRepoSlug + "/issues/new",
		"https://github.com/" + GitHubRepoSlug + "/issues/",
		"https://github.com/" + GitHubRepoSlug + "/issues/58/comments",
		"https://github.com/" + GitHubRepoSlug + "/issues/58?foo=bar",
		"https://github.com/" + GitHubRepoSlug + "/issues/58#frag",
		"https://user@github.com/" + GitHubRepoSlug + "/issues/58",
	}
	for _, tc := range bad {
		if got, err := ValidateGitHubIssueURL(tc); err == nil {
			t.Errorf("ValidateGitHubIssueURL(%q) unexpectedly succeeded with %q", tc, got)
		}
	}
}

func TestCheckGHAuth(t *testing.T) {
	ok, detail := CheckGHAuth(context.Background(), GHSubmitOptions{
		LookPath: func(string) (string, error) { return "", errors.New("not found") },
	})
	if ok || !strings.Contains(detail, "not found") {
		t.Fatalf("missing gh = (%v, %q)", ok, detail)
	}

	var gotArgv []string
	ok, detail = CheckGHAuth(context.Background(), GHSubmitOptions{
		LookPath: func(string) (string, error) { return "/usr/bin/gh", nil },
		RunCommand: func(_ context.Context, _ string, argv []string) (string, string, error) {
			gotArgv = append([]string(nil), argv...)
			return "", "not logged in token=ghp_1234567890abcdef1234567890abcdef1234\nsecond line", errors.New("exit 1")
		},
	})
	if ok {
		t.Fatalf("expected unauthenticated")
	}
	if strings.Join(gotArgv, " ") != "auth status" {
		t.Fatalf("argv = %v, want [auth status]", gotArgv)
	}
	if strings.Contains(detail, "ghp_") || strings.Contains(detail, "\n") {
		t.Fatalf("stderr detail not scrubbed/single-line: %q", detail)
	}

	ok, detail = CheckGHAuth(context.Background(), GHSubmitOptions{
		LookPath: func(string) (string, error) { return "/usr/bin/gh", nil },
		RunCommand: func(_ context.Context, _ string, argv []string) (string, string, error) {
			return "Logged in to github.com", "", nil
		},
	})
	if !ok || detail != "gh authenticated" {
		t.Fatalf("authenticated = (%v, %q)", ok, detail)
	}
}

func TestSubmitViaGHArgvPermissionsCleanupAndValidation(t *testing.T) {
	var capturedBin string
	var capturedArgv []string
	var capturedBodyPath string
	var capturedBody string
	var capturedPerm os.FileMode

	issueURL, err := SubmitViaGH(context.Background(), "bug:", "### Versions\n\nship-herdr 0.3.15", GHSubmitOptions{
		LookPath: func(string) (string, error) { return "/usr/bin/gh", nil },
		RunCommand: func(_ context.Context, bin string, argv []string) (string, string, error) {
			capturedBin = bin
			capturedArgv = append([]string(nil), argv...)
			for i := 0; i < len(argv)-1; i++ {
				if argv[i] == "--body-file" {
					capturedBodyPath = argv[i+1]
				}
			}
			fi, sErr := os.Stat(capturedBodyPath)
			if sErr != nil {
				t.Errorf("stat body-file: %v", sErr)
			} else {
				capturedPerm = fi.Mode().Perm()
			}
			data, rErr := os.ReadFile(capturedBodyPath)
			if rErr != nil {
				t.Errorf("read body-file: %v", rErr)
			}
			capturedBody = string(data)
			return "Creating issue...\nhttps://github.com/" + GitHubRepoSlug + "/issues/123\n", "", nil
		},
	})
	if err != nil {
		t.Fatalf("SubmitViaGH failed: %v", err)
	}
	if issueURL != "https://github.com/"+GitHubRepoSlug+"/issues/123" {
		t.Fatalf("issueURL = %q", issueURL)
	}
	if capturedBin != "/usr/bin/gh" {
		t.Fatalf("bin = %q", capturedBin)
	}
	wantPrefix := []string{
		"issue", "create",
		"--repo", GitHubRepoSlug,
		"--title", "bug: diagnostic report",
		"--label", "bug",
		"--label", "triage",
		"--body-file",
	}
	if len(capturedArgv) != len(wantPrefix)+1 {
		t.Fatalf("argv = %v, want %d elements", capturedArgv, len(wantPrefix)+1)
	}
	for i, w := range wantPrefix {
		if capturedArgv[i] != w {
			t.Fatalf("argv[%d] = %q, want %q (full=%v)", i, capturedArgv[i], w, capturedArgv)
		}
	}
	if runtime.GOOS != "windows" && capturedPerm != 0o600 {
		t.Fatalf("temp body-file perm = %04o, want 0600", capturedPerm)
	}
	if capturedBody != "### Versions\n\nship-herdr 0.3.15" {
		t.Fatalf("body-file contents = %q", capturedBody)
	}
	if _, statErr := os.Stat(capturedBodyPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected temp body-file %q to be removed after SubmitViaGH, statErr=%v", capturedBodyPath, statErr)
	}

	// Reject unexpected URL returned by gh.
	_, err = SubmitViaGH(context.Background(), "bug: test", "body", GHSubmitOptions{
		LookPath: func(string) (string, error) { return "/usr/bin/gh", nil },
		RunCommand: func(_ context.Context, _ string, _ []string) (string, string, error) {
			return "https://evil.example/phish", "", nil
		},
	})
	if err == nil || !strings.Contains(err.Error(), "unexpected output") {
		t.Fatalf("expected invalid URL error, got %v", err)
	}

	// Retry without --label when GitHub rejects labels for non-collaborators.
	var calls [][]string
	retryURL, err := SubmitViaGH(context.Background(), "bug: external user", "### Versions\n\nship-herdr 0.3.15", GHSubmitOptions{
		LookPath: func(string) (string, error) { return "/usr/bin/gh", nil },
		RunCommand: func(_ context.Context, _ string, argv []string) (string, string, error) {
			calls = append(calls, append([]string(nil), argv...))
			if len(calls) == 1 {
				return "", "HTTP 403: Resource not accessible by integration (could not add label)", errors.New("exit 1")
			}
			return "https://github.com/" + GitHubRepoSlug + "/issues/124\n", "", nil
		},
	})
	if err != nil || retryURL != "https://github.com/"+GitHubRepoSlug+"/issues/124" {
		t.Fatalf("expected label-permission retry to succeed, got url=%q err=%v", retryURL, err)
	}
	if len(calls) != 2 {
		t.Fatalf("expected 2 gh invocations on label permission fallback, got %d", len(calls))
	}
	for _, a := range calls[1] {
		if a == "--label" {
			t.Fatalf("retry argv should omit --label, got %v", calls[1])
		}
	}

	// Do NOT retry on unrelated errors (e.g. network failure).
	unrelatedCalls := 0
	_, err = SubmitViaGH(context.Background(), "bug: network fail", "body", GHSubmitOptions{
		LookPath: func(string) (string, error) { return "/usr/bin/gh", nil },
		RunCommand: func(_ context.Context, _ string, _ []string) (string, string, error) {
			unrelatedCalls++
			return "", "dial tcp: i/o timeout", errors.New("exit 1")
		},
	})
	if err == nil || unrelatedCalls != 1 {
		t.Fatalf("expected 1 call without retry on network error, got calls=%d err=%v", unrelatedCalls, err)
	}

	// Reject empty body before invoking gh.
	_, err = SubmitViaGH(context.Background(), "bug: test", "   ", GHSubmitOptions{
		LookPath: func(string) (string, error) { return "/usr/bin/gh", nil },
		RunCommand: func(_ context.Context, _ string, _ []string) (string, string, error) {
			t.Fatalf("gh must not be called for empty body")
			return "", "", nil
		},
	})
	if err == nil {
		t.Fatalf("expected error for empty body")
	}
}
