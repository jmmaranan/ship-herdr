package ui

import (
	"fmt"
	"math"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

func drawerCloseGlyph(vm DrawerViewModel) string {
	if vm.Mobile {
		return "✕"
	}
	switch vm.Dock {
	case DockLeft:
		return "«"
	case DockTop:
		return "▴"
	case DockBottom:
		return "▾"
	default:
		return "»"
	}
}

func drawDrawerZoomChipInto(
	lb *lineBuf,
	rightLimit, colStart, rectX, y, minLeft int,
	bounds layout.Rect,
	pal config.Palette,
	vm DrawerViewModel,
	geom *DrawerGeometry,
) int {
	if vm.Mobile {
		return rightLimit
	}
	glyph := "⤢"
	tone := ChipIdle
	if vm.PanelZoomed {
		glyph = "⤡"
		tone = ChipActive
	}
	zoomChip := HotkeyChip{Label: glyph, HotkeyIdx: -1, Tone: tone}
	zw := zoomChip.Width()
	if rightLimit-colStart >= zw+minLeft {
		zx := rightLimit - zw
		if addDrawerButton(geom, "zoom", rectX+zx, y, zw, bounds) {
			drawHotkeyChipInto(lb, zx, zoomChip, pal)
			return zx - 1
		}
	}
	return rightLimit
}

func insetListTopPad(r layout.Rect) layout.Rect {
	if r.H >= 4 {
		r.Y++
		r.H--
	}
	if r.H >= 4 {
		r.H--
	}
	return r
}

// splitFilesFilterOffset returns the 0-based row offset of the `/ filter files…` bar inside
// the FILES split section: row 2 (leaving a 1-row breathing gap below the FILES header) when
// availH >= 6, row 1 when availH >= 3, or -1 when too short to show the filter bar.
func splitFilesFilterOffset(availH int) int {
	if availH >= 6 {
		return 2
	}
	if availH >= 3 {
		return 1
	}
	return -1
}

func renderMirroredDrawer(
	screen tcell.Screen,
	rect layout.Rect,
	pal config.Palette,
	vm DrawerViewModel,
) (curX, curY int, curVisible bool, geom DrawerGeometry) {
	geom = DrawerGeometry{
		Rect:         rect,
		ResizeX:      -1,
		SplitHeaderY: -1,
		ResizeY:      -1,
	}
	if screen == nil || rect.Empty() {
		return 0, 0, false, geom
	}

	dock := vm.Dock
	if vm.EmbedInPane {
		dock = DockNone
	} else if dock == DockNone && !vm.Mobile {
		dock = DockRight
	}

	boxed, padX := false, 0
	if !vm.Mobile && !vm.EmbedInPane {
		boxed, padX = panelBoxInsets(rect)
	}
	inner := rect
	switch dock {
	case DockRight:
		if rect.W >= 2 {
			geom.ResizeX = rect.X
		}
	case DockLeft:
		if rect.W >= 2 {
			geom.ResizeX = rect.X + rect.W - 1
		}
	case DockTop:
		if rect.H >= 2 {
			geom.ResizeY = rect.Y + rect.H - 1
		}
	case DockBottom:
		if rect.H >= 2 {
			geom.ResizeY = rect.Y
		}
	}
	if vm.PanelZoomed {
		geom.ResizeX = -1
		geom.ResizeY = -1
	}
	if boxed {
		inner = rect.Inset(layout.EdgesVH(1, 1+padX))
	} else {
		switch dock {
		case DockRight:
			if rect.W >= 2 {
				inner.X++
				inner.W--
			}
		case DockLeft:
			if rect.W >= 2 {
				inner.W--
			}
		case DockTop:
			if rect.H >= 2 {
				inner.H--
			}
		case DockBottom:
			if rect.H >= 2 {
				inner.Y++
				inner.H--
			}
		}
	}

	bg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	headerBg := m3SurfaceBg(pal, pal.PanelBg, pal.Surface)
	baseStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Text)
	mutedCol := m3SurfaceBg(pal, pal.Surface1, pal.OutlineVariant)
	mutedBorderStyle := tcell.StyleDefault.Background(bg).Foreground(mutedCol)
	focusBorderStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Focus).Bold(true)
	borderCol := mutedCol
	borderStyle := mutedBorderStyle
	if vm.PanelFocused {
		borderCol = pal.Focus
		borderStyle = focusBorderStyle
	}
	headerBorderStyle := tcell.StyleDefault.Background(headerBg).Foreground(borderCol)
	if boxed {
		headerBorderStyle = borderStyle
	}

	var lb lineBuf

	// Draw horizontal outer dock border for Top / Bottom on tiny non-boxed viewports.
	if !boxed {
		if dock == DockTop && rect.H >= 2 {
			lb.reset(rect.W, "─", borderStyle)
			lb.flush(screen, rect.X, rect.Y+rect.H-1)
		} else if dock == DockBottom && rect.H >= 2 {
			lb.reset(rect.W, "─", borderStyle)
			lb.flush(screen, rect.X, rect.Y)
		}
	}

	if inner.W <= 0 || inner.H <= 0 {
		if !boxed && (dock == DockLeft || dock == DockRight) {
			bx := rect.X
			if dock == DockLeft {
				bx = rect.X + rect.W - 1
			}
			for y := rect.Y; y < rect.Y+rect.H; y++ {
				screen.Put(bx, y, "│", borderStyle)
			}
		}
		return 0, 0, false, geom
	}

	drawBoxTopBottom := func(topSt, botSt tcell.Style) {
		if !boxed {
			return
		}
		lb.reset(rect.W, "─", topSt)
		lb.setRune(0, '┌', topSt)
		lb.setRune(rect.W-1, '┐', topSt)
		lb.flush(screen, rect.X, rect.Y)

		lb.reset(rect.W, "─", botSt)
		lb.setRune(0, '└', botSt)
		lb.setRune(rect.W-1, '┘', botSt)
		lb.flush(screen, rect.X, rect.Y+rect.H-1)
	}

	drawRectBoxTopBottom := func(r layout.Rect, st tcell.Style) {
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

	isNarrowDetail := vm.ShowDetail && (vm.Mobile || inner.W < 72)
	isWideDetail := vm.ShowDetail && !vm.Mobile && inner.W >= 72
	isTabbedList := !vm.ShowDetail && vm.PanelMode == "tabbed"
	isSplitVertical := !vm.ShowDetail && vm.PanelMode != "tabbed" && boxed && (dock == DockLeft || dock == DockRight) && rect.H >= 10
	headerAboveBox := boxed && (dock == DockLeft || dock == DockRight) &&
		((rect.H >= 5 && (isTabbedList || isNarrowDetail || isWideDetail)) || isSplitVertical)
	if headerAboveBox {
		geom.ResizeMinY = rect.Y + 1
	} else {
		geom.ResizeMinY = rect.Y
	}
	tabStripBg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLowest)
	colOff := inner.X - rect.X
	flushRowSides := func(y int, leftSt, rightSt tcell.Style) {
		if headerAboveBox && (y == rect.Y || (geom.SplitHeaderY >= 0 && y == geom.SplitHeaderY)) {
			// Unboxed flush title/tab strip sits cleanly above its ┌───┐ content box.
			lb.flush(screen, rect.X, y)
			return
		}
		if boxed {
			lb.setRune(0, '│', leftSt)
			lb.setRune(rect.W-1, '│', rightSt)
			lb.flush(screen, rect.X, y)
			return
		}
		if dock == DockRight && rect.W >= 2 {
			lb.setRune(0, '│', leftSt)
		} else if dock == DockLeft && rect.W >= 2 {
			lb.setRune(rect.W-1, '│', rightSt)
		}
		lb.flush(screen, rect.X, y)
	}
	flushRow := func(y int, bStyle tcell.Style) {
		flushRowSides(y, bStyle, bStyle)
	}

	hasFooter := inner.H >= 4 && !vm.Mobile
	bodyH := inner.H
	if hasFooter {
		bodyH = inner.H - 1
	}

	// --- Case 1: Drill-in Detail View (narrow docked panel or mobile) ---
	// Desktop keeps action chips in the top bar (no duplicate footer); mobile uses the bottom
	// thumb action bar (MobileActionBarRect) so the top bar stays a clean title/metadata header.
	if vm.ShowDetail && (vm.Mobile || inner.W < 72) {
		if headerAboveBox {
			drawRectBoxTopBottom(layout.Rect{X: rect.X, Y: rect.Y + 1, W: rect.W, H: rect.H - 1}, borderStyle)
			boxInner := layout.Rect{X: inner.X, Y: rect.Y + 2, W: inner.W, H: rect.H - 3}
			geom.DetailRect = boxInner
			geom.DetailBodyH = maxInt(0, boxInner.H)
			ds := prepareDetailState(vm, boxInner.W, geom.DetailBodyH)
			// Unboxed desktop detail action bar above the box, aligned 1-col inside ┌───┐ borders.
			lb.reset(rect.W, " ", tcell.StyleDefault.Background(tabStripBg).Foreground(pal.Subtext0))
			hdrStart, hdrW := 0, rect.W
			if rect.W >= 4 {
				hdrStart, hdrW = 1, rect.W-2
			}
			hdrBounds := layout.Rect{X: rect.X + hdrStart, Y: rect.Y, W: hdrW, H: 1}
			barW := hdrW
			closeChip := HotkeyChip{Label: "✕", HotkeyIdx: -1, Tone: ChipIdle}
			cw := closeChip.Width()
			closeGap := 2
			if hdrW < 40 {
				closeGap = 1
			}
			if barW >= cw+6 {
				cx := hdrStart + hdrW - cw
				if addDrawerButton(&geom, "close", rect.X+cx, rect.Y, cw, hdrBounds) {
					lb.fillRange(hdrStart, hdrW, " ", tcell.StyleDefault.Background(tabStripBg).Foreground(pal.Subtext0))
					drawHotkeyChipInto(&lb, cx, closeChip, pal)
					barW = hdrW - cw - closeGap
				}
			}
			if !vm.Mobile {
				rightLim := hdrStart + barW + (closeGap - 1)
				if newLim := drawDrawerZoomChipInto(&lb, rightLim, hdrStart, rect.X, rect.Y, 8, hdrBounds, pal, vm, &geom); newLim != rightLim {
					barW = maxInt(0, newLim-hdrStart-(closeGap-1))
				}
			}
			drawDetailActionBarInto(&lb, hdrStart, barW, hdrBounds.X, rect.Y, hdrBounds, pal, vm, &geom, true)
			flushRow(rect.Y, borderStyle)
			// Rows inside box (Row 2..H-2).
			for r := 0; r < boxInner.H; r++ {
				y := boxInner.Y + r
				lb.reset(rect.W, " ", baseStyle)
				drawDetailBodyRowInto(&lb, colOff, boxInner.W, boxInner.X, y, r, ds, pal, vm, &geom)
				flushRow(y, borderStyle)
			}
			return curX, curY, curVisible, geom
		}
		drawBoxTopBottom(borderStyle, borderStyle)
		detailH := inner.H
		geom.DetailRect = layout.Rect{X: inner.X, Y: inner.Y, W: inner.W, H: detailH}
		detailHeaderRows := DrawerDetailHeaderRows(detailH)
		geom.DetailBodyH = maxInt(0, detailH-detailHeaderRows)
		ds := prepareDetailState(vm, inner.W, geom.DetailBodyH)

		for r := 0; r < detailH; r++ {
			y := inner.Y + r
			lb.reset(rect.W, " ", baseStyle)
			if r == 0 {
				if vm.Mobile {
					drawMobileDetailTitleBarInto(&lb, colOff, inner.W, inner.X, y, inner, pal, vm, &geom)
				} else {
					// Desktop narrow drill-in: single action bar at top (← Back · file · @Ref · Edit · Wrap · ✕).
					barW := inner.W
					closeChip := HotkeyChip{Label: "✕", HotkeyIdx: -1, Tone: ChipIdle}
					cw := closeChip.Width()
					closeGap := 2
					if inner.W < 40 {
						closeGap = 1
					}
					if barW >= cw+6 {
						cx := colOff + inner.W - cw
						if addDrawerButton(&geom, "close", rect.X+cx, y, cw, inner) {
							lb.fillRange(colOff, inner.W, " ", tcell.StyleDefault.Background(headerBg).Foreground(pal.Subtext0))
							drawHotkeyChipInto(&lb, cx, closeChip, pal)
							barW = inner.W - cw - closeGap
						}
					}
					if !vm.Mobile {
						rightLim := colOff + barW + (closeGap - 1)
						if newLim := drawDrawerZoomChipInto(&lb, rightLim, colOff, rect.X, y, 8, inner, pal, vm, &geom); newLim != rightLim {
							barW = maxInt(0, newLim-colOff-(closeGap-1))
						}
					}
					drawDetailActionBarInto(&lb, colOff, barW, inner.X, y, inner, pal, vm, &geom, false)
				}
				flushRow(y, headerBorderStyle)
			} else if r < detailHeaderRows {
				flushRow(y, borderStyle)
			} else {
				drawDetailBodyRowInto(&lb, colOff, inner.W, inner.X, y, r-detailHeaderRows, ds, pal, vm, &geom)
				flushRow(y, borderStyle)
			}
		}
		return 0, 0, false, geom
	}

	// --- Case 2: Wide Side-by-Side (Detail open on wide desktop or wide vertical band >= 72 cols) ---
	if isWideDetail {
		leftBoxW := int(math.Round(float64(rect.W) * 0.38))
		if leftBoxW < 30 {
			leftBoxW = 30
		}
		if maxLeftW := rect.W - 30; leftBoxW > maxLeftW {
			leftBoxW = maxLeftW
		}
		boxY, boxH := rect.Y, rect.H
		if headerAboveBox {
			boxY = rect.Y + 1
			boxH = rect.H - 1
		}
		leftBox := layout.Rect{X: rect.X, Y: boxY, W: leftBoxW, H: boxH}
		rightBox := layout.Rect{X: rect.X + leftBoxW, Y: boxY, W: rect.W - leftBoxW, H: boxH}
		_, lPadX := panelBoxInsets(leftBox)
		_, rPadX := panelBoxInsets(rightBox)
		leftInner := leftBox.Inset(layout.EdgesVH(1, 1+lPadX))
		rightInner := rightBox.Inset(layout.EdgesVH(1, 1+rPadX))

		leftBodyH := leftInner.H
		rightBodyH := rightInner.H
		listBounds := layout.Rect{X: leftInner.X, Y: leftInner.Y, W: leftInner.W, H: leftBodyH}
		detailBounds := layout.Rect{X: rightInner.X, Y: rightInner.Y, W: rightInner.W, H: rightBodyH}
		geom.DetailRect = detailBounds

		if vm.PanelMode == "tabbed" {
			listTopOff := 2
			if headerAboveBox {
				listTopOff = 1
			}
			geom.ListRect = insetListTopPad(layout.Rect{X: listBounds.X, Y: listBounds.Y + listTopOff, W: listBounds.W, H: maxInt(0, listBounds.H-listTopOff)})
			if vm.Tab == DrawerTabFiles {
				geom.FilesListRect = geom.ListRect
			} else {
				geom.ChangesListRect = geom.ListRect
			}
		} else {
			computeSplitColumnRects(listBounds, vm, &geom, headerAboveBox)
		}

		fState := prepareFilesListState(vm, geom.FilesListRect.H)
		cState := prepareChangesListState(vm, geom.ChangesListRect.H)
		detailHeaderRows := DrawerDetailHeaderRows(detailBounds.H)
		if headerAboveBox {
			detailHeaderRows = 0
		}
		geom.DetailBodyH = maxInt(0, detailBounds.H-detailHeaderRows)
		dState := prepareDetailState(vm, detailBounds.W, geom.DetailBodyH)

		leftSt, rightSt := mutedBorderStyle, mutedBorderStyle
		if vm.PanelFocused {
			if vm.Focus == DrawerFocusDetail {
				rightSt = focusBorderStyle
			} else {
				leftSt = focusBorderStyle
			}
		}
		if headerAboveBox {
			// Unboxed Row-1 header strips for both left list box and right detail box, aligned 1-col inside ┌───┐ borders.
			lb.reset(rect.W, " ", tcell.StyleDefault.Background(tabStripBg).Foreground(pal.Subtext0))
			leftHdrStart, leftHdrW := 0, leftBoxW
			if leftBoxW >= 4 {
				leftHdrStart, leftHdrW = 1, leftBoxW-2
			}
			leftHdrBounds := layout.Rect{X: rect.X + leftHdrStart, Y: rect.Y, W: leftHdrW, H: 1}
			if vm.PanelMode == "tabbed" {
				drawTabbedHeaderInto(&lb, leftHdrStart, leftHdrW, rect.X, rect.Y, leftHdrBounds, pal, vm, &geom, true)
			} else {
				drawSplitFilesHeaderInto(&lb, leftHdrStart, leftHdrW, rect.X, rect.Y, leftHdrBounds, pal, vm, &geom, true, true)
			}
			rightHdrStart := leftBoxW
			rightHdrW := rect.W - leftBoxW
			if rightHdrW >= 4 {
				rightHdrStart = leftBoxW + 1
				rightHdrW -= 2
			}
			rightHdrBounds := layout.Rect{X: rect.X + rightHdrStart, Y: rect.Y, W: rightHdrW, H: 1}
			barW := rightHdrW
			closeChip := HotkeyChip{Label: "✕", HotkeyIdx: -1, Tone: ChipIdle}
			cw := closeChip.Width()
			closeGap := 2
			if rightHdrW < 40 {
				closeGap = 1
			}
			if barW >= cw+6 {
				cx := rightHdrStart + rightHdrW - cw
				if addDrawerButton(&geom, "close", rect.X+cx, rect.Y, cw, rightHdrBounds) {
					lb.fillRange(rightHdrStart, rightHdrW, " ", tcell.StyleDefault.Background(tabStripBg).Foreground(pal.Subtext0))
					drawHotkeyChipInto(&lb, cx, closeChip, pal)
					barW = rightHdrW - cw - closeGap
				}
			}
			drawDetailActionBarInto(&lb, rightHdrStart, barW, rightHdrBounds.X, rect.Y, rightHdrBounds, pal, vm, &geom, true)
			lb.flush(screen, rect.X, rect.Y)
		}
		drawRectBoxTopBottom(leftBox, leftSt)
		drawRectBoxTopBottom(rightBox, rightSt)

		leftCol := leftInner.X - rect.X
		leftRightBorder := (leftBox.X + leftBox.W - 1) - rect.X
		rightLeftBorder := rightBox.X - rect.X
		detailStart := rightInner.X - rect.X

		flushSideBoxes := func(y int) {
			lb.setRune(0, '│', leftSt)
			lb.setRune(leftRightBorder, '│', leftSt)
			lb.setRune(rightLeftBorder, '│', rightSt)
			lb.setRune(rect.W-1, '│', rightSt)
			lb.flush(screen, rect.X, y)
		}

		for r := 0; r < leftBodyH; r++ {
			y := leftInner.Y + r
			lb.reset(rect.W, " ", baseStyle)

			if vm.PanelMode == "tabbed" {
				if headerAboveBox {
					if r == 0 {
						cx, cy, cv := drawTabbedContextInto(&lb, leftCol, leftInner.W, rect.X, y, listBounds, pal, vm, &geom)
						if cv {
							curX, curY, curVisible = cx, cy, true
						}
					} else {
						drawMirroredListRowAtY(&lb, leftCol, leftInner.W, y, fState, cState, pal, vm, &geom)
					}
				} else if r == 0 {
					drawTabbedHeaderInto(&lb, leftCol, leftInner.W, rect.X, y, listBounds, pal, vm, &geom, false)
				} else if r == 1 {
					cx, cy, cv := drawTabbedContextInto(&lb, leftCol, leftInner.W, rect.X, y, listBounds, pal, vm, &geom)
					if cv {
						curX, curY, curVisible = cx, cy, true
					}
				} else {
					drawMirroredListRowAtY(&lb, leftCol, leftInner.W, y, fState, cState, pal, vm, &geom)
				}
			} else {
				cx, cy, cv := drawSplitColumnRowAtY(&lb, leftCol, leftInner.W, rect.X, y, listBounds, fState, cState, pal, vm, &geom, true, headerAboveBox)
				if cv {
					curX, curY, curVisible = cx, cy, true
				}
			}

			if !headerAboveBox && r == 0 {
				barW := detailBounds.W
				closeChip := HotkeyChip{Label: "✕", HotkeyIdx: -1, Tone: ChipIdle}
				cw := closeChip.Width()
				closeGap := 2
				if detailBounds.W < 40 {
					closeGap = 1
				}
				if barW >= cw+6 {
					cx := detailStart + detailBounds.W - cw
					if addDrawerButton(&geom, "close", rect.X+cx, y, cw, detailBounds) {
						lb.fillRange(detailStart, detailBounds.W, " ", tcell.StyleDefault.Background(headerBg).Foreground(pal.Subtext0))
						drawHotkeyChipInto(&lb, cx, closeChip, pal)
						barW = detailBounds.W - cw - closeGap
					}
				}
				drawDetailActionBarInto(&lb, detailStart, barW, detailBounds.X, y, detailBounds, pal, vm, &geom, false)
			} else if r >= detailHeaderRows {
				drawDetailBodyRowInto(&lb, detailStart, detailBounds.W, detailBounds.X, y, r-detailHeaderRows, dState, pal, vm, &geom)
			}

			flushSideBoxes(y)
		}
		return curX, curY, curVisible, geom
	}

	// --- Case 3: Tabbed List Only (!ShowDetail && PanelMode == "tabbed") ---
	if vm.PanelMode == "tabbed" {
		if headerAboveBox {
			drawRectBoxTopBottom(layout.Rect{X: rect.X, Y: rect.Y + 1, W: rect.W, H: rect.H - 1}, borderStyle)
			boxInner := layout.Rect{X: inner.X, Y: rect.Y + 2, W: inner.W, H: rect.H - 3}
			boxBodyH := boxInner.H
			boxHasFooter := boxInner.H >= 4 && !vm.Mobile
			if boxHasFooter {
				boxBodyH--
			}
			hdrStart, hdrW := 0, rect.W
			if rect.W >= 4 {
				hdrStart, hdrW = 1, rect.W-2
			}
			hdrBounds := layout.Rect{X: rect.X + hdrStart, Y: rect.Y, W: hdrW, H: 1}
			lb.reset(rect.W, " ", tcell.StyleDefault.Background(tabStripBg).Foreground(pal.Subtext0))
			drawTabbedHeaderInto(&lb, hdrStart, hdrW, rect.X, rect.Y, hdrBounds, pal, vm, &geom, true)
			flushRow(rect.Y, borderStyle)

			bodyBounds := layout.Rect{X: boxInner.X, Y: boxInner.Y, W: boxInner.W, H: boxBodyH}
			listRect := insetListTopPad(layout.Rect{X: boxInner.X, Y: boxInner.Y + 1, W: boxInner.W, H: maxInt(0, boxBodyH-1)})
			geom.ListRect = listRect
			if vm.Tab == DrawerTabFiles {
				geom.FilesListRect = listRect
			} else {
				geom.ChangesListRect = listRect
			}
			fState := prepareFilesListState(vm, geom.FilesListRect.H)
			cState := prepareChangesListState(vm, geom.ChangesListRect.H)

			for r := 0; r < boxBodyH; r++ {
				y := boxInner.Y + r
				lb.reset(rect.W, " ", baseStyle)
				if r == 0 {
					cx, cy, cv := drawTabbedContextInto(&lb, colOff, boxInner.W, rect.X, y, bodyBounds, pal, vm, &geom)
					if cv {
						curX, curY, curVisible = cx, cy, true
					}
				} else {
					drawMirroredListRowAtY(&lb, colOff, boxInner.W, y, fState, cState, pal, vm, &geom)
				}
				flushRow(y, borderStyle)
			}
			if boxHasFooter {
				renderMirroredDrawerFooter(&lb, rect, colOff, boxInner.W, boxInner.Y+boxInner.H-1, boxInner, pal, vm, &geom, true)
				flushRow(boxInner.Y+boxInner.H-1, borderStyle)
			}
			return curX, curY, curVisible, geom
		}
		drawBoxTopBottom(borderStyle, borderStyle)
		bodyBounds := layout.Rect{X: inner.X, Y: inner.Y, W: inner.W, H: bodyH}
		tabRow := 0
		ctxRow := 1
		if bodyH >= 10 {
			ctxRow = 2
		}
		hdrRows := ctxRow + 1
		listRect := insetListTopPad(layout.Rect{X: inner.X, Y: inner.Y + hdrRows, W: inner.W, H: maxInt(0, bodyH-hdrRows)})
		geom.ListRect = listRect
		if vm.Tab == DrawerTabFiles {
			geom.FilesListRect = listRect
		} else {
			geom.ChangesListRect = listRect
		}
		fState := prepareFilesListState(vm, geom.FilesListRect.H)
		cState := prepareChangesListState(vm, geom.ChangesListRect.H)

		for r := 0; r < bodyH; r++ {
			y := inner.Y + r
			lb.reset(rect.W, " ", baseStyle)
			if r == tabRow {
				if vm.Mobile {
					drawMobileCodeSingleHeaderInto(&lb, colOff, inner.W, rect.X, y, bodyBounds, pal, vm, &geom)
				} else {
					drawTabbedHeaderInto(&lb, colOff, inner.W, rect.X, y, bodyBounds, pal, vm, &geom, false)
				}
				flushRow(y, borderStyle)
			} else if r == ctxRow {
				cx, cy, cv := drawTabbedContextInto(&lb, colOff, inner.W, rect.X, y, bodyBounds, pal, vm, &geom)
				if vm.Mobile && listRect.Y > y+1 {
					for i := range geom.Buttons {
						if geom.Buttons[i].Rect.Y == y {
							geom.Buttons[i].Rect.H = 2
						}
					}
				}
				if cv {
					curX, curY, curVisible = cx, cy, true
				}
				flushRow(y, borderStyle)
			} else if r < hdrRows {
				flushRow(y, borderStyle)
			} else {
				drawMirroredListRowAtY(&lb, colOff, inner.W, y, fState, cState, pal, vm, &geom)
				flushRow(y, borderStyle)
			}
		}
		if hasFooter {
			renderMirroredDrawerFooter(&lb, rect, colOff, inner.W, inner.Y+inner.H-1, inner, pal, vm, &geom, true)
			flushRow(inner.Y+inner.H-1, headerBorderStyle)
		}
		return curX, curY, curVisible, geom
	}

	// --- Case 4: Mirrored Split List (FILES + CHANGES) ---
	bodyBounds := layout.Rect{X: inner.X, Y: inner.Y, W: inner.W, H: bodyH}

	// 4a. Vertical-monitor horizontal split band: complete FILES box Left + complete CHANGES box Right.
	if (dock == DockTop || dock == DockBottom) && rect.W >= 44 && rect.H >= 4 {
		ratio := vm.SplitRatio
		if ratio < 0.2 || ratio > 0.8 {
			ratio = 0.50
		}
		filesBoxW := int(math.Round(float64(rect.W) * ratio))
		if filesBoxW < 20 {
			filesBoxW = 20
		}
		if filesBoxW > rect.W-22 {
			filesBoxW = rect.W - 22
		}
		filesBox := layout.Rect{X: rect.X, Y: rect.Y, W: filesBoxW, H: rect.H}
		changesBox := layout.Rect{X: rect.X + filesBoxW, Y: rect.Y, W: rect.W - filesBoxW, H: rect.H}
		_, fPadX := panelBoxInsets(filesBox)
		_, cPadX := panelBoxInsets(changesBox)
		fInner := layout.Rect{X: filesBox.X + 1 + fPadX, Y: filesBox.Y + 1, W: filesBox.W - 2 - 2*fPadX, H: filesBox.H - 2}
		cInner := layout.Rect{X: changesBox.X + 1 + cPadX, Y: changesBox.Y + 1, W: changesBox.W - 2 - 2*cPadX, H: changesBox.H - 2}

		fBodyH := fInner.H
		cBodyH := cInner.H
		bandFooter := !vm.Mobile && fInner.H >= 4 && cInner.H >= 4
		if bandFooter {
			fBodyH--
			cBodyH--
		}

		geom.DividerVertical = true
		geom.DividerRect = layout.Rect{X: filesBox.X + filesBox.W - 1, Y: rect.Y, W: 2, H: rect.H}
		fFilterOff := splitFilesFilterOffset(fBodyH)
		fHdrRows := 1
		if fFilterOff >= 0 {
			fHdrRows = fFilterOff + 1
		}
		geom.FilesListRect = insetListTopPad(layout.Rect{X: fInner.X, Y: fInner.Y + fHdrRows, W: fInner.W, H: maxInt(0, fBodyH-fHdrRows)})
		cListTop := 1
		showHistFilter := shouldShowHistoryFilterBar(vm, cBodyH-1)
		if showHistFilter {
			cListTop = 2
		}
		geom.ChangesListRect = insetListTopPad(layout.Rect{X: cInner.X, Y: cInner.Y + cListTop, W: cInner.W, H: maxInt(0, cBodyH-cListTop)})
		if vm.Tab == DrawerTabFiles {
			geom.ListRect = geom.FilesListRect
		} else {
			geom.ListRect = geom.ChangesListRect
		}

		fState := prepareFilesListState(vm, geom.FilesListRect.H)
		cState := prepareChangesListState(vm, geom.ChangesListRect.H)
		filesBounds := layout.Rect{X: fInner.X, Y: fInner.Y, W: fInner.W, H: fBodyH}
		changesBounds := layout.Rect{X: cInner.X, Y: cInner.Y, W: cInner.W, H: cBodyH}
		fCol := fInner.X - rect.X
		fRightBorder := (filesBox.X + filesBox.W - 1) - rect.X
		cLeftBorder := changesBox.X - rect.X
		cCol := cInner.X - rect.X
		scrollCueStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true)

		leftSt, rightSt := mutedBorderStyle, mutedBorderStyle
		if vm.PanelFocused {
			if vm.Tab == DrawerTabFiles {
				leftSt = focusBorderStyle
			} else {
				rightSt = focusBorderStyle
			}
		}
		drawRectBoxTopBottom(filesBox, leftSt)
		drawRectBoxTopBottom(changesBox, rightSt)

		for r := 0; r < fBodyH; r++ {
			y := fInner.Y + r
			lb.reset(rect.W, " ", baseStyle)

			if r == 0 {
				drawSplitFilesHeaderInto(&lb, fCol, fInner.W, rect.X, y, filesBounds, pal, vm, &geom, false, false)
			} else if fFilterOff >= 0 && r == fFilterOff {
				cx, cy, cv := drawFilesFilterBarInto(&lb, fCol, fInner.W, rect.X, y, filesBounds, pal, vm, &geom, false)
				if cv {
					curX, curY, curVisible = cx, cy, true
				}
			} else if r >= fHdrRows {
				drawFilesRowAtY(&lb, fCol, fInner.W, y, fState, pal, vm, &geom)
			}

			if r == 0 {
				drawSplitChangesHeaderInto(&lb, cCol, cInner.W, rect.X, y, changesBounds, pal, vm, &geom, true, false)
			} else if showHistFilter && r == 1 {
				cx, cy, cv := drawHistoryFilterBarInto(&lb, cCol, cInner.W, rect.X, y, changesBounds, pal, vm, &geom)
				if cv {
					curX, curY, curVisible = cx, cy, true
				}
			} else {
				drawChangesRowAtY(&lb, cCol, cInner.W, y, cState, pal, vm, &geom)
			}

			lb.setRune(0, '│', leftSt)
			fCh, fSt := '│', leftSt
			if y == geom.FilesListRect.Y && fState.hasAbove {
				fCh, fSt = '▲', scrollCueStyle
			} else if r == fBodyH-1 && fState.hasBelow {
				fCh, fSt = '▼', scrollCueStyle
			}
			lb.setRune(fRightBorder, fCh, fSt)
			lb.setRune(cLeftBorder, '│', rightSt)
			lb.setRune(rect.W-1, '│', rightSt)
			lb.flush(screen, rect.X, y)
		}

		if bandFooter {
			fy := fInner.Y + fInner.H - 1
			lb.reset(rect.W, " ", baseStyle)
			if vm.Tab == DrawerTabChanges {
				renderMirroredDrawerFooter(&lb, rect, cCol, cInner.W, fy, cInner, pal, vm, &geom, true)
			} else {
				// Keep collapse button pinned stably at bottom-right of CHANGES box even when FILES is active.
				renderMirroredDrawerFooter(&lb, rect, fCol, fInner.W, fy, fInner, pal, vm, &geom, false)
				if !vm.Mobile && cInner.W >= 4 {
					closeChip := HotkeyChip{Label: drawerCloseGlyph(vm), HotkeyIdx: -1, Tone: ChipIdle}
					cw := closeChip.Width()
					closeX := cCol + cInner.W - cw
					if addDrawerButton(&geom, "close", rect.X+closeX, fy, cw, cInner) {
						drawHotkeyChipInto(&lb, closeX, closeChip, pal)
					}
				}
			}
			lb.setRune(0, '│', leftSt)
			lb.setRune(fRightBorder, '│', leftSt)
			lb.setRune(cLeftBorder, '│', rightSt)
			lb.setRune(rect.W-1, '│', rightSt)
			lb.flush(screen, rect.X, fy)
		}
		return curX, curY, curVisible, geom
	}

	// 4b. Vertical column split (Left, Right, or Mobile):
	// Two complete, independent 4-sided square boxes: FILES top box + CHANGES bottom box.
	// On horizontal desktop (rect.H >= 10), each box has its own unboxed flush title strip
	// directly above its ┌───┐ border (FILES on Row 1 aligned with Ship tabs; CHANGES above its box).
	if boxed && rect.H >= 8 {
		splitHeadersAbove := isSplitVertical
		ratio := vm.SplitRatio
		if ratio < 0.15 || ratio > 0.85 {
			ratio = 0.55
		}
		filesBoxH := int(math.Round(float64(rect.H) * ratio))
		minSectionH := 4
		if splitHeadersAbove {
			minSectionH = 5 // 1-row unboxed title strip + >=4-row box
		}
		if filesBoxH < minSectionH {
			filesBoxH = minSectionH
		}
		if filesBoxH > rect.H-minSectionH {
			filesBoxH = rect.H - minSectionH
		}

		var filesBox, changesBox layout.Rect
		changesHdrY := -1
		if splitHeadersAbove {
			filesBox = layout.Rect{X: rect.X, Y: rect.Y + 1, W: rect.W, H: filesBoxH - 1}
			changesHdrY = rect.Y + filesBoxH
			geom.SplitHeaderY = changesHdrY
			changesBox = layout.Rect{X: rect.X, Y: changesHdrY + 1, W: rect.W, H: rect.H - filesBoxH - 1}
		} else {
			filesBox = layout.Rect{X: rect.X, Y: rect.Y, W: rect.W, H: filesBoxH}
			changesBox = layout.Rect{X: rect.X, Y: rect.Y + filesBoxH, W: rect.W, H: rect.H - filesBoxH}
		}

		fInner := layout.Rect{X: filesBox.X + 1 + padX, Y: filesBox.Y + 1, W: filesBox.W - 2 - 2*padX, H: filesBox.H - 2}
		cInner := layout.Rect{X: changesBox.X + 1 + padX, Y: changesBox.Y + 1, W: changesBox.W - 2 - 2*padX, H: changesBox.H - 2}

		fFilterOff := splitFilesFilterOffset(fInner.H)
		fHdrRows := 1
		if splitHeadersAbove {
			if fInner.H >= 2 {
				fFilterOff = 0
				fHdrRows = 1
			} else {
				fFilterOff = -1
				fHdrRows = 0
			}
		} else if fFilterOff >= 0 {
			fHdrRows = fFilterOff + 1
		}
		if fFilterOff < 0 {
			geom.FilesListRect = layout.Rect{X: fInner.X, Y: fInner.Y + fHdrRows, W: fInner.W, H: maxInt(0, fInner.H-fHdrRows)}
		} else {
			geom.FilesListRect = insetListTopPad(layout.Rect{X: fInner.X, Y: fInner.Y + fHdrRows, W: fInner.W, H: maxInt(0, fInner.H-fHdrRows)})
		}

		cFooter := !vm.Mobile && cInner.H >= 4
		cBodyH := cInner.H
		if cFooter {
			cBodyH--
		}
		showHistFilter := false
		if splitHeadersAbove {
			geom.DividerRect = layout.Rect{X: rect.X, Y: changesHdrY, W: rect.W, H: 1}
			showHistFilter = shouldShowHistoryFilterBar(vm, cBodyH)
			cTop := 0
			if showHistFilter {
				cTop = 1
			}
			geom.ChangesListRect = insetListTopPad(layout.Rect{X: cInner.X, Y: cInner.Y + cTop, W: cInner.W, H: maxInt(0, cBodyH-cTop)})
		} else {
			geom.DividerRect = layout.Rect{X: rect.X, Y: filesBox.Y + filesBox.H - 1, W: rect.W, H: 3}
			showHistFilter = shouldShowHistoryFilterBar(vm, cBodyH-1)
			cTop := 1
			if showHistFilter {
				cTop = 2
			}
			geom.ChangesListRect = insetListTopPad(layout.Rect{X: cInner.X, Y: cInner.Y + cTop, W: cInner.W, H: maxInt(0, cBodyH-cTop)})
		}
		if vm.Tab == DrawerTabChanges {
			geom.ListRect = geom.ChangesListRect
		} else {
			geom.ListRect = geom.FilesListRect
		}

		fState := prepareFilesListState(vm, geom.FilesListRect.H)
		cState := prepareChangesListState(vm, geom.ChangesListRect.H)

		filesSt, changesSt := mutedBorderStyle, mutedBorderStyle
		if vm.PanelFocused {
			if vm.Tab == DrawerTabChanges {
				changesSt = focusBorderStyle
			} else {
				filesSt = focusBorderStyle
			}
		}

		// Draw FILES unboxed title strip (when horizontal desktop) + 4-sided box.
		splitHdrStart, splitHdrW := 0, rect.W
		if rect.W >= 4 {
			splitHdrStart, splitHdrW = 1, rect.W-2
		}
		if splitHeadersAbove {
			hdrBounds := layout.Rect{X: rect.X + splitHdrStart, Y: rect.Y, W: splitHdrW, H: 1}
			lb.reset(rect.W, " ", tcell.StyleDefault.Background(tabStripBg).Foreground(pal.Subtext0))
			drawSplitFilesHeaderInto(&lb, splitHdrStart, splitHdrW, rect.X, rect.Y, hdrBounds, pal, vm, &geom, true, true)
			flushRow(rect.Y, filesSt)
		}
		drawRectBoxTopBottom(filesBox, filesSt)
		for r := 0; r < fInner.H; r++ {
			y := fInner.Y + r
			lb.reset(rect.W, " ", baseStyle)
			if !splitHeadersAbove && r == 0 {
				drawSplitFilesHeaderInto(&lb, colOff, fInner.W, rect.X, y, fInner, pal, vm, &geom, true, false)
			} else if fFilterOff >= 0 && r == fFilterOff {
				cx, cy, cv := drawFilesFilterBarInto(&lb, colOff, fInner.W, rect.X, y, fInner, pal, vm, &geom, false)
				if cv {
					curX, curY, curVisible = cx, cy, true
				}
			} else if r >= fHdrRows {
				drawFilesRowAtY(&lb, colOff, fInner.W, y, fState, pal, vm, &geom)
			}
			flushRow(y, filesSt)
		}

		// Draw CHANGES unboxed title strip (when horizontal desktop) + 4-sided box.
		if splitHeadersAbove {
			cHdrBounds := layout.Rect{X: rect.X + splitHdrStart, Y: changesHdrY, W: splitHdrW, H: 1}
			lb.reset(rect.W, " ", tcell.StyleDefault.Background(tabStripBg).Foreground(pal.Subtext0))
			drawSplitChangesHeaderInto(&lb, splitHdrStart, splitHdrW, rect.X, changesHdrY, cHdrBounds, pal, vm, &geom, false, true)
			flushRow(changesHdrY, changesSt)
		}
		drawRectBoxTopBottom(changesBox, changesSt)
		for r := 0; r < cBodyH; r++ {
			y := cInner.Y + r
			lb.reset(rect.W, " ", baseStyle)
			if !splitHeadersAbove && r == 0 {
				drawSplitChangesHeaderInto(&lb, colOff, cInner.W, rect.X, y, cInner, pal, vm, &geom, false, false)
			} else if showHistFilter && ((splitHeadersAbove && r == 0) || (!splitHeadersAbove && r == 1)) {
				cx, cy, cv := drawHistoryFilterBarInto(&lb, colOff, cInner.W, rect.X, y, cInner, pal, vm, &geom)
				if cv {
					curX, curY, curVisible = cx, cy, true
				}
			} else {
				drawChangesRowAtY(&lb, colOff, cInner.W, y, cState, pal, vm, &geom)
			}
			flushRow(y, changesSt)
		}
		if cFooter {
			fy := cInner.Y + cInner.H - 1
			renderMirroredDrawerFooter(&lb, rect, colOff, cInner.W, fy, cInner, pal, vm, &geom, true)
			flushRow(fy, changesSt)
		}
		return curX, curY, curVisible, geom
	}

	// Compact fallback when vertical split height < 8 rows.
	computeSplitColumnRects(bodyBounds, vm, &geom, false)
	fState := prepareFilesListState(vm, geom.FilesListRect.H)
	cState := prepareChangesListState(vm, geom.ChangesListRect.H)

	topSt, botSt := mutedBorderStyle, mutedBorderStyle
	if vm.PanelFocused {
		if vm.Tab == DrawerTabChanges {
			botSt = focusBorderStyle
		} else {
			topSt = focusBorderStyle
		}
	}
	drawBoxTopBottom(topSt, botSt)

	for r := 0; r < bodyH; r++ {
		y := inner.Y + r
		lb.reset(rect.W, " ", baseStyle)
		cx, cy, cv := drawSplitColumnRowAtY(&lb, colOff, inner.W, rect.X, y, bodyBounds, fState, cState, pal, vm, &geom, true, false)
		if cv {
			curX, curY, curVisible = cx, cy, true
		}
		rowBorder := borderStyle
		if r == 0 {
			rowBorder = headerBorderStyle
		}
		flushRow(y, rowBorder)
	}

	if hasFooter {
		renderMirroredDrawerFooter(&lb, rect, colOff, inner.W, inner.Y+inner.H-1, inner, pal, vm, &geom, true)
		flushRow(inner.Y+inner.H-1, headerBorderStyle)
	}
	return curX, curY, curVisible, geom
}

