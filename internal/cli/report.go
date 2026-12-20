package cli

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/control"
	"github.com/jmmaranan/ship-herdr/internal/diag"
	"github.com/jmmaranan/ship-herdr/internal/ui"
)

const reportUsage = `usage: ship report [--crash] [--preview] [--copy] [--browser] [--gh] [--edit] [--title "..."] [--tui] [--yes] [--json]

Build, preview, copy, or submit a sanitized bug or crash report for ship-herdr.
All paths ($HOME), usernames, IPv4/IPv6 addresses, remote hosts, tokens/secrets,
ANSI escapes, HTML comments, and Markdown fences are scrubbed automatically.

Flags:
  --crash          Include and require a pending crash report (last-crash.md)
  --preview        Print the sanitized Markdown bundle to stdout (default, read-only)
  --copy           Copy the sanitized Markdown bundle to the system clipboard
  --browser        Open a pre-filled GitHub issue form in your browser (auto-copies if >4096B)
  --gh             Submit via your authenticated GitHub CLI (labels: bug, triage)
  --edit           Inspect/edit the sanitized bundle in $EDITOR before continuing
  --title <text>   Pre-fill or override the issue title
  --tui            Open the interactive Report Issue modal in the running ship TUI
  --yes, -y        Skip interactive confirmation for --gh / --browser
  --json           Output structured JSON bundle (read-only)`

const maxCLIEditedReportBytes = 64 * 1024

