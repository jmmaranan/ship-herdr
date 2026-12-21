package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/programs"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

func sidebarDividerBadgeLabels(st *state.AppState) (groupLbl, sortLbl, filterLbl string) {
	switch st.SidebarGroupBy {
	case "agent":
		groupLbl = "A"
	case "none":
		groupLbl = "≡"
	default:
		groupLbl = "T"
	}

	arrow := "↓"
	if st.SidebarSortDir == "asc" {
		arrow = "↑"
	}
	switch st.SidebarSortBy {
	case "updated":
		sortLbl = "new" + arrow
	case "name":
		if st.SidebarSortDir == "desc" {
			sortLbl = "Z-A"
		} else {
			sortLbl = "A-Z"
		}
	default:
		sortLbl = "stat" + arrow
	}

	filterLbl = "!"
	return groupLbl, sortLbl, filterLbl
}

// SidebarSortStatusSummary returns a human-readable status-line summary of the active
// HERD grouping, sort order, and attention filter (paired with their g/s/f hotkeys).
func SidebarSortStatusSummary(st *state.AppState) string {
	grp := "type"
	switch st.SidebarGroupBy {
	case "agent":
		grp = "agent"
	case "none":
		grp = "flat"
	}
	arrow := "↓"
	if st.SidebarSortDir == "asc" {
		arrow = "↑"
	}
	sortDesc := "status" + arrow
	switch st.SidebarSortBy {
	case "updated":
		sortDesc = "newest" + arrow
	case "name":
		if st.SidebarSortDir == "desc" {
			sortDesc = "Z-A"
		} else {
			sortDesc = "A-Z"
		}
	}
	flt := "all"
	if st.SidebarAttentionOnly {
		flt = "attn!"
	}
	return fmt.Sprintf("g:%s · s:%s · f:%s", grp, sortDesc, flt)
}

func sidebarHerdChips(st *state.AppState, compact bool) (groupChip, sortChip, filterChip HotkeyChip) {
	gLbl, sLbl, fLbl := "Group", "Sort", "Alert"
	if compact {
		gLbl, sLbl, fLbl = "G", "S", "A"
	} else if st.SidebarGroupBy == "machine" {
		gLbl = "Host"
	}

	gTone := ChipIdle
	if st.SidebarGroupBy != "none" {
		gTone = ChipSecondary
	}
	groupChip = HotkeyChip{Label: gLbl, HotkeyIdx: 0, Tone: gTone, Compact: compact}

	sTone := ChipIdle
	if st.SidebarSortBy != "attention" || st.SidebarSortDir != "desc" {
		sTone = ChipSecondary
	}
	sortChip = HotkeyChip{Label: sLbl, HotkeyIdx: 0, Tone: sTone, Compact: compact}

	fTone := ChipIdle
	if st.SidebarAttentionOnly {
		fTone = ChipErrorTonal
	}
	filterChip = HotkeyChip{Label: fLbl, HotkeyIdx: 0, Tone: fTone, Compact: compact}
	return groupChip, sortChip, filterChip
}

// RenderSidebar draws the SPACES / HERD navigation panel (split or tabbed, left/right/top/bottom/mobile).
func RenderSidebar(screen tcell.Screen, st *state.AppState, geom ViewGeometry, cfg config.Config, pal config.Palette) {
	RenderSidebarAt(screen, st, geom, cfg, pal, time.Now())
}

