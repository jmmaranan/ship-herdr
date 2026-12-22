package state

import (
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
)

// HerdrAppDocName is the herdr-core document written by herdr-app (the desktop client).
const HerdrAppDocName = "herdr-app"

// HerdrAppDoc mirrors herdr-app/src/mirror.rs Document.
type HerdrAppDoc struct {
	Spaces []HerdrAppSpace `json:"spaces"`
}

type HerdrAppSpace struct {
	ID     string        `json:"id"`
	Name   string        `json:"name"`
	Folder string        `json:"folder"`
	Tabs   []HerdrAppTab `json:"tabs"`
}

type HerdrAppTab struct {
	ID   string        `json:"id"`
	Name string        `json:"name"`
	Root *HerdrAppNode `json:"root"`
}

type HerdrAppNode struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"` // "block", "row", "column", "stack"
	Title    string           `json:"title,omitempty"`
	Size     *HerdrAppSize    `json:"size,omitempty"`
	Content  *HerdrAppContent `json:"content,omitempty"`
	Children []*HerdrAppNode  `json:"children,omitempty"`
}

type HerdrAppSize struct {
	Weight float64 `json:"weight,omitempty"`
	Px     float64 `json:"px,omitempty"`
}

type HerdrAppContent struct {
	Terminal string `json:"terminal,omitempty"`
}

// ParseHerdrAppDoc decodes a raw JSON value from `doc.get {name: "herdr-app"}`.
func ParseHerdrAppDoc(raw json.RawMessage) (HerdrAppDoc, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return HerdrAppDoc{}, false
	}
	var doc HerdrAppDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return HerdrAppDoc{}, false
	}
	return doc, len(doc.Spaces) > 0
}

func qualifyAddr(id, machine string) string {
	if machine == "" || id == "" {
		return id
	}
	if strings.HasPrefix(id, machine+"/") {
		return id
	}
	return machine + "/" + id
}

// LocalLabelID strips a leading "<machine>/" prefix so a qualified space/tab ID
// can be written as a local herdr.space / herdr.tab label on that machine.
func LocalLabelID(qualified, machine string) string {
	if machine == "" || qualified == "" {
		return qualified
	}
	return strings.TrimPrefix(qualified, machine+"/")
}

// herdrAppMeta caches space/tab names and IDs indexed by terminal address and herdr.tab/herdr.space IDs.
type herdrAppMeta struct {
	tabNameByAddr    map[string]string
	spaceNameByAddr  map[string]string
	tabIDByAddr      map[string]string
	spaceIDByAddr    map[string]string
	tabNameByID      map[string]string
	tabPresentByID   map[string]bool
	spaceNameByID    map[string]string
	spacePresentByID map[string]bool
	docs             map[string]HerdrAppDoc // machine -> parsed doc ("" for local)
}

func buildHerdrAppMeta(rawByMachine map[string]json.RawMessage) *herdrAppMeta {
	m := &herdrAppMeta{
		tabNameByAddr:    make(map[string]string),
		spaceNameByAddr:  make(map[string]string),
		tabIDByAddr:      make(map[string]string),
		spaceIDByAddr:    make(map[string]string),
		tabNameByID:      make(map[string]string),
		tabPresentByID:   make(map[string]bool),
		spaceNameByID:    make(map[string]string),
		spacePresentByID: make(map[string]bool),
		docs:             make(map[string]HerdrAppDoc),
	}
	for machine, raw := range rawByMachine {
		doc, ok := ParseHerdrAppDoc(raw)
		if !ok {
			continue
		}
		m.docs[machine] = doc
		for _, sp := range doc.Spaces {
			spID := qualifyAddr(sp.ID, machine)
			if spID != "" {
				m.spacePresentByID[spID] = true
			}
			spName := strings.TrimSpace(sp.Name)
			if spName != "" {
				m.spaceNameByID[spID] = spName
			}
			for _, tb := range sp.Tabs {
				tbID := qualifyAddr(tb.ID, machine)
				tbName := strings.TrimSpace(tb.Name)
				if tbID != "" {
					m.tabPresentByID[tbID] = true
					m.tabNameByID[tbID] = tbName
				}
				var addrs []string
				collectHerdrAppTerminals(tb.Root, machine, &addrs)
				for _, addr := range addrs {
					if tbID != "" {
						m.tabIDByAddr[addr] = tbID
					}
					if spID != "" {
						m.spaceIDByAddr[addr] = spID
					}
					if tbName != "" {
						m.tabNameByAddr[addr] = tbName
					}
					if spName != "" {
						m.spaceNameByAddr[addr] = spName
					}
				}
			}
		}
	}
	return m
}

