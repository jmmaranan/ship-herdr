package ui

import (
	"fmt"
	"math"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"

	"github.com/herdrdev/ship-herdr/internal/config"
	"github.com/herdrdev/ship-herdr/internal/layout"
	"github.com/herdrdev/ship-herdr/internal/programs"
	"github.com/herdrdev/ship-herdr/internal/state"
)

// HitRow maps a rendered sidebar row to its index and screen rect.
type HitRow struct {
	Index int
	Rect  layout.Rect
}

// TabHit maps a tab pill in the tab bar to its tab index and screen rect.
type TabHit struct {
	TabIdx int
	Rect   layout.Rect
}

// ModalButtonHit maps an interactive button or chip inside a modal to its ID and screen rect.
type ModalButtonHit struct {
	ID   string
	Rect layout.Rect
}

// ModalGeometry holds the bounding box and hit-test targets for the active rendered modal.
type ModalGeometry struct {
	Box     layout.Rect
	Rows    []HitRow
	Buttons []ModalButtonHit
}

// ViewGeometry holds every computed region and hit-test target for a frame.
// Computed purely from (width, height, state) with zero side effects.
type ViewGeometry struct {
	Full               layout.Rect
	IsMobile           bool
	MobileInboxOpen    bool
	SidebarRect        layout.Rect
	SidebarWSRect      layout.Rect
	SidebarDividerRect layout.Rect
	SidebarAgentRect   layout.Rect
	SidebarResizeX     int
	NewWSRect          layout.Rect

	MainRect      layout.Rect
	TabBarRect    layout.Rect
	TerminalArea  layout.Rect
	StatusBarRect layout.Rect

	Panes        []layout.PaneRect
	SplitBorders []layout.SplitBorder
	PaneIndex    int
	PaneCount    int
	PaneCycleRect layout.Rect

	WorkspaceRows        []HitRow
	SidebarWSHasAbove    bool
	SidebarWSHasBelow    bool
	AgentEntries         []state.AgentEntry
	AgentRows            []HitRow
	SidebarLowerRows     []state.SidebarRow
	SidebarVisibleRows   []HitRow
	SidebarAgentHasAbove bool
	SidebarAgentHasBelow bool
	SidebarGroupRect     layout.Rect
	SidebarSortRect      layout.Rect
	SidebarFilterRect    layout.Rect
	InboxButtonRect      layout.Rect
	TabHits              []TabHit
	TabScrollLeftRect    layout.Rect
	TabScrollRightRect   layout.Rect
	TabHasLeft           bool
	TabHasRight          bool
	NewTabRect           layout.Rect
	Modal                ModalGeometry
}

// IsMobileViewport reports whether the viewport should use compact/mobile layout.
// mode may be "auto" (default), "mobile", or "desktop".
func IsMobileViewport(w, h int, mode string) bool {
	switch mode {
	case "mobile":
		return true
	case "desktop":
		return false
	default:
		if w <= 0 {
			return false
		}
		return w < 80 || (h > w && w < 100)
	}
}

// ComputeGeometry calculates all screen regions and pane/hit rectangles for the frame.
func ComputeGeometry(w, h int, st *state.AppState) ViewGeometry {
	return ComputeGeometryWithConfig(w, h, st, config.Default())
}

