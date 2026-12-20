package diag

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

const (
	GitHubRepoOwner     = "jmmaranan"
	GitHubRepoName      = "ship-herdr"
	GitHubRepoSlug      = GitHubRepoOwner + "/" + GitHubRepoName
	GitHubNewIssueURL   = "https://github.com/" + GitHubRepoSlug + "/issues/new"
	BugReportTemplate   = "bug_report.yml"
	DefaultMaxBundleLen = 24 * 1024
	MaxBrowserURLLen    = 4096
	MaxRecentErrors     = 10

	clipboardFallbackNotice = "Full diagnostic bundle copied to clipboard — paste here."
	ghAuthTimeout           = 5 * time.Second
	ghSubmitTimeout         = 30 * time.Second
	maxGHOutputBytes        = 4 * 1024
)

// ReportCheck is a single sanitized diagnostic check row included in a report bundle.
type ReportCheck struct {
	Name   string
	Status string
	Detail string
}

// ReportInput carries structured diagnostics, optional pending crash data, and
// recent error ring entries used to assemble a shareable sanitized ReportBundle.
type ReportInput struct {
	Title         string
	ShipVersion   string
	Commit        string
	OS            string
	Arch          string
	HCVersion     string
	HCLive        bool
	Term          string
	ColorTerm     string
	TermProgram   string
	TrueColor     bool
	ConfigPath    string
	ConfigDiags   []string
	KeyConflicts  []string
	Checks        []ReportCheck
	DoctorSection string // optional pre-formatted doctor Markdown section
	Crash         *CrashRecord
	RecentErrors  []ErrorEntry
	MaxBytes      int // defaults to DefaultMaxBundleLen (24 KiB)
}

// ReportBundle holds the sanitized, bounded Markdown diagnostic bundle and
// structured metadata matching .github/ISSUE_TEMPLATE/bug_report.yml.
type ReportBundle struct {
	Title      string `json:"title"`
	Versions   string `json:"versions"`
	Env        string `json:"env"`
	Markdown   string `json:"markdown"`
	HasCrash   bool   `json:"has_crash"`
	CrashTime  string `json:"crash_time,omitempty"`
	ErrorCount int    `json:"error_count"`
	Truncated  bool   `json:"truncated,omitempty"`
}

