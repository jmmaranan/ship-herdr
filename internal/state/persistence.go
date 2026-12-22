package state

import (
	"encoding/json"
	"os"
	"sort"
	"strings"

	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
)

// DocName is the default herdr-core document key used to persist ship-herdr's layout & workspaces.
const DocName = "ship-herdr"

// EffectiveDocName returns the herdr-core document key for persistence, honoring
// the SHIP_DOC_NAME environment override so side-by-side dogfood builds never clobber
// the active default layout document.
func EffectiveDocName() string {
	if env := strings.TrimSpace(os.Getenv("SHIP_DOC_NAME")); env != "" {
		return env
	}
	return DocName
}

// PersistedDoc is the schema stored via herdr-core's doc.set / doc.get.
type PersistedDoc struct {
	SchemaVersion        int                  `json:"schema_version"`
	ActiveWorkspace      int                  `json:"active_workspace"`
	SidebarVisible       bool                 `json:"sidebar_visible"`
	SidebarWidth         int                  `json:"sidebar_width"`
	SidebarHeight        int                  `json:"sidebar_height,omitempty"`
	SidebarSplitRatio    float64              `json:"sidebar_split_ratio"`
	SidebarPanelMode     string               `json:"sidebar_panel_mode,omitempty"`
	PanelOrientation     string               `json:"panel_orientation,omitempty"`
	PanelSwapped         *bool                `json:"panel_swapped,omitempty"`
	DrawerOpen           *bool                `json:"drawer_open,omitempty"`
	DrawerPanelMode      string               `json:"drawer_panel_mode,omitempty"`
	DrawerWidth          int                  `json:"drawer_width,omitempty"`
	DrawerHeight         int                  `json:"drawer_height,omitempty"`
	DrawerSplitRatio     float64              `json:"drawer_split_ratio,omitempty"`
	SpacesGroupWorktrees *bool                `json:"spaces_group_worktrees,omitempty"`
	Workspaces           []PersistedWorkspace `json:"workspaces"`
}

type PersistedWorkspace struct {
	ID                string         `json:"id"`
	Name              string         `json:"name"`
	LocalNameOverride bool           `json:"local_name_override,omitempty"`
	HerdrAppName      *string        `json:"herdr_app_name,omitempty"`
	Cwd               string         `json:"cwd"`
	Machine           string         `json:"machine,omitempty"`
	SourceSpaceID     string         `json:"source_space_id,omitempty"`
	Pinned            bool           `json:"pinned,omitempty"`
	GitCommonDir      string         `json:"git_common_dir,omitempty"`
	IsWorktree        bool           `json:"is_worktree,omitempty"`
	ActiveTab         int            `json:"active_tab"`
	Tabs              []PersistedTab `json:"tabs"`
}

type PersistedTab struct {
	ID                string             `json:"id"`
	Name              string             `json:"name"`
	CustomName        bool               `json:"custom_name,omitempty"`
	LocalNameOverride bool               `json:"local_name_override,omitempty"`
	HerdrAppName      *string            `json:"herdr_app_name,omitempty"`
	SourceTabID       string             `json:"source_tab_id,omitempty"`
	Zoomed            bool               `json:"zoomed,omitempty"`
	Layout            *layout.TileLayout `json:"layout"`
	Panes             []PersistedPane    `json:"panes"`
}

type PersistedPane struct {
	ID           layout.PaneID          `json:"id"`
	Kind         PaneKind               `json:"kind,omitempty"`
	Widget       WidgetKind             `json:"widget,omitempty"`
	TerminalAddr string                 `json:"terminal_addr"`
	CustomName   string                 `json:"custom_name,omitempty"`
	LastKnownCwd string                 `json:"last_known_cwd,omitempty"`
	LastAgent    *PersistedAgentSession `json:"last_agent,omitempty"`
}