func computeSplitColumnRects(bounds layout.Rect, vm DrawerViewModel, geom *DrawerGeometry, headerLifted bool) {
	if bounds.Empty() {
		return
	}
	ratio := vm.SplitRatio
	if ratio < 0.15 || ratio > 0.85 {
		ratio = 0.55
	}
	if bounds.H < 6 {
		topOff := 1
		if headerLifted {
			topOff = 0
		}
		geom.FilesListRect = layout.Rect{X: bounds.X, Y: bounds.Y + topOff, W: bounds.W, H: maxInt(0, bounds.H-topOff)}
		geom.ListRect = geom.FilesListRect
		return
	}
	filesTotalH := int(math.Round(float64(bounds.H) * ratio))
	if filesTotalH < 4 {
		filesTotalH = 4
	}
	if filesTotalH > bounds.H-3 {
		filesTotalH = bounds.H - 3
	}
	fFilterOff := splitFilesFilterOffset(filesTotalH)
	fHdrRows := 1
	if headerLifted {
		if filesTotalH >= 2 {
			fFilterOff = 0
			fHdrRows = 1
		} else {
			fFilterOff = -1
			fHdrRows = 0
		}
	} else if fFilterOff >= 0 {
		fHdrRows = fFilterOff + 1
	}
	geom.FilesListRect = insetListTopPad(layout.Rect{X: bounds.X, Y: bounds.Y + fHdrRows, W: bounds.W, H: maxInt(0, filesTotalH-fHdrRows)})
	geom.DividerRect = layout.Rect{X: bounds.X, Y: bounds.Y + filesTotalH, W: bounds.W, H: 1}
	cAvail := maxInt(0, bounds.H-filesTotalH-1)
	cTop := 0
	if shouldShowHistoryFilterBar(vm, cAvail) {
		cTop = 1
	}
	geom.ChangesListRect = insetListTopPad(layout.Rect{X: bounds.X, Y: bounds.Y + filesTotalH + 1 + cTop, W: bounds.W, H: maxInt(0, cAvail-cTop)})
	if vm.Tab == DrawerTabChanges {
		geom.ListRect = geom.ChangesListRect
	} else {
		geom.ListRect = geom.FilesListRect
	}
}