// RenderSidebarAt draws the SPACES / HERD panel using now for animated status spinners.
// Each row is staged in a lineBuf and flushed once so tcell's cell-diff skips unchanged rows.
func RenderSidebarAt(screen tcell.Screen, st *state.AppState, geom ViewGeometry, cfg config.Config, pal config.Palette, now time.Time) {
	area := geom.SidebarRect
	if area.Empty() {
		return
	}
	bg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	baseStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Text)

	panelFocused := st.Mode == state.ModeNavigate || geom.MobileInboxOpen
	borderCol := m3SurfaceBg(pal, pal.Surface1, pal.OutlineVariant)
	mutedBorderStyle := tcell.StyleDefault.Background(bg).Foreground(borderCol)
	focusBorderStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Focus).Bold(true)
	borderStyle := mutedBorderStyle
	if panelFocused {
		borderStyle = focusBorderStyle
	}
	scrollCueStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true)

	dock := geom.SidebarDock
	boxed, padX := false, 0
	if !geom.IsMobile {
		boxed, padX = panelBoxInsets(area)
	}
	contentX := area.X
	contentY := area.Y
	contentW := area.W
	contentH := area.H
	if boxed {
		contentX = area.X + 1 + padX
		contentY = area.Y + 1
		contentW = area.W - 2 - 2*padX
		contentH = area.H - 2
	} else {
		switch dock {
		case DockLeft:
			contentW--
		case DockRight:
			contentX++
			contentW--
		case DockTop:
			contentH--
		case DockBottom:
			contentY++
			contentH--
		}
	}

	var lb lineBuf
	isTabbed := EffectiveSidebarPanelMode(st, geom.IsMobile) == "tabbed"
	splitBoxes := !isTabbed && !geom.SidebarWSBoxRect.Empty() && !geom.SidebarAgentBoxRect.Empty()
	isHorizSplit := !isTabbed && geom.SidebarDividerVertical && !geom.SidebarDividerRect.Empty()
	splitHeadersAbove := splitBoxes && !isHorizSplit && geom.SidebarWSBoxRect.Y > area.Y
	headerAboveBox := boxed && (dock == DockLeft || dock == DockRight) &&
		((isTabbed && area.H >= 5) || splitHeadersAbove)
	if headerAboveBox {
		contentY = area.Y + 2
		contentH = area.H - 3
	}

	wsBorderStyle := mutedBorderStyle
	agBorderStyle := mutedBorderStyle
	if panelFocused {
		if st.NavigateSection == 1 {
			agBorderStyle = focusBorderStyle
		} else {
			wsBorderStyle = focusBorderStyle
		}
	}

	drawBoxTopBot := func(r layout.Rect, st tcell.Style) {
		if r.W < 2 || r.H < 2 {
			return
		}
		lb.reset(r.W, "─", st)
		lb.setRune(0, '┌', st)
		lb.setRune(r.W-1, '┐', st)
		lb.flush(screen, r.X, r.Y)

		lb.reset(r.W, "─", st)
		lb.setRune(0, '└', st)
		lb.setRune(r.W-1, '┘', st)
		lb.flush(screen, r.X, r.Y+r.H-1)
	}

	if splitBoxes {
		// Two complete, independent 4-sided boxes: SPACES + HERD.
		drawBoxTopBot(geom.SidebarWSBoxRect, wsBorderStyle)
		drawBoxTopBot(geom.SidebarAgentBoxRect, agBorderStyle)
	} else if boxed {
		// Single box (tabbed SPACES/HERD or compact fallback). On horizontal desktop,
		// the tab strip sits unboxed on Row 0 and the box starts on Row 1 aligned with panes.
		boxRect := area
		if headerAboveBox {
			boxRect = layout.Rect{X: area.X, Y: area.Y + 1, W: area.W, H: area.H - 1}
		}
		drawBoxTopBot(boxRect, borderStyle)
	} else {
		// Draw outer horizontal border when docked Top or Bottom on tiny viewports.
		if dock == DockTop && area.H >= 1 {
			lb.reset(area.W, "─", borderStyle)
			if geom.SidebarDividerVertical && !geom.SidebarDividerRect.Empty() {
				lb.setRune(geom.SidebarDividerRect.X-area.X, '┴', borderStyle)
			}
			lb.flush(screen, area.X, area.Y+area.H-1)
		} else if dock == DockBottom && area.H >= 1 {
			lb.reset(area.W, "─", borderStyle)
			if geom.SidebarDividerVertical && !geom.SidebarDividerRect.Empty() {
				lb.setRune(geom.SidebarDividerRect.X-area.X, '┬', borderStyle)
			}
			lb.flush(screen, area.X, area.Y)
		}
	}

	if contentW <= 0 || contentH <= 0 {
		if !boxed && (dock == DockLeft || dock == DockRight) {
			bx := area.X + area.W - 1
			if dock == DockRight {
				bx = area.X
			}
			for y := area.Y; y < area.Y+area.H; y++ {
				screen.Put(bx, y, "│", borderStyle)
			}
		}
		return
	}

	wsRect := geom.SidebarWSRect
	agRect := geom.SidebarAgentRect
	wsFirstRowY := wsRect.Y + SidebarWSHeaderRows(wsRect.H)
	wsLastRowY := wsRect.Y + wsRect.H - 1 - SidebarWSBottomPad(wsRect.H)
	agFirstRowY := agRect.Y + SidebarAgentTopPad(agRect.H)
	agLastRowY := agRect.Y + agRect.H - 1 - SidebarAgentBottomPad(agRect.H)

	scrollCueForY := func(y int, fallback rune, fallbackStyle tcell.Style) (rune, tcell.Style) {
		switch {
		case geom.SidebarWSHasAbove && y == wsFirstRowY && wsRect.H >= 2:
			return '▲', scrollCueStyle
		case geom.SidebarWSHasBelow && y == wsLastRowY && wsRect.H >= 2:
			return '▼', scrollCueStyle
		case geom.SidebarAgentHasAbove && y == agFirstRowY && agRect.H >= 1:
			return '▲', scrollCueStyle
		case geom.SidebarAgentHasBelow && y == agLastRowY && agRect.H >= 1:
			return '▼', scrollCueStyle
		}
		return fallback, fallbackStyle
	}

	flushSidebarRow := func(y int) {
		if headerAboveBox && (y == area.Y || (splitHeadersAbove && !geom.SidebarDividerRect.Empty() && y == geom.SidebarDividerRect.Y)) {
			// Unboxed flush title/tab strip sits cleanly above its ┌───┐ content box.
			lb.flush(screen, area.X, y)
			return
		}
		if splitBoxes && isHorizSplit {
			// Two side-by-side complete rounded boxes: SPACES left + HERD right.
			wsBox := geom.SidebarWSBoxRect
			agBox := geom.SidebarAgentBoxRect
			wsRight := (wsBox.X + wsBox.W - 1) - area.X
			agLeft := agBox.X - area.X
			lb.setRune(0, '│', wsBorderStyle)
			wsCh, wsSt := '│', wsBorderStyle
			if geom.SidebarWSHasAbove && y == wsFirstRowY && wsRect.H >= 2 {
				wsCh, wsSt = '▲', scrollCueStyle
			} else if geom.SidebarWSHasBelow && y == wsLastRowY && wsRect.H >= 2 {
				wsCh, wsSt = '▼', scrollCueStyle
			}
			if wsRight > 0 && wsRight < area.W {
				lb.setRune(wsRight, wsCh, wsSt)
			}
			if agLeft >= 0 && agLeft < area.W {
				lb.setRune(agLeft, '│', agBorderStyle)
			}
			agCh, agSt := '│', agBorderStyle
			if geom.SidebarAgentHasAbove && y == agFirstRowY && agRect.H >= 1 {
				agCh, agSt = '▲', scrollCueStyle
			} else if geom.SidebarAgentHasBelow && y == agLastRowY && agRect.H >= 1 {
				agCh, agSt = '▼', scrollCueStyle
			}
			lb.setRune(area.W-1, agCh, agSt)
			lb.flush(screen, area.X, y)
			return
		}
		if boxed {
			rowSt := borderStyle
			if splitBoxes {
				if y < geom.SidebarAgentBoxRect.Y {
					rowSt = wsBorderStyle
				} else {
					rowSt = agBorderStyle
				}
			}
			lb.setRune(0, '│', rowSt)
			rch, rst := scrollCueForY(y, '│', rowSt)
			lb.setRune(area.W-1, rch, rst)
			lb.flush(screen, area.X, y)
			return
		}
		edgeRune := '│'
		switch dock {
		case DockLeft:
			ch, stBorder := scrollCueForY(y, edgeRune, borderStyle)
			lb.setRune(area.W-1, ch, stBorder)
		case DockRight:
			ch, stBorder := scrollCueForY(y, edgeRune, borderStyle)
			lb.setRune(0, ch, stBorder)
		}
		lb.flush(screen, area.X, y)
	}

	colOff := contentX - area.X

	drawSidebarMenuBtn := func() {
		if !geom.SidebarZoomRect.Empty() {
			glyph := "⤢"
			tone := ChipIdle
			if geom.PanelZoom == "sidebar" {
				glyph = "⤡"
				tone = ChipActive
			}
			drawHotkeyChipInto(&lb, geom.SidebarZoomRect.X-area.X, HotkeyChip{Label: glyph, HotkeyIdx: -1, Tone: tone}, pal)
		}
		if !geom.SidebarMenuRect.Empty() {
			drawHotkeyChipInto(&lb, geom.SidebarMenuRect.X-area.X, HotkeyChip{Label: "⋮", HotkeyIdx: -1, Tone: ChipIdle}, pal)
		}
	}
	drawSidebarCollapseAtY := func(y int) bool {
		if geom.SidebarCloseRect.Empty() || geom.SidebarCloseRect.Y != y {
			return false
		}
		lbl := "«"
		switch dock {
		case DockRight:
			lbl = "»"
		case DockTop:
			lbl = "▴"
		case DockBottom:
			lbl = "▾"
		}
		drawHotkeyChipInto(&lb, geom.SidebarCloseRect.X-area.X, HotkeyChip{Label: lbl, HotkeyIdx: -1, Tone: ChipIdle}, pal)
		return true
	}

	drawHerdBadges := func(_ tcell.Color) {
		compact := !geom.SidebarFilterRect.Empty() && geom.SidebarFilterRect.W <= 2
		gChip, sChip, fChip := sidebarHerdChips(st, compact)
		if !geom.SidebarGroupRect.Empty() {
			drawHotkeyChipInto(&lb, geom.SidebarGroupRect.X-area.X, gChip, pal)
		}
		if !geom.SidebarSortRect.Empty() {
			drawHotkeyChipInto(&lb, geom.SidebarSortRect.X-area.X, sChip, pal)
		}
		if !geom.SidebarFilterRect.Empty() {
			drawHotkeyChipInto(&lb, geom.SidebarFilterRect.X-area.X, fChip, pal)
		}
	}

	// --- Case 1: Vertical-monitor horizontal split band (SPACES Left | HERD Right) ---
	if geom.SidebarDividerVertical && !geom.SidebarDividerRect.Empty() {
		wsByY := make(map[int]int, len(geom.SidebarSpaceVisibleRows))
		wsSubByY := make(map[int]int, len(geom.SidebarSpaceVisibleRows))
		for _, h := range geom.SidebarSpaceVisibleRows {
			wsByY[h.Rect.Y] = h.Index
			if h.Rect.H >= 2 {
				wsSubByY[h.Rect.Y+1] = h.Index
			}
		}
		agByY := make(map[int]int, len(geom.SidebarVisibleRows))
		agSubByY := make(map[int]int, len(geom.SidebarVisibleRows))
		for _, h := range geom.SidebarVisibleRows {
			agByY[h.Rect.Y] = h.Index
			if h.Rect.H >= 2 {
				agSubByY[h.Rect.Y+1] = h.Index
			}
		}

		divCol := geom.SidebarDividerRect.X - area.X
		wsStart := wsRect.X - area.X
		agStart := agRect.X - area.X
		agW := geom.SidebarAgentHeaderRect.W

		for row := 0; row < contentH; row++ {
			y := contentY + row
			lb.reset(area.W, " ", baseStyle)

			if row == 0 {
				// SPACES header on left
				spCol := pal.Overlay1
				if panelFocused && st.NavigateSection == 0 {
					spCol = pal.Focus
				}
				lb.drawText(wsStart+1, maxInt(1, wsRect.W-5), "SPACES", tcell.StyleDefault.Background(bg).Foreground(spCol).Bold(true))
				if !geom.NewWSRect.Empty() {
					drawHotkeyChipInto(&lb, geom.NewWSRect.X-area.X, HotkeyChip{Label: "+", HotkeyIdx: 0, Tone: ChipIdle}, pal)
				}
				// HERD header on right
				lblPrefix := "HERD"
				if st.SidebarAttentionOnly {
					lblPrefix = "ATTN"
				}
				hdLbl := fmt.Sprintf("%s (%d)", lblPrefix, geom.HerdTotalCount)
				hdCol := pal.Overlay1
				if panelFocused && st.NavigateSection == 1 {
					hdCol = pal.Focus
				}
				hdMax := agW - 1
				if !geom.SidebarGroupRect.Empty() {
					hdMax = (geom.SidebarGroupRect.X - geom.SidebarAgentHeaderRect.X) - 2
				}
				if hdMax > 0 {
					lb.drawText(agStart+1, hdMax, hdLbl, tcell.StyleDefault.Background(bg).Foreground(hdCol).Bold(true))
				}
				drawHerdBadges(bg)
				drawSidebarMenuBtn()
			} else {
				if sIdx, ok := wsByY[y]; ok {
					drawSidebarSpaceRow(&lb, wsStart, wsRect.W, sIdx, geom, st, cfg, pal, now)
				} else if sIdx, ok := wsSubByY[y]; ok {
					drawSidebarSpaceSubRow(&lb, wsStart, wsRect.W, sIdx, geom, st, cfg, pal)
				}
				if rowIdx, ok := agByY[y]; ok {
					drawSidebarLowerRow(&lb, agStart, agRect.W, rowIdx, geom, st, cfg, pal, now)
				} else if rowIdx, ok := agSubByY[y]; ok {
					drawSidebarLowerSubRow(&lb, agStart, agRect.W, rowIdx, geom, st, cfg, pal)
				} else if y == agFirstRowY && len(geom.SidebarLowerRows) == 0 && agRect.W > 2 {
					emptyMsg := "no live terminals"
					if st.SidebarAttentionOnly {
						emptyMsg = "no agents need attention"
					}
					lb.drawText(agStart+2, agRect.W-2, emptyMsg, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
				}
				drawSidebarCollapseAtY(y)
			}

			// Vertical split divider with scroll cues (only in non-boxed compact fallback;
			// splitBoxes draws complete independent borders in flushSidebarRow).
			if !splitBoxes {
				ch := '│'
				stDiv := borderStyle
				if row == 1 && geom.SidebarWSHasAbove {
					ch, stDiv = '▲', scrollCueStyle
				} else if row == contentH-1 && geom.SidebarWSHasBelow {
					ch, stDiv = '▼', scrollCueStyle
				}
				lb.setRune(divCol, ch, stDiv)
			}
			flushSidebarRow(y)
		}
		return
	}

	// --- Case 2: Tabbed mode (Desktop: [SPACES][HERD][⋮] + bottom [«]; Mobile: borderless single-title header) ---
	if EffectiveSidebarPanelMode(st, geom.IsMobile) == "tabbed" {
		drawn := make([]bool, contentH)
		markDrawn := func(y int) {
			if idx := y - contentY; idx >= 0 && idx < len(drawn) {
				drawn[idx] = true
			}
		}

		segY := contentY
		tabStripBg := bg
		if headerAboveBox {
			tabStripBg = m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLowest)
		}
		lb.reset(area.W, " ", tcell.StyleDefault.Background(tabStripBg).Foreground(pal.Subtext0))
		if geom.IsMobile {
			// Mobile: bottom island bar acts as tabs; draw a clean single-title header.
			hdrCol := pal.Text
			if st.SidebarActiveTab == 0 {
				lb.drawText(colOff+1, maxInt(1, contentW-10), "SPACES", tcell.StyleDefault.Background(bg).Foreground(hdrCol).Bold(true))
				if !geom.NewWSRect.Empty() {
					drawHotkeyChipInto(&lb, geom.NewWSRect.X-area.X, HotkeyChip{Label: "+", HotkeyIdx: -1, Tone: ChipPrimaryTonal}, pal)
				}
			} else {
				lbl := fmt.Sprintf("HERD (%d)", geom.HerdTotalCount)
				if st.SidebarAttentionOnly {
					lbl = fmt.Sprintf("ATTN (%d)", geom.HerdTotalCount)
				}
				lb.drawText(colOff+1, maxInt(1, contentW-6), lbl, tcell.StyleDefault.Background(bg).Foreground(hdrCol).Bold(true))
			}
			drawSidebarMenuBtn()
			flushSidebarRow(segY)
			markDrawn(segY)
		} else {
			if !geom.SidebarTabSpacesRect.Empty() {
				segY = geom.SidebarTabSpacesRect.Y
			} else if !geom.SidebarTabHerdRect.Empty() {
				segY = geom.SidebarTabHerdRect.Y
			}

			segBg := m3SurfaceBg(pal, pal.PanelBg, pal.Surface)
			activeBg := m3SurfaceBg(pal, pal.Surface1, pal.SecondaryContainer)
			activeFg := pal.OnSecondaryContainer
			if activeFg == tcell.ColorDefault {
				activeFg = pal.Text
			}
			activeTabStyle := tcell.StyleDefault.Background(activeBg).Foreground(activeFg).Bold(true)
			if panelFocused {
				activeTabStyle = tcell.StyleDefault.Background(pal.Focus).Foreground(pal.FocusFg).Bold(true)
			}
			inactiveTabStyle := tcell.StyleDefault.Background(segBg).Foreground(pal.Subtext0)

			attnCount, attnStatus := st.AttentionSummary()
			drawSegCell := func(r layout.Rect, active bool, label string, badge string, badgeCol tcell.Color) {
				if r.Empty() {
					return
				}
				ts := inactiveTabStyle
				if active {
					ts = activeTabStyle
				}
				rx := r.X - area.X
				lb.fillRange(rx, r.W, " ", ts)
				fullTxt := label
				totalW := runewidth.StringWidth(fullTxt) + runewidth.StringWidth(badge)
				startX := rx + (r.W-totalW)/2
				if startX < rx {
					startX = rx
				}
				lb.drawText(startX, r.W-(startX-rx), fullTxt, ts)
				if badge != "" {
					bx := startX + runewidth.StringWidth(fullTxt)
					if bx+runewidth.StringWidth(badge) <= rx+r.W {
						bStyle := ts.Foreground(badgeCol).Bold(true)
						if active && panelFocused {
							bStyle = ts
						}
						lb.drawText(bx, rx+r.W-bx, badge, bStyle)
					}
				}
			}

			spName := "SPACES"
			if geom.SidebarTabSpacesRect.W < 7 {
				spName = "Spc"
			}
			hdName := "HERD"
			hdBadge := ""
			hdBadgeCol := pal.Red
			if attnCount > 0 {
				hdBadge = fmt.Sprintf(" •%d", attnCount)
				if attnStatus == "working" {
					hdBadgeCol = pal.Yellow
				} else if attnStatus == "done" {
					hdBadgeCol = pal.Green
				}
			} else if geom.HerdTotalCount > 0 && geom.SidebarTabHerdRect.W >= 10 {
				hdBadge = fmt.Sprintf(" (%d)", geom.HerdTotalCount)
				hdBadgeCol = pal.Overlay1
			}
			if geom.SidebarTabHerdRect.W < 5 {
				hdName = "Hrd"
				hdBadge = ""
			}

			drawSegCell(geom.SidebarTabSpacesRect, st.SidebarActiveTab == 0, spName, "", pal.Text)
			drawSegCell(geom.SidebarTabHerdRect, st.SidebarActiveTab == 1, hdName, hdBadge, hdBadgeCol)
			drawSidebarMenuBtn()
			flushSidebarRow(segY)
			markDrawn(segY)
		}

		// Dedicated M3 Filter Chips row for HERD tab when space permits
		if st.SidebarActiveTab == 1 && !geom.SidebarFilterRect.Empty() && geom.SidebarFilterRect.Y > segY {
			chipY := geom.SidebarFilterRect.Y
			lb.reset(area.W, " ", baseStyle)
			drawHerdBadges(bg)
			flushSidebarRow(chipY)
			markDrawn(chipY)
		}

		if st.SidebarActiveTab == 0 {
			for _, hit := range geom.SidebarSpaceVisibleRows {
				lb.reset(area.W, " ", baseStyle)
				drawSidebarSpaceRow(&lb, colOff, contentW, hit.Index, geom, st, cfg, pal, now)
				flushSidebarRow(hit.Rect.Y)
				markDrawn(hit.Rect.Y)
				if hit.Rect.H >= 2 && hit.Rect.Y+1 < contentY+contentH {
					lb.reset(area.W, " ", baseStyle)
					drawSidebarSpaceSubRow(&lb, colOff, contentW, hit.Index, geom, st, cfg, pal)
					flushSidebarRow(hit.Rect.Y + 1)
					markDrawn(hit.Rect.Y + 1)
				}
			}
		} else {
			for _, hit := range geom.SidebarVisibleRows {
				lb.reset(area.W, " ", baseStyle)
				drawSidebarLowerRow(&lb, colOff, contentW, hit.Index, geom, st, cfg, pal, now)
				flushSidebarRow(hit.Rect.Y)
				markDrawn(hit.Rect.Y)
				if hit.Rect.H >= 2 && hit.Rect.Y+1 < contentY+contentH {
					lb.reset(area.W, " ", baseStyle)
					drawSidebarLowerSubRow(&lb, colOff, contentW, hit.Index, geom, st, cfg, pal)
					flushSidebarRow(hit.Rect.Y + 1)
					markDrawn(hit.Rect.Y + 1)
				}
			}
			if len(geom.SidebarLowerRows) == 0 && !agRect.Empty() && agRect.H > 0 {
				emptyY := agFirstRowY
				if emptyY >= contentY+contentH {
					emptyY = segY + 1
				}
				if emptyY < contentY+contentH {
					lb.reset(area.W, " ", baseStyle)
					emptyMsg := "no live terminals"
					if st.SidebarAttentionOnly {
						emptyMsg = "no agents need attention"
					}
					lb.drawText(colOff+2, maxInt(1, contentW-2), emptyMsg, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
					flushSidebarRow(emptyY)
					markDrawn(emptyY)
				}
			}
		}

		if !geom.SidebarCloseRect.Empty() {
			cy := geom.SidebarCloseRect.Y
			lb.reset(area.W, " ", baseStyle)
			drawSidebarCollapseAtY(cy)
			flushSidebarRow(cy)
			markDrawn(cy)
		}

		for i, ok := range drawn {
			if !ok {
				lb.reset(area.W, " ", baseStyle)
				flushSidebarRow(contentY + i)
			}
		}
		return
	}

	// --- Case 3: Classic vertical split (Left, Right, or Mobile): SPACES top box + HERD bottom box ---
	drawnRows := make([]bool, contentH)
	markRow := func(y int) {
		if idx := y - contentY; idx >= 0 && idx < len(drawnRows) {
			drawnRows[idx] = true
		}
	}
	if splitBoxes {
		// Preserve the complete bottom border of SPACES (╰───╯) and top border of HERD (╭───╮).
		markRow(geom.SidebarWSBoxRect.Y + geom.SidebarWSBoxRect.H - 1)
		markRow(geom.SidebarAgentBoxRect.Y)
	}

	// Workspaces header
	if wsRect.H > 0 {
		hdrBg := bg
		hdrX := colOff + 1
		hdrMax := contentW - 5
		if splitHeadersAbove {
			hdrBg = m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLowest)
			hdrX = 1
			hdrMax = area.W - 5
		}
		lb.reset(area.W, " ", tcell.StyleDefault.Background(hdrBg).Foreground(pal.Text))
		hdrCol := pal.Overlay1
		if panelFocused && st.NavigateSection == 0 {
			hdrCol = pal.Focus
		}
		rightCtrlX := -1
		if !geom.SidebarZoomRect.Empty() {
			rightCtrlX = geom.SidebarZoomRect.X
		} else if !geom.SidebarMenuRect.Empty() {
			rightCtrlX = geom.SidebarMenuRect.X
		}
		if rightCtrlX >= 0 {
			if splitHeadersAbove {
				hdrMax = (rightCtrlX - (area.X + hdrX)) - 1
			} else {
				hdrMax = (rightCtrlX - contentX) - 2
			}
		}
		if hdrMax > 0 {
			lb.drawText(hdrX, hdrMax, "SPACES", tcell.StyleDefault.Background(hdrBg).Foreground(hdrCol).Bold(true))
		}
		drawSidebarMenuBtn()
		flushSidebarRow(wsRect.Y)
		markRow(wsRect.Y)
	}

	// Workspaces & expanded tab accordion rows (2-line tiles when RowDensity == comfortable)
	for _, hit := range geom.SidebarSpaceVisibleRows {
		lb.reset(area.W, " ", baseStyle)
		drawSidebarSpaceRow(&lb, colOff, contentW, hit.Index, geom, st, cfg, pal, now)
		flushSidebarRow(hit.Rect.Y)
		markRow(hit.Rect.Y)
		if hit.Rect.H >= 2 && hit.Rect.Y+1 < wsRect.Y+wsRect.H {
			lb.reset(area.W, " ", baseStyle)
			drawSidebarSpaceSubRow(&lb, colOff, contentW, hit.Index, geom, st, cfg, pal)
			flushSidebarRow(hit.Rect.Y + 1)
			markRow(hit.Rect.Y + 1)
		}
	}

	// Section header between SPACES and HERD (unboxed flush strip above HERD box on desktop split).
	div := geom.SidebarDividerRect
	if !div.Empty() {
		divBg := bg
		lblX := colOff + 1
		badgeStart := contentW
		if splitHeadersAbove {
			divBg = m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLowest)
			lblX = 1
			badgeStart = area.W - 2
		}
		lb.reset(area.W, " ", tcell.StyleDefault.Background(divBg).Foreground(pal.Text))

		hasBadge := false
		if !geom.SidebarGroupRect.Empty() {
			hasBadge = true
			if splitHeadersAbove {
				badgeStart = (geom.SidebarGroupRect.X - (area.X + lblX)) - 1
			} else {
				badgeStart = (geom.SidebarGroupRect.X - contentX) - 1
			}
		} else if !geom.SidebarSortRect.Empty() {
			hasBadge = true
			if splitHeadersAbove {
				badgeStart = (geom.SidebarSortRect.X - (area.X + lblX)) - 1
			} else {
				badgeStart = (geom.SidebarSortRect.X - contentX) - 1
			}
		} else if !geom.SidebarFilterRect.Empty() {
			hasBadge = true
			if splitHeadersAbove {
				badgeStart = (geom.SidebarFilterRect.X - (area.X + lblX)) - 1
			} else {
				badgeStart = (geom.SidebarFilterRect.X - contentX) - 1
			}
		}

		lblPrefix := "HERD"
		if st.SidebarAttentionOnly {
			lblPrefix = "ATTN"
		}
		label := fmt.Sprintf("%s (%d)", lblPrefix, geom.HerdTotalCount)
		lblMax := badgeStart - 1
		if splitHeadersAbove {
			lblMax = badgeStart
		}
		if lblMax < 1 && !hasBadge {
			lblMax = div.W - 1
		}
		hdrCol := pal.Overlay1
		if panelFocused && st.NavigateSection == 1 {
			hdrCol = pal.Focus
		}
		if lblMax > 0 {
			lb.drawText(lblX, lblMax, label, tcell.StyleDefault.Background(divBg).Foreground(hdrCol).Bold(true))
		}
		drawHerdBadges(divBg)
		flushSidebarRow(div.Y)
		markRow(div.Y)
	}

	// Lower HERD rows (2-line tiles when RowDensity == comfortable)
	for _, hit := range geom.SidebarVisibleRows {
		lb.reset(area.W, " ", baseStyle)
		drawSidebarLowerRow(&lb, colOff, contentW, hit.Index, geom, st, cfg, pal, now)
		flushSidebarRow(hit.Rect.Y)
		markRow(hit.Rect.Y)
		if hit.Rect.H >= 2 && hit.Rect.Y+1 < agRect.Y+agRect.H {
			lb.reset(area.W, " ", baseStyle)
			drawSidebarLowerSubRow(&lb, colOff, contentW, hit.Index, geom, st, cfg, pal)
			flushSidebarRow(hit.Rect.Y + 1)
			markRow(hit.Rect.Y + 1)
		}
	}

	if len(geom.SidebarLowerRows) == 0 && !agRect.Empty() && agRect.H > 0 {
		emptyY := agFirstRowY
		if emptyY >= agRect.Y+agRect.H {
			emptyY = agRect.Y
		}
		lb.reset(area.W, " ", baseStyle)
		emptyMsg := "no live terminals"
		if st.SidebarAttentionOnly {
			emptyMsg = "no agents need attention"
		}
		lb.drawText(colOff+2, maxInt(1, agRect.W-2), emptyMsg, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		flushSidebarRow(emptyY)
		markRow(emptyY)
	}

	if !geom.SidebarCloseRect.Empty() {
		cy := geom.SidebarCloseRect.Y
		lb.reset(area.W, " ", baseStyle)
		drawSidebarCollapseAtY(cy)
		flushSidebarRow(cy)
		markRow(cy)
	}

	for i, drawn := range drawnRows {
		if drawn {
			continue
		}
		lb.reset(area.W, " ", baseStyle)
		flushSidebarRow(contentY + i)
	}
}

