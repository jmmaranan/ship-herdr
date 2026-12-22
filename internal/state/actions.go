package state

import (
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/control"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/programs"
)

// AddWorkspace creates a new workspace with one auto-named tab and one pane bound to termAddr.
func (s *AppState) AddWorkspace(name, cwd, machine, termAddr string) (*Workspace, *Tab, *Pane) {
	return s.AddWorkspaceWithFocus(name, cwd, machine, termAddr, true)
}

// AddWorkspaceWithFocus creates a new workspace, optionally leaving active focus unchanged.
func (s *AppState) AddWorkspaceWithFocus(name, cwd, machine, termAddr string, focus bool) (*Workspace, *Tab, *Pane) {
	if name == "" {
		if cwd != "" {
			name = filepath.Base(cwd)
		}
		if name == "" || name == "." || name == "/" {
			if machine != "" {
				name = MaskTargetIP(machine)
			} else {
				name = "workspace"
			}
		}
	}
	tl, paneID := layout.NewTileLayout()
	pane := &Pane{
		ID:           paneID,
		TerminalAddr: termAddr,
		LastKnownCwd: cwd,
	}
	tab := &Tab{
		ID:          s.nextID("tab"),
		Name:        "",
		CustomName:  false,
		SourceTabID: s.newSharedID("ship-tb", machine),
		Layout:      tl,
		Panes:       map[layout.PaneID]*Pane{paneID: pane},
	}
	ws := &Workspace{
		ID:            s.nextID("ws"),
		Name:          name,
		Cwd:           cwd,
		Machine:       machine,
		SourceSpaceID: s.newSharedID("ship-sp", machine),
		Tabs:          []*Tab{tab},
		ActiveTab:     0,
	}
	hadWS := len(s.Workspaces) > 0
	if focus || !hadWS {
		s.recordLastFocused()
	}
	s.Workspaces = append(s.Workspaces, ws)
	if focus || !hadWS {
		s.ActiveWorkspace = len(s.Workspaces) - 1
		s.SelectedWorkspace = s.ActiveWorkspace
	}
	s.StateDirty = true
	return ws, tab, pane
}

// AddTab adds a new tab to workspace wsIdx with a single pane bound to termAddr.
// Passing an empty name creates a dynamic tab whose label inherits from its running program/agent.
func (s *AppState) AddTab(wsIdx int, name, termAddr string) (*Tab, *Pane) {
	return s.AddTabWithFocus(wsIdx, name, termAddr, true)
}

// AddTabWithFocus adds a new tab to workspace wsIdx, optionally leaving focus unchanged.
func (s *AppState) AddTabWithFocus(wsIdx int, name, termAddr string, focus bool) (*Tab, *Pane) {
	if wsIdx < 0 || wsIdx >= len(s.Workspaces) {
		return nil, nil
	}
	ws := s.Workspaces[wsIdx]
	trimmed := strings.TrimSpace(name)
	tl, paneID := layout.NewTileLayout()
	pane := &Pane{
		ID:           paneID,
		TerminalAddr: termAddr,
		LastKnownCwd: ws.Cwd,
	}
	tab := &Tab{
		ID:          s.nextID("tab"),
		Name:        trimmed,
		CustomName:  trimmed != "",
		SourceTabID: s.newSharedID("ship-tb", ws.Machine),
		Layout:      tl,
		Panes:       map[layout.PaneID]*Pane{paneID: pane},
	}
	if focus {
		s.recordLastFocused()
	}
	ws.Tabs = append(ws.Tabs, tab)
	if focus {
		ws.ActiveTab = len(ws.Tabs) - 1
		ws.TabScrollManual = false
		s.ActiveWorkspace = wsIdx
		s.SelectedWorkspace = wsIdx
	}
	s.StateDirty = true
	return tab, pane
}

// RenameWorkspace explicitly sets a workspace's name and marks it as locally renamed so stale
// herdr-app doc syncs do not overwrite it.
func (s *AppState) RenameWorkspace(wsIdx int, name string) bool {
	if wsIdx < 0 || wsIdx >= len(s.Workspaces) {
		return false
	}
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return false
	}
	ws := s.Workspaces[wsIdx]
	ws.Name = trimmed
	ws.LocalNameOverride = true
	s.StateDirty = true
	return true
}

// RenameTab explicitly sets (or clears when empty) a tab's custom name and marks it as locally
// renamed so stale herdr-app doc syncs do not revert it.
func (s *AppState) RenameTab(wsIdx, tabIdx int, name string) bool {
	if wsIdx < 0 || wsIdx >= len(s.Workspaces) {
		return false
	}
	ws := s.Workspaces[wsIdx]
	if tabIdx < 0 || tabIdx >= len(ws.Tabs) {
		return false
	}
	trimmed := strings.TrimSpace(name)
	ws.Tabs[tabIdx].Name = trimmed
	ws.Tabs[tabIdx].CustomName = trimmed != ""
	ws.Tabs[tabIdx].LocalNameOverride = true
	s.StateDirty = true
	return true
}

// TabLeadPane picks the lead pane for tab display: prefers an agent pane, else the focused/first pane.
func (s *AppState) TabLeadPane(tab *Tab) (*Pane, *hc.Terminal, programs.Info) {
	if tab == nil || tab.Layout == nil {
		return nil, nil, programs.Resolve(nil)
	}
	ids := tab.Layout.PaneIDs()
	// 1. Prefer the first pane running an AI agent.
	for _, pid := range ids {
		p := tab.Panes[pid]
		if p == nil || p.IsWidget() || p.TerminalAddr == "" {
			continue
		}
		t := s.Terminals[p.TerminalAddr]
		prog := programs.Resolve(t)
		if prog.IsAgent {
			return p, t, prog
		}
	}
	// 2. Otherwise use the focused pane (or first pane).
	if p := tab.Panes[tab.Layout.Focus]; p != nil {
		if p.IsWidget() {
			return p, nil, programs.Info{}
		}
		t := s.Terminals[p.TerminalAddr]
		return p, t, programs.Resolve(t)
	}
	for _, pid := range ids {
		if p := tab.Panes[pid]; p != nil {
			if p.IsWidget() {
				return p, nil, programs.Info{}
			}
			t := s.Terminals[p.TerminalAddr]
			return p, t, programs.Resolve(t)
		}
	}
	return nil, nil, programs.Resolve(nil)
}

// TerminalCustomName returns the explicit user-chosen name for a terminal/agent, preferring
// the pane's local CustomName and falling back to the `ship.name` label persisted in herdr-core.
func TerminalCustomName(t *hc.Terminal, pane *Pane) string {
	if pane != nil && strings.TrimSpace(pane.CustomName) != "" {
		return strings.TrimSpace(pane.CustomName)
	}
	if t != nil && t.Labels != nil {
		if lb := strings.TrimSpace(t.Labels["ship.name"]); lb != "" {
			return lb
		}
	}
	return ""
}

// folderBaseName returns the last path segment of a directory path (or "/" for root, "" if empty).
func folderBaseName(cwd string) string {
	c := strings.TrimSpace(cwd)
	if c == "" {
		return ""
	}
	c = strings.TrimRight(c, "/\\")
	if c == "" {
		return "/"
	}
	if idx := strings.LastIndexAny(c, "/\\"); idx >= 0 {
		return c[idx+1:]
	}
	return c
}

// TabDisplayName resolves a tab's visible label, matching herdr-app's inheritance rules:
// explicit custom names stick, while auto-named tabs (or tabs named after their program)
// dynamically inherit their lead agent's cleaned live title, program/agent name, or folder basename for plain shells.
func (s *AppState) TabDisplayName(tab *Tab) string {
	if tab == nil {
		return "Terminal"
	}
	lead, term, prog := s.TabLeadPane(tab)
	custom := tab.CustomName && strings.TrimSpace(tab.Name) != ""

	base := tab.Name
	if !custom {
		switch {
		case lead != nil && lead.IsWidget():
			if strings.TrimSpace(lead.CustomName) != "" {
				base = strings.TrimSpace(lead.CustomName)
			} else {
				base = WidgetTitle(lead.Widget)
			}
		case TerminalCustomName(term, lead) != "":
			base = TerminalCustomName(term, lead)
		case term != nil && term.Name != nil && *term.Name != "":
			base = *term.Name
		case !prog.IsShell && term != nil && term.Template != nil && *term.Template != "":
			base = *term.Template
		case prog.IsShell:
			cwd := ""
			if term != nil {
				cwd = term.EffectiveCwd()
			}
			if cwd == "" && lead != nil {
				cwd = lead.LastKnownCwd
			}
			if dir := folderBaseName(cwd); dir != "" {
				base = dir
			} else if prog.Name != "" {
				base = prog.Name
			} else {
				base = "Terminal"
			}
		case prog.Name != "":
			base = prog.Name
		default:
			base = "Terminal"
		}
	}

	if term != nil {
		if live, ok := programs.IsTellingTitle(term.Title, term.Address, prog); ok {
			live = MaskTargetIP(live)
			if prog.IsAgent && (!custom || strings.EqualFold(tab.Name, prog.Name)) {
				return live
			}
			if !custom && !prog.IsShell {
				return live
			}
		}
	}
	if base == "" {
		return "Terminal"
	}
	return MaskTargetIP(base)
}

// TabWhereName formats a tab's label for herdr-core's `where` label, matching herdr-app's
// Model::tab_name convention (explicit custom name, else 1-based tab index) so both clients agree.
func TabWhereName(ws *Workspace, tabIdx int) string {
	if ws == nil || tabIdx < 0 || tabIdx >= len(ws.Tabs) {
		return "1"
	}
	tab := ws.Tabs[tabIdx]
	if tab != nil && tab.CustomName && strings.TrimSpace(tab.Name) != "" {
		return strings.TrimSpace(tab.Name)
	}
	return strconv.Itoa(tabIdx + 1)
}

// WhereLabelForTab returns "<workspace> / <tab>" for herdr-core's `where` terminal label.
func WhereLabelForTab(ws *Workspace, tabIdx int) string {
	if ws == nil {
		return ""
	}
	return ws.Name + " / " + TabWhereName(ws, tabIdx)
}

