package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/diag"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/ui"
)

const maxEditedReportBytes = 64 * 1024

// checkPendingCrashOnStartup checks whether a previous session left an unacknowledged
// last-crash.md and opens ModalReport in crash-recovery mode if no other modal is active.
func (a *App) checkPendingCrashOnStartup(ctx context.Context) {
	if a == nil || a.diag == nil || a.state.Modal != nil {
		return
	}
	rec, err := a.diag.LoadPendingCrash()
	if err != nil || rec == nil {
		return
	}
	a.openReportModalWithOptions(ctx, true, "")
}

func (a *App) openReportModal(ctx context.Context, crashOnly bool) {
	a.openReportModalWithOptions(ctx, crashOnly, "")
}

// openRecentErrorsView opens ModalReport scrolled directly to the Recent Errors
// section so users can re-read faded error toasts without hunting for errors.jsonl.
// When no errors have been logged yet, it shows a toast without opening the modal.
func (a *App) openRecentErrorsView(ctx context.Context) {
	if a == nil || a.diag == nil {
		if a != nil && a.state != nil {
			a.state.SetToast("No recent errors logged", false, 2500*time.Millisecond)
		}
		return
	}
	if recent, err := a.diag.RecentErrors(1); err != nil || len(recent) == 0 {
		a.state.SetToast("No recent errors logged", false, 2500*time.Millisecond)
		return
	}
	a.openReportModalWithOptions(ctx, false, "")
	m := a.state.Modal
	if m == nil || m.Report == nil {
		return
	}
	for i, line := range m.Report.Lines {
		if strings.HasPrefix(line, "### Recent Errors") {
			m.Report.ScrollAnchorLine = i + 1
			m.Scroll = 0
			return
		}
	}
}

func (a *App) openReportModalWithOptions(ctx context.Context, crashOnly bool, titleOverride string) {
	bundle := a.buildLiveReportBundle(titleOverride)
	if crashOnly && !bundle.HasCrash {
		a.state.SetToast("No pending crash log found — opened general diagnostics report", false, 3500*time.Millisecond)
	}
	lines := strings.Split(bundle.Markdown, "\n")
	r := &state.ReportModalState{
		Title:       bundle.Title,
		TitleCursor: len(bundle.Title),
		Markdown:    bundle.Markdown,
		Lines:       lines,
		Versions:    bundle.Versions,
		Env:         bundle.Env,
		HasCrash:    bundle.HasCrash,
		CrashTime:   bundle.CrashTime,
		ErrorCount:  bundle.ErrorCount,
		GHChecking:  true,
		BundleTrunc: bundle.Truncated,
	}
	m := &state.ModalState{
		Kind:   state.ModalReport,
		Title:  "Report Issue",
		Report: r,
	}
	a.state.Modal = m
	a.markDirty()

	checkFn := a.ghCheckFn
	if checkFn == nil {
		checkFn = func(c context.Context) (bool, string) {
			return diag.CheckGHAuth(c, diag.GHSubmitOptions{})
		}
	}
	a.safeGo("report-gh-check", func() {
		avail, status := checkFn(a.bgCtx())
		a.post(func() {
			if a.state.Modal != m || m.Report != r {
				return
			}
			r.GHChecking = false
			r.GHAvailable = avail
			r.GHStatus = status
			a.markDirty()
		})
	})
}