func drawSidebarSpaceRow(
	lb *lineBuf,
	startCol, width, spaceRowIdx int,
	geom ViewGeometry,
	st *state.AppState,
	cfg config.Config,
	pal config.Palette,
	now time.Time,
) {
	if width <= 0 || spaceRowIdx < 0 || spaceRowIdx >= len(geom.SidebarSpaceRows) {
		return
	}
	sr := geom.SidebarSpaceRows[spaceRowIdx]
	switch sr.Kind {
	case state.SidebarSpaceRowMachineHeader:
		drawSidebarMachineHeaderRow(lb, startCol, width, spaceRowIdx, sr, geom, st, cfg, pal)
	case state.SidebarSpaceRowSectionHeader:
		drawSidebarSectionHeaderRow(lb, startCol, width, spaceRowIdx, sr, geom, st, cfg, pal)
	case state.SidebarSpaceRowTab:
		drawSidebarTabRow(lb, startCol, width, spaceRowIdx, sr, st, cfg, pal, now, geom.IsMobile)
	default:
		drawSidebarWorkspaceRow(lb, startCol, width, spaceRowIdx, sr, st, cfg, pal, now, geom.IsMobile)
	}
}

func drawSidebarSectionHeaderRow(
	lb *lineBuf,
	startCol, width, spaceRowIdx int,
	sr state.SidebarSpaceRow,
	geom ViewGeometry,
	st *state.AppState,
	cfg config.Config,
	pal config.Palette,
) {
	endCol := startCol + width
	gKey := sr.HeaderKey()
	isNavSelected := st.Mode == state.ModeNavigate && st.NavigateSection == 0 && st.SelectedSpaceHeaderKey == gKey
	rowBg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	rowFg := pal.Subtext0
	if isNavSelected {
		rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHigh)
		rowFg = pal.Text
	} else if !sr.Collapsed {
		rowFg = pal.Text
	} else if EffectiveListRowStep(cfg, geom.IsMobile) == 1 && spaceRowIdx%2 == 1 && pal.AltRowBg != tcell.ColorDefault {
		rowBg = pal.AltRowBg
	}
	rowStyle := tcell.StyleDefault.Background(rowBg).Foreground(rowFg)
	lb.fillRange(startCol, width, " ", rowStyle)
	if isNavSelected && startCol < endCol {
		drawActiveBarInto(lb, startCol, pal.Focus)
	}
	col := startCol + 1
	if width >= 10 {
		col = startCol + 2
	}
	if sr.IsWorktreeClusterHeader && sr.Grouped && col+2 < endCol-4 {
		col += 2
	}
	chevron := '▾'
	if sr.Collapsed {
		chevron = '▸'
	}
	chevCol := pal.Overlay1
	if isNavSelected {
		chevCol = pal.Focus
	} else if !sr.Collapsed {
		chevCol = pal.Subtext0
	}
	if col < endCol {
		lb.setRune(col, chevron, tcell.StyleDefault.Background(rowBg).Foreground(chevCol))
	}
	col += 2

	hdrCol := rowFg
	switch {
	case sr.IsPinned && col < endCol:
		lb.setRune(col, '★', tcell.StyleDefault.Background(rowBg).Foreground(pal.Yellow))
		col += 2
		if !isNavSelected {
			hdrCol = pal.Yellow
		}
	case sr.IsWorktreeClusterHeader && col < endCol:
		lb.setRune(col, '⎇', tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent))
		col += 2
		if !isNavSelected {
			hdrCol = pal.Subtext0
		}
	default:
		if !isNavSelected {
			hdrCol = pal.Overlay1
		}
	}
	hdrText := fmt.Sprintf("%s (%d)", sr.SectionTitle, sr.SectionCount)
	hdrStyle := tcell.StyleDefault.Background(rowBg).Foreground(hdrCol)
	if isNavSelected || !sr.Collapsed {
		hdrStyle = hdrStyle.Bold(true)
	}
	if endCol-col-1 > 0 {
		lb.drawText(col, endCol-col-1, hdrText, hdrStyle)
	}
}