// parseWhereLabel splits herdr-app's `where` label (`"<space> / <tab>"`) into space and tab names.
// Default numeric/placeholder tab names (like "1", "2") are ignored so dynamic naming stays active.
func parseWhereLabel(where string) (spaceName, tabName string) {
	idx := strings.LastIndex(where, " / ")
	if idx <= 0 {
		return "", ""
	}
	sp := strings.TrimSpace(where[:idx])
	tb := strings.TrimSpace(where[idx+3:])
	if isDefaultAutoTabName(tb) {
		tb = ""
	}
	return sp, tb
}

func collectHerdrAppTerminals(n *HerdrAppNode, machine string, out *[]string) {
	if n == nil {
		return
	}
	if n.Type == "block" && n.Content != nil && n.Content.Terminal != "" {
		*out = append(*out, qualifyAddr(n.Content.Terminal, machine))
		return
	}
	for _, c := range n.Children {
		collectHerdrAppTerminals(c, machine, out)
	}
}

// convertHerdrAppTree converts a herdr-app layout node into a BSP layout.Node + Pane map,
// retaining only live terminals not already mounted elsewhere.
func convertHerdrAppTree(
	n *HerdrAppNode,
	machine string,
	defaultCwd string,
	liveSet map[string]*hc.Terminal,
	mounted map[string]bool,
	panes map[layout.PaneID]*Pane,
) (*layout.Node, float64) {
	if n == nil {
		return nil, 0
	}
	weight := 1.0
	if n.Size != nil && n.Size.Weight > 0 {
		weight = n.Size.Weight
	}

	if n.Type == "block" {
		if n.Content == nil || n.Content.Terminal == "" {
			return nil, 0
		}
		addr := qualifyAddr(n.Content.Terminal, machine)
		t, alive := liveSet[addr]
		if !alive || mounted[addr] || (t.Labels != nil && t.Labels["ship.detached"] == "1") {
			return nil, 0
		}
		mounted[addr] = true
		pid := layout.AllocPaneID()
		cwd := defaultCwd
		if c := t.EffectiveCwd(); c != "" {
			cwd = c
		}
		panes[pid] = &Pane{
			ID:           pid,
			TerminalAddr: addr,
			CustomName:   n.Title,
			LastKnownCwd: cwd,
		}
		return &layout.Node{Pane: pid}, weight
	}

	// Row = side-by-side (SplitVertical), Column = stacked (SplitHorizontal).
	dir := layout.SplitVertical
	if n.Type == "column" {
		dir = layout.SplitHorizontal
	}

	type childRes struct {
		node   *layout.Node
		weight float64
	}
	var kept []childRes
	for _, ch := range n.Children {
		cn, cw := convertHerdrAppTree(ch, machine, defaultCwd, liveSet, mounted, panes)
		if cn != nil {
			if cw <= 0 {
				cw = 1
			}
			kept = append(kept, childRes{node: cn, weight: cw})
		}
	}
	if len(kept) == 0 {
		return nil, 0
	}
	if len(kept) == 1 {
		return kept[0].node, weight
	}

	// Fold N children into a right-nested binary split tree preserving relative weights.
	total := 0.0
	for _, k := range kept {
		total += k.weight
	}
	cur := kept[len(kept)-1].node
	remWeight := kept[len(kept)-1].weight
	for i := len(kept) - 2; i >= 0; i-- {
		pairWeight := kept[i].weight + remWeight
		ratio := kept[i].weight / pairWeight
		cur = &layout.Node{
			Dir:    dir,
			Ratio:  ratio,
			First:  kept[i].node,
			Second: cur,
		}
		remWeight = pairWeight
	}
	_ = total
	return cur, weight
}

func strPtr(s string) *string {
	cp := s
	return &cp
}