func (a *App) buildLiveReportBundle(titleOverride string) diag.ReportBundle {
	termEnv := os.Getenv("TERM")
	colorTerm := os.Getenv("COLORTERM")
	termProg := os.Getenv("TERM_PROGRAM")
	trueColor := strings.EqualFold(colorTerm, "truecolor") ||
		strings.EqualFold(colorTerm, "24bit") ||
		strings.Contains(strings.ToLower(termEnv), "direct") ||
		(a.screen != nil && a.screen.Colors() >= 1<<24)

	cfgPath := a.opts.ConfigPath
	if cfgPath == "" {
		cfgPath = config.DefaultConfigPath()
	}
	var cfgDiags []string
	if strings.TrimSpace(a.state.ConfigDiagnostic) != "" {
		cfgDiags = append(cfgDiags, a.state.ConfigDiagnostic)
	}
	keyConflicts := collectKeybindConflicts(a.cfg.Keys)

	checks := []diag.ReportCheck{
		{
			Name:   "terminal",
			Status: "ok",
			Detail: fmt.Sprintf("TERM=%q COLORTERM=%q TERM_PROGRAM=%q truecolor=%v", termEnv, colorTerm, termProg, trueColor),
		},
		{
			Name:   "herdr-core",
			Status: map[bool]string{true: "ok", false: "warn"}[a.state.CoreConnected],
			Detail: fmt.Sprintf("connected=%v version=%q workspaces=%d", a.state.CoreConnected, a.state.CoreVersion, len(a.state.Workspaces)),
		},
		{
			Name:   "config",
			Status: map[bool]string{true: "warn", false: "ok"}[len(cfgDiags) > 0 || len(keyConflicts) > 0],
			Detail: fmt.Sprintf("theme=%s layout=%s graphics=%s", a.cfg.Theme, a.cfg.LayoutMode, a.cfg.Graphics),
		},
	}

	var crash *diag.CrashRecord
	var recent []diag.ErrorEntry
	if a.diag != nil {
		crash, _ = a.diag.LoadPendingCrash()
		recent, _ = a.diag.RecentErrors(diag.MaxRecentErrors)
	}

	return diag.BuildReportBundle(diag.ReportInput{
		Title:        titleOverride,
		ShipVersion:  a.opts.Version,
		Commit:       a.opts.Commit,
		OS:           runtime.GOOS,
		Arch:         runtime.GOARCH,
		HCVersion:    a.state.CoreVersion,
		HCLive:       a.state.CoreConnected,
		Term:         termEnv,
		ColorTerm:    colorTerm,
		TermProgram:  termProg,
		TrueColor:    trueColor,
		ConfigPath:   cfgPath,
		ConfigDiags:  cfgDiags,
		KeyConflicts: keyConflicts,
		Checks:       checks,
		Crash:        crash,
		RecentErrors: recent,
	})
}

func collectKeybindConflicts(keys config.KeysConfig) []string {
	seen := make(map[string]bool)
	var out []string
	for _, meta := range config.ActionCatalog() {
		if meta.IsPrefix || meta.Indexed {
			continue
		}
		for _, spec := range config.GetActionSpecs(keys, meta.Field) {
			for _, c := range config.FindKeyConflicts(keys, meta.Field, spec) {
				pair := []string{meta.Field, c.Field}
				sort.Strings(pair)
				key := pair[0] + "|" + pair[1] + "|" + strings.ToLower(strings.TrimSpace(spec))
				if seen[key] {
					continue
				}
				seen[key] = true
				out = append(out, fmt.Sprintf("%s: %s conflicts with %s", spec, meta.Field, c.Field))
			}
		}
	}
	sort.Strings(out)
	return out
}

func (a *App) reportPreviewDims() (previewW, previewH int) {
	if a.geom.Modal.Box.W > 0 {
		previewW = max(8, a.geom.Modal.Box.W-8)
	} else {
		previewW = 72
	}
	if len(a.geom.Modal.Rows) > 0 {
		previewH = len(a.geom.Modal.Rows)
	} else {
		previewH = 12
	}
	return previewW, previewH
}

func (a *App) scrollReportPreview(m *state.ModalState, delta int) {
	if m == nil || m.Report == nil {
		return
	}
	previewW, previewH := a.reportPreviewDims()
	total := len(ui.ReportPreviewWrappedLines(m.Report, previewW))
	maxScroll := total - previewH
	if maxScroll < 0 {
		maxScroll = 0
	}
	m.Scroll += delta
	if m.Scroll < 0 {
		m.Scroll = 0
	}
	if m.Scroll > maxScroll {
		m.Scroll = maxScroll
	}
}