func drawSidebarMachineHeaderRow(
	lb *lineBuf,
	startCol, width, spaceRowIdx int,
	sr state.SidebarSpaceRow,
	geom ViewGeometry,
	st *state.AppState,
	cfg config.Config,
	pal config.Palette,
) {
	endCol := startCol + width
	gKey := state.SpaceMachineGroupKey(sr.Machine)
	isNavSelected := st.Mode == state.ModeNavigate && st.NavigateSection == 0 && st.SelectedSpaceHeaderKey == gKey
	rowBg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	rowFg := pal.Subtext0
	if isNavSelected {
		rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHigh)
		rowFg = pal.Text
	} else if !sr.Collapsed {
		rowFg = pal.Text
	} else if EffectiveListRowStep(cfg, geom.IsMobile) == 1 && spaceRowIdx%2 == 1 && pal.AltRowBg != tcell.ColorDefault {
		rowBg = pal.AltRowBg
	}
	rowStyle := tcell.StyleDefault.Background(rowBg).Foreground(rowFg)
	lb.fillRange(startCol, width, " ", rowStyle)
	if isNavSelected && startCol < endCol {
		drawActiveBarInto(lb, startCol, pal.Focus)
	}
	col := startCol + 1
	if width >= 10 {
		col = startCol + 2
	}
	chevron := '▾'
	if sr.Collapsed {
		chevron = '▸'
	}
	chevCol := pal.Overlay1
	if isNavSelected {
		chevCol = pal.Focus
	} else if !sr.Collapsed {
		chevCol = pal.Subtext0
	}
	if col < endCol {
		lb.setRune(col, chevron, tcell.StyleDefault.Background(rowBg).Foreground(chevCol))
	}
	col += 2

	// Live machine connection status dot (● green connected, ◐ yellow connecting, ○ red disconnected).
	dot := '●'
	dotCol := pal.Green
	switch sr.MachineState {
	case "connecting":
		dot, dotCol = '◐', pal.Yellow
	case "disconnected":
		dot, dotCol = '○', pal.Red
	}
	if col < endCol {
		lb.setRune(col, dot, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
		col += 2
	}

	title := sr.MachineTitle
	if title == "" {
		if sr.Machine == "" {
			title = "LOCAL"
		} else {
			title = state.MaskTargetIP(sr.Machine)
		}
	}
	hdrText := fmt.Sprintf("%s (%d)", title, sr.MachineCount)
	hdrCol := rowFg
	if sr.Machine != "" && !isNavSelected {
		hdrCol = pal.Mauve
	}
	hdrStyle := tcell.StyleDefault.Background(rowBg).Foreground(hdrCol)
	if isNavSelected || !sr.Collapsed {
		hdrStyle = hdrStyle.Bold(true)
	}
	if endCol-col-1 > 0 {
		lb.drawText(col, endCol-col-1, hdrText, hdrStyle)
	}
}

