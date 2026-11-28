package state

import (
	"fmt"
	"strings"

	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/programs"
)

// BreakFocusedPaneToTab breaks the currently focused split pane out into a new tab in the active workspace.
func (s *AppState) BreakFocusedPaneToTab() (*Tab, *Pane, PaneLocation, bool) {
	ws, tab, pane := s.FocusedPane()
	if ws == nil || tab == nil || pane == nil {
		return nil, nil, PaneLocation{}, false
	}
	return s.BreakPaneToTab(PaneLocation{
		WorkspaceIdx: s.ActiveWorkspace,
		TabIdx:       ws.ActiveTab,
		PaneID:       pane.ID,
		TerminalAddr: pane.TerminalAddr,
	})
}

// BreakPaneToTab detaches a pane from a multi-pane split tab and moves it into a newly created tab
// right after its source tab in the same workspace, preserving its PaneID and metadata losslessly.
func (s *AppState) BreakPaneToTab(loc PaneLocation) (*Tab, *Pane, PaneLocation, bool) {
	if loc.WorkspaceIdx < 0 || loc.WorkspaceIdx >= len(s.Workspaces) {
		return nil, nil, PaneLocation{}, false
	}
	ws := s.Workspaces[loc.WorkspaceIdx]
	if loc.TabIdx < 0 || loc.TabIdx >= len(ws.Tabs) {
		return nil, nil, PaneLocation{}, false
	}
	srcTab := ws.Tabs[loc.TabIdx]
	if srcTab == nil || srcTab.Layout == nil || srcTab.Layout.PaneCount() <= 1 {
		return nil, nil, PaneLocation{}, false
	}
	pane := srcTab.Panes[loc.PaneID]
	if pane == nil || !srcTab.Layout.Contains(pane.ID) {
		return nil, nil, PaneLocation{}, false
	}

	s.recordLastFocused()
	if !srcTab.Layout.ClosePane(pane.ID) {
		return nil, nil, PaneLocation{}, false
	}
	delete(srcTab.Panes, pane.ID)
	srcTab.Zoomed = false
	if srcTab.Layout.PaneCount() <= 1 {
		srcTab.Broadcast = false
	}

	newTab := &Tab{
		ID:          s.nextID("tab"),
		Name:        strings.TrimSpace(pane.CustomName),
		CustomName:  strings.TrimSpace(pane.CustomName) != "",
		SourceTabID: s.newSharedID("ship-tb", ws.Machine),
		Layout:      layout.NewTileLayoutWithPane(pane.ID),
		Panes:       map[layout.PaneID]*Pane{pane.ID: pane},
	}

	insertIdx := loc.TabIdx + 1
	ws.Tabs = append(ws.Tabs, nil)
	copy(ws.Tabs[insertIdx+1:], ws.Tabs[insertIdx:])
	ws.Tabs[insertIdx] = newTab
	ws.ActiveTab = insertIdx
	ws.TabScrollManual = false
	s.ActiveWorkspace = loc.WorkspaceIdx
	s.SelectedWorkspace = loc.WorkspaceIdx
	s.StateDirty = true

	dstLoc := PaneLocation{
		WorkspaceIdx: loc.WorkspaceIdx,
		TabIdx:       insertIdx,
		PaneID:       pane.ID,
		TerminalAddr: pane.TerminalAddr,
	}
	return newTab, pane, dstLoc, true
}