func (a *App) handleReportModalKey(ctx context.Context, m *state.ModalState, ev *tcell.EventKey) {
	r := m.Report
	if r == nil {
		a.state.Modal = nil
		return
	}

	if r.PickingAgent {
		switch ev.Key() {
		case tcell.KeyEscape:
			r.PickingAgent = false
		case tcell.KeyUp:
			if r.AgentSelected > 0 {
				r.AgentSelected--
			}
		case tcell.KeyDown:
			if r.AgentSelected+1 < len(r.Agents) {
				r.AgentSelected++
			}
		case tcell.KeyEnter:
			a.launchSelectedTroubleshootAgent(ctx, m, r.AgentSelected)
		case tcell.KeyRune:
			switch ch := ev.Rune(); {
			case ch == 'q':
				r.PickingAgent = false
			case ch == 'k':
				if r.AgentSelected > 0 {
					r.AgentSelected--
				}
			case ch == 'j':
				if r.AgentSelected+1 < len(r.Agents) {
					r.AgentSelected++
				}
			case ch >= '1' && ch <= '9':
				idx := int(ch - '1')
				if idx < len(r.Agents) {
					r.AgentSelected = idx
					a.launchSelectedTroubleshootAgent(ctx, m, idx)
				}
			}
		}
		return
	}

	if r.ConfirmAction != "" {
		switch ev.Key() {
		case tcell.KeyEscape:
			r.ConfirmAction = ""
		case tcell.KeyEnter:
			a.executeConfirmedReportAction(ctx, m)
		case tcell.KeyRune:
			switch ev.Rune() {
			case 'y', 'Y':
				a.executeConfirmedReportAction(ctx, m)
			case 'n', 'N':
				r.ConfirmAction = ""
			}
		}
		return
	}

	if r.EditingTitle {
		switch ev.Key() {
		case tcell.KeyEscape, tcell.KeyEnter, tcell.KeyTab:
			r.EditingTitle = false
		case tcell.KeyBackspace, tcell.KeyBackspace2:
			if r.TitleCursor > 0 && r.TitleCursor <= len(r.Title) {
				_, sz := utf8.DecodeLastRuneInString(r.Title[:r.TitleCursor])
				r.Title = r.Title[:r.TitleCursor-sz] + r.Title[r.TitleCursor:]
				r.TitleCursor -= sz
			}
		case tcell.KeyDelete:
			if r.TitleCursor >= 0 && r.TitleCursor < len(r.Title) {
				_, sz := utf8.DecodeRuneInString(r.Title[r.TitleCursor:])
				r.Title = r.Title[:r.TitleCursor] + r.Title[r.TitleCursor+sz:]
			}
		case tcell.KeyLeft:
			if r.TitleCursor > 0 {
				_, sz := utf8.DecodeLastRuneInString(r.Title[:r.TitleCursor])
				r.TitleCursor -= sz
			}
		case tcell.KeyRight:
			if r.TitleCursor < len(r.Title) {
				_, sz := utf8.DecodeRuneInString(r.Title[r.TitleCursor:])
				r.TitleCursor += sz
			}
		case tcell.KeyHome, tcell.KeyCtrlA:
			r.TitleCursor = 0
		case tcell.KeyEnd, tcell.KeyCtrlE:
			r.TitleCursor = len(r.Title)
		case tcell.KeyCtrlU:
			r.Title = r.Title[r.TitleCursor:]
			r.TitleCursor = 0
		case tcell.KeyRune:
			ch := ev.Rune()
			if ch >= 0x20 && len(r.Title) < 200 {
				s := string(ch)
				r.Title = r.Title[:r.TitleCursor] + s + r.Title[r.TitleCursor:]
				r.TitleCursor += len(s)
			}
		}
		return
	}

	switch ev.Key() {
	case tcell.KeyEscape:
		a.state.Modal = nil
	case tcell.KeyTab:
		r.EditingTitle = true
		r.TitleCursor = len(r.Title)
	case tcell.KeyUp:
		a.scrollReportPreview(m, -1)
	case tcell.KeyDown:
		a.scrollReportPreview(m, 1)
	case tcell.KeyPgUp, tcell.KeyCtrlU:
		_, h := a.reportPreviewDims()
		a.scrollReportPreview(m, -max(1, h-2))
	case tcell.KeyPgDn, tcell.KeyCtrlD:
		_, h := a.reportPreviewDims()
		a.scrollReportPreview(m, max(1, h-2))
	case tcell.KeyHome:
		m.Scroll = 0
	case tcell.KeyEnd:
		a.scrollReportPreview(m, 1<<20)
	case tcell.KeyRune:
		switch ev.Rune() {
		case 'q':
			a.state.Modal = nil
		case 'i':
			r.EditingTitle = true
			r.TitleCursor = len(r.Title)
		case 'k':
			a.scrollReportPreview(m, -1)
		case 'j':
			a.scrollReportPreview(m, 1)
		case 'g':
			m.Scroll = 0
		case 'G':
			a.scrollReportPreview(m, 1<<20)
		case 's', 'S':
			a.requestReportSubmitGH(m)
		case 'b', 'B':
			a.reportOpenBrowser(m)
		case 'c', 'C':
			a.reportCopyBundle(m)
		case 'e', 'E':
			a.reportEditInEditor(m)
		case 't', 'T':
			_ = a.startTroubleshootFromReport(ctx, m, "")
		case 'd', 'D':
			if r.HasCrash {
				a.requestReportDismissCrash(m)
			}
		}
	}
}