func prepareFilesListState(vm DrawerViewModel, h int) drawerListState {
	// FILES always renders as a compact 1-line tree-CLI hierarchy (no verbose line-2 folder subtitles).
	step := 1
	count := len(vm.TreeEntries)
	slots := VisibleRowSlots(h, step)
	if slots <= 0 || count <= 0 {
		return drawerListState{count: count, step: step}
	}
	scroll := clampScroll(vm.FileScroll, count, slots)
	return drawerListState{
		count:    count,
		scroll:   scroll,
		step:     step,
		hasAbove: scroll > 0,
		hasBelow: scroll+slots < count,
	}
}

func shouldShowHistoryFilterBar(vm DrawerViewModel, availH int) bool {
	if !vm.HistoryMode || availH < 3 {
		return false
	}
	return vm.HistoryFilter != "" || (vm.Tab == DrawerTabChanges && vm.Focus == DrawerFocusFilter)
}

func prepareChangesListState(vm DrawerViewModel, h int) drawerListState {
	if vm.HistoryMode {
		step := 1
		count := len(vm.HistoryRows)
		slots := VisibleRowSlots(h, step)
		if slots <= 0 || count <= 0 {
			return drawerListState{count: count, step: step}
		}
		scroll := clampScroll(vm.HistoryScroll, count, slots)
		return drawerListState{
			count:    count,
			scroll:   scroll,
			step:     step,
			hasAbove: scroll > 0,
			hasBelow: scroll+slots < count,
		}
	}
	step := vm.effectiveRowStep()
	count := len(vm.Repo.Files)
	slots := VisibleRowSlots(h, step)
	if slots <= 0 || count <= 0 {
		return drawerListState{count: count, step: step}
	}
	scroll := clampScroll(vm.ChangeScroll, count, slots)
	return drawerListState{
		count:    count,
		scroll:   scroll,
		step:     step,
		hasAbove: scroll > 0,
		hasBelow: scroll+slots < count,
	}
}