// MovePaneToTab detaches src pane from its current tab and inserts it into dstWSIdx/dstTabIdx as a split
// along dir, collapsing an empty source tab/workspace if needed without killing the underlying terminal.
func (s *AppState) MovePaneToTab(src PaneLocation, dstWSIdx, dstTabIdx int, dir layout.SplitDir) (PaneLocation, bool) {
	if src.WorkspaceIdx < 0 || src.WorkspaceIdx >= len(s.Workspaces) {
		return PaneLocation{}, false
	}
	if dstWSIdx < 0 || dstWSIdx >= len(s.Workspaces) {
		return PaneLocation{}, false
	}
	srcWS := s.Workspaces[src.WorkspaceIdx]
	dstWS := s.Workspaces[dstWSIdx]
	if src.TabIdx < 0 || src.TabIdx >= len(srcWS.Tabs) {
		return PaneLocation{}, false
	}
	if dstTabIdx < 0 || dstTabIdx >= len(dstWS.Tabs) {
		return PaneLocation{}, false
	}
	if src.WorkspaceIdx == dstWSIdx && src.TabIdx == dstTabIdx {
		return PaneLocation{}, false
	}
	srcTab := srcWS.Tabs[src.TabIdx]
	dstTab := dstWS.Tabs[dstTabIdx]
	if srcTab == nil || srcTab.Layout == nil || dstTab == nil || dstTab.Layout == nil {
		return PaneLocation{}, false
	}
	pane := srcTab.Panes[src.PaneID]
	if pane == nil || !srcTab.Layout.Contains(pane.ID) {
		return PaneLocation{}, false
	}
	if dir != layout.SplitVertical && dir != layout.SplitHorizontal {
		dir = layout.SplitVertical
	}

	s.recordLastFocused()

	// 1. Detach from source tab (collapsing empty tab/workspace cleanly).
	if srcTab.Layout.PaneCount() > 1 {
		if !srcTab.Layout.ClosePane(pane.ID) {
			return PaneLocation{}, false
		}
		delete(srcTab.Panes, pane.ID)
		srcTab.Zoomed = false
		if srcTab.Layout.PaneCount() <= 1 {
			srcTab.Broadcast = false
		}
	} else {
		// Removing the entire source tab; adjust destination indices if shifted.
		if len(srcWS.Tabs) == 1 {
			s.CloseWorkspace(src.WorkspaceIdx)
			if src.WorkspaceIdx < dstWSIdx {
				dstWSIdx--
			}
		} else {
			s.CloseTab(src.WorkspaceIdx, src.TabIdx)
			if src.WorkspaceIdx == dstWSIdx && src.TabIdx < dstTabIdx {
				dstTabIdx--
			}
		}
	}

	// 2. Insert into destination tab preserving PaneID.
	if dstWSIdx < 0 || dstWSIdx >= len(s.Workspaces) {
		return PaneLocation{}, false
	}
	dstWS = s.Workspaces[dstWSIdx]
	if dstTabIdx < 0 || dstTabIdx >= len(dstWS.Tabs) {
		return PaneLocation{}, false
	}
	dstTab = dstWS.Tabs[dstTabIdx]
	dstTab.Zoomed = false
	if !dstTab.Layout.InsertPane(dstTab.Layout.Focus, pane.ID, dir, 0.5) {
		return PaneLocation{}, false
	}
	dstTab.Panes[pane.ID] = pane
	dstTab.Layout.SetFocus(pane.ID)

	dstWS.ActiveTab = dstTabIdx
	dstWS.TabScrollManual = false
	s.ActiveWorkspace = dstWSIdx
	s.SelectedWorkspace = dstWSIdx
	s.StateDirty = true

	return PaneLocation{
		WorkspaceIdx: dstWSIdx,
		TabIdx:       dstTabIdx,
		PaneID:       pane.ID,
		TerminalAddr: pane.TerminalAddr,
	}, true
}