func (a *App) requestReportSubmitGH(m *state.ModalState) {
	if m == nil || m.Report == nil || m.Report.Submitting {
		return
	}
	m.Report.EditingTitle = false
	m.Report.Error = ""
	m.Report.ConfirmAction = "submit_gh"
}

func (a *App) requestReportDismissCrash(m *state.ModalState) {
	if m == nil || m.Report == nil || !m.Report.HasCrash {
		return
	}
	m.Report.EditingTitle = false
	m.Report.Error = ""
	m.Report.ConfirmAction = "dismiss_crash"
}

func (a *App) executeConfirmedReportAction(ctx context.Context, m *state.ModalState) {
	if m == nil || m.Report == nil {
		return
	}
	act := m.Report.ConfirmAction
	m.Report.ConfirmAction = ""
	switch act {
	case "submit_gh":
		a.reportSubmitGH(ctx, m)
	case "dismiss_crash":
		a.reportDismissCrash(m)
	}
}

func (a *App) handleReportModalAction(ctx context.Context, m *state.ModalState, actionID string) {
	if m == nil || m.Report == nil {
		return
	}
	switch actionID {
	case "report:confirm_yes":
		a.executeConfirmedReportAction(ctx, m)
	case "report:confirm_no":
		m.Report.ConfirmAction = ""
	case "report:focus_title":
		m.Report.ConfirmAction = ""
		m.Report.EditingTitle = !m.Report.EditingTitle
		m.Report.TitleCursor = len(m.Report.Title)
	case "report:submit_gh":
		a.requestReportSubmitGH(m)
	case "report:browser":
		m.Report.ConfirmAction = ""
		m.Report.EditingTitle = false
		a.reportOpenBrowser(m)
	case "report:copy":
		m.Report.ConfirmAction = ""
		m.Report.EditingTitle = false
		a.reportCopyBundle(m)
	case "report:edit":
		m.Report.ConfirmAction = ""
		m.Report.EditingTitle = false
		a.reportEditInEditor(m)
	case "report:troubleshoot":
		_ = a.startTroubleshootFromReport(ctx, m, "")
	case "report:agent_launch":
		a.launchSelectedTroubleshootAgent(ctx, m, m.Report.AgentSelected)
	case "report:agent_cancel":
		m.Report.PickingAgent = false
	case "report:dismiss_crash":
		a.requestReportDismissCrash(m)
	case "report:close":
		a.state.Modal = nil
	}
}

func (a *App) copyReportText(text string) error {
	if a.reportCopyFn != nil {
		a.reportCopyFn(text)
		return nil
	}
	return ui.CopyToClipboard(text)
}

