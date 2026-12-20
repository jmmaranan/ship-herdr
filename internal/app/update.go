package app

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/ui"
	"github.com/jmmaranan/ship-herdr/internal/update"
)

const (
	defaultUpdateCheckInterval = 1 * time.Hour
	updateIdlePopupDelay       = 30 * time.Second
)

func (a *App) effectiveUpdateCheckInterval() time.Duration {
	if a.updateCheckInterval > 0 {
		return a.updateCheckInterval
	}
	return defaultUpdateCheckInterval
}

func (a *App) canAutoCheckUpdates() bool {
	if !a.cfg.CheckUpdates || strings.TrimSpace(a.state.ShipVersion) == "" {
		return false
	}
	if strings.TrimSpace(os.Getenv("SHIP_NO_UPDATE_CHECK")) == "1" {
		return false
	}
	return true
}

// startBackgroundUpdateCheck schedules a non-blocking update check at startup when enabled.
// It is a no-op when ShipVersion is empty (e.g. unit/integration tests unless explicitly configured),
// check_updates is disabled in config, or SHIP_NO_UPDATE_CHECK=1 is set.
func (a *App) startBackgroundUpdateCheck(ctx context.Context) {
	if !a.canAutoCheckUpdates() {
		return
	}
	a.checkForUpdates(ctx, false, false)
}

// maybeBackgroundUpdateCheck runs a periodic or focus-regain update check when enabled.
// When onFocus is true, it only fires after at least one wall-clock check interval has elapsed
// (handling laptop suspend/wake where monotonic tickers pause).
func (a *App) maybeBackgroundUpdateCheck(ctx context.Context, onFocus bool) {
	if !a.canAutoCheckUpdates() || a.state.UpdateChecking {
		return
	}
	if onFocus && !a.lastUpdateCheckAt.IsZero() {
		elapsed := time.Now().Round(0).Sub(a.lastUpdateCheckAt.Round(0))
		if elapsed < a.effectiveUpdateCheckInterval() {
			return
		}
	}
	a.checkForUpdates(ctx, false, false)
}

func (a *App) effectiveUpdateCachePath() string {
	if a.updateCachePath != "" {
		return a.updateCachePath
	}
	return update.DefaultCachePath()
}

// checkForUpdates runs an async GitHub Releases check and updates AppState.Update.
// When manual is true (e.g. triggered from Command Palette), it bypasses cache and opens the modal.
// When manual is false (startup or periodic check), it pops up the Update Available modal once per
// newer version when no other modal is open and the user isn't actively typing; otherwise it lights
// up the status bar indicator and shows a non-intrusive toast.
func (a *App) checkForUpdates(ctx context.Context, force, manual bool) {
	if a.state.UpdateChecking {
		if manual {
			a.openUpdateModal()
		}
		return
	}
	a.state.UpdateChecking = true
	a.lastUpdateCheckAt = time.Now()
	if manual {
		a.openUpdateModal()
	}
	curVer := a.state.ShipVersion
	cachePath := a.effectiveUpdateCachePath()
	checkFn := a.updateCheckFn
	if checkFn == nil {
		checkFn = update.Check
	}

	a.safeGo("update-check", func() {
		res, err := checkFn(ctx, update.CheckOptions{
			CurrentVersion: curVer,
			CachePath:      cachePath,
			Force:          force,
		})
		a.post(func() {
			a.state.UpdateChecking = false
			if err != nil {
				if manual {
					a.state.Update = &state.UpdateNotice{
						CurrentVersion: update.NormalizeVersion(curVer),
						Error:          err.Error(),
					}
					if a.state.Modal == nil || a.state.Modal.Kind == state.ModalUpdate {
						a.openUpdateModal()
					}
				}
				a.markDirty()
				return
			}
			if res == nil {
				a.markDirty()
				return
			}
			notice := &state.UpdateNotice{
				CurrentVersion:   res.CurrentVersion,
				LatestVersion:    res.LatestVersion,
				LatestTag:        res.LatestTag,
				ReleaseURL:       res.ReleaseURL,
				InstallMethod:    res.Install.Label,
				InstallMethodKey: string(res.Install.Method),
				ExecPath:         res.Install.ExecPath,
				UpdateCommand:    res.Install.Command,
				CanRunInTab:      res.Install.CanRunInTab,
				HasUpdate:        res.HasUpdate,
				Skipped:          res.Skipped && !manual,
			}
			a.state.Update = notice

			if manual {
				a.openUpdateModal()
				a.markDirty()
				return
			}

			// Automatic check: notify once per release version. Auto-open the popup on startup
			// or when idle; if the user is actively typing, show a toast without stealing focus.
			if notice.HasUpdate && !notice.Skipped && a.updatePopupShownVer != notice.LatestVersion {
				a.updatePopupShownVer = notice.LatestVersion
				idleForPopup := a.lastInputAt.IsZero() || time.Since(a.lastInputAt) >= updateIdlePopupDelay
				if a.state.Modal == nil && a.state.Mode == state.ModeNormal && idleForPopup {
					a.openUpdateModal()
				} else {
					a.state.SetToast(fmt.Sprintf("Update available: ship v%s (click ↑%s)", notice.LatestVersion, notice.LatestVersion), false, 4500*time.Millisecond)
				}
			}
			a.markDirty()
		})
	})
}

