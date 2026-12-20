package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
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
	"github.com/jmmaranan/ship-herdr/internal/programs"
	"github.com/jmmaranan/ship-herdr/internal/ui"
)

const reportUsage = `usage: ship report [--crash] [--logs] [--preview] [--copy] [--browser] [--gh] [--edit] [--title "..."] [--tui] [--troubleshoot [--agent <key>]] [--yes] [--json]

Build, preview, troubleshoot, copy, or submit a sanitized bug or crash report for ship-herdr.
All paths ($HOME), usernames, IPv4/IPv6 addresses, remote hosts, tokens/secrets,
ANSI escapes, HTML comments, and Markdown fences are scrubbed automatically.

Flags:
  --crash          Include and require a pending crash report (last-crash.md)
  --logs           Print recent scrubbed runtime errors from errors.jsonl (read-only)
  --preview        Print the sanitized Markdown bundle to stdout (default, read-only)
  --copy           Copy the sanitized Markdown bundle to the system clipboard
  --browser        Open a pre-filled GitHub issue form in your browser (auto-copies if >4096B)
  --gh             Submit via your authenticated GitHub CLI (labels: bug, triage)
  --edit           Inspect/edit the sanitized bundle in $EDITOR before continuing
  --title <text>   Pre-fill or override the issue title
  --tui            Open the interactive Report Issue modal in the running ship TUI
  --troubleshoot   Launch a local-only coding agent in a private ship-diag-* folder
  --agent <key>    Select a specific local agent for --troubleshoot (e.g. claude, agy, codex, gemini)
  --yes, -y        Skip interactive confirmation for --gh / --browser
  --json           Output structured JSON bundle or error log entries (read-only)`

const maxCLIEditedReportBytes = 64 * 1024