func cloneStringPtr(p *string) *string {
	if p == nil {
		return nil
	}
	cp := *p
	return &cp
}

// SyncHerdrAppNames updates workspace and tab names from a fresh herdr-app document
// (e.g. after receiving a live `doc` event for "herdr-app") without disrupting focus or
// clobbering explicit local renames performed inside ship-herdr.
func (s *AppState) SyncHerdrAppNames(machine string, raw json.RawMessage) bool {
	meta := buildHerdrAppMeta(map[string]json.RawMessage{machine: raw})
	if len(meta.docs) == 0 {
		return false
	}
	changed := false
	for _, ws := range s.Workspaces {
		if ws.Machine != machine {
			continue
		}
		for _, tab := range ws.Tabs {
			// If this tab is linked to a herdr-app tab ID, follow genuine renames/clears from
			// herdr-app without letting stale herdr-app names clobber a local ship-herdr rename.
			if tab.SourceTabID != "" && meta.tabPresentByID[tab.SourceTabID] {
				name := meta.tabNameByID[tab.SourceTabID]
				if tab.LocalNameOverride {
					if tab.HerdrAppName == nil {
						tab.HerdrAppName = strPtr(name)
						continue
					}
					if *tab.HerdrAppName == name {
						continue
					}
					// herdr-app genuinely renamed or cleared this tab after our local rename.
					tab.LocalNameOverride = false
				}
				tab.HerdrAppName = strPtr(name)
				wantCustom := name != ""
				if tab.Name != name || tab.CustomName != wantCustom {
					tab.Name = name
					tab.CustomName = wantCustom
					changed = true
				}
				continue
			}
			// Link unlinked / ship-created tabs whose terminals appear in herdr-app, without
			// clobbering any name already explicitly set inside ship-herdr.
			for _, pid := range tab.Layout.PaneIDs() {
				pane := tab.Panes[pid]
				if pane == nil || pane.IsWidget() || pane.TerminalAddr == "" {
					continue
				}
				if tbID := meta.tabIDByAddr[pane.TerminalAddr]; tbID != "" {
					tab.SourceTabID = tbID
					name := meta.tabNameByID[tbID]
					tab.HerdrAppName = strPtr(name)
					if tab.LocalNameOverride || tab.CustomName {
						tab.LocalNameOverride = true
						break
					}
					wantCustom := name != ""
					if tab.Name != name || tab.CustomName != wantCustom {
						tab.Name = name
						tab.CustomName = wantCustom
						changed = true
					}
					break
				}
			}
		}
		// Link workspace space ID if missing and sync space name if not locally overridden.
		if ws.SourceSpaceID == "" {
			for _, tab := range ws.Tabs {
				for _, pid := range tab.Layout.PaneIDs() {
					if pane := tab.Panes[pid]; pane != nil && !pane.IsWidget() && pane.TerminalAddr != "" {
						if spID := meta.spaceIDByAddr[pane.TerminalAddr]; spID != "" {
							ws.SourceSpaceID = spID
							break
						}
					}
				}
				if ws.SourceSpaceID != "" {
					break
				}
			}
		}
		if ws.SourceSpaceID != "" {
			if name, ok := meta.spaceNameByID[ws.SourceSpaceID]; ok && name != "" {
				if ws.LocalNameOverride {
					if ws.HerdrAppName == nil {
						ws.HerdrAppName = strPtr(name)
						continue
					}
					if *ws.HerdrAppName == name {
						continue
					}
					ws.LocalNameOverride = false
				}
				ws.HerdrAppName = strPtr(name)
				if ws.Name != name {
					ws.Name = name
					changed = true
				}
			}
		}
	}
	return changed
}