// BuildReportBundle formats and scrubs a shareable diagnostic bundle matching
// .github/ISSUE_TEMPLATE/bug_report.yml sections, capped at MaxBytes (default 24 KiB).
func BuildReportBundle(in ReportInput) ReportBundle {
	aliases := make(map[string]string)
	scrub := func(s string) string {
		return ScrubForMarkdownWithAliases(s, aliases)
	}

	shipVer := strings.TrimSpace(scrub(in.ShipVersion))
	if shipVer == "" {
		shipVer = "dev"
	}
	versions := "ship-herdr " + shipVer
	if c := strings.TrimSpace(scrub(in.Commit)); c != "" && c != "dev" {
		versions += " (" + c + ")"
	}
	if hcVer := strings.TrimSpace(scrub(in.HCVersion)); hcVer != "" {
		versions += " / hc " + hcVer
	} else if !in.HCLive {
		versions += " / hc (offline)"
	}

	osName := strings.TrimSpace(scrub(in.OS))
	if osName == "" {
		osName = runtime.GOOS
	}
	archName := strings.TrimSpace(scrub(in.Arch))
	if archName == "" {
		archName = runtime.GOARCH
	}
	termEnv := strings.TrimSpace(scrub(in.Term))
	colorTerm := strings.TrimSpace(scrub(in.ColorTerm))
	termProg := strings.TrimSpace(scrub(in.TermProgram))
	envParts := []string{osName + "/" + archName}
	if termProg != "" {
		envParts = append(envParts, termProg)
	}
	if termEnv != "" {
		envParts = append(envParts, "TERM="+termEnv)
	}
	if colorTerm != "" {
		envParts = append(envParts, "COLORTERM="+colorTerm)
	}
	if in.TrueColor {
		envParts = append(envParts, "truecolor")
	}
	envLine := strings.Join(envParts, " / ")

	title := strings.TrimSpace(scrub(in.Title))
	if title == "" {
		if in.Crash != nil {
			title = deriveCrashTitle(in.Crash.Body, aliases)
		} else {
			title = "bug: "
		}
	}

	var b strings.Builder
	b.WriteString("### Versions\n\n")
	b.WriteString(versions)
	b.WriteString("\n\n### OS & Terminal\n\n")
	b.WriteString(envLine)
	b.WriteString("\n")

	if ds := strings.TrimSpace(in.DoctorSection); ds != "" {
		b.WriteString("\n")
		b.WriteString(scrub(ds))
		b.WriteString("\n")
	} else {
		b.WriteString("\n### Diagnostics\n\n")
		if cfg := strings.TrimSpace(scrub(in.ConfigPath)); cfg != "" {
			fmt.Fprintf(&b, "- **Config:** `%s`\n", cfg)
		}
		if len(in.Checks) > 0 {
			b.WriteString("\n| Check | Status | Detail |\n")
			b.WriteString("| --- | --- | --- |\n")
			for _, c := range in.Checks {
				detail := strings.ReplaceAll(scrub(c.Detail), "|", "\\|")
				fmt.Fprintf(&b, "| %s | %s | %s |\n", scrub(c.Name), scrub(c.Status), detail)
			}
		}
		if len(in.ConfigDiags) > 0 || len(in.KeyConflicts) > 0 {
			b.WriteString("\n**Config / Keybind warnings:**\n\n```text\n")
			for _, d := range in.ConfigDiags {
				b.WriteString(strings.ReplaceAll(scrub(d), "\n", " "))
				b.WriteByte('\n')
			}
			for _, k := range in.KeyConflicts {
				b.WriteString(strings.ReplaceAll(scrub(k), "\n", " "))
				b.WriteByte('\n')
			}
			b.WriteString("```\n")
		}
	}

	errs := in.RecentErrors
	if len(errs) > MaxRecentErrors {
		errs = errs[len(errs)-MaxRecentErrors:]
	}
	if len(errs) > 0 {
		fmt.Fprintf(&b, "\n### Recent Errors (%d)\n\n```text\n", len(errs))
		for _, e := range errs {
			line := fmt.Sprintf("%s [%s] %s", scrub(e.Timestamp), scrub(e.Component), scrub(e.Message))
			if e.Error != "" && !strings.Contains(e.Message, e.Error) {
				line += ": " + scrub(e.Error)
			}
			b.WriteString(strings.ReplaceAll(line, "\n", " "))
			b.WriteByte('\n')
		}
		b.WriteString("```\n")
	}

	hasCrash := false
	crashTime := ""
	if in.Crash != nil && strings.TrimSpace(in.Crash.Body) != "" {
		hasCrash = true
		if !in.Crash.Timestamp.IsZero() {
			crashTime = in.Crash.Timestamp.UTC().Format(time.RFC3339)
		}
		b.WriteString("\n### Crash Trace\n\n")
		b.WriteString(scrubCrashBodyForBundle(in.Crash.Body, aliases))
		b.WriteString("\n")
	}

	maxBytes := in.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBundleLen
	}
	md := b.String()
	truncated := false
	if len(md) > maxBytes {
		const suffix = "\n...[truncated]\n"
		const closeFenceSuffix = "\n```\n...[truncated]\n"
		avail := maxBytes - len(closeFenceSuffix)
		if avail < 0 {
			avail = max(0, maxBytes-len(suffix))
		}
		cut := truncateUTF8(md, avail)
		if hasOpenCodeFence(cut) && len(cut)+len(closeFenceSuffix) <= maxBytes {
			md = cut + closeFenceSuffix
		} else {
			avail = max(0, maxBytes-len(suffix))
			md = truncateUTF8(md, avail) + suffix
		}
		truncated = true
	}

	return ReportBundle{
		Title:      title,
		Versions:   versions,
		Env:        envLine,
		Markdown:   md,
		HasCrash:   hasCrash,
		CrashTime:  crashTime,
		ErrorCount: len(errs),
		Truncated:  truncated,
	}
}

