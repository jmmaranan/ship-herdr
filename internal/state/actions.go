package state

import (
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/herdrdev/ship-herdr/internal/hc"
	"github.com/herdrdev/ship-herdr/internal/layout"
	"github.com/herdrdev/ship-herdr/internal/programs"
)

// AddWorkspace creates a new workspace with one auto-named tab and one pane bound to termAddr.
func (s *AppState) AddWorkspace(name, cwd, machine, termAddr string) (*Workspace, *Tab, *Pane) {
	if name == "" {
		if cwd != "" {
			name = filepath.Base(cwd)
		}
		if name == "" || name == "." || name == "/" {
			if machine != "" {
				name = machine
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
		ID:         s.nextID("tab"),
		Name:       "",
		CustomName: false,
		Layout:     tl,
		Panes:      map[layout.PaneID]*Pane{paneID: pane},
	}
	ws := &Workspace{
		ID:        s.nextID("ws"),
		Name:      name,
		Cwd:       cwd,
		Machine:   machine,
		Tabs:      []*Tab{tab},
		ActiveTab: 0,
	}
	s.recordLastFocused()
	s.Workspaces = append(s.Workspaces, ws)
	s.ActiveWorkspace = len(s.Workspaces) - 1
	s.SelectedWorkspace = s.ActiveWorkspace
	s.StateDirty = true
	return ws, tab, pane
}

// AddTab adds a new tab to workspace wsIdx with a single pane bound to termAddr.
// Passing an empty name creates a dynamic tab whose label inherits from its running program/agent.
func (s *AppState) AddTab(wsIdx int, name, termAddr string) (*Tab, *Pane) {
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
		ID:         s.nextID("tab"),
		Name:       trimmed,
		CustomName: trimmed != "",
		Layout:     tl,
		Panes:      map[layout.PaneID]*Pane{paneID: pane},
	}
	s.recordLastFocused()
	ws.Tabs = append(ws.Tabs, tab)
	ws.ActiveTab = len(ws.Tabs) - 1
	s.ActiveWorkspace = wsIdx
	s.SelectedWorkspace = wsIdx
	s.StateDirty = true
	return tab, pane
}

// RenameTab explicitly sets (or clears when empty) a tab's custom name.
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
		if p == nil {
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
		t := s.Terminals[p.TerminalAddr]
		return p, t, programs.Resolve(t)
	}
	for _, pid := range ids {
		if p := tab.Panes[pid]; p != nil {
			t := s.Terminals[p.TerminalAddr]
			return p, t, programs.Resolve(t)
		}
	}
	return nil, nil, programs.Resolve(nil)
}