func drawSidebarSpaceSubRow(
	lb *lineBuf,
	startCol, width, spaceRowIdx int,
	geom ViewGeometry,
	st *state.AppState,
	cfg config.Config,
	pal config.Palette,
) {
	if width <= 4 || spaceRowIdx < 0 || spaceRowIdx >= len(geom.SidebarSpaceRows) {
		return
	}
	sr := geom.SidebarSpaceRows[spaceRowIdx]
	baseBg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	if sr.Kind != state.SidebarSpaceRowWorkspace || sr.WorkspaceIdx < 0 || sr.WorkspaceIdx >= len(st.Workspaces) {
		lb.fillRange(startCol, width, " ", tcell.StyleDefault.Background(baseBg).Foreground(pal.Subtext0))
		return
	}
	ws := st.Workspaces[sr.WorkspaceIdx]
	isActive := sr.WorkspaceIdx == st.ActiveWorkspace
	isSelected := st.Mode == state.ModeNavigate && st.NavigateSection == 0 && st.SelectedSpaceHeaderKey == "" && sr.WorkspaceIdx == st.SelectedWorkspace && st.SelectedSpaceTab < 0
	rowBg := baseBg
	if isSelected {
		rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHigh)
	} else if isActive {
		rowBg = m3SurfaceBg(pal, pal.ActiveRowBg, pal.Surface)
	}
	lb.fillRange(startCol, width, " ", tcell.StyleDefault.Background(rowBg).Foreground(pal.Subtext0))
	if isSelected {
		drawActiveBarInto(lb, startCol, pal.Focus)
	} else if isActive {
		drawActiveBarInto(lb, startCol, pal.Accent)
	}

	var parts []string
	if st.WorkspaceGit != nil {
		if g, ok := st.WorkspaceGit[ws.ID]; ok && g.IsRepo && g.Branch != "" {
			br := g.Branch
			if g.DirtyCount > 0 {
				br += fmt.Sprintf(" ±%d", g.DirtyCount)
			}
			if g.Ahead > 0 {
				br += fmt.Sprintf(" ↑%d", g.Ahead)
			}
			parts = append(parts, br)
		}
	}
	if ws.Machine != "" && (sr.IsPinned || !sr.Grouped) {
		_, compactM := st.MachineLabels(ws.Machine)
		parts = append(parts, "@"+compactM)
	} else if ws.Cwd != "" {
		parts = append(parts, ws.Cwd)
	}
	sub := strings.Join(parts, " · ")
	subOff := 4
	if sr.Grouped && width >= 12 {
		subOff = 6
	}
	if sr.IsWorktreeClusterChild && width >= 14 {
		subOff++
	}
	if sub != "" && width > subOff+1 {
		lb.drawText(startCol+subOff, width-subOff-1, sub, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
	}
}

// sidebarSpacePrefixCols returns the columns for the chevron, optional 1..9 workspace index
// (-1 when omitted), and status/working indicator dot in a SPACES workspace root row.
// Both drawSidebarWorkspaceRow and drawSidebarTabRow use it so expanded child tab indicators
// stay vertically aligned with their parent workspace across all sidebar widths and grouping modes.
func sidebarSpacePrefixCols(startCol, width int, grouped bool) (chevronCol, indexCol, statusCol int) {
	col := startCol
	endCol := startCol + width
	if width >= 10 {
		col += 2
	} else {
		col++
	}
	if grouped && col+2 < endCol-4 {
		col += 2
	}
	chevronCol = col
	col += 2 // chevron slot
	indexCol = -1
	if width >= 22 && col+2 <= endCol {
		indexCol = col
		col += 2 // 1..9 workspace index slot
	}
	statusCol = col
	return chevronCol, indexCol, statusCol
}