// ComputeGeometryWithConfig calculates all screen regions using cfg's icon/status/layout settings.
func ComputeGeometryWithConfig(w, h int, st *state.AppState, cfg config.Config) ViewGeometry {
	g := ViewGeometry{
		Full:           layout.Rect{X: 0, Y: 0, W: w, H: h},
		SidebarResizeX: -1,
	}
	if w <= 0 || h <= 0 || st == nil {
		return g
	}

	layoutMode := cfg.LayoutMode
	if st.LayoutMode != "" {
		layoutMode = st.LayoutMode
	}
	g.IsMobile = IsMobileViewport(w, h, layoutMode)

	bodyH := h
	if st.StatusBarVisible && h >= 2 {
		bodyH = h - 1
		g.StatusBarRect = layout.Rect{X: 0, Y: h - 1, W: w, H: 1}
	}

	mainX := 0
	mainW := w
	if !g.IsMobile && st.SidebarVisible && w >= 36 {
		sw := st.SidebarWidth
		if sw < 14 {
			sw = 14
		}
		if sw > w/2 {
			sw = w / 2
		}
		g.computeSidebarLayout(st, layout.Rect{X: 0, Y: 0, W: sw, H: bodyH}, true)
		mainX = sw
		mainW = w - sw
	}

	g.MainRect = layout.Rect{X: mainX, Y: 0, W: mainW, H: bodyH}
	termY := 0
	termH := bodyH
	if st.TabBarVisible && bodyH >= 3 {
		g.TabBarRect = layout.Rect{X: mainX, Y: 0, W: mainW, H: 1}
		termY = 1
		termH = bodyH - 1
		g.computeTabBarHits(st, cfg)
	}
	g.TerminalArea = layout.Rect{X: mainX, Y: termY, W: mainW, H: termH}

	if g.IsMobile && st.MobileInboxOpen && !g.TerminalArea.Empty() {
		g.MobileInboxOpen = true
		g.computeSidebarLayout(st, g.TerminalArea, false)
	}

	if tab := st.CurrentTab(); tab != nil && tab.Layout != nil {
		ids := tab.Layout.PaneIDs()
		g.PaneCount = len(ids)
		for i, id := range ids {
			if id == tab.Layout.Focus {
				g.PaneIndex = i + 1
				break
			}
		}
		if g.PaneIndex == 0 && g.PaneCount > 0 {
			g.PaneIndex = 1
		}
		effectiveZoom := tab.Zoomed || (g.IsMobile && g.PaneCount > 1)
		rawPanes := tab.Layout.ComputePanes(g.TerminalArea, effectiveZoom)
		multi := len(rawPanes) > 1
		for i := range rawPanes {
			showHeader := (multi || effectiveZoom || st.Mode == state.ModeCopy) && rawPanes[i].Rect.H >= 3
			if showHeader {
				rawPanes[i].Inner = layout.Rect{
					X: rawPanes[i].Rect.X,
					Y: rawPanes[i].Rect.Y + 1,
					W: rawPanes[i].Rect.W,
					H: rawPanes[i].Rect.H - 1,
				}
				if rawPanes[i].IsFocused && g.PaneCount > 1 && (g.IsMobile || tab.Zoomed) {
					badge := paneCycleBadgeText(g.PaneIndex, g.PaneCount, rawPanes[i].Rect.W)
					bw := runewidth.StringWidth(badge)
					if bw > 0 && bw < rawPanes[i].Rect.W-4 {
						g.PaneCycleRect = layout.Rect{
							X: rawPanes[i].Rect.X + rawPanes[i].Rect.W - bw,
							Y: rawPanes[i].Rect.Y,
							W: bw,
							H: 1,
						}
					}
				}
			} else {
				rawPanes[i].Inner = rawPanes[i].Rect
			}
		}
		g.Panes = rawPanes
		g.SplitBorders = tab.Layout.Splits(g.TerminalArea, effectiveZoom)
	}

	return g
}

func paneCycleBadgeText(idx, total, width int) string {
	if total <= 1 {
		return ""
	}
	if width < 34 {
		return fmt.Sprintf("[%d/%d]", idx, total)
	}
	return fmt.Sprintf(" [%d/%d] ", idx, total)
}