func runReport(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if hasHelpFlag(args) {
		fmt.Fprintln(stdout, reportUsage)
		return 0
	}

	var (
		crashOnly      bool
		logsOnly       bool
		preview        bool
		doCopy         bool
		doBrowser      bool
		doGH           bool
		doEdit         bool
		doTUI          bool
		doTroubleshoot bool
		assumeYes      bool
		title          string
		agentKey       string
	)
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--crash":
			crashOnly = true
		case a == "--logs":
			logsOnly = true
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
		case a == "--troubleshoot":
			doTroubleshoot = true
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
		case a == "--agent":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "ship report: --agent requires a value")
				return 2
			}
			i++
			agentKey = args[i]
		case strings.HasPrefix(a, "--agent="):
			agentKey = strings.TrimPrefix(a, "--agent=")
		default:
			fmt.Fprintf(stderr, "ship report: unknown argument %q (run `ship report --help`)\n", a)
			return 2
		}
	}

	if strings.TrimSpace(agentKey) != "" && !doTroubleshoot {
		fmt.Fprintln(stderr, "ship report: --agent requires --troubleshoot")
		return 2
	}
	if logsOnly {
		if crashOnly || preview || doCopy || doBrowser || doGH || doEdit || doTUI || doTroubleshoot || assumeYes || strings.TrimSpace(title) != "" {
			fmt.Fprintln(stderr, "ship report: --logs is read-only and cannot be combined with other flags (except --json)")
			return 2
		}
		store := diag.NewStore(diag.StoreOptions{Dir: opts.DiagDir})
		recentErrs, err := store.RecentErrors(diag.MaxRecentErrors)
		if err != nil {
			fmt.Fprintf(stderr, "ship report: failed to read error log: %v\n", diag.Scrub(err.Error()))
			return 1
		}
		if opts.JSON {
			if recentErrs == nil {
				recentErrs = []diag.ErrorEntry{}
			}
			return writePrettyJSON(stdout, map[string]any{"errors": recentErrs, "count": len(recentErrs)})
		}
		if len(recentErrs) == 0 {
			fmt.Fprintln(stdout, "No recent errors logged.")
			return 0
		}
		for _, e := range recentErrs {
			line := fmt.Sprintf("%s [%s] %s", diag.Scrub(e.Timestamp), diag.Scrub(e.Component), diag.Scrub(e.Message))
			if e.Error != "" && !strings.Contains(e.Message, e.Error) {
				line += ": " + diag.Scrub(e.Error)
			}
			fmt.Fprintln(stdout, strings.ReplaceAll(line, "\n", " "))
		}
		return 0
	}
	if doTroubleshoot && (preview || doCopy || doBrowser || doGH || opts.JSON) {
		fmt.Fprintln(stderr, "ship report: --troubleshoot cannot be combined with --preview/--copy/--browser/--gh/--json")
		return 2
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
		if doTroubleshoot {
			doArgs["troubleshoot"] = true
			if strings.TrimSpace(agentKey) != "" {
				doArgs["agent"] = strings.TrimSpace(agentKey)
			}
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
		if doTroubleshoot {
			printTUITroubleshootResult(stdout, rep.Data)
		} else {
			fmt.Fprintln(stdout, "Opened Report Issue modal in ship TUI.")
		}
		return 0
	}

	if doTroubleshoot && !doEdit {
		// If a live ship TUI is serving this session, launch the troubleshoot tab inside it.
		// Fall back to headless launch ONLY when no live TUI socket could be dialed (ErrDialFailed);
		// timeouts or post-connect errors must NOT double-launch a second headless agent.
		doArgs := map[string]any{"troubleshoot": true}
		if crashOnly {
			doArgs["crash"] = true
		}
		if strings.TrimSpace(title) != "" {
			doArgs["title"] = title
		}
		if strings.TrimSpace(agentKey) != "" {
			doArgs["agent"] = strings.TrimSpace(agentKey)
		}
		pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		rep, err := control.Send(pctx, opts.controlSocketPath(), control.Request{
			Op:             "do",
			Command:        "app.report_issue",
			Args:           doArgs,
			CallerTerminal: opts.callerTerminal(),
		})
		cancel()
		if err == nil {
			if !rep.OK {
				fmt.Fprintf(stderr, "ship report: %s\n", rep.Error)
				return 1
			}
			printTUITroubleshootResult(stdout, rep.Data)
			return 0
		}
		if !errors.Is(err, control.ErrDialFailed) {
			fmt.Fprintf(stderr, "ship report: running ship TUI did not complete troubleshoot request: %v\n", err)
			return 1
		}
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

	if doTroubleshoot {
		return runReportTroubleshootHeadless(ctx, bundle.Markdown, agentKey, opts, stdout, stderr)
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

func printTUITroubleshootResult(stdout io.Writer, raw json.RawMessage) {
	var res struct {
		PickingAgent bool `json:"picking_agent"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &res) == nil && res.PickingAgent {
		fmt.Fprintln(stdout, "Opened troubleshooting agent picker in ship TUI — choose an agent there.")
		return
	}
	fmt.Fprintln(stdout, "Started local troubleshooting session in ship TUI.")
}

func detectLocalAgentsCLI(opts GlobalOptions) []programs.Info {
	if opts.DetectAgentsFn != nil {
		return opts.DetectAgentsFn()
	}
	all := programs.TroubleshootAgents()
	installed := programs.DetectLocalInstalled(all)
	out := make([]programs.Info, 0, len(installed))
	for _, ag := range all {
		if installed[ag.Key] {
			out = append(out, ag)
		}
	}
	return out
}

func runReportTroubleshootHeadless(ctx context.Context, markdown, agentKey string, opts GlobalOptions, stdout, stderr io.Writer) int {
	installed := detectLocalAgentsCLI(opts)
	if len(installed) == 0 {
		fmt.Fprintln(stderr, "ship report: no local coding agent CLI detected — use --copy, --browser, or --gh")
		return 1
	}

	var chosen programs.Info
	if req := strings.TrimSpace(agentKey); req != "" {
		found := false
		for _, ag := range installed {
			if strings.EqualFold(ag.Key, req) || strings.EqualFold(ag.Name, req) || (len(ag.Run) > 0 && strings.EqualFold(filepath.Base(ag.Run[0]), req)) {
				chosen = ag
				found = true
				break
			}
		}
		if !found {
			keys := make([]string, 0, len(installed))
			for _, ag := range installed {
				keys = append(keys, ag.Key)
			}
			fmt.Fprintf(stderr, "ship report: local agent %q not found (installed: %s)\n", req, strings.Join(keys, ", "))
			return 1
		}
	} else {
		chosen = installed[0]
		if len(installed) > 1 {
			others := make([]string, 0, len(installed)-1)
			for _, ag := range installed[1:] {
				others = append(others, ag.Key)
			}
			fmt.Fprintf(stdout, "Using %s (other local agents available via --agent: %s)\n", chosen.Name, strings.Join(others, ", "))
		}
	}

	argv := programs.AppendTaskPrompt(chosen.Run, diag.TroubleshootPrompt())
	if len(argv) == 0 {
		fmt.Fprintf(stderr, "ship report: agent %q has no launch command\n", chosen.Key)
		return 1
	}

	diagDir, err := diag.PrepareTroubleshootDir(opts.TroubleshootBaseDir, markdown)
	if err != nil {
		fmt.Fprintf(stderr, "ship report: %v\n", diag.Scrub(err.Error()))
		return 1
	}

	fmt.Fprintf(stdout, "Launching local %s troubleshoot session in %s\n", chosen.Name, diag.Scrub(diagDir))
	if opts.RunTroubleshootCmd != nil {
		if err := opts.RunTroubleshootCmd(ctx, diagDir, argv); err != nil {
			fmt.Fprintf(stderr, "ship report: troubleshoot agent failed: %v\n", err)
			return 1
		}
		return 0
	}

	// #nosec G204 -- launches locally installed coding agent binary from programs catalog directly without shell interpolation
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = diagDir
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Fprintf(stderr, "ship report: %s exited with error: %v\n", chosen.Name, err)
		return 1
	}
	return 0
}