func drawSidebarWorkspaceRow(
	lb *lineBuf,
	startCol, width, spaceRowIdx int,
	sr state.SidebarSpaceRow,
	st *state.AppState,
	cfg config.Config,
	pal config.Palette,
	now time.Time,
	isMobile bool,
) {
	idx := sr.WorkspaceIdx
	if width <= 0 || idx < 0 || idx >= len(st.Workspaces) {
		return
	}
	ws := st.Workspaces[idx]
	isActive := idx == st.ActiveWorkspace
	isSelected := st.Mode == state.ModeNavigate && st.NavigateSection == 0 && st.SelectedSpaceHeaderKey == "" && idx == st.SelectedWorkspace && st.SelectedSpaceTab < 0

	rowBg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	rowFg := pal.Subtext0
	if isSelected {
		rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHigh)
		rowFg = pal.Text
	} else if isActive {
		rowBg = m3SurfaceBg(pal, pal.ActiveRowBg, pal.Surface)
		rowFg = pal.Text
	} else if EffectiveListRowStep(cfg, isMobile) == 1 && spaceRowIdx%2 == 1 && pal.AltRowBg != tcell.ColorDefault {
		rowBg = pal.AltRowBg
	}
	rowStyle := tcell.StyleDefault.Background(rowBg).Foreground(rowFg)
	lb.fillRange(startCol, width, " ", rowStyle)

	endCol := startCol + width
	if isSelected && startCol < endCol {
		drawActiveBarInto(lb, startCol, pal.Focus)
	} else if isActive && startCol < endCol {
		drawActiveBarInto(lb, startCol, pal.Accent)
	}
	chevronCol, indexCol, col := sidebarSpacePrefixCols(startCol, width, sr.Grouped)
	if sr.IsWorktreeClusterChild && width >= 12 {
		linkCol := chevronCol
		if linkCol > startCol+1 {
			lb.setRune(linkCol-1, '↳', tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
		}
		// Keep indentation ultra-compact (1 cell) so narrow 24-28 col sidebars stay legible.
		if chevronCol+1 < endCol-4 {
			chevronCol++
			if indexCol >= 0 {
				indexCol++
			}
			col++
		}
	}
	if sr.HasTabs && chevronCol < endCol {
		chev := '▸'
		if sr.Expanded {
			chev = '▾'
		}
		chevCol := pal.Overlay1
		if isSelected {
			chevCol = pal.Focus
		} else if sr.Expanded || isActive {
			chevCol = pal.Subtext0
		}
		lb.setRune(chevronCol, chev, tcell.StyleDefault.Background(rowBg).Foreground(chevCol))
	}
	if indexCol >= 0 && sr.VisualIndex >= 1 && sr.VisualIndex <= 9 {
		lb.drawText(indexCol, 2, fmt.Sprintf("%d", sr.VisualIndex), tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay0))
	}

	wsStatus, unseen := st.WorkspaceStatus(ws)
	wsPendingResume := st.WorkspaceHasPendingResume(ws)
	dot, dotCol := StatusDotForWordAt(wsStatus, unseen, cfg.StatusIndicators, cfg.AnimateSpinner, pal, now)
	if wsStatus == "" && wsPendingResume {
		dot, dotCol = '↻', pal.Yellow
	}
	if col < endCol {
		lb.setRune(col, dot, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
	}
	col += 2

	isWorktree, _ := st.WorkspaceWorktreeMeta(ws)
	if isWorktree && col+2 < endCol {
		wtCol := pal.Overlay1
		if isActive || isSelected {
			wtCol = pal.Accent
		}
		lb.setRune(col, '⎇', tcell.StyleDefault.Background(rowBg).Foreground(wtCol))
		col += 2
	}

	suffix := ""
	sufPendingResume := false
	if ws.Machine != "" && (sr.IsPinned || !sr.Grouped) {
		_, compactM := st.MachineLabels(ws.Machine)
		suffix = "@" + compactM
	} else if len(ws.Tabs) > 1 {
		suffix = fmt.Sprintf("%dt", len(ws.Tabs))
	}
	if wsPendingResume && wsStatus != "" {
		if suffix != "" {
			suffix = "↻ " + suffix
		} else {
			suffix = "↻"
		}
		sufPendingResume = true
	}
	sw := runewidth.StringWidth(suffix)

	// Right-aligned trailing `⋮` overflow action (mobile all rows; desktop selected row),
	// then suffix (@machine or Nt), then optional compact git hint.
	rightEdge := endCol - 1
	if (isMobile && width >= 16) || (!isMobile && isSelected && width >= 22) {
		lb.drawText(endCol-3, 3, " ⋮ ", tcell.StyleDefault.Background(rowBg).Foreground(pal.Subtext0))
		rightEdge = endCol - 3
	}
	if sw > 0 && rightEdge-sw >= col {
		sufCol := pal.Overlay0
		if sufPendingResume {
			sufCol = pal.Yellow
		} else if ws.Machine != "" && (sr.IsPinned || !sr.Grouped) {
			sufCol = pal.Mauve
		}
		lb.drawText(rightEdge-sw, sw, suffix, tcell.StyleDefault.Background(rowBg).Foreground(sufCol))
		rightEdge -= sw + 1
	}
	if wsQ := st.WorkspaceQueuedCount(ws); wsQ > 0 {
		qBadge := fmt.Sprintf("[✉ %d]", wsQ)
		qw := runewidth.StringWidth(qBadge)
		if qw > 0 && rightEdge-qw >= col+4 {
			lb.drawText(rightEdge-qw, qw, qBadge, tcell.StyleDefault.Background(rowBg).Foreground(pal.Yellow).Bold(true))
			rightEdge -= qw + 1
		}
	}

	if st.WorkspaceGit != nil {
		if g, ok := st.WorkspaceGit[ws.ID]; ok && g.IsRepo {
			minNameW := minInt(runewidth.StringWidth(ws.Name), 8)
			if minNameW < 4 {
				minNameW = 4
			}
			spare := (rightEdge - col) - minNameW - 1
			if spare >= 2 {
				dirtyStr := ""
				if g.DirtyCount > 0 {
					dirtyStr = fmt.Sprintf("±%d", g.DirtyCount)
				}
				abStr := ""
				if g.Ahead > 0 {
					abStr += fmt.Sprintf("↑%d", g.Ahead)
				}
				if g.Behind > 0 {
					abStr += fmt.Sprintf("↓%d", g.Behind)
				}
				shortBr := g.Branch
				if runewidth.StringWidth(shortBr) > 10 {
					shortBr = truncateRunewidth(shortBr, 10)
				}

				dw := runewidth.StringWidth(dirtyStr)
				abw := runewidth.StringWidth(abStr)
				bw := runewidth.StringWidth(shortBr)

				// Choose the richest git hint that fits comfortably without crowding ws.Name.
				fullW := bw
				if dw > 0 {
					if fullW > 0 {
						fullW++
					}
					fullW += dw
				}
				if abw > 0 && fullW+1+abw <= spare {
					fullW += 1 + abw
				} else {
					abStr, abw = "", 0
				}

				switch {
				case fullW > 0 && fullW <= spare && bw > 0:
					x := rightEdge - fullW
					lb.drawText(x, bw, shortBr, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
					x += bw
					if dw > 0 {
						x++
						lb.drawText(x, dw, dirtyStr, tcell.StyleDefault.Background(rowBg).Foreground(pal.Yellow).Bold(true))
						x += dw
					}
					if abw > 0 {
						x++
						abCol := pal.Green
						if g.Ahead == 0 && g.Behind > 0 {
							abCol = pal.Red
						}
						lb.drawText(x, abw, abStr, tcell.StyleDefault.Background(rowBg).Foreground(abCol))
					}
					rightEdge -= fullW + 1
				case dw > 0 && dw <= spare:
					x := rightEdge - dw
					lb.drawText(x, dw, dirtyStr, tcell.StyleDefault.Background(rowBg).Foreground(pal.Yellow).Bold(true))
					rightEdge -= dw + 1
				}
			}
		}
	}

	avail := rightEdge - col
	if avail > 0 {
		nameStyle := rowStyle
		if isActive || isSelected {
			nameStyle = nameStyle.Bold(true)
		}
		lb.drawText(col, avail, state.MaskTargetIP(ws.Name), nameStyle)
	}
}

func drawSidebarTabRow(
	lb *lineBuf,
	startCol, width, spaceRowIdx int,
	sr state.SidebarSpaceRow,
	st *state.AppState,
	cfg config.Config,
	pal config.Palette,
	now time.Time,
	isMobile bool,
) {
	if width <= 0 || sr.WorkspaceIdx < 0 || sr.WorkspaceIdx >= len(st.Workspaces) {
		return
	}
	ws := st.Workspaces[sr.WorkspaceIdx]
	if sr.TabIdx < 0 || sr.TabIdx >= len(ws.Tabs) {
		return
	}
	tab := ws.Tabs[sr.TabIdx]
	isActive := sr.WorkspaceIdx == st.ActiveWorkspace && sr.TabIdx == ws.ActiveTab
	isSelected := st.Mode == state.ModeNavigate && st.NavigateSection == 0 && st.SelectedSpaceHeaderKey == "" && sr.WorkspaceIdx == st.SelectedWorkspace && sr.TabIdx == st.SelectedSpaceTab

	rowBg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	rowFg := pal.Subtext0
	if isSelected {
		rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHigh)
		rowFg = pal.Text
	} else if isActive {
		rowBg = m3SurfaceBg(pal, pal.ActiveRowBg, pal.Surface)
		rowFg = pal.Text
	} else if EffectiveListRowStep(cfg, isMobile) == 1 && spaceRowIdx%2 == 1 && pal.AltRowBg != tcell.ColorDefault {
		rowBg = pal.AltRowBg
	}
	rowStyle := tcell.StyleDefault.Background(rowBg).Foreground(rowFg)
	lb.fillRange(startCol, width, " ", rowStyle)

	endCol := startCol + width
	if isSelected && startCol < endCol {
		drawActiveBarInto(lb, startCol, pal.Focus)
	} else if isActive && startCol < endCol {
		drawActiveBarInto(lb, startCol, pal.Accent)
	}

	// Align the tab's working/status indicator vertically with its parent workspace root entry.
	_, _, col := sidebarSpacePrefixCols(startCol, width, sr.Grouped)
	if sr.IsWorktreeClusterChild && width >= 12 && col+1 < endCol-4 {
		col++
	}

	tabStatus, unseen := st.TabStatus(tab)
	tabPendingResume := st.TabHasPendingResume(tab)
	dot, dotCol := StatusDotForWordAt(tabStatus, unseen, cfg.StatusIndicators, cfg.AnimateSpinner, pal, now)
	if tabStatus == "" && tabPendingResume {
		dot, dotCol = '↻', pal.Yellow
	}
	if col < endCol {
		lb.setRune(col, dot, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
		col += 2
	}

	iconStyle := programs.IconStyle(cfg.IconStyle)
	_, _, prog := st.TabLeadPane(tab)
	if icon := prog.Icon(iconStyle); icon != 0 && col+2 < endCol {
		ic := prog.Color
		if ic == tcell.ColorDefault {
			ic = pal.Overlay1
		}
		lb.setRune(col, icon, tcell.StyleDefault.Background(rowBg).Foreground(ic))
		col += 2
	}

	rightEdge := endCol - 1
	tag := ""
	tagColor := pal.Overlay0
	if tab.Zoomed {
		tag = "[Z]"
	} else if tab.Layout != nil && tab.Layout.PaneCount() > 1 {
		tag = fmt.Sprintf("%dp", tab.Layout.PaneCount())
	}
	if tabPendingResume && tabStatus != "" {
		if tag != "" {
			tag = "↻ " + tag
		} else {
			tag = "↻"
		}
		tagColor = pal.Yellow
	}
	if tw := runewidth.StringWidth(tag); tw > 0 && rightEdge-tw >= col+3 {
		lb.drawText(rightEdge-tw, tw, tag, tcell.StyleDefault.Background(rowBg).Foreground(tagColor))
		rightEdge -= tw + 1
	}
	if tabQ := st.TabQueuedCount(tab); tabQ > 0 {
		qBadge := fmt.Sprintf("[✉ %d]", tabQ)
		qw := runewidth.StringWidth(qBadge)
		if qw > 0 && rightEdge-qw >= col+3 {
			lb.drawText(rightEdge-qw, qw, qBadge, tcell.StyleDefault.Background(rowBg).Foreground(pal.Yellow).Bold(true))
			rightEdge -= qw + 1
		}
	}

	avail := rightEdge - col
	if avail > 0 {
		nameStyle := rowStyle
		if isActive || isSelected || tabStatus == "blocked" || unseen {
			nameStyle = nameStyle.Bold(true)
		}
		lb.drawText(col, avail, st.TabDisplayName(tab), nameStyle)
	}
}

// sidebarHerdIsGrouped reports whether the HERD list currently renders under collapsible group headers.
func sidebarHerdIsGrouped(rows []state.SidebarRow) bool {
	for _, r := range rows {
		if r.Kind == state.SidebarRowGroupHeader {
			return true
		}
	}
	return false
}

// sidebarHerdTotalCount returns the total number of HERD entries across all groups,
// regardless of whether any groups are currently collapsed.
func sidebarHerdTotalCount(rows []state.SidebarRow, entries []state.AgentEntry) int {
	total := 0
	hasGroups := false
	for _, r := range rows {
		if r.Kind == state.SidebarRowGroupHeader {
			hasGroups = true
			total += r.GroupCount
		}
	}
	if hasGroups {
		return total
	}
	return len(entries)
}

// sidebarHerdHasPinnedGroup reports whether the HERD list renders a dedicated `★ PINNED`
// section header, in which case per-row `★` badges are redundant and omitted for clean alignment.
func sidebarHerdHasPinnedGroup(rows []state.SidebarRow) bool {
	for _, r := range rows {
		if r.Kind == state.SidebarRowGroupHeader && r.GroupKey == "pinned" {
			return true
		}
	}
	return false
}

// SidebarHerdPinRange returns the relative horizontal offset and width of the clickable icon cluster
// (`[★ ][● ][✦ ]`) on a HERD entry row so clicking/tapping the icon toggles pin state.
func SidebarHerdPinRange(entry state.AgentEntry, iconStyle programs.IconStyle, width int, grouped, hasPinnedGroup bool) (relStart, pinW int) {
	if width <= 2 {
		return 0, 0
	}
	col := 1
	if width >= 10 {
		col = 2
	}
	if grouped && col+2 < width-4 {
		col += 2
	}
	if entry.IsSubAgent && entry.TreePrefix != "" {
		pw := runewidth.StringWidth(entry.TreePrefix)
		if col+pw < width-4 {
			col += pw
		}
	}
	relStart = col
	if entry.Pinned && !hasPinnedGroup && col+2 < width {
		col += 2
	}
	if col < width {
		col += 2
	}
	if icon := entry.Program.Icon(iconStyle); icon != 0 && col+2 < width {
		col += 2
	}
	pinW = col - relStart
	if relStart+pinW > width {
		pinW = width - relStart
	}
	if pinW < 0 {
		return 0, 0
	}
	return relStart, pinW
}

// SidebarHerdInboxRange returns the relative horizontal offset and width of the clickable "[✉ N]"
// queued-message badge on a HERD terminal row when the terminal has queued inbound messages.
func SidebarHerdInboxRange(st *state.AppState, entry state.AgentEntry, iconStyle programs.IconStyle, width int, grouped, hasPinnedGroup, isMobile, isNavSelected bool, now time.Time) (relStart, badgeW int) {
	if st == nil || width <= 8 || entry.TerminalAddr == "" {
		return 0, 0
	}
	qCount := st.TerminalQueuedCount(entry.TerminalAddr)
	if qCount <= 0 {
		return 0, 0
	}
	pinOff, pinW := SidebarHerdPinRange(entry, iconStyle, width, grouped, hasPinnedGroup)
	minLeft := pinOff + pinW + 2
	trailReserve := 0
	if (isMobile && width >= 16) || (!isMobile && (isNavSelected || entry.Active) && width >= 20) {
		trailReserve = 3
	}
	contentEnd := width - trailReserve
	statusTag := herdEntryStatusTag(entry, width, now)
	tw := runewidth.StringWidth(statusTag)
	rightEnd := contentEnd - 1
	if tw > 0 {
		rightEnd -= tw + 1
	}
	qBadge := fmt.Sprintf("[✉ %d]", qCount)
	qw := runewidth.StringWidth(qBadge)
	if qw <= 0 || rightEnd-qw <= minLeft {
		return 0, 0
	}
	return rightEnd - qw, qw
}

func herdEntryStatusTag(entry state.AgentEntry, width int, now time.Time) string {
	statusTag := formatShelfTag(entry, now)
	if statusTag == "" {
		if entry.PendingResume != nil {
			if width >= 26 {
				statusTag = "↻ resume"
			} else {
				statusTag = "↻"
			}
		} else if entry.Progress != nil && entry.Status == "working" {
			statusTag = fmt.Sprintf("%d%%", *entry.Progress)
		} else if entry.StatusMs > 0 {
			elapsed := now.Sub(unixMilliSafe(entry.StatusMs))
			statusTag = formatRelativeAge(elapsed)
		}
	}
	return statusTag
}

func drawSidebarLowerRow(
	lb *lineBuf,
	startCol, width, rowIdx int,
	geom ViewGeometry,
	st *state.AppState,
	cfg config.Config,
	pal config.Palette,
	now time.Time,
) {
	if width <= 0 || rowIdx < 0 || rowIdx >= len(geom.SidebarLowerRows) {
		return
	}
	row := geom.SidebarLowerRows[rowIdx]
	isNavSelected := st.Mode == state.ModeNavigate && st.NavigateSection == 1 && rowIdx == st.SelectedAgentRow
	iconStyle := programs.IconStyle(cfg.IconStyle)
	endCol := startCol + width

	if row.Kind == state.SidebarRowGroupHeader {
		rowBg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
		rowFg := pal.Subtext0
		if isNavSelected {
			rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHigh)
			rowFg = pal.Text
		} else if !row.Collapsed {
			rowFg = pal.Text
		} else if EffectiveListRowStep(cfg, geom.IsMobile) == 1 && rowIdx%2 == 1 && pal.AltRowBg != tcell.ColorDefault {
			rowBg = pal.AltRowBg
		}
		rowStyle := tcell.StyleDefault.Background(rowBg).Foreground(rowFg)
		lb.fillRange(startCol, width, " ", rowStyle)
		if isNavSelected && startCol < endCol {
			drawActiveBarInto(lb, startCol, pal.Focus)
		}
		col := startCol + 1
		if width >= 10 {
			col = startCol + 2
		}
		chevron := '▾'
		if row.Collapsed {
			chevron = '▸'
		}
		chevCol := pal.Overlay1
		if isNavSelected {
			chevCol = pal.Focus
		} else if !row.Collapsed {
			chevCol = pal.Subtext0
		}
		if col < endCol {
			lb.setRune(col, chevron, tcell.StyleDefault.Background(rowBg).Foreground(chevCol))
		}
		col += 2
		if row.HasProgram {
			if icon := row.GroupProgram.Icon(iconStyle); icon != 0 && col+2 < endCol {
				ic := row.GroupProgram.Color
				if ic == tcell.ColorDefault {
					ic = pal.Accent
				}
				lb.setRune(col, icon, tcell.StyleDefault.Background(rowBg).Foreground(ic))
				col += 2
			}
		}
		hdrText := fmt.Sprintf("%s (%d)", row.GroupTitle, row.GroupCount)
		hdrStyle := rowStyle
		if isNavSelected || !row.Collapsed {
			hdrStyle = hdrStyle.Bold(true)
		}
		if endCol-col-1 > 0 {
			lb.drawText(col, endCol-col-1, hdrText, hdrStyle)
		}
		return
	}

	entry := row.Entry
	rowBg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	rowFg := pal.Subtext0
	if isNavSelected {
		rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHigh)
		rowFg = pal.Text
	} else if entry.Active {
		rowBg = m3SurfaceBg(pal, pal.ActiveRowBg, pal.Surface)
		rowFg = pal.Text
	} else if EffectiveListRowStep(cfg, geom.IsMobile) == 1 && rowIdx%2 == 1 && pal.AltRowBg != tcell.ColorDefault {
		rowBg = pal.AltRowBg
	}
	rowStyle := tcell.StyleDefault.Background(rowBg).Foreground(rowFg)
	lb.fillRange(startCol, width, " ", rowStyle)

	col := startCol
	if isNavSelected && col < endCol {
		drawActiveBarInto(lb, col, pal.Focus)
	} else if entry.Active && col < endCol {
		drawActiveBarInto(lb, col, pal.Accent)
	}
	if width >= 10 {
		col += 2
	} else {
		col++
	}

	// Indent entries underneath group headers (type / agent grouping) so they align under header text.
	if sidebarHerdIsGrouped(geom.SidebarLowerRows) && col+2 < endCol-4 {
		col += 2
	}

	if entry.IsSubAgent && entry.TreePrefix != "" {
		pw := runewidth.StringWidth(entry.TreePrefix)
		if col+pw < endCol-4 {
			lb.drawText(col, pw, entry.TreePrefix, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay0))
			col += pw
		}
	}

	if entry.Pinned && !sidebarHerdHasPinnedGroup(geom.SidebarLowerRows) && col+2 < endCol {
		lb.setRune(col, '★', tcell.StyleDefault.Background(rowBg).Foreground(pal.Yellow))
		col += 2
	}

	dot, dotCol := StatusDotForWordAt(entry.Status, entry.Unseen, cfg.StatusIndicators, cfg.AnimateSpinner, pal, now)
	if entry.Status == "" && entry.PendingResume != nil {
		dot, dotCol = '↻', pal.Yellow
	}
	if col < endCol {
		lb.setRune(col, dot, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
		col += 2
	}

	if icon := entry.Program.Icon(iconStyle); icon != 0 && col+2 < endCol {
		iconCol := entry.Program.Color
		if iconCol == tcell.ColorDefault {
			iconCol = pal.Overlay1
		}
		lb.setRune(col, icon, tcell.StyleDefault.Background(rowBg).Foreground(iconCol))
		col += 2
	}

	// Trailing overflow menu button (⋮): mobile renders on every row; desktop renders on the active/selected row.
	trailReserve := 0
	if (geom.IsMobile && width >= 16) || (!geom.IsMobile && (isNavSelected || entry.Active) && width >= 20) {
		trailReserve = 3
		lb.drawText(endCol-3, 3, " ⋮ ", tcell.StyleDefault.Background(rowBg).Foreground(pal.Subtext0))
	}
	contentEnd := endCol - trailReserve

	statusTag := herdEntryStatusTag(entry, width, now)
	pendingResumeTag := formatShelfTag(entry, now) == "" && entry.PendingResume != nil
	tw := runewidth.StringWidth(statusTag)
	qBadge := ""
	qw := 0
	qStart := 0
	if qCount := st.TerminalQueuedCount(entry.TerminalAddr); qCount > 0 {
		herdGrouped := sidebarHerdIsGrouped(geom.SidebarLowerRows)
		herdHasPinned := sidebarHerdHasPinnedGroup(geom.SidebarLowerRows)
		if relStart, bw := SidebarHerdInboxRange(st, entry, iconStyle, width, herdGrouped, herdHasPinned, geom.IsMobile, isNavSelected, now); bw > 0 {
			qBadge = fmt.Sprintf("[✉ %d]", qCount)
			qw = bw
			qStart = startCol + relStart
		}
	}
	avail := contentEnd - col - tw - 1
	if tw > 0 {
		avail--
	}
	if qw > 0 {
		avail = qStart - col - 1
	}

	label := entry.PaneName
	if !entry.IsSubAgent && entry.Workspace != "" {
		label = entry.PaneName + " · " + entry.Workspace
	}
	label = state.MaskTargetIP(label)
	if avail > 0 {
		lblStyle := rowStyle
		if !entry.Mounted {
			lblStyle = tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1)
		}
		if entry.Active || isNavSelected || entry.Status == "blocked" || entry.Unseen {
			lblStyle = lblStyle.Bold(true)
		}
		lb.drawText(col, avail, label, lblStyle)
	}
	if qw > 0 {
		lb.drawText(qStart, qw, qBadge, tcell.StyleDefault.Background(rowBg).Foreground(pal.Yellow).Bold(true))
	}
	if tw > 0 && contentEnd-tw-1 >= col {
		tagCol := pal.Overlay0
		tagBold := false
		if pendingResumeTag {
			tagCol = pal.Yellow
			tagBold = true
		} else {
			switch entry.Status {
			case "blocked", "error":
				tagCol = dotCol
				tagBold = true
			case "working", "lost":
				tagCol = dotCol
			case "done":
				if entry.Unseen {
					tagCol = dotCol
					tagBold = true
				}
			}
		}
		tagStyle := tcell.StyleDefault.Background(rowBg).Foreground(tagCol)
		if tagBold {
			tagStyle = tagStyle.Bold(true)
		}
		lb.drawText(contentEnd-tw-1, tw, statusTag, tagStyle)
	}
}