func (g *ViewGeometry) computeSidebarLayout(st *state.AppState, area layout.Rect, resizable bool) {
	if area.Empty() {
		return
	}
	g.SidebarRect = area
	if resizable {
		g.SidebarResizeX = area.X + area.W - 1
	} else {
		g.SidebarResizeX = -1
	}

	contentW := area.W - 1
	if contentW <= 0 || area.H <= 0 {
		return
	}
	baseY := area.Y
	wsH := int(math.Round(float64(area.H) * st.SidebarSplitRatio))
	if area.H < 6 {
		wsH = (area.H + 1) / 2
	} else {
		if wsH < 3 {
			wsH = 3
		}
		if wsH > area.H-3 {
			wsH = area.H - 3
		}
	}
	g.SidebarWSRect = layout.Rect{X: area.X, Y: baseY, W: contentW, H: wsH}
	g.NewWSRect = layout.Rect{X: area.X + contentW - 4, Y: baseY, W: 4, H: 1}
	if area.H >= 6 {
		g.SidebarDividerRect = layout.Rect{X: area.X, Y: baseY + wsH, W: contentW, H: 1}
		g.SidebarAgentRect = layout.Rect{X: area.X, Y: baseY + wsH + 1, W: contentW, H: area.H - wsH - 1}
	} else {
		g.SidebarAgentRect = layout.Rect{X: area.X, Y: baseY + wsH, W: contentW, H: area.H - wsH}
	}

	// Workspace hit rows (below 1-line SPACES header), honoring SidebarWSScroll.
	wsListH := g.SidebarWSRect.H - 1
	if wsListH < 0 {
		wsListH = 0
	}
	maxWSScroll := len(st.Workspaces) - wsListH
	if maxWSScroll < 0 {
		maxWSScroll = 0
	}
	if st.SidebarWSScroll > maxWSScroll {
		st.SidebarWSScroll = maxWSScroll
	}
	if st.SidebarWSScroll < 0 {
		st.SidebarWSScroll = 0
	}
	g.SidebarWSHasAbove = st.SidebarWSScroll > 0
	g.SidebarWSHasBelow = st.SidebarWSScroll+wsListH < len(st.Workspaces)
	for row := 0; row < wsListH && st.SidebarWSScroll+row < len(st.Workspaces); row++ {
		idx := st.SidebarWSScroll + row
		y := g.SidebarWSRect.Y + 1 + row
		g.WorkspaceRows = append(g.WorkspaceRows, HitRow{
			Index: idx,
			Rect:  layout.Rect{X: area.X, Y: y, W: contentW, H: 1},
		})
	}

	// Sidebar divider interactive badges: [group] [sort] [!]
	if !g.SidebarDividerRect.Empty() {
		gLbl, sLbl, fLbl := sidebarDividerBadgeLabels(st)
		divY := g.SidebarDividerRect.Y
		rx := area.X + contentW - 1
		fw := runewidth.StringWidth(fLbl)
		sw2 := runewidth.StringWidth(sLbl)
		gw := runewidth.StringWidth(gLbl)
		if rx-fw >= area.X+1 {
			rx -= fw
			g.SidebarFilterRect = layout.Rect{X: rx, Y: divY, W: fw, H: 1}
			rx--
		}
		if rx-sw2 >= area.X+1 {
			rx -= sw2
			g.SidebarSortRect = layout.Rect{X: rx, Y: divY, W: sw2, H: 1}
			rx--
		}
		if rx-gw >= area.X+1 {
			rx -= gw
			g.SidebarGroupRect = layout.Rect{X: rx, Y: divY, W: gw, H: 1}
		}
	}

	// Lower sidebar rows (group headers + agent/terminal entries), honoring SidebarAgentScroll.
	rows, entries := st.SidebarLowerRows()
	g.SidebarLowerRows = rows
	g.AgentEntries = entries
	agH := g.SidebarAgentRect.H
	if agH < 0 {
		agH = 0
	}
	maxAgScroll := len(rows) - agH
	if maxAgScroll < 0 {
		maxAgScroll = 0
	}
	if st.SidebarAgentScroll > maxAgScroll {
		st.SidebarAgentScroll = maxAgScroll
	}
	if st.SidebarAgentScroll < 0 {
		st.SidebarAgentScroll = 0
	}
	g.SidebarAgentHasAbove = st.SidebarAgentScroll > 0
	g.SidebarAgentHasBelow = st.SidebarAgentScroll+agH < len(rows)
	for row := 0; row < agH && st.SidebarAgentScroll+row < len(rows); row++ {
		rowIdx := st.SidebarAgentScroll + row
		y := g.SidebarAgentRect.Y + row
		r := layout.Rect{X: area.X, Y: y, W: contentW, H: 1}
		g.SidebarVisibleRows = append(g.SidebarVisibleRows, HitRow{
			Index: rowIdx,
			Rect:  r,
		})
		if rows[rowIdx].Kind == state.SidebarRowEntry {
			g.AgentRows = append(g.AgentRows, HitRow{
				Index: rows[rowIdx].EntryIndex,
				Rect:  r,
			})
		}
	}
}

func mobileInboxButtonParts(st *state.AppState) (text string, attnCount int, attnStatus string) {
	attnCount, attnStatus = st.AttentionSummary()
	if attnCount > 0 {
		return fmt.Sprintf(" ☰•%d ", attnCount), attnCount, attnStatus
	}
	return " ☰ ", 0, ""
}