// hasOpenCodeFence reports whether md ends inside an unclosed ``` code fence.
func hasOpenCodeFence(md string) bool {
	open := false
	for _, line := range strings.Split(md, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			open = !open
		}
	}
	return open
}

// demoteMarkdownHeadings demotes top-level H1-H3 headings outside code fences to H4
// so embedded crash documents don't inject top-level headings into the issue body.
func demoteMarkdownHeadings(md string) string {
	lines := strings.Split(md, "\n")
	for i, line := range lines {
		trim := strings.TrimLeft(line, " \t")
		switch {
		case strings.HasPrefix(trim, "### "):
			lines[i] = "#### " + strings.TrimPrefix(trim, "### ")
		case strings.HasPrefix(trim, "## "):
			lines[i] = "#### " + strings.TrimPrefix(trim, "## ")
		case strings.HasPrefix(trim, "# "):
			lines[i] = "#### " + strings.TrimPrefix(trim, "# ")
		}
	}
	return strings.Join(lines, "\n")
}

// scrubCrashBodyForBundle re-scrubs a stored crash Markdown body while keeping
// the single outer ```text ... ``` stack fence intact if present, and demoting
// any embedded H1-H3 headings so the outer ### Crash Trace section stays clean.
func scrubCrashBodyForBundle(raw string, aliases map[string]string) string {
	const openFence = "```text\n"
	const closeFence = "\n```"
	if idx := strings.Index(raw, openFence); idx >= 0 {
		before := raw[:idx]
		rest := raw[idx+len(openFence):]
		if end := strings.LastIndex(rest, closeFence); end >= 0 {
			stackPart := rest[:end]
			after := rest[end+len(closeFence):]
			return demoteMarkdownHeadings(ScrubForMarkdownWithAliases(before, aliases)) + openFence +
				ScrubForMarkdownWithAliases(stackPart, aliases) + closeFence +
				demoteMarkdownHeadings(ScrubForMarkdownWithAliases(after, aliases))
		}
	}
	return demoteMarkdownHeadings(ScrubForMarkdownWithAliases(raw, aliases))
}

func deriveCrashTitle(body string, aliases map[string]string) string {
	for _, line := range strings.Split(body, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "- **Panic:**") {
			val := strings.TrimSpace(strings.TrimPrefix(trim, "- **Panic:**"))
			val = strings.Trim(val, "`")
			val = strings.TrimSpace(ScrubForMarkdownWithAliases(val, aliases))
			if val != "" {
				if len(val) > 80 {
					val = truncateUTF8(val, 80) + "..."
				}
				return "bug: crash — " + val
			}
		}
	}
	return "bug: crash report"
}

// BuildGitHubIssueURL constructs a pre-filled GitHub new-issue URL matching
// .github/ISSUE_TEMPLATE/bug_report.yml (which applies bug + triage labels).
// When the encoded URL exceeds MaxBrowserURLLen (4096 bytes), it replaces the
// extra field with a clipboard-paste placeholder and returns needsClipboardFallback=true.
func BuildGitHubIssueURL(bundle ReportBundle) (rawURL string, needsClipboardFallback bool) {
	makeURL := func(title, versions, env, extra string) string {
		q := url.Values{}
		q.Set("template", BugReportTemplate)
		if strings.TrimSpace(title) != "" {
			q.Set("title", title)
		}
		if strings.TrimSpace(versions) != "" {
			q.Set("versions", versions)
		}
		if strings.TrimSpace(env) != "" {
			q.Set("env", env)
		}
		if strings.TrimSpace(extra) != "" {
			q.Set("extra", extra)
		}
		return GitHubNewIssueURL + "?" + q.Encode()
	}

	full := makeURL(bundle.Title, bundle.Versions, bundle.Env, bundle.Markdown)
	if len(full) <= MaxBrowserURLLen {
		return full, false
	}

	title := truncateUTF8(bundle.Title, 160)
	versions := truncateUTF8(bundle.Versions, 160)
	env := truncateUTF8(bundle.Env, 200)
	short := makeURL(title, versions, env, clipboardFallbackNotice)
	if len(short) > MaxBrowserURLLen {
		short = makeURL(truncateUTF8(title, 80), "", "", clipboardFallbackNotice)
	}
	return short, true
}