// MovePaneToNewTab detaches src pane and places it into a new tab inside dstWSIdx.
// Returns false if src is already the sole pane of a tab inside dstWSIdx.
func (s *AppState) MovePaneToNewTab(src PaneLocation, dstWSIdx int) (*Tab, PaneLocation, bool) {
	if src.WorkspaceIdx < 0 || src.WorkspaceIdx >= len(s.Workspaces) {
		return nil, PaneLocation{}, false
	}
	if dstWSIdx < 0 || dstWSIdx >= len(s.Workspaces) {
		return nil, PaneLocation{}, false
	}
	srcWS := s.Workspaces[src.WorkspaceIdx]
	if src.TabIdx < 0 || src.TabIdx >= len(srcWS.Tabs) {
		return nil, PaneLocation{}, false
	}
	srcTab := srcWS.Tabs[src.TabIdx]
	if srcTab == nil || srcTab.Layout == nil {
		return nil, PaneLocation{}, false
	}
	if src.WorkspaceIdx == dstWSIdx && srcTab.Layout.PaneCount() <= 1 {
		return nil, PaneLocation{}, false
	}
	pane := srcTab.Panes[src.PaneID]
	if pane == nil || !srcTab.Layout.Contains(pane.ID) {
		return nil, PaneLocation{}, false
	}

	s.recordLastFocused()

	// Preserve tab name if we're moving the entire solo tab to another workspace.
	carryTabName := ""
	carryCustomName := false
	if srcTab.Layout.PaneCount() == 1 && srcTab.CustomName {
		carryTabName = srcTab.Name
		carryCustomName = true
	} else if strings.TrimSpace(pane.CustomName) != "" {
		carryTabName = strings.TrimSpace(pane.CustomName)
		carryCustomName = true
	}

	// 1. Detach from source.
	if srcTab.Layout.PaneCount() > 1 {
		if !srcTab.Layout.ClosePane(pane.ID) {
			return nil, PaneLocation{}, false
		}
		delete(srcTab.Panes, pane.ID)
		srcTab.Zoomed = false
		if srcTab.Layout.PaneCount() <= 1 {
			srcTab.Broadcast = false
		}
	} else {
		if len(srcWS.Tabs) == 1 {
			s.CloseWorkspace(src.WorkspaceIdx)
			if src.WorkspaceIdx < dstWSIdx {
				dstWSIdx--
			}
		} else {
			s.CloseTab(src.WorkspaceIdx, src.TabIdx)
		}
	}

	// 2. Append new tab to destination workspace.
	if dstWSIdx < 0 || dstWSIdx >= len(s.Workspaces) {
		return nil, PaneLocation{}, false
	}
	dstWS := s.Workspaces[dstWSIdx]
	newTab := &Tab{
		ID:          s.nextID("tab"),
		Name:        carryTabName,
		CustomName:  carryCustomName,
		SourceTabID: s.newSharedID("ship-tb", dstWS.Machine),
		Layout:      layout.NewTileLayoutWithPane(pane.ID),
		Panes:       map[layout.PaneID]*Pane{pane.ID: pane},
	}
	dstWS.Tabs = append(dstWS.Tabs, newTab)
	newTabIdx := len(dstWS.Tabs) - 1
	dstWS.ActiveTab = newTabIdx
	dstWS.TabScrollManual = false
	s.ActiveWorkspace = dstWSIdx
	s.SelectedWorkspace = dstWSIdx
	s.StateDirty = true

	return newTab, PaneLocation{
		WorkspaceIdx: dstWSIdx,
		TabIdx:       newTabIdx,
		PaneID:       pane.ID,
		TerminalAddr: pane.TerminalAddr,
	}, true
}

// JoinPaneIntoCurrentTab pulls src pane from another tab/workspace into the active tab as a split.
func (s *AppState) JoinPaneIntoCurrentTab(src PaneLocation, dir layout.SplitDir) (PaneLocation, bool) {
	ws := s.CurrentWorkspace()
	if ws == nil || ws.CurrentTab() == nil {
		return PaneLocation{}, false
	}
	return s.MovePaneToTab(src, s.ActiveWorkspace, ws.ActiveTab, dir)
}

// HasUnreadNotification reports whether any unread Alert Inbox entry targets addr.
func (s *AppState) HasUnreadNotification(addr string) bool {
	if addr == "" {
		return false
	}
	for _, n := range s.Notifications {
		if !n.Read && n.Target.TerminalAddr == addr {
			return true
		}
	}
	return false
}