func runReport(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if hasHelpFlag(args) {
		fmt.Fprintln(stdout, reportUsage)
		return 0
	}

	var (
		crashOnly bool
		preview   bool
		doCopy    bool
		doBrowser bool
		doGH      bool
		doEdit    bool
		doTUI     bool
		assumeYes bool
		title     string
	)
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--crash":
			crashOnly = true
		case a == "--preview":
			preview = true
		case a == "--copy":
			doCopy = true
		case a == "--browser":
			doBrowser = true
		case a == "--gh":
			doGH = true
		case a == "--edit":
			doEdit = true
		case a == "--tui":
			doTUI = true
		case a == "--yes" || a == "-y":
			assumeYes = true
		case a == "--title":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "ship report: --title requires a value")
				return 2
			}
			i++
			title = args[i]
		case strings.HasPrefix(a, "--title="):
			title = strings.TrimPrefix(a, "--title=")
		default:
			fmt.Fprintf(stderr, "ship report: unknown argument %q (run `ship report --help`)\n", a)
			return 2
		}
	}

	if doTUI {
		if preview || doCopy || doBrowser || doGH || doEdit || opts.JSON {
			fmt.Fprintln(stderr, "ship report: --tui cannot be combined with --preview/--copy/--browser/--gh/--edit/--json")
			return 2
		}
		doArgs := map[string]any{}
		if crashOnly {
			doArgs["crash"] = true
		}
		if strings.TrimSpace(title) != "" {
			doArgs["title"] = title
		}
		pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		rep, err := control.Send(pctx, opts.controlSocketPath(), control.Request{
			Op:             "do",
			Command:        "app.report_issue",
			Args:           doArgs,
			CallerTerminal: opts.callerTerminal(),
		})
		if err != nil {
			fmt.Fprintf(stderr, "ship report: could not reach running ship TUI: %v\n", err)
			return 1
		}
		if !rep.OK {
			fmt.Fprintf(stderr, "ship report: %s\n", rep.Error)
			return 1
		}
		fmt.Fprintln(stdout, "Opened Report Issue modal in ship TUI.")
		return 0
	}

	if doGH && doBrowser {
		fmt.Fprintln(stderr, "ship report: choose either --gh or --browser, not both")
		return 2
	}
	if opts.JSON && (doCopy || doBrowser || doGH || doEdit) {
		fmt.Fprintln(stderr, "ship report: --json is read-only and cannot be combined with --copy/--browser/--gh/--edit")
		return 2
	}

	store := diag.NewStore(diag.StoreOptions{Dir: opts.DiagDir})
	crashRec, crashErr := store.LoadPendingCrash()
	if crashErr != nil {
		fmt.Fprintf(stderr, "ship report: failed to read crash log: %v\n", diag.Scrub(crashErr.Error()))
		return 1
	}
	if crashOnly && crashRec == nil {
		fmt.Fprintln(stderr, "ship report: no pending crash log found")
		return 1
	}
	recentErrs, _ := store.RecentErrors(diag.MaxRecentErrors)

	docRep := CollectDoctorReport(ctx, opts)
	checks := make([]diag.ReportCheck, 0, len(docRep.Checks))
	for _, c := range docRep.Checks {
		checks = append(checks, diag.ReportCheck{
			Name:   c.Name,
			Status: c.Status,
			Detail: c.Detail,
		})
	}

	bundle := diag.BuildReportBundle(diag.ReportInput{
		Title:        title,
		ShipVersion:  docRep.ShipVersion,
		Commit:       opts.Commit,
		OS:           docRep.OS,
		Arch:         docRep.Arch,
		HCVersion:    docRep.HCVersion,
		HCLive:       docRep.HCLive,
		Term:         docRep.Term,
		ColorTerm:    docRep.ColorTerm,
		TermProgram:  docRep.TermProgram,
		TrueColor:    docRep.TrueColor,
		ConfigPath:   docRep.ConfigPath,
		ConfigDiags:  docRep.ConfigDiags,
		KeyConflicts: docRep.KeyConflicts,
		Checks:       checks,
		Crash:        crashRec,
		RecentErrors: recentErrs,
	})

	if doEdit {
		edited, err := editReportBundleCLI(bundle.Markdown, opts)
		if err != nil {
			fmt.Fprintf(stderr, "ship report: %v\n", err)
			return 1
		}
		bundle.Markdown = edited
	}

	// Read-only JSON output (explicit --json only; default/piped output stays Markdown).
	if opts.JSON {
		return writePrettyJSON(stdout, bundle)
	}

	// Default / explicit --preview: read-only sanitized Markdown on stdout.
	if preview || (!doCopy && !doBrowser && !doGH) {
		_, _ = io.WriteString(stdout, bundle.Markdown)
		if !strings.HasSuffix(bundle.Markdown, "\n") {
			_, _ = io.WriteString(stdout, "\n")
		}
		return 0
	}

	if doCopy {
		if err := copyReportCLI(bundle.Markdown, opts); err != nil {
			fmt.Fprintf(stderr, "ship report: clipboard copy failed: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "Copied sanitized diagnostic bundle to clipboard.")
		return 0
	}

	if doBrowser {
		issueURL, needClip := diag.BuildGitHubIssueURL(bundle)
		if !assumeYes {
			fmt.Fprintf(stdout, "Title: %s\n\n%s\n", bundle.Title, bundle.Markdown)
			if !confirmReportAction(opts.Stdin, stdout, "Open GitHub issue form in browser? [y/N]: ") {
				fmt.Fprintln(stdout, "Cancelled.")
				return 0
			}
		}
		if needClip {
			if err := copyReportCLI(bundle.Markdown, opts); err != nil {
				fmt.Fprintf(stderr, "ship report: warning: clipboard fallback failed (%v)\n", err)
			} else {
				fmt.Fprintln(stdout, "Full diagnostic bundle copied to clipboard (URL exceeded 4096 bytes) — paste into Additional context.")
			}
		}
		if err := openReportURLCLI(issueURL, opts); err != nil {
			fmt.Fprintf(stderr, "ship report: failed to open browser: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "Opened GitHub issue form in browser.")
		return 0
	}

	// --gh: user-authenticated GitHub CLI issue submission.
	var ghOpts diag.GHSubmitOptions
	if opts.GHSubmitOpts != nil {
		ghOpts = *opts.GHSubmitOpts
	}
	if ok, detail := diag.CheckGHAuth(ctx, ghOpts); !ok {
		fmt.Fprintf(stderr, "ship report: %s (use --browser or --copy instead)\n", detail)
		return 1
	}
	if !assumeYes {
		fmt.Fprintf(stdout, "Title: %s\nLabels: bug, triage\n\n%s\n", bundle.Title, bundle.Markdown)
		if !confirmReportAction(opts.Stdin, stdout, "Submit sanitized issue to "+diag.GitHubRepoSlug+" via gh? [y/N]: ") {
			fmt.Fprintln(stdout, "Cancelled.")
			return 0
		}
	}
	issueURL, err := diag.SubmitViaGH(ctx, bundle.Title, bundle.Markdown, ghOpts)
	if err != nil {
		fmt.Fprintf(stderr, "ship report: %v\n", err)
		return 1
	}
	if bundle.HasCrash {
		_ = store.ClearPendingCrash()
	}
	fmt.Fprintf(stdout, "Created issue: %s\n", issueURL)
	return 0
}

func confirmReportAction(stdin io.Reader, out io.Writer, prompt string) bool {
	if stdin == nil {
		stdin = os.Stdin
	}
	_, _ = io.WriteString(out, prompt)
	sc := bufio.NewScanner(stdin)
	if !sc.Scan() {
		return false
	}
	ans := strings.ToLower(strings.TrimSpace(sc.Text()))
	return ans == "y" || ans == "yes"
}

func copyReportCLI(text string, opts GlobalOptions) error {
	if opts.CopyClipboardFn != nil {
		return opts.CopyClipboardFn(text)
	}
	return ui.CopyToClipboard(text)
}

func openReportURLCLI(rawURL string, opts GlobalOptions) error {
	cleanURL, err := config.ValidateOpenURL(rawURL)
	if err != nil {
		return fmt.Errorf("refusing to open invalid URL %q: %w", rawURL, err)
	}
	u, err := url.Parse(cleanURL)
	if err != nil || (!strings.EqualFold(u.Scheme, "https") && !strings.EqualFold(u.Scheme, "http")) {
		return fmt.Errorf("refusing to open non-web URL %q", rawURL)
	}
	if opts.OpenURLFn != nil {
		return opts.OpenURLFn(cleanURL)
	}
	cmd, err := config.BuildOpenURLCommand(cleanURL)
	if err != nil {
		return err
	}
	return cmd.Start()
}

func editReportBundleCLI(markdown string, opts GlobalOptions) (string, error) {
	tmpDir, err := os.MkdirTemp("", "ship-report-edit-*")
	if err != nil {
		return "", fmt.Errorf("create temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	root, err := os.OpenRoot(tmpDir)
	if err != nil {
		return "", fmt.Errorf("open temp root: %w", err)
	}
	defer func() { _ = root.Close() }()

	const editName = "report.md"
	wf, err := root.OpenFile(editName, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", fmt.Errorf("create temp file: %w", err)
	}
	if _, err := wf.WriteString(markdown); err != nil {
		_ = wf.Close()
		return "", fmt.Errorf("write temp file: %w", err)
	}
	if err := wf.Close(); err != nil {
		return "", fmt.Errorf("close temp file: %w", err)
	}
	path := filepath.Join(tmpDir, editName)

	if opts.RunEditorCmd != nil {
		if err := opts.RunEditorCmd(path); err != nil {
			return "", fmt.Errorf("editor failed: %w", err)
		}
	} else {
		argv := resolveCLIEditorArgv(opts.ConfigPath, path)
		// #nosec G204,G702 -- launches user-configured editor / $VISUAL / $EDITOR directly via shared BuildEditorArgv without shell interpolation
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			return "", fmt.Errorf("editor exited with error: %w", err)
		}
	}

	f, err := root.Open(editName)
	if err != nil {
		return "", fmt.Errorf("read edited bundle: %w", err)
	}
	if fi, sErr := f.Stat(); sErr != nil || !fi.Mode().IsRegular() {
		_ = f.Close()
		return "", fmt.Errorf("read edited bundle: not a regular file")
	}
	data, rErr := io.ReadAll(io.LimitReader(f, maxCLIEditedReportBytes))
	_ = f.Close()
	if rErr != nil {
		return "", fmt.Errorf("read edited bundle: %w", rErr)
	}
	edited := strings.TrimSpace(string(data))
	if edited == "" {
		return "", fmt.Errorf("edited report is empty")
	}
	return edited, nil
}

func resolveCLIEditorArgv(configPath, filePath string) []string {
	var editor string
	if cfg, _, err := config.Load(configPath); err == nil {
		editor = strings.TrimSpace(cfg.Editor)
	}
	if editor == "" {
		editor = strings.TrimSpace(os.Getenv("VISUAL"))
	}
	if editor == "" {
		editor = strings.TrimSpace(os.Getenv("EDITOR"))
	}
	parts := config.SplitEditorCommand(editor)
	return config.BuildEditorArgv(parts, filePath, 0)
}