func drawSplitColumnRowAtY(
	lb *lineBuf,
	colStart, width, rectX, y int,
	bounds layout.Rect,
	fState, cState drawerListState,
	pal config.Palette,
	vm DrawerViewModel,
	geom *DrawerGeometry,
	includeClose bool,
	headerLifted bool,
) (int, int, bool) {
	if !headerLifted && y == bounds.Y {
		drawSplitFilesHeaderInto(lb, colStart, width, rectX, y, bounds, pal, vm, geom, includeClose, false)
		return 0, 0, false
	}
	if !geom.DividerRect.Empty() && y == geom.DividerRect.Y {
		drawSplitChangesDividerInto(lb, colStart, width, rectX, y, bounds, pal, vm, geom)
		return 0, 0, false
	}
	filesTotalH := bounds.H
	if !geom.DividerRect.Empty() {
		filesTotalH = geom.DividerRect.Y - bounds.Y
	}
	fFilterOff := splitFilesFilterOffset(filesTotalH)
	if headerLifted {
		if filesTotalH >= 2 {
			fFilterOff = 0
		} else {
			fFilterOff = -1
		}
	}
	if fFilterOff >= 0 && y == bounds.Y+fFilterOff && !geom.FilesListRect.Empty() && geom.FilesListRect.Y >= bounds.Y+fFilterOff+1 {
		return drawFilesFilterBarInto(lb, colStart, width, rectX, y, bounds, pal, vm, geom, false)
	}
	if !geom.FilesListRect.Empty() && y >= geom.FilesListRect.Y && y < geom.FilesListRect.Y+geom.FilesListRect.H {
		drawFilesRowAtY(lb, colStart, width, y, fState, pal, vm, geom)
		return 0, 0, false
	}
	if !geom.DividerRect.Empty() && y == geom.DividerRect.Y+1 && shouldShowHistoryFilterBar(vm, bounds.Y+bounds.H-(geom.DividerRect.Y+1)) {
		return drawHistoryFilterBarInto(lb, colStart, width, rectX, y, bounds, pal, vm, geom)
	}
	if !geom.ChangesListRect.Empty() && y >= geom.ChangesListRect.Y && y < geom.ChangesListRect.Y+geom.ChangesListRect.H {
		drawChangesRowAtY(lb, colStart, width, y, cState, pal, vm, geom)
		return 0, 0, false
	}
	return 0, 0, false
}

