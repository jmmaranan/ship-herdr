package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

// PaneActionHit maps a clickable frame header button (⤢/⤡ zoom, ⋮ menu, × close)
// on a PaneWidget frame to its pane ID and screen rect.
type PaneActionHit struct {
	PaneID layout.PaneID
	Action string // "zoom", "menu", "close"
	Rect   layout.Rect
}

// WidgetPaneGeometry stores rendered hit rects for one PaneWidget leaf's inner content.
type WidgetPaneGeometry struct {
	PaneID layout.PaneID
	Widget state.WidgetKind
	Rect   layout.Rect

	// Spaces widget hit rects
	SpaceRows        []state.SidebarSpaceRow
	SpaceVisibleRows []HitRow
	SpaceToggleRects []HitRow
	SpaceMenuRects   []HitRow

	// Herd widget hit rects
	HerdEntries     []state.AgentEntry
	HerdLowerRows   []state.SidebarRow
	HerdVisibleRows []HitRow
	HerdPinRects    []HitRow
	HerdInboxRects  []HitRow
	HerdMenuRects   []HitRow

	// Files / Changes widget hit geometry (reuses DrawerGeometry directly)
	Drawer DrawerGeometry

	// Board widget hit geometry (reuses ModalGeometry directly)
	Board ModalGeometry
}

func renderWidgetPaneContent(
	screen tcell.Screen,
	st *state.AppState,
	pane *state.Pane,
	pr layout.PaneRect,
	geom *ViewGeometry,
	cfg config.Config,
	pal config.Palette,
	now time.Time,
) (curX, curY int, curVisible bool) {
	content := pr.Inner
	if content.Empty() || pane == nil {
		return 0, 0, false
	}
	wg := &WidgetPaneGeometry{
		PaneID: pane.ID,
		Widget: pane.Widget,
		Rect:   content,
	}
	if geom.WidgetPanes == nil {
		geom.WidgetPanes = make(map[layout.PaneID]*WidgetPaneGeometry, 2)
	}
	geom.WidgetPanes[pane.ID] = wg

	switch pane.Widget {
	case state.WidgetSpaces:
		renderWidgetSpaces(screen, content, st, pr.IsFocused, wg, geom.IsMobile, cfg, pal, now)
	case state.WidgetHerd:
		renderWidgetHerd(screen, content, st, pr.IsFocused, wg, geom.IsMobile, cfg, pal, now)
	case state.WidgetFiles:
		return renderWidgetDrawer(screen, content, st, pr.IsFocused, DrawerTabFiles, wg, geom.IsMobile, cfg, pal)
	case state.WidgetChanges:
		return renderWidgetDrawer(screen, content, st, pr.IsFocused, DrawerTabChanges, wg, geom.IsMobile, cfg, pal)
	case state.WidgetBoard:
		return renderWidgetBoard(screen, content, st, wg, geom.IsMobile, cfg, pal, now)
	default:
		paneBg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
		fillRect(screen, content, ' ', tcell.StyleDefault.Background(paneBg))
		drawText(screen, content.X+1, content.Y, maxInt(0, content.W-2), "unknown widget", tcell.StyleDefault.Background(paneBg).Foreground(pal.Overlay1))
	}
	return 0, 0, false
}