func tabPillParts(st *state.AppState, tab *state.Tab, idx int, cfg config.Config, compact bool, maxNameW int) (prefix string, icon rune, prog programs.Info, name string, status string, unseen bool) {
	_, _, prog = st.TabLeadPane(tab)
	icon = prog.Icon(programs.IconStyle(cfg.IconStyle))
	name = st.TabDisplayName(tab)
	if maxNameW <= 0 {
		if compact {
			maxNameW = 14
		} else {
			maxNameW = 26
		}
	}
	if runewidth.StringWidth(name) > maxNameW {
		name = truncateRunewidth(name, maxNameW)
	}
	if tab.Zoomed {
		if compact {
			name += "[Z]"
		} else {
			name += " [Z]"
		}
	}
	status, unseen = st.TabStatus(tab)
	if compact {
		prefix = fmt.Sprintf(" %d:", idx+1)
	} else {
		prefix = fmt.Sprintf(" %d: ", idx+1)
	}
	return
}

func tabPillWidth(prefix string, icon rune, name, status string) int {
	w := runewidth.StringWidth(prefix)
	if icon != 0 {
		w += 2 // icon + space
	}
	w += runewidth.StringWidth(name) + 1 // trailing space
	if status == "working" || status == "blocked" || status == "error" || status == "done" {
		w += 2 // space + dot
	}
	return w
}

func truncateRunewidth(s string, maxW int) string {
	if maxW <= 1 {
		return "…"
	}
	var out []rune
	w := 0
	for _, r := range s {
		rw := runewidth.RuneWidth(r)
		if w+rw > maxW-1 {
			return string(out) + "…"
		}
		out = append(out, r)
		w += rw
	}
	return string(out)
}

func (g *ViewGeometry) computeTabBarHits(st *state.AppState, cfg config.Config) {
	if g.TabBarRect.Empty() {
		return
	}
	maxX := g.TabBarRect.X + g.TabBarRect.W
	startX := g.TabBarRect.X
	if g.IsMobile {
		inboxText, _, _ := mobileInboxButtonParts(st)
		iw := runewidth.StringWidth(inboxText)
		if iw > 0 && startX+iw <= maxX {
			g.InboxButtonRect = layout.Rect{X: startX, Y: g.TabBarRect.Y, W: iw, H: 1}
			startX += iw + 1
		}
	} else {
		startX++
	}

	ws := st.CurrentWorkspace()
	if ws == nil {
		return
	}
	n := len(ws.Tabs)
	if n == 0 {
		if startX+3 <= maxX {
			g.NewTabRect = layout.Rect{X: startX, Y: g.TabBarRect.Y, W: 3, H: 1}
		}
		return
	}

	// Reserve trailing " + " button (3 cols) + optional ◀/▶ arrows (2 each).
	baseAvail := (maxX - startX) - 3
	if baseAvail < 4 {
		baseAvail = 4
	}
	maxNameW := 26
	if g.IsMobile {
		maxNameW = 14
		if baseAvail < 26 {
			maxNameW = maxInt(8, baseAvail-10)
		}
	}

	widths := make([]int, n)
	for i, tab := range ws.Tabs {
		prefix, icon, _, name, status, _ := tabPillParts(st, tab, i, cfg, g.IsMobile, maxNameW)
		widths[i] = tabPillWidth(prefix, icon, name, status)
	}

	// Clamp ws.TabScroll and (unless manually scrolled) ensure ActiveTab stays within visible window.
	if ws.TabScroll < 0 {
		ws.TabScroll = 0
	}
	if ws.TabScroll >= n {
		ws.TabScroll = n - 1
	}
	if !ws.TabScrollManual && ws.ActiveTab < ws.TabScroll {
		ws.TabScroll = ws.ActiveTab
	}

	visibleEnd := func(start int) int {
		avail := baseAvail
		if start > 0 {
			avail -= 2 // "◀ "
		}
		used := 0
		end := start
		for end < n {
			need := widths[end]
			if end > start {
				need++ // 1-col gap between pills
			}
			// If more tabs remain after end, reserve 2 cols for " ▶".
			reserveRight := 0
			if end+1 < n {
				reserveRight = 2
			}
			if end > start && used+need+reserveRight > avail {
				break
			}
			used += need
			end++
		}
		if end == start {
			end = start + 1
		}
		return end
	}

	// Scroll right if active tab falls past the right edge (unless manually scrolled).
	if !ws.TabScrollManual {
		for ws.TabScroll < ws.ActiveTab && visibleEnd(ws.TabScroll) <= ws.ActiveTab {
			ws.TabScroll++
		}
	}
	// Pull scroll back left if window widened or tabs closed and earlier tabs now fit too.
	for ws.TabScroll > 0 && visibleEnd(ws.TabScroll-1) == n {
		ws.TabScroll--
	}

	start := ws.TabScroll
	end := visibleEnd(start)
	g.TabHasLeft = start > 0
	g.TabHasRight = end < n

	x := startX
	if g.TabHasLeft && x+2 <= maxX {
		g.TabScrollLeftRect = layout.Rect{X: x, Y: g.TabBarRect.Y, W: 2, H: 1}
		x += 2
	}
	for i := start; i < end; i++ {
		w := widths[i]
		// Cap single tab pill width if terminal is extremely narrow.
		limit := maxX - 3
		if g.TabHasRight {
			limit -= 2
		}
		if x+w > limit && i == start {
			w = maxInt(4, limit-x)
		}
		if x >= limit {
			break
		}
		g.TabHits = append(g.TabHits, TabHit{
			TabIdx: i,
			Rect:   layout.Rect{X: x, Y: g.TabBarRect.Y, W: w, H: 1},
		})
		x += w + 1
	}
	if g.TabHasRight && x+2 <= maxX-3 {
		g.TabScrollRightRect = layout.Rect{X: x, Y: g.TabBarRect.Y, W: 2, H: 1}
		x += 2
	}
	if x+3 <= maxX {
		g.NewTabRect = layout.Rect{X: x, Y: g.TabBarRect.Y, W: 3, H: 1}
	} else if maxX-3 >= startX {
		g.NewTabRect = layout.Rect{X: maxX - 3, Y: g.TabBarRect.Y, W: 3, H: 1}
	}
}

