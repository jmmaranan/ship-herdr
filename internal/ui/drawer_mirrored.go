package ui

import (
	"fmt"
	"math"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/layout"
)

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

func renderMirroredDrawer(
	screen tcell.Screen,
	rect layout.Rect,
	pal config.Palette,
	vm DrawerViewModel,
) (curX, curY int, curVisible bool, geom DrawerGeometry) {
	geom = DrawerGeometry{
		Rect:    rect,
		ResizeX: -1,
		ResizeY: -1,
	}
	if screen == nil || rect.Empty() {
		return 0, 0, false, geom
	}

	dock := vm.Dock
	if dock == DockNone && !vm.Mobile {
		dock = DockRight
	}

	inner := rect
	switch dock {
	case DockRight:
		if rect.W >= 2 {
			geom.ResizeX = rect.X
			inner.X++
			inner.W--
		}
	case DockLeft:
		if rect.W >= 2 {
			geom.ResizeX = rect.X + rect.W - 1
			inner.W--
		}
	case DockTop:
		if rect.H >= 2 {
			geom.ResizeY = rect.Y + rect.H - 1
			inner.H--
		}
	case DockBottom:
		if rect.H >= 2 {
			geom.ResizeY = rect.Y
			inner.Y++
			inner.H--
		}
	}

	bg := pal.SidebarBg
	headerBg := pal.PanelBg
	baseStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Text)
	borderCol := pal.Surface1
	if vm.PanelFocused {
		borderCol = pal.Focus
	}
	borderStyle := tcell.StyleDefault.Background(bg).Foreground(borderCol)
	headerBorderStyle := tcell.StyleDefault.Background(headerBg).Foreground(borderCol)

	var lb lineBuf

	// Draw horizontal outer dock border for Top / Bottom (vertical monitor).
	if dock == DockTop && rect.H >= 2 {
		lb.reset(rect.W, "─", borderStyle)
		lb.flush(screen, rect.X, rect.Y+rect.H-1)
	} else if dock == DockBottom && rect.H >= 2 {
		lb.reset(rect.W, "─", borderStyle)
		lb.flush(screen, rect.X, rect.Y)
	}

	if inner.W <= 0 || inner.H <= 0 {
		if dock == DockLeft || dock == DockRight {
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

	colOff := inner.X - rect.X
	flushRow := func(y int, bStyle tcell.Style) {
		if dock == DockRight && rect.W >= 2 {
			lb.setRune(0, '│', bStyle)
		} else if dock == DockLeft && rect.W >= 2 {
			lb.setRune(rect.W-1, '│', bStyle)
		}
		lb.flush(screen, rect.X, y)
	}

	hasFooter := inner.H >= 4
	bodyH := inner.H
	if hasFooter {
		bodyH = inner.H - 1
	}

	// --- Case 1: Drill-in Detail View (narrow docked panel or mobile) ---
	if vm.ShowDetail && (vm.Mobile || inner.W < 72) {
		geom.DetailRect = layout.Rect{X: inner.X, Y: inner.Y, W: inner.W, H: bodyH}
		ds := prepareDetailState(vm, maxInt(0, bodyH-1))

		for r := 0; r < bodyH; r++ {
			y := inner.Y + r
			lb.reset(rect.W, " ", baseStyle)
			if r == 0 {
				// Reserve right-aligned close chip, draw detail action bar in remaining width.
				barW := inner.W
				closeChip := HotkeyChip{Label: "✕", HotkeyIdx: -1, Tone: ChipIdle}
				cw := closeChip.Width()
				if barW >= cw+6 {
					cx := colOff + inner.W - cw
					if addDrawerButton(&geom, "close", rect.X+cx, y, cw, inner) {
						lb.fillRange(colOff, inner.W, " ", tcell.StyleDefault.Background(headerBg).Foreground(pal.Subtext0))
						drawHotkeyChipInto(&lb, cx, closeChip, pal)
						barW = inner.W - cw - 1
					}
				}
				drawDetailActionBarInto(&lb, colOff, barW, inner.X, y, inner, pal, vm, &geom)
				flushRow(y, headerBorderStyle)
			} else {
				drawDetailBodyRowInto(&lb, colOff, inner.W, inner.X, y, r-1, ds, pal, vm, &geom)
				flushRow(y, borderStyle)
			}
		}
		if hasFooter {
			renderMirroredDrawerFooter(&lb, rect, colOff, inner.W, pal, vm, true)
			flushRow(inner.Y+inner.H-1, headerBorderStyle)
		}
		return 0, 0, false, geom
	}

	// --- Case 2: Wide Side-by-Side (Detail open on wide desktop or wide vertical band >= 72 cols) ---
	if vm.ShowDetail && !vm.Mobile && inner.W >= 72 {
		listW := int(math.Round(float64(inner.W) * 0.38))
		if listW < 26 {
			listW = 26
		}
		if maxListW := inner.W - 26; listW > maxListW {
			listW = maxListW
		}
		detailW := inner.W - listW - 1

		// Row 0: Unified panel header on left + detail action bar (plus [✕]) on right.
		// Render left region (listW) and right region (detailW) row by row.
		listBounds := layout.Rect{X: inner.X, Y: inner.Y, W: listW, H: bodyH}
		detailBounds := layout.Rect{X: inner.X + listW + 1, Y: inner.Y, W: detailW, H: bodyH}
		geom.DetailRect = detailBounds

		if vm.PanelMode == "tabbed" {
			geom.ListRect = insetListTopPad(layout.Rect{X: listBounds.X, Y: listBounds.Y + 2, W: listBounds.W, H: maxInt(0, listBounds.H-2)})
			if vm.Tab == DrawerTabFiles {
				geom.FilesListRect = geom.ListRect
			} else {
				geom.ChangesListRect = geom.ListRect
			}
		} else {
			computeSplitColumnRects(listBounds, vm, &geom)
		}

		fState := prepareFilesListState(vm, geom.FilesListRect.H)
		cState := prepareChangesListState(vm, geom.ChangesListRect.H)
		dState := prepareDetailState(vm, maxInt(0, detailBounds.H-1))

		splitCol := colOff + listW
		detailStart := splitCol + 1

		for r := 0; r < bodyH; r++ {
			y := inner.Y + r
			lb.reset(rect.W, " ", baseStyle)

			// Left side: split or tabbed list row.
			if vm.PanelMode == "tabbed" {
				if r == 0 {
					drawTabbedHeaderInto(&lb, colOff, listW, rect.X, y, listBounds, pal, vm, &geom, false)
				} else if r == 1 {
					cx, cy, cv := drawTabbedContextInto(&lb, colOff, listW, rect.X, y, listBounds, pal, vm, &geom)
					if cv {
						curX, curY, curVisible = cx, cy, true
					}
				} else {
					drawMirroredListRowAtY(&lb, colOff, listW, y, fState, cState, pal, vm, &geom)
				}
			} else {
				cx, cy, cv := drawSplitColumnRowAtY(&lb, colOff, listW, rect.X, y, listBounds, fState, cState, pal, vm, &geom, false)
				if cv {
					curX, curY, curVisible = cx, cy, true
				}
			}

			// Center vertical divider.
			divStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Surface1)
			if vm.PanelFocused && vm.Focus == DrawerFocusDetail {
				divStyle = tcell.StyleDefault.Background(bg).Foreground(pal.Focus)
			}
			lb.setRune(splitCol, '│', divStyle)

			// Right side: detail action bar (row 0) + detail body (row >= 1).
			if r == 0 {
				barW := detailW
				closeChip := HotkeyChip{Label: "✕", HotkeyIdx: -1, Tone: ChipIdle}
				cw := closeChip.Width()
				if barW >= cw+6 {
					cx := detailStart + detailW - cw
					if addDrawerButton(&geom, "close", rect.X+cx, y, cw, detailBounds) {
						lb.fillRange(detailStart, detailW, " ", tcell.StyleDefault.Background(headerBg).Foreground(pal.Subtext0))
						drawHotkeyChipInto(&lb, cx, closeChip, pal)
						barW = detailW - cw - 1
					}
				}
				drawDetailActionBarInto(&lb, detailStart, barW, detailBounds.X, y, detailBounds, pal, vm, &geom)
			} else {
				drawDetailBodyRowInto(&lb, detailStart, detailW, detailBounds.X, y, r-1, dState, pal, vm, &geom)
			}

			rowBorder := borderStyle
			if r == 0 {
				rowBorder = headerBorderStyle
			}
			flushRow(y, rowBorder)
		}

		if hasFooter {
			renderMirroredDrawerFooter(&lb, rect, colOff, inner.W, pal, vm, false)
			flushRow(inner.Y+inner.H-1, headerBorderStyle)
		}
		return curX, curY, curVisible, geom
	}

	// --- Case 3: Tabbed List Only (!ShowDetail && PanelMode == "tabbed") ---
	if vm.PanelMode == "tabbed" {
		bodyBounds := layout.Rect{X: inner.X, Y: inner.Y, W: inner.W, H: bodyH}
		listRect := insetListTopPad(layout.Rect{X: inner.X, Y: inner.Y + 2, W: inner.W, H: maxInt(0, bodyH-2)})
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
			if r == 0 {
				drawTabbedHeaderInto(&lb, colOff, inner.W, rect.X, y, bodyBounds, pal, vm, &geom, true)
				flushRow(y, headerBorderStyle)
			} else if r == 1 {
				cx, cy, cv := drawTabbedContextInto(&lb, colOff, inner.W, rect.X, y, bodyBounds, pal, vm, &geom)
				if cv {
					curX, curY, curVisible = cx, cy, true
				}
				flushRow(y, borderStyle)
			} else {
				drawMirroredListRowAtY(&lb, colOff, inner.W, y, fState, cState, pal, vm, &geom)
				flushRow(y, borderStyle)
			}
		}
		if hasFooter {
			renderMirroredDrawerFooter(&lb, rect, colOff, inner.W, pal, vm, false)
			flushRow(inner.Y+inner.H-1, headerBorderStyle)
		}
		return curX, curY, curVisible, geom
	}

	// --- Case 4: Mirrored Split List (FILES + CHANGES) ---
	bodyBounds := layout.Rect{X: inner.X, Y: inner.Y, W: inner.W, H: bodyH}

	// 4a. Vertical-monitor horizontal split band (FILES Left | CHANGES Right).
	if (dock == DockTop || dock == DockBottom) && inner.W >= 44 && bodyH >= 3 {
		ratio := vm.SplitRatio
		if ratio < 0.2 || ratio > 0.8 {
			ratio = 0.50
		}
		filesW := int(math.Round(float64(inner.W) * ratio))
		if filesW < 20 {
			filesW = 20
		}
		if filesW > inner.W-22 {
			filesW = inner.W - 22
		}
		changesW := inner.W - filesW - 1
		geom.DividerVertical = true
		geom.DividerRect = layout.Rect{X: inner.X + filesW, Y: inner.Y, W: 1, H: bodyH}
		geom.FilesListRect = insetListTopPad(layout.Rect{X: inner.X, Y: inner.Y + 2, W: filesW, H: maxInt(0, bodyH-2)})
		geom.ChangesListRect = insetListTopPad(layout.Rect{X: inner.X + filesW + 1, Y: inner.Y + 1, W: changesW, H: maxInt(0, bodyH-1)})
		if vm.Tab == DrawerTabFiles {
			geom.ListRect = geom.FilesListRect
		} else {
			geom.ListRect = geom.ChangesListRect
		}

		fState := prepareFilesListState(vm, geom.FilesListRect.H)
		cState := prepareChangesListState(vm, geom.ChangesListRect.H)
		filesBounds := layout.Rect{X: inner.X, Y: inner.Y, W: filesW, H: bodyH}
		changesBounds := layout.Rect{X: inner.X + filesW + 1, Y: inner.Y, W: changesW, H: bodyH}
		divCol := colOff + filesW
		chgCol := divCol + 1
		scrollCueStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true)

		for r := 0; r < bodyH; r++ {
			y := inner.Y + r
			lb.reset(rect.W, " ", baseStyle)

			// Left: FILES header (r==0), filter bar (r==1), file tree (r>=2).
			if r == 0 {
				drawSplitFilesHeaderInto(&lb, colOff, filesW, rect.X, y, filesBounds, pal, vm, &geom, false)
			} else if r == 1 {
				cx, cy, cv := drawFilesFilterBarInto(&lb, colOff, filesW, rect.X, y, filesBounds, pal, vm, &geom, false)
				if cv {
					curX, curY, curVisible = cx, cy, true
				}
			} else {
				drawFilesRowAtY(&lb, colOff, filesW, y, fState, pal, vm, &geom)
			}

			// Vertical divider between FILES and CHANGES.
			ch := '│'
			stDiv := borderStyle
			if r == 2 && fState.hasAbove {
				ch, stDiv = '▲', scrollCueStyle
			} else if r == bodyH-1 && fState.hasBelow {
				ch, stDiv = '▼', scrollCueStyle
			}
			lb.setRune(divCol, ch, stDiv)

			// Right: CHANGES header (r==0) + controls, changed files list (r>=1).
			if r == 0 {
				drawSplitChangesHeaderInto(&lb, chgCol, changesW, rect.X, y, changesBounds, pal, vm, &geom, true)
			} else {
				drawChangesRowAtY(&lb, chgCol, changesW, y, cState, pal, vm, &geom)
			}

			flushRow(y, borderStyle)
		}

		if hasFooter {
			renderMirroredDrawerFooter(&lb, rect, colOff, inner.W, pal, vm, false)
			flushRow(inner.Y+inner.H-1, headerBorderStyle)
		}
		return curX, curY, curVisible, geom
	}

	// 4b. Vertical column split (Left, Right, or Mobile): FILES top, draggable divider, CHANGES bottom.
	// Exact mirror of SPACES + HERD!
	computeSplitColumnRects(bodyBounds, vm, &geom)
	fState := prepareFilesListState(vm, geom.FilesListRect.H)
	cState := prepareChangesListState(vm, geom.ChangesListRect.H)

	for r := 0; r < bodyH; r++ {
		y := inner.Y + r
		lb.reset(rect.W, " ", baseStyle)
		cx, cy, cv := drawSplitColumnRowAtY(&lb, colOff, inner.W, rect.X, y, bodyBounds, fState, cState, pal, vm, &geom, true)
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
		renderMirroredDrawerFooter(&lb, rect, colOff, inner.W, pal, vm, false)
		flushRow(inner.Y+inner.H-1, headerBorderStyle)
	}
	return curX, curY, curVisible, geom
}