// ParseSeenTurn parses `labels["herdr.seen"]` as a uint64 turn number.
// Per herdr-app/docs/labels.md, a missing label is NOT 0 and returns ok=false.
func ParseSeenTurn(t *hc.Terminal) (uint64, bool) {
	if t == nil || t.Labels == nil {
		return 0, false
	}
	raw := strings.TrimSpace(t.Labels["herdr.seen"])
	if raw == "" {
		return 0, false
	}
	v, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// ParseSnoozeLabel inspects `ship.snooze_until` on terminal t.
// Blocked and error statuses always auto-unsnooze (never return snoozed=true).
// Supported formats: "15m:<unix>", "1h:<unix>", "<unix>", or "change:<status>".
func ParseSnoozeLabel(t *hc.Terminal, curStatus string, now time.Time) (snoozed bool, untilUnix int64, mode string) {
	if t == nil || t.Labels == nil {
		return false, 0, ""
	}
	if curStatus == "blocked" || curStatus == "error" {
		return false, 0, ""
	}
	raw := strings.TrimSpace(t.Labels["ship.snooze_until"])
	if raw == "" {
		return false, 0, ""
	}
	if strings.HasPrefix(raw, "change:") {
		prev := strings.TrimSpace(strings.TrimPrefix(raw, "change:"))
		if curStatus == prev {
			return true, 0, "change"
		}
		return false, 0, ""
	}
	mode = "until"
	tsStr := raw
	if strings.HasPrefix(raw, "15m:") {
		mode = "15m"
		tsStr = strings.TrimPrefix(raw, "15m:")
	} else if strings.HasPrefix(raw, "1h:") {
		mode = "1h"
		tsStr = strings.TrimPrefix(raw, "1h:")
	}
	ts, err := strconv.ParseInt(strings.TrimSpace(tsStr), 10, 64)
	if err != nil || ts <= now.Unix() {
		return false, 0, ""
	}
	return true, ts, mode
}

// IsTerminalSettled reports whether terminal t is settled into the shelf via `ship.settled`.
// Active working, blocked, or error terminals are never treated as settled.
func IsTerminalSettled(t *hc.Terminal, curStatus string) bool {
	if t == nil || t.Labels == nil {
		return false
	}
	if curStatus == "working" || curStatus == "blocked" || curStatus == "error" {
		return false
	}
	return strings.TrimSpace(t.Labels["ship.settled"]) != ""
}

// IsTerminalPinned reports whether the terminal carries a non-empty `herdr.pinned` label.
func IsTerminalPinned(t *hc.Terminal) bool {
	if t == nil || t.Labels == nil {
		return false
	}
	return strings.TrimSpace(t.Labels["herdr.pinned"]) != ""
}

// SanitizeStatusMsg strips common inline markdown markup and collapses whitespace so sidebar
// and `ship ls` status snippets stay clean and readable.
func SanitizeStatusMsg(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// Keep only the first non-empty line so multi-line snippets don't bleed markdown headers.
	if nl := strings.IndexAny(s, "\r\n"); nl >= 0 {
		s = strings.TrimSpace(s[:nl])
	}
	// Strip leading markdown heading / bullet prefixes.
	for {
		trimmed := strings.TrimLeft(s, " \t")
		switch {
		case strings.HasPrefix(trimmed, "#"):
			s = strings.TrimLeft(trimmed, "#")
			s = strings.TrimLeft(s, " \t")
		case strings.HasPrefix(trimmed, "- "):
			s = strings.TrimSpace(strings.TrimPrefix(trimmed, "- "))
		case strings.HasPrefix(trimmed, "* "):
			s = strings.TrimSpace(strings.TrimPrefix(trimmed, "* "))
		case strings.HasPrefix(trimmed, "• "):
			s = strings.TrimSpace(strings.TrimPrefix(trimmed, "• "))
		default:
			goto donePrefix
		}
	}
donePrefix:
	// Strip inline markdown emphasis and backticks (`**bold**`, `__bold__`, `` `code` ``).
	s = strings.ReplaceAll(s, "**", "")
	s = strings.ReplaceAll(s, "__", "")
	s = strings.ReplaceAll(s, "`", "")
	// Collapse internal runs of whitespace.
	s = strings.Join(strings.Fields(s), " ")
	return s
}

// EffectiveTerminalStatus resolves the user-visible status and unseen flag for a terminal,
// honoring herdr-app/docs/labels.md (`herdr.seen` vs `turn`) when present and falling back
// to local pane sequence tracking when absent.
func EffectiveTerminalStatus(t *hc.Terminal, pane *Pane) (word, kind, msg string, progress *uint8, unseen bool) {
	if t == nil {
		return "", "", "", nil, false
	}
	if t.State == "finished" {
		return "finished", "", "", nil, false
	}
	if t.IsLost() {
		return "lost", "", "recovering", nil, false
	}
	if t.Status == nil {
		return "", "", "", nil, false
	}
	rawState := t.Status.State
	kind = t.Status.Kind
	msg = SanitizeStatusMsg(t.Status.Message)
	progress = t.Status.Progress
	switch rawState {
	case "blocked", "error":
		u := pane != nil && pane.LastStatusChangeSeq > pane.SeenSeq
		return rawState, kind, msg, progress, u
	case "working":
		return "working", kind, msg, progress, false
	}
	if seenTurn, ok := ParseSeenTurn(t); ok {
		if t.Turn > seenTurn {
			return "done", kind, msg, progress, true
		}
		return "idle", kind, msg, progress, false
	}
	u := pane != nil && pane.LastStatusChangeSeq > pane.SeenSeq && rawState == "done"
	return rawState, kind, msg, progress, u
}

// TabHasPendingResume reports whether any pane in tab has an interrupted agent awaiting Layer 2 resume.
func (s *AppState) TabHasPendingResume(tab *Tab) bool {
	if tab == nil {
		return false
	}
	if tab.Layout != nil {
		for _, pid := range tab.Layout.PaneIDs() {
			if pane := tab.Panes[pid]; pane != nil && pane.PendingResume != nil {
				return true
			}
		}
		return false
	}
	for _, pane := range tab.Panes {
		if pane != nil && pane.PendingResume != nil {
			return true
		}
	}
	return false
}

// WorkspaceHasPendingResume reports whether any tab in ws has an interrupted agent awaiting Layer 2 resume.
func (s *AppState) WorkspaceHasPendingResume(ws *Workspace) bool {
	if ws == nil {
		return false
	}
	for _, tab := range ws.Tabs {
		if s.TabHasPendingResume(tab) {
			return true
		}
	}
	return false
}

// TabStatus aggregates the highest-priority OSC 7501 status and unseen marker across a tab's panes.
func (s *AppState) TabStatus(tab *Tab) (bestStatus string, unseen bool) {
	if tab == nil {
		return "", false
	}
	bestPrio := -1
	for _, pane := range tab.Panes {
		t := s.Terminals[pane.TerminalAddr]
		st, _, _, _, u := EffectiveTerminalStatus(t, pane)
		if p := StatusPriority(st); p > bestPrio && st != "" {
			bestPrio = p
			bestStatus = st
		}
		if u {
			unseen = true
		}
	}
	return bestStatus, unseen
}

// SplitFocusedPane splits the focused pane in dir and binds the new pane to termAddr.
func (s *AppState) SplitFocusedPane(dir layout.SplitDir, termAddr string) *Pane {
	ws, tab, cur := s.FocusedPane()
	if ws == nil || tab == nil || cur == nil {
		return nil
	}
	return s.SplitPaneWithFocus(s.ActiveWorkspace, ws.ActiveTab, cur.ID, dir, termAddr, true)
}

// SplitPaneWithFocus splits a specific pane in wsIdx/tabIdx in dir, optionally focusing the new pane.
func (s *AppState) SplitPaneWithFocus(wsIdx, tabIdx int, targetPane layout.PaneID, dir layout.SplitDir, termAddr string, focus bool) *Pane {
	if wsIdx < 0 || wsIdx >= len(s.Workspaces) {
		return nil
	}
	ws := s.Workspaces[wsIdx]
	if tabIdx < 0 || tabIdx >= len(ws.Tabs) {
		return nil
	}
	tab := ws.Tabs[tabIdx]
	if tab == nil || tab.Layout == nil {
		return nil
	}
	if targetPane == 0 || !tab.Layout.Contains(targetPane) {
		targetPane = tab.Layout.Focus
	}
	cur := tab.Panes[targetPane]
	if focus {
		s.recordLastFocused()
	}
	tab.Zoomed = false
	newID := tab.Layout.SplitPane(targetPane, dir, 0.5)
	if newID == 0 {
		return nil
	}
	cwd := ws.Cwd
	if cur != nil && cur.LastKnownCwd != "" {
		cwd = cur.LastKnownCwd
	}
	pane := &Pane{
		ID:           newID,
		TerminalAddr: termAddr,
		LastKnownCwd: cwd,
	}
	tab.Panes[newID] = pane
	if focus {
		s.ActiveWorkspace = wsIdx
		s.SelectedWorkspace = wsIdx
		ws.ActiveTab = tabIdx
		tab.Layout.SetFocus(newID)
		s.RecordLastTerminalFocused()
	}
	s.StateDirty = true
	return pane
}

// AddWidgetTabWithFocus adds a new tab hosting a single PaneWidget leaf to wsIdx.
func (s *AppState) AddWidgetTabWithFocus(wsIdx int, name string, widget WidgetKind, focus bool) (*Tab, *Pane) {
	if wsIdx < 0 || wsIdx >= len(s.Workspaces) {
		return nil, nil
	}
	wk, ok := ParseWidgetKind(string(widget))
	if !ok {
		return nil, nil
	}
	ws := s.Workspaces[wsIdx]
	trimmed := strings.TrimSpace(name)
	tl, paneID := layout.NewTileLayout()
	pane := &Pane{
		ID:           paneID,
		Kind:         PaneWidget,
		Widget:       wk,
		LastKnownCwd: ws.Cwd,
	}
	tab := &Tab{
		ID:          s.nextID("tab"),
		Name:        trimmed,
		CustomName:  trimmed != "",
		SourceTabID: s.newSharedID("ship-tb", ws.Machine),
		Layout:      tl,
		Panes:       map[layout.PaneID]*Pane{paneID: pane},
	}
	if focus {
		s.recordLastFocused()
	}
	ws.Tabs = append(ws.Tabs, tab)
	if focus {
		ws.ActiveTab = len(ws.Tabs) - 1
		ws.TabScrollManual = false
		s.ActiveWorkspace = wsIdx
		s.SelectedWorkspace = wsIdx
	}
	s.StateDirty = true
	return tab, pane
}

// SplitWidgetPaneWithFocus splits targetPane in wsIdx/tabIdx in dir and inserts a PaneWidget leaf.
func (s *AppState) SplitWidgetPaneWithFocus(wsIdx, tabIdx int, targetPane layout.PaneID, dir layout.SplitDir, widget WidgetKind, focus bool) *Pane {
	if wsIdx < 0 || wsIdx >= len(s.Workspaces) {
		return nil
	}
	wk, ok := ParseWidgetKind(string(widget))
	if !ok {
		return nil
	}
	ws := s.Workspaces[wsIdx]
	if tabIdx < 0 || tabIdx >= len(ws.Tabs) {
		return nil
	}
	tab := ws.Tabs[tabIdx]
	if tab == nil || tab.Layout == nil {
		return nil
	}
	if targetPane == 0 || !tab.Layout.Contains(targetPane) {
		targetPane = tab.Layout.Focus
	}
	cur := tab.Panes[targetPane]
	if focus {
		s.recordLastFocused()
	}
	tab.Zoomed = false
	newID := tab.Layout.SplitPane(targetPane, dir, 0.5)
	if newID == 0 {
		return nil
	}
	cwd := ws.Cwd
	if cur != nil && cur.LastKnownCwd != "" {
		cwd = cur.LastKnownCwd
	}
	pane := &Pane{
		ID:           newID,
		Kind:         PaneWidget,
		Widget:       wk,
		LastKnownCwd: cwd,
	}
	tab.Panes[newID] = pane
	if focus {
		s.ActiveWorkspace = wsIdx
		s.SelectedWorkspace = wsIdx
		ws.ActiveTab = tabIdx
		tab.Layout.SetFocus(newID)
	}
	s.StateDirty = true
	return pane
}

// StackNewPaneWithFocus adds a new terminal pane onto targetPane's tile as a stack tab.
func (s *AppState) StackNewPaneWithFocus(wsIdx, tabIdx int, targetPane layout.PaneID, termAddr string, focus bool) *Pane {
	if wsIdx < 0 || wsIdx >= len(s.Workspaces) {
		return nil
	}
	ws := s.Workspaces[wsIdx]
	if tabIdx < 0 || tabIdx >= len(ws.Tabs) {
		return nil
	}
	tab := ws.Tabs[tabIdx]
	if tab == nil || tab.Layout == nil {
		return nil
	}
	if targetPane == 0 || !tab.Layout.Contains(targetPane) {
		targetPane = tab.Layout.Focus
	}
	cur := tab.Panes[targetPane]
	if focus {
		s.recordLastFocused()
	}
	newID := tab.Layout.AddToStack(targetPane)
	if newID == 0 {
		return nil
	}
	cwd := ws.Cwd
	if cur != nil && cur.LastKnownCwd != "" {
		cwd = cur.LastKnownCwd
	}
	pane := &Pane{
		ID:           newID,
		Kind:         PaneTerminal,
		TerminalAddr: termAddr,
		LastKnownCwd: cwd,
	}
	tab.Panes[newID] = pane
	if focus {
		s.ActiveWorkspace = wsIdx
		s.SelectedWorkspace = wsIdx
		ws.ActiveTab = tabIdx
		tab.Layout.SetFocus(newID)
		s.RecordLastTerminalFocused()
	}
	s.StateDirty = true
	return pane
}

// StackNewWidgetWithFocus adds a new PaneWidget onto targetPane's tile as a stack tab.
func (s *AppState) StackNewWidgetWithFocus(wsIdx, tabIdx int, targetPane layout.PaneID, widget WidgetKind, focus bool) *Pane {
	if wsIdx < 0 || wsIdx >= len(s.Workspaces) {
		return nil
	}
	wk, ok := ParseWidgetKind(string(widget))
	if !ok {
		return nil
	}
	ws := s.Workspaces[wsIdx]
	if tabIdx < 0 || tabIdx >= len(ws.Tabs) {
		return nil
	}
	tab := ws.Tabs[tabIdx]
	if tab == nil || tab.Layout == nil {
		return nil
	}
	if targetPane == 0 || !tab.Layout.Contains(targetPane) {
		targetPane = tab.Layout.Focus
	}
	cur := tab.Panes[targetPane]
	if focus {
		s.recordLastFocused()
	}
	newID := tab.Layout.AddToStack(targetPane)
	if newID == 0 {
		return nil
	}
	cwd := ws.Cwd
	if cur != nil && cur.LastKnownCwd != "" {
		cwd = cur.LastKnownCwd
	}
	pane := &Pane{
		ID:           newID,
		Kind:         PaneWidget,
		Widget:       wk,
		LastKnownCwd: cwd,
	}
	tab.Panes[newID] = pane
	if focus {
		s.ActiveWorkspace = wsIdx
		s.SelectedWorkspace = wsIdx
		ws.ActiveTab = tabIdx
		tab.Layout.SetFocus(newID)
	}
	s.StateDirty = true
	return pane
}

// StackPaneOnto stacks existing incoming pane onto target pane's tile inside tab.
// StackPaneOnto moves an existing pane (incoming) into target's Stack tile inside tab and focuses it.
func (s *AppState) StackPaneOnto(tab *Tab, target, incoming layout.PaneID) bool {
	return s.StackPaneOntoWithFocus(tab, target, incoming, true)
}

// StackPaneOntoWithFocus moves an existing pane (incoming) into target's Stack tile inside tab.
func (s *AppState) StackPaneOntoWithFocus(tab *Tab, target, incoming layout.PaneID, focus bool) bool {
	if tab == nil || tab.Layout == nil {
		return false
	}
	if !tab.Layout.StackWithFocus(target, incoming, focus) {
		return false
	}
	if focus {
		if fp := tab.Panes[incoming]; fp != nil && fp.IsTerminal() {
			s.RecordLastTerminalFocused()
		}
	}
	s.StateDirty = true
	return true
}

// UnstackPane pulls id out of its Stack node into a sibling split in dir inside tab and focuses it.
func (s *AppState) UnstackPane(tab *Tab, id layout.PaneID, dir layout.SplitDir) bool {
	return s.UnstackPaneWithFocus(tab, id, dir, true)
}

// UnstackPaneWithFocus pulls id out of its Stack node into a sibling split in dir inside tab.
func (s *AppState) UnstackPaneWithFocus(tab *Tab, id layout.PaneID, dir layout.SplitDir, focus bool) bool {
	if tab == nil || tab.Layout == nil {
		return false
	}
	if !tab.Layout.UnstackPaneWithFocus(id, dir, focus) {
		return false
	}
	s.StateDirty = true
	return true
}

// CloseFocusedPane closes the focused pane (or its tab/workspace if it was the last pane).
// Returns the closed pane's TerminalAddr so the caller can decide whether to kill it.
func (s *AppState) CloseFocusedPane() (closedAddr string, closed bool) {
	ws, tab, pane := s.FocusedPane()
	if ws == nil || tab == nil || pane == nil {
		return "", false
	}
	closedAddr = pane.TerminalAddr
	if tab.Layout.PaneCount() > 1 {
		if tab.Layout.CloseFocused() {
			delete(tab.Panes, pane.ID)
			tab.Zoomed = false
			s.StateDirty = true
			return closedAddr, true
		}
		return "", false
	}
	return closedAddr, s.CloseTab(s.ActiveWorkspace, ws.ActiveTab)
}

// CloseTab removes tab tabIdx from workspace wsIdx (and closes workspace if it was the last tab).
func (s *AppState) CloseTab(wsIdx, tabIdx int) bool {
	if wsIdx < 0 || wsIdx >= len(s.Workspaces) {
		return false
	}
	ws := s.Workspaces[wsIdx]
	if tabIdx < 0 || tabIdx >= len(ws.Tabs) {
		return false
	}
	if len(ws.Tabs) == 1 {
		return s.CloseWorkspace(wsIdx)
	}
	ws.Tabs = append(ws.Tabs[:tabIdx], ws.Tabs[tabIdx+1:]...)
	if ws.ActiveTab >= len(ws.Tabs) {
		ws.ActiveTab = len(ws.Tabs) - 1
	}
	ws.TabScrollManual = false
	s.StateDirty = true
	return true
}

// CloseWorkspace removes workspace wsIdx.
func (s *AppState) CloseWorkspace(wsIdx int) bool {
	if wsIdx < 0 || wsIdx >= len(s.Workspaces) {
		return false
	}
	s.Workspaces = append(s.Workspaces[:wsIdx], s.Workspaces[wsIdx+1:]...)
	if len(s.Workspaces) == 0 {
		s.ActiveWorkspace = 0
		s.SelectedWorkspace = 0
	} else {
		if s.ActiveWorkspace >= len(s.Workspaces) {
			s.ActiveWorkspace = len(s.Workspaces) - 1
		}
		if s.SelectedWorkspace >= len(s.Workspaces) {
			s.SelectedWorkspace = len(s.Workspaces) - 1
		}
	}
	s.StateDirty = true
	return true
}

// SwitchWorkspace activates workspace idx.
func (s *AppState) SwitchWorkspace(idx int) bool {
	if idx < 0 || idx >= len(s.Workspaces) {
		return false
	}
	if idx == s.ActiveWorkspace {
		s.SelectedWorkspace = idx
		s.MarkFocusedSeen()
		return true
	}
	s.recordLastFocused()
	s.ActiveWorkspace = idx
	s.SelectedWorkspace = idx
	s.MarkFocusedSeen()
	s.StateDirty = true
	return true
}

func (s *AppState) NextWorkspace() bool {
	if len(s.Workspaces) <= 1 {
		return false
	}
	return s.SwitchWorkspace((s.ActiveWorkspace + 1) % len(s.Workspaces))
}

func (s *AppState) PrevWorkspace() bool {
	if len(s.Workspaces) <= 1 {
		return false
	}
	return s.SwitchWorkspace((s.ActiveWorkspace - 1 + len(s.Workspaces)) % len(s.Workspaces))
}

func (s *AppState) SwitchTab(idx int) bool {
	ws := s.CurrentWorkspace()
	if ws == nil || idx < 0 || idx >= len(ws.Tabs) {
		return false
	}
	if idx != ws.ActiveTab {
		s.recordLastFocused()
		ws.ActiveTab = idx
		s.StateDirty = true
	}
	ws.TabScrollManual = false
	s.MarkFocusedSeen()
	return true
}

func (s *AppState) NextTab() bool {
	ws := s.CurrentWorkspace()
	if ws == nil || len(ws.Tabs) <= 1 {
		return false
	}
	return s.SwitchTab((ws.ActiveTab + 1) % len(ws.Tabs))
}

func (s *AppState) PrevTab() bool {
	ws := s.CurrentWorkspace()
	if ws == nil || len(ws.Tabs) <= 1 {
		return false
	}
	return s.SwitchTab((ws.ActiveTab - 1 + len(ws.Tabs)) % len(ws.Tabs))
}

func remapMovedIndex(idx, from, to int) int {
	if idx == from {
		return to
	}
	if from < to && idx > from && idx <= to {
		return idx - 1
	}
	if to < from && idx >= to && idx < from {
		return idx + 1
	}
	return idx
}

func (s *AppState) MoveTab(delta int) bool {
	ws := s.CurrentWorkspace()
	if ws == nil || len(ws.Tabs) <= 1 {
		return false
	}
	return s.MoveTabInWorkspace(s.ActiveWorkspace, ws.ActiveTab, ws.ActiveTab+delta)
}

// MoveTabInWorkspace moves a tab from index `from` to index `to` within workspace `wsIdx`,
// shifting intermediate tabs and keeping active/selected/last-focused tab indices in sync.
func (s *AppState) MoveTabInWorkspace(wsIdx, from, to int) bool {
	if s == nil || wsIdx < 0 || wsIdx >= len(s.Workspaces) {
		return false
	}
	ws := s.Workspaces[wsIdx]
	if ws == nil || len(ws.Tabs) <= 1 || from < 0 || from >= len(ws.Tabs) || to < 0 || to >= len(ws.Tabs) || from == to {
		return false
	}
	tab := ws.Tabs[from]
	if from < to {
		copy(ws.Tabs[from:to], ws.Tabs[from+1:to+1])
	} else {
		copy(ws.Tabs[to+1:from+1], ws.Tabs[to:from])
	}
	ws.Tabs[to] = tab
	ws.ActiveTab = remapMovedIndex(ws.ActiveTab, from, to)
	if s.SelectedWorkspace == wsIdx && s.SelectedSpaceTab >= 0 {
		s.SelectedSpaceTab = remapMovedIndex(s.SelectedSpaceTab, from, to)
	}
	if s.LastFocused != nil && s.LastFocused.WorkspaceIdx == wsIdx {
		s.LastFocused.TabIdx = remapMovedIndex(s.LastFocused.TabIdx, from, to)
	}
	ws.TabScrollManual = false
	s.StateDirty = true
	return true
}

// MoveWorkspaceTo moves a workspace from index `from` to index `to` in s.Workspaces,
// shifting intermediate workspaces and keeping active/selected/last-focused indices in sync.
func (s *AppState) MoveWorkspaceTo(from, to int) bool {
	if s == nil || len(s.Workspaces) <= 1 || from < 0 || from >= len(s.Workspaces) || to < 0 || to >= len(s.Workspaces) || from == to {
		return false
	}
	ws := s.Workspaces[from]
	if from < to {
		copy(s.Workspaces[from:to], s.Workspaces[from+1:to+1])
	} else {
		copy(s.Workspaces[to+1:from+1], s.Workspaces[to:from])
	}
	s.Workspaces[to] = ws
	s.ActiveWorkspace = remapMovedIndex(s.ActiveWorkspace, from, to)
	s.SelectedWorkspace = remapMovedIndex(s.SelectedWorkspace, from, to)
	if s.LastFocused != nil {
		s.LastFocused.WorkspaceIdx = remapMovedIndex(s.LastFocused.WorkspaceIdx, from, to)
	}
	s.StateDirty = true
	return true
}

// MoveWorkspaceBlockTo moves the contiguous block of workspace indices in group (preserving
// their internal order) so the block lands at targetWS's position in s.Workspaces.
// Used when dragging a clustered parent repository workspace together with its linked worktrees.
func (s *AppState) MoveWorkspaceBlockTo(block []int, targetWS int) bool {
	if s == nil || len(block) == 0 || targetWS < 0 || targetWS >= len(s.Workspaces) {
		return false
	}
	inBlock := make(map[int]bool, len(block))
	for _, idx := range block {
		if idx < 0 || idx >= len(s.Workspaces) {
			return false
		}
		inBlock[idx] = true
	}
	if inBlock[targetWS] {
		return false
	}
	var moved []*Workspace
	var rest []*Workspace
	targetInRest := -1
	for i, ws := range s.Workspaces {
		if inBlock[i] {
			moved = append(moved, ws)
			continue
		}
		if i == targetWS {
			targetInRest = len(rest)
		}
		rest = append(rest, ws)
	}
	if targetInRest < 0 || len(moved) == 0 {
		return false
	}
	insertAt := targetInRest
	// When dragging downward past targetWS, place the block immediately after targetWS.
	if block[0] < targetWS {
		insertAt = targetInRest + 1
	}
	activePtr := s.CurrentWorkspace()
	var selPtr *Workspace
	if s.SelectedWorkspace >= 0 && s.SelectedWorkspace < len(s.Workspaces) {
		selPtr = s.Workspaces[s.SelectedWorkspace]
	}
	var lastPtr *Workspace
	if s.LastFocused != nil && s.LastFocused.WorkspaceIdx >= 0 && s.LastFocused.WorkspaceIdx < len(s.Workspaces) {
		lastPtr = s.Workspaces[s.LastFocused.WorkspaceIdx]
	}
	next := make([]*Workspace, 0, len(s.Workspaces))
	next = append(next, rest[:insertAt]...)
	next = append(next, moved...)
	next = append(next, rest[insertAt:]...)
	changed := false
	for i := range next {
		if next[i] != s.Workspaces[i] {
			changed = true
			break
		}
	}
	if !changed {
		return false
	}
	s.Workspaces = next
	for i, ws := range s.Workspaces {
		if ws == activePtr {
			s.ActiveWorkspace = i
		}
		if ws == selPtr {
			s.SelectedWorkspace = i
		}
		if s.LastFocused != nil && ws == lastPtr {
			s.LastFocused.WorkspaceIdx = i
		}
	}
	s.StateDirty = true
	return true
}

// SetWorkspacePinned sets ws.Pinned and marks state dirty if changed.
func (s *AppState) SetWorkspacePinned(wsIdx int, pinned bool) bool {
	if s == nil || wsIdx < 0 || wsIdx >= len(s.Workspaces) || s.Workspaces[wsIdx] == nil {
		return false
	}
	ws := s.Workspaces[wsIdx]
	if ws.Pinned == pinned {
		return false
	}
	ws.Pinned = pinned
	s.StateDirty = true
	return true
}

// ToggleWorkspacePinned flips ws.Pinned and returns the new state and ok.
func (s *AppState) ToggleWorkspacePinned(wsIdx int) (pinned bool, ok bool) {
	if s == nil || wsIdx < 0 || wsIdx >= len(s.Workspaces) || s.Workspaces[wsIdx] == nil {
		return false, false
	}
	ws := s.Workspaces[wsIdx]
	ws.Pinned = !ws.Pinned
	s.StateDirty = true
	return ws.Pinned, true
}

// ToggleSpacesGroupWorktrees flips parent-repo worktree clustering in SPACES.
func (s *AppState) ToggleSpacesGroupWorktrees() bool {
	if s == nil {
		return true
	}
	s.SpacesGroupWorktrees = !s.SpacesGroupWorktrees
	s.StateDirty = true
	return s.SpacesGroupWorktrees
}

// WorkspaceWorktreeMeta returns effective (isWorktree, commonDir) for ws, preferring live
// WorkspaceGit metadata and falling back to persisted frame-1 cache fields.
func (s *AppState) WorkspaceWorktreeMeta(ws *Workspace) (isWorktree bool, commonDir string) {
	if s == nil || ws == nil {
		return false, ""
	}
	isWorktree, commonDir = ws.IsWorktree, ws.GitCommonDir
	if s.WorkspaceGit != nil {
		if g, ok := s.WorkspaceGit[ws.ID]; ok {
			if !g.IsRepo {
				return false, ""
			}
			isWorktree = g.IsWorktree
			if g.CommonDir != "" {
				commonDir = g.CommonDir
			}
		}
	}
	return isWorktree, commonDir
}

func repoNameFromCommonDir(commonDir string) string {
	clean := strings.TrimRight(strings.ReplaceAll(commonDir, "\\", "/"), "/")
	if clean == "" {
		return "repo"
	}
	base := path.Base(clean)
	if base == ".git" {
		parent := path.Base(path.Dir(clean))
		if parent != "" && parent != "." && parent != "/" {
			return parent
		}
	}
	base = strings.TrimSuffix(base, ".git")
	if base == "" || base == "." || base == "/" {
		return "repo"
	}
	return base
}

func workspaceClusterKey(machine, commonDir string) string {
	if commonDir == "" {
		return ""
	}
	return machine + "\x00" + commonDir
}

// WorkspaceAtVisualIndex maps a 1-based visual quick-jump number (`1`..`9` in SPACES,
// matching rendered top-to-bottom order with PINNED first) to a s.Workspaces index.
func (s *AppState) WorkspaceAtVisualIndex(visual1Based int) (int, bool) {
	if s == nil || visual1Based < 1 {
		return -1, false
	}
	rows := s.SidebarSpaceRows()
	for _, r := range rows {
		if r.Kind == SidebarSpaceRowWorkspace && r.VisualIndex == visual1Based {
			return r.WorkspaceIdx, true
		}
	}
	return -1, false
}

// ActiveFocusPaneID returns the currently focused PaneID across the unified root spatial grid
// (FocusedDockPane when an outer pinned dock widget holds focus, else the active tab's Focus).
func (s *AppState) ActiveFocusPaneID() layout.PaneID {
	if s == nil {
		return 0
	}
	if s.FocusedDockPane != 0 {
		return s.FocusedDockPane
	}
	if tab := s.CurrentTab(); tab != nil && tab.Layout != nil {
		return tab.Layout.Focus
	}
	return 0
}

// IsSidebarFocused reports whether either the Spaces or Herd outer dock widget holds focus.
func (s *AppState) IsSidebarFocused() bool {
	return s != nil && (s.FocusedDockPane == DockSpacesPaneID || s.FocusedDockPane == DockHerdPaneID)
}

// IsDrawerFocused reports whether either the Files or Changes outer dock widget holds focus.
func (s *AppState) IsDrawerFocused() bool {
	return s != nil && (s.FocusedDockPane == DockFilesPaneID || s.FocusedDockPane == DockChangesPaneID)
}

// FocusDockPane moves keyboard focus to an outer pinned dock widget (Spaces, Herd, Files, Changes)
// in ModeNormal, synchronizing the dock's active section/tab indicator.
func (s *AppState) FocusDockPane(id layout.PaneID) bool {
	if s == nil || !IsDockPaneID(id) {
		return false
	}
	s.FocusedDockPane = id
	s.Mode = ModeNormal
	switch id {
	case DockSpacesPaneID:
		s.NavigateSection = 0
		s.SidebarActiveTab = 0
	case DockHerdPaneID:
		s.NavigateSection = 1
		s.SidebarActiveTab = 1
	case DockFilesPaneID:
		s.Drawer.Tab = 0
		if s.Drawer.Focus == 2 { // leave filter only if not switching tabs
			s.Drawer.Focus = 0
		}
	case DockChangesPaneID:
		s.Drawer.Tab = 1
		if s.Drawer.Focus == 2 {
			s.Drawer.Focus = 0
		}
	}
	return true
}

// ClearDockFocus returns focus from an outer pinned dock widget back to the active tab pane.
func (s *AppState) ClearDockFocus() {
	if s != nil {
		s.FocusedDockPane = 0
	}
}

// EffectiveZoomedPaneID returns the currently zoomed PaneID (dock widget or tab pane), or 0.
func (s *AppState) EffectiveZoomedPaneID() layout.PaneID {
	if s == nil {
		return 0
	}
	if s.ZoomedPaneID != 0 {
		return s.ZoomedPaneID
	}
	if tab := s.CurrentTab(); tab != nil && tab.Zoomed && tab.Layout != nil {
		return tab.Layout.Focus
	}
	return 0
}

// EffectivePanelZoom maps a zoomed dock PaneID back to the legacy "sidebar"/"drawer"/"" label
// for backward-compatible status snapshots and CLI output.
func (s *AppState) EffectivePanelZoom() string {
	if s == nil {
		return ""
	}
	switch s.ZoomedPaneID {
	case DockSpacesPaneID, DockHerdPaneID:
		return "sidebar"
	case DockFilesPaneID, DockChangesPaneID:
		return "drawer"
	default:
		return ""
	}
}

func (s *AppState) FocusLocation(loc PaneLocation) bool {
	if loc.WorkspaceIdx < 0 || loc.WorkspaceIdx >= len(s.Workspaces) {
		return false
	}
	ws := s.Workspaces[loc.WorkspaceIdx]
	if loc.TabIdx < 0 || loc.TabIdx >= len(ws.Tabs) {
		return false
	}
	tab := ws.Tabs[loc.TabIdx]
	if !tab.Layout.Contains(loc.PaneID) {
		return false
	}
	s.ClearDockFocus()
	s.recordLastFocused()
	s.ActiveWorkspace = loc.WorkspaceIdx
	s.SelectedWorkspace = loc.WorkspaceIdx
	ws.ActiveTab = loc.TabIdx
	ws.TabScrollManual = false
	tab.Layout.SetFocus(loc.PaneID)
	s.MarkFocusedSeen()
	s.StateDirty = true
	return true
}

// FocusLastPane jumps back to the previously focused pane across workspaces/tabs.
func (s *AppState) FocusLastPane() bool {
	if s.LastFocused == nil {
		return false
	}
	target := *s.LastFocused
	return s.FocusLocation(target)
}

func (s *AppState) recordLastFocused() {
	ws, tab, pane := s.FocusedPane()
	if ws == nil || tab == nil || pane == nil {
		return
	}
	loc := &PaneLocation{
		WorkspaceIdx: s.ActiveWorkspace,
		TabIdx:       ws.ActiveTab,
		PaneID:       pane.ID,
		TerminalAddr: pane.TerminalAddr,
	}
	s.LastFocused = loc
	if pane.IsTerminal() {
		cp := *loc
		s.LastTerminalPane = &cp
	}
}

// RecordLastTerminalFocused updates LastTerminalPane when the currently focused pane is a terminal.
func (s *AppState) RecordLastTerminalFocused() {
	ws, tab, pane := s.FocusedPane()
	if ws == nil || tab == nil || pane == nil || !pane.IsTerminal() {
		return
	}
	s.LastTerminalPane = &PaneLocation{
		WorkspaceIdx: s.ActiveWorkspace,
		TabIdx:       ws.ActiveTab,
		PaneID:       pane.ID,
		TerminalAddr: pane.TerminalAddr,
	}
}

// ResolveLastTerminalPane locates the last active PaneTerminal (or any live terminal pane
// in the current tab, then current workspace, then across all workspaces as fallback) without changing focus.
func (s *AppState) ResolveLastTerminalPane() (PaneLocation, *Pane, bool) {
	if s.LastTerminalPane != nil {
		t := *s.LastTerminalPane
		if t.WorkspaceIdx >= 0 && t.WorkspaceIdx < len(s.Workspaces) {
			ws := s.Workspaces[t.WorkspaceIdx]
			if t.TabIdx >= 0 && t.TabIdx < len(ws.Tabs) {
				tab := ws.Tabs[t.TabIdx]
				if tab != nil && tab.Layout != nil && tab.Layout.Contains(t.PaneID) {
					if p := tab.Panes[t.PaneID]; p != nil && p.IsTerminal() {
						return t, p, true
					}
				}
			}
		}
		if t.TerminalAddr != "" {
			if loc, p, ok := s.FindPaneByTerminal(t.TerminalAddr); ok && p != nil && p.IsTerminal() {
				return loc, p, true
			}
		}
	}
	if loc, p, ok := s.ResolveLastTerminalPaneInCurrentWorkspace(); ok {
		return loc, p, true
	}
	// Fallback 3: any terminal pane in any workspace.
	for wi, ws := range s.Workspaces {
		for ti, tab := range ws.Tabs {
			if tab == nil || tab.Layout == nil {
				continue
			}
			for _, pid := range tab.Layout.PaneIDs() {
				if p := tab.Panes[pid]; p != nil && p.IsTerminal() {
					return PaneLocation{
						WorkspaceIdx: wi,
						TabIdx:       ti,
						PaneID:       pid,
						TerminalAddr: p.TerminalAddr,
					}, p, true
				}
			}
		}
	}
	return PaneLocation{}, nil, false
}

// ResolveLastTerminalPaneInCurrentWorkspace prefers LastTerminalPane when it lives in the
// active workspace, then falls back to any terminal pane in the current tab, then current workspace.
func (s *AppState) ResolveLastTerminalPaneInCurrentWorkspace() (PaneLocation, *Pane, bool) {
	if s.LastTerminalPane != nil && s.LastTerminalPane.WorkspaceIdx == s.ActiveWorkspace {
		t := *s.LastTerminalPane
		if t.WorkspaceIdx >= 0 && t.WorkspaceIdx < len(s.Workspaces) {
			ws := s.Workspaces[t.WorkspaceIdx]
			if t.TabIdx >= 0 && t.TabIdx < len(ws.Tabs) {
				tab := ws.Tabs[t.TabIdx]
				if tab != nil && tab.Layout != nil && tab.Layout.Contains(t.PaneID) {
					if p := tab.Panes[t.PaneID]; p != nil && p.IsTerminal() {
						return t, p, true
					}
				}
			}
		}
	}
	// Fallback 1: any terminal pane in the current tab.
	if ws, tab, _ := s.FocusedPane(); ws != nil && tab != nil && tab.Layout != nil {
		for _, pid := range tab.Layout.PaneIDs() {
			if p := tab.Panes[pid]; p != nil && p.IsTerminal() {
				return PaneLocation{
					WorkspaceIdx: s.ActiveWorkspace,
					TabIdx:       ws.ActiveTab,
					PaneID:       pid,
					TerminalAddr: p.TerminalAddr,
				}, p, true
			}
		}
	}
	// Fallback 2: any terminal pane in the current workspace.
	if ws := s.CurrentWorkspace(); ws != nil {
		for ti, tab := range ws.Tabs {
			if tab == nil || tab.Layout == nil {
				continue
			}
			for _, pid := range tab.Layout.PaneIDs() {
				if p := tab.Panes[pid]; p != nil && p.IsTerminal() {
					return PaneLocation{
						WorkspaceIdx: s.ActiveWorkspace,
						TabIdx:       ti,
						PaneID:       pid,
						TerminalAddr: p.TerminalAddr,
					}, p, true
				}
			}
		}
	}
	return PaneLocation{}, nil, false
}

// FocusLastTerminalPane returns focus to the last active PaneTerminal, preferring the
// current workspace before falling back to other workspaces.
func (s *AppState) FocusLastTerminalPane() bool {
	if loc, _, ok := s.ResolveLastTerminalPaneInCurrentWorkspace(); ok {
		return s.FocusLocation(loc)
	}
	loc, _, ok := s.ResolveLastTerminalPane()
	if !ok {
		return false
	}
	return s.FocusLocation(loc)
}

// MarkFocusedSeen clears unseen status markers and unread alerts on the currently focused pane.
func (s *AppState) MarkFocusedSeen() {
	_, _, pane := s.FocusedPane()
	if pane == nil {
		return
	}
	if pane.SeenSeq < pane.LastStatusChangeSeq {
		pane.SeenSeq = pane.LastStatusChangeSeq
	}
	if pane.TerminalAddr != "" {
		s.MarkTerminalNotificationsRead(pane.TerminalAddr)
	}
}

// FindPaneByTerminal finds the workspace/tab/pane bound to a herdr-core terminal address.
func (s *AppState) FindPaneByTerminal(addr string) (PaneLocation, *Pane, bool) {
	if addr == "" {
		return PaneLocation{}, nil, false
	}
	for wi, ws := range s.Workspaces {
		for ti, tab := range ws.Tabs {
			for pid, pane := range tab.Panes {
				if pane != nil && !pane.IsWidget() && pane.TerminalAddr == addr {
					return PaneLocation{
						WorkspaceIdx: wi,
						TabIdx:       ti,
						PaneID:       pid,
						TerminalAddr: addr,
					}, pane, true
				}
			}
		}
	}
	return PaneLocation{}, nil, false
}

// FindPaneByID locates a pane by its numeric PaneID.
func (s *AppState) FindPaneByID(id layout.PaneID) (PaneLocation, *Pane, bool) {
	for wi, ws := range s.Workspaces {
		for ti, tab := range ws.Tabs {
			if pane, ok := tab.Panes[id]; ok && pane != nil {
				return PaneLocation{
					WorkspaceIdx: wi,
					TabIdx:       ti,
					PaneID:       id,
					TerminalAddr: pane.TerminalAddr,
				}, pane, true
			}
		}
	}
	return PaneLocation{}, nil, false
}

// ResolveTerminalAddress maps an exact terminal address or terminal name (e.g. "review") to its address.
func (s *AppState) ResolveTerminalAddress(query string) (string, bool) {
	q := strings.TrimSpace(query)
	if q == "" {
		return "", false
	}
	if _, ok := s.Terminals[q]; ok {
		return q, true
	}
	for addr, t := range s.Terminals {
		if t == nil {
			continue
		}
		if t.Name != nil && strings.EqualFold(*t.Name, q) {
			return addr, true
		}
		if t.Labels != nil && strings.EqualFold(strings.TrimSpace(t.Labels["ship.name"]), q) {
			return addr, true
		}
	}
	return "", false
}

// ResolvePaneTarget locates a mounted pane by terminal address, terminal name, pane ID ("p3"/"3"), or custom pane name.
func (s *AppState) ResolvePaneTarget(query string) (PaneLocation, *Pane, bool) {
	q := strings.TrimSpace(query)
	if q == "" {
		return PaneLocation{}, nil, false
	}
	if loc, p, ok := s.FindPaneByTerminal(q); ok {
		return loc, p, true
	}
	if addr, ok := s.ResolveTerminalAddress(q); ok {
		if loc, p, ok := s.FindPaneByTerminal(addr); ok {
			return loc, p, true
		}
	}
	numStr := strings.TrimPrefix(strings.ToLower(q), "p")
	if n, err := strconv.ParseUint(numStr, 10, 32); err == nil && n > 0 {
		if loc, p, ok := s.FindPaneByID(layout.PaneID(n)); ok {
			return loc, p, true
		}
	}
	for wi, ws := range s.Workspaces {
		for ti, tab := range ws.Tabs {
			for pid, pane := range tab.Panes {
				if pane != nil && pane.CustomName != "" && strings.EqualFold(pane.CustomName, q) {
					return PaneLocation{
						WorkspaceIdx: wi,
						TabIdx:       ti,
						PaneID:       pid,
						TerminalAddr: pane.TerminalAddr,
					}, pane, true
				}
			}
		}
	}
	return PaneLocation{}, nil, false
}

// ResolveWorkspaceIndex resolves a 1-based index, unique workspace ID, herdr.space ID, or unique name.
func (s *AppState) ResolveWorkspaceIndex(query string) (int, bool) {
	idx, err := s.ResolveWorkspaceIndexStrict(query)
	return idx, err == nil
}

// ResolveWorkspaceIndexStrict resolves a 1-based index, workspace ID, herdr.space ID, or name,
// returning a descriptive error when query is ambiguous across multiple workspaces.
func (s *AppState) ResolveWorkspaceIndexStrict(query string) (int, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return -1, fmt.Errorf("workspace not found")
	}
	if idx, err := strconv.Atoi(q); err == nil {
		if idx >= 1 && idx <= len(s.Workspaces) {
			return idx - 1, nil
		}
		return -1, fmt.Errorf("workspace index %d out of range (1..%d)", idx, len(s.Workspaces))
	}
	var idMatches []int
	for i, ws := range s.Workspaces {
		if ws.ID == q || ws.SourceSpaceID == q || LocalLabelID(ws.SourceSpaceID, ws.Machine) == q {
			idMatches = append(idMatches, i)
		}
	}
	if len(idMatches) == 1 {
		return idMatches[0], nil
	}
	if len(idMatches) > 1 {
		var cands []string
		for _, i := range idMatches {
			cands = append(cands, fmt.Sprintf("#%d (%s: %q)", i+1, s.Workspaces[i].ID, s.Workspaces[i].Name))
		}
		return -1, fmt.Errorf("ambiguous workspace %q matches %s (use 1-based index)", q, strings.Join(cands, ", "))
	}
	var nameMatches []int
	for i, ws := range s.Workspaces {
		if strings.EqualFold(ws.Name, q) {
			nameMatches = append(nameMatches, i)
		}
	}
	if len(nameMatches) == 1 {
		return nameMatches[0], nil
	}
	if len(nameMatches) > 1 {
		var cands []string
		for _, i := range nameMatches {
			cands = append(cands, fmt.Sprintf("#%d (%s: %q)", i+1, s.Workspaces[i].ID, s.Workspaces[i].Name))
		}
		return -1, fmt.Errorf("ambiguous workspace name %q matches %s (use workspace ID or 1-based index)", q, strings.Join(cands, ", "))
	}
	return -1, fmt.Errorf("workspace %q not found", q)
}