func (a *App) reportCopyBundle(m *state.ModalState) {
	r := m.Report
	if r == nil {
		return
	}
	if err := a.copyReportText(r.Markdown); err != nil {
		a.reportRuntimeError("clipboard", "Clipboard copy failed: "+err.Error(), err, 4*time.Second)
		return
	}
	a.state.SetToast("Copied sanitized diagnostic bundle to clipboard", false, 3500*time.Millisecond)
}

func (a *App) reportOpenBrowser(m *state.ModalState) {
	r := m.Report
	if r == nil {
		return
	}
	bundle := diag.ReportBundle{
		Title:    r.Title,
		Versions: r.Versions,
		Env:      r.Env,
		Markdown: r.Markdown,
	}
	issueURL, needClip := diag.BuildGitHubIssueURL(bundle)
	var clipErr error
	if needClip {
		clipErr = a.copyReportText(r.Markdown)
	}
	if err := a.openExternalURL(issueURL, "Open browser failed"); err != nil {
		r.Error = err.Error()
		a.reportRuntimeError("opener", "Open browser failed: "+err.Error(), err, 4*time.Second)
		return
	}
	if needClip {
		if clipErr != nil {
			a.reportRuntimeError("clipboard", "Opened GitHub issue form (clipboard fallback failed: "+clipErr.Error()+")", clipErr, 5*time.Second)
		} else {
			a.state.SetToast("Opened GitHub issue form (full bundle copied to clipboard — paste in Extra)", false, 5*time.Second)
		}
	} else {
		a.state.SetToast("Opened GitHub issue form in browser", false, 3500*time.Millisecond)
	}
}

func (a *App) reportSubmitGH(_ context.Context, m *state.ModalState) {
	r := m.Report
	if r == nil || r.Submitting {
		return
	}
	r.Submitting = true
	r.Error = ""
	r.CreatedURL = ""
	a.markDirty()

	title := r.Title
	body := r.Markdown
	hadCrash := r.HasCrash
	submitFn := a.ghSubmitFn
	if submitFn == nil {
		submitFn = func(c context.Context, t, b string) (string, error) {
			return diag.SubmitViaGH(c, t, b, diag.GHSubmitOptions{})
		}
	}
	a.safeGo("report-submit-gh", func() {
		issueURL, err := submitFn(a.bgCtx(), title, body)
		var validatedURL string
		if err == nil {
			validatedURL, err = diag.ValidateGitHubIssueURL(issueURL)
			if err == nil {
				_, err = validateOpenURL(validatedURL)
			}
		}
		if err == nil && hadCrash && a.diag != nil {
			_ = a.diag.ClearPendingCrash()
		}
		a.post(func() {
			modalOpen := a.state.Modal == m && m.Report == r
			if modalOpen {
				r.Submitting = false
			}
			if err != nil {
				scrubbed := diag.Scrub(err.Error())
				if modalOpen {
					r.Error = scrubbed
				}
				a.reportRuntimeError("report", "Submit via gh failed: "+scrubbed, nil, 5*time.Second)
				a.markDirty()
				return
			}
			if modalOpen {
				r.CreatedURL = validatedURL
				r.Error = ""
				if hadCrash {
					r.HasCrash = false
				}
			}
			a.state.SetToast("Issue created: "+validatedURL, false, 6*time.Second)
			a.markDirty()
		})
	})
}

func (a *App) reportDismissCrash(m *state.ModalState) {
	r := m.Report
	if r == nil {
		return
	}
	if a.diag != nil {
		if err := a.diag.ClearPendingCrash(); err != nil {
			r.Error = diag.Scrub(err.Error())
			a.reportRuntimeError("report", "Dismiss crash failed: "+r.Error, nil, 4*time.Second)
			return
		}
	}
	r.HasCrash = false
	r.CrashTime = ""
	a.state.SetToast("Dismissed pending crash log", false, 3*time.Second)
	a.state.Modal = nil
}