func drawSplitFilesHeaderInto(
	lb *lineBuf,
	colStart, width, rectX, y int,
	bounds layout.Rect,
	pal config.Palette,
	vm DrawerViewModel,
	geom *DrawerGeometry,
	includePanelControls bool,
	unboxedStrip bool,
) {
	bg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	if unboxedStrip {
		bg = m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLowest)
	}
	lb.fillRange(colStart, width, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))
	rightLimit := colStart + width

	if includePanelControls {
		menuChip := HotkeyChip{Label: "⋮", HotkeyIdx: -1, Tone: ChipIdle}
		if mw := menuChip.Width(); rightLimit-colStart >= mw {
			mx := rightLimit - mw
			if addDrawerButton(geom, "menu", rectX+mx, y, mw, bounds) {
				drawHotkeyChipInto(lb, mx, menuChip, pal)
				rightLimit = mx - 1
			}
		}
		rightLimit = drawDrawerZoomChipInto(lb, rightLimit, colStart, rectX, y, 6, bounds, pal, vm, geom)
	}

	hdrCol := pal.Overlay1
	if vm.Tab == DrawerTabFiles && vm.Focus != DrawerFocusDetail {
		if vm.PanelFocused {
			hdrCol = pal.Focus
		} else {
			hdrCol = pal.Subtext0
		}
	}
	textStart := colStart + 1
	if unboxedStrip {
		textStart = colStart
	}
	avail := rightLimit - textStart
	if avail > 0 {
		title := "FILES"
		if vm.FilesTruncated && avail >= 10 {
			title = "FILES+"
		}
		lb.drawText(textStart, avail, title, tcell.StyleDefault.Background(bg).Foreground(hdrCol).Bold(true))
	}
}

func drawSplitChangesDividerInto(
	lb *lineBuf,
	colStart, width, rectX, y int,
	bounds layout.Rect,
	pal config.Palette,
	vm DrawerViewModel,
	geom *DrawerGeometry,
) {
	bg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	divCol := m3SurfaceBg(pal, pal.Surface1, pal.OutlineVariant)
	if vm.PanelFocused {
		divCol = pal.Focus
	}
	divStyle := tcell.StyleDefault.Background(bg).Foreground(divCol)
	lb.fillRange(colStart, width, "─", divStyle)

	rightLimit := colStart + width
	if vm.Repo.IsRepo {
		compact := width < 32
		chipGap := 2
		if width < 32 {
			chipGap = 1
		}
		if vm.HistoryMode {
			hLbl, wLbl := "Hist", "Work"
			if width < 36 {
				hLbl, wLbl = "H", "W"
			}
			hChip := HotkeyChip{Label: hLbl, HotkeyIdx: 0, Tone: ChipActive, Compact: compact}
			wChip := HotkeyChip{Label: wLbl, HotkeyIdx: 0, Tone: ChipIdle, Compact: compact}
			if hw := hChip.Width(); rightLimit-colStart >= hw+2 {
				hx := rightLimit - hw
				if addDrawerButton(geom, "hist:history", rectX+hx, y, hw, bounds) {
					drawHotkeyChipInto(lb, hx, hChip, pal)
					rightLimit = hx - 1
				}
			}
			if ww := wChip.Width(); rightLimit-colStart >= ww+2 {
				wx := rightLimit - ww
				if addDrawerButton(geom, "hist:working", rectX+wx, y, ww, bounds) {
					drawHotkeyChipInto(lb, wx, wChip, pal)
					rightLimit = wx - chipGap
				}
			}
		} else {
			sChip := HotkeyChip{Label: "S", HotkeyIdx: -1, Tone: ChipIdle, Compact: compact}
			uChip := HotkeyChip{Label: "U", HotkeyIdx: -1, Tone: ChipIdle, Compact: compact}
			if vm.ShowStaged {
				sChip.Tone, sChip.HotkeyIdx = ChipActive, 0
			} else {
				uChip.Tone, uChip.HotkeyIdx = ChipActive, 0
			}
			if sw := sChip.Width(); rightLimit-colStart >= sw+2 {
				sx := rightLimit - sw
				if addDrawerButton(geom, "diff:staged", rectX+sx, y, sw, bounds) {
					drawHotkeyChipInto(lb, sx, sChip, pal)
					rightLimit = sx - chipGap
				}
			}
			if uw := uChip.Width(); rightLimit-colStart >= uw+2 {
				ux := rightLimit - uw
				if addDrawerButton(geom, "diff:unstaged", rectX+ux, y, uw, bounds) {
					drawHotkeyChipInto(lb, ux, uChip, pal)
					rightLimit = ux - 1
				}
			}
			hLbl := "H"
			if width >= 44 {
				hLbl = "Hist"
			}
			hChip := HotkeyChip{Label: hLbl, HotkeyIdx: 0, Tone: ChipIdle, Compact: compact}
			if hw := hChip.Width(); rightLimit-colStart >= hw+14 {
				hx := rightLimit - hw
				if addDrawerButton(geom, "hist:toggle", rectX+hx, y, hw, bounds) {
					drawHotkeyChipInto(lb, hx, hChip, pal)
					rightLimit = hx - chipGap
				}
			}
		}
	}

	lbl := changesSectionTitle(vm, rightLimit-colStart-1, true)
	hdrCol := pal.Overlay1
	if vm.Tab == DrawerTabChanges && vm.Focus != DrawerFocusDetail {
		if vm.PanelFocused {
			hdrCol = pal.Focus
		} else {
			hdrCol = pal.Subtext0
		}
	}
	avail := rightLimit - (colStart + 1)
	if avail > 0 {
		lb.drawText(colStart+1, avail, lbl, tcell.StyleDefault.Background(bg).Foreground(hdrCol).Bold(true))
	}
}

func drawSplitChangesHeaderInto(
	lb *lineBuf,
	colStart, width, rectX, y int,
	bounds layout.Rect,
	pal config.Palette,
	vm DrawerViewModel,
	geom *DrawerGeometry,
	includePanelControls bool,
	unboxedStrip bool,
) {
	bg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	if unboxedStrip {
		bg = m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLowest)
	}
	lb.fillRange(colStart, width, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))
	rightLimit := colStart + width

	if includePanelControls {
		menuChip := HotkeyChip{Label: "⋮", HotkeyIdx: -1, Tone: ChipIdle}
		if mw := menuChip.Width(); rightLimit-colStart >= mw {
			mx := rightLimit - mw
			if addDrawerButton(geom, "menu", rectX+mx, y, mw, bounds) {
				drawHotkeyChipInto(lb, mx, menuChip, pal)
				rightLimit = mx - 1
			}
		}
		rightLimit = drawDrawerZoomChipInto(lb, rightLimit, colStart, rectX, y, 6, bounds, pal, vm, geom)
	}

	if vm.Repo.IsRepo {
		chipGap := 2
		if width < 32 {
			chipGap = 1
		}
		compact := rightLimit-colStart < 24
		if vm.HistoryMode {
			hLbl, wLbl := "Hist", "Work"
			if rightLimit-colStart < 34 {
				hLbl, wLbl = "H", "W"
			}
			hChip := HotkeyChip{Label: hLbl, HotkeyIdx: 0, Tone: ChipActive, Compact: compact}
			wChip := HotkeyChip{Label: wLbl, HotkeyIdx: 0, Tone: ChipIdle, Compact: compact}
			if hw := hChip.Width(); rightLimit-colStart >= hw+2 {
				hx := rightLimit - hw
				if addDrawerButton(geom, "hist:history", rectX+hx, y, hw, bounds) {
					drawHotkeyChipInto(lb, hx, hChip, pal)
					rightLimit = hx - 1
				}
			}
			if ww := wChip.Width(); rightLimit-colStart >= ww+2 {
				wx := rightLimit - ww
				if addDrawerButton(geom, "hist:working", rectX+wx, y, ww, bounds) {
					drawHotkeyChipInto(lb, wx, wChip, pal)
					rightLimit = wx - chipGap
				}
			}
		} else {
			sChip := HotkeyChip{Label: "S", HotkeyIdx: -1, Tone: ChipIdle, Compact: compact}
			uChip := HotkeyChip{Label: "U", HotkeyIdx: -1, Tone: ChipIdle, Compact: compact}
			if vm.ShowStaged {
				sChip.Tone, sChip.HotkeyIdx = ChipActive, 0
			} else {
				uChip.Tone, uChip.HotkeyIdx = ChipActive, 0
			}
			if sw := sChip.Width(); rightLimit-colStart >= sw+2 {
				sx := rightLimit - sw
				if addDrawerButton(geom, "diff:staged", rectX+sx, y, sw, bounds) {
					drawHotkeyChipInto(lb, sx, sChip, pal)
					rightLimit = sx - chipGap
				}
			}
			if uw := uChip.Width(); rightLimit-colStart >= uw+2 {
				ux := rightLimit - uw
				if addDrawerButton(geom, "diff:unstaged", rectX+ux, y, uw, bounds) {
					drawHotkeyChipInto(lb, ux, uChip, pal)
					rightLimit = ux - 1
				}
			}
			hLbl := "H"
			if rightLimit-colStart >= 36 {
				hLbl = "Hist"
			}
			hChip := HotkeyChip{Label: hLbl, HotkeyIdx: 0, Tone: ChipIdle, Compact: compact}
			if hw := hChip.Width(); rightLimit-colStart >= hw+14 {
				hx := rightLimit - hw
				if addDrawerButton(geom, "hist:toggle", rectX+hx, y, hw, bounds) {
					drawHotkeyChipInto(lb, hx, hChip, pal)
					rightLimit = hx - chipGap
				}
			}
		}
	}

	hdrCol := pal.Overlay1
	if vm.Tab == DrawerTabChanges && vm.Focus != DrawerFocusDetail {
		if vm.PanelFocused {
			hdrCol = pal.Focus
		} else {
			hdrCol = pal.Subtext0
		}
	}
	textStart := colStart + 1
	if unboxedStrip {
		textStart = colStart
	}
	lbl := changesSectionTitle(vm, rightLimit-textStart, false)
	if avail := rightLimit - textStart; avail > 0 {
		lb.drawText(textStart, avail, lbl, tcell.StyleDefault.Background(bg).Foreground(hdrCol).Bold(true))
	}
}