// ResolveTabIndex resolves a 1-based index, unique tab ID, herdr.tab ID, or unique display/custom name within wsIdx.
func (s *AppState) ResolveTabIndex(wsIdx int, query string) (int, bool) {
	idx, err := s.ResolveTabIndexStrict(wsIdx, query)
	return idx, err == nil
}

// ResolveTabIndexStrict resolves a 1-based index, tab ID, herdr.tab ID, or tab name within wsIdx,
// returning a descriptive error when query is ambiguous across multiple tabs.
func (s *AppState) ResolveTabIndexStrict(wsIdx int, query string) (int, error) {
	if wsIdx < 0 || wsIdx >= len(s.Workspaces) {
		return -1, fmt.Errorf("no active workspace")
	}
	ws := s.Workspaces[wsIdx]
	q := strings.TrimSpace(query)
	if q == "" {
		return -1, fmt.Errorf("tab not found")
	}
	if idx, err := strconv.Atoi(q); err == nil {
		if idx >= 1 && idx <= len(ws.Tabs) {
			return idx - 1, nil
		}
		return -1, fmt.Errorf("tab index %d out of range (1..%d)", idx, len(ws.Tabs))
	}
	var idMatches []int
	for i, tab := range ws.Tabs {
		if tab.ID == q || tab.SourceTabID == q || LocalLabelID(tab.SourceTabID, ws.Machine) == q {
			idMatches = append(idMatches, i)
		}
	}
	if len(idMatches) == 1 {
		return idMatches[0], nil
	}
	if len(idMatches) > 1 {
		var cands []string
		for _, i := range idMatches {
			cands = append(cands, fmt.Sprintf("#%d (%s: %q)", i+1, ws.Tabs[i].ID, s.TabDisplayName(ws.Tabs[i])))
		}
		return -1, fmt.Errorf("ambiguous tab %q matches %s (use 1-based index)", q, strings.Join(cands, ", "))
	}
	var nameMatches []int
	for i, tab := range ws.Tabs {
		if (tab.Name != "" && strings.EqualFold(tab.Name, q)) || strings.EqualFold(s.TabDisplayName(tab), q) {
			nameMatches = append(nameMatches, i)
		}
	}
	if len(nameMatches) == 1 {
		return nameMatches[0], nil
	}
	if len(nameMatches) > 1 {
		var cands []string
		for _, i := range nameMatches {
			cands = append(cands, fmt.Sprintf("#%d (%s: %q)", i+1, ws.Tabs[i].ID, s.TabDisplayName(ws.Tabs[i])))
		}
		return -1, fmt.Errorf("ambiguous tab name %q matches %s (use tab ID or 1-based index)", q, strings.Join(cands, ", "))
	}
	return -1, fmt.Errorf("tab %q not found", q)
}