func (a *App) reportEditInEditor(m *state.ModalState) {
	r := m.Report
	if r == nil {
		return
	}
	tmpDir, err := os.MkdirTemp("", "ship-report-edit-*")
	if err != nil {
		r.Error = "temp dir error: " + err.Error()
		a.state.SetToast(r.Error, true, 3500*time.Millisecond)
		return
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	root, err := os.OpenRoot(tmpDir)
	if err != nil {
		r.Error = "temp root error: " + err.Error()
		a.state.SetToast(r.Error, true, 3500*time.Millisecond)
		return
	}
	defer func() { _ = root.Close() }()

	const editName = "report.md"
	wf, err := root.OpenFile(editName, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		r.Error = "temp file error: " + err.Error()
		a.state.SetToast(r.Error, true, 3500*time.Millisecond)
		return
	}
	if _, err := wf.WriteString(r.Markdown); err != nil {
		_ = wf.Close()
		r.Error = "temp file write error: " + err.Error()
		a.state.SetToast(r.Error, true, 3500*time.Millisecond)
		return
	}
	if err := wf.Close(); err != nil {
		r.Error = "temp file close error: " + err.Error()
		a.state.SetToast(r.Error, true, 3500*time.Millisecond)
		return
	}
	path := filepath.Join(tmpDir, editName)

	var runErr error
	if a.reportEditorFn != nil {
		runErr = a.reportEditorFn(path)
	} else {
		editor := strings.TrimSpace(a.cfg.Editor)
		if editor == "" {
			editor = strings.TrimSpace(os.Getenv("VISUAL"))
		}
		if editor == "" {
			editor = strings.TrimSpace(os.Getenv("EDITOR"))
		}
		parts := splitEditorCommand(editor)

		a.cancelPaneMouseCapture()
		if err := a.screen.Suspend(); err != nil {
			r.Error = "suspend error: " + err.Error()
			a.reportRuntimeError("editor", r.Error, err, 3500*time.Millisecond)
			return
		}
		argv := buildEditorArgv(parts, path, 0)
		// #nosec G204,G702 -- launches user-configured $EDITOR directly without shell interpolation
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		runErr = cmd.Run()
		_ = a.screen.Resume()
		a.mouseMotionEnabled = false
		a.mouseCapBtn = -1
		a.mouseCapPane = 0
		a.mouseCapSwallow = false
		a.mouseHoverPane = 0
		a.rehydrateGraphicsAfterResume()
		if a.cfg.Mouse {
			a.screen.EnableMouse(tcell.MouseButtonEvents | tcell.MouseDragEvents)
		}
		a.screen.EnablePaste()
		a.screen.EnableFocus()
		a.screen.Sync()
		a.refreshGitOnFocusOrResume(a.bgCtx())
	}

	if runErr != nil {
		r.Error = "editor exited with error: " + diag.Scrub(runErr.Error())
		a.state.SetToast(r.Error, true, 4*time.Second)
		return
	}

	// Read back edited bundle through confined os.Root, bounded to maxEditedReportBytes (64 KiB).
	f, err := root.Open(editName)
	if err != nil {
		r.Error = "read edited report failed: " + err.Error()
		a.state.SetToast(r.Error, true, 3500*time.Millisecond)
		return
	}
	if fi, sErr := f.Stat(); sErr != nil || !fi.Mode().IsRegular() {
		_ = f.Close()
		r.Error = "read edited report failed: not a regular file"
		a.state.SetToast(r.Error, true, 3500*time.Millisecond)
		return
	}
	data, rErr := io.ReadAll(io.LimitReader(f, maxEditedReportBytes))
	_ = f.Close()
	if rErr != nil {
		r.Error = "read edited report failed: " + rErr.Error()
		a.state.SetToast(r.Error, true, 3500*time.Millisecond)
		return
	}
	edited := strings.TrimSpace(string(data))
	if edited == "" {
		a.state.SetToast("Editor returned empty report — kept previous bundle", true, 3500*time.Millisecond)
		return
	}
	r.Markdown = edited
	r.Lines = strings.Split(edited, "\n")
	r.Error = ""
	m.Scroll = 0
	a.state.SetToast("Updated report bundle from editor", false, 3*time.Second)
}