func changesSectionTitle(vm DrawerViewModel, maxW int, padded bool) string {
	var base, withBranch string
	if vm.HistoryMode {
		count := len(vm.HistoryCommits)
		suffix := ""
		if vm.HistoryHasMore {
			suffix = "+"
		}
		base = fmt.Sprintf("HISTORY (%d%s)", count, suffix)
		if vm.Repo.IsRepo && vm.Repo.Branch != "" {
			withBranch = fmt.Sprintf("HISTORY (%d%s) · %s", count, suffix, vm.Repo.Branch)
		}
	} else {
		base = fmt.Sprintf("CHANGES (%d)", len(vm.Repo.Files))
		if vm.Repo.IsRepo && vm.Repo.Branch != "" {
			withBranch = fmt.Sprintf("CHANGES (%d) · %s", len(vm.Repo.Files), vm.Repo.Branch)
		}
	}
	if padded {
		base = " " + base + " "
		if withBranch != "" {
			withBranch = " " + withBranch + " "
		}
	}
	if withBranch != "" && runewidth.StringWidth(withBranch) < maxW {
		return withBranch
	}
	return base
}

func drawHistoryFilterBarInto(
	lb *lineBuf,
	colStart, width, rectX, y int,
	bounds layout.Rect,
	pal config.Palette,
	vm DrawerViewModel,
	geom *DrawerGeometry,
) (int, int, bool) {
	bg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	lb.fillRange(colStart, width, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))
	filterW := width - 2
	if filterW <= 0 {
		return 0, 0, false
	}
	filterBg := m3SurfaceBg(pal, pal.Surface0, pal.SurfaceHighest)
	slashCol := pal.Accent
	active := vm.PanelFocused && vm.Tab == DrawerTabChanges && vm.Focus == DrawerFocusFilter
	if active {
		filterBg = m3SurfaceBg(pal, pal.SelectionBg, pal.PrimaryContainer)
		slashCol = pal.Focus
	}
	_ = addDrawerButton(geom, "hist:filter", rectX+colStart+1, y, filterW, bounds)
	lb.fillRange(colStart+1, filterW, " ", tcell.StyleDefault.Background(filterBg).Foreground(pal.Text))
	lb.drawText(colStart+1, minInt(3, filterW), " / ", tcell.StyleDefault.Background(filterBg).Foreground(slashCol).Bold(true))
	textStart := colStart + 4
	textAvail := filterW - 3
	if textAvail > 0 {
		if vm.HistoryFilter == "" {
			if !active {
				lb.drawText(textStart, textAvail, "filter commits…", tcell.StyleDefault.Background(filterBg).Foreground(pal.Overlay0))
			}
		} else {
			shown := tailToWidth(vm.HistoryFilter, textAvail)
			lb.drawText(textStart, textAvail, shown, tcell.StyleDefault.Background(filterBg).Foreground(pal.Text))
		}
	}
	if active {
		cursorOff := 3
		if textAvail > 0 && vm.HistoryFilter != "" {
			cursorOff += runewidth.StringWidth(tailToWidth(vm.HistoryFilter, textAvail))
		}
		if cursorOff >= filterW {
			cursorOff = filterW - 1
		}
		return rectX + colStart + 1 + cursorOff, y, true
	}
	return 0, 0, false
}

func drawFilesFilterBarInto(
	lb *lineBuf,
	colStart, width, rectX, y int,
	bounds layout.Rect,
	pal config.Palette,
	vm DrawerViewModel,
	geom *DrawerGeometry,
	includeHiddenChip bool,
) (int, int, bool) {
	bg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	lb.fillRange(colStart, width, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))
	rightLimit := colStart + width

	if includeHiddenChip {
		dotTone := ChipIdle
		if vm.IncludeHidden {
			dotTone = ChipSecondary
		}
		dotChip := HotkeyChip{Label: ".dot", HotkeyIdx: 0, Tone: dotTone, Compact: width < 30}
		chipGap := 2
		if width < 28 {
			chipGap = 1
		}
		if dw := dotChip.Width(); rightLimit-colStart >= dw+4 {
			dx := rightLimit - dw
			if addDrawerButton(geom, "hidden", rectX+dx, y, dw, bounds) {
				drawHotkeyChipInto(lb, dx, dotChip, pal)
				rightLimit = dx - chipGap
			}
		}
	}

	filterW := rightLimit - (colStart + 1)
	if filterW <= 0 {
		return 0, 0, false
	}
	filterBg := m3SurfaceBg(pal, pal.Surface0, pal.SurfaceHighest)
	slashCol := pal.Accent
	if vm.PanelFocused && vm.Focus == DrawerFocusFilter {
		filterBg = m3SurfaceBg(pal, pal.SelectionBg, pal.PrimaryContainer)
		slashCol = pal.Focus
	}
	_ = addDrawerButton(geom, "filter", rectX+colStart+1, y, filterW, bounds)
	lb.fillRange(colStart+1, filterW, " ", tcell.StyleDefault.Background(filterBg).Foreground(pal.Text))
	lb.drawText(colStart+1, minInt(3, filterW), " / ", tcell.StyleDefault.Background(filterBg).Foreground(slashCol).Bold(true))
	textStart := colStart + 4
	textAvail := filterW - 3
	if textAvail > 0 {
		if vm.Filter == "" {
			if vm.Focus != DrawerFocusFilter {
				lb.drawText(textStart, textAvail, "filter files…", tcell.StyleDefault.Background(filterBg).Foreground(pal.Overlay0))
			}
		} else {
			shown := tailToWidth(vm.Filter, textAvail)
			lb.drawText(textStart, textAvail, shown, tcell.StyleDefault.Background(filterBg).Foreground(pal.Text))
		}
	}
	if vm.Focus == DrawerFocusFilter {
		cursorOff := 3
		if textAvail > 0 && vm.Filter != "" {
			cursorOff += runewidth.StringWidth(tailToWidth(vm.Filter, textAvail))
		}
		if cursorOff >= filterW {
			cursorOff = filterW - 1
		}
		return rectX + colStart + 1 + cursorOff, y, true
	}
	return 0, 0, false
}

func drawCodeDrawerTopBarInto(
	lb *lineBuf,
	colStart, width, rectX, y int,
	bounds layout.Rect,
	pal config.Palette,
	vm DrawerViewModel,
	geom *DrawerGeometry,
) {
	bg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	lb.fillRange(colStart, width, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))
	rightLimit := colStart + width
	chipGap := 2
	if width < 24 {
		chipGap = 1
	}

	closeChip := HotkeyChip{Label: drawerCloseGlyph(vm), HotkeyIdx: -1, Tone: ChipIdle}
	if cw := closeChip.Width(); rightLimit-colStart >= cw {
		cx := rightLimit - cw
		if addDrawerButton(geom, "close", rectX+cx, y, cw, bounds) {
			drawHotkeyChipInto(lb, cx, closeChip, pal)
			rightLimit = cx - chipGap
		}
	}
	modeKeyIdx := -1
	if vm.PanelFocused {
		modeKeyIdx = 0
	}
	modeChip := HotkeyChip{Label: "◫", HotkeyIdx: modeKeyIdx, Tone: ChipIdle}
	if mw := modeChip.Width(); rightLimit-colStart >= mw {
		mx := rightLimit - mw
		if addDrawerButton(geom, "mode:toggle", rectX+mx, y, mw, bounds) {
			drawHotkeyChipInto(lb, mx, modeChip, pal)
			rightLimit = mx - chipGap
		}
	}
	refChip := HotkeyChip{Label: "↻", HotkeyIdx: -1, Tone: ChipIdle}
	if vm.Loading {
		refChip = HotkeyChip{Label: "↻", HotkeyIdx: 0, Tone: ChipWarn}
	}
	if rw := refChip.Width(); rightLimit-colStart >= rw {
		rx := rightLimit - rw
		if addDrawerButton(geom, "refresh", rectX+rx, y, rw, bounds) {
			drawHotkeyChipInto(lb, rx, refChip, pal)
			rightLimit = rx - chipGap
		}
	}
	brandCol := pal.Accent
	if vm.PanelFocused {
		brandCol = pal.Focus
	}
	if avail := rightLimit - (colStart + 1); avail > 0 {
		lb.drawText(colStart+1, avail, "CODE", tcell.StyleDefault.Background(bg).Foreground(brandCol).Bold(true))
	}
}