// BuildLSSnapshot builds a structured snapshot of workspaces, tabs, panes, and nested sub-agents
// shared by live `ship ls` and headless `hc` fallback mode.
func (s *AppState) BuildLSSnapshot(liveTUI bool) control.LSSnapshot {
	snap := control.LSSnapshot{
		LiveTUI:         liveTUI,
		CoreVersion:     s.CoreVersion,
		CoreConnected:   s.CoreConnected,
		ActiveWorkspace: s.ActiveWorkspace + 1,
		Workspaces:      make([]control.WorkspaceView, 0, len(s.Workspaces)),
	}
	mounted := s.AllTerminalAddrs()
	childrenByParent := make(map[string][]*hc.Terminal)
	for _, t := range s.Terminals {
		if t == nil || !t.IsLive() || t.Parent == nil || *t.Parent == "" {
			continue
		}
		childrenByParent[*t.Parent] = append(childrenByParent[*t.Parent], t)
	}
	for p := range childrenByParent {
		sort.Slice(childrenByParent[p], func(i, j int) bool {
			return childrenByParent[p][i].CreatedMs < childrenByParent[p][j].CreatedMs
		})
	}

	seenSub := make(map[string]bool)
	var collectSubAgents func(parentAddr string, visited map[string]bool, out *[]control.SubAgentView)
	collectSubAgents = func(parentAddr string, visited map[string]bool, out *[]control.SubAgentView) {
		for _, ch := range childrenByParent[parentAddr] {
			if visited[ch.Address] {
				continue
			}
			visited[ch.Address] = true
			seenSub[ch.Address] = true
			_, isMounted := mounted[ch.Address]
			prog := programs.Resolve(ch)
			word, _, msg, _, _ := EffectiveTerminalStatus(ch, nil)
			name := ""
			if ch.Name != nil {
				name = *ch.Name
			}
			*out = append(*out, control.SubAgentView{
				Terminal:   ch.Address,
				Parent:     parentAddr,
				Name:       name,
				Program:    prog.Name,
				ProgramKey: prog.Key,
				Status:     word,
				StatusMsg:  msg,
				Pinned:     IsTerminalPinned(ch),
				Mounted:    isMounted,
			})
			collectSubAgents(ch.Address, visited, out)
		}
	}

	for wi, ws := range s.Workspaces {
		wv := control.WorkspaceView{
			Index:        wi + 1,
			ID:           ws.ID,
			SpaceID:      ws.SourceSpaceID,
			Name:         ws.Name,
			Cwd:          ws.Cwd,
			Machine:      ws.Machine,
			Pinned:       ws.Pinned,
			GitCommonDir: ws.GitCommonDir,
			IsWorktree:   ws.IsWorktree,
			Active:       wi == s.ActiveWorkspace,
			ActiveTab:    ws.ActiveTab + 1,
			Tabs:         make([]control.TabView, 0, len(ws.Tabs)),
		}
		for ti, tab := range ws.Tabs {
			tv := control.TabView{
				Index:      ti + 1,
				ID:         tab.ID,
				TabID:      tab.SourceTabID,
				Name:       s.TabDisplayName(tab),
				CustomName: tab.CustomName,
				Active:     ti == ws.ActiveTab,
				Zoomed:     tab.Zoomed,
				Panes:      make([]control.PaneView, 0, len(tab.Panes)),
			}
			var ids []layout.PaneID
			if tab.Layout != nil {
				ids = tab.Layout.PaneIDs()
			}
			for _, pid := range ids {
				p := tab.Panes[pid]
				if p == nil {
					continue
				}
				if p.IsWidget() {
					wName := strings.TrimSpace(p.CustomName)
					if wName == "" {
						wName = WidgetTitle(p.Widget)
					}
					tv.Panes = append(tv.Panes, control.PaneView{
						PaneID:  "p" + strconv.FormatUint(uint64(pid), 10),
						Kind:    string(PaneWidget),
						Widget:  string(p.Widget),
						Name:    wName,
						Focused: wi == s.ActiveWorkspace && ti == ws.ActiveTab && pid == tab.Layout.Focus,
						Cwd:     p.LastKnownCwd,
					})
					continue
				}
				t := s.Terminals[p.TerminalAddr]
				prog := programs.Resolve(t)
				word, _, msg, progress, unseen := EffectiveTerminalStatus(t, p)
				termName := ""
				cwd := p.LastKnownCwd
				if t != nil {
					if t.Name != nil {
						termName = *t.Name
					}
					if c := t.EffectiveCwd(); c != "" {
						cwd = c
					}
				}
				pv := control.PaneView{
					PaneID:     "p" + strconv.FormatUint(uint64(pid), 10),
					Terminal:   p.TerminalAddr,
					Name:       p.CustomName,
					TermName:   termName,
					Program:    prog.Name,
					ProgramKey: prog.Key,
					IsAgent:    prog.IsAgent,
					Status:     word,
					StatusMsg:  msg,
					Progress:   progress,
					Pinned:     IsTerminalPinned(t),
					Unseen:     unseen,
					Focused:    tab.Layout != nil && tab.Layout.Focus == pid,
					Cwd:        cwd,
				}
				if p.PendingResume != nil {
					pv.PendingResume = &control.PendingResumeView{
						AgentKey:  p.PendingResume.AgentKey,
						AgentName: p.PendingResume.AgentName,
						SessionID: p.PendingResume.SessionID,
						Argv:      append([]string(nil), p.PendingResume.Argv...),
						ExactID:   p.PendingResume.ExactID,
						NeedsPick: p.PendingResume.NeedsPick,
					}
				}
				if p.TerminalAddr != "" {
					visited := map[string]bool{p.TerminalAddr: true}
					collectSubAgents(p.TerminalAddr, visited, &pv.SubAgents)
				}
				tv.Panes = append(tv.Panes, pv)
			}
			wv.Tabs = append(wv.Tabs, tv)
		}
		snap.Workspaces = append(snap.Workspaces, wv)
	}

	// Collect any remaining live unmounted standalone terminals (e.g. kept alive via `close --keep`).
	var unmounted []*hc.Terminal
	for addr, t := range s.Terminals {
		if t == nil || !t.IsLive() {
			continue
		}
		if _, isMounted := mounted[addr]; isMounted || seenSub[addr] {
			continue
		}
		unmounted = append(unmounted, t)
	}
	sort.Slice(unmounted, func(i, j int) bool {
		if unmounted[i].CreatedMs != unmounted[j].CreatedMs {
			return unmounted[i].CreatedMs < unmounted[j].CreatedMs
		}
		return unmounted[i].Address < unmounted[j].Address
	})
	for _, t := range unmounted {
		prog := programs.Resolve(t)
		word, _, msg, _, _ := EffectiveTerminalStatus(t, nil)
		name := ""
		if t.Name != nil {
			name = *t.Name
		}
		snap.Unmounted = append(snap.Unmounted, control.UnmountedTerminalView{
			Terminal:   t.Address,
			Name:       name,
			Program:    prog.Name,
			ProgramKey: prog.Key,
			IsAgent:    prog.IsAgent,
			Status:     word,
			StatusMsg:  msg,
			Cwd:        t.EffectiveCwd(),
			Pinned:     IsTerminalPinned(t),
		})
	}
	return snap
}

// AllTerminalAddrs returns all terminal addresses currently mounted in workspaces.
func (s *AppState) AllTerminalAddrs() map[string]struct{} {
	out := make(map[string]struct{})
	for _, ws := range s.Workspaces {
		for _, tab := range ws.Tabs {
			for _, pane := range tab.Panes {
				if pane.TerminalAddr != "" {
					out[pane.TerminalAddr] = struct{}{}
				}
			}
		}
	}
	return out
}

// SetToast displays a temporary toast notification.
func (s *AppState) SetToast(msg string, isError bool, dur time.Duration) {
	if dur <= 0 {
		dur = 3 * time.Second
	}
	s.Toast = &Toast{
		Message:   msg,
		IsError:   isError,
		ExpiresAt: time.Now().Add(dur),
	}
}

// ActiveToast returns the toast if it has not expired.
func (s *AppState) ActiveToast(now time.Time) *Toast {
	if s.Toast == nil || now.After(s.Toast.ExpiresAt) {
		return nil
	}
	return s.Toast
}

// PushNotification records a jumpable notification target (capped at 50).
func (s *AppState) PushNotification(target PaneLocation, status, summary string) {
	s.PushRichNotification(Notification{
		Target:  target,
		Status:  status,
		Summary: summary,
	})
}

// PushRichNotification records an enriched alert in the notification history (deduped & capped at 50).
func (s *AppState) PushRichNotification(n Notification) {
	if n.CreatedAt.IsZero() {
		n.CreatedAt = time.Now()
	}
	if n.TerminalName == "" && n.Target.TerminalAddr != "" {
		if t := s.Terminals[n.Target.TerminalAddr]; t != nil {
			n.TerminalName = t.DisplayName()
			if !n.HasProgram {
				p := programs.Resolve(t)
				if p.Name != "" {
					n.Program = p
					n.HasProgram = true
				}
			}
		} else {
			n.TerminalName = n.Target.TerminalAddr
		}
	}
	if n.WorkspaceName == "" && n.Target.WorkspaceIdx >= 0 && n.Target.WorkspaceIdx < len(s.Workspaces) {
		n.WorkspaceName = s.Workspaces[n.Target.WorkspaceIdx].Name
	}
	// Collapse any existing notification for the same terminal so notifications keep at most
	// one up-to-date row per agent/terminal (preventing duplicate idle rows for the same agent).
	if addr := n.Target.TerminalAddr; addr != "" {
		filtered := s.Notifications[:0]
		for _, existing := range s.Notifications {
			if existing.Target.TerminalAddr == addr {
				continue
			}
			filtered = append(filtered, existing)
		}
		s.Notifications = filtered
	}
	s.notifSeq++
	n.ID = s.notifSeq
	n.Read = false
	s.Notifications = append([]Notification{n}, s.Notifications...)
	if len(s.Notifications) > 50 {
		s.Notifications = s.Notifications[:50]
	}
}

// OpenLatestNotification focuses the most recent unread valid notification target
// (falling back to the newest valid history entry) and marks that terminal's alerts read.
func (s *AppState) OpenLatestNotification() bool {
	for i := range s.Notifications {
		if s.Notifications[i].Read {
			continue
		}
		if s.FocusLocation(s.Notifications[i].Target) {
			addr := s.Notifications[i].Target.TerminalAddr
			s.Notifications[i].Read = true
			if addr != "" {
				s.MarkTerminalNotificationsRead(addr)
			}
			return true
		}
	}
	for i := range s.Notifications {
		if s.FocusLocation(s.Notifications[i].Target) {
			s.Notifications[i].Read = true
			return true
		}
	}
	return false
}

// UnreadNotificationCount returns the count of unread alerts in notification history.
func (s *AppState) UnreadNotificationCount() int {
	n := 0
	for i := range s.Notifications {
		if !s.Notifications[i].Read {
			n++
		}
	}
	return n
}

// MarkTerminalNotificationsRead marks all notifications referencing terminal addr as read.
func (s *AppState) MarkTerminalNotificationsRead(addr string) {
	if addr == "" {
		return
	}
	for i := range s.Notifications {
		if s.Notifications[i].Target.TerminalAddr == addr {
			s.Notifications[i].Read = true
		}
	}
}

// DismissNotification removes the notification matching id from history.
func (s *AppState) DismissNotification(id uint64) bool {
	for i := range s.Notifications {
		if s.Notifications[i].ID == id {
			s.Notifications = append(s.Notifications[:i], s.Notifications[i+1:]...)
			return true
		}
	}
	return false
}

