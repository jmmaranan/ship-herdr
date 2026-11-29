package ui

import (
	"fmt"
	"math"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/programs"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/workspace"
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

// PanelDockEdge indicates which outer edge a docked panel sits on.
type PanelDockEdge int

const (
	DockNone PanelDockEdge = iota
	DockLeft
	DockRight
	DockTop
	DockBottom
)

// ViewGeometry holds every computed region and hit-test target for a frame.
// Computed purely from (width, height, state) with zero side effects.
type ViewGeometry struct {
	Full                   layout.Rect
	IsMobile               bool
	PanelVertical          bool
	PanelSwapped           bool
	MobileInboxOpen        bool
	SidebarDock            PanelDockEdge
	SidebarRect            layout.Rect
	SidebarWSRect          layout.Rect
	SidebarDividerRect     layout.Rect
	SidebarDividerVertical bool
	SidebarAgentRect       layout.Rect
	SidebarAgentHeaderRect layout.Rect
	SidebarResizeX         int
	SidebarResizeY         int
	SidebarCloseRect       layout.Rect
	SidebarModeRect        layout.Rect
	SidebarTabSpacesRect   layout.Rect
	SidebarTabHerdRect     layout.Rect
	NewWSRect              layout.Rect

	MainRect      layout.Rect
	TabBarRect    layout.Rect
	TerminalArea  layout.Rect
	StatusBarRect layout.Rect

	Panes         []layout.PaneRect
	SplitBorders  []layout.SplitBorder
	PaneIndex     int
	PaneCount     int
	PaneCycleRect layout.Rect

	WorkspaceRows           []HitRow
	SidebarSpaceRows        []state.SidebarSpaceRow
	SidebarSpaceVisibleRows []HitRow
	WorkspaceToggleRects    []HitRow
	SidebarWSHasAbove       bool
	SidebarWSHasBelow       bool
	AgentEntries            []state.AgentEntry
	HerdTotalCount          int
	AgentRows               []HitRow
	SidebarLowerRows        []state.SidebarRow
	SidebarVisibleRows      []HitRow
	SidebarAgentPinRects    []HitRow
	SidebarAgentHasAbove    bool
	SidebarAgentHasBelow    bool
	SidebarGroupRect        layout.Rect
	SidebarSortRect         layout.Rect
	SidebarFilterRect       layout.Rect
	StatusModeRect          layout.Rect
	StatusNotifRect         layout.Rect
	StatusUpdateRect        layout.Rect
	InboxButtonRect      layout.Rect
	TabHits              []TabHit
	TabScrollLeftRect    layout.Rect
	TabScrollRightRect   layout.Rect
	TabHasLeft           bool
	TabHasRight          bool
	NewTabRect           layout.Rect
	DrawerButtonRect     layout.Rect
	DrawerOpen           bool
	DrawerDock           PanelDockEdge
	DrawerRect           layout.Rect
	Drawer               DrawerGeometry
	Modal                ModalGeometry
}

// IsMobileViewport reports whether the viewport should use compact/mobile layout.
// mode may be "auto" (default), "mobile", or "desktop".
// Portrait monitors with cols >= 80 stay in desktop mode and auto-rotate panels Top/Bottom.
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
		return w < 80
	}
}