func (a *App) openUpdateModal() {
	a.state.Modal = &state.ModalState{
		Kind:  state.ModalUpdate,
		Title: "Software Update",
	}
}

func (a *App) handleUpdateModalKey(ctx context.Context, ev *tcell.EventKey) {
	u := a.state.Update
	switch ev.Key() {
	case tcell.KeyEscape, tcell.KeyCtrlL:
		a.handleUpdateModalAction(ctx, "update:later")
	case tcell.KeyEnter:
		if u != nil && u.HasUpdate && u.CanRunInTab {
			a.handleUpdateModalAction(ctx, "update:run")
		} else {
			a.handleUpdateModalAction(ctx, "update:later")
		}
	case tcell.KeyCtrlR:
		if u != nil && u.HasUpdate && u.CanRunInTab {
			a.handleUpdateModalAction(ctx, "update:run")
		} else if u == nil || !u.HasUpdate {
			a.handleUpdateModalAction(ctx, "update:recheck")
		}
	case tcell.KeyCtrlC:
		if u != nil && u.HasUpdate {
			a.handleUpdateModalAction(ctx, "update:copy")
		}
	case tcell.KeyCtrlS:
		if u != nil && u.HasUpdate {
			a.handleUpdateModalAction(ctx, "update:skip")
		}
	case tcell.KeyRune:
		switch ev.Rune() {
		case 'q', 'l':
			a.handleUpdateModalAction(ctx, "update:later")
		case 'u':
			if u != nil && u.HasUpdate && u.CanRunInTab {
				a.handleUpdateModalAction(ctx, "update:run")
			}
		case 'c':
			if u != nil && u.HasUpdate {
				a.handleUpdateModalAction(ctx, "update:copy")
			}
		case 'o':
			if u != nil && u.ReleaseURL != "" {
				a.handleUpdateModalAction(ctx, "update:notes")
			}
		case 's':
			if u != nil && u.HasUpdate {
				a.handleUpdateModalAction(ctx, "update:skip")
			}
		case 'r':
			if u == nil || !u.HasUpdate {
				a.handleUpdateModalAction(ctx, "update:recheck")
			}
		}
	}
}