// PruneHerdrAppClosedTabs closes linked herdr-app tabs (and dead split panes) that were
// removed from herdr-app's `herdr.layout` doc for machine, returning the disposed PaneIDs.
// Unlinked ship-created tabs (SourceTabID == "") are never touched, and the last remaining
// workspace/tab in the session is always preserved.
func (s *AppState) PruneHerdrAppClosedTabs(machine string, raw json.RawMessage) []layout.PaneID {
	meta := buildHerdrAppMeta(map[string]json.RawMessage{machine: raw})
	if len(meta.docs) == 0 {
		return nil
	}
	var disposed []layout.PaneID
	for wsIdx := len(s.Workspaces) - 1; wsIdx >= 0; wsIdx-- {
		ws := s.Workspaces[wsIdx]
		if ws == nil || ws.Machine != machine {
			continue
		}
		for tabIdx := len(ws.Tabs) - 1; tabIdx >= 0; tabIdx-- {
			tab := ws.Tabs[tabIdx]
			if tab == nil || tab.SourceTabID == "" {
				continue
			}
			// Ship-created tabs (`ship-tb-...`) that have never been observed in herdr-app's doc yet
			// must not be pruned just because herdr-app hasn't adopted them yet.
			if tab.HerdrAppName == nil && strings.HasPrefix(LocalLabelID(tab.SourceTabID, ws.Machine), "ship-tb-") {
				continue
			}
			if !meta.tabPresentByID[tab.SourceTabID] {
				// If any terminal in this tab was simply moved to another tab in herdr-app, re-link instead of closing.
				movedTo := ""
				for _, pid := range tab.Layout.PaneIDs() {
					if p := tab.Panes[pid]; p != nil && !p.IsWidget() && p.TerminalAddr != "" {
						if newTB := meta.tabIDByAddr[p.TerminalAddr]; newTB != "" {
							movedTo = newTB
							break
						}
					}
				}
				if movedTo != "" {
					tab.SourceTabID = movedTo
					continue
				}
				// Never close a tab containing native PaneWidget leaves solely because herdr-app dropped it;
				// prune any dead/closed terminal siblings and keep the widget remainder.
				hasWidget := false
				for _, pid := range tab.Layout.PaneIDs() {
					if p := tab.Panes[pid]; p != nil && p.IsWidget() {
						hasWidget = true
						break
					}
				}
				if hasWidget {
					for _, pid := range tab.Layout.PaneIDs() {
						p := tab.Panes[pid]
						if p == nil || p.IsWidget() || tab.Layout.PaneCount() <= 1 {
							continue
						}
						tab.Layout.ClosePane(pid)
						delete(tab.Panes, pid)
						tab.Zoomed = false
						disposed = append(disposed, pid)
						s.StateDirty = true
					}
					continue
				}
				// Preserve the very last tab of the very last workspace so ship never empties out completely.
				if len(s.Workspaces) <= 1 && len(ws.Tabs) <= 1 {
					continue
				}
				for _, pid := range tab.Layout.PaneIDs() {
					disposed = append(disposed, pid)
				}
				s.CloseTab(wsIdx, tabIdx)
				continue
			}
			// Tab still exists in herdr-app: prune any dead split panes no longer listed in herdr-app.
			if tab.Layout != nil && tab.Layout.PaneCount() > 1 {
				for _, pid := range tab.Layout.PaneIDs() {
					p := tab.Panes[pid]
					if p == nil || p.IsWidget() || tab.Layout.PaneCount() <= 1 {
						continue
					}
					if meta.tabIDByAddr[p.TerminalAddr] != "" {
						continue
					}
					if t := s.Terminals[p.TerminalAddr]; t != nil && t.IsLive() {
						continue
					}
					tab.Layout.ClosePane(pid)
					delete(tab.Panes, pid)
					tab.Zoomed = false
					disposed = append(disposed, pid)
					s.StateDirty = true
				}
			}
		}
	}
	return disposed
}

// isDefaultAutoTabName recognizes legacy placeholder tab names ("main", "tab-2", "1", etc.)
// so tabs restored from earlier ship-herdr docs cleanly inherit real tab names.
func isDefaultAutoTabName(name string) bool {
	s := strings.TrimSpace(strings.ToLower(name))
	if s == "" || s == "main" || s == "terminal" {
		return true
	}
	if strings.HasPrefix(s, "tab-") {
		rest := s[4:]
		if rest != "" && allDigits(rest) {
			return true
		}
	}
	return allDigits(s)
}

func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

func fallbackWorkspaceName(cwd, machine string) string {
	name := filepath.Base(cwd)
	if name == "" || name == "." || name == "/" {
		if machine != "" {
			return machine
		}
		return "workspace"
	}
	return name
}