// BuildPaneTransferItems builds searchable items for the Move Pane / Join Pane interactive modal.
// mode is "move" (destination tabs & workspaces for the focused pane) or "join" (panes from other tabs to pull in).
func (s *AppState) BuildPaneTransferItems(mode, query string) []NavigatorItem {
	q := strings.ToLower(strings.TrimSpace(query))
	matches := func(parts ...string) bool {
		if q == "" {
			return true
		}
		hay := strings.ToLower(strings.Join(parts, " "))
		for _, tok := range strings.Fields(q) {
			if !strings.Contains(hay, tok) {
				return false
			}
		}
		return true
	}

	curWSIdx := s.ActiveWorkspace
	curWS := s.CurrentWorkspace()
	curTabIdx := -1
	curTabPaneCount := 0
	if curWS != nil {
		curTabIdx = curWS.ActiveTab
		if t := curWS.CurrentTab(); t != nil && t.Layout != nil {
			curTabPaneCount = t.Layout.PaneCount()
		}
	}

	var out []NavigatorItem
	if mode == "join" {
		for wi, ws := range s.Workspaces {
			for ti, tab := range ws.Tabs {
				if wi == curWSIdx && ti == curTabIdx {
					continue
				}
				tabName := s.TabDisplayName(tab)
				for _, pid := range tab.Layout.PaneIDs() {
					p := tab.Panes[pid]
					if p == nil {
						continue
					}
					t := s.Terminals[p.TerminalAddr]
					prog := programs.Resolve(t)
					st, _, _, _, _ := EffectiveTerminalStatus(t, p)
					label := p.CustomName
					if label == "" && t != nil {
						label = t.DisplayName()
					}
					if label == "" {
						label = fmt.Sprintf("p%d", p.ID)
					}
					sub := fmt.Sprintf("%s / %s · %s", ws.Name, tabName, p.TerminalAddr)
					if matches("pane", label, sub, prog.Name, st) {
						out = append(out, NavigatorItem{
							Kind:         "pane",
							Label:        label,
							Sublabel:     sub,
							Status:       st,
							Program:      prog,
							HasProgram:   prog.Name != "",
							WorkspaceIdx: wi,
							TabIdx:       ti,
							PaneID:       p.ID,
							TerminalAddr: p.TerminalAddr,
						})
					}
				}
			}
		}
		return out
	}

	// Default mode == "move": list Break to New Tab, other tabs (split into), and workspaces (new tab in).
	if curTabPaneCount > 1 && curWS != nil {
		sub := fmt.Sprintf("Break out into new tab in %s", curWS.Name)
		if matches("break", "new tab", curWS.Name, sub) {
			out = append(out, NavigatorItem{
				Kind:         "break",
				Label:        "New tab in " + curWS.Name,
				Sublabel:     sub,
				WorkspaceIdx: curWSIdx,
				TabIdx:       curTabIdx,
			})
		}
	}
	for wi, ws := range s.Workspaces {
		for ti, tab := range ws.Tabs {
			if wi == curWSIdx && ti == curTabIdx {
				continue
			}
			tabName := s.TabDisplayName(tab)
			st, _ := s.TabStatus(tab)
			_, _, prog := s.TabLeadPane(tab)
			sub := fmt.Sprintf("Split into %s / tab %d (%d panes)", ws.Name, ti+1, tab.Layout.PaneCount())
			if matches("tab", tabName, ws.Name, sub) {
				out = append(out, NavigatorItem{
					Kind:         "tab",
					Label:        fmt.Sprintf("%s / %s", ws.Name, tabName),
					Sublabel:     sub,
					Status:       st,
					Program:      prog,
					HasProgram:   prog.Name != "",
					WorkspaceIdx: wi,
					TabIdx:       ti,
				})
			}
		}
	}
	for wi, ws := range s.Workspaces {
		if wi == curWSIdx {
			continue
		}
		sub := fmt.Sprintf("Move to new tab in workspace (%d tabs)", len(ws.Tabs))
		if ws.Machine != "" {
			sub += " · @" + ws.Machine
		}
		if matches("workspace", "ws", ws.Name, ws.Cwd, ws.Machine, sub) {
			out = append(out, NavigatorItem{
				Kind:         "workspace",
				Label:        ws.Name,
				Sublabel:     sub,
				WorkspaceIdx: wi,
			})
		}
	}
	return out
}