// ExportDoc builds a PersistedDoc snapshot from current state.
func (s *AppState) ExportDoc() PersistedDoc {
	panelSwapped := s.PanelSwapped
	drawerOpen := s.Drawer.Open
	groupWorktrees := s.SpacesGroupWorktrees
	schemaVersion := 1
	for _, ws := range s.Workspaces {
		for _, tab := range ws.Tabs {
			if tab != nil && tab.Layout != nil && tab.Layout.HasStack() {
				schemaVersion = 2
				break
			}
		}
		if schemaVersion == 2 {
			break
		}
	}
	doc := PersistedDoc{
		SchemaVersion:        schemaVersion,
		ActiveWorkspace:      s.ActiveWorkspace,
		SidebarVisible:       s.SidebarVisible,
		SidebarWidth:         s.SidebarWidth,
		SidebarHeight:        s.SidebarHeight,
		SidebarSplitRatio:    s.SidebarSplitRatio,
		SidebarPanelMode:     s.SidebarPanelMode,
		PanelOrientation:     s.PanelOrientation,
		PanelSwapped:         &panelSwapped,
		DrawerOpen:           &drawerOpen,
		DrawerPanelMode:      s.Drawer.PanelMode,
		DrawerWidth:          s.Drawer.Width,
		DrawerHeight:         s.Drawer.Height,
		DrawerSplitRatio:     s.Drawer.SplitRatio,
		SpacesGroupWorktrees: &groupWorktrees,
		Workspaces:           make([]PersistedWorkspace, 0, len(s.Workspaces)),
	}
	for _, ws := range s.Workspaces {
		pw := PersistedWorkspace{
			ID:                ws.ID,
			Name:              ws.Name,
			LocalNameOverride: ws.LocalNameOverride,
			HerdrAppName:      cloneStringPtr(ws.HerdrAppName),
			Cwd:               ws.Cwd,
			Machine:           ws.Machine,
			SourceSpaceID:     ws.SourceSpaceID,
			Pinned:            ws.Pinned,
			GitCommonDir:      ws.GitCommonDir,
			IsWorktree:        ws.IsWorktree,
			ActiveTab:         ws.ActiveTab,
			Tabs:              make([]PersistedTab, 0, len(ws.Tabs)),
		}
		for _, tab := range ws.Tabs {
			pt := PersistedTab{
				ID:                tab.ID,
				Name:              tab.Name,
				CustomName:        tab.CustomName,
				LocalNameOverride: tab.LocalNameOverride,
				HerdrAppName:      cloneStringPtr(tab.HerdrAppName),
				SourceTabID:       tab.SourceTabID,
				Zoomed:            tab.Zoomed,
				Layout: &layout.TileLayout{
					Root:      tab.Layout.Root.Clone(),
					Focus:     tab.Layout.Focus,
					PrevFocus: tab.Layout.PrevFocus,
				},
				Panes: make([]PersistedPane, 0, len(tab.Panes)),
			}
			for _, pid := range tab.Layout.PaneIDs() {
				if pane := tab.Panes[pid]; pane != nil {
					pp := PersistedPane{
						ID:           pane.ID,
						TerminalAddr: pane.TerminalAddr,
						CustomName:   pane.CustomName,
						LastKnownCwd: pane.LastKnownCwd,
						LastAgent:    pane.LastAgent.Clone(),
					}
					if pane.IsWidget() {
						pp.Kind = PaneWidget
						pp.Widget = pane.Widget
						pp.TerminalAddr = ""
						pp.LastAgent = nil
					}
					pt.Panes = append(pt.Panes, pp)
				}
			}
			pw.Tabs = append(pw.Tabs, pt)
		}
		doc.Workspaces = append(doc.Workspaces, pw)
	}
	return doc
}

// RestoreAndReconcile loads a PersistedDoc and reconciles it against live herdr-core terminals.
func (s *AppState) RestoreAndReconcile(raw json.RawMessage, live []hc.Terminal) {
	s.RestoreAndReconcileWithHerdrApp(raw, nil, live)
}