// ClearNotifications clears all notification history entries.
func (s *AppState) ClearNotifications() {
	s.Notifications = nil
}

// NotificationLiveStatus resolves the current live status/kind/message for a notification's
// terminal (matching HERD's EffectiveTerminalStatus), falling back to the frozen snapshot
// when the terminal carries no live OSC status (e.g. synthetic unit tests).
func (s *AppState) NotificationLiveStatus(n Notification) (status, statusKind, msg string) {
	if n.Target.TerminalAddr != "" {
		if t := s.Terminals[n.Target.TerminalAddr]; t != nil {
			_, pane, _ := s.FindPaneByTerminal(n.Target.TerminalAddr)
			if word, kind, m, _, _ := EffectiveTerminalStatus(t, pane); word != "" {
				return word, kind, m
			}
		} else if len(s.Terminals) > 0 {
			return "finished", "", ""
		}
	}
	return n.Status, n.StatusKind, n.Message
}

// NotificationLiveNames resolves the current display name and workspace name for a notification's
// terminal so renames in ship-herdr immediately appear in notifications and status banners.
func (s *AppState) NotificationLiveNames(n Notification) (termName, wsName string) {
	termName = n.TerminalName
	wsName = n.WorkspaceName
	if addr := n.Target.TerminalAddr; addr != "" {
		if loc, pane, ok := s.FindPaneByTerminal(addr); ok {
			if loc.WorkspaceIdx >= 0 && loc.WorkspaceIdx < len(s.Workspaces) {
				ws := s.Workspaces[loc.WorkspaceIdx]
				if ws.Name != "" {
					wsName = ws.Name
				}
				if loc.TabIdx >= 0 && loc.TabIdx < len(ws.Tabs) {
					tab := ws.Tabs[loc.TabIdx]
					t := s.Terminals[addr]
					if cn := TerminalCustomName(t, pane); cn != "" {
						termName = cn
					} else if tab.Layout != nil && tab.Layout.PaneCount() == 1 && tab.CustomName && tab.Name != "" {
						termName = s.TabDisplayName(tab)
					}
				}
			}
		}
		if cn := TerminalCustomName(s.Terminals[addr], nil); cn != "" && termName == n.TerminalName {
			termName = cn
		}
		if termName == "" {
			if t := s.Terminals[addr]; t != nil {
				termName = t.DisplayName()
			} else {
				termName = addr
			}
		}
	}
	return termName, wsName
}

// EnsureUnreadNotification ensures an active unread notification entry exists for addr reflecting
// its live HERD state (used on explicit mark-unread, external herdr.seen lowering, and bootstrap).
func (s *AppState) EnsureUnreadNotification(addr string) bool {
	if addr == "" {
		return false
	}
	t := s.Terminals[addr]
	if t == nil || !t.IsLive() {
		return false
	}
	loc, pane, mounted := s.FindPaneByTerminal(addr)
	if !mounted {
		loc = PaneLocation{WorkspaceIdx: -1, TabIdx: -1, TerminalAddr: addr}
	}
	word, kind, msg, _, unseen := EffectiveTerminalStatus(t, pane)
	if word == "" || word == "working" || word == "idle" {
		if seenTurn, ok := ParseSeenTurn(t); ok && t.Turn > seenTurn {
			word = "done"
		} else if unseen {
			word = "done"
		} else {
			return false
		}
	}
	termName := t.DisplayName()
	wsName := ""
	if mounted && loc.WorkspaceIdx >= 0 && loc.WorkspaceIdx < len(s.Workspaces) {
		wsName = s.Workspaces[loc.WorkspaceIdx].Name
	}
	summary := termName + ": " + word
	if msg != "" {
		summary += " — " + msg
	}
	n := Notification{
		Target:        loc,
		TerminalName:  termName,
		WorkspaceName: wsName,
		Status:        word,
		StatusKind:    kind,
		Message:       msg,
		Summary:       summary,
		CreatedAt:     time.Now(),
	}
	if p := programs.Resolve(t); p.Name != "" {
		n.Program = p
		n.HasProgram = true
	}
	s.PushRichNotification(n)
	return true
}

// SyncTerminalNotificationState reconciles notification entries for addr against its live HERD
// state (marking obsolete alerts read when a terminal resumes working, becomes idle/seen, or exits,
// and keeping unread state synced with herdr.seen).
func (s *AppState) SyncTerminalNotificationState(addr string) {
	if addr == "" {
		return
	}
	t := s.Terminals[addr]
	if t == nil || !t.IsLive() {
		s.MarkTerminalNotificationsRead(addr)
		return
	}
	_, pane, _ := s.FindPaneByTerminal(addr)
	word, kind, msg, _, unseen := EffectiveTerminalStatus(t, pane)
	switch word {
	case "working", "idle", "finished":
		s.MarkTerminalNotificationsRead(addr)
		if pane != nil && word != "working" && pane.SeenSeq < pane.LastStatusChangeSeq {
			pane.SeenSeq = pane.LastStatusChangeSeq
		}
	case "done":
		if !unseen {
			s.MarkTerminalNotificationsRead(addr)
			if pane != nil && pane.SeenSeq < pane.LastStatusChangeSeq {
				pane.SeenSeq = pane.LastStatusChangeSeq
			}
		}
	case "blocked", "error":
		// Refresh live message/kind on any active unread alert for this terminal.
		for i := range s.Notifications {
			if s.Notifications[i].Target.TerminalAddr == addr && !s.Notifications[i].Read {
				s.Notifications[i].Status = word
				s.Notifications[i].StatusKind = kind
				s.Notifications[i].Message = msg
				termName, _ := s.NotificationLiveNames(s.Notifications[i])
				summary := termName + ": " + word
				if msg != "" {
					summary += " — " + msg
				}
				s.Notifications[i].Summary = summary
				break
			}
		}
	}
}

// SyncNotificationsFromLiveTerminals reconciles all existing alerts against live terminals and
// seeds unread alerts for already-blocked/error/unseen mounted agents (e.g. on startup or reconnect).
func (s *AppState) SyncNotificationsFromLiveTerminals(focusedAddr string) {
	seenAddrs := make(map[string]bool)
	for i := range s.Notifications {
		if addr := s.Notifications[i].Target.TerminalAddr; addr != "" && !seenAddrs[addr] {
			seenAddrs[addr] = true
			s.SyncTerminalNotificationState(addr)
		}
	}
	for _, ws := range s.Workspaces {
		for _, tab := range ws.Tabs {
			if tab == nil || tab.Layout == nil {
				continue
			}
			for _, pid := range tab.Layout.PaneIDs() {
				pane := tab.Panes[pid]
				if pane == nil || pane.TerminalAddr == "" {
					continue
				}
				t := s.Terminals[pane.TerminalAddr]
				if t == nil || !t.IsLive() {
					continue
				}
				if t.Parent != nil && *t.Parent != "" {
					continue
				}
				word, _, _, _, unseen := EffectiveTerminalStatus(t, pane)
				needsAlert := word == "blocked" || word == "error" || unseen
				if !needsAlert {
					continue
				}
				if pane.TerminalAddr == focusedAddr && word != "blocked" && word != "error" {
					continue
				}
				if !s.HasUnreadNotification(pane.TerminalAddr) {
					s.EnsureUnreadNotification(pane.TerminalAddr)
				}
			}
		}
	}
}