// AdoptLiveTerminal adopts a live terminal that opted in via `labels["herdr.space"]`
// without stealing focus from the currently active workspace, tab, or pane.
func (s *AppState) AdoptLiveTerminal(t *hc.Terminal, herdrAppByMachine map[string]json.RawMessage) (adopted bool, wsIdx, tabIdx int, paneID layout.PaneID) {
	if t == nil || !t.IsLive() || t.Address == "" || t.Labels == nil {
		return false, -1, -1, 0
	}
	if t.Labels["ship.detached"] == "1" {
		return false, -1, -1, 0
	}
	if _, _, mounted := s.FindPaneByTerminal(t.Address); mounted {
		return false, -1, -1, 0
	}
	rawSpace := strings.TrimSpace(t.Labels["herdr.space"])
	if rawSpace == "" {
		return false, -1, -1, 0
	}
	machine := ""
	if idx := strings.IndexByte(t.Address, '/'); idx > 0 {
		machine = t.Address[:idx]
	}
	spaceID := qualifyAddr(rawSpace, machine)
	tabID := ""
	if rawTab := strings.TrimSpace(t.Labels["herdr.tab"]); rawTab != "" {
		tabID = qualifyAddr(rawTab, machine)
	}

	var meta *herdrAppMeta
	if len(herdrAppByMachine) > 0 {
		meta = buildHerdrAppMeta(herdrAppByMachine)
	}
	whereSpace, whereTab := parseWhereLabel(t.Labels["where"])
	cwd := t.EffectiveCwd()

	// Case 1: Matching herdr.tab already exists -> split vertically preserving focus & zoom.
	if tabID != "" {
		if wi, ti := s.findTabBySourceID(tabID); wi >= 0 && ti >= 0 {
			tab := s.Workspaces[wi].Tabs[ti]
			prevFocus := tab.Layout.Focus
			prevZoom := tab.Zoomed
			ids := tab.Layout.PaneIDs()
			if len(ids) > 0 {
				tab.Layout.Focus = ids[len(ids)-1]
			}
			newID := tab.Layout.SplitFocused(layout.SplitVertical, 0.5)
			if newID != 0 {
				tab.Panes[newID] = &Pane{
					ID:           newID,
					TerminalAddr: t.Address,
					LastKnownCwd: cwd,
				}
				if prevFocus != 0 && tab.Layout.Contains(prevFocus) {
					tab.Layout.Focus = prevFocus
					tab.Layout.SyncStackToFocus()
				}
				tab.Zoomed = prevZoom
				s.StateDirty = true
				return true, wi, ti, newID
			}
			tab.Layout.Focus = prevFocus
			tab.Layout.SyncStackToFocus()
		}
	}

	tabName := ""
	if meta != nil {
		if tabID != "" {
			tabName = meta.tabNameByID[tabID]
		}
		if tabName == "" {
			tabName = meta.tabNameByAddr[t.Address]
		}
	}
	if tabName == "" {
		tabName = whereTab
	}

	// Case 2: Matching workspace exists -> append tab without stealing ActiveWorkspace or ActiveTab.
	wi := s.findWorkspaceBySourceID(spaceID)
	if wi < 0 {
		for i, ws := range s.Workspaces {
			if ws.Machine == machine && ws.ID == rawSpace {
				wi = i
				break
			}
		}
	}
	if wi >= 0 {
		ws := s.Workspaces[wi]
		tl, pid := layout.NewTileLayout()
		if cwd == "" {
			cwd = ws.Cwd
		}
		pane := &Pane{
			ID:           pid,
			TerminalAddr: t.Address,
			LastKnownCwd: cwd,
		}
		trimmed := strings.TrimSpace(tabName)
		srcTab := tabID
		if srcTab == "" {
			srcTab = s.newSharedID("ship-tb", machine)
		}
		tab := &Tab{
			ID:          s.nextID("tab"),
			Name:        trimmed,
			CustomName:  trimmed != "",
			SourceTabID: srcTab,
			Layout:      tl,
			Panes:       map[layout.PaneID]*Pane{pid: pane},
		}
		ws.Tabs = append(ws.Tabs, tab)
		s.StateDirty = true
		return true, wi, len(ws.Tabs) - 1, pid
	}

	// Case 3: Create a new workspace without stealing ActiveWorkspace (unless none existed).
	wsName := ""
	if meta != nil {
		wsName = meta.spaceNameByID[spaceID]
		if wsName == "" {
			wsName = meta.spaceNameByAddr[t.Address]
		}
	}
	if wsName == "" && whereSpace != "" {
		wsName = whereSpace
	}
	if wsName == "" {
		wsName = fallbackWorkspaceName(cwd, machine)
	}

	tl, pid := layout.NewTileLayout()
	pane := &Pane{
		ID:           pid,
		TerminalAddr: t.Address,
		LastKnownCwd: cwd,
	}
	trimmed := strings.TrimSpace(tabName)
	srcTab := tabID
	if srcTab == "" {
		srcTab = s.newSharedID("ship-tb", machine)
	}
	tab := &Tab{
		ID:          s.nextID("tab"),
		Name:        trimmed,
		CustomName:  trimmed != "",
		SourceTabID: srcTab,
		Layout:      tl,
		Panes:       map[layout.PaneID]*Pane{pid: pane},
	}
	ws := &Workspace{
		ID:            s.nextID("ws"),
		Name:          wsName,
		Cwd:           cwd,
		Machine:       machine,
		SourceSpaceID: spaceID,
		Tabs:          []*Tab{tab},
		ActiveTab:     0,
	}
	hadWS := len(s.Workspaces) > 0
	s.Workspaces = append(s.Workspaces, ws)
	if !hadWS {
		s.ActiveWorkspace = 0
		s.SelectedWorkspace = 0
	}
	s.StateDirty = true
	return true, len(s.Workspaces) - 1, 0, pid
}