// IsVerticalPanelOrientation reports whether desktop panel groups should dock Top/Bottom
// instead of Left/Right. orientation may be "auto" (default), "horizontal", or "vertical".
func IsVerticalPanelOrientation(w, h int, orientation string) bool {
	switch orientation {
	case "vertical":
		return h >= 16
	case "horizontal":
		return false
	default:
		return w >= 80 && h > w && h >= 20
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
		SidebarResizeY: -1,
	}
	if w <= 0 || h <= 0 || st == nil {
		return g
	}

	layoutMode := cfg.LayoutMode
	if st.LayoutMode != "" {
		layoutMode = st.LayoutMode
	}
	g.IsMobile = IsMobileViewport(w, h, layoutMode)

	orientation := cfg.PanelOrientation
	if st.PanelOrientation != "" {
		orientation = st.PanelOrientation
	}
	g.PanelSwapped = st.PanelSwapped

	bodyH := h
	if st.StatusBarVisible && h >= 2 {
		bodyH = h - 1
		g.StatusBarRect = layout.Rect{X: 0, Y: h - 1, W: w, H: 1}
	}

	if !g.IsMobile {
		g.PanelVertical = IsVerticalPanelOrientation(w, bodyH, orientation)
	}

	mainX, mainY, mainW, mainH := 0, 0, w, bodyH

	if !g.IsMobile {
		if g.PanelVertical {
			// Vertical-monitor layout: SPACES/HERD and FILES/CHANGES dock Top/Bottom
			// so the center terminal keeps full width.
			wantSidebar := st.SidebarVisible && bodyH >= 14
			wantDrawer := st.Drawer.Open && bodyH >= 14

			sh := 0
			if wantSidebar {
				sh = st.SidebarHeight
				if sh < 6 {
					sh = 10
				}
				maxSH := bodyH / 3
				if maxSH < 6 {
					maxSH = 6
				}
				if sh > maxSH {
					sh = maxSH
				}
			}
			dh := 0
			if wantDrawer {
				dh = st.Drawer.Height
				if dh < 6 {
					dh = 14
				}
				maxDH := bodyH / 2
				if wantSidebar {
					maxDH = bodyH - sh - 6
				}
				if maxDH < 6 {
					dh = 0
					wantDrawer = false
				} else if dh > maxDH {
					dh = maxDH
				}
			}
			// Keep at least 6 rows for TabBar + Terminal.
			if sh+dh > bodyH-6 {
				if wantDrawer {
					dh = maxInt(6, bodyH-6-sh)
				}
				if sh+dh > bodyH-6 {
					sh = maxInt(6, bodyH-6-dh)
				}
			}

			if !g.PanelSwapped {
				// Top = SPACES/HERD, Middle = Terminal, Bottom = FILES/CHANGES
				if wantSidebar && sh > 0 {
					g.computeSidebarLayout(st, cfg, layout.Rect{X: 0, Y: 0, W: w, H: sh}, DockTop)
					mainY = sh
					mainH -= sh
				}
				if wantDrawer && dh > 0 {
					g.DrawerOpen = true
					g.DrawerDock = DockBottom
					g.DrawerRect = layout.Rect{X: 0, Y: bodyH - dh, W: w, H: dh}
					mainH -= dh
				}
			} else {
				// Swapped: Top = FILES/CHANGES, Middle = Terminal, Bottom = SPACES/HERD
				if wantDrawer && dh > 0 {
					g.DrawerOpen = true
					g.DrawerDock = DockTop
					g.DrawerRect = layout.Rect{X: 0, Y: 0, W: w, H: dh}
					mainY = dh
					mainH -= dh
				}
				if wantSidebar && sh > 0 {
					g.computeSidebarLayout(st, cfg, layout.Rect{X: 0, Y: bodyH - sh, W: w, H: sh}, DockBottom)
					mainH -= sh
				}
			}
		} else {
			// Horizontal layout: SPACES/HERD and FILES/CHANGES dock Left/Right full-height.
			wantSidebar := st.SidebarVisible && w >= 36
			wantDrawer := st.Drawer.Open && w >= 54

			sw := 0
			if wantSidebar {
				sw = st.SidebarWidth
				if sw < 14 {
					sw = 14
				}
				if sw > w/2 {
					sw = w / 2
				}
			}
			dw := 0
			if wantDrawer {
				dw = st.Drawer.Width
				if dw < 28 {
					dw = 48
				}
				availForDrawer := w - sw - 24
				if availForDrawer < 24 {
					// Keep drawer as overlay inside MainRect when space is extremely tight.
					dw = 0
				} else if dw > availForDrawer {
					dw = availForDrawer
				}
			}

			if !g.PanelSwapped {
				// Left = SPACES/HERD, Center = TabBar + Terminal, Right = FILES/CHANGES
				if wantSidebar && sw > 0 {
					g.computeSidebarLayout(st, cfg, layout.Rect{X: 0, Y: 0, W: sw, H: bodyH}, DockLeft)
					mainX = sw
					mainW -= sw
				}
				if wantDrawer && dw > 0 {
					g.DrawerOpen = true
					g.DrawerDock = DockRight
					g.DrawerRect = layout.Rect{X: w - dw, Y: 0, W: dw, H: bodyH}
					mainW -= dw
				}
			} else {
				// Swapped: Left = FILES/CHANGES, Center = TabBar + Terminal, Right = SPACES/HERD
				if wantDrawer && dw > 0 {
					g.DrawerOpen = true
					g.DrawerDock = DockLeft
					g.DrawerRect = layout.Rect{X: 0, Y: 0, W: dw, H: bodyH}
					mainX = dw
					mainW -= dw
				}
				if wantSidebar && sw > 0 {
					g.computeSidebarLayout(st, cfg, layout.Rect{X: w - sw, Y: 0, W: sw, H: bodyH}, DockRight)
					mainW -= sw
				}
			}
		}
	}

	g.MainRect = layout.Rect{X: mainX, Y: mainY, W: mainW, H: mainH}
	termY := mainY
	termH := mainH
	if st.TabBarVisible && mainH >= 3 {
		g.TabBarRect = layout.Rect{X: mainX, Y: mainY, W: mainW, H: 1}
		termY = mainY + 1
		termH = mainH - 1
		if mainH >= 6 {
			termY++
			termH--
		}
		g.computeTabBarHits(st, cfg)
	}
	g.TerminalArea = layout.Rect{X: mainX, Y: termY, W: mainW, H: termH}

	if g.IsMobile && st.MobileInboxOpen && !g.TerminalArea.Empty() {
		g.MobileInboxOpen = true
		g.computeSidebarLayout(st, cfg, g.TerminalArea, DockNone)
	}

	// Mobile full-screen overlay or tight-desktop overlay fallback for FILES/CHANGES panel.
	if st.Drawer.Open && !g.DrawerOpen && !g.MobileInboxOpen && !g.TerminalArea.Empty() {
		g.DrawerOpen = true
		g.DrawerDock = DockNone
		g.DrawerRect = g.TerminalArea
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
	return fmt.Sprintf(" %d/%d ", idx, total)
}

// SidebarWSHeaderRows returns the number of header rows reserved at the top of SidebarWSRect
// before the first workspace item (header + 1-line breathing gap when height allows).
func SidebarWSHeaderRows(wsRectH int) int {
	if wsRectH >= 4 {
		return 2
	}
	return 1
}

// SidebarWSBottomPad returns the number of blank bottom-padding rows inside SidebarWSRect
// above the HERD divider or bottom status bar when height allows.
func SidebarWSBottomPad(wsRectH int) int {
	if wsRectH >= 5 {
		return 1
	}
	return 0
}

// SidebarAgentTopPad returns the number of blank top-padding rows inside SidebarAgentRect
// below the HERD header/divider before the first HERD item.
func SidebarAgentTopPad(agRectH int) int {
	if agRectH >= 4 {
		return 1
	}
	return 0
}

// SidebarAgentBottomPad returns the number of blank bottom-padding rows inside SidebarAgentRect
// above the bottom status bar when height allows.
func SidebarAgentBottomPad(agRectH int) int {
	if agRectH >= 5 {
		return 1
	}
	return 0
}

// VisibleRowSlots returns how many logical list items fit inside height terminal rows
// when each item occupies step vertical lines (1 in compact mode, 2 in comfortable mode).
func VisibleRowSlots(height, step int) int {
	if height <= 0 {
		return 0
	}
	if step <= 1 {
		return height
	}
	return (height + step - 1) / step
}

// sidebarLowerRowAdvance returns the vertical row delta from row (rowIdx-1) to rowIdx
// when both are visible in the HERD list. In compact mode (step==1), a 1-line visual gap
// is inserted before each subsequent group header so groups breathe cleanly.
func sidebarLowerRowAdvance(rows []state.SidebarRow, rowIdx, step int) int {
	if step > 1 {
		return step
	}
	if rowIdx > 0 && rowIdx < len(rows) && rows[rowIdx].Kind == state.SidebarRowGroupHeader {
		return 2
	}
	return 1
}

// SidebarLowerVisibleEnd returns the exclusive end index into rows that fits within height
// terminal lines starting at scroll.
func SidebarLowerVisibleEnd(rows []state.SidebarRow, scroll, height, step int) int {
	if height <= 0 || len(rows) == 0 {
		return scroll
	}
	if scroll < 0 {
		scroll = 0
	}
	if scroll >= len(rows) {
		return len(rows)
	}
	y := 0
	end := scroll
	for rowIdx := scroll; rowIdx < len(rows); rowIdx++ {
		if rowIdx > scroll {
			y += sidebarLowerRowAdvance(rows, rowIdx, step)
		}
		if y >= height {
			break
		}
		end = rowIdx + 1
	}
	return end
}

// SidebarLowerMaxScroll returns the maximum valid scroll offset for rows within height.
func SidebarLowerMaxScroll(rows []state.SidebarRow, height, step int) int {
	if height <= 0 || len(rows) == 0 {
		return 0
	}
	used := 1
	start := len(rows) - 1
	for start > 0 {
		adv := sidebarLowerRowAdvance(rows, start, step)
		if used+adv > height {
			break
		}
		used += adv
		start--
	}
	return start
}

// EnsureSidebarLowerScroll adjusts scroll so targetIdx is visible within height.
func EnsureSidebarLowerScroll(rows []state.SidebarRow, scroll, targetIdx, height, step int) int {
	if height <= 0 || targetIdx < 0 || len(rows) == 0 {
		return 0
	}
	if targetIdx >= len(rows) {
		targetIdx = len(rows) - 1
	}
	if scroll < 0 {
		scroll = 0
	}
	if targetIdx < scroll {
		scroll = targetIdx
	} else {
		for targetIdx >= SidebarLowerVisibleEnd(rows, scroll, height, step) && scroll < targetIdx {
			scroll++
		}
	}
	maxScroll := SidebarLowerMaxScroll(rows, height, step)
	if scroll > maxScroll {
		scroll = maxScroll
	}
	return scroll
}

func (g *ViewGeometry) computeSidebarLayout(st *state.AppState, cfg config.Config, area layout.Rect, dock PanelDockEdge) {
	if area.Empty() {
		return
	}
	rowStep := cfg.ListRowStep()
	g.SidebarRect = area
	g.SidebarDock = dock
	g.SidebarResizeX = -1
	g.SidebarResizeY = -1
	g.SidebarDividerVertical = false

	content := area
	switch dock {
	case DockLeft:
		g.SidebarResizeX = area.X + area.W - 1
		content.W--
	case DockRight:
		g.SidebarResizeX = area.X
		content.X++
		content.W--
	case DockTop:
		g.SidebarResizeY = area.Y + area.H - 1
		content.H--
	case DockBottom:
		g.SidebarResizeY = area.Y
		content.Y++
		content.H--
	}
	if content.W <= 0 || content.H <= 0 {
		return
	}

	// Pre-compute SPACES accordion rows & lower HERD rows so tab counts and hits are always available.
	spaceRows := st.SidebarSpaceRows()
	g.SidebarSpaceRows = spaceRows
	rows, entries := st.SidebarLowerRows()
	st.SyncSelectedAgentRow(rows)
	g.SidebarLowerRows = rows
	g.AgentEntries = entries
	g.HerdTotalCount = sidebarHerdTotalCount(rows, entries)
	herdGrouped := sidebarHerdIsGrouped(rows)
	herdHasPinnedGroup := sidebarHerdHasPinnedGroup(rows)
	iconStyle := programs.IconStyle(cfg.IconStyle)

	modeLbl := "⊟"
	if st.SidebarPanelMode == "tabbed" {
		modeLbl = "◫"
	}
	modeW := (HotkeyChip{Label: modeLbl, HotkeyIdx: -1, Tone: ChipIdle}).Width()

	isTabbed := st.SidebarPanelMode == "tabbed"
	isHorizontalBand := dock == DockTop || dock == DockBottom

	populateWSRows := func(wsRect layout.Rect) {
		hdrRows := SidebarWSHeaderRows(wsRect.H)
		botPad := SidebarWSBottomPad(wsRect.H)
		wsListH := wsRect.H - hdrRows - botPad
		if wsListH < 0 {
			wsListH = 0
		}
		wsSlots := VisibleRowSlots(wsListH, rowStep)
		maxWSScroll := len(spaceRows) - wsSlots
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
		g.SidebarWSHasBelow = st.SidebarWSScroll+wsSlots < len(spaceRows)
		for slot := 0; slot < wsSlots && st.SidebarWSScroll+slot < len(spaceRows); slot++ {
			sIdx := st.SidebarWSScroll + slot
			sr := spaceRows[sIdx]
			y := wsRect.Y + hdrRows + slot*rowStep
			rowRect := layout.Rect{X: wsRect.X, Y: y, W: wsRect.W, H: 1}
			g.SidebarSpaceVisibleRows = append(g.SidebarSpaceVisibleRows, HitRow{
				Index: sIdx,
				Rect:  rowRect,
			})
			if sr.Kind == state.SidebarSpaceRowWorkspace {
				g.WorkspaceRows = append(g.WorkspaceRows, HitRow{
					Index: sr.WorkspaceIdx,
					Rect:  rowRect,
				})
				if sr.HasTabs && wsRect.W >= 3 {
					// Left chevron hitbox (cols 0..1: `▎▸`), plus right `Nt` count badge when multi-tab.
					g.WorkspaceToggleRects = append(g.WorkspaceToggleRects, HitRow{
						Index: sr.WorkspaceIdx,
						Rect:  layout.Rect{X: wsRect.X, Y: y, W: 2, H: 1},
					})
					if sr.WorkspaceIdx >= 0 && sr.WorkspaceIdx < len(st.Workspaces) {
						ws := st.Workspaces[sr.WorkspaceIdx]
						if ws.Machine == "" && len(ws.Tabs) > 1 {
							sufW := runewidth.StringWidth(fmt.Sprintf("%dt", len(ws.Tabs)))
							sx := wsRect.X + wsRect.W - 1 - sufW
							if sx > wsRect.X+4 && sufW > 0 {
								g.WorkspaceToggleRects = append(g.WorkspaceToggleRects, HitRow{
									Index: sr.WorkspaceIdx,
									Rect:  layout.Rect{X: sx, Y: y, W: sufW, H: 1},
								})
							}
						}
					}
				}
			}
		}
	}

	populateAgentRows := func(agRect layout.Rect) {
		topPad := SidebarAgentTopPad(agRect.H)
		botPad := SidebarAgentBottomPad(agRect.H)
		agH := agRect.H - topPad - botPad
		if agH < 0 {
			agH = 0
		}
		maxAgScroll := SidebarLowerMaxScroll(rows, agH, rowStep)
		if st.SidebarAgentScroll > maxAgScroll {
			st.SidebarAgentScroll = maxAgScroll
		}
		if st.SidebarAgentScroll < 0 {
			st.SidebarAgentScroll = 0
		}
		visEnd := SidebarLowerVisibleEnd(rows, st.SidebarAgentScroll, agH, rowStep)
		g.SidebarAgentHasAbove = st.SidebarAgentScroll > 0
		g.SidebarAgentHasBelow = visEnd < len(rows)
		y := agRect.Y + topPad
		maxY := agRect.Y + topPad + agH
		for rowIdx := st.SidebarAgentScroll; rowIdx < visEnd; rowIdx++ {
			if rowIdx > st.SidebarAgentScroll {
				y += sidebarLowerRowAdvance(rows, rowIdx, rowStep)
			}
			if y >= maxY {
				break
			}
			r := layout.Rect{X: agRect.X, Y: y, W: agRect.W, H: 1}
			g.SidebarVisibleRows = append(g.SidebarVisibleRows, HitRow{
				Index: rowIdx,
				Rect:  r,
			})
			if rows[rowIdx].Kind == state.SidebarRowEntry {
				g.AgentRows = append(g.AgentRows, HitRow{
					Index: rows[rowIdx].EntryIndex,
					Rect:  r,
				})
				if pinOff, pinW := SidebarHerdPinRange(rows[rowIdx].Entry, iconStyle, agRect.W, herdGrouped, herdHasPinnedGroup); pinW > 0 {
					g.SidebarAgentPinRects = append(g.SidebarAgentPinRects, HitRow{
						Index: rowIdx,
						Rect:  layout.Rect{X: agRect.X + pinOff, Y: y, W: pinW, H: 1},
					})
				}
			}
		}
	}

	placeHerdBadges := func(rowX, rowY, rowW, rightPad int) int {
		compact := (rowW - rightPad) < 25
		gChip, sChip, fChip := sidebarHerdChips(st, compact)
		rx := rowX + rowW - rightPad
		fw := fChip.Width()
		sw2 := sChip.Width()
		gw := gChip.Width()
		if rx-fw >= rowX+1 {
			rx -= fw
			g.SidebarFilterRect = layout.Rect{X: rx, Y: rowY, W: fw, H: 1}
			rx--
		}
		if rx-sw2 >= rowX+1 {
			rx -= sw2
			g.SidebarSortRect = layout.Rect{X: rx, Y: rowY, W: sw2, H: 1}
			rx--
		}
		if rx-gw >= rowX+1 {
			rx -= gw
			g.SidebarGroupRect = layout.Rect{X: rx, Y: rowY, W: gw, H: 1}
		}
		return rx
	}

	placeRightPanelControls := func(rowX, rowY, rowW int) int {
		rx := rowX + rowW
		closeW := (HotkeyChip{Label: "✕", HotkeyIdx: -1, Tone: ChipIdle}).Width()
		if rx-closeW >= rowX+1 {
			rx -= closeW
			g.SidebarCloseRect = layout.Rect{X: rx, Y: rowY, W: closeW, H: 1}
			rx--
		}
		if rx-modeW >= rowX+1 {
			rx -= modeW
			g.SidebarModeRect = layout.Rect{X: rx, Y: rowY, W: modeW, H: 1}
			rx--
		}
		return rx
	}

	if isTabbed {
		// Tabbed mode: row 0 has [SPACES] [HERD] on left and fixed-anchor controls + ◫ [✕] on right.
		hdrY := content.Y
		rightX := placeRightPanelControls(content.X, hdrY, content.W)
		if st.SidebarActiveTab == 0 {
			if rightX-3 >= content.X+1 {
				rightX -= 3
				g.NewWSRect = layout.Rect{X: rightX, Y: hdrY, W: 3, H: 1}
				rightX--
			}
		} else {
			pad := (content.X + content.W) - rightX
			rightX = placeHerdBadges(content.X, hdrY, content.W, pad) - 1
		}

		availTabs := rightX - (content.X + 1)
		spLbl, hdLbl := sidebarTabLabels(availTabs, g.HerdTotalCount)
		spW := runewidth.StringWidth(spLbl)
		hdW := runewidth.StringWidth(hdLbl)
		tx := content.X + 1
		if spW > 0 && tx+spW <= rightX {
			g.SidebarTabSpacesRect = layout.Rect{X: tx, Y: hdrY, W: spW, H: 1}
			tx += spW + 1
		}
		if hdW > 0 && tx+hdW <= rightX {
			g.SidebarTabHerdRect = layout.Rect{X: tx, Y: hdrY, W: hdW, H: 1}
		}

		if st.SidebarActiveTab == 0 {
			g.SidebarWSRect = content
			populateWSRows(g.SidebarWSRect)
		} else {
			g.SidebarAgentHeaderRect = layout.Rect{X: content.X, Y: content.Y, W: content.W, H: 1}
			g.SidebarAgentRect = layout.Rect{X: content.X, Y: content.Y + 1, W: content.W, H: content.H - 1}
			populateAgentRows(g.SidebarAgentRect)
		}
		return
	}

	if isHorizontalBand && content.W >= 40 {
		// Vertical-monitor Top/Bottom split band: SPACES on Left | HERD on Right!
		g.SidebarDividerVertical = true
		wsW := int(math.Round(float64(content.W) * st.SidebarSplitRatio))
		if wsW < 18 {
			wsW = 18
		}
		if wsW > content.W-22 {
			wsW = content.W - 22
		}
		g.SidebarWSRect = layout.Rect{X: content.X, Y: content.Y, W: wsW, H: content.H}
		g.NewWSRect = layout.Rect{X: content.X + wsW - 4, Y: content.Y, W: 3, H: 1}
		g.SidebarDividerRect = layout.Rect{X: content.X + wsW, Y: content.Y, W: 1, H: content.H}

		agX := content.X + wsW + 1
		agW := content.W - wsW - 1
		g.SidebarAgentHeaderRect = layout.Rect{X: agX, Y: content.Y, W: agW, H: 1}
		g.SidebarAgentRect = layout.Rect{X: agX, Y: content.Y + 1, W: agW, H: content.H - 1}

		rightX := placeRightPanelControls(agX, content.Y, agW)
		pad := (agX + agW) - rightX
		placeHerdBadges(agX, content.Y, agW, pad)

		populateWSRows(g.SidebarWSRect)
		populateAgentRows(g.SidebarAgentRect)
		return
	}

	// Classic vertical split (Left, Right, or Mobile): SPACES top, draggable horizontal divider, HERD bottom.
	baseY := content.Y
	wsH := int(math.Round(float64(content.H) * st.SidebarSplitRatio))
	if content.H < 6 {
		wsH = (content.H + 1) / 2
	} else {
		if wsH < 3 {
			wsH = 3
		}
		if wsH > content.H-3 {
			wsH = content.H - 3
		}
	}
	g.SidebarWSRect = layout.Rect{X: content.X, Y: baseY, W: content.W, H: wsH}
	rightX := placeRightPanelControls(content.X, baseY, content.W)
	if rightX-3 >= content.X+1 {
		rightX -= 3
		g.NewWSRect = layout.Rect{X: rightX, Y: baseY, W: 3, H: 1}
	}
	if content.H >= 6 {
		g.SidebarDividerRect = layout.Rect{X: content.X, Y: baseY + wsH, W: content.W, H: 1}
		g.SidebarAgentRect = layout.Rect{X: content.X, Y: baseY + wsH + 1, W: content.W, H: content.H - wsH - 1}
	} else {
		g.SidebarAgentRect = layout.Rect{X: content.X, Y: baseY + wsH, W: content.W, H: content.H - wsH}
	}

	populateWSRows(g.SidebarWSRect)
	if !g.SidebarDividerRect.Empty() {
		placeHerdBadges(g.SidebarDividerRect.X, g.SidebarDividerRect.Y, g.SidebarDividerRect.W, 1)
	}
	populateAgentRows(g.SidebarAgentRect)
}

func sidebarTabLabels(avail, herdCount int) (spLbl, hdLbl string) {
	fullSp := " SPACES "
	fullHd := fmt.Sprintf(" HERD(%d) ", herdCount)
	if runewidth.StringWidth(fullSp)+1+runewidth.StringWidth(fullHd) <= avail {
		return fullSp, fullHd
	}
	medHd := " HERD "
	if runewidth.StringWidth(fullSp)+1+runewidth.StringWidth(medHd) <= avail {
		return fullSp, medHd
	}
	return " SPC ", " HRD "
}

func spacesToggleButtonParts(st *state.AppState, compact, rightSide bool) (text, prefix, badge string, attnCount int, attnStatus string) {
	attnCount, attnStatus = st.AttentionSummary()
	if compact {
		if attnCount > 0 {
			prefix = " ▤"
			badge = fmt.Sprintf("•%d ", attnCount)
			return prefix + badge, prefix, badge, attnCount, attnStatus
		}
		return " ▤ ", " ▤ ", "", 0, ""
	}
	if rightSide {
		if attnCount > 0 {
			prefix = " Spaces "
			badge = fmt.Sprintf("•%d ▤ ", attnCount)
			return prefix + badge, prefix, badge, attnCount, attnStatus
		}
		return " Spaces ▤ ", " Spaces ▤ ", "", 0, ""
	}
	if attnCount > 0 {
		prefix = " ▤ Spaces "
		badge = fmt.Sprintf("•%d ", attnCount)
		return prefix + badge, prefix, badge, attnCount, attnStatus
	}
	return " ▤ Spaces ", " ▤ Spaces ", "", 0, ""
}

func codeToggleButtonParts(st *state.AppState, compact, leftSide bool) (label string, dirtyCount int) {
	if st != nil {
		dirtyCount = len(st.Drawer.Repo.Files)
		if dirtyCount == 0 {
			if ws := st.CurrentWorkspace(); ws != nil && st.WorkspaceGit != nil {
				if g, ok := st.WorkspaceGit[ws.ID]; ok && g.IsRepo {
					dirtyCount = g.DirtyCount
				}
			}
		}
	}
	if compact {
		if dirtyCount > 0 {
			return fmt.Sprintf(" ▤±%d ", dirtyCount), dirtyCount
		}
		return " ▤ ", 0
	}
	if leftSide {
		if dirtyCount > 0 {
			return fmt.Sprintf(" ▤ Code ±%d ", dirtyCount), dirtyCount
		}
		return " ▤ Code ", 0
	}
	if dirtyCount > 0 {
		return fmt.Sprintf(" Code ±%d ▤ ", dirtyCount), dirtyCount
	}
	return " Code ▤ ", 0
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
	if tab.Broadcast && !tab.Zoomed && tab.Layout != nil && tab.Layout.PaneCount() > 1 {
		if compact {
			name += "⇄"
		} else {
			name += " ⇄"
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
	compactBtns := g.IsMobile || g.TabBarRect.W < 64
	swappedBtns := !g.IsMobile && g.PanelSwapped

	spacesText, _, _, _, _ := spacesToggleButtonParts(st, compactBtns, swappedBtns)
	codeText, _ := codeToggleButtonParts(st, compactBtns, swappedBtns)
	spW := runewidth.StringWidth(spacesText)
	cdW := runewidth.StringWidth(codeText)

	if swappedBtns {
		// Swapped desktop: [▤ Code] on left, [Spaces ☰] on right.
		if cdW > 0 && startX+cdW+8 <= maxX {
			g.DrawerButtonRect = layout.Rect{X: startX, Y: g.TabBarRect.Y, W: cdW, H: 1}
			startX += cdW + 1
		}
		if spW > 0 && (maxX-startX) >= spW+8 {
			sx := maxX - spW
			g.InboxButtonRect = layout.Rect{X: sx, Y: g.TabBarRect.Y, W: spW, H: 1}
			maxX = sx - 1
		}
	} else {
		// Standard desktop & mobile: [☰ Spaces] on left, [Code ▤] on right.
		if spW > 0 && startX+spW+8 <= maxX {
			g.InboxButtonRect = layout.Rect{X: startX, Y: g.TabBarRect.Y, W: spW, H: 1}
			startX += spW + 1
		} else if !g.IsMobile {
			startX++
		}
		if cdW > 0 && (maxX-startX) >= cdW+8 {
			dx := maxX - cdW
			g.DrawerButtonRect = layout.Rect{X: dx, Y: g.TabBarRect.Y, W: cdW, H: 1}
			maxX = dx - 1
		}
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

	clearTabBarGap := func() {
		if geom.TabBarRect.Empty() || geom.TerminalArea.Y <= geom.TabBarRect.Y+1 || geom.MainRect.W <= 0 {
			return
		}
		gapStyle := tcell.StyleDefault.Background(pal.SidebarBg).Foreground(pal.Text)
		var lb lineBuf
		lb.reset(geom.MainRect.W, " ", gapStyle)
		for y := geom.TabBarRect.Y + 1; y < geom.TerminalArea.Y; y++ {
			lb.flush(screen, geom.MainRect.X, y)
		}
	}

	var drawerCurX, drawerCurY int
	var drawerCurVis bool
	overlayDrawer := geom.DrawerOpen && geom.DrawerDock == DockNone
	if geom.MobileInboxOpen {
		renderTabBar(screen, st, geom, cfg, pal, now)
		clearTabBarGap()
		RenderSidebarAt(screen, st, geom, cfg, pal, now)
		renderStatusBar(screen, st, &geom, pal, km)
	} else {
		RenderSidebarAt(screen, st, geom, cfg, pal, now)
		renderTabBar(screen, st, geom, cfg, pal, now)
		clearTabBarGap()
		if !overlayDrawer {
			RenderPanesAt(screen, st, vts, geom, cfg, pal, now)
		}
		if geom.DrawerOpen && !geom.DrawerRect.Empty() {
			vm := buildDrawerViewModel(st, cfg, geom.IsMobile, geom.DrawerDock)
			drawerCurX, drawerCurY, drawerCurVis, geom.Drawer = RenderDrawer(screen, geom.DrawerRect, pal, vm)
		}
		renderStatusBar(screen, st, &geom, pal, km)
	}

	if st.ConfigDiagnostic != "" {
		renderDiagnostic(screen, geom.TerminalArea, st.ConfigDiagnostic, pal)
	}
	if toast := st.ActiveToast(now); toast != nil {
		toastArea := geom.TerminalArea
		if overlayDrawer {
			toastArea = geom.DrawerRect
		}
		RenderToast(screen, toastArea, toast, pal)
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
	} else if st.Mode == state.ModeDrawer && geom.DrawerOpen {
		if drawerCurVis {
			screen.ShowCursor(drawerCurX, drawerCurY)
		} else {
			screen.HideCursor()
		}
	} else if geom.MobileInboxOpen || (geom.DrawerOpen && geom.DrawerRect == geom.TerminalArea) || st.Mode == state.ModeCopy || st.Mode == state.ModeNavigate || st.Mode == state.ModeResize {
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

	compactBtns := geom.IsMobile || area.W < 64
	swappedBtns := !geom.IsMobile && geom.PanelSwapped
	spacesFocused := geom.MobileInboxOpen || st.Mode == state.ModeNavigate
	codeFocused := geom.DrawerOpen && st.Mode == state.ModeDrawer
	centerFocused := !spacesFocused && !codeFocused

	if !geom.InboxButtonRect.Empty() {
		inboxText, prefix, badge, attnCount, attnStatus := spacesToggleButtonParts(st, compactBtns, swappedBtns)
		ix := geom.InboxButtonRect.X - area.X
		iw := geom.InboxButtonRect.W
		spacesOpen := geom.MobileInboxOpen || (!geom.IsMobile && st.SidebarVisible)
		if spacesFocused {
			btnStyle := tcell.StyleDefault.Background(pal.Focus).Foreground(pal.FocusFg).Bold(true)
			lb.fillRange(ix, iw, " ", btnStyle)
			lb.drawText(ix, iw, inboxText, btnStyle)
		} else if spacesOpen {
			btnBg := pal.Surface1
			btnStyle := tcell.StyleDefault.Background(btnBg).Foreground(pal.Accent).Bold(true)
			lb.fillRange(ix, iw, " ", btnStyle)
			if attnCount > 0 {
				pw := runewidth.StringWidth(prefix)
				lb.drawText(ix, pw, prefix, btnStyle)
				dotCol := pal.Yellow
				if attnStatus == "blocked" || attnStatus == "error" {
					dotCol = pal.Red
				}
				lb.drawText(ix+pw, iw-pw, badge, tcell.StyleDefault.Background(btnBg).Foreground(dotCol).Bold(true))
			} else {
				lb.drawText(ix, iw, inboxText, btnStyle)
			}
		} else {
			btnBg := pal.Surface0
			baseBtn := tcell.StyleDefault.Background(btnBg).Foreground(pal.Subtext0)
			if geom.IsMobile {
				baseBtn = tcell.StyleDefault.Background(btnBg).Foreground(pal.Accent).Bold(true)
			}
			lb.fillRange(ix, iw, " ", baseBtn)
			if attnCount > 0 {
				pw := runewidth.StringWidth(prefix)
				lb.drawText(ix, pw, prefix, tcell.StyleDefault.Background(btnBg).Foreground(pal.Text).Bold(true))
				dotCol := pal.Yellow
				if attnStatus == "blocked" || attnStatus == "error" {
					dotCol = pal.Red
				}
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
		rightReserve := 0
		if !geom.DrawerButtonRect.Empty() {
			rightReserve += geom.DrawerButtonRect.W + 1
		}
		baseAvail := area.W - geom.InboxButtonRect.W - rightReserve - 4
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
			if centerFocused {
				pillBg = pal.Focus
				pillFg = pal.FocusFg
			} else {
				pillBg = pal.Accent
				pillFg = pal.AccentFg
			}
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
		drawHotkeyChipInto(&lb, geom.NewTabRect.X-area.X, HotkeyChip{Label: "+", HotkeyIdx: 0, Tone: ChipIdle}, pal)
	}

	// Persistent Code (Files/Changes) panel toggle button.
	codeLbl, dirtyCount := codeToggleButtonParts(st, compactBtns, swappedBtns)
	if !geom.DrawerButtonRect.Empty() {
		dx := geom.DrawerButtonRect.X - area.X
		dw := geom.DrawerButtonRect.W
		stBtn := tcell.StyleDefault.Background(pal.Surface0).Foreground(pal.Subtext0)
		if codeFocused {
			stBtn = tcell.StyleDefault.Background(pal.Focus).Foreground(pal.FocusFg).Bold(true)
		} else if geom.DrawerOpen {
			stBtn = tcell.StyleDefault.Background(pal.Surface1).Foreground(pal.Accent).Bold(true)
		} else if dirtyCount > 0 {
			stBtn = tcell.StyleDefault.Background(pal.Surface0).Foreground(pal.Yellow).Bold(true)
		}
		lb.fillRange(dx, dw, " ", stBtn)
		lb.drawText(dx, dw, codeLbl, stBtn)
	}

	// Determine right boundary before whichever panel button sits on the right edge.
	rightLimit := area.W
	if swappedBtns {
		if !geom.InboxButtonRect.Empty() {
			rightLimit = (geom.InboxButtonRect.X - area.X) - 1
		}
	} else if !geom.DrawerButtonRect.Empty() {
		rightLimit = (geom.DrawerButtonRect.X - area.X) - 1
	}

	// Right-aligned git context badge + workspace cwd / machine info (omitted on compact/mobile viewports).
	if !geom.IsMobile {
		minCol := (geom.NewTabRect.X - area.X) + geom.NewTabRect.W + 1
		rCursor := rightLimit

		cwdText := ws.Cwd
		if ws.Machine != "" {
			if cwdText != "" {
				cwdText = ws.Machine + ":" + cwdText
			} else {
				cwdText = "@" + ws.Machine
			}
		}

		var gitSummary workspace.GitSummary
		hasGit := false
		if st.WorkspaceGit != nil {
			if g, ok := st.WorkspaceGit[ws.ID]; ok && g.IsRepo && g.Branch != "" {
				gitSummary = g
				hasGit = true
			}
		}

		type gitSeg struct {
			text  string
			style tcell.Style
		}
		buildGitSegs := func(maxBrW int, includeAB bool) ([]gitSeg, int) {
			if !hasGit {
				return nil, 0
			}
			br := gitSummary.Branch
			if runewidth.StringWidth(br) > maxBrW {
				br = truncateRunewidth(br, maxBrW)
			}
			segs := []gitSeg{
				{text: "⎇ ", style: tcell.StyleDefault.Background(bg).Foreground(pal.Mauve)},
				{text: br, style: tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0).Bold(true)},
			}
			if gitSummary.DirtyCount > 0 {
				segs = append(segs, gitSeg{
					text:  fmt.Sprintf(" ±%d", gitSummary.DirtyCount),
					style: tcell.StyleDefault.Background(bg).Foreground(pal.Yellow).Bold(true),
				})
			}
			if includeAB && gitSummary.Ahead > 0 {
				segs = append(segs, gitSeg{
					text:  fmt.Sprintf(" ↑%d", gitSummary.Ahead),
					style: tcell.StyleDefault.Background(bg).Foreground(pal.Green),
				})
			}
			if includeAB && gitSummary.Behind > 0 {
				segs = append(segs, gitSeg{
					text:  fmt.Sprintf(" ↓%d", gitSummary.Behind),
					style: tcell.StyleDefault.Background(bg).Foreground(pal.Red),
				})
			}
			totalW := 0
			for _, seg := range segs {
				totalW += runewidth.StringWidth(seg.text)
			}
			return segs, totalW
		}

		gitSegs, gitW := buildGitSegs(20, true)

		// Place cwd on the far right if it fits (alongside git badge when present),
		// falling back to git badge alone when space is tighter.
		if cwdText != "" {
			cw := runewidth.StringWidth(cwdText)
			need := cw + 1
			if gitW > 0 {
				need += gitW + 3 // " · " separator
			}
			if rCursor-need >= minCol {
				cCol := rCursor - cw - 1
				lb.drawText(cCol, cw, cwdText, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
				rCursor = cCol
				if gitW > 0 {
					sepCol := rCursor - 3
					lb.drawText(sepCol, 3, " · ", tcell.StyleDefault.Background(bg).Foreground(pal.Surface1))
					rCursor = sepCol
				}
			}
		}

		if hasGit {
			margin := 0
			if rCursor == rightLimit {
				margin = 1 // 1-col trailing margin when git badge sits at right edge
			}
			avail := rCursor - margin - minCol
			if gitW > avail {
				gitSegs, gitW = buildGitSegs(20, false)
			}
			if gitW > avail && avail >= 8 {
				gitSegs, gitW = buildGitSegs(10, false)
			}
			if gitW > 0 && gitW <= avail {
				x := rCursor - margin - gitW
				for _, seg := range gitSegs {
					sw := runewidth.StringWidth(seg.text)
					lb.drawText(x, sw, seg.text, seg.style)
					x += sw
				}
			}
		}
	}
	lb.flush(screen, area.X, area.Y)
}

func buildDrawerViewModel(st *state.AppState, cfg config.Config, mobile bool, dock PanelDockEdge) DrawerViewModel {
	if st == nil {
		return DrawerViewModel{Mobile: mobile, Dock: dock, RowStep: cfg.ListRowStep()}
	}
	wsName := ""
	if ws := st.CurrentWorkspace(); ws != nil {
		wsName = ws.Name
	}
	d := st.Drawer
	panelMode := d.PanelMode
	if panelMode == "" {
		panelMode = "split"
	}
	splitRatio := d.SplitRatio
	if splitRatio < 0.15 || splitRatio > 0.85 {
		splitRatio = 0.55
	}
	return DrawerViewModel{
		PanelMode:      panelMode,
		PanelFocused:   st.Mode == state.ModeDrawer,
		SplitRatio:     splitRatio,
		Dock:           dock,
		RowStep:        cfg.ListRowStep(),
		Tab:            DrawerTab(d.Tab),
		Focus:          DrawerFocus(d.Focus),
		Mobile:         mobile,
		ShowDetail:     d.ShowDetail,
		WorkspaceName:  wsName,
		RootDir:        d.RootDir,
		Machine:        d.Machine,
		Loading:        d.Loading,
		Error:          d.Error,
		Filter:         d.Filter,
		IncludeHidden:  d.IncludeHidden,
		FilesTruncated: d.FilesTruncated,
		TreeEntries:    d.TreeEntries,
		FileSelected:   d.FileSelected,
		FileScroll:     d.FileScroll,
		Preview:        d.Preview,
		PreviewScroll:  d.PreviewScroll,
		PreviewCursor:  d.PreviewCursor,
		Repo:           d.Repo,
		ChangeSelected: d.ChangeSelected,
		ChangeScroll:   d.ChangeScroll,
		ShowStaged:     d.ShowStaged,
		Diff:           d.Diff,
		DiffScroll:     d.DiffScroll,
		DiffCursor:     d.DiffCursor,
	}
}

func renderStatusBar(screen tcell.Screen, st *state.AppState, geom *ViewGeometry, pal config.Palette, km *config.Keymap) {
	area := geom.StatusBarRect
	if area.Empty() {
		return
	}
	geom.StatusModeRect = layout.Rect{}
	geom.StatusNotifRect = layout.Rect{}
	geom.StatusUpdateRect = layout.Rect{}
	bg := pal.PanelBg
	var lb lineBuf
	lb.reset(area.W, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))

	narrow := geom.IsMobile || area.W < 80
	hasVisibleUpdate := st.Update != nil && st.Update.HasUpdate && !st.Update.Skipped
	col := 0
	// Mode badge (unified labels across desktop and phone).
	modeBg := pal.Surface0
	modeFg := pal.Text
	modeText := " SHIP "
	modeUpdateInPill := false
	switch st.Mode {
	case state.ModePrefix:
		modeBg = pal.Accent
		modeFg = pal.AccentFg
		modeText = " PREFIX "
	case state.ModeNavigate:
		modeBg = pal.Focus
		modeFg = pal.FocusFg
		if st.NavigateSection == 1 {
			modeText = " HERD "
		} else {
			modeText = " SPACES "
		}
	case state.ModeResize:
		modeBg = pal.Peach
		modeFg = pal.AccentFg
		modeText = " RESIZE "
	case state.ModeCopy:
		modeBg = pal.Yellow
		modeFg = pal.AccentFg
		modeText = " COPY "
	case state.ModeDrawer:
		modeBg = pal.Focus
		modeFg = pal.FocusFg
		if st.Drawer.Tab == int(DrawerTabChanges) {
			modeText = " CHANGES "
		} else {
			modeText = " FILES "
		}
	default:
		if geom.MobileInboxOpen {
			modeBg = pal.Focus
			modeFg = pal.FocusFg
			if st.NavigateSection == 1 {
				modeText = " HERD "
			} else {
				modeText = " SPACES "
			}
		} else if st.ZenMode {
			modeBg = pal.Focus
			modeFg = pal.FocusFg
			modeText = " ZEN "
		} else if narrow {
			if st.ShipVersion != "" {
				modeText = " SHIP " + st.ShipVersion + " "
			}
			if hasVisibleUpdate {
				modeUpdateInPill = true
			}
		}
	}
	mw := runewidth.StringWidth(modeText)
	lb.drawText(col, mw, modeText, tcell.StyleDefault.Background(modeBg).Foreground(modeFg).Bold(true))
	if mw > 0 {
		geom.StatusModeRect = layout.Rect{X: area.X + col, Y: area.Y, W: mw, H: 1}
	}
	if modeUpdateInPill {
		updPill := "↑ "
		uw := runewidth.StringWidth(updPill)
		lb.drawText(col+mw, uw, updPill, tcell.StyleDefault.Background(modeBg).Foreground(pal.Yellow).Bold(true))
		geom.StatusUpdateRect = layout.Rect{X: area.X + col + mw, Y: area.Y, W: uw, H: 1}
		mw += uw
	}
	col += mw + 1

	// High-visibility broadcast warning badge whenever active tab is syncing input across >=2 visible panes.
	if tab := st.CurrentTab(); tab != nil && tab.Broadcast && !tab.Zoomed && len(geom.Panes) > 1 {
		syncText := fmt.Sprintf(" SYNC (%d) ", len(geom.Panes))
		if narrow {
			syncText = fmt.Sprintf(" ⇄%d ", len(geom.Panes))
		}
		sw := runewidth.StringWidth(syncText)
		if col+sw < area.W {
			lb.drawText(col, sw, syncText, tcell.StyleDefault.Background(pal.Yellow).Foreground(pal.AccentFg).Bold(true))
			col += sw + 1
		}
	}

	// Contextual hint bar (and focused agent OSC 7501 status message when present).
	var hint string
	var statusBanner string
	var notifBanner string
	statusCol := pal.Overlay1
	notifCol := pal.Yellow
	switch st.Mode {
	case state.ModePrefix:
		if narrow {
			hint = "w spaces · a herd · A new · i alerts · b sync · f/d code · Z zen · ? help"
		} else {
			hint = "w spaces · a herd · A launch · i alerts · b sync · f files · d diff · v/- split · h/j/k/l focus · c tab · g goto · [ copy · / search · z/Z zoom/zen · ? help"
		}
	case state.ModeDrawer:
		if narrow {
			hint = "↑↓ · 1/2 tab · / · s · @ · e · esc"
		} else {
			hint = "↑↓/jk move · enter open · 1/2 files/diff · tab pane · / filter · s stage · [/] hunk · @ ref · e edit · esc back · q close"
		}
	case state.ModeNavigate:
		if st.NavigateSection == 1 {
			if narrow {
				_, sLbl, _ := sidebarDividerBadgeLabels(st)
				hint = fmt.Sprintf("%s · ↑↓ · y/n/r · * · enter", sLbl)
			} else {
				hint = fmt.Sprintf("%s · ↑↓ move · tab spaces · y/n approve · r reply · R ren · u read · * pin · c ^C · enter open · esc", SidebarSortStatusSummary(st))
			}
		} else {
			if narrow {
				hint = "↑↓ · tab herd · n/r/d · enter · esc"
			} else {
				hint = "↑↓/jk move · tab herd · n new · r rename · d close · enter open · esc back · q close"
			}
		}
	case state.ModeResize:
		if narrow {
			hint = "hjkl/arrows · esc"
		} else {
			hint = "h/j/k/l or arrows resize pane · esc / enter done"
		}
	case state.ModeCopy:
		if narrow {
			hint = "hjkl · v/y · o open · / · esc"
		} else {
			hint = "h/j/k/l move · w/b word · 0/^/$ line · g/G top/bottom · v/V select · y yank · o/O open link · / ? search · n/N next · q/esc exit"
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
		unread := st.UnreadNotificationCount()
		var latestUnread *state.Notification
		for i := range st.Notifications {
			if !st.Notifications[i].Read {
				latestUnread = &st.Notifications[i]
				break
			}
		}
		if latestUnread != nil {
			liveStatus, _, liveMsg := st.NotificationLiveStatus(*latestUnread)
			if liveStatus == "blocked" || liveStatus == "error" {
				notifCol = pal.Red
			}
			termName, _ := st.NotificationLiveNames(*latestUnread)
			summary := latestUnread.Summary
			if termName != "" && liveStatus != "" {
				summary = termName + ": " + liveStatus
				if liveMsg != "" {
					summary += " — " + liveMsg
				}
			}
			if narrow {
				notifBanner = fmt.Sprintf("● %d alerts", unread)
			} else if unread > 1 {
				notifBanner = fmt.Sprintf("● %s (+%d) [%s i]", summary, unread-1, prefix)
			} else {
				notifBanner = fmt.Sprintf("● %s [%s o/i]", summary, prefix)
			}
		}
		if narrow {
			if statusBanner == "" && notifBanner == "" {
				hint = prefix + " ? · ▤ spaces"
			}
		} else {
			hint = fmt.Sprintf("%s prefix · %s ? help · %s i alerts · %s g goto", prefix, prefix, prefix, prefix)
		}
	}

	// Right side: core connection + live terminal count.
	liveCount := 0
	for _, t := range st.Terminals {
		if t.IsLive() {
			liveCount++
		}
	}
	var shipPrefix string
	var updateBadge string
	var shipSep string
	var connLabel string
	connColor := pal.Green
	if narrow {
		if hasVisibleUpdate && !modeUpdateInPill {
			updateBadge = " ↑"
		}
		if st.CoreVersion != "" && area.W >= 42 {
			connLabel = fmt.Sprintf(" hc %s ●%d ", st.CoreVersion, liveCount)
		} else {
			connLabel = fmt.Sprintf(" ● %d ", liveCount)
		}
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
		if st.ShipVersion != "" {
			shipPrefix = " ship " + st.ShipVersion
		}
		if hasVisibleUpdate {
			if shipPrefix != "" {
				updateBadge = " ↑" + st.Update.LatestVersion
			} else {
				updateBadge = " ↑" + st.Update.LatestVersion
			}
		}
		if shipPrefix != "" || updateBadge != "" {
			shipSep = " · "
		}
		leadSpace := " "
		if shipSep != "" {
			leadSpace = ""
		}
		connLabel = fmt.Sprintf("%shc %s · %d live ", leadSpace, st.CoreVersion, liveCount)
		if !st.CoreConnected {
			if st.Reconnecting {
				connLabel = fmt.Sprintf("%shc reconnecting (#%d)… ", leadSpace, maxInt(1, st.ReconnectAttempt))
				connColor = pal.Yellow
			} else {
				connLabel = leadSpace + "hc disconnected "
				connColor = pal.Red
			}
		}
	}
	shipW := runewidth.StringWidth(shipPrefix)
	updW := runewidth.StringWidth(updateBadge)
	sepW := runewidth.StringWidth(shipSep)
	connW := runewidth.StringWidth(connLabel)
	rw := shipW + updW + sepW + connW
	avail := area.W - col - rw - 1
	if notifBanner != "" && avail > 0 {
		maxNotif := avail
		if !narrow && maxNotif > 56 {
			maxNotif = 56
		}
		nText := truncateRunewidth(notifBanner, maxNotif)
		nw := runewidth.StringWidth(nText)
		geom.StatusNotifRect = layout.Rect{X: area.X + col, Y: area.Y, W: nw, H: 1}
		lb.drawText(col, nw, nText, tcell.StyleDefault.Background(bg).Foreground(notifCol).Bold(true))
		col += nw
		avail -= nw
		if !narrow && (statusBanner != "" || hint != "") && avail > 3 {
			lb.drawText(col, 3, " · ", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
			col += 3
			avail -= 3
		}
	}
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
		rx := area.W - rw
		updStart := rx
		if shipW > 0 {
			lb.drawText(rx, shipW, shipPrefix, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
			rx += shipW
		}
		if updW > 0 {
			lb.drawText(rx, updW, updateBadge, tcell.StyleDefault.Background(bg).Foreground(pal.Yellow).Bold(true))
			rx += updW
			geom.StatusUpdateRect = layout.Rect{X: area.X + updStart, Y: area.Y, W: shipW + updW, H: 1}
		}
		if sepW > 0 {
			lb.drawText(rx, sepW, shipSep, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
			rx += sepW
		}
		lb.drawText(rx, connW, connLabel, tcell.StyleDefault.Background(bg).Foreground(connColor))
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