func drawCodeConnectedTabsInto(
	lb *lineBuf,
	colStart, width, rectX, y int,
	bounds layout.Rect,
	pal config.Palette,
	vm DrawerViewModel,
	geom *DrawerGeometry,
) {
	bg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	segBg := m3SurfaceBg(pal, pal.PanelBg, pal.Surface)
	lb.fillRange(colStart, width, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))

	activeBg := m3SurfaceBg(pal, pal.Surface1, pal.SecondaryContainer)
	activeFg := pal.OnSecondaryContainer
	if activeFg == tcell.ColorDefault {
		activeFg = pal.Text
	}
	activeStyle := tcell.StyleDefault.Background(activeBg).Foreground(activeFg).Bold(true)
	if vm.PanelFocused {
		activeStyle = tcell.StyleDefault.Background(pal.Focus).Foreground(pal.FocusFg).Bold(true)
	}
	inactiveStyle := tcell.StyleDefault.Background(segBg).Foreground(pal.Subtext0)

	segX := colStart + 1
	segAvail := width - 2
	if segAvail < 6 {
		return
	}
	segGap := 2
	if segAvail < 12 {
		segGap = 1
	}
	half := (segAvail - segGap) / 2
	fw := half
	cw := segAvail - segGap - half

	drawSeg := func(id string, x, w int, active bool, label, badge string) {
		if w <= 0 || !addDrawerButton(geom, id, rectX+x, y, w, bounds) {
			return
		}
		st := inactiveStyle
		if active {
			st = activeStyle
		}
		lb.fillRange(x, w, " ", st)
		txt := label + badge
		if runewidth.StringWidth(txt) > w {
			txt = label
		}
		startX := x + maxInt(0, (w-runewidth.StringWidth(txt))/2)
		lb.drawText(startX, w-(startX-x), txt, st)
	}

	chgBadge := ""
	if n := len(vm.Repo.Files); n > 0 {
		chgBadge = fmt.Sprintf(" (%d)", n)
	}
	chgLabel := "CHANGES"
	if cw < runewidth.StringWidth("CHANGES"+chgBadge) {
		chgLabel = "CHG"
	}
	drawSeg("tab:files", segX, fw, vm.Tab == DrawerTabFiles, "FILES", "")
	drawSeg("tab:changes", segX+fw+segGap, cw, vm.Tab == DrawerTabChanges, chgLabel, chgBadge)
}

func drawMobileCodeSingleHeaderInto(
	lb *lineBuf,
	colStart, width, rectX, y int,
	bounds layout.Rect,
	pal config.Palette,
	vm DrawerViewModel,
	geom *DrawerGeometry,
) {
	bg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	lb.fillRange(colStart, width, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))
	rightLimit := colStart + width

	menuChip := HotkeyChip{Label: "⋮", HotkeyIdx: -1, Tone: ChipIdle}
	if mw := menuChip.Width(); rightLimit-colStart >= mw {
		mx := rightLimit - mw
		if addDrawerButton(geom, "menu", rectX+mx, y, mw, bounds) {
			drawHotkeyChipInto(lb, mx, menuChip, pal)
			rightLimit = mx - 1
		}
	}

	title := "FILES"
	if vm.Tab == DrawerTabChanges {
		title = fmt.Sprintf("CHANGES (%d)", len(vm.Repo.Files))
	}
	if avail := rightLimit - (colStart + 1); avail > 0 {
		lb.drawText(colStart+1, avail, title, tcell.StyleDefault.Background(bg).Foreground(pal.Text).Bold(true))
	}
}

func drawTabbedHeaderInto(
	lb *lineBuf,
	colStart, width, rectX, y int,
	bounds layout.Rect,
	pal config.Palette,
	vm DrawerViewModel,
	geom *DrawerGeometry,
	unboxedStrip bool,
) {
	bg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	if unboxedStrip {
		bg = m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLowest)
	}
	segBg := m3SurfaceBg(pal, pal.PanelBg, pal.Surface)
	lb.fillRange(colStart, width, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))
	rightLimit := colStart + width

	menuChip := HotkeyChip{Label: "⋮", HotkeyIdx: -1, Tone: ChipIdle}
	if mw := menuChip.Width(); rightLimit-colStart >= mw+6 {
		mx := rightLimit - mw
		if addDrawerButton(geom, "menu", rectX+mx, y, mw, bounds) {
			drawHotkeyChipInto(lb, mx, menuChip, pal)
			rightLimit = mx - 1
		}
	}
	rightLimit = drawDrawerZoomChipInto(lb, rightLimit, colStart, rectX, y, 8, bounds, pal, vm, geom)

	activeBg := m3SurfaceBg(pal, pal.Surface1, pal.SecondaryContainer)
	activeFg := pal.OnSecondaryContainer
	if activeFg == tcell.ColorDefault {
		activeFg = pal.Text
	}
	activeStyle := tcell.StyleDefault.Background(activeBg).Foreground(activeFg).Bold(true)
	if vm.PanelFocused {
		activeStyle = tcell.StyleDefault.Background(pal.Focus).Foreground(pal.FocusFg).Bold(true)
	}
	inactiveStyle := tcell.StyleDefault.Background(segBg).Foreground(pal.Subtext0)

	// Equal-width connected tabs [ FILES ] [ CHANGES (N) ] + trailing [ ⋮ ] matching Left drawer.
	segX := colStart
	segAvail := rightLimit - segX
	if segAvail >= 8 {
		segGap := 1
		half := (segAvail - segGap) / 2
		fw := half
		cw := segAvail - segGap - half
		drawSeg := func(id string, x, w int, active bool, label, badge string) {
			if w <= 0 || !addDrawerButton(geom, id, rectX+x, y, w, bounds) {
				return
			}
			st := inactiveStyle
			if active {
				st = activeStyle
			}
			lb.fillRange(x, w, " ", st)
			txt := label + badge
			if runewidth.StringWidth(txt) > w {
				txt = label
			}
			startX := x + maxInt(0, (w-runewidth.StringWidth(txt))/2)
			lb.drawText(startX, w-(startX-x), txt, st)
		}
		chgBadge := fmt.Sprintf(" (%d)", len(vm.Repo.Files))
		chgLabel := "CHANGES"
		if cw < runewidth.StringWidth("CHANGES"+chgBadge) {
			chgLabel = "CHG"
			if cw < runewidth.StringWidth("CHG"+chgBadge) {
				chgBadge = fmt.Sprintf("(%d)", len(vm.Repo.Files))
			}
		}
		filesLabel := "FILES"
		if fw < 5 {
			filesLabel = "FLS"
		}
		drawSeg("tab:files", segX, fw, vm.Tab == DrawerTabFiles, filesLabel, "")
		drawSeg("tab:changes", segX+fw+segGap, cw, vm.Tab == DrawerTabChanges, chgLabel, chgBadge)
		return
	}

	filesLbl := " FLS "
	changesLbl := fmt.Sprintf(" CHG(%d) ", len(vm.Repo.Files))
	tx := segX
	fw := runewidth.StringWidth(filesLbl)
	if tx+fw <= rightLimit && addDrawerButton(geom, "tab:files", rectX+tx, y, fw, bounds) {
		st := inactiveStyle
		if vm.Tab == DrawerTabFiles {
			st = activeStyle
		}
		lb.fillRange(tx, fw, " ", st)
		lb.drawText(tx, fw, filesLbl, st)
		tx += fw + 1
	}
	cw := runewidth.StringWidth(changesLbl)
	if tx+cw <= rightLimit && addDrawerButton(geom, "tab:changes", rectX+tx, y, cw, bounds) {
		st := inactiveStyle
		if vm.Tab == DrawerTabChanges {
			st = activeStyle
		}
		lb.fillRange(tx, cw, " ", st)
		lb.drawText(tx, cw, changesLbl, st)
	}
}

func drawTabbedContextInto(
	lb *lineBuf,
	colStart, width, rectX, y int,
	bounds layout.Rect,
	pal config.Palette,
	vm DrawerViewModel,
	geom *DrawerGeometry,
) (int, int, bool) {
	if vm.Tab == DrawerTabFiles {
		return drawFilesFilterBarInto(lb, colStart, width, rectX, y, bounds, pal, vm, geom, true)
	}
	bg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	lb.fillRange(colStart, width, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))
	rightLimit := colStart + width - 1
	if vm.Repo.IsRepo {
		if vm.HistoryMode {
			hLbl, wLbl := "Hist", "Work"
			if width < 30 {
				hLbl, wLbl = "H", "W"
			}
			hChip := HotkeyChip{Label: hLbl, HotkeyIdx: 0, Tone: ChipSecondary}
			wChip := HotkeyChip{Label: wLbl, HotkeyIdx: 0, Tone: ChipIdle}
			chipGap := 1
			if hw := hChip.Width(); rightLimit-colStart >= hw {
				hx := rightLimit - hw
				if addDrawerButton(geom, "hist:history", rectX+hx, y, hw, bounds) {
					drawHotkeyChipInto(lb, hx, hChip, pal)
					rightLimit = hx - chipGap
				}
			}
			if ww := wChip.Width(); rightLimit-colStart >= ww {
				wx := rightLimit - ww
				if addDrawerButton(geom, "hist:working", rectX+wx, y, ww, bounds) {
					drawHotkeyChipInto(lb, wx, wChip, pal)
					rightLimit = wx - chipGap
				}
			}
			barW := rightLimit - colStart
			if barW > 4 {
				return drawHistoryFilterBarInto(lb, colStart, barW, rectX, y, bounds, pal, vm, geom)
			}
			return 0, 0, false
		}
		stgLbl := "Staged"
		ustgLbl := "Unstaged"
		histLbl := "Hist"
		if width < 44 {
			stgLbl = "Stg"
			ustgLbl = "Unstg"
			histLbl = "H"
		}
		stgChip := HotkeyChip{Label: stgLbl, HotkeyIdx: 0, Tone: ChipIdle}
		ustgChip := HotkeyChip{Label: ustgLbl, HotkeyIdx: 0, Tone: ChipIdle}
		histChip := HotkeyChip{Label: histLbl, HotkeyIdx: 0, Tone: ChipIdle}
		if vm.ShowStaged {
			stgChip.Tone = ChipSecondary
		} else {
			ustgChip.Tone = ChipSecondary
		}
		chipGap := 2
		if width < 32 {
			chipGap = 1
		}
		if hw := histChip.Width(); rightLimit-colStart >= hw {
			hx := rightLimit - hw
			if addDrawerButton(geom, "hist:toggle", rectX+hx, y, hw, bounds) {
				drawHotkeyChipInto(lb, hx, histChip, pal)
				rightLimit = hx - chipGap
			}
		}
		if sw := stgChip.Width(); rightLimit-colStart >= sw {
			sx := rightLimit - sw
			if addDrawerButton(geom, "diff:staged", rectX+sx, y, sw, bounds) {
				drawHotkeyChipInto(lb, sx, stgChip, pal)
				rightLimit = sx - chipGap
			}
		}
		if uw := ustgChip.Width(); rightLimit-colStart >= uw {
			ux := rightLimit - uw
			if addDrawerButton(geom, "diff:unstaged", rectX+ux, y, uw, bounds) {
				drawHotkeyChipInto(lb, ux, ustgChip, pal)
				rightLimit = ux - 1
			}
		}
		branch := vm.Repo.Branch
		if vm.Repo.Detached {
			branch = "detached"
		} else if branch == "" {
			branch = "HEAD"
		}
		text := branch
		if vm.Repo.Ahead > 0 {
			text += fmt.Sprintf(" +%d", vm.Repo.Ahead)
		}
		if vm.Repo.Behind > 0 {
			text += fmt.Sprintf(" -%d", vm.Repo.Behind)
		}
		if avail := rightLimit - (colStart + 1); avail > 0 {
			lb.drawText(colStart+1, avail, text, tcell.StyleDefault.Background(bg).Foreground(pal.Text).Bold(true))
		}
	} else if width > 2 {
		dirLbl := vm.RootDir
		if dirLbl == "" {
			dirLbl = state.MaskTargetIP(vm.WorkspaceName)
		}
		if dirLbl != "" {
			lb.drawText(colStart+1, width-1, dirLbl, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
		}
	}
	return 0, 0, false
}

func drawMirroredListRowAtY(
	lb *lineBuf,
	colStart, width, y int,
	fState, cState drawerListState,
	pal config.Palette,
	vm DrawerViewModel,
	geom *DrawerGeometry,
) {
	if vm.Tab == DrawerTabFiles {
		drawFilesRowAtY(lb, colStart, width, y, fState, pal, vm, geom)
	} else {
		drawChangesRowAtY(lb, colStart, width, y, cState, pal, vm, geom)
	}
}

