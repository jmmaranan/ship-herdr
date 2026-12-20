package app

import (
	"errors"
	"strings"
	"time"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/programs"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

func (a *App) rebuildKeymap() {
	km, diags := config.BuildKeymap(a.cfg.Keys)
	a.keymap = km
	if len(diags) > 0 {
		a.state.ConfigDiagnostic = strings.Join(diags, "; ")
	} else {
		a.state.ConfigDiagnostic = ""
	}
}

func (a *App) currentDisplayFacts() hc.Display {
	a.runtimesMu.RLock()
	d := cloneDisplay(a.displayFacts)
	a.runtimesMu.RUnlock()
	return d
}

// refreshHostDisplayForTerminalTheme updates hostDisplay from Omarchy when running
// on theme="terminal" and Omarchy's active theme has changed since hostDisplay was
// last probed/refreshed (or if startup probing produced no host colors).
func (a *App) refreshHostDisplayForTerminalTheme() {
	if a.cfg.Theme != "terminal" {
		return
	}
	sig := config.OmarchyThemeSignature()
	if sig == "" {
		return
	}
	if sig == a.hostDisplayOmarchySig && (a.hostDisplay.Fg != nil || a.hostDisplay.Bg != nil) {
		return
	}
	if omPal, _, ok := config.LoadOmarchyPalette(); ok {
		omPal = config.ApplyFocusColor(omPal, "theme")
		a.hostDisplay = DisplayFactsForPalette(omPal, hc.Display{Cell: a.hostDisplay.Cell})
		a.hostDisplayOmarchySig = sig
	}
}

// syncDisplayFacts recomputes effective Display facts from the active palette/host display
// and sends herdr-core FACTS frames to every attached pane stream whose facts changed,
// allowing herdr-core to emit authoritative DEC mode 2031 (CSI ?997;1|2n) notifications.
func (a *App) syncDisplayFacts() {
	a.refreshHostDisplayForTerminalTheme()
	facts := DisplayFactsForPalette(a.palette, a.hostDisplay)
	type factsTarget struct {
		rt     *paneRuntime
		stream *hc.Stream
	}
	var targets []factsTarget
	a.runtimesMu.Lock()
	a.displayFacts = cloneDisplay(facts)
	if !displayEmpty(facts) {
		for _, rt := range a.runtimes {
			if rt == nil || rt.stream == nil {
				continue
			}
			if !displayEqual(rt.lastDisplayFacts, facts) {
				rt.lastDisplayFacts = cloneDisplay(facts)
				targets = append(targets, factsTarget{rt: rt, stream: rt.stream})
			}
		}
	}
	a.runtimesMu.Unlock()

	for _, tg := range targets {
		s := tg.stream
		f := cloneDisplay(facts)
		tg.rt.enqueueStreamOp(func() { _ = s.SendFacts(f) })
	}
}

func (a *App) checkOmarchyThemeReload() bool {
	isDyn := config.IsDynamicOmarchyTheme(a.cfg.Theme)
	isTerm := a.cfg.Theme == "terminal" && a.omarchyThemeSig != ""
	if !isDyn && !isTerm {
		return false
	}
	sig := config.OmarchyThemeSignature()
	if sig == a.omarchyThemeSig {
		return false
	}
	a.omarchyThemeSig = sig
	if isTerm {
		a.syncDisplayFacts()
		return false
	}
	a.palette = config.PaletteForConfig(a.cfg)
	a.paneCache.Clear()
	a.syncDisplayFacts()
	if a.palette.SourceName != "" {
		a.state.SetToast("Omarchy theme: "+a.palette.SourceName, false, 2200*time.Millisecond)
	}
	return true
}

func (a *App) saveConfig() error {
	err := config.Save(a.opts.ConfigPath, a.cfg)
	if err == nil {
		a.configSig = config.FileSignature(a.opts.ConfigPath)
		a.configPendingSig = ""
	}
	return err
}

func (a *App) checkConfigAutoReload(now time.Time) bool {
	if a.state.Modal != nil && (a.state.Modal.Kind == state.ModalSettings || (a.state.Modal.Kind == state.ModalHelp && a.state.Modal.KeysDirty)) {
		return false
	}
	sig := config.FileSignature(a.opts.ConfigPath)
	if sig == a.configSig {
		a.configPendingSig = ""
		return false
	}
	if sig != a.configPendingSig {
		a.configPendingSig = sig
		a.configChangedAt = now
		return false
	}
	if now.Sub(a.configChangedAt) < 400*time.Millisecond {
		return false
	}
	return a.reloadConfigFromDisk(true)
}

func (a *App) reloadConfig() {
	a.reloadConfigFromDisk(false)
}

func (a *App) reloadConfigFromDisk(auto bool) bool {
	cfg, km, diags := config.Load(a.opts.ConfigPath)
	a.configSig = config.FileSignature(a.opts.ConfigPath)
	a.configPendingSig = ""
	if auto {
		for _, d := range diags {
			if strings.Contains(d, "parse config ") {
				a.state.ConfigDiagnostic = strings.Join(diags, "; ")
				if a.state.ConfigDiagnostic != a.lastLoggedConfigErr {
					a.lastLoggedConfigErr = a.state.ConfigDiagnostic
					a.logDiagError("config", "config reload skipped due to parse error", errors.New(a.state.ConfigDiagnostic))
				}
				a.state.SetToast("Config reload skipped (parse error)", true, 3*time.Second)
				return true
			}
		}
	}
	a.lastLoggedConfigErr = ""
	programs.ApplyOverrides(cfg.ProgramOverrides())
	if a.opts.ThemeOverride != "" {
		cfg.Theme = a.opts.ThemeOverride
	}
	if lm := normalizeLayoutOverride(a.opts.LayoutOverride); lm != "" {
		cfg.LayoutMode = lm
	}
	a.cfg = cfg
	a.keymap = km
	a.palette = config.PaletteForConfig(cfg)
	a.omarchyThemeSig = config.OmarchyThemeSignature()
	a.paneCache.Clear()
	a.applyGraphicsConfigChange()
	a.syncDisplayFacts()
	a.state.LayoutMode = cfg.LayoutMode
	a.state.SidebarVisible = cfg.SidebarVisible
	a.state.SidebarWidth = cfg.SidebarWidth
	a.state.SidebarSplitRatio = cfg.SidebarSplitRatio
	a.state.SidebarGroupBy = cfg.SidebarGroupBy
	a.state.SidebarSortBy = cfg.SidebarSortBy
	a.state.SidebarSortDir = cfg.SidebarSortDir
	a.state.SidebarAttentionOnly = cfg.SidebarAttentionOnly
	a.state.TabBarVisible = cfg.ShowTabBar
	a.state.StatusBarVisible = cfg.ShowStatusBar
	if len(diags) > 0 {
		a.state.ConfigDiagnostic = strings.Join(diags, "; ")
		a.state.SetToast("Config reloaded with warnings", true, 3*time.Second)
	} else {
		a.state.ConfigDiagnostic = ""
		a.state.SetToast("Config reloaded", false, 2*time.Second)
	}
	return true
}