// ValidateGitHubIssueURL verifies that rawURL is a safe HTTPS GitHub issue URL
// for this repository (strictly /issues/<digits>, blocking javascript:, file:,
// non-issue paths, or unexpected hosts).
func ValidateGitHubIssueURL(rawURL string) (string, error) {
	rawURL = strings.TrimSpace(rawURL)
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("invalid issue URL: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "https") || !strings.EqualFold(u.Host, "github.com") {
		return "", fmt.Errorf("unexpected issue URL host/scheme: %q", rawURL)
	}
	if u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("unexpected issue URL components: %q", rawURL)
	}
	prefix := "/" + GitHubRepoSlug + "/issues/"
	if !strings.HasPrefix(u.Path, prefix) {
		return "", fmt.Errorf("unexpected issue URL path: %q", rawURL)
	}
	id := strings.TrimPrefix(u.Path, prefix)
	if id == "" {
		return "", fmt.Errorf("missing issue number in URL: %q", rawURL)
	}
	for i := 0; i < len(id); i++ {
		if id[i] < '0' || id[i] > '9' {
			return "", fmt.Errorf("non-numeric issue number in URL: %q", rawURL)
		}
	}
	return rawURL, nil
}

// GHSubmitOptions configures user-authenticated GitHub CLI issue submission.
type GHSubmitOptions struct {
	// LookPath overrides exec.LookPath("gh") in tests.
	LookPath func(file string) (string, error)
	// RunCommand overrides invoking gh in tests.
	RunCommand func(ctx context.Context, bin string, argv []string) (stdout, stderr string, err error)
}

// CheckGHAuth reports whether the `gh` CLI is installed and authenticated.
func CheckGHAuth(ctx context.Context, opts GHSubmitOptions) (available bool, detail string) {
	lookPath := opts.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	ghBin, err := lookPath("gh")
	if err != nil {
		return false, "gh CLI not found on PATH"
	}
	runCmd := opts.RunCommand
	if runCmd == nil {
		runCmd = defaultRunGHCommand
	}
	tctx, cancel := context.WithTimeout(ctx, ghAuthTimeout)
	defer cancel()
	_, stderr, err := runCmd(tctx, ghBin, []string{"auth", "status"})
	if err != nil {
		msg := strings.TrimSpace(Scrub(stderr))
		if msg == "" {
			msg = "gh not authenticated (run `gh auth login`)"
		} else if nl := strings.IndexByte(msg, '\n'); nl >= 0 {
			msg = strings.TrimSpace(msg[:nl])
		}
		return false, msg
	}
	return true, "gh authenticated"
}