func drawFilesRowAtY(
	lb *lineBuf,
	colStart, width, y int,
	ls drawerListState,
	pal config.Palette,
	vm DrawerViewModel,
	geom *DrawerGeometry,
) {
	if geom.FilesListRect.Empty() || width <= 0 {
		return
	}
	rowIdx := y - geom.FilesListRect.Y
	if rowIdx < 0 || rowIdx >= geom.FilesListRect.H {
		return
	}
	bg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	contentW := width
	if (ls.hasAbove || ls.hasBelow) && width >= 4 {
		contentW = width - 1
		if rowIdx == 0 && ls.hasAbove {
			lb.setRune(colStart+width-1, '▲', tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
		} else if rowIdx == geom.FilesListRect.H-1 && ls.hasBelow {
			lb.setRune(colStart+width-1, '▼', tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
		}
	}
	if ls.count == 0 {
		if rowIdx == 0 {
			msg := "No files found"
			fg := pal.Overlay0
			if vm.Loading {
				msg, fg = "Loading files…", pal.Yellow
			} else if vm.Error != "" {
				msg, fg = "Error: "+vm.Error, pal.Red
			} else if strings.TrimSpace(vm.Filter) != "" {
				msg = "No matching files"
			}
			lb.drawText(colStart+1, maxInt(1, contentW-1), msg, tcell.StyleDefault.Background(bg).Foreground(fg))
		}
		return
	}
	idx := ls.scroll + rowIdx
	if idx < 0 || idx >= ls.count {
		return
	}
	hit := HitRow{Index: idx, Rect: layout.Rect{X: geom.FilesListRect.X, Y: y, W: geom.FilesListRect.W, H: 1}}
	geom.FilesRows = append(geom.FilesRows, hit)
	if vm.Tab == DrawerTabFiles {
		geom.ListRows = append(geom.ListRows, hit)
	}
	// Highlight selection actively only when FILES section is focused.
	subVM := vm
	if vm.Tab != DrawerTabFiles {
		subVM.Focus = DrawerFocusDetail // dim selection when CHANGES section is active
	}
	drawFileTreeRowInto(lb, colStart, contentW, idx, pal, subVM)
}

func drawChangesRowAtY(
	lb *lineBuf,
	colStart, width, y int,
	ls drawerListState,
	pal config.Palette,
	vm DrawerViewModel,
	geom *DrawerGeometry,
) {
	if geom.ChangesListRect.Empty() || width <= 0 {
		return
	}
	rowIdx := y - geom.ChangesListRect.Y
	if rowIdx < 0 || rowIdx >= geom.ChangesListRect.H {
		return
	}
	bg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	contentW := width
	if (ls.hasAbove || ls.hasBelow) && width >= 4 {
		contentW = width - 1
		if rowIdx == 0 && ls.hasAbove {
			lb.setRune(colStart+width-1, '▲', tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
		} else if rowIdx == geom.ChangesListRect.H-1 && ls.hasBelow {
			lb.setRune(colStart+width-1, '▼', tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
		}
	}
	if ls.count == 0 {
		if rowIdx == 0 {
			var msg string
			var fg tcell.Color
			if vm.HistoryMode {
				msg, fg = "No commits yet", pal.Overlay0
				if vm.HistoryLoading {
					msg, fg = "Loading commit history…", pal.Yellow
				} else if !vm.Repo.IsRepo {
					msg, fg = "Not a git repo", pal.Overlay0
				} else if strings.TrimSpace(vm.HistoryFilter) != "" {
					msg, fg = "No matching commits", pal.Overlay0
				}
			} else {
				msg, fg = "Working tree clean · press H for commit history", pal.Green
				if contentW < 46 {
					msg = "Working tree clean · H for history"
				}
				if contentW < 34 {
					msg = "Clean · H history"
				}
				if vm.Loading {
					msg, fg = "Loading git status…", pal.Yellow
				} else if !vm.Repo.IsRepo {
					msg, fg = "Not a git repo", pal.Overlay0
				}
			}
			lb.drawText(colStart+1, maxInt(1, contentW-1), msg, tcell.StyleDefault.Background(bg).Foreground(fg))
		}
		return
	}
	if vm.HistoryMode {
		idx := ls.scroll + rowIdx
		if idx < 0 || idx >= ls.count {
			return
		}
		hit := HitRow{Index: idx, Rect: layout.Rect{X: geom.ChangesListRect.X, Y: y, W: geom.ChangesListRect.W, H: 1}}
		geom.ChangesRows = append(geom.ChangesRows, hit)
		if vm.Tab == DrawerTabChanges {
			geom.ListRows = append(geom.ListRows, hit)
		}
		subVM := vm
		if vm.Tab != DrawerTabChanges {
			subVM.Focus = DrawerFocusDetail
		}
		drawHistoryRowInto(lb, colStart, contentW, idx, pal, subVM)
		return
	}
	if ls.step > 1 && rowIdx%ls.step != 0 {
		// M3 2-line Change List Tile: show relative directory path on Line 2.
		slot := rowIdx / ls.step
		idx := ls.scroll + slot
		if idx >= 0 && idx < ls.count && idx < len(vm.Repo.Files) {
			f := vm.Repo.Files[idx]
			rowBg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
			isSel := vm.Tab == DrawerTabChanges && idx == vm.ChangeSelected
			if isSel {
				rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHigh)
			}
			lb.fillRange(colStart, contentW, " ", tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
			if isSel && contentW > 0 {
				barCol := pal.Accent
				if vm.PanelFocused {
					barCol = pal.Focus
				}
				drawActiveBarInto(lb, colStart, barCol)
			}
			if slash := strings.LastIndexByte(f.Path, '/'); slash > 0 && contentW > 6 {
				dir := f.Path[:slash+1]
				dirOff := 5
				if contentW < 8 {
					dirOff = 4
				}
				lb.drawText(colStart+dirOff, contentW-dirOff-1, dir, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
			}
		}
		return
	}
	slot := rowIdx
	if ls.step > 1 {
		slot = rowIdx / ls.step
	}
	idx := ls.scroll + slot
	if idx < 0 || idx >= ls.count {
		return
	}
	hitH := 1
	if ls.step > 1 {
		hitH = minInt(ls.step, (geom.ChangesListRect.Y+geom.ChangesListRect.H)-y)
		if hitH < 1 {
			hitH = 1
		}
	}
	hit := HitRow{Index: idx, Rect: layout.Rect{X: geom.ChangesListRect.X, Y: y, W: geom.ChangesListRect.W, H: hitH}}
	geom.ChangesRows = append(geom.ChangesRows, hit)
	if vm.Tab == DrawerTabChanges {
		geom.ListRows = append(geom.ListRows, hit)
	}
	subVM := vm
	if vm.Tab != DrawerTabChanges {
		subVM.Focus = DrawerFocusDetail // dim selection when FILES section is active
	}
	drawChangeRowInto(lb, colStart, contentW, idx, pal, subVM)
}

func renderMirroredDrawerFooter(
	lb *lineBuf,
	rect layout.Rect,
	colStart, width, y int,
	bounds layout.Rect,
	pal config.Palette,
	vm DrawerViewModel,
	geom *DrawerGeometry,
	includeCollapse bool,
) {
	panelBg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	bg := m3SurfaceBg(pal, pal.PanelBg, pal.Surface)
	lb.reset(rect.W, " ", tcell.StyleDefault.Background(panelBg).Foreground(pal.Overlay1))
	if width <= 2 {
		return
	}
	lb.fillRange(colStart, width, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
	if vm.Focus == DrawerFocusFilter {
		lb.drawText(colStart+1, width-2, "type to filter · enter list · esc clear", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
		return
	}
	// M3 Supporting Pane bottom action chips matching the mockup: [Stage] [@Ref] [Edit]
	type footerChip struct {
		id   string
		chip HotkeyChip
	}
	var chips []footerChip
	if vm.Tab == DrawerTabChanges && vm.Repo.IsRepo {
		if vm.HistoryMode {
			chips = append(chips,
				footerChip{id: "hist:filter", chip: HotkeyChip{Label: "/ Filter", HotkeyIdx: -1, Tone: ChipPrimaryTonal}},
				footerChip{id: "hist:working", chip: HotkeyChip{Label: "Working", HotkeyIdx: -1, Tone: ChipIdle}},
			)
			if vm.Diff != nil && vm.DiffCommitOID != "" && !isFullCommitDiffPath(vm.Diff, vm.DiffCommitOID) && vm.DiffFileStatus != "D" {
				chips = append(chips, footerChip{id: "ref", chip: HotkeyChip{Label: "@Ref", HotkeyIdx: -1, Tone: ChipIdle}})
			}
		} else {
			stageID := "stage"
			stageLbl := "Stage"
			if vm.ShowStaged {
				stageID = "unstage"
				stageLbl = "Unstage"
			}
			chips = append(chips,
				footerChip{id: stageID, chip: HotkeyChip{Label: stageLbl, HotkeyIdx: -1, Tone: ChipPrimaryTonal}},
				footerChip{id: "hist:toggle", chip: HotkeyChip{Label: "History", HotkeyIdx: 0, Tone: ChipIdle}},
				footerChip{id: "ref", chip: HotkeyChip{Label: "@Ref", HotkeyIdx: -1, Tone: ChipIdle}},
				footerChip{id: "edit", chip: HotkeyChip{Label: "Edit", HotkeyIdx: -1, Tone: ChipIdle}},
			)
		}
	} else {
		chips = append(chips,
			footerChip{id: "filter", chip: HotkeyChip{Label: "/ Filter", HotkeyIdx: -1, Tone: ChipPrimaryTonal}},
			footerChip{id: "ref", chip: HotkeyChip{Label: "@Ref", HotkeyIdx: -1, Tone: ChipIdle}},
			footerChip{id: "edit", chip: HotkeyChip{Label: "Edit", HotkeyIdx: -1, Tone: ChipIdle}},
		)
		if vm.Machine == "" {
			chips = append(chips, footerChip{id: "put", chip: HotkeyChip{Label: "Put", HotkeyIdx: 0, Tone: ChipIdle}})
		}
	}
	cx := colStart
	endCol := colStart + width

	// Anchor collapse button at bottom-inner corner facing the center Ship pane:
	// bottom-left on Right-docked drawer (»); bottom-right on Left-docked («) or Top/Bottom bands (▴/▾).
	if includeCollapse && !vm.Mobile && width >= 4 {
		closeChip := HotkeyChip{Label: drawerCloseGlyph(vm), HotkeyIdx: -1, Tone: ChipIdle}
		cw := closeChip.Width()
		if vm.Dock == DockLeft || vm.Dock == DockTop || vm.Dock == DockBottom {
			closeX := endCol - cw
			if addDrawerButton(geom, "close", rect.X+closeX, y, cw, bounds) {
				drawHotkeyChipInto(lb, closeX, closeChip, pal)
				endCol = closeX - 1
			}
		} else {
			if addDrawerButton(geom, "close", rect.X+cx, y, cw, bounds) {
				drawHotkeyChipInto(lb, cx, closeChip, pal)
				cx += cw + 1
			}
		}
	}

	chipGap := 1
	for _, fc := range chips {
		cw := fc.chip.Width()
		if cx+cw > endCol {
			break
		}
		if addDrawerButton(geom, fc.id, rect.X+cx, y, cw, bounds) {
			drawHotkeyChipInto(lb, cx, fc.chip, pal)
		}
		cx += cw + chipGap
	}
}