// RestoreAndReconcileWithHerdrApp reconciles persisted ship-herdr state, optional herdr-app
// layout documents (per machine, "" for local), and live herdr-core terminals.
//
// Resolution order for spaces, tab names, and split layouts:
//  1. Saved `ship-herdr` doc (pruning dead panes; inheriting `herdr-app` tab names when a tab
//     wasn't explicitly custom-named in `ship-herdr`).
//  2. `herdr-app` documents (for any live terminals managed by herdr-app, preserving exact
//     space names, tab names, tab ordering, and split trees).
//  3. Remaining live terminals grouped by `herdr.space` / `herdr.tab` labels or `(machine, cwd)`
//     with dynamic auto-inherited tab names.
func (s *AppState) RestoreAndReconcileWithHerdrApp(
	shipRaw json.RawMessage,
	herdrAppByMachine map[string]json.RawMessage,
	live []hc.Terminal,
) {
	s.Terminals = make(map[string]*hc.Terminal, len(live))
	liveSet := make(map[string]*hc.Terminal, len(live))
	for i := range live {
		t := live[i]
		s.Terminals[t.Address] = &t
		if t.IsLive() {
			liveSet[t.Address] = &t
		}
	}

	meta := buildHerdrAppMeta(herdrAppByMachine)
	s.Workspaces = nil
	mounted := make(map[string]bool)

	// 1. Restore saved ship-herdr document (if present).
	if len(shipRaw) > 0 && string(shipRaw) != "null" {
		var doc PersistedDoc
		if err := json.Unmarshal(shipRaw, &doc); err == nil && (doc.SchemaVersion == 1 || doc.SchemaVersion == 2) {
			if doc.SidebarWidth >= 14 && doc.SidebarWidth <= 80 {
				s.SidebarWidth = doc.SidebarWidth
			}
			if doc.SidebarHeight >= 6 && doc.SidebarHeight <= 40 {
				s.SidebarHeight = doc.SidebarHeight
			}
			if doc.SidebarSplitRatio >= 0.15 && doc.SidebarSplitRatio <= 0.85 {
				s.SidebarSplitRatio = doc.SidebarSplitRatio
			}
			if doc.SidebarPanelMode == "split" || doc.SidebarPanelMode == "tabbed" {
				s.SidebarPanelMode = doc.SidebarPanelMode
			}
			if doc.PanelOrientation == "auto" || doc.PanelOrientation == "horizontal" || doc.PanelOrientation == "vertical" {
				s.PanelOrientation = doc.PanelOrientation
			}
			if doc.PanelSwapped != nil {
				s.PanelSwapped = *doc.PanelSwapped
			}
			if doc.DrawerOpen != nil {
				s.Drawer.Open = *doc.DrawerOpen
			}
			if doc.DrawerPanelMode == "split" || doc.DrawerPanelMode == "tabbed" {
				s.Drawer.PanelMode = doc.DrawerPanelMode
			}
			if doc.DrawerWidth >= 24 && doc.DrawerWidth <= 140 {
				s.Drawer.Width = doc.DrawerWidth
			}
			if doc.DrawerHeight >= 6 && doc.DrawerHeight <= 50 {
				s.Drawer.Height = doc.DrawerHeight
			}
			if doc.DrawerSplitRatio >= 0.15 && doc.DrawerSplitRatio <= 0.85 {
				s.Drawer.SplitRatio = doc.DrawerSplitRatio
			}
			if doc.SpacesGroupWorktrees != nil {
				s.SpacesGroupWorktrees = *doc.SpacesGroupWorktrees
			} else {
				s.SpacesGroupWorktrees = true
			}
			s.SidebarVisible = doc.SidebarVisible

			// Pre-seed idCounter past every restored workspace/tab ID before assigning any new IDs
			// so restarts never collide with existing persisted IDs.
			for _, pw := range doc.Workspaces {
				s.seedIDCounter(pw.ID)
				for _, pt := range pw.Tabs {
					s.seedIDCounter(pt.ID)
				}
			}
			seenWSIDs := make(map[string]bool, len(doc.Workspaces))
			seenTabIDs := make(map[string]bool)

			for _, pw := range doc.Workspaces {
				ws := &Workspace{
					ID:                pw.ID,
					Name:              pw.Name,
					LocalNameOverride: pw.LocalNameOverride,
					HerdrAppName:      cloneStringPtr(pw.HerdrAppName),
					Cwd:               pw.Cwd,
					Machine:           pw.Machine,
					SourceSpaceID:     pw.SourceSpaceID,
					Pinned:            pw.Pinned,
					GitCommonDir:      pw.GitCommonDir,
					IsWorktree:        pw.IsWorktree,
					ActiveTab:         pw.ActiveTab,
				}
				if ws.ID == "" || seenWSIDs[ws.ID] {
					ws.ID = s.nextID("ws")
					s.StateDirty = true
				}
				seenWSIDs[ws.ID] = true
				for _, pt := range pw.Tabs {
					if pt.Layout == nil || pt.Layout.Root == nil {
						continue
					}
					panes := make(map[layout.PaneID]*Pane)
					for _, pp := range pt.Panes {
						layout.SyncPaneID(pp.ID)
						if pp.Kind == PaneWidget {
							wk, ok := ParseWidgetKind(string(pp.Widget))
							if !ok {
								continue
							}
							panes[pp.ID] = &Pane{
								ID:           pp.ID,
								Kind:         PaneWidget,
								Widget:       wk,
								CustomName:   pp.CustomName,
								LastKnownCwd: pp.LastKnownCwd,
							}
							continue
						}
						if pp.Kind != "" && pp.Kind != PaneTerminal {
							continue
						}
						if t, alive := liveSet[pp.TerminalAddr]; !alive || mounted[pp.TerminalAddr] || (t.Labels != nil && t.Labels["ship.detached"] == "1") {
							continue
						}
						mounted[pp.TerminalAddr] = true
						panes[pp.ID] = &Pane{
							ID:           pp.ID,
							Kind:         PaneTerminal,
							TerminalAddr: pp.TerminalAddr,
							CustomName:   pp.CustomName,
							LastKnownCwd: pp.LastKnownCwd,
							LastAgent:    pp.LastAgent.Clone(),
						}
					}
					tl := pt.Layout
					layout.NormalizeTree(tl.Root)
					for _, pid := range tl.PaneIDs() {
						if _, ok := panes[pid]; !ok {
							if tl.PaneCount() == 1 {
								tl = nil
								break
							}
							tl.ClosePane(pid)
						}
					}
					if tl == nil || len(panes) == 0 {
						continue
					}
					if !tl.Contains(tl.Focus) {
						ids := tl.PaneIDs()
						if len(ids) > 0 {
							tl.Focus = ids[0]
						}
					}
					tl.SyncStackToFocus()
					tabID := pt.ID
					if tabID == "" || seenTabIDs[tabID] {
						tabID = s.nextID("tab")
						s.StateDirty = true
					}
					seenTabIDs[tabID] = true
					sourceTabID := pt.SourceTabID
					if sourceTabID == "" {
						for _, pid := range tl.PaneIDs() {
							p := panes[pid]
							if p == nil || p.IsWidget() || p.TerminalAddr == "" {
								continue
							}
							if tbID := meta.tabIDByAddr[p.TerminalAddr]; tbID != "" {
								sourceTabID = tbID
								break
							}
							if term := liveSet[p.TerminalAddr]; term != nil && term.Labels != nil {
								if lb := strings.TrimSpace(term.Labels["herdr.tab"]); lb != "" {
									sourceTabID = qualifyAddr(lb, ws.Machine)
									break
								}
							}
						}
					}
					if ws.SourceSpaceID == "" {
						for _, pid := range tl.PaneIDs() {
							p := panes[pid]
							if p == nil || p.IsWidget() || p.TerminalAddr == "" {
								continue
							}
							if spID := meta.spaceIDByAddr[p.TerminalAddr]; spID != "" {
								ws.SourceSpaceID = spID
								if haSpName := meta.spaceNameByID[spID]; haSpName != "" && ws.Name == fallbackWorkspaceName(ws.Cwd, ws.Machine) {
									ws.Name = haSpName
								}
								break
							}
							if term := liveSet[p.TerminalAddr]; term != nil && term.Labels != nil {
								if lb := strings.TrimSpace(term.Labels["herdr.space"]); lb != "" {
									ws.SourceSpaceID = qualifyAddr(lb, ws.Machine)
									if haSpName := meta.spaceNameByID[ws.SourceSpaceID]; haSpName != "" && ws.Name == fallbackWorkspaceName(ws.Cwd, ws.Machine) {
										ws.Name = haSpName
									}
									break
								}
							}
						}
					}

					tabName := strings.TrimSpace(pt.Name)
					customName := pt.CustomName
					localOverride := pt.LocalNameOverride
					herdrAppName := cloneStringPtr(pt.HerdrAppName)
					// Upgrade legacy ship-herdr docs that saved "main"/"tab-N" without custom_name.
					if !customName && !localOverride && tabName != "" && !isDefaultAutoTabName(tabName) {
						customName = true
					}
					if !customName && !localOverride {
						tabName = ""
						// Inherit tab name from herdr-app doc or `where` label if any terminal in this tab has one.
						if sourceTabID != "" {
							if haName := meta.tabNameByID[sourceTabID]; haName != "" {
								tabName = haName
								customName = true
								herdrAppName = strPtr(haName)
							}
						}
						if tabName == "" {
							for _, pid := range tl.PaneIDs() {
								p := panes[pid]
								if p == nil || p.IsWidget() || p.TerminalAddr == "" {
									continue
								}
								if haName := meta.tabNameByAddr[p.TerminalAddr]; haName != "" {
									tabName = haName
									customName = true
									herdrAppName = strPtr(haName)
									break
								}
								if term := liveSet[p.TerminalAddr]; term != nil && term.Labels != nil {
									if _, whereTab := parseWhereLabel(term.Labels["where"]); whereTab != "" {
										tabName = whereTab
										customName = true
										break
									}
								}
							}
						}
					}
					// If linked to a herdr-app tab, record the observed herdr-app baseline and mark
					// divergent saved names as local overrides (upgrading older docs seamlessly).
					if sourceTabID != "" && meta.tabPresentByID[sourceTabID] {
						haName := meta.tabNameByID[sourceTabID]
						if herdrAppName == nil {
							herdrAppName = strPtr(haName)
						}
						if customName && tabName != haName {
							localOverride = true
						}
					}
					ws.Tabs = append(ws.Tabs, &Tab{
						ID:                tabID,
						Name:              tabName,
						CustomName:        customName,
						LocalNameOverride: localOverride,
						HerdrAppName:      herdrAppName,
						SourceTabID:       sourceTabID,
						Zoomed:            pt.Zoomed,
						Layout:            tl,
						Panes:             panes,
					})
				}
				if len(ws.Tabs) > 0 {
					if ws.SourceSpaceID != "" {
						if haSpName, ok := meta.spaceNameByID[ws.SourceSpaceID]; ok && haSpName != "" {
							if ws.HerdrAppName == nil {
								ws.HerdrAppName = strPtr(haSpName)
							}
							if ws.Name != "" && ws.Name != haSpName && ws.Name != fallbackWorkspaceName(ws.Cwd, ws.Machine) {
								ws.LocalNameOverride = true
							}
						}
					}
					if ws.ActiveTab < 0 || ws.ActiveTab >= len(ws.Tabs) {
						ws.ActiveTab = 0
					}
					s.Workspaces = append(s.Workspaces, ws)
				}
			}
			if doc.ActiveWorkspace >= 0 && doc.ActiveWorkspace < len(s.Workspaces) {
				s.ActiveWorkspace = doc.ActiveWorkspace
				s.SelectedWorkspace = doc.ActiveWorkspace
			}
		}
	}

	// 2. Inherit spaces, tab names, ordering, and split trees from herdr-app documents.
	machines := make([]string, 0, len(meta.docs))
	for m := range meta.docs {
		machines = append(machines, m)
	}
	sort.Strings(machines) // local "" first, then remote machines alphabetically

	for _, machine := range machines {
		haDoc := meta.docs[machine]
		for _, sp := range haDoc.Spaces {
			spID := qualifyAddr(sp.ID, machine)
			wsIdx := s.findWorkspaceBySourceID(spID)
			var importedTabs []*Tab

			for _, tb := range sp.Tabs {
				panes := make(map[layout.PaneID]*Pane)
				root, _ := convertHerdrAppTree(tb.Root, machine, sp.Folder, liveSet, mounted, panes)
				if root == nil || len(panes) == 0 {
					continue
				}
				tl := &layout.TileLayout{Root: root}
				ids := tl.PaneIDs()
				if len(ids) > 0 {
					tl.Focus = ids[0]
				}
				tl.SyncStackToFocus()
				tbName := strings.TrimSpace(tb.Name)
				importedTabs = append(importedTabs, &Tab{
					ID:           s.nextID("tab"),
					Name:         tbName,
					CustomName:   tbName != "",
					HerdrAppName: strPtr(tbName),
					SourceTabID:  qualifyAddr(tb.ID, machine),
					Layout:       tl,
					Panes:        panes,
				})
			}

			if len(importedTabs) == 0 {
				continue
			}

			if wsIdx >= 0 {
				s.Workspaces[wsIdx].Tabs = append(s.Workspaces[wsIdx].Tabs, importedTabs...)
			} else {
				wsName := strings.TrimSpace(sp.Name)
				var haSpaceName *string
				if wsName != "" {
					haSpaceName = strPtr(wsName)
				} else {
					wsName = fallbackWorkspaceName(sp.Folder, machine)
				}
				s.Workspaces = append(s.Workspaces, &Workspace{
					ID:            s.nextID("ws"),
					Name:          wsName,
					HerdrAppName:  haSpaceName,
					Cwd:           sp.Folder,
					Machine:       machine,
					SourceSpaceID: spID,
					Tabs:          importedTabs,
					ActiveTab:     0,
				})
			}
		}
	}

	// 3. Adopt any remaining live terminals using herdr.space/herdr.tab labels or (machine, cwd),
	// skipping terminals explicitly detached via `close --keep` (`ship.detached=1`).
	var orphans []*hc.Terminal
	for addr, t := range liveSet {
		if !mounted[addr] && (t.Labels == nil || t.Labels["ship.detached"] != "1") {
			orphans = append(orphans, t)
		}
	}
	sort.Slice(orphans, func(i, j int) bool {
		if orphans[i].CreatedMs != orphans[j].CreatedMs {
			return orphans[i].CreatedMs < orphans[j].CreatedMs
		}
		return orphans[i].Address < orphans[j].Address
	})

	for _, t := range orphans {
		machine := ""
		if idx := strings.IndexByte(t.Address, '/'); idx > 0 {
			machine = t.Address[:idx]
		}
		cwd := t.EffectiveCwd()

		var labelSpaceID, labelTabID string
		if t.Labels != nil {
			if sp := strings.TrimSpace(t.Labels["herdr.space"]); sp != "" {
				labelSpaceID = qualifyAddr(sp, machine)
			}
			if tb := strings.TrimSpace(t.Labels["herdr.tab"]); tb != "" {
				labelTabID = qualifyAddr(tb, machine)
			}
		}

		// If this terminal shares a herdr.tab ID with an already-created tab, split into that tab!
		if labelTabID != "" {
			if wi, ti := s.findTabBySourceID(labelTabID); wi >= 0 && ti >= 0 {
				tab := s.Workspaces[wi].Tabs[ti]
				newID := tab.Layout.SplitFocused(layout.SplitVertical, 0.5)
				if newID != 0 {
					tab.Panes[newID] = &Pane{
						ID:           newID,
						TerminalAddr: t.Address,
						LastKnownCwd: cwd,
					}
					mounted[t.Address] = true
					continue
				}
			}
		}

		var whereSpace, whereTab string
		if t.Labels != nil {
			whereSpace, whereTab = parseWhereLabel(t.Labels["where"])
		}

		tabName := ""
		if labelTabID != "" {
			if n, ok := meta.tabNameByID[labelTabID]; ok && n != "" {
				tabName = n
			}
		}
		if tabName == "" {
			if n, ok := meta.tabNameByAddr[t.Address]; ok && n != "" {
				tabName = n
			}
		}
		if tabName == "" && whereTab != "" {
			tabName = whereTab
		}

		wsIdx := -1
		if labelSpaceID != "" {
			wsIdx = s.findWorkspaceBySourceID(labelSpaceID)
		}
		if wsIdx < 0 {
			wsIdx = s.findWorkspaceByKey(machine, cwd)
		}

		if wsIdx >= 0 {
			tab, _ := s.AddTab(wsIdx, tabName, t.Address)
			if tab != nil && labelTabID != "" {
				tab.SourceTabID = labelTabID
			}
		} else {
			wsName := ""
			if labelSpaceID != "" {
				wsName = meta.spaceNameByID[labelSpaceID]
			}
			if wsName == "" {
				wsName = meta.spaceNameByAddr[t.Address]
			}
			if wsName == "" && whereSpace != "" {
				wsName = whereSpace
			}
			if wsName == "" {
				wsName = fallbackWorkspaceName(cwd, machine)
			}
			ws, tab, _ := s.AddWorkspace(wsName, cwd, machine, t.Address)
			if ws != nil && labelSpaceID != "" {
				ws.SourceSpaceID = labelSpaceID
			}
			if tab != nil {
				if tabName != "" {
					tab.Name = tabName
					tab.CustomName = true
				}
				if labelTabID != "" {
					tab.SourceTabID = labelTabID
				}
			}
		}
		mounted[t.Address] = true
	}

	if len(s.Workspaces) > 0 {
		if s.ActiveWorkspace < 0 || s.ActiveWorkspace >= len(s.Workspaces) {
			s.ActiveWorkspace = 0
		}
		s.SelectedWorkspace = s.ActiveWorkspace
	}
}

func (s *AppState) findWorkspaceByKey(machine, cwd string) int {
	for i, ws := range s.Workspaces {
		if ws.Machine == machine && ws.Cwd == cwd {
			return i
		}
	}
	return -1
}

func (s *AppState) findWorkspaceBySourceID(sourceID string) int {
	if sourceID == "" {
		return -1
	}
	for i, ws := range s.Workspaces {
		if ws.SourceSpaceID == sourceID {
			return i
		}
	}
	return -1
}

func (s *AppState) findTabBySourceID(sourceTabID string) (int, int) {
	if sourceTabID == "" {
		return -1, -1
	}
	for wi, ws := range s.Workspaces {
		for ti, tab := range ws.Tabs {
			if tab.SourceTabID == sourceTabID {
				return wi, ti
			}
		}
	}
	return -1, -1
}