// Render draws the entire ship-herdr frame to screen and returns the computed ViewGeometry.
func Render(
	screen tcell.Screen,
	st *state.AppState,
	vts VTProvider,
	cfg config.Config,
	pal config.Palette,
	km *config.Keymap,
	now time.Time,
) ViewGeometry {
	w, h := screen.Size()
	geom := ComputeGeometryWithConfig(w, h, st, cfg)

	if geom.MobileInboxOpen {
		renderTabBar(screen, st, geom, cfg, pal, now)
		RenderSidebarAt(screen, st, geom, cfg, pal, now)
		renderStatusBar(screen, st, geom, pal, km)
	} else {
		RenderSidebarAt(screen, st, geom, cfg, pal, now)
		renderTabBar(screen, st, geom, cfg, pal, now)
		RenderPanesAt(screen, st, vts, geom, cfg, pal, now)
		renderStatusBar(screen, st, geom, pal, km)
	}

	if st.ConfigDiagnostic != "" {
		renderDiagnostic(screen, geom.TerminalArea, st.ConfigDiagnostic, pal)
	}
	if toast := st.ActiveToast(now); toast != nil {
		RenderToast(screen, geom.TerminalArea, toast, pal)
	}

	// Render modal overlay on top if active.
	modalCurX, modalCurY, modalCurVis, modalGeom := RenderModal(screen, geom.Full, st, cfg, pal, km)
	geom.Modal = modalGeom

	// Position hardware cursor cleanly.
	if st.Modal != nil && st.Modal.Kind != state.ModalNone {
		if modalCurVis {
			screen.ShowCursor(modalCurX, modalCurY)
		} else {
			screen.HideCursor()
		}
	} else if geom.MobileInboxOpen || st.Mode == state.ModeCopy || st.Mode == state.ModeNavigate || st.Mode == state.ModeResize {
		screen.HideCursor()
	} else {
		positionPaneCursor(screen, geom, vts)
	}

	screen.Show()
	return geom
}

func positionPaneCursor(screen tcell.Screen, geom ViewGeometry, vts VTProvider) {
	if vts == nil {
		screen.HideCursor()
		return
	}
	for _, pr := range geom.Panes {
		if !pr.IsFocused {
			continue
		}
		pvt := vts.PaneVT(pr.ID)
		if pvt == nil {
			screen.HideCursor()
			return
		}
		cx, cy, vis, _ := pvt.Cursor()
		if !vis || cx < 0 || cy < 0 || cx >= pr.Inner.W || cy >= pr.Inner.H {
			screen.HideCursor()
			return
		}
		screen.ShowCursor(pr.Inner.X+cx, pr.Inner.Y+cy)
		return
	}
	screen.HideCursor()
}