// FilteredNotifications returns notifications matching filter ("", "unread", "blocked") and optional query.
func (s *AppState) FilteredNotifications(filter, query string) []Notification {
	f := strings.ToLower(strings.TrimSpace(filter))
	q := strings.ToLower(strings.TrimSpace(query))
	tokens := strings.Fields(q)
	out := make([]Notification, 0, len(s.Notifications))
	for _, n := range s.Notifications {
		liveStatus, liveKind, liveMsg := s.NotificationLiveStatus(n)
		switch f {
		case "unread":
			if n.Read {
				continue
			}
		case "blocked":
			if liveStatus != "blocked" {
				continue
			}
		}
		if len(tokens) > 0 {
			termName, wsName := s.NotificationLiveNames(n)
			hay := strings.ToLower(termName + " " + wsName + " " + n.TerminalName + " " + n.WorkspaceName + " " +
				liveStatus + " " + liveKind + " " + liveMsg + " " + n.Status + " " + n.StatusKind + " " + n.Message + " " + n.Summary + " " + n.Target.TerminalAddr)
			ok := true
			for _, tok := range tokens {
				if !strings.Contains(hay, tok) {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
		}
		out = append(out, n)
	}
	return out
}

// StatusPriority ranks OSC 7501 states for workspace/agent sorting & badges.
func StatusPriority(status string) int {
	switch status {
	case "blocked":
		return 6
	case "error":
		return 5
	case "working":
		return 4
	case "done":
		return 3
	case "idle":
		return 2
	case "lost":
		return 1
	default:
		return 0
	}
}

// TerminalStatus returns the normalized status word for a terminal address.
func (s *AppState) TerminalStatus(addr string) (word, kind, msg string, progress *uint8) {
	t := s.Terminals[addr]
	var pane *Pane
	if _, p, ok := s.FindPaneByTerminal(addr); ok {
		pane = p
	}
	word, kind, msg, progress, _ = EffectiveTerminalStatus(t, pane)
	return word, kind, msg, progress
}

// HasWorkingTerminal reports whether any live terminal currently has OSC 7501 state == "working".
// Used to drive the 100ms animated spinner ticker with zero idle CPU usage.
func (s *AppState) HasWorkingTerminal() bool {
	for _, t := range s.Terminals {
		if t != nil && t.IsLive() && !t.IsLost() && t.Status != nil && t.Status.State == "working" {
			return true
		}
	}
	return false
}

// BuildLauncherItems returns the ordered, filtered entries for the Quick Agent Launcher
// (Terminal shell, installed coding agents with 1..9 hotkeys, hc templates, and uninstalled hints).
func (s *AppState) BuildLauncherItems(installed map[string]bool, query string) []LauncherItem {
	q := strings.ToLower(strings.TrimSpace(query))
	matches := func(name, key, desc, kind string) bool {
		if q == "" {
			return true
		}
		hay := strings.ToLower(name + " " + key + " " + desc + " " + kind)
		for _, tok := range strings.Fields(q) {
			if !strings.Contains(hay, tok) {
				return false
			}
		}
		return true
	}

	var items []LauncherItem
	// 1. Plain shell at top (parity with herdr-app's + menu).
	shellInfo := programs.ShellInfo()
	if matches("Terminal", "shell", "interactive shell", "shell") {
		items = append(items, LauncherItem{
			Kind:        "shell",
			Key:         "shell",
			Name:        "Terminal",
			Description: "interactive shell",
			Program:     shellInfo,
			Installed:   true,
		})
	}

	// 2. Installed coding agents (assigned 1..9 quick hotkeys).
	agents := programs.StartableAgents()
	var uninstalled []programs.Info
	hotkeyNum := 0
	for _, a := range agents {
		if installed != nil && !installed[a.Key] {
			uninstalled = append(uninstalled, a)
			continue
		}
		var hk rune
		if hotkeyNum < 9 {
			hk = rune('1' + hotkeyNum)
			hotkeyNum++
		}
		cmdHint := strings.Join(a.Run, " ")
		if matches(a.Name, a.Key, cmdHint, "agent") {
			items = append(items, LauncherItem{
				Kind:        "agent",
				Key:         a.Key,
				Name:        a.Name,
				Description: cmdHint,
				Program:     a,
				Argv:        append([]string(nil), a.Run...),
				Installed:   true,
				Hotkey:      hk,
			})
		}
	}

	// 3. Configured herdr-core templates.
	for _, tpl := range s.Templates {
		tplErr := strings.TrimSpace(tpl.Error)
		desc := tpl.Description
		if desc == "" {
			desc = tpl.Command
		}
		if tplErr != "" {
			desc = "error: " + tplErr
		}
		if matches(tpl.Name, tpl.Name, desc, "template") {
			items = append(items, LauncherItem{
				Kind:        "template",
				Key:         "tpl:" + tpl.Name,
				Name:        tpl.Name,
				Description: desc,
				Error:       tplErr,
				Program:     programs.LookupByName(tpl.Name),
				Argv:        []string{tpl.Name},
				Installed:   tplErr == "",
			})
		}
	}

	// 4. Built-in native widgets (opened inside PaneWidget leaves).
	widgetSpecs := []struct {
		kind WidgetKind
		desc string
	}{
		{WidgetSpaces, "widget · workspace & tab tree"},
		{WidgetHerd, "widget · agent fleet monitor"},
		{WidgetFiles, "widget · file tree & preview"},
		{WidgetChanges, "widget · git changes & history"},
		{WidgetBoard, "widget · 4-column agent board"},
	}
	for _, ws := range widgetSpecs {
		title := WidgetTitle(ws.kind)
		if matches(title, string(ws.kind), ws.desc, "widget") {
			items = append(items, LauncherItem{
				Kind:        "widget",
				Key:         "widget:" + string(ws.kind),
				Name:        title,
				Description: ws.desc,
				Program: programs.Info{
					Key:         "widget:" + string(ws.kind),
					Name:        title,
					UnicodeIcon: WidgetIcon(ws.kind),
				},
				Installed: true,
			})
		}
	}

	// 5. Uninstalled agents (show up to 2 when unfiltered, like herdr-app, or all matches when searching).
	uninstalledShown := 0
	for _, a := range uninstalled {
		if q == "" && uninstalledShown >= 2 {
			break
		}
		if matches(a.Name, a.Key, "not installed", "agent") {
			items = append(items, LauncherItem{
				Kind:        "agent",
				Key:         a.Key,
				Name:        a.Name,
				Description: "not installed",
				Program:     a,
				Argv:        append([]string(nil), a.Run...),
				Installed:   false,
			})
			uninstalledShown++
		}
	}
	return items
}

// WorkspaceStatus returns the highest-priority status and unseen flag across all panes in ws.
func (s *AppState) WorkspaceStatus(ws *Workspace) (bestStatus string, unseen bool) {
	bestPrio := -1
	for _, tab := range ws.Tabs {
		for _, pane := range tab.Panes {
			t := s.Terminals[pane.TerminalAddr]
			st, _, _, _, u := EffectiveTerminalStatus(t, pane)
			if p := StatusPriority(st); p > bestPrio && st != "" {
				bestPrio = p
				bestStatus = st
			}
			if u {
				unseen = true
			}
		}
	}
	return bestStatus, unseen
}

// AttentionSummary counts live terminals needing attention (blocked, error, or unseen done)
// across all workspaces and returns the highest-urgency status word.
func (s *AppState) AttentionSummary() (count int, topStatus string) {
	bestPrio := -1
	seen := make(map[string]bool)
	check := func(t *hc.Terminal, pane *Pane) {
		if t == nil || !t.IsLive() || seen[t.Address] {
			return
		}
		seen[t.Address] = true
		word, _, _, _, unseen := EffectiveTerminalStatus(t, pane)
		if word == "blocked" || word == "error" || unseen {
			count++
			if p := StatusPriority(word); p > bestPrio {
				bestPrio = p
				topStatus = word
			}
		}
	}
	for _, ws := range s.Workspaces {
		for _, tab := range ws.Tabs {
			for _, pane := range tab.Panes {
				if pane != nil && pane.TerminalAddr != "" {
					check(s.Terminals[pane.TerminalAddr], pane)
				}
			}
		}
	}
	for _, t := range s.Terminals {
		if t != nil && t.IsLive() && t.Parent != nil && *t.Parent != "" {
			check(t, nil)
		}
	}
	return count, topStatus
}

// TouchTerminalActivity records the latest activity timestamp (Unix ms) for addr.
func (s *AppState) TouchTerminalActivity(addr string, ms uint64) {
	if addr == "" || ms == 0 {
		return
	}
	if s.LastActivityMs == nil {
		s.LastActivityMs = make(map[string]uint64)
	}
	if ms > s.LastActivityMs[addr] {
		s.LastActivityMs[addr] = ms
	}
}

// TerminalLastUpdatedMs resolves the most recent activity/status/creation timestamp for t.
func (s *AppState) TerminalLastUpdatedMs(t *hc.Terminal) uint64 {
	if t == nil {
		return 0
	}
	best := t.CreatedMs
	if t.StatusMs != nil && *t.StatusMs > best {
		best = *t.StatusMs
	}
	if t.FinishedMs != nil && *t.FinishedMs > best {
		best = *t.FinishedMs
	}
	if s.LastActivityMs != nil {
		if live := s.LastActivityMs[t.Address]; live > best {
			best = live
		}
	}
	return best
}

// CycleSidebarGroupBy cycles sidebar grouping: type -> agent -> machine -> none -> type.
func (s *AppState) CycleSidebarGroupBy() string {
	switch s.SidebarGroupBy {
	case "type":
		s.SidebarGroupBy = "agent"
	case "agent":
		s.SidebarGroupBy = "machine"
	case "machine":
		s.SidebarGroupBy = "none"
	default:
		s.SidebarGroupBy = "type"
	}
	s.SidebarAgentScroll = 0
	s.SelectedAgentRow = 0
	s.SelectedAgentKey = ""
	return s.SidebarGroupBy
}

// CycleSidebarSort cycles sidebar sort mode and direction through both directions
// of each mode before advancing:
// attention(desc) -> attention(asc) -> updated(desc) -> updated(asc) -> name(asc) -> name(desc) -> attention(desc).
func (s *AppState) CycleSidebarSort() (sortBy, sortDir string) {
	switch s.SidebarSortBy {
	case "updated":
		if s.SidebarSortDir != "asc" {
			s.SidebarSortDir = "asc"
		} else {
			s.SidebarSortBy = "name"
			s.SidebarSortDir = "asc"
		}
	case "name":
		if s.SidebarSortDir != "desc" {
			s.SidebarSortDir = "desc"
		} else {
			s.SidebarSortBy = "attention"
			s.SidebarSortDir = "desc"
		}
	default: // "attention"
		s.SidebarSortBy = "attention"
		if s.SidebarSortDir != "asc" {
			s.SidebarSortDir = "asc"
		} else {
			s.SidebarSortBy = "updated"
			s.SidebarSortDir = "desc"
		}
	}
	s.SidebarAgentScroll = 0
	s.SelectedAgentRow = 0
	s.SelectedAgentKey = ""
	return s.SidebarSortBy, s.SidebarSortDir
}

// ToggleSidebarSortDir flips the active sidebar sort direction between desc and asc.
func (s *AppState) ToggleSidebarSortDir() string {
	if s.SidebarSortDir == "asc" {
		s.SidebarSortDir = "desc"
	} else {
		s.SidebarSortDir = "asc"
	}
	s.SidebarAgentScroll = 0
	s.SelectedAgentRow = 0
	s.SelectedAgentKey = ""
	return s.SidebarSortDir
}

// ToggleSidebarAttentionOnly toggles filtering the lower sidebar to attention/active items.
func (s *AppState) ToggleSidebarAttentionOnly() bool {
	s.SidebarAttentionOnly = !s.SidebarAttentionOnly
	s.SidebarAgentScroll = 0
	s.SelectedAgentRow = 0
	s.SelectedAgentKey = ""
	return s.SidebarAttentionOnly
}

// IsWorkspaceExpanded reports whether workspace wsID's nested tab accordion is expanded in SPACES.
func (s *AppState) IsWorkspaceExpanded(wsID string) bool {
	if s == nil || wsID == "" || s.ExpandedWorkspaces == nil {
		return false
	}
	return s.ExpandedWorkspaces[wsID]
}

// SetWorkspaceExpanded explicitly expands or collapses workspace wsID's nested tab accordion.
func (s *AppState) SetWorkspaceExpanded(wsID string, expanded bool) {
	if s == nil || wsID == "" {
		return
	}
	if s.ExpandedWorkspaces == nil {
		s.ExpandedWorkspaces = make(map[string]bool)
	}
	if expanded {
		s.ExpandedWorkspaces[wsID] = true
	} else {
		delete(s.ExpandedWorkspaces, wsID)
		if s.SelectedWorkspace >= 0 && s.SelectedWorkspace < len(s.Workspaces) && s.Workspaces[s.SelectedWorkspace].ID == wsID {
			s.SelectedSpaceTab = -1
		}
	}
}

// ToggleWorkspaceExpanded toggles workspace wsID's nested tab accordion and returns its new state.
func (s *AppState) ToggleWorkspaceExpanded(wsID string) bool {
	next := !s.IsWorkspaceExpanded(wsID)
	s.SetWorkspaceExpanded(wsID, next)
	return next
}

// SidebarSpaceRows returns the flattened SPACES accordion rows.
//   - When >= 1 workspace is pinned, renders a collapsible `PINNED (N)` section at the top
//     and moves pinned workspaces out of the lower section (local `SPACES (M)` or machine headers).
//   - When SpacesGroupWorktrees is enabled and >= 2 unpinned workspaces share (Machine, CommonDir),
//     clusters linked worktrees below their open main checkout (with compact `↳` prefix) or under
//     a collapsible orphan repo header `⎇ <repo> (N)`.
//   - VisualIndex (1-based) numbers rendered workspace rows top-to-bottom for `1..9` quick-jump.
func (s *AppState) SidebarSpaceRows() []SidebarSpaceRow {
	if s == nil || (len(s.Workspaces) == 0 && len(s.Machines) == 0) {
		return nil
	}
	visualIdx := 0
	appendWorkspace := func(rows *[]SidebarSpaceRow, wi int, grouped, inPinned, isWTChild bool, clusterKey string) {
		ws := s.Workspaces[wi]
		expanded := s.IsWorkspaceExpanded(ws.ID) && len(ws.Tabs) > 0
		visualIdx++
		*rows = append(*rows, SidebarSpaceRow{
			Kind:                   SidebarSpaceRowWorkspace,
			WorkspaceIdx:           wi,
			TabIdx:                 -1,
			VisualIndex:            visualIdx,
			Expanded:               expanded,
			HasTabs:                len(ws.Tabs) > 0,
			Machine:                ws.Machine,
			Grouped:                grouped,
			IsPinned:               inPinned,
			IsWorktreeClusterChild: isWTChild,
			ClusterKey:             clusterKey,
		})
		if expanded {
			for ti := range ws.Tabs {
				*rows = append(*rows, SidebarSpaceRow{
					Kind:                   SidebarSpaceRowTab,
					WorkspaceIdx:           wi,
					TabIdx:                 ti,
					IsLastTab:              ti == len(ws.Tabs)-1,
					Machine:                ws.Machine,
					Grouped:                grouped,
					IsPinned:               inPinned,
					IsWorktreeClusterChild: isWTChild,
					ClusterKey:             clusterKey,
				})
			}
		}
	}

	appendClustered := func(rows *[]SidebarSpaceRow, indices []int, grouped, inPinned bool) {
		if len(indices) == 0 {
			return
		}
		// Fast path (zero allocations): skip cluster maps when clustering is disabled,
		// inside PINNED, or when no workspace in indices is a linked worktree with a CommonDir.
		hasAnyWT := false
		if s.SpacesGroupWorktrees && !inPinned && len(indices) >= 2 {
			for _, wi := range indices {
				isWT, cd := s.WorkspaceWorktreeMeta(s.Workspaces[wi])
				if isWT && cd != "" {
					hasAnyWT = true
					break
				}
			}
		}
		if !hasAnyWT {
			for _, wi := range indices {
				appendWorkspace(rows, wi, grouped, inPinned, false, "")
			}
			return
		}
		type wtCluster struct {
			machine   string
			commonDir string
			key       string
			mainIdx   int // -1 if no main checkout is open
			wtIdxs    []int
		}
		clusters := make(map[string]*wtCluster)
		for _, wi := range indices {
			ws := s.Workspaces[wi]
			isWT, cd := s.WorkspaceWorktreeMeta(ws)
			if cd == "" {
				continue
			}
			key := workspaceClusterKey(ws.Machine, cd)
			cl := clusters[key]
			if cl == nil {
				cl = &wtCluster{machine: ws.Machine, commonDir: cd, key: key, mainIdx: -1}
				clusters[key] = cl
			}
			if !isWT {
				if cl.mainIdx < 0 {
					cl.mainIdx = wi
				}
				// Extra non-worktree spaces sharing CommonDir (e.g. monorepo subdirs or
				// duplicate checkouts) remain standalone in their manual position.
			} else {
				cl.wtIdxs = append(cl.wtIdxs, wi)
			}
		}
		emitted := make(map[string]bool, len(clusters))
		for _, wi := range indices {
			ws := s.Workspaces[wi]
			isWT, cd := s.WorkspaceWorktreeMeta(ws)
			key := workspaceClusterKey(ws.Machine, cd)
			cl := clusters[key]
			// Form a cluster only when >= 1 linked worktree is paired with an open main
			// checkout OR >= 2 linked worktrees share CommonDir (orphan repo header).
			isClustered := cl != nil && ((cl.mainIdx >= 0 && len(cl.wtIdxs) >= 1) || len(cl.wtIdxs) >= 2)
			if !isClustered {
				appendWorkspace(rows, wi, grouped, false, false, "")
				continue
			}
			// Only the primary main checkout and linked worktrees join the cluster;
			// extra non-worktree spaces sharing CommonDir stay standalone right where they are.
			if !isWT && wi != cl.mainIdx {
				appendWorkspace(rows, wi, grouped, false, false, "")
				continue
			}
			if emitted[key] {
				continue
			}
			emitted[key] = true
			if cl.mainIdx >= 0 {
				appendWorkspace(rows, cl.mainIdx, grouped, false, false, key)
				for _, childIdx := range cl.wtIdxs {
					appendWorkspace(rows, childIdx, grouped, false, true, key)
				}
			} else {
				gKey := SpaceWorktreeGroupKey(cl.machine, cl.commonDir)
				collapsed := s.SidebarCollapsedGroups != nil && s.SidebarCollapsedGroups[gKey]
				*rows = append(*rows, SidebarSpaceRow{
					Kind:                    SidebarSpaceRowSectionHeader,
					WorkspaceIdx:            -1,
					TabIdx:                  -1,
					Machine:                 cl.machine,
					Grouped:                 grouped,
					Collapsed:               collapsed,
					SectionKey:              gKey,
					SectionTitle:            repoNameFromCommonDir(cl.commonDir),
					SectionCount:            len(cl.wtIdxs),
					IsWorktreeClusterHeader: true,
					ClusterKey:              key,
				})
				if !collapsed {
					for _, childIdx := range cl.wtIdxs {
						appendWorkspace(rows, childIdx, grouped, false, true, key)
					}
				}
			}
		}
	}

	pinnedCount := 0
	for _, ws := range s.Workspaces {
		if ws != nil && ws.Pinned {
			pinnedCount++
		}
	}
	hasPinned := pinnedCount > 0
	hasRemotes := s.HasRemoteMachines()
	rows := make([]SidebarSpaceRow, 0, len(s.Workspaces)*2+4)

	var unpinnedIdx []int
	if !hasPinned {
		if !hasRemotes {
			// Fast path: 0 pinned and local-only (avoid allocating partition slices).
			all := make([]int, len(s.Workspaces))
			for i := range s.Workspaces {
				all[i] = i
			}
			appendClustered(&rows, all, false, false)
			return rows
		}
		unpinnedIdx = make([]int, len(s.Workspaces))
		for i := range s.Workspaces {
			unpinnedIdx[i] = i
		}
	} else {
		pinnedIdx := make([]int, 0, pinnedCount)
		unpinnedIdx = make([]int, 0, len(s.Workspaces)-pinnedCount)
		for wi, ws := range s.Workspaces {
			if ws != nil && ws.Pinned {
				pinnedIdx = append(pinnedIdx, wi)
			} else {
				unpinnedIdx = append(unpinnedIdx, wi)
			}
		}
		collapsed := s.SidebarCollapsedGroups != nil && s.SidebarCollapsedGroups[SpacePinnedGroupKey]
		rows = append(rows, SidebarSpaceRow{
			Kind:         SidebarSpaceRowSectionHeader,
			WorkspaceIdx: -1,
			TabIdx:       -1,
			Collapsed:    collapsed,
			Grouped:      true,
			SectionKey:   SpacePinnedGroupKey,
			SectionTitle: "PINNED",
			SectionCount: len(pinnedIdx),
			IsPinned:     true,
		})
		if !collapsed {
			appendClustered(&rows, pinnedIdx, true, true)
		}
	}

	if !hasRemotes {
		if hasPinned && len(unpinnedIdx) > 0 {
			collapsed := s.SidebarCollapsedGroups != nil && s.SidebarCollapsedGroups[SpaceUnpinnedGroupKey]
			rows = append(rows, SidebarSpaceRow{
				Kind:         SidebarSpaceRowSectionHeader,
				WorkspaceIdx: -1,
				TabIdx:       -1,
				Collapsed:    collapsed,
				Grouped:      true,
				SectionKey:   SpaceUnpinnedGroupKey,
				SectionTitle: "SPACES",
				SectionCount: len(unpinnedIdx),
			})
			if !collapsed {
				appendClustered(&rows, unpinnedIdx, true, false)
			}
		} else {
			appendClustered(&rows, unpinnedIdx, false, false)
		}
		return rows
	}

	order := s.MachineOrder()
	wsByMachine := make(map[string][]int, len(order))
	for _, wi := range unpinnedIdx {
		ws := s.Workspaces[wi]
		wsByMachine[ws.Machine] = append(wsByMachine[ws.Machine], wi)
	}

	for _, mName := range order {
		indices := wsByMachine[mName]
		gKey := SpaceMachineGroupKey(mName)
		collapsed := s.SidebarCollapsedGroups != nil && s.SidebarCollapsedGroups[gKey]
		fullLbl, _ := s.MachineLabels(mName)
		title := fullLbl
		if mName == "" {
			title = "LOCAL"
		}
		rows = append(rows, SidebarSpaceRow{
			Kind:         SidebarSpaceRowMachineHeader,
			WorkspaceIdx: -1,
			TabIdx:       -1,
			Machine:      mName,
			MachineTitle: title,
			MachineState: s.MachineStateString(mName),
			MachineCount: len(indices),
			Collapsed:    collapsed,
			Grouped:      true,
			SectionKey:   gKey,
		})
		if collapsed {
			continue
		}
		appendClustered(&rows, indices, true, false)
	}
	return rows
}

// SelectedSpaceRowIndex returns the index into rows matching SelectedSpaceHeaderKey or
// (SelectedWorkspace, SelectedSpaceTab), falling back to the workspace row when collapsed.
func (s *AppState) SelectedSpaceRowIndex(rows []SidebarSpaceRow) int {
	if len(rows) == 0 {
		return 0
	}
	if s.SelectedSpaceHeaderKey != "" {
		for i, r := range rows {
			if r.IsHeader() && r.HeaderKey() == s.SelectedSpaceHeaderKey {
				return i
			}
		}
	}
	wsMatch := -1
	for i, r := range rows {
		if r.IsHeader() || r.WorkspaceIdx != s.SelectedWorkspace {
			continue
		}
		if r.Kind == SidebarSpaceRowWorkspace {
			wsMatch = i
			if s.SelectedSpaceTab < 0 {
				return i
			}
		} else if r.Kind == SidebarSpaceRowTab && r.TabIdx == s.SelectedSpaceTab {
			return i
		}
	}
	if wsMatch >= 0 {
		return wsMatch
	}
	return 0
}

// SelectSpaceRow updates SelectedSpaceHeaderKey, SelectedWorkspace, and SelectedSpaceTab from rows[idx].
func (s *AppState) SelectSpaceRow(rows []SidebarSpaceRow, idx int) {
	if len(rows) == 0 {
		s.SelectedSpaceHeaderKey = ""
		s.SelectedWorkspace = 0
		s.SelectedSpaceTab = -1
		return
	}
	if idx < 0 {
		idx = 0
	}
	if idx >= len(rows) {
		idx = len(rows) - 1
	}
	r := rows[idx]
	if r.IsHeader() {
		s.SelectedSpaceHeaderKey = r.HeaderKey()
		s.SelectedSpaceTab = -1
		return
	}
	s.SelectedSpaceHeaderKey = ""
	s.SelectedWorkspace = r.WorkspaceIdx
	if r.Kind == SidebarSpaceRowTab {
		s.SelectedSpaceTab = r.TabIdx
	} else {
		s.SelectedSpaceTab = -1
	}
}

// SidebarRowKey returns a stable identity string for a HERD sidebar row so selection stays
// anchored to the same agent or group even if rows are inserted, removed, or reordered.
func SidebarRowKey(row SidebarRow) string {
	if row.Kind == SidebarRowGroupHeader {
		return "group:" + row.GroupKey
	}
	if row.Entry.TerminalAddr != "" {
		return "entry:" + row.Entry.TerminalAddr
	}
	return ""
}

// SelectAgentRow updates SelectedAgentRow and anchors SelectedAgentKey to the row at idx.
func (s *AppState) SelectAgentRow(rows []SidebarRow, idx int) {
	if len(rows) == 0 {
		s.SelectedAgentRow = 0
		s.SelectedAgentKey = ""
		return
	}
	if idx < 0 {
		idx = 0
	}
	if idx >= len(rows) {
		idx = len(rows) - 1
	}
	s.SelectedAgentRow = idx
	s.SelectedAgentKey = SidebarRowKey(rows[idx])
}

// SyncSelectedAgentRow keeps SelectedAgentRow pointing at the row matching SelectedAgentKey
// across list updates/reorders, falling back to clamping when that row no longer exists.
func (s *AppState) SyncSelectedAgentRow(rows []SidebarRow) {
	if len(rows) == 0 {
		s.SelectedAgentRow = 0
		return
	}
	if s.SelectedAgentKey != "" {
		for i, r := range rows {
			if SidebarRowKey(r) == s.SelectedAgentKey {
				s.SelectedAgentRow = i
				return
			}
		}
	}
	if s.SelectedAgentRow < 0 {
		s.SelectedAgentRow = 0
	}
	if s.SelectedAgentRow >= len(rows) {
		s.SelectedAgentRow = len(rows) - 1
	}
	s.SelectedAgentKey = SidebarRowKey(rows[s.SelectedAgentRow])
}

// ToggleSidebarGroupCollapse collapses or expands a sidebar group header.
func (s *AppState) ToggleSidebarGroupCollapse(groupKey string) bool {
	if groupKey == "" {
		return false
	}
	if groupKey == "shelf" {
		s.SidebarShelfExpanded = !s.SidebarShelfExpanded
		return !s.SidebarShelfExpanded
	}
	if s.SidebarCollapsedGroups == nil {
		s.SidebarCollapsedGroups = make(map[string]bool)
	}
	next := !s.SidebarCollapsedGroups[groupKey]
	if next {
		s.SidebarCollapsedGroups[groupKey] = true
	} else {
		delete(s.SidebarCollapsedGroups, groupKey)
	}
	return next
}

func isEntryAttention(e AgentEntry) bool {
	if e.Pinned {
		return true
	}
	if e.Snoozed || e.Settled {
		return false
	}
	if e.Unseen {
		return true
	}
	switch e.Status {
	case "blocked", "error", "working", "done", "lost":
		return true
	}
	return false
}

// AgentEntries builds the ordered list of visible selectable agent/terminal entries
// for the sidebar Agents panel, honoring grouping, sorting, filtering, shared labels,
// and nested live child sub-agents.
func (s *AppState) AgentEntries() []AgentEntry {
	_, entries := s.SidebarLowerRows()
	return entries
}

// SidebarLowerRows returns the ordered renderable rows (including collapsible group headers
// when SidebarGroupBy is "type" or "agent") alongside the flat slice of selectable entries.
func (s *AppState) SidebarLowerRows() ([]SidebarRow, []AgentEntry) {
	type mountedRecord struct {
		wsIdx      int
		tabIdx     int
		paneID     layout.PaneID
		ws         *Workspace
		tab        *Tab
		tabDisplay string
		pane       *Pane
	}

	_, _, focused := s.FocusedPane()
	mountedByAddr := make(map[string]mountedRecord)
	var mountedOrder []mountedRecord
	for wi, ws := range s.Workspaces {
		for ti, tab := range ws.Tabs {
			tabDisplay := s.TabDisplayName(tab)
			for _, pid := range tab.Layout.PaneIDs() {
				pane := tab.Panes[pid]
				if pane == nil {
					continue
				}
				rec := mountedRecord{
					wsIdx:      wi,
					tabIdx:     ti,
					paneID:     pid,
					ws:         ws,
					tab:        tab,
					tabDisplay: tabDisplay,
					pane:       pane,
				}
				mountedByAddr[pane.TerminalAddr] = rec
				mountedOrder = append(mountedOrder, rec)
			}
		}
	}

	terminalStatusMs := func(t *hc.Terminal) uint64 {
		if t == nil {
			return 0
		}
		if t.StatusMs != nil && *t.StatusMs > 0 {
			return *t.StatusMs
		}
		if t.CreatedMs > 0 {
			return t.CreatedMs
		}
		return s.TerminalLastUpdatedMs(t)
	}

	unreadNotifs := s.unreadNotificationByAddr()
	buildMountedEntry := func(rec mountedRecord) AgentEntry {
		pane := rec.pane
		t := s.Terminals[pane.TerminalAddr]
		prog := programs.Resolve(t)
		st, kind, msg, progPct, unseen := EffectiveTerminalStatus(t, pane)
		st, msg, unseen = overlayUnreadNotification(unreadNotifs, pane.TerminalAddr, st, msg, unseen)
		isAgent := prog.IsAgent || (!prog.IsShell && t != nil && t.Status != nil) || pane.PendingResume != nil

		name := TerminalCustomName(t, pane)
		title := ""
		parent := ""
		cwd := pane.LastKnownCwd
		machine := rec.ws.Machine
		if t != nil {
			title = t.Title
			if t.Parent != nil {
				parent = *t.Parent
			}
			if c := t.EffectiveCwd(); c != "" {
				cwd = c
			}
			if idx := strings.IndexByte(t.Address, '/'); idx > 0 {
				machine = t.Address[:idx]
			}
			if name == "" {
				if rec.tab.Layout.PaneCount() == 1 && rec.tab.CustomName && rec.tab.Name != "" {
					name = rec.tabDisplay
				} else if live, ok := programs.IsTellingTitle(t.Title, t.Address, prog); ok && prog.IsAgent {
					name = live
				} else if prog.IsShell {
					if dir := folderBaseName(cwd); dir != "" && !strings.EqualFold(dir, rec.ws.Name) {
						name = dir
					} else if prog.Name != "" {
						name = prog.Name
					} else {
						name = t.DisplayName()
					}
				} else if prog.Name != "" {
					name = prog.Name
				} else {
					name = t.DisplayName()
				}
			}
		}
		if name == "" {
			name = pane.TerminalAddr
		}
		now := time.Now()
		snoozed, snoozeUntil, snoozeMode := ParseSnoozeLabel(t, st, now)
		settled := IsTerminalSettled(t, st)
		return AgentEntry{
			WorkspaceIdx:  rec.wsIdx,
			TabIdx:        rec.tabIdx,
			PaneID:        rec.paneID,
			TerminalAddr:  pane.TerminalAddr,
			Machine:       machine,
			Workspace:     rec.ws.Name,
			TabName:       rec.tabDisplay,
			PaneName:      name,
			Title:         title,
			Program:       prog,
			Status:        st,
			StatusKind:    kind,
			Message:       msg,
			Progress:      progPct,
			Unseen:        unseen,
			Active:        focused != nil && focused.ID == rec.paneID,
			Parent:        parent,
			Cwd:           cwd,
			StatusSeq:     pane.LastStatusChangeSeq,
			StatusMs:      terminalStatusMs(t),
			LastUpdatedMs: s.TerminalLastUpdatedMs(t),
			IsAgent:       isAgent,
			Pinned:        IsTerminalPinned(t),
			Snoozed:       snoozed,
			SnoozeUntil:   snoozeUntil,
			SnoozeMode:    snoozeMode,
			Settled:       settled,
			Mounted:       true,
			PendingResume: pane.PendingResume,
		}
	}

	// Build parent -> live children index across all terminals.
	childrenByParent := make(map[string][]*hc.Terminal)
	for _, t := range s.Terminals {
		if t == nil || !t.IsLive() || t.Parent == nil || *t.Parent == "" || *t.Parent == t.Address {
			continue
		}
		childrenByParent[*t.Parent] = append(childrenByParent[*t.Parent], t)
	}
	for p := range childrenByParent {
		kids := childrenByParent[p]
		sort.Slice(kids, func(i, j int) bool {
			if kids[i].CreatedMs != kids[j].CreatedMs {
				return kids[i].CreatedMs < kids[j].CreatedMs
			}
			return kids[i].Address < kids[j].Address
		})
	}

	buildUnmountedSubEntry := func(k *hc.Terminal) AgentEntry {
		prog := programs.Resolve(k)
		st, kind, msg, progPct, _ := EffectiveTerminalStatus(k, nil)
		isAgent := prog.IsAgent || (!prog.IsShell && k.Status != nil)
		// Per herdr-app/defaults/mods/agents/main.js: an unmounted sub-agent's error
		// counts as blocked; its done counts as idle (it reports to its parent).
		if st == "error" {
			st = "blocked"
		} else if st == "done" {
			st = "idle"
		}
		name := TerminalCustomName(k, nil)
		if name != "" {
			// Explicit user-chosen ship.name label takes precedence.
		} else if k.Name != nil && *k.Name != "" {
			name = *k.Name
		} else if k.Template != nil && *k.Template != "" {
			name = *k.Template
		} else if live, ok := programs.IsTellingTitle(k.Title, k.Address, prog); ok && prog.IsAgent {
			name = live
		} else if prog.Name != "" {
			name = prog.Name
		} else {
			name = k.DisplayName()
		}
		machine := ""
		if idx := strings.IndexByte(k.Address, '/'); idx > 0 {
			machine = k.Address[:idx]
		}
		parent := ""
		if k.Parent != nil {
			parent = *k.Parent
		}
		return AgentEntry{
			WorkspaceIdx:  -1,
			TabIdx:        -1,
			PaneID:        0,
			TerminalAddr:  k.Address,
			Machine:       machine,
			PaneName:      name,
			Title:         k.Title,
			Program:       prog,
			Status:        st,
			StatusKind:    kind,
			Message:       msg,
			Progress:      progPct,
			Parent:        parent,
			Cwd:           k.EffectiveCwd(),
			StatusMs:      terminalStatusMs(k),
			LastUpdatedMs: s.TerminalLastUpdatedMs(k),
			IsAgent:       isAgent,
			Pinned:        IsTerminalPinned(k),
			Mounted:       false,
		}
	}

	var collectSubTree func(parentAddr string, lead []string, visited map[string]bool) []AgentEntry
	collectSubTree = func(parentAddr string, lead []string, visited map[string]bool) []AgentEntry {
		if len(lead) >= 8 {
			return nil
		}
		kids := childrenByParent[parentAddr]
		if len(kids) == 0 {
			return nil
		}
		var out []AgentEntry
		for i, k := range kids {
			if visited[k.Address] {
				continue
			}
			visited[k.Address] = true
			last := i == len(kids)-1
			connector := "├ "
			nextSeg := "│ "
			if last {
				connector = "└ "
				nextSeg = "  "
			}
			prefix := strings.Join(lead, "") + connector

			var e AgentEntry
			if rec, ok := mountedByAddr[k.Address]; ok {
				e = buildMountedEntry(rec)
			} else {
				e = buildUnmountedSubEntry(k)
			}
			e.IsSubAgent = true
			e.Depth = len(lead) + 1
			e.TreePrefix = prefix
			out = append(out, e)

			nextLead := make([]string, len(lead)+1)
			copy(nextLead, lead)
			nextLead[len(lead)] = nextSeg
			out = append(out, collectSubTree(k.Address, nextLead, visited)...)
		}
		return out
	}

	// Collect all mounted entries first to detect which mounted sub-agents are nested under another mounted parent.
	mountedEntries := make([]AgentEntry, 0, len(mountedOrder))
	nestedAddrs := make(map[string]bool)
	for _, rec := range mountedOrder {
		e := buildMountedEntry(rec)
		mountedEntries = append(mountedEntries, e)
		visited := map[string]bool{e.TerminalAddr: true}
		for _, sub := range collectSubTree(e.TerminalAddr, nil, visited) {
			nestedAddrs[sub.TerminalAddr] = true
		}
	}

	type topNode struct {
		entry     AgentEntry
		children  []AgentEntry
		weight    int
		updatedMs uint64
		isAgent   bool
		hasAttent bool
	}
	nodes := make([]topNode, 0, len(mountedEntries))
	for _, e := range mountedEntries {
		// Deduplicate mounted sub-agents already nested under their parent (unless pinned).
		if nestedAddrs[e.TerminalAddr] && !e.Pinned {
			continue
		}
		visited := map[string]bool{e.TerminalAddr: true}
		kids := collectSubTree(e.TerminalAddr, nil, visited)
		w := agentSortWeight(e)
		upd := e.LastUpdatedMs
		hasAtt := isEntryAttention(e)
		for _, c := range kids {
			if cw := subAgentUrgencyWeight(c); cw > w {
				w = cw
			}
			if c.LastUpdatedMs > upd {
				upd = c.LastUpdatedMs
			}
			if isEntryAttention(c) {
				hasAtt = true
			}
		}
		if s.SidebarAttentionOnly && !hasAtt {
			continue
		}
		nodes = append(nodes, topNode{
			entry:     e,
			children:  kids,
			weight:    w,
			updatedMs: upd,
			isAgent:   e.IsAgent,
			hasAttent: hasAtt,
		})
	}

	sortBy := s.SidebarSortBy
	if sortBy == "" {
		sortBy = "attention"
	}
	asc := s.SidebarSortDir == "asc"

	sortTopNodes := func(list []topNode) {
		sort.SliceStable(list, func(i, j int) bool {
			a, b := list[i], list[j]
			if a.entry.Pinned != b.entry.Pinned {
				return a.entry.Pinned
			}
			switch sortBy {
			case "updated":
				if a.updatedMs != b.updatedMs {
					if asc {
						return a.updatedMs < b.updatedMs
					}
					return a.updatedMs > b.updatedMs
				}
				na, nb := strings.ToLower(a.entry.PaneName), strings.ToLower(b.entry.PaneName)
				if na != nb {
					return na < nb
				}
				return a.entry.TerminalAddr < b.entry.TerminalAddr
			case "name":
				na, nb := strings.ToLower(a.entry.PaneName), strings.ToLower(b.entry.PaneName)
				if na != nb {
					if asc {
						return na < nb
					}
					return na > nb
				}
				wa, wb := strings.ToLower(a.entry.Workspace), strings.ToLower(b.entry.Workspace)
				if wa != wb {
					if asc {
						return wa < wb
					}
					return wa > wb
				}
				return a.entry.TabIdx < b.entry.TabIdx
			default: // "attention"
				if a.weight != b.weight {
					if asc {
						return a.weight < b.weight
					}
					return a.weight > b.weight
				}
				// Tie-break stably by structural position (never raw streaming PTY activity),
				// so multiple simultaneously working agents never leapfrog each other in HERD.
				if a.entry.WorkspaceIdx != b.entry.WorkspaceIdx {
					return a.entry.WorkspaceIdx < b.entry.WorkspaceIdx
				}
				if a.entry.TabIdx != b.entry.TabIdx {
					return a.entry.TabIdx < b.entry.TabIdx
				}
				if a.entry.PaneID != b.entry.PaneID {
					return a.entry.PaneID < b.entry.PaneID
				}
				return a.entry.TerminalAddr < b.entry.TerminalAddr
			}
		})
	}

	var rows []SidebarRow
	var entries []AgentEntry
	appendNode := func(n topNode) {
		idx := len(entries)
		entries = append(entries, n.entry)
		rows = append(rows, SidebarRow{Kind: SidebarRowEntry, EntryIndex: idx, Entry: n.entry})
		for _, ch := range n.children {
			cidx := len(entries)
			entries = append(entries, ch)
			rows = append(rows, SidebarRow{Kind: SidebarRowEntry, EntryIndex: cidx, Entry: ch})
		}
	}
	countGroupEntries := func(list []topNode) int {
		total := 0
		for _, n := range list {
			total += 1 + len(n.children)
		}
		return total
	}
	appendGroup := func(key, title string, prog programs.Info, hasProg bool, list []topNode) {
		if len(list) == 0 {
			return
		}
		sortTopNodes(list)
		collapsed := s.SidebarCollapsedGroups != nil && s.SidebarCollapsedGroups[key]
		rows = append(rows, SidebarRow{
			Kind:         SidebarRowGroupHeader,
			GroupKey:     key,
			GroupTitle:   title,
			GroupProgram: prog,
			HasProgram:   hasProg,
			GroupCount:   countGroupEntries(list),
			Collapsed:    collapsed,
			EntryIndex:   -1,
		})
		if collapsed {
			return
		}
		for _, n := range list {
			appendNode(n)
		}
	}

	var activeNodes, shelvedNodes []topNode
	for _, n := range nodes {
		if !n.entry.Pinned && (n.entry.Snoozed || n.entry.Settled) {
			shelvedNodes = append(shelvedNodes, n)
		} else {
			activeNodes = append(activeNodes, n)
		}
	}
	nodes = activeNodes

	groupBy := s.SidebarGroupBy
	if groupBy == "" {
		groupBy = "type"
	}

	switch groupBy {
	case "none":
		sortTopNodes(nodes)
		for _, n := range nodes {
			appendNode(n)
		}
	case "agent":
		var pinnedNodes, restNodes []topNode
		for _, n := range nodes {
			if n.entry.Pinned {
				pinnedNodes = append(pinnedNodes, n)
			} else {
				restNodes = append(restNodes, n)
			}
		}
		appendGroup("pinned", "PINNED", programs.Info{}, false, pinnedNodes)

		type agentBucket struct {
			key       string
			title     string
			prog      programs.Info
			nodes     []topNode
			hasPinned bool
			maxWeight int
			maxUpd    uint64
		}
		buckets := make(map[string]*agentBucket)
		var bucketList []*agentBucket
		var termNodes []topNode

		for _, n := range restNodes {
			if !n.isAgent {
				termNodes = append(termNodes, n)
				continue
			}
			k := strings.ToLower(strings.TrimSpace(n.entry.Program.Key))
			title := strings.TrimSpace(n.entry.Program.Name)
			if k == "" || k == "shell" || k == "prog" {
				k = "agent"
				title = "Agents"
			}
			if title == "" {
				title = strings.ToUpper(k)
			}
			b, ok := buckets[k]
			if !ok {
				b = &agentBucket{
					key:   "agent:" + k,
					title: strings.ToUpper(title),
					prog:  n.entry.Program,
				}
				buckets[k] = b
				bucketList = append(bucketList, b)
			}
			b.nodes = append(b.nodes, n)
			if n.entry.Pinned {
				b.hasPinned = true
			}
			if n.weight > b.maxWeight {
				b.maxWeight = n.weight
			}
			if n.updatedMs > b.maxUpd {
				b.maxUpd = n.updatedMs
			}
		}

		sort.SliceStable(bucketList, func(i, j int) bool {
			a, b := bucketList[i], bucketList[j]
			if a.hasPinned != b.hasPinned {
				return a.hasPinned
			}
			switch sortBy {
			case "updated":
				if a.maxUpd != b.maxUpd {
					if asc {
						return a.maxUpd < b.maxUpd
					}
					return a.maxUpd > b.maxUpd
				}
				return a.title < b.title
			case "name":
				if a.title != b.title {
					if asc {
						return a.title < b.title
					}
					return a.title > b.title
				}
				return a.key < b.key
			default: // "attention"
				if a.maxWeight != b.maxWeight {
					if asc {
						return a.maxWeight < b.maxWeight
					}
					return a.maxWeight > b.maxWeight
				}
				return a.title < b.title
			}
		})

		for _, b := range bucketList {
			appendGroup(b.key, b.title, b.prog, true, b.nodes)
		}
		appendGroup("terminals", "TERMINALS", programs.ShellInfo(), false, termNodes)

	case "machine":
		var pinnedNodes []topNode
		byMachine := make(map[string][]topNode)
		for _, n := range nodes {
			if n.entry.Pinned {
				pinnedNodes = append(pinnedNodes, n)
				continue
			}
			byMachine[n.entry.Machine] = append(byMachine[n.entry.Machine], n)
		}
		appendGroup("pinned", "PINNED", programs.Info{}, false, pinnedNodes)
		order := s.MachineOrder()
		seen := make(map[string]bool, len(order))
		for _, mName := range order {
			seen[mName] = true
			list := byMachine[mName]
			if len(list) == 0 {
				continue
			}
			title := "LOCAL"
			gKey := "machine:local"
			if mName != "" {
				fullLbl, _ := s.MachineLabels(mName)
				title = fullLbl
				gKey = "machine:" + mName
			}
			appendGroup(gKey, title, programs.Info{}, false, list)
		}
		// Include any extra machine names present on live nodes not already in MachineOrder.
		var extraMachines []string
		for mName := range byMachine {
			if !seen[mName] {
				extraMachines = append(extraMachines, mName)
			}
		}
		sort.Strings(extraMachines)
		for _, mName := range extraMachines {
			fullLbl, _ := s.MachineLabels(mName)
			appendGroup("machine:"+mName, fullLbl, programs.Info{}, false, byMachine[mName])
		}

	default: // "type": PINNED (when non-empty) + AGENTS + TERMINALS
		var pinnedNodes, agentNodes, termNodes []topNode
		for _, n := range nodes {
			if n.entry.Pinned {
				pinnedNodes = append(pinnedNodes, n)
			} else if n.isAgent {
				agentNodes = append(agentNodes, n)
			} else {
				termNodes = append(termNodes, n)
			}
		}
		appendGroup("pinned", "PINNED", programs.Info{}, false, pinnedNodes)
		appendGroup("agents", "AGENTS", programs.Info{}, false, agentNodes)
		appendGroup("terminals", "TERMINALS", programs.ShellInfo(), false, termNodes)
	}

	if len(shelvedNodes) > 0 {
		sortTopNodes(shelvedNodes)
		collapsed := !s.SidebarShelfExpanded
		rows = append(rows, SidebarRow{
			Kind:       SidebarRowGroupHeader,
			GroupKey:   "shelf",
			GroupTitle: "SHELVED",
			GroupCount: countGroupEntries(shelvedNodes),
			Collapsed:  collapsed,
			EntryIndex: -1,
		})
		if !collapsed {
			for _, n := range shelvedNodes {
				appendNode(n)
			}
		}
	}

	return rows, entries
}

// BoardColumn represents one column in the live 4-column Agent Kanban Board View.
type BoardColumn struct {
	Key        string // "needs_you", "working", "done", "idle"
	Title      string // "Needs You", "Working", "Done", "Idle"
	ShortTitle string // "Needs", "Work", "Done", "Idle"
	Entries    []AgentEntry
}

func (s *AppState) unreadNotificationByAddr() map[string]Notification {
	if s == nil || len(s.Notifications) == 0 {
		return nil
	}
	byAddr := make(map[string]Notification)
	for _, n := range s.Notifications {
		if n.Read || n.Target.TerminalAddr == "" {
			continue
		}
		if _, exists := byAddr[n.Target.TerminalAddr]; !exists {
			byAddr[n.Target.TerminalAddr] = n
		}
	}
	return byAddr
}

func overlayUnreadNotification(byAddr map[string]Notification, addr, st, msg string, unseen bool) (string, string, bool) {
	if len(byAddr) == 0 || addr == "" {
		return st, msg, unseen
	}
	n, ok := byAddr[addr]
	if !ok {
		return st, msg, unseen
	}
	unseen = true
	if msg == "" {
		if m := strings.TrimSpace(n.Message); m != "" {
			msg = m
		} else if sum := strings.TrimSpace(n.Summary); sum != "" {
			msg = sum
		}
	}
	if (st == "" || st == "idle") && (n.Status == "error" || n.Status == "blocked") {
		st = n.Status
	}
	return st, msg, unseen
}

// BuildBoardColumns snapshots all live agents (or all terminals when showAll is true, or
// automatically when zero agents exist) into 4 Kanban columns: Needs You | Working | Done | Idle.
// Snoozed and settled entries are counted in shelvedCount and omitted unless showShelved is true.
func (s *AppState) BuildBoardColumns(now time.Time, showShelved, showAll bool) ([4]BoardColumn, int) {
	cols := [4]BoardColumn{
		{Key: "needs_you", Title: "Needs You", ShortTitle: "Needs"},
		{Key: "working", Title: "Working", ShortTitle: "Work"},
		{Key: "done", Title: "Done", ShortTitle: "Done"},
		{Key: "idle", Title: "Idle", ShortTitle: "Idle"},
	}
	if s == nil {
		return cols, 0
	}

	// Index latest unread notification per terminal so synthetic alerts (such as
	// failed first_message or output-watch matches) remain visible in HERD & Board.
	unreadNotifByAddr := s.unreadNotificationByAddr()

	// Collect all mounted panes (including shelved) directly without sidebar attention/collapse filters.
	_, _, focused := s.FocusedPane()
	var allEntries []AgentEntry
	agentCount := 0
	for wi, ws := range s.Workspaces {
		for ti, tab := range ws.Tabs {
			tabDisplay := s.TabDisplayName(tab)
			for _, pid := range tab.Layout.PaneIDs() {
				pane := tab.Panes[pid]
				if pane == nil || pane.TerminalAddr == "" {
					continue
				}
				t := s.Terminals[pane.TerminalAddr]
				if t != nil && !t.IsLive() {
					continue
				}
				prog := programs.Resolve(t)
				st, kind, msg, progPct, unseen := EffectiveTerminalStatus(t, pane)
				st, msg, unseen = overlayUnreadNotification(unreadNotifByAddr, pane.TerminalAddr, st, msg, unseen)
				isAgent := prog.IsAgent || (!prog.IsShell && t != nil && t.Status != nil) || pane.PendingResume != nil
				if isAgent || st == "blocked" || st == "error" || st == "working" || st == "done" {
					agentCount++
				}
				name := TerminalCustomName(t, pane)
				title := ""
				cwd := pane.LastKnownCwd
				machine := ws.Machine
				var statusMs uint64
				if t != nil {
					title = t.Title
					if c := t.EffectiveCwd(); c != "" {
						cwd = c
					}
					if idx := strings.IndexByte(t.Address, '/'); idx > 0 {
						machine = t.Address[:idx]
					}
					if t.StatusMs != nil && *t.StatusMs > 0 {
						statusMs = *t.StatusMs
					} else if t.CreatedMs > 0 {
						statusMs = t.CreatedMs
					}
					if name == "" {
						if tab.Layout.PaneCount() == 1 && tab.CustomName && tab.Name != "" {
							name = tabDisplay
						} else if live, ok := programs.IsTellingTitle(t.Title, t.Address, prog); ok && prog.IsAgent {
							name = live
						} else if prog.Name != "" {
							name = prog.Name
						} else {
							name = t.DisplayName()
						}
					}
				}
				if name == "" {
					name = pane.TerminalAddr
				}
				snoozed, snoozeUntil, snoozeMode := ParseSnoozeLabel(t, st, now)
				settled := IsTerminalSettled(t, st)
				allEntries = append(allEntries, AgentEntry{
					WorkspaceIdx:  wi,
					TabIdx:        ti,
					PaneID:        pid,
					TerminalAddr:  pane.TerminalAddr,
					Machine:       machine,
					Workspace:     ws.Name,
					TabName:       tabDisplay,
					PaneName:      name,
					Title:         title,
					Program:       prog,
					Status:        st,
					StatusKind:    kind,
					Message:       msg,
					Progress:      progPct,
					Unseen:        unseen,
					Active:        focused != nil && focused.ID == pid,
					Cwd:           cwd,
					StatusMs:      statusMs,
					LastUpdatedMs: s.TerminalLastUpdatedMs(t),
					IsAgent:       isAgent,
					Pinned:        IsTerminalPinned(t),
					Snoozed:       snoozed,
					SnoozeUntil:   snoozeUntil,
					SnoozeMode:    snoozeMode,
					Settled:       settled,
					Mounted:       true,
					PendingResume: pane.PendingResume,
				})
			}
		}
	}

	includeShells := showAll || agentCount == 0
	shelvedCount := 0
	for _, e := range allEntries {
		if !includeShells && !e.IsAgent && e.Status != "blocked" && e.Status != "error" && e.Status != "working" && e.Status != "done" {
			continue
		}
		isShelved := !e.Pinned && (e.Snoozed || e.Settled)
		if isShelved {
			shelvedCount++
			if !showShelved {
				continue
			}
		}
		switch e.Status {
		case "blocked", "error", "lost":
			cols[0].Entries = append(cols[0].Entries, e)
		case "working":
			cols[1].Entries = append(cols[1].Entries, e)
		case "done":
			cols[2].Entries = append(cols[2].Entries, e)
		default:
			cols[3].Entries = append(cols[3].Entries, e)
		}
	}

	// Keep pinned cards first, non-shelved ahead of shelved, and preserve stable structural order.
	for i := range cols {
		sort.SliceStable(cols[i].Entries, func(a, b int) bool {
			ea, eb := cols[i].Entries[a], cols[i].Entries[b]
			if ea.Pinned != eb.Pinned {
				return ea.Pinned
			}
			sa := !ea.Pinned && (ea.Snoozed || ea.Settled)
			sb := !eb.Pinned && (eb.Snoozed || eb.Settled)
			if sa != sb {
				return !sa
			}
			if i == 0 && ea.Status != eb.Status {
				// Blocked ahead of error ahead of lost.
				rank := func(st string) int {
					switch st {
					case "blocked":
						return 0
					case "error":
						return 1
					default:
						return 2
					}
				}
				return rank(ea.Status) < rank(eb.Status)
			}
			return false
		})
	}
	return cols, shelvedCount
}

// FilterBoardColumns filters all 4 Agent Board columns by whitespace-separated case-insensitive
// tokens across pane name, program key/name, terminal address, workspace, tab name, status, and
// status message. Returns the filtered columns, matched count, and unfiltered total count.
func FilterBoardColumns(cols [4]BoardColumn, query string) (filtered [4]BoardColumn, matched int, total int) {
	for ci := 0; ci < 4; ci++ {
		total += len(cols[ci].Entries)
	}
	q := strings.TrimSpace(strings.ToLower(query))
	if q == "" {
		return cols, total, total
	}
	tokens := strings.Fields(q)
	for ci := 0; ci < 4; ci++ {
		filtered[ci] = BoardColumn{
			Key:   cols[ci].Key,
			Title: cols[ci].Title,
		}
		for _, e := range cols[ci].Entries {
			hay := strings.ToLower(strings.Join([]string{
				e.PaneName,
				e.Program.Key,
				e.Program.Name,
				e.TerminalAddr,
				e.Workspace,
				e.TabName,
				e.Status,
				e.Message,
			}, " "))
			ok := true
			for _, tok := range tokens {
				if !strings.Contains(hay, tok) {
					ok = false
					break
				}
			}
			if ok {
				filtered[ci].Entries = append(filtered[ci].Entries, e)
				matched++
			}
		}
	}
	return filtered, matched, total
}

func subAgentUrgencyWeight(c AgentEntry) int {
	// A helper's done is its own row's news: it doesn't pull a working parent out of working.
	if c.Status == "done" {
		return 50
	}
	return agentSortWeight(c)
}

func agentSortWeight(e AgentEntry) int {
	switch e.Status {
	case "blocked":
		return 100
	case "error":
		return 90
	case "working":
		return 80
	case "done":
		if e.Unseen {
			return 75
		}
		return 60
	case "idle":
		return 50
	case "lost":
		return 40
	default:
		if e.PendingResume != nil {
			return 45
		}
		if e.Program.IsAgent {
			return 30
		}
		return 10
	}
}

// AgentEntryAt returns the idx-th entry in AgentEntries (0-based).
func (s *AppState) AgentEntryAt(idx int) (AgentEntry, bool) {
	entries := s.AgentEntries()
	if idx < 0 || idx >= len(entries) {
		return AgentEntry{}, false
	}
	return entries[idx], true
}

// FocusAgent focuses the index-th entry in AgentEntries (0-based).
// If the entry is an unmounted live sub-agent, it splits it vertically beside its parent pane.
func (s *AppState) FocusAgent(idx int) bool {
	e, ok := s.AgentEntryAt(idx)
	if !ok {
		return false
	}
	if !e.Mounted {
		_, mounted := s.MountSubAgent(e.Parent, e.TerminalAddr)
		return mounted
	}
	return s.FocusLocation(PaneLocation{
		WorkspaceIdx: e.WorkspaceIdx,
		TabIdx:       e.TabIdx,
		PaneID:       e.PaneID,
		TerminalAddr: e.TerminalAddr,
	})
}

// CycleAgent moves focus to the next (+1) or previous (-1) entry in AgentEntries.
func (s *AppState) CycleAgent(delta int) bool {
	entries := s.AgentEntries()
	if len(entries) == 0 {
		return false
	}
	curIdx := -1
	for i, e := range entries {
		if e.Active {
			curIdx = i
			break
		}
	}
	next := 0
	if curIdx >= 0 {
		next = (curIdx + delta + len(entries)) % len(entries)
	}
	return s.FocusAgent(next)
}

// ModelsForLauncherItem returns the ordered model preset list for a launcher item,
// preferring user-configured [agent_models] entries over built-in catalog presets.
// Returns nil when the item is not an agent with a verified model CLI flag.
func ModelsForLauncherItem(cfg config.Config, it LauncherItem) []string {
	if it.Kind != "agent" || it.Program.ModelFlag == "" {
		return nil
	}
	var keys []string
	if it.Program.Key != "" {
		keys = append(keys, it.Program.Key)
	}
	if len(it.Argv) > 0 && it.Argv[0] != "" {
		keys = append(keys, it.Argv[0])
	}
	if configured := cfg.ConfiguredModelsForAgent(keys...); len(configured) > 0 {
		return configured
	}
	if len(it.Program.Models) > 0 {
		return append([]string(nil), it.Program.Models...)
	}
	return nil
}

// BuildNavigatorItems returns fuzzy-filtered items across workspaces, tabs, panes, and unmounted live terminals.
func (s *AppState) BuildNavigatorItems(query string) []NavigatorItem {
	var all []NavigatorItem
	mounted := s.AllTerminalAddrs()

	for wi, ws := range s.Workspaces {
		wsStatus, _ := s.WorkspaceStatus(ws)
		sub := ws.Cwd
		if ws.Machine != "" {
			sub = MaskTargetIP(ws.Machine) + " · " + sub
		}
		all = append(all, NavigatorItem{
			Kind:         "workspace",
			Label:        MaskTargetIP(ws.Name),
			Sublabel:     sub,
			Status:       wsStatus,
			WorkspaceIdx: wi,
			TabIdx:       ws.ActiveTab,
		})
		for ti, tab := range ws.Tabs {
			tabDisplay := s.TabDisplayName(tab)
			for _, pid := range tab.Layout.PaneIDs() {
				pane := tab.Panes[pid]
				if pane == nil {
					continue
				}
				t := s.Terminals[pane.TerminalAddr]
				prog := programs.Resolve(t)
				st, _, msg, _ := s.TerminalStatus(pane.TerminalAddr)
				label := pane.CustomName
				if label == "" {
					if prog.Name != "" {
						label = prog.Name
					} else if t != nil {
						label = t.DisplayName()
					} else {
						label = pane.TerminalAddr
					}
				}
				label = MaskTargetIP(label)
				sublabel := MaskTargetIP(ws.Name) + " / " + tabDisplay + " (" + MaskTargetIP(pane.TerminalAddr) + ")"
				if msg != "" {
					sublabel += " — " + MaskTargetIP(msg)
				}
				all = append(all, NavigatorItem{
					Kind:         "pane",
					Label:        label,
					Sublabel:     sublabel,
					Status:       st,
					Program:      prog,
					HasProgram:   true,
					WorkspaceIdx: wi,
					TabIdx:       ti,
					PaneID:       pid,
					TerminalAddr: pane.TerminalAddr,
				})
			}
		}
	}

	// Include live hc terminals not currently mounted in any pane so the user can attach/adopt them.
	var unmounted []string
	for addr, t := range s.Terminals {
		if t.IsLive() {
			if _, ok := mounted[addr]; !ok {
				unmounted = append(unmounted, addr)
			}
		}
	}
	sort.Strings(unmounted)
	for _, addr := range unmounted {
		t := s.Terminals[addr]
		prog := programs.Resolve(t)
		st, _, _, _ := s.TerminalStatus(addr)
		all = append(all, NavigatorItem{
			Kind:         "terminal",
			Label:        prog.Name + " [" + MaskTargetIP(addr) + "]",
			Sublabel:     "unmounted · " + t.EffectiveCwd(),
			Status:       st,
			Program:      prog,
			HasProgram:   true,
			TerminalAddr: addr,
		})
	}

	if strings.TrimSpace(query) == "" {
		return all
	}
	var filtered []NavigatorItem
	for _, item := range all {
		haystack := item.Kind + " " + item.Label + " " + item.Sublabel + " " + item.Status + " " + item.Program.Key + " " + item.Program.Name
		if FuzzyMatch(haystack, query) {
			filtered = append(filtered, item)
		}
	}
	return filtered
}

// FuzzyMatch returns true if every rune of query appears in text in order (case-insensitive).
func FuzzyMatch(text, query string) bool {
	if query == "" {
		return true
	}
	tl := []rune(strings.ToLower(text))
	ql := []rune(strings.ToLower(query))
	ti := 0
	for _, qr := range ql {
		found := false
		for ti < len(tl) {
			if tl[ti] == qr {
				ti++
				found = true
				break
			}
			ti++
		}
		if !found {
			return false
		}
	}
	return true
}
