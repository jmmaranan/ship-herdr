package state

import (
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/herdrdev/ship-herdr/internal/hc"
	"github.com/herdrdev/ship-herdr/internal/layout"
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

// herdrAppMeta caches space/tab names and IDs indexed by terminal address and herdr.tab/herdr.space IDs.
type herdrAppMeta struct {
	tabNameByAddr   map[string]string
	spaceNameByAddr map[string]string
	tabIDByAddr     map[string]string
	spaceIDByAddr   map[string]string
	tabNameByID     map[string]string
	tabPresentByID  map[string]bool
	spaceNameByID   map[string]string
	docs            map[string]HerdrAppDoc // machine -> parsed doc ("" for local)
}

func buildHerdrAppMeta(rawByMachine map[string]json.RawMessage) *herdrAppMeta {
	m := &herdrAppMeta{
		tabNameByAddr:   make(map[string]string),
		spaceNameByAddr: make(map[string]string),
		tabIDByAddr:     make(map[string]string),
		spaceIDByAddr:   make(map[string]string),
		tabNameByID:     make(map[string]string),
		tabPresentByID:  make(map[string]bool),
		spaceNameByID:   make(map[string]string),
		docs:            make(map[string]HerdrAppDoc),
	}
	for machine, raw := range rawByMachine {
		doc, ok := ParseHerdrAppDoc(raw)
		if !ok {
			continue
		}
		m.docs[machine] = doc
		for _, sp := range doc.Spaces {
			spID := qualifyAddr(sp.ID, machine)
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
		if !alive || mounted[addr] {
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

// SyncHerdrAppNames updates workspace and tab names from a fresh herdr-app document
// (e.g. after receiving a live `doc` event for "herdr-app") without disrupting focus.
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
			// If this tab is linked to a herdr-app tab ID, follow both renames and name clears.
			if tab.SourceTabID != "" && meta.tabPresentByID[tab.SourceTabID] {
				name := meta.tabNameByID[tab.SourceTabID]
				wantCustom := name != ""
				if tab.Name != name || tab.CustomName != wantCustom {
					tab.Name = name
					tab.CustomName = wantCustom
					changed = true
				}
				continue
			}
			// Otherwise, don't clobber a name explicitly set inside ship-herdr.
			if tab.CustomName && tab.SourceTabID == "" {
				continue
			}
			for _, pid := range tab.Layout.PaneIDs() {
				pane := tab.Panes[pid]
				if pane == nil {
					continue
				}
				if tbID := meta.tabIDByAddr[pane.TerminalAddr]; tbID != "" {
					tab.SourceTabID = tbID
					name := meta.tabNameByID[tbID]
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
		// Link workspace space ID if missing and sync space name if inherited from herdr-app.
		if ws.SourceSpaceID == "" {
			for _, tab := range ws.Tabs {
				for _, pid := range tab.Layout.PaneIDs() {
					if pane := tab.Panes[pid]; pane != nil {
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
			if name, ok := meta.spaceNameByID[ws.SourceSpaceID]; ok && name != "" && ws.Name != name {
				ws.Name = name
				changed = true
			}
		}
	}
	return changed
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