func renderTabBar(screen tcell.Screen, st *state.AppState, geom ViewGeometry, cfg config.Config, pal config.Palette, now time.Time) {
	area := geom.TabBarRect
	if area.Empty() {
		return
	}
	bg := pal.PanelBg
	var lb lineBuf
	lb.reset(area.W, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))

	if !geom.InboxButtonRect.Empty() {
		inboxText, attnCount, attnStatus := mobileInboxButtonParts(st)
		ix := geom.InboxButtonRect.X - area.X
		iw := geom.InboxButtonRect.W
		if geom.MobileInboxOpen {
			btnStyle := tcell.StyleDefault.Background(pal.Accent).Foreground(pal.AccentFg).Bold(true)
			lb.fillRange(ix, iw, " ", btnStyle)
			lb.drawText(ix, iw, inboxText, btnStyle)
		} else {
			btnBg := pal.Surface0
			baseBtn := tcell.StyleDefault.Background(btnBg).Foreground(pal.Accent).Bold(true)
			lb.fillRange(ix, iw, " ", baseBtn)
			if attnCount > 0 {
				prefix := " ☰"
				pw := runewidth.StringWidth(prefix)
				lb.drawText(ix, pw, prefix, tcell.StyleDefault.Background(btnBg).Foreground(pal.Text).Bold(true))
				dotCol := pal.Yellow
				if attnStatus == "blocked" || attnStatus == "error" {
					dotCol = pal.Red
				}
				badge := fmt.Sprintf("•%d ", attnCount)
				lb.drawText(ix+pw, iw-pw, badge, tcell.StyleDefault.Background(btnBg).Foreground(dotCol).Bold(true))
			} else {
				lb.drawText(ix, iw, inboxText, baseBtn)
			}
		}
	}

	ws := st.CurrentWorkspace()
	if ws == nil {
		lb.flush(screen, area.X, area.Y)
		return
	}
	maxNameW := 26
	if geom.IsMobile {
		baseAvail := area.W - geom.InboxButtonRect.W - 4
		maxNameW = 14
		if baseAvail < 26 {
			maxNameW = maxInt(8, baseAvail-10)
		}
	}
	if geom.TabHasLeft && !geom.TabScrollLeftRect.Empty() {
		lb.drawText(geom.TabScrollLeftRect.X-area.X, geom.TabScrollLeftRect.W, "◀ ", tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
	}
	for _, hit := range geom.TabHits {
		tab := ws.Tabs[hit.TabIdx]
		isActive := hit.TabIdx == ws.ActiveTab
		prefix, icon, prog, name, status, unseen := tabPillParts(st, tab, hit.TabIdx, cfg, geom.IsMobile, maxNameW)

		pillBg := pal.Surface0
		pillFg := pal.Subtext0
		if isActive {
			pillBg = pal.Accent
			pillFg = pal.AccentFg
		}
		baseStyle := tcell.StyleDefault.Background(pillBg).Foreground(pillFg)
		if isActive {
			baseStyle = baseStyle.Bold(true)
		}
		col := hit.Rect.X - area.X
		endCol := col + hit.Rect.W
		lb.fillRange(col, hit.Rect.W, " ", baseStyle)

		lb.drawText(col, endCol-col, prefix, baseStyle)
		col += runewidth.StringWidth(prefix)

		if icon != 0 && col+1 < endCol {
			iconFg := prog.Color
			if isActive || iconFg == tcell.ColorDefault {
				iconFg = pillFg
			}
			lb.setRune(col, icon, tcell.StyleDefault.Background(pillBg).Foreground(iconFg))
			col += 2
		}

		if col < endCol {
			lb.drawText(col, endCol-col, name, baseStyle)
			col += runewidth.StringWidth(name)
		}

		if (status == "working" || status == "blocked" || status == "error" || status == "done") && col+1 < endCol {
			dot, dotCol := StatusDotForWordAt(status, unseen, cfg.StatusIndicators, cfg.AnimateSpinner, pal, now)
			if isActive {
				dotCol = pillFg
			}
			lb.setRune(col+1, dot, tcell.StyleDefault.Background(pillBg).Foreground(dotCol))
		}
	}
	if geom.TabHasRight && !geom.TabScrollRightRect.Empty() {
		lb.drawText(geom.TabScrollRightRect.X-area.X, geom.TabScrollRightRect.W, "▶ ", tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
	}
	if !geom.NewTabRect.Empty() {
		lb.drawText(geom.NewTabRect.X-area.X, geom.NewTabRect.W, " + ", tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
	}

	// Right-aligned workspace cwd / machine info (omitted on compact/mobile viewports).
	if !geom.IsMobile {
		right := ws.Cwd
		if ws.Machine != "" {
			right = ws.Machine + ":" + right
		}
		if right != "" {
			rw := runewidth.StringWidth(right) + 1
			minCol := (geom.NewTabRect.X - area.X) + geom.NewTabRect.W + 2
			rCol := area.W - rw
			if rCol > minCol {
				lb.drawText(rCol, rw, right, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
			}
		}
	}
	lb.flush(screen, area.X, area.Y)
}

func renderStatusBar(screen tcell.Screen, st *state.AppState, geom ViewGeometry, pal config.Palette, km *config.Keymap) {
	area := geom.StatusBarRect
	if area.Empty() {
		return
	}
	bg := pal.PanelBg
	var lb lineBuf
	lb.reset(area.W, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))

	narrow := geom.IsMobile || area.W < 80
	col := 0
	// Mode badge.
	modeBg := pal.Surface0
	modeFg := pal.Text
	modeText := " SHIP "
	switch st.Mode {
	case state.ModePrefix:
		modeBg = pal.Accent
		modeFg = pal.AccentFg
		if narrow {
			modeText = " PRE "
		} else {
			modeText = " PREFIX "
		}
	case state.ModeNavigate:
		modeBg = pal.Mauve
		modeFg = pal.AccentFg
		if geom.MobileInboxOpen {
			modeText = " INBOX "
		} else if narrow {
			modeText = " NAV "
		} else {
			modeText = " NAVIGATE "
		}
	case state.ModeResize:
		modeBg = pal.Peach
		modeFg = pal.AccentFg
		if narrow {
			modeText = " RSZ "
		} else {
			modeText = " RESIZE "
		}
	case state.ModeCopy:
		modeBg = pal.Yellow
		modeFg = pal.AccentFg
		if narrow {
			modeText = " CPY "
		} else {
			modeText = " COPY "
		}
	default:
		if geom.MobileInboxOpen {
			modeBg = pal.Mauve
			modeFg = pal.AccentFg
			modeText = " INBOX "
		}
	}
	mw := runewidth.StringWidth(modeText)
	lb.drawText(col, mw, modeText, tcell.StyleDefault.Background(modeBg).Foreground(modeFg).Bold(true))
	col += mw + 1

	// Contextual hint bar (and focused agent OSC 7501 status message when present).
	var hint string
	var statusBanner string
	statusCol := pal.Overlay1
	switch st.Mode {
	case state.ModePrefix:
		if narrow {
			hint = "a new · v/- split · b inbox · z zoom · ? help"
		} else {
			hint = "a launch · v/- split · h/j/k/l/←↓↑→ focus · c tab · w nav · g goto · [ copy · V img · * pin · u unread · z zoom · s settings · ? help · q detach"
		}
	case state.ModeNavigate:
		if narrow {
			hint = "↑↓ · tab · g/s/f · enter · esc"
		} else {
			hint = "↑↓ move · tab section · g group · s/S sort · f filter · h/j/k/l panes · enter open · esc back"
		}
	case state.ModeResize:
		if narrow {
			hint = "hjkl/arrows · esc"
		} else {
			hint = "h/j/k/l or arrows resize pane · esc / enter done"
		}
	case state.ModeCopy:
		if narrow {
			hint = "hjkl · v/y · / · esc"
		} else {
			hint = "h/j/k/l move · w/b word · 0/^/$ line · g/G top/bottom · ctrl+u/d page · v/V select · y yank · / ? search · n/N next · q/esc exit"
		}
	default:
		prefix := "ctrl+b"
		if km != nil && km.PrefixLB != "" {
			prefix = km.PrefixLB
		}
		if _, _, fp := st.FocusedPane(); fp != nil && fp.TerminalAddr != "" {
			word, _, msg, _ := st.TerminalStatus(fp.TerminalAddr)
			if msg != "" && word != "" {
				statusBanner = fmt.Sprintf("● %s: %s", word, msg)
				_, statusCol = StatusDotForWordStyled(word, false, "dots", pal)
			} else if narrow && (word == "blocked" || word == "error" || word == "working") {
				statusBanner = "● " + word
				_, statusCol = StatusDotForWordStyled(word, false, "dots", pal)
			}
		}
		if narrow {
			if statusBanner == "" && len(st.Notifications) > 0 {
				hint = "● " + st.Notifications[0].Summary
			} else if statusBanner == "" {
				hint = prefix + " ? · ☰ inbox"
			}
		} else {
			hint = fmt.Sprintf("%s prefix · %s ? help · %s g goto", prefix, prefix, prefix)
			if statusBanner == "" && len(st.Notifications) > 0 {
				n := st.Notifications[0]
				hint = fmt.Sprintf("● %s (%s o to jump) · %s", n.Summary, prefix, hint)
			}
		}
	}

	// Right side: core connection + live terminal count.
	liveCount := 0
	for _, t := range st.Terminals {
		if t.IsLive() {
			liveCount++
		}
	}
	var connLabel string
	connColor := pal.Green
	if narrow {
		connLabel = fmt.Sprintf(" ● %d ", liveCount)
		if !st.CoreConnected {
			if st.Reconnecting {
				connLabel = fmt.Sprintf(" ◌ #%d ", maxInt(1, st.ReconnectAttempt))
				connColor = pal.Yellow
			} else {
				connLabel = " ✕ off "
				connColor = pal.Red
			}
		}
	} else {
		connLabel = fmt.Sprintf(" hc %s · %d live ", st.CoreVersion, liveCount)
		if !st.CoreConnected {
			if st.Reconnecting {
				connLabel = fmt.Sprintf(" hc reconnecting (#%d)… ", maxInt(1, st.ReconnectAttempt))
				connColor = pal.Yellow
			} else {
				connLabel = " hc disconnected "
				connColor = pal.Red
			}
		}
	}
	rw := runewidth.StringWidth(connLabel)
	avail := area.W - col - rw - 1
	if statusBanner != "" && avail > 0 {
		maxBanner := avail
		if !narrow && maxBanner > 64 {
			maxBanner = 64
		}
		bText := truncateRunewidth(statusBanner, maxBanner)
		bw := runewidth.StringWidth(bText)
		lb.drawText(col, bw, bText, tcell.StyleDefault.Background(bg).Foreground(statusCol).Bold(true))
		col += bw
		avail -= bw
		if !narrow && hint != "" && avail > 3 {
			lb.drawText(col, 3, " · ", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
			col += 3
			avail -= 3
		}
	}
	if avail > 0 && hint != "" {
		lb.drawText(col, avail, hint, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
	}
	if area.W-rw >= col {
		lb.drawText(area.W-rw, rw, connLabel, tcell.StyleDefault.Background(bg).Foreground(connColor))
	}
	lb.flush(screen, area.X, area.Y)
}

func renderDiagnostic(screen tcell.Screen, area layout.Rect, msg string, pal config.Palette) {
	if area.Empty() {
		return
	}
	text := " config: " + msg + " "
	w := runewidth.StringWidth(text)
	if w > area.W {
		w = area.W
	}
	drawText(screen, area.X+area.W-w, area.Y, w, text, tcell.StyleDefault.Background(pal.Yellow).Foreground(pal.AccentFg).Bold(true))
}

// Drawing helpers

func fillRect(screen tcell.Screen, r layout.Rect, ch rune, style tcell.Style) {
	for y := r.Y; y < r.Y+r.H; y++ {
		for x := r.X; x < r.X+r.W; x++ {
			screen.SetContent(x, y, ch, nil, style)
		}
	}
}

func drawText(screen tcell.Screen, x, y, maxW int, s string, style tcell.Style) {
	if maxW <= 0 {
		return
	}
	col := 0
	for _, r := range s {
		rw := runewidth.RuneWidth(r)
		if rw == 0 {
			continue
		}
		if col+rw > maxW {
			if maxW >= 1 && col < maxW {
				screen.SetContent(x+maxW-1, y, '…', nil, style)
			}
			return
		}
		screen.SetContent(x+col, y, r, nil, style)
		col += rw
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