// drawSidebarLowerSubRow renders Line 2 of a Material 3 2-line HERD list tile (OSC 7501 status
// message or workspace/state subtitle), keeping the same tonal surface and left indicator.
func drawSidebarLowerSubRow(
	lb *lineBuf,
	startCol, width, rowIdx int,
	geom ViewGeometry,
	st *state.AppState,
	cfg config.Config,
	pal config.Palette,
) {
	baseBg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	if width <= 4 || rowIdx < 0 || rowIdx >= len(geom.SidebarLowerRows) {
		lb.fillRange(startCol, width, " ", tcell.StyleDefault.Background(baseBg).Foreground(pal.Subtext0))
		return
	}
	row := geom.SidebarLowerRows[rowIdx]
	if row.Kind != state.SidebarRowEntry {
		lb.fillRange(startCol, width, " ", tcell.StyleDefault.Background(baseBg).Foreground(pal.Subtext0))
		return
	}
	entry := row.Entry
	isNavSelected := st.Mode == state.ModeNavigate && st.NavigateSection == 1 && rowIdx == st.SelectedAgentRow
	rowBg := baseBg
	if isNavSelected {
		rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHigh)
	} else if entry.Active {
		rowBg = m3SurfaceBg(pal, pal.ActiveRowBg, pal.Surface)
	}
	lb.fillRange(startCol, width, " ", tcell.StyleDefault.Background(rowBg).Foreground(pal.Subtext0))
	if isNavSelected {
		drawActiveBarInto(lb, startCol, pal.Focus)
	} else if entry.Active {
		drawActiveBarInto(lb, startCol, pal.Accent)
	}

	sub := strings.TrimSpace(entry.Message)
	subCol := pal.Overlay1
	subBold := false
	if sub == "" {
		if entry.Status != "" {
			sub = entry.Status
			if entry.Workspace != "" {
				sub = entry.Workspace + " · " + sub
			}
		} else if entry.Workspace != "" {
			sub = entry.Workspace
		}
	}
	if entry.Machine != "" && st.SidebarGroupBy != "machine" {
		_, compactM := st.MachineLabels(entry.Machine)
		if sub != "" {
			sub = "@" + compactM + " · " + sub
		} else {
			sub = "@" + compactM
		}
	}
	switch entry.Status {
	case "blocked", "error":
		subCol = pal.Red
		subBold = true
	case "working":
		subCol = pal.Accent
	}
	indent := 6
	if width < 10 {
		indent = 5
	}
	if sidebarHerdIsGrouped(geom.SidebarLowerRows) {
		indent += 2
	}
	trail := 1
	if geom.IsMobile && width >= 16 {
		trail = 3
	}
	if avail := width - indent - trail; avail > 2 && sub != "" {
		stSub := tcell.StyleDefault.Background(rowBg).Foreground(subCol)
		if subBold {
			stSub = stSub.Bold(true)
		}
		lb.drawText(startCol+indent, avail, state.MaskTargetIP(sub), stSub)
	}
}

// Unused layout import guard — layout.Rect is used via geom fields.
var _ layout.Rect