func renderWidgetSpaces(
	screen tcell.Screen,
	area layout.Rect,
	st *state.AppState,
	paneFocused bool,
	wg *WidgetPaneGeometry,
	isMobile bool,
	cfg config.Config,
	pal config.Palette,
	now time.Time,
) {
	bg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	fillRect(screen, area, ' ', tcell.StyleDefault.Background(bg).Foreground(pal.Text))

	rows := st.SidebarSpaceRows()
	wg.SpaceRows = rows
	if len(rows) == 0 {
		drawText(screen, area.X+1, area.Y, maxInt(0, area.W-2), "No workspaces", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
		return
	}

	rowStep := EffectiveListRowStep(cfg, isMobile)
	visRows := maxInt(1, area.H/rowStep)
	scroll := st.SidebarWSScroll
	maxScroll := maxInt(0, len(rows)-visRows)
	if scroll > maxScroll {
		scroll = maxScroll
	}
	if scroll < 0 {
		scroll = 0
	}

	// Reuse existing sidebar row renderers via a lightweight ViewGeometry copy.
	localGeom := ViewGeometry{
		IsMobile:         isMobile,
		SidebarSpaceRows: rows,
	}
	// Highlight active selection when focused in ModeNormal.
	savedDock := st.FocusedDockPane
	savedSec := st.NavigateSection
	if paneFocused && st.Mode == state.ModeNormal && st.FocusedDockPane == 0 {
		st.FocusedDockPane = state.DockSpacesPaneID
		st.NavigateSection = 0
	}
	defer func() {
		st.FocusedDockPane = savedDock
		st.NavigateSection = savedSec
	}()

	var lb lineBuf
	for vi := 0; vi < visRows && scroll+vi < len(rows); vi++ {
		idx := scroll + vi
		y := area.Y + vi*rowStep
		if y >= area.Y+area.H {
			break
		}
		lb.reset(area.W, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Text))
		drawSidebarSpaceRow(&lb, 0, area.W, idx, localGeom, st, cfg, pal, now)
		lb.flush(screen, area.X, y)
		if rowStep >= 2 && y+1 < area.Y+area.H {
			lb.reset(area.W, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))
			drawSidebarSpaceSubRow(&lb, 0, area.W, idx, localGeom, st, cfg, pal)
			lb.flush(screen, area.X, y+1)
		}
		rowRect := layout.Rect{X: area.X, Y: y, W: area.W, H: minInt(rowStep, area.Y+area.H-y)}
		wg.SpaceVisibleRows = append(wg.SpaceVisibleRows, HitRow{Index: idx, Rect: rowRect})
		sr := rows[idx]
		if sr.Kind == state.SidebarSpaceRowWorkspace && area.W >= 6 {
			// Record disclosure toggle rect (first 3 cols) and trailing menu button (last 3 cols).
			wg.SpaceToggleRects = append(wg.SpaceToggleRects, HitRow{
				Index: idx,
				Rect:  layout.Rect{X: area.X, Y: y, W: 3, H: 1},
			})
			wg.SpaceMenuRects = append(wg.SpaceMenuRects, HitRow{
				Index: idx,
				Rect:  layout.Rect{X: area.X + area.W - 3, Y: y, W: 3, H: 1},
			})
		}
	}
	if scroll > 0 && area.W >= 2 {
		screen.Put(area.X+area.W-1, area.Y, "▲", tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
	}
	if scroll+visRows < len(rows) && area.W >= 2 && area.H >= 1 {
		screen.Put(area.X+area.W-1, area.Y+area.H-1, "▼", tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
	}
}

func renderWidgetHerd(
	screen tcell.Screen,
	area layout.Rect,
	st *state.AppState,
	paneFocused bool,
	wg *WidgetPaneGeometry,
	isMobile bool,
	cfg config.Config,
	pal config.Palette,
	now time.Time,
) {
	bg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	fillRect(screen, area, ' ', tcell.StyleDefault.Background(bg).Foreground(pal.Text))

	rows, entries := st.SidebarLowerRows()
	wg.HerdLowerRows = rows
	wg.HerdEntries = entries

	// Compact summary row at top when height allows.
	listArea := area
	if area.H >= 3 {
		groupLbl, sortLbl, filterLbl := sidebarDividerBadgeLabels(st)
		summary := fmt.Sprintf(" %s · %s", groupLbl, sortLbl)
		if filterLbl != "" {
			summary += " · " + filterLbl
		}
		total := sidebarHerdTotalCount(rows, entries)
		if total > 0 {
			summary = fmt.Sprintf(" %d%s", total, summary)
		}
		hdrBg := m3SurfaceBg(pal, pal.PanelBg, pal.Surface)
		fillRect(screen, layout.Rect{X: area.X, Y: area.Y, W: area.W, H: 1}, ' ', tcell.StyleDefault.Background(hdrBg).Foreground(pal.Subtext0))
		drawText(screen, area.X, area.Y, area.W, summary, tcell.StyleDefault.Background(hdrBg).Foreground(pal.Subtext0))
		listArea = layout.Rect{X: area.X, Y: area.Y + 1, W: area.W, H: area.H - 1}
	}

	if len(rows) == 0 {
		drawText(screen, listArea.X+1, listArea.Y, maxInt(0, listArea.W-2), "No active agents or terminals", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
		return
	}

	rowStep := EffectiveListRowStep(cfg, isMobile)
	visRows := maxInt(1, listArea.H/rowStep)
	scroll := st.SidebarAgentScroll
	maxScroll := maxInt(0, len(rows)-visRows)
	if scroll > maxScroll {
		scroll = maxScroll
	}
	if scroll < 0 {
		scroll = 0
	}

	localGeom := ViewGeometry{
		IsMobile:         isMobile,
		SidebarLowerRows: rows,
		AgentEntries:     entries,
	}
	savedDock := st.FocusedDockPane
	savedSec := st.NavigateSection
	if paneFocused && st.Mode == state.ModeNormal && st.FocusedDockPane == 0 {
		st.FocusedDockPane = state.DockHerdPaneID
		st.NavigateSection = 1
	}
	defer func() {
		st.FocusedDockPane = savedDock
		st.NavigateSection = savedSec
	}()

	var lb lineBuf
	for vi := 0; vi < visRows && scroll+vi < len(rows); vi++ {
		idx := scroll + vi
		y := listArea.Y + vi*rowStep
		if y >= listArea.Y+listArea.H {
			break
		}
		lb.reset(listArea.W, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Text))
		drawSidebarLowerRow(&lb, 0, listArea.W, idx, localGeom, st, cfg, pal, now)
		lb.flush(screen, listArea.X, y)
		if rowStep >= 2 && y+1 < listArea.Y+listArea.H {
			lb.reset(listArea.W, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))
			drawSidebarLowerSubRow(&lb, 0, listArea.W, idx, localGeom, st, cfg, pal)
			lb.flush(screen, listArea.X, y+1)
		}
		rowRect := layout.Rect{X: listArea.X, Y: y, W: listArea.W, H: minInt(rowStep, listArea.Y+listArea.H-y)}
		row := rows[idx]
		wg.HerdVisibleRows = append(wg.HerdVisibleRows, HitRow{
			Index: idx,
			Addr:  row.Entry.TerminalAddr,
			Rect:  rowRect,
		})
		if row.Kind == state.SidebarRowEntry && listArea.W >= 8 {
			wg.HerdMenuRects = append(wg.HerdMenuRects, HitRow{
				Index: row.EntryIndex,
				Addr:  row.Entry.TerminalAddr,
				Rect:  layout.Rect{X: listArea.X + listArea.W - 3, Y: y, W: 3, H: 1},
			})
		}
	}
	if scroll > 0 && listArea.W >= 2 {
		screen.Put(listArea.X+listArea.W-1, listArea.Y, "▲", tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
	}
	if scroll+visRows < len(rows) && listArea.W >= 2 && listArea.H >= 1 {
		screen.Put(listArea.X+listArea.W-1, listArea.Y+listArea.H-1, "▼", tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
	}
}

func renderWidgetDrawer(
	screen tcell.Screen,
	area layout.Rect,
	st *state.AppState,
	paneFocused bool,
	tab DrawerTab,
	wg *WidgetPaneGeometry,
	isMobile bool,
	cfg config.Config,
	pal config.Palette,
) (int, int, bool) {
	vm := buildDrawerViewModel(st, cfg, isMobile, DockNone)
	vm.PanelMode = "tabbed"
	vm.EmbedInPane = true
	vm.Tab = tab
	vm.PanelFocused = paneFocused && st.Mode == state.ModeNormal && st.FocusedDockPane == 0
	vm.PanelZoomed = false
	curX, curY, curVis, dGeom := RenderDrawer(screen, area, pal, vm)
	wg.Drawer = dGeom
	return curX, curY, curVis
}

func renderWidgetBoard(
	screen tcell.Screen,
	area layout.Rect,
	st *state.AppState,
	wg *WidgetPaneGeometry,
	isMobile bool,
	cfg config.Config,
	pal config.Palette,
	now time.Time,
) (int, int, bool) {
	bs := st.WidgetBoard
	if bs == nil {
		bs = &state.BoardWidgetState{}
	}
	m := &state.ModalState{
		Kind:              state.ModalBoard,
		BoardCol:          bs.Col,
		BoardSearchActive: bs.SearchActive,
		Query:             bs.Query,
		BoardSel:          bs.Sel,
		BoardSelAddr:      bs.SelAddr,
		BoardScroll:       bs.Scroll,
		BoardShowShelved:  bs.ShowShelved,
		BoardShowAll:      bs.ShowAll,
	}
	rawCols, shelvedCount := st.BuildBoardColumns(now, m.BoardShowShelved, m.BoardShowAll)
	cols, matchedCount, totalCount := state.FilterBoardColumns(rawCols, m.Query)

	activeCol := m.BoardCol
	if activeCol < 0 {
		activeCol = 0
	}
	if activeCol > 3 {
		activeCol = 3
	}
	var resolvedSel [4]int
	var shownAddr [4]string
	for ci := 0; ci < 4; ci++ {
		entries := cols[ci].Entries
		if len(entries) == 0 {
			continue
		}
		sel := -1
		if addr := m.BoardSelAddr[ci]; addr != "" {
			for idx, e := range entries {
				if e.TerminalAddr == addr {
					sel = idx
					break
				}
			}
		}
		if sel < 0 {
			sel = m.BoardSel[ci]
			if sel < 0 {
				sel = 0
			}
			if sel >= len(entries) {
				sel = len(entries) - 1
			}
		}
		resolvedSel[ci] = sel
		shownAddr[ci] = entries[sel].TerminalAddr
	}
	bg := m3SurfaceBg(pal, pal.SurfaceLowest, pal.SurfaceLow)
	fillRect(screen, area, ' ', tcell.StyleDefault.Background(bg))
	mg := ModalGeometry{
		Box:            area,
		BoardShownAddr: shownAddr,
		DesktopCtrl:    !isMobile,
	}
	curX, curY, curVis, mg := renderBoardIntoRect(screen, area, bg, st, m, cfg, isMobile, area.W >= 82, false, mg, cols, shelvedCount, matchedCount, totalCount, activeCol, resolvedSel, shownAddr, pal, now)
	wg.Board = mg
	return curX, curY, curVis
}

// widgetPaneHeaderButtons returns the right-aligned "⤢ ⋮ ×" action controls (or "⤡" when zoomed)
// and records clickable PaneActionHits into geom.
func widgetPaneHeaderButtons(
	pane *state.Pane,
	tab *state.Tab,
	pr layout.PaneRect,
	boxed bool,
	geom *ViewGeometry,
) (buttons string, startX int) {
	if pane == nil || (!pane.IsWidget() && len(pr.StackPanes) <= 1) {
		return "", 0
	}
	zoomGlyph := '⤢'
	if tab != nil && tab.Zoomed && pr.IsFocused {
		zoomGlyph = '⤡'
	}
	rightPad := 1
	if boxed {
		rightPad = 2
	}
	rightEdge := pr.Rect.X + pr.Rect.W - rightPad
	if pr.IsFocused && !geom.PaneCycleRect.Empty() && geom.PaneCycleRect.Y == pr.Rect.Y && geom.PaneCycleRect.X < rightEdge {
		rightEdge = geom.PaneCycleRect.X - 1
	}
	// Layout: "⤢ ⋮ ×" (7 cells) when wide enough, else "×" (1 cell).
	if rightEdge-pr.Rect.X >= 14 {
		buttons = fmt.Sprintf(" %c ⋮ × ", zoomGlyph)
		startX = rightEdge - runewidth.StringWidth(buttons)
		if startX > pr.Rect.X+4 {
			geom.PaneActionHits = append(geom.PaneActionHits,
				PaneActionHit{PaneID: pane.ID, Action: "zoom", Rect: layout.Rect{X: startX, Y: pr.Rect.Y, W: 3, H: 1}},
				PaneActionHit{PaneID: pane.ID, Action: "menu", Rect: layout.Rect{X: startX + 3, Y: pr.Rect.Y, W: 2, H: 1}},
				PaneActionHit{PaneID: pane.ID, Action: "close", Rect: layout.Rect{X: startX + 5, Y: pr.Rect.Y, W: 2, H: 1}},
			)
			return buttons, startX
		}
	}
	if rightEdge-pr.Rect.X >= 5 {
		buttons = "×"
		startX = rightEdge - 1
		if startX > pr.Rect.X+1 {
			geom.PaneActionHits = append(geom.PaneActionHits,
				PaneActionHit{PaneID: pane.ID, Action: "close", Rect: layout.Rect{X: startX, Y: pr.Rect.Y, W: 1, H: 1}},
			)
			return buttons, startX
		}
	}
	return "", 0
}

func widgetPaneTitle(pane *state.Pane, tab *state.Tab, isFocused, isMobile bool) string {
	if pane == nil {
		return "Widget"
	}
	title := strings.TrimSpace(pane.CustomName)
	if title == "" {
		title = state.WidgetTitle(pane.Widget)
	}
	if tab != nil && tab.Zoomed && isFocused {
		if isMobile {
			title += " [Z]"
		} else {
			title += " [ZOOM]"
		}
	}
	return title
}