func (a *App) handleUpdateModalAction(ctx context.Context, actionID string) {
	u := a.state.Update
	switch actionID {
	case "update:later":
		if u != nil {
			u.Dismissed = true
		}
		a.state.Modal = nil
	case "update:recheck":
		a.checkForUpdates(ctx, true, true)
	case "update:copy":
		if u == nil || strings.TrimSpace(u.UpdateCommand) == "" {
			return
		}
		cmdText := u.UpdateCommand
		a.state.SetToast("Copied upgrade command", false, 2200*time.Millisecond)
		go func() {
			if err := ui.CopyToClipboard(cmdText); err != nil {
				a.post(func() {
					a.reportRuntimeError("clipboard", "Copy failed: "+err.Error(), err, 3*time.Second)
					a.markDirty()
				})
			}
		}()
	case "update:notes":
		if u == nil || strings.TrimSpace(u.ReleaseURL) == "" {
			return
		}
		cleanURL, err := validateOpenURL(u.ReleaseURL)
		if err != nil {
			a.reportRuntimeError("opener", "Open URL failed: "+err.Error(), err, 3*time.Second)
			return
		}
		if err := a.openExternalURL(cleanURL, "Open URL failed"); err != nil {
			a.reportRuntimeError("opener", "Open URL failed: "+err.Error(), err, 3*time.Second)
		} else {
			a.state.SetToast("Opened release notes for v"+u.LatestVersion, false, 2200*time.Millisecond)
		}
	case "update:skip":
		if u != nil && u.LatestVersion != "" {
			u.Skipped = true
			u.Dismissed = true
			_ = update.SaveSkippedVersion(a.effectiveUpdateCachePath(), u.LatestVersion)
			a.state.SetToast("Skipped update v"+u.LatestVersion, false, 2200*time.Millisecond)
		}
		a.state.Modal = nil
	case "update:run":
		if u == nil || !u.HasUpdate || !u.CanRunInTab || strings.TrimSpace(u.UpdateCommand) == "" {
			return
		}
		a.state.Modal = nil
		a.runUpdateCommandInTab(ctx, u)
	}
}

func (a *App) runUpdateCommandInTab(ctx context.Context, u *state.UpdateNotice) {
	ws := a.state.CurrentWorkspace()
	if ws == nil {
		a.state.SetToast("No active workspace to run update", true, 2500*time.Millisecond)
		return
	}
	// Self-update upgrades the local `ship` binary, so always execute locally even
	// if the currently focused workspace is on a remote SSH machine.
	targetWSIdx := a.state.ActiveWorkspace
	targetWS := ws
	localCwd := ws.Cwd
	createLocalWS := false
	if ws.Machine != "" {
		localCwd = a.opts.InitialCwd
		if localCwd == "" {
			if home, herr := os.UserHomeDir(); herr == nil {
				localCwd = home
			}
		}
		foundLocal := false
		for i, candidate := range a.state.Workspaces {
			if candidate != nil && candidate.Machine == "" {
				targetWSIdx = i
				targetWS = candidate
				if candidate.Cwd != "" {
					localCwd = candidate.Cwd
				}
				foundLocal = true
				break
			}
		}
		if !foundLocal {
			createLocalWS = true
		}
	}
	spaceID := ""
	if createLocalWS {
		spaceID = a.state.NewSharedSpaceID("")
	} else if targetWS != nil {
		if targetWS.SourceSpaceID == "" {
			targetWS.SourceSpaceID = a.state.NewSharedSpaceID("")
		}
		spaceID = targetWS.SourceSpaceID
	}
	w, h := a.screen.Size()
	cols, rows := a.defaultPaneSize(w, h)
	tabID := a.state.NewSharedTabID("")
	// Pass LatestVersion via positional arg $1 rather than interpolating into the shell string.
	script := fmt.Sprintf("%s && printf '\\nUpdate complete! Detach (ctrl+b q) and run ship to launch v%%s.\\n' \"$1\"; exec \"${SHELL:-/bin/sh}\" -i", u.UpdateCommand)
	argv := []string{"/bin/sh", "-c", script, "ship-update", u.LatestVersion}
	t, err := a.spawnTerminalFor(ctx, localCwd, "", spaceID, tabID, argv, "", cols, rows)
	if err != nil {
		a.reportRuntimeError("update", "Update tab failed: "+err.Error(), err, 3500*time.Millisecond)
		return
	}
	if createLocalWS {
		newWS, tab, _ := a.state.AddWorkspace("Local", localCwd, "", t.Address)
		if newWS != nil {
			newWS.SourceSpaceID = spaceID
		}
		if tab != nil {
			tab.Name = "Update v" + u.LatestVersion
			tab.CustomName = true
			tab.SourceTabID = tabID
		}
	} else {
		if targetWSIdx != a.state.ActiveWorkspace {
			a.state.SwitchWorkspace(targetWSIdx)
		}
		tab, _ := a.state.AddTab(targetWSIdx, "Update v"+u.LatestVersion, t.Address)
		if tab != nil {
			tab.SourceTabID = tabID
		}
	}
	a.state.Mode = state.ModeNormal
	a.syncWhereLabels()
	a.recomputeAndSync(ctx)
	a.state.SetToast("Running update in new tab…", false, 2500*time.Millisecond)
}