// MountSubAgent opens an unmounted live child sub-agent in a vertical split next to its
// nearest mounted ancestor pane (or in a new tab of the active workspace if no ancestor is mounted)
// and focuses it.
func (s *AppState) MountSubAgent(parentAddr, childAddr string) (PaneLocation, bool) {
	if childAddr == "" {
		return PaneLocation{}, false
	}
	if loc, _, ok := s.FindPaneByTerminal(childAddr); ok {
		s.FocusLocation(loc)
		return loc, true
	}
	child := s.Terminals[childAddr]
	cwd := ""
	machine := ""
	if child != nil {
		cwd = child.EffectiveCwd()
	}
	if idx := strings.IndexByte(childAddr, '/'); idx > 0 {
		machine = childAddr[:idx]
	}

	// Walk up the Parent chain to locate the nearest mounted ancestor pane.
	cur := parentAddr
	if cur == "" && child != nil && child.Parent != nil {
		cur = *child.Parent
	}
	for hop := 0; hop < 32 && cur != ""; hop++ {
		if loc, ancestorPane, ok := s.FindPaneByTerminal(cur); ok {
			ws := s.Workspaces[loc.WorkspaceIdx]
			tab := ws.Tabs[loc.TabIdx]
			s.recordLastFocused()
			s.ActiveWorkspace = loc.WorkspaceIdx
			s.SelectedWorkspace = loc.WorkspaceIdx
			ws.ActiveTab = loc.TabIdx
			tab.Zoomed = false
			tab.Layout.SetFocus(loc.PaneID)
			newID := tab.Layout.SplitFocused(layout.SplitVertical, 0.5)
			if newID == 0 {
				return PaneLocation{}, false
			}
			if cwd == "" && ancestorPane != nil {
				cwd = ancestorPane.LastKnownCwd
			}
			tab.Panes[newID] = &Pane{
				ID:           newID,
				TerminalAddr: childAddr,
				LastKnownCwd: cwd,
			}
			tab.Layout.SetFocus(newID)
			s.MarkFocusedSeen()
			s.StateDirty = true
			return PaneLocation{
				WorkspaceIdx: loc.WorkspaceIdx,
				TabIdx:       loc.TabIdx,
				PaneID:       newID,
				TerminalAddr: childAddr,
			}, true
		}
		if pt := s.Terminals[cur]; pt != nil && pt.Parent != nil && *pt.Parent != cur {
			cur = *pt.Parent
		} else {
			break
		}
	}

	// Fallback if no ancestor is mounted: open in active workspace (or create one).
	if len(s.Workspaces) == 0 {
		wsName := fallbackWorkspaceName(cwd, machine)
		_, _, pane := s.AddWorkspace(wsName, cwd, machine, childAddr)
		return PaneLocation{
			WorkspaceIdx: s.ActiveWorkspace,
			TabIdx:       0,
			PaneID:       pane.ID,
			TerminalAddr: childAddr,
		}, true
	}
	tab, pane := s.AddTab(s.ActiveWorkspace, "", childAddr)
	if tab == nil || pane == nil {
		return PaneLocation{}, false
	}
	return PaneLocation{
		WorkspaceIdx: s.ActiveWorkspace,
		TabIdx:       s.Workspaces[s.ActiveWorkspace].ActiveTab,
		PaneID:       pane.ID,
		TerminalAddr: childAddr,
	}, true
}