func computeSplitColumnRects(bounds layout.Rect, vm DrawerViewModel, geom *DrawerGeometry) {
	if bounds.Empty() {
		return
	}
	ratio := vm.SplitRatio
	if ratio < 0.15 || ratio > 0.85 {
		ratio = 0.55
	}
	// Reserve row 0 (FILES header) + row 1 (filter bar).
	if bounds.H < 6 {
		geom.FilesListRect = layout.Rect{X: bounds.X, Y: bounds.Y + 1, W: bounds.W, H: maxInt(0, bounds.H-1)}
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
	geom.FilesListRect = insetListTopPad(layout.Rect{X: bounds.X, Y: bounds.Y + 2, W: bounds.W, H: maxInt(0, filesTotalH-2)})
	geom.DividerRect = layout.Rect{X: bounds.X, Y: bounds.Y + filesTotalH, W: bounds.W, H: 1}
	geom.ChangesListRect = insetListTopPad(layout.Rect{X: bounds.X, Y: bounds.Y + filesTotalH + 1, W: bounds.W, H: maxInt(0, bounds.H-filesTotalH-1)})
	if vm.Tab == DrawerTabChanges {
		geom.ListRect = geom.ChangesListRect
	} else {
		geom.ListRect = geom.FilesListRect
	}
}

func prepareFilesListState(vm DrawerViewModel, h int) drawerListState {
	step := vm.effectiveRowStep()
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

func prepareChangesListState(vm DrawerViewModel, h int) drawerListState {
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
) (int, int, bool) {
	if y == bounds.Y {
		drawSplitFilesHeaderInto(lb, colStart, width, rectX, y, bounds, pal, vm, geom, includeClose)
		return 0, 0, false
	}
	if !geom.DividerRect.Empty() && y == geom.DividerRect.Y {
		drawSplitChangesDividerInto(lb, colStart, width, rectX, y, bounds, pal, vm, geom)
		return 0, 0, false
	}
	if y == bounds.Y+1 && !geom.FilesListRect.Empty() && geom.FilesListRect.Y >= bounds.Y+2 {
		return drawFilesFilterBarInto(lb, colStart, width, rectX, y, bounds, pal, vm, geom, false)
	}
	if !geom.FilesListRect.Empty() && y >= geom.FilesListRect.Y && y < geom.FilesListRect.Y+geom.FilesListRect.H {
		drawFilesRowAtY(lb, colStart, width, y, fState, pal, vm, geom)
		return 0, 0, false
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
) {
	bg := pal.SidebarBg
	lb.fillRange(colStart, width, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))
	rightLimit := colStart + width

	if includePanelControls {
		closeChip := HotkeyChip{Label: "✕", HotkeyIdx: -1, Tone: ChipIdle}
		if cw := closeChip.Width(); rightLimit-colStart >= cw {
			cx := rightLimit - cw
			if addDrawerButton(geom, "close", rectX+cx, y, cw, bounds) {
				drawHotkeyChipInto(lb, cx, closeChip, pal)
				rightLimit = cx - 1
			}
		}
		modeKeyIdx := -1
		if vm.PanelFocused {
			modeKeyIdx = 0
		}
		modeChip := HotkeyChip{Label: "⊟", HotkeyIdx: modeKeyIdx, Tone: ChipIdle}
		if mw := modeChip.Width(); rightLimit-colStart >= mw {
			mx := rightLimit - mw
			if addDrawerButton(geom, "mode:toggle", rectX+mx, y, mw, bounds) {
				drawHotkeyChipInto(lb, mx, modeChip, pal)
				rightLimit = mx - 1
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
				rightLimit = rx - 1
			}
		}
	}

	dotTone := ChipIdle
	if vm.IncludeHidden {
		dotTone = ChipActive
	}
	dotChip := HotkeyChip{Label: ".dot", HotkeyIdx: 0, Tone: dotTone, Compact: width < 32}
	if dw := dotChip.Width(); rightLimit-colStart >= dw+7 {
		dx := rightLimit - dw
		if addDrawerButton(geom, "hidden", rectX+dx, y, dw, bounds) {
			drawHotkeyChipInto(lb, dx, dotChip, pal)
			rightLimit = dx - 1
		}
	}

	hdrCol := pal.Overlay1
	if vm.Tab == DrawerTabFiles && vm.Focus != DrawerFocusDetail {
		if vm.PanelFocused {
			hdrCol = pal.Focus
		} else {
			hdrCol = pal.Subtext0
		}
	}
	avail := rightLimit - (colStart + 1)
	if avail > 0 {
		title := "FILES"
		if vm.FilesTruncated && avail >= 10 {
			title = "FILES+"
		}
		lb.drawText(colStart+1, avail, title, tcell.StyleDefault.Background(bg).Foreground(hdrCol).Bold(true))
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
	bg := pal.SidebarBg
	divStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Surface1)
	lb.fillRange(colStart, width, "─", divStyle)

	rightLimit := colStart + width
	if vm.Repo.IsRepo {
		compact := width < 32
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
				rightLimit = sx - 1
			}
		}
		if uw := uChip.Width(); rightLimit-colStart >= uw+2 {
			ux := rightLimit - uw
			if addDrawerButton(geom, "diff:unstaged", rectX+ux, y, uw, bounds) {
				drawHotkeyChipInto(lb, ux, uChip, pal)
				rightLimit = ux - 1
			}
		}
	}

	lbl := fmt.Sprintf(" CHANGES (%d) ", len(vm.Repo.Files))
	if vm.Repo.IsRepo && vm.Repo.Branch != "" {
		cand := fmt.Sprintf(" CHANGES (%d) · %s ", len(vm.Repo.Files), vm.Repo.Branch)
		if runewidth.StringWidth(cand) < rightLimit-colStart-1 {
			lbl = cand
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
) {
	bg := pal.SidebarBg
	lb.fillRange(colStart, width, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))
	rightLimit := colStart + width

	if includePanelControls {
		closeChip := HotkeyChip{Label: "✕", HotkeyIdx: -1, Tone: ChipIdle}
		if cw := closeChip.Width(); rightLimit-colStart >= cw {
			cx := rightLimit - cw
			if addDrawerButton(geom, "close", rectX+cx, y, cw, bounds) {
				drawHotkeyChipInto(lb, cx, closeChip, pal)
				rightLimit = cx - 1
			}
		}
		modeKeyIdx := -1
		if vm.PanelFocused {
			modeKeyIdx = 0
		}
		modeChip := HotkeyChip{Label: "⊟", HotkeyIdx: modeKeyIdx, Tone: ChipIdle}
		if mw := modeChip.Width(); rightLimit-colStart >= mw {
			mx := rightLimit - mw
			if addDrawerButton(geom, "mode:toggle", rectX+mx, y, mw, bounds) {
				drawHotkeyChipInto(lb, mx, modeChip, pal)
				rightLimit = mx - 1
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
				rightLimit = rx - 1
			}
		}
	}

	if vm.Repo.IsRepo {
		compact := rightLimit-colStart < 24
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
				rightLimit = sx - 1
			}
		}
		if uw := uChip.Width(); rightLimit-colStart >= uw+2 {
			ux := rightLimit - uw
			if addDrawerButton(geom, "diff:unstaged", rectX+ux, y, uw, bounds) {
				drawHotkeyChipInto(lb, ux, uChip, pal)
				rightLimit = ux - 1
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
	lbl := fmt.Sprintf("CHANGES (%d)", len(vm.Repo.Files))
	if vm.Repo.IsRepo && vm.Repo.Branch != "" {
		cand := fmt.Sprintf("CHANGES (%d) · ⎇ %s", len(vm.Repo.Files), vm.Repo.Branch)
		if runewidth.StringWidth(cand) < rightLimit-colStart-1 {
			lbl = cand
		}
	}
	if avail := rightLimit - (colStart + 1); avail > 0 {
		lb.drawText(colStart+1, avail, lbl, tcell.StyleDefault.Background(bg).Foreground(hdrCol).Bold(true))
	}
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
	bg := pal.SidebarBg
	lb.fillRange(colStart, width, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))
	rightLimit := colStart + width

	if includeHiddenChip {
		dotTone := ChipIdle
		if vm.IncludeHidden {
			dotTone = ChipActive
		}
		dotChip := HotkeyChip{Label: ".dot", HotkeyIdx: 0, Tone: dotTone, Compact: width < 30}
		if dw := dotChip.Width(); rightLimit-colStart >= dw+4 {
			dx := rightLimit - dw
			if addDrawerButton(geom, "hidden", rectX+dx, y, dw, bounds) {
				drawHotkeyChipInto(lb, dx, dotChip, pal)
				rightLimit = dx - 1
			}
		}
	}

	filterW := rightLimit - (colStart + 1)
	if filterW <= 0 {
		return 0, 0, false
	}
	filterBg := pal.Surface0
	slashCol := pal.Accent
	if vm.PanelFocused && vm.Focus == DrawerFocusFilter {
		filterBg = pal.SelectionBg
		slashCol = pal.Focus
	}
	_ = addDrawerButton(geom, "filter", rectX+colStart+1, y, filterW, bounds)
	lb.fillRange(colStart+1, filterW, " ", tcell.StyleDefault.Background(filterBg).Foreground(pal.Text))
	lb.drawText(colStart+1, minInt(2, filterW), "/ ", tcell.StyleDefault.Background(filterBg).Foreground(slashCol).Bold(true))
	textStart := colStart + 3
	textAvail := filterW - 2
	if textAvail > 0 {
		if vm.Filter == "" {
			if vm.Focus != DrawerFocusFilter {
				lb.drawText(textStart, textAvail, "filter files", tcell.StyleDefault.Background(filterBg).Foreground(pal.Overlay0))
			}
		} else {
			shown := tailToWidth(vm.Filter, textAvail)
			lb.drawText(textStart, textAvail, shown, tcell.StyleDefault.Background(filterBg).Foreground(pal.Text))
		}
	}
	if vm.Focus == DrawerFocusFilter {
		cursorOff := 2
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

func drawTabbedHeaderInto(
	lb *lineBuf,
	colStart, width, rectX, y int,
	bounds layout.Rect,
	pal config.Palette,
	vm DrawerViewModel,
	geom *DrawerGeometry,
	includeClose bool,
) {
	bg := pal.PanelBg
	lb.fillRange(colStart, width, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))
	rightLimit := colStart + width

	if includeClose {
		closeChip := HotkeyChip{Label: "✕", HotkeyIdx: -1, Tone: ChipIdle}
		if cw := closeChip.Width(); rightLimit-colStart >= cw {
			cx := rightLimit - cw
			if addDrawerButton(geom, "close", rectX+cx, y, cw, bounds) {
				drawHotkeyChipInto(lb, cx, closeChip, pal)
				rightLimit = cx - 1
			}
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
			rightLimit = mx - 1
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
			rightLimit = rx - 1
		}
	}

	filesLbl := " FILES "
	changesLbl := fmt.Sprintf(" CHANGES(%d) ", len(vm.Repo.Files))
	if rightLimit-colStart < runewidth.StringWidth(filesLbl)+runewidth.StringWidth(changesLbl)+2 {
		filesLbl = " FLS "
		changesLbl = fmt.Sprintf(" CHG(%d) ", len(vm.Repo.Files))
	}
	activeStyle := tcell.StyleDefault.Background(pal.Surface1).Foreground(pal.Text).Bold(true)
	if vm.PanelFocused {
		activeStyle = tcell.StyleDefault.Background(pal.Focus).Foreground(pal.FocusFg).Bold(true)
	}
	inactiveStyle := tcell.StyleDefault.Background(pal.Surface0).Foreground(pal.Subtext0)

	tx := colStart + 1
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
	bg := pal.SidebarBg
	lb.fillRange(colStart, width, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))
	rightLimit := colStart + width
	if vm.Repo.IsRepo {
		stgLbl := "Staged"
		ustgLbl := "Unstaged"
		if width < 38 {
			stgLbl = "Stg"
			ustgLbl = "Unstg"
		}
		stgChip := HotkeyChip{Label: stgLbl, HotkeyIdx: 0, Tone: ChipIdle}
		ustgChip := HotkeyChip{Label: ustgLbl, HotkeyIdx: 0, Tone: ChipIdle}
		if vm.ShowStaged {
			stgChip.Tone = ChipPrimary
		} else {
			ustgChip.Tone = ChipPrimary
		}
		if sw := stgChip.Width(); rightLimit-colStart >= sw {
			sx := rightLimit - sw
			if addDrawerButton(geom, "diff:staged", rectX+sx, y, sw, bounds) {
				drawHotkeyChipInto(lb, sx, stgChip, pal)
				rightLimit = sx - 1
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
		text := "⎇ " + branch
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
			dirLbl = vm.WorkspaceName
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
	bg := pal.SidebarBg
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
	if ls.step > 1 && rowIdx%ls.step != 0 {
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
	bg := pal.SidebarBg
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
			msg := "Working tree clean"
			fg := pal.Green
			if vm.Loading {
				msg, fg = "Loading git status…", pal.Yellow
			} else if !vm.Repo.IsRepo {
				msg, fg = "Not a git repo", pal.Overlay0
			}
			lb.drawText(colStart+1, maxInt(1, contentW-1), msg, tcell.StyleDefault.Background(bg).Foreground(fg))
		}
		return
	}
	if ls.step > 1 && rowIdx%ls.step != 0 {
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
	hit := HitRow{Index: idx, Rect: layout.Rect{X: geom.ChangesListRect.X, Y: y, W: geom.ChangesListRect.W, H: 1}}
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
	colStart, width int,
	pal config.Palette,
	vm DrawerViewModel,
	inDrillIn bool,
) {
	bg := pal.PanelBg
	lb.reset(rect.W, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
	if width <= 2 {
		return
	}
	var hint string
	switch {
	case vm.Focus == DrawerFocusFilter:
		hint = "type to filter · enter list · esc clear"
	case inDrillIn && vm.Tab == DrawerTabChanges:
		if width < 44 {
			hint = "↑↓ · [/] · s · @ · e · esc"
		} else {
			hint = "↑↓ scroll · [/] hunk · s stage · @ ref · e edit · esc back"
		}
	case inDrillIn:
		if width < 44 {
			hint = "↑↓ · @ ref · e edit · esc"
		} else {
			hint = "↑↓ scroll · @ insert ref · e $EDITOR · esc back"
		}
	case vm.Tab == DrawerTabChanges:
		if width < 44 {
			hint = "enter diff · s · tab · m · q"
		} else {
			hint = "enter diff · s stage · tab section · m split/tab · @ ref · q close"
		}
	default:
		if width < 44 {
			hint = "enter open · / · tab · m · q"
		} else {
			hint = "enter open · / filter · tab section · m split/tab · @ ref · q close"
		}
	}
	lb.drawText(colStart+1, width-2, hint, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
}
