package state

import (
	"encoding/json"
	"path/filepath"
	"sort"
	"strings"

	"github.com/herdrdev/ship-herdr/internal/hc"
	"github.com/herdrdev/ship-herdr/internal/layout"
)

// DocName is the herdr-core document key used to persist ship-herdr's layout & workspaces.
const DocName = "ship-herdr"

// PersistedDoc is the schema stored via herdr-core's doc.set / doc.get.
type PersistedDoc struct {
	SchemaVersion     int                  `json:"schema_version"`
	ActiveWorkspace   int                  `json:"active_workspace"`
	SidebarVisible    bool                 `json:"sidebar_visible"`
	SidebarWidth      int                  `json:"sidebar_width"`
	SidebarSplitRatio float64              `json:"sidebar_split_ratio"`
	Workspaces        []PersistedWorkspace `json:"workspaces"`
}

type PersistedWorkspace struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Cwd       string         `json:"cwd"`
	Machine   string         `json:"machine,omitempty"`
	ActiveTab int            `json:"active_tab"`
	Tabs      []PersistedTab `json:"tabs"`
}

type PersistedTab struct {
	ID     string             `json:"id"`
	Name   string             `json:"name"`
	Zoomed bool               `json:"zoomed,omitempty"`
	Layout *layout.TileLayout `json:"layout"`
	Panes  []PersistedPane    `json:"panes"`
}

type PersistedPane struct {
	ID           layout.PaneID `json:"id"`
	TerminalAddr string        `json:"terminal_addr"`
	CustomName   string        `json:"custom_name,omitempty"`
	LastKnownCwd string        `json:"last_known_cwd,omitempty"`
}

// ExportDoc builds a PersistedDoc snapshot from current state.
func (s *AppState) ExportDoc() PersistedDoc {
	doc := PersistedDoc{
		SchemaVersion:     1,
		ActiveWorkspace:   s.ActiveWorkspace,
		SidebarVisible:    s.SidebarVisible,
		SidebarWidth:      s.SidebarWidth,
		SidebarSplitRatio: s.SidebarSplitRatio,
		Workspaces:        make([]PersistedWorkspace, 0, len(s.Workspaces)),
	}
	for _, ws := range s.Workspaces {
		pw := PersistedWorkspace{
			ID:        ws.ID,
			Name:      ws.Name,
			Cwd:       ws.Cwd,
			Machine:   ws.Machine,
			ActiveTab: ws.ActiveTab,
			Tabs:      make([]PersistedTab, 0, len(ws.Tabs)),
		}
		for _, tab := range ws.Tabs {
			pt := PersistedTab{
				ID:     tab.ID,
				Name:   tab.Name,
				Zoomed: tab.Zoomed,
				Layout: &layout.TileLayout{
					Root:      tab.Layout.Root.Clone(),
					Focus:     tab.Layout.Focus,
					PrevFocus: tab.Layout.PrevFocus,
				},
				Panes: make([]PersistedPane, 0, len(tab.Panes)),
			}
			for _, pid := range tab.Layout.PaneIDs() {
				if pane := tab.Panes[pid]; pane != nil {
					pt.Panes = append(pt.Panes, PersistedPane{
						ID:           pane.ID,
						TerminalAddr: pane.TerminalAddr,
						CustomName:   pane.CustomName,
						LastKnownCwd: pane.LastKnownCwd,
					})
				}
			}
			pw.Tabs = append(pw.Tabs, pt)
		}
		doc.Workspaces = append(doc.Workspaces, pw)
	}
	return doc
}

// RestoreAndReconcile loads a PersistedDoc (if non-empty) and reconciles it against live herdr-core terminals.
// Dead/vanished panes are pruned from saved tabs; any live terminals not present in the saved doc are
// adopted into workspaces grouped by machine + working directory so nothing running in core is hidden.
func (s *AppState) RestoreAndReconcile(raw json.RawMessage, live []hc.Terminal) {
	s.Terminals = make(map[string]*hc.Terminal, len(live))
	liveSet := make(map[string]*hc.Terminal, len(live))
	for i := range live {
		t := live[i]
		s.Terminals[t.Address] = &t
		if t.IsLive() {
			liveSet[t.Address] = &t
		}
	}

	s.Workspaces = nil
	mounted := make(map[string]bool)

	if len(raw) > 0 && string(raw) != "null" {
		var doc PersistedDoc
		if err := json.Unmarshal(raw, &doc); err == nil && doc.SchemaVersion == 1 {
			if doc.SidebarWidth >= 14 && doc.SidebarWidth <= 80 {
				s.SidebarWidth = doc.SidebarWidth
			}
			if doc.SidebarSplitRatio >= 0.15 && doc.SidebarSplitRatio <= 0.85 {
				s.SidebarSplitRatio = doc.SidebarSplitRatio
			}
			s.SidebarVisible = doc.SidebarVisible

			for _, pw := range doc.Workspaces {
				ws := &Workspace{
					ID:        pw.ID,
					Name:      pw.Name,
					Cwd:       pw.Cwd,
					Machine:   pw.Machine,
					ActiveTab: pw.ActiveTab,
				}
				if ws.ID == "" {
					ws.ID = s.nextID("ws")
				}
				for _, pt := range pw.Tabs {
					if pt.Layout == nil || pt.Layout.Root == nil {
						continue
					}
					panes := make(map[layout.PaneID]*Pane)
					for _, pp := range pt.Panes {
						layout.SyncPaneID(pp.ID)
						if _, alive := liveSet[pp.TerminalAddr]; !alive || mounted[pp.TerminalAddr] {
							continue
						}
						mounted[pp.TerminalAddr] = true
						panes[pp.ID] = &Pane{
							ID:           pp.ID,
							TerminalAddr: pp.TerminalAddr,
							CustomName:   pp.CustomName,
							LastKnownCwd: pp.LastKnownCwd,
						}
					}
					// Prune dead pane IDs from the layout tree.
					tl := pt.Layout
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
					tabID := pt.ID
					if tabID == "" {
						tabID = s.nextID("tab")
					}
					ws.Tabs = append(ws.Tabs, &Tab{
						ID:     tabID,
						Name:   pt.Name,
						Zoomed: pt.Zoomed,
						Layout: tl,
						Panes:  panes,
					})
				}
				if len(ws.Tabs) > 0 {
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

	// Adopt any live terminals not yet mounted in a workspace.
	var orphans []*hc.Terminal
	for addr, t := range liveSet {
		if !mounted[addr] {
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
		wsIdx := s.findWorkspaceByKey(machine, cwd)
		if wsIdx >= 0 {
			tabName := t.DisplayName()
			s.AddTab(wsIdx, tabName, t.Address)
		} else {
			name := filepath.Base(cwd)
			if name == "" || name == "." || name == "/" {
				if machine != "" {
					name = machine
				} else {
					name = "default"
				}
			}
			s.AddWorkspace(name, cwd, machine, t.Address)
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