// ReconcileAfterReconnect refreshes Terminals from a post-reconnect snapshot while preserving
// existing in-memory workspaces, tabs, splits, and focus. Permanently finished/removed panes
// are pruned, kept/lost terminals stay mounted to recover, herdr-app names sync, and newly
// labeled herdr.space terminals are adopted non-disruptively.
func (s *AppState) ReconcileAfterReconnect(live []hc.Terminal, herdrAppByMachine map[string]json.RawMessage) bool {
	s.Terminals = make(map[string]*hc.Terminal, len(live))
	liveSet := make(map[string]*hc.Terminal, len(live))
	for i := range live {
		t := live[i]
		s.Terminals[t.Address] = &t
		if t.IsLive() {
			liveSet[t.Address] = &t
		}
	}

	changed := false
	keptWS := s.Workspaces[:0]
	for wi, ws := range s.Workspaces {
		keptTabs := ws.Tabs[:0]
		for ti, tab := range ws.Tabs {
			if tab.Layout == nil {
				continue
			}
			for _, pid := range tab.Layout.PaneIDs() {
				p := tab.Panes[pid]
				if p != nil && p.IsWidget() {
					continue
				}
				if p == nil || liveSet[p.TerminalAddr] == nil {
					delete(tab.Panes, pid)
					if tab.Layout.PaneCount() == 1 {
						tab.Layout = nil
						changed = true
						break
					}
					tab.Layout.ClosePane(pid)
					tab.Zoomed = false
					changed = true
				}
			}
			if tab.Layout == nil || len(tab.Panes) == 0 {
				if wi == s.ActiveWorkspace && ti < ws.ActiveTab && ws.ActiveTab > 0 {
					ws.ActiveTab--
				}
				changed = true
				continue
			}
			if !tab.Layout.Contains(tab.Layout.Focus) {
				ids := tab.Layout.PaneIDs()
				if len(ids) > 0 {
					tab.Layout.Focus = ids[0]
				}
			}
			tab.Layout.SyncStackToFocus()
			keptTabs = append(keptTabs, tab)
		}
		ws.Tabs = keptTabs
		if len(ws.Tabs) == 0 {
			if wi < s.ActiveWorkspace && s.ActiveWorkspace > 0 {
				s.ActiveWorkspace--
			}
			changed = true
			continue
		}
		if ws.ActiveTab < 0 || ws.ActiveTab >= len(ws.Tabs) {
			ws.ActiveTab = len(ws.Tabs) - 1
		}
		keptWS = append(keptWS, ws)
	}
	s.Workspaces = keptWS
	if len(s.Workspaces) == 0 {
		s.ActiveWorkspace = 0
		s.SelectedWorkspace = 0
	} else {
		if s.ActiveWorkspace < 0 || s.ActiveWorkspace >= len(s.Workspaces) {
			s.ActiveWorkspace = len(s.Workspaces) - 1
		}
		s.SelectedWorkspace = s.ActiveWorkspace
	}

	for machine, raw := range herdrAppByMachine {
		if s.SyncHerdrAppNames(machine, raw) {
			changed = true
		}
	}

	// Non-disruptively adopt any live terminals labeled with herdr.space that aren't mounted yet.
	for i := range live {
		t := &live[i]
		if adopted, _, _, _ := s.AdoptLiveTerminal(t, herdrAppByMachine); adopted {
			changed = true
		}
	}
	return changed
}