// SubmitViaGH creates a GitHub issue on jmmaranan/ship-herdr using the user's
// authenticated `gh` CLI with explicit argv (zero shell interpolation), private
// 0600 temp body-file, bug+triage labels, and strict validation of the returned URL.
func SubmitViaGH(ctx context.Context, title, body string, opts GHSubmitOptions) (string, error) {
	lookPath := opts.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	ghBin, err := lookPath("gh")
	if err != nil {
		return "", errors.New("gh CLI not found on PATH (use Browser or Copy instead)")
	}
	runCmd := opts.RunCommand
	if runCmd == nil {
		runCmd = defaultRunGHCommand
	}

	cleanTitle := strings.TrimSpace(ScrubForMarkdown(title))
	cleanTitle = strings.ReplaceAll(cleanTitle, "\n", " ")
	if cleanTitle == "" || cleanTitle == "bug:" {
		cleanTitle = "bug: diagnostic report"
	}
	if len(cleanTitle) > 200 {
		cleanTitle = truncateUTF8(cleanTitle, 200)
	}
	cleanBody := strings.TrimSpace(body)
	if cleanBody == "" {
		return "", errors.New("report body is empty")
	}

	// Write reviewed body to a private 0600 temp file and always clean up on exit.
	tmp, err := os.CreateTemp("", "ship-report-*.md")
	if err != nil {
		return "", fmt.Errorf("create temp body file: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("chmod temp body file: %w", err)
	}
	if _, err := tmp.WriteString(cleanBody); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("write temp body file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("close temp body file: %w", err)
	}

	argv := []string{
		"issue", "create",
		"--repo", GitHubRepoSlug,
		"--title", cleanTitle,
		"--label", "bug",
		"--label", "triage",
		"--body-file", tmpPath,
	}
	tctx, cancel := context.WithTimeout(ctx, ghSubmitTimeout)
	defer cancel()
	stdout, stderr, err := runCmd(tctx, ghBin, argv)
	if err != nil && isGHLabelPermissionError(stderr) {
		// External non-collaborator accounts may have --label rejected by GitHub
		// permissions; retry once without --label so submission still succeeds.
		retryArgv := []string{
			"issue", "create",
			"--repo", GitHubRepoSlug,
			"--title", cleanTitle,
			"--body-file", tmpPath,
		}
		stdout, stderr, err = runCmd(tctx, ghBin, retryArgv)
	}
	if err != nil {
		errMsg := strings.TrimSpace(Scrub(stderr))
		if errMsg == "" {
			errMsg = Scrub(err.Error())
		}
		return "", fmt.Errorf("gh issue create failed: %s", errMsg)
	}

	// Extract the created issue URL from the last non-empty stdout line.
	var candidate string
	for _, line := range strings.Split(stdout, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			candidate = t
		}
	}
	validURL, vErr := ValidateGitHubIssueURL(candidate)
	if vErr != nil {
		return "", fmt.Errorf("gh issue create returned unexpected output: %w", vErr)
	}
	return validURL, nil
}

func isGHLabelPermissionError(stderr string) bool {
	low := strings.ToLower(stderr)
	if low == "" {
		return false
	}
	hasLabel := strings.Contains(low, "label")
	hasPerm := strings.Contains(low, "403") ||
		strings.Contains(low, "forbidden") ||
		strings.Contains(low, "permission") ||
		strings.Contains(low, "not authorized") ||
		strings.Contains(low, "resource not accessible") ||
		strings.Contains(low, "could not add label")
	return hasLabel && hasPerm || strings.Contains(low, "could not add label") || strings.Contains(low, "not found") && hasLabel
}

type boundedBuffer struct {
	max int
	buf bytes.Buffer
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	rem := b.max - b.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			_, _ = b.buf.Write(p[:rem])
		} else {
			_, _ = b.buf.Write(p)
		}
	}
	return len(p), nil
}

func defaultRunGHCommand(ctx context.Context, bin string, argv []string) (string, string, error) {
	// #nosec G204 -- invokes resolved gh CLI binary directly with fixed argv and private body-file without shell interpolation
	cmd := exec.CommandContext(ctx, bin, argv...)
	outBuf := &boundedBuffer{max: maxGHOutputBytes}
	errBuf := &boundedBuffer{max: maxGHOutputBytes}
	cmd.Stdout = outBuf
	cmd.Stderr = errBuf
	err := cmd.Run()
	return outBuf.buf.String(), errBuf.buf.String(), err
}