// TabDisplayName resolves a tab's visible label, matching herdr-app's inheritance rules:
// explicit custom names stick, while auto-named tabs (or tabs named after their program)
// dynamically inherit their lead agent's cleaned live title, program/agent name, or terminal name.
func (s *AppState) TabDisplayName(tab *Tab) string {
	if tab == nil {
		return "Terminal"
	}
	lead, term, prog := s.TabLeadPane(tab)
	custom := tab.CustomName && strings.TrimSpace(tab.Name) != ""

	base := tab.Name
	if !custom {
		switch {
		case lead != nil && lead.CustomName != "":
			base = lead.CustomName
		case term != nil && term.Name != nil && *term.Name != "":
			base = *term.Name
		case term != nil && term.Template != nil && *term.Template != "":
			base = *term.Template
		case prog.Name != "":
			base = prog.Name
		default:
			base = "Terminal"
		}
	}

	if term != nil {
		if live, ok := programs.IsTellingTitle(term.Title, term.Address, prog); ok {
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
	return base
}

// TabStatus aggregates the highest-priority OSC 7501 status and unseen marker across a tab's panes.
func (s *AppState) TabStatus(tab *Tab) (bestStatus string, unseen bool) {
	if tab == nil {
		return "", false
	}
	bestPrio := -1
	for _, pane := range tab.Panes {
		st, _, _, _ := s.TerminalStatus(pane.TerminalAddr)
		if p := StatusPriority(st); p > bestPrio && st != "" {
			bestPrio = p
			bestStatus = st
		}
		if pane.LastStatusChangeSeq > pane.SeenSeq && (st == "done" || st == "blocked" || st == "error") {
			unseen = true
		}
	}
	return bestStatus, unseen
}

// SplitFocusedPane splits the focused pane in dir and binds the new pane to termAddr.
func (s *AppState) SplitFocusedPane(dir layout.SplitDir, termAddr string) *Pane {
	ws, tab, cur := s.FocusedPane()
	if ws == nil || tab == nil {
		return nil
	}
	s.recordLastFocused()
	tab.Zoomed = false
	newID := tab.Layout.SplitFocused(dir, 0.5)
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
	s.StateDirty = true
	return pane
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

func (s *AppState) MoveTab(delta int) bool {
	ws := s.CurrentWorkspace()
	if ws == nil || len(ws.Tabs) <= 1 {
		return false
	}
	from := ws.ActiveTab
	to := from + delta
	if to < 0 || to >= len(ws.Tabs) {
		return false
	}
	ws.Tabs[from], ws.Tabs[to] = ws.Tabs[to], ws.Tabs[from]
	ws.ActiveTab = to
	s.StateDirty = true
	return true
}

// FocusLocation jumps directly to a specific workspace/tab/pane.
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
	s.recordLastFocused()
	s.ActiveWorkspace = loc.WorkspaceIdx
	s.SelectedWorkspace = loc.WorkspaceIdx
	ws.ActiveTab = loc.TabIdx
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
	s.LastFocused = &PaneLocation{
		WorkspaceIdx: s.ActiveWorkspace,
		TabIdx:       ws.ActiveTab,
		PaneID:       pane.ID,
		TerminalAddr: pane.TerminalAddr,
	}
}

// MarkFocusedSeen clears unseen status markers on the currently focused pane.
func (s *AppState) MarkFocusedSeen() {
	_, _, pane := s.FocusedPane()
	if pane == nil {
		return
	}
	if pane.SeenSeq < pane.LastStatusChangeSeq {
		pane.SeenSeq = pane.LastStatusChangeSeq
	}
}

// FindPaneByTerminal finds the workspace/tab/pane bound to a herdr-core terminal address.
func (s *AppState) FindPaneByTerminal(addr string) (PaneLocation, *Pane, bool) {
	for wi, ws := range s.Workspaces {
		for ti, tab := range ws.Tabs {
			for pid, pane := range tab.Panes {
				if pane.TerminalAddr == addr {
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

// PushNotification records a jumpable notification target (capped at 20).
func (s *AppState) PushNotification(target PaneLocation, status, summary string) {
	n := Notification{
		Target:    target,
		Status:    status,
		Summary:   summary,
		CreatedAt: time.Now(),
	}
	s.Notifications = append([]Notification{n}, s.Notifications...)
	if len(s.Notifications) > 20 {
		s.Notifications = s.Notifications[:20]
	}
}

// OpenLatestNotification focuses the most recent valid notification target.
func (s *AppState) OpenLatestNotification() bool {
	for i, n := range s.Notifications {
		if s.FocusLocation(n.Target) {
			s.Notifications = append(s.Notifications[:i], s.Notifications[i+1:]...)
			return true
		}
	}
	return false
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
	if t == nil {
		return "", "", "", nil
	}
	if t.State == "finished" {
		return "finished", "", "", nil
	}
	if t.IsLost() {
		return "lost", "", "recovering", nil
	}
	if t.Status != nil {
		return t.Status.State, t.Status.Kind, t.Status.Message, t.Status.Progress
	}
	return "", "", "", nil
}

// WorkspaceStatus returns the highest-priority status and unseen flag across all panes in ws.
func (s *AppState) WorkspaceStatus(ws *Workspace) (bestStatus string, unseen bool) {
	bestPrio := -1
	for _, tab := range ws.Tabs {
		for _, pane := range tab.Panes {
			st, _, _, _ := s.TerminalStatus(pane.TerminalAddr)
			if p := StatusPriority(st); p > bestPrio && st != "" {
				bestPrio = p
				bestStatus = st
			}
			if pane.LastStatusChangeSeq > pane.SeenSeq && (st == "done" || st == "blocked" || st == "error") {
				unseen = true
			}
		}
	}
	return bestStatus, unseen
}

// AgentEntries builds the ordered list of agent/terminal entries for the sidebar Agents panel.
func (s *AppState) AgentEntries() []AgentEntry {
	var entries []AgentEntry
	_, _, focused := s.FocusedPane()
	for wi, ws := range s.Workspaces {
		for ti, tab := range ws.Tabs {
			tabDisplay := s.TabDisplayName(tab)
			for _, pid := range tab.Layout.PaneIDs() {
				pane := tab.Panes[pid]
				if pane == nil {
					continue
				}
				t := s.Terminals[pane.TerminalAddr]
				prog := programs.Resolve(t)
				st, kind, msg, progPct := s.TerminalStatus(pane.TerminalAddr)

				name := pane.CustomName
				title := ""
				parent := ""
				cwd := pane.LastKnownCwd
				machine := ws.Machine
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
				unseen := pane.LastStatusChangeSeq > pane.SeenSeq && (st == "done" || st == "blocked" || st == "error")
				entries = append(entries, AgentEntry{
					WorkspaceIdx: wi,
					TabIdx:       ti,
					PaneID:       pid,
					TerminalAddr: pane.TerminalAddr,
					Machine:      machine,
					Workspace:    ws.Name,
					TabName:      tabDisplay,
					PaneName:     name,
					Title:        title,
					Program:      prog,
					Status:       st,
					StatusKind:   kind,
					Message:      msg,
					Progress:     progPct,
					Unseen:       unseen,
					Active:       focused != nil && focused.ID == pid,
					Parent:       parent,
					Cwd:          cwd,
					StatusSeq:    pane.LastStatusChangeSeq,
				})
			}
		}
	}
	// Prioritize blocked > error > working > unseen done > agents > shells, preserving stable order.
	sort.SliceStable(entries, func(i, j int) bool {
		pi := agentSortWeight(entries[i])
		pj := agentSortWeight(entries[j])
		if pi != pj {
			return pi > pj
		}
		if entries[i].WorkspaceIdx != entries[j].WorkspaceIdx {
			return entries[i].WorkspaceIdx < entries[j].WorkspaceIdx
		}
		return entries[i].TabIdx < entries[j].TabIdx
	})
	return entries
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
		if e.Program.IsAgent {
			return 30
		}
		return 10
	}
}

// FocusAgent focuses the index-th entry in AgentEntries (0-based).
func (s *AppState) FocusAgent(idx int) bool {
	entries := s.AgentEntries()
	if idx < 0 || idx >= len(entries) {
		return false
	}
	e := entries[idx]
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

// BuildNavigatorItems returns fuzzy-filtered items across workspaces, tabs, panes, and unmounted live terminals.
func (s *AppState) BuildNavigatorItems(query string) []NavigatorItem {
	var all []NavigatorItem
	mounted := s.AllTerminalAddrs()

	for wi, ws := range s.Workspaces {
		wsStatus, _ := s.WorkspaceStatus(ws)
		sub := ws.Cwd
		if ws.Machine != "" {
			sub = ws.Machine + " · " + sub
		}
		all = append(all, NavigatorItem{
			Kind:         "workspace",
			Label:        ws.Name,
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
				sublabel := ws.Name + " / " + tabDisplay + " (" + pane.TerminalAddr + ")"
				if msg != "" {
					sublabel += " — " + msg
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
			Label:        prog.Name + " [" + addr + "]",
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
