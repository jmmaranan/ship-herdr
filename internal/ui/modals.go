package ui

import (
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

// RenderModal renders whichever modal overlay is active, returning the hardware cursor
// position (x, y, visible) if the modal has an active text prompt plus its clickable geometry.
func RenderModal(
	screen tcell.Screen,
	full layout.Rect,
	st *state.AppState,
	cfg config.Config,
	pal config.Palette,
	km *config.Keymap,
	now time.Time,
) (curX, curY int, curVisible bool, mg ModalGeometry) {
	m := st.Modal
	if m == nil || m.Kind == state.ModalNone {
		return 0, 0, false, ModalGeometry{}
	}
	// Apply Material 3 scrim dimming over underlying terminal cells before drawing dialog or sheet.
	dimScreenScrim(screen, full, pal)
	layoutMode := cfg.LayoutMode
	if st != nil && st.LayoutMode != "" {
		layoutMode = st.LayoutMode
	}
	isMobile := IsMobileViewport(full.W, full.H, layoutMode)
	switch m.Kind {
	case state.ModalNavigator:
		return renderNavigatorModal(screen, full, st, m, cfg, pal)
	case state.ModalHelp:
		return renderHelpModal(screen, full, m, pal, km)
	case state.ModalSettings:
		return renderSettingsModal(screen, full, m, cfg, pal)
	case state.ModalInput:
		return renderInputModal(screen, full, m, pal)
	case state.ModalNewWorkspace:
		return renderNewWorkspaceModal(screen, full, m, pal)
	case state.ModalConfirm:
		mg = renderConfirmModal(screen, full, m, pal)
		return 0, 0, false, mg
	case state.ModalMachines:
		mg = renderMachinesModal(screen, full, st, m, pal)
		return 0, 0, false, mg
	case state.ModalWorktrees:
		mg = renderWorktreesModal(screen, full, st, m, pal)
		return 0, 0, false, mg
	case state.ModalNewWorktree:
		return renderNewWorktreeModal(screen, full, st, m, pal)
	case state.ModalLauncher:
		return renderLauncherModal(screen, full, st, m, cfg, pal)
	case state.ModalPalette:
		return renderPaletteModal(screen, full, m, pal)
	case state.ModalPaneTransfer:
		return renderPaneTransferModal(screen, full, st, m, cfg, pal)
	case state.ModalUpdate:
		mg = renderUpdateModal(screen, full, st, pal)
		return 0, 0, false, mg
	case state.ModalShipMenu:
		mg = renderShipMenuModal(screen, full, st, isMobile, pal)
		return 0, 0, false, mg
	case state.ModalRowActions:
		mg = renderRowActionsModal(screen, full, m, isMobile, pal)
		return 0, 0, false, mg
	case state.ModalTabList:
		mg = renderTabListModal(screen, full, st, m, cfg, pal)
		return 0, 0, false, mg
	case state.ModalPaneList:
		mg = renderPaneListModal(screen, full, st, m, cfg, pal)
		return 0, 0, false, mg
	case state.ModalCoreHealth:
		mg = renderCoreHealthModal(screen, full, m, pal)
		return 0, 0, false, mg
	case state.ModalBoard:
		return renderBoardModal(screen, full, st, m, cfg, isMobile, pal, now)
	case state.ModalPicker:
		return renderPickerModal(screen, full, m, pal)
	case state.ModalReport:
		return renderReportModal(screen, full, m, pal)
	case state.ModalInbox:
		mg = renderInboxModal(screen, full, st, m, isMobile, pal, now)
		return 0, 0, false, mg
	}
	return 0, 0, false, ModalGeometry{}
}

// modalChromeH is the vertical chrome reserved by drawBox when r.H >= 6:
// top sub-cell padding (▁) + title row + bottom sub-cell padding/gap (▔) + bottom pad (1).
const modalChromeH = 4

// mobileModalRect sizes a modal on mobile viewports: full width with a 4-cell margin
// on left and right, and height auto-fitted to desiredH (capped to leave a 4-cell
// top/bottom margin so the dialog hugs its content without giant blank gaps).
func mobileModalRect(full layout.Rect, desiredH int) layout.Rect {
	mx := 4
	if full.W < 24 {
		mx = maxInt(0, (full.W-16)/2)
	}
	my := 4
	if full.H < 18 {
		my = maxInt(0, (full.H-10)/2)
	}
	w := full.W - 2*mx
	if w < 1 {
		w = full.W
		mx = 0
	}
	maxH := full.H - 2*my
	if maxH < 1 {
		maxH = full.H
		my = 0
	}
	h := desiredH
	if h <= 0 || h > maxH {
		h = maxH
	}
	minH := minInt(maxH, 6)
	if h < minH {
		h = minH
	}
	return layout.Rect{
		X: full.X + (full.W-w)/2,
		Y: full.Y + (full.H-h)/2,
		W: w,
		H: h,
	}
}

// anchoredModalRect positions a desktop popover modal near (AnchorX, AnchorY) — directly
// below the clicked dropdown arrow (flipping above if it would overflow the bottom edge)
// and clamped inside full. Falls back to centeredRect on mobile or when unanchored.
func anchoredModalRect(full layout.Rect, maxW, desiredH int, m *state.ModalState) layout.Rect {
	if m == nil || !m.HasAnchor || (full.W > 0 && full.W < 80) {
		return centeredRect(full, maxW, desiredH)
	}
	w := minInt(maxW, maxInt(20, full.W-2))
	if w > full.W {
		w = full.W
	}
	maxH := maxInt(6, full.H-2)
	h := desiredH
	if h <= 0 || h > maxH {
		h = maxH
	}
	if h > full.H {
		h = full.H
	}
	x := m.AnchorX - w/2
	if x+w > full.X+full.W-1 {
		x = full.X + full.W - 1 - w
	}
	if x < full.X+1 {
		x = full.X + 1
	}
	y := m.AnchorY + 1
	maxBottom := full.Y + full.H - 1 // keep status bar visible
	if maxBottom <= full.Y {
		maxBottom = full.Y + full.H
	}
	if y+h > maxBottom {
		if m.AnchorY-h >= full.Y {
			y = m.AnchorY - h
		} else {
			y = maxBottom - h
		}
	}
	if y < full.Y {
		y = full.Y
	}
	return layout.Rect{X: x, Y: y, W: w, H: h}
}

func centeredRect(full layout.Rect, maxW, desiredH int) layout.Rect {
	isMobile := full.W > 0 && full.W < 80
	if isMobile {
		return mobileModalRect(full, desiredH)
	}
	hMargin := 6
	vMargin := 4
	if full.H <= 16 {
		vMargin = 0
	} else if full.H <= 24 {
		vMargin = 2
	}
	w := full.W - hMargin
	if w > maxW {
		w = maxW
	}
	if w < 24 {
		w = minInt(full.W, 24)
	}
	h := full.H - vMargin
	if desiredH > 0 && h > desiredH {
		h = desiredH
	}
	if h < 7 {
		h = minInt(full.H, 7)
	}
	return layout.Rect{
		X: full.X + (full.W-w)/2,
		Y: full.Y + (full.H-h)/2,
		W: w,
		H: h,
	}
}

// modalListRowStep returns the per-item vertical pitch for scrollable modal lists:
// 3 rows on mobile (1 top pad + centered text + 1 bottom pad) when space allows, 1 row on desktop.
func modalListRowStep(full layout.Rect, listH int) int {
	if full.W < 80 && listH >= 6 {
		return 3
	}
	return 1
}

// modalRowPitch returns the preferred row height for auto-fitting modal boxes before drawBox runs.
func modalRowPitch(full layout.Rect, itemCount int) int {
	if full.W < 80 && itemCount > 0 {
		return 3
	}
	if itemCount > 0 && itemCount <= 6 {
		return 3
	}
	return 1
}

func modalFooter(boxW int, wide, compact string) string {
	if boxW < 64 && compact != "" {
		return compact
	}
	return wide
}

func modalBodyBg(pal config.Palette) tcell.Color {
	return m3SurfaceBg(pal, pal.PanelBg, pal.Surface)
}

func drawBox(screen tcell.Screen, r layout.Rect, title, footer string, pal config.Palette) (layout.Rect, ModalGeometry) {
	sw, _ := screen.Size()
	mg := ModalGeometry{Box: r, DesktopCtrl: sw >= 80}
	bg := modalBodyBg(pal)
	headerBg := m3SurfaceBg(pal, pal.ActiveRowBg, pal.SurfaceHigh)
	fillStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Text)

	if r.W < 2 || r.H < 2 {
		fillRect(screen, r, ' ', fillStyle)
		return r, mg
	}

	// Sub-cell (~1-2px) vertical title bar padding using Unicode 1/8 block elements:
	//   r.Y   : '▁' (lower 1/8 block in headerBg over dimmed scrim bg) = ~2px top padding
	//   r.Y+1 : centered title text in headerBg
	//   r.Y+2 : '▔' (upper 1/8 block in headerBg over modalBodyBg) = ~2px bottom padding + breathing gap
	// Falls back cleanly to a 1-row title bar on ultra-short boxes (r.H < 6).
	useSubCellPad := r.H >= 6
	hdrH := 1
	titleY := r.Y
	if useSubCellPad {
		hdrH = 3
		titleY = r.Y + 1
		for x := r.X; x < r.X+r.W; x++ {
			_, _, existSt, _ := screen.GetContent(x, r.Y)
			_, existBg, _ := existSt.Decompose()
			screen.SetContent(x, r.Y, '▁', nil, tcell.StyleDefault.Background(existBg).Foreground(headerBg))
		}
		fillRect(screen, layout.Rect{X: r.X, Y: r.Y + 1, W: r.W, H: 1}, ' ', tcell.StyleDefault.Background(headerBg).Foreground(pal.Text))
		fillRect(screen, layout.Rect{X: r.X, Y: r.Y + 2, W: r.W, H: 1}, '▔', tcell.StyleDefault.Background(bg).Foreground(headerBg))
		if r.H > 3 {
			fillRect(screen, layout.Rect{X: r.X, Y: r.Y + 3, W: r.W, H: r.H - 3}, ' ', fillStyle)
		}
	} else {
		fillRect(screen, r, ' ', fillStyle)
		fillRect(screen, layout.Rect{X: r.X, Y: r.Y, W: r.W, H: 1}, ' ', tcell.StyleDefault.Background(headerBg).Foreground(pal.Text))
	}

	hdrPadX := 0
	if r.W >= 8 {
		hdrPadX = 1
	}

	if title != "" {
		leftMin := r.X + hdrPadX
		rightMax := r.X + r.W - hdrPadX
		maxTitleW := rightMax - leftMin
		if maxTitleW > 0 {
			shown := title
			if runewidth.StringWidth(shown) > maxTitleW {
				shown = truncateRunewidth(shown, maxTitleW)
			}
			tw := runewidth.StringWidth(shown)
			tx := r.X + (r.W-tw)/2
			if tx < leftMin {
				tx = leftMin
			}
			if tx+tw > rightMax {
				tx = maxInt(leftMin, rightMax-tw)
			}
			drawText(screen, tx, titleY, maxTitleW, shown, tcell.StyleDefault.Background(headerBg).Foreground(pal.Text).Bold(true))
		}
	}

	// Body inner rect with horizontal padding + 1 row bottom pad (row r.Y+2 '▔' already provides top breathing gap).
	_ = footer
	padX := 0
	if r.W >= 16 {
		padX = 2
	} else if r.W >= 6 {
		padX = 1
	}
	gapBelow := 0
	padBot := 0
	if useSubCellPad {
		padBot = 1
	} else if r.H >= hdrH+2 {
		padBot = 1
	}
	innerY := r.Y + hdrH + gapBelow
	innerH := maxInt(0, r.H-hdrH-gapBelow-padBot)
	return layout.Rect{X: r.X + padX, Y: innerY, W: maxInt(0, r.W-2*padX), H: innerH}, mg
}

type modalActionBtn struct {
	id   string
	chip HotkeyChip
}

// modalFooterBarLayout computes a vertically centered bottom action bar inside inner.
// Because drawBox reserves padBot=1 row below inner, placing the horizontal divider at
// barY-2 leaves 1 blank row above barY and 1 blank row below barY (vertically centered).
func modalFooterBarLayout(inner layout.Rect, minBodyH int) (barH, ruleY, barY int) {
	if inner.H >= minBodyH+3 {
		barY = inner.Y + inner.H - 1
		return 3, barY - 2, barY
	}
	if inner.H >= minBodyH+2 {
		barY = inner.Y + inner.H - 1
		return 2, barY - 1, barY
	}
	if inner.H >= minBodyH+1 {
		return 1, -1, inner.Y + inner.H - 1
	}
	if inner.H >= 2 {
		return 1, -1, inner.Y + inner.H - 1
	}
	return 0, -1, -1
}

// modalCloseBtn returns the standard bottom-right dismiss chip:
// "[esc Close]" on desktop and "[Close]" on mobile (via modalChip).
func modalCloseBtn() modalActionBtn {
	return modalActionBtn{"close", HotkeyChip{KeyHint: "esc", Label: "Close", HotkeyIdx: -1, Tone: ChipIdle}}
}

func isModalDismissID(id string) bool {
	switch id {
	case "close", "cancel", "wt:cancel", "model:cancel", "update:later":
		return true
	}
	return false
}

// drawModalActionBar draws the optional horizontal divider and action buttons with 1-cell spacing.
// Any trailing dismiss button (Close / Cancel / Back / Later) is pinned to the lower-right first so
// it stays consistently positioned and is never dropped on narrow mobile viewports.
func drawModalActionBar(
	screen tcell.Screen,
	inner layout.Rect,
	ruleY, barY int,
	pal config.Palette,
	mg *ModalGeometry,
	buttons []modalActionBtn,
) {
	bg := modalBodyBg(pal)
	if ruleY >= inner.Y && ruleY < inner.Y+inner.H {
		for x := inner.X; x < inner.X+inner.W; x++ {
			screen.SetContent(x, ruleY, '─', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Surface1))
		}
	}
	if barY < inner.Y || barY >= inner.Y+inner.H {
		return
	}
	bx := inner.X
	maxX := inner.X + inner.W
	// Auto-compact chips when the full bar exceeds inner.W so narrow phone widths keep all actions + Close.
	autoCompact := false
	if len(buttons) > 0 {
		totalW := 0
		for i, b := range buttons {
			c := b.chip
			if mg != nil {
				c = modalChip(*mg, c)
			}
			totalW += c.Width()
			if i > 0 {
				totalW++
			}
		}
		if totalW > inner.W {
			autoCompact = true
		}
	}
	chipFor := func(c HotkeyChip) HotkeyChip {
		if autoCompact {
			c.Compact = true
		}
		return c
	}
	if n := len(buttons); n > 0 && isModalDismissID(buttons[n-1].id) {
		dismiss := buttons[n-1]
		dChip := chipFor(dismiss.chip)
		resolved := dChip
		if mg != nil {
			resolved = modalChip(*mg, resolved)
		}
		if cw := resolved.Width(); cw > 0 && maxX-cw >= bx {
			dismissX := maxX - cw
			drawModalHotkeyChip(screen, dismissX, barY, maxX, dChip, pal, dismiss.id, mg)
			maxX = dismissX - 1
			buttons = buttons[:n-1]
		}
	}
	for _, b := range buttons {
		if cw := drawModalHotkeyChip(screen, bx, barY, maxX, chipFor(b.chip), pal, b.id, mg); cw > 0 {
			bx += cw + 1
		}
	}
}

func modalFooterBarLayoutMulti(inner layout.Rect, minBodyH, numRows int) (barH, ruleY, barStartY int) {
	if numRows <= 1 {
		return modalFooterBarLayout(inner, minBodyH)
	}
	if inner.H >= minBodyH+numRows+2 {
		barStartY = inner.Y + inner.H - numRows
		return numRows + 2, barStartY - 2, barStartY
	}
	if inner.H >= minBodyH+numRows+1 {
		barStartY = inner.Y + inner.H - numRows
		return numRows + 1, barStartY - 1, barStartY
	}
	if inner.H >= numRows+1 {
		barStartY = inner.Y + inner.H - numRows
		return numRows, -1, barStartY
	}
	if inner.H >= 2 {
		return numRows, -1, maxInt(inner.Y, inner.Y+inner.H-numRows)
	}
	return 0, -1, -1
}

func layoutWrappedModalActionBar(
	innerW int,
	desktopCtrl bool,
	buttons []modalActionBtn,
) (rows [][]modalActionBtn, dismiss *modalActionBtn, autoCompact bool) {
	if innerW <= 0 || len(buttons) == 0 {
		return nil, nil, false
	}
	wrap := func(compact bool) ([][]modalActionBtn, *modalActionBtn) {
		mg := ModalGeometry{DesktopCtrl: desktopCtrl}
		chipW := func(c HotkeyChip) int {
			if compact {
				c.Compact = true
			}
			return modalChip(mg, c).Width()
		}
		var dis *modalActionBtn
		rest := buttons
		if n := len(buttons); n > 0 && isModalDismissID(buttons[n-1].id) {
			d := buttons[n-1]
			dis = &d
			rest = buttons[:n-1]
		}
		var out [][]modalActionBtn
		var cur []modalActionBtn
		curW := 0
		for _, b := range rest {
			cw := chipW(b.chip)
			if cw <= 0 {
				continue
			}
			need := cw
			if len(cur) > 0 {
				need++
			}
			if len(cur) > 0 && curW+need > innerW {
				out = append(out, cur)
				cur = []modalActionBtn{b}
				curW = cw
			} else {
				cur = append(cur, b)
				curW += need
			}
		}
		if len(cur) > 0 {
			out = append(out, cur)
		}
		if dis != nil {
			dw := chipW(dis.chip)
			if len(out) == 0 {
				out = [][]modalActionBtn{nil}
			} else {
				lastW := 0
				for i, b := range out[len(out)-1] {
					if i > 0 {
						lastW++
					}
					lastW += chipW(b.chip)
				}
				if lastW > 0 && lastW+1+dw > innerW {
					out = append(out, nil)
				}
			}
		}
		return out, dis
	}
	rows, dismiss = wrap(false)
	// Compact chips on narrow/mobile screens when wrapping would otherwise eat too much vertical list space.
	if !desktopCtrl && len(rows) > 2 {
		cRows, cDis := wrap(true)
		if len(cRows) < len(rows) {
			return cRows, cDis, true
		}
	}
	return rows, dismiss, false
}

// drawWrappedModalActionBar renders action chips across as many rows as needed so no button is
// silently clipped off the right edge, pinning the trailing dismiss chip to the bottom-right corner.
func drawWrappedModalActionBar(
	screen tcell.Screen,
	inner layout.Rect,
	ruleY, barStartY int,
	pal config.Palette,
	mg *ModalGeometry,
	buttons []modalActionBtn,
) {
	bg := modalBodyBg(pal)
	if ruleY >= inner.Y && ruleY < inner.Y+inner.H {
		for x := inner.X; x < inner.X+inner.W; x++ {
			screen.SetContent(x, ruleY, '─', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Surface1))
		}
	}
	if barStartY < inner.Y || barStartY >= inner.Y+inner.H {
		return
	}
	desktopCtrl := false
	if mg != nil {
		desktopCtrl = mg.DesktopCtrl
	}
	rows, dismiss, autoCompact := layoutWrappedModalActionBar(inner.W, desktopCtrl, buttons)
	chipFor := func(c HotkeyChip) HotkeyChip {
		if autoCompact {
			c.Compact = true
		}
		return c
	}
	maxX := inner.X + inner.W
	for ri, row := range rows {
		y := barStartY + ri
		if y < inner.Y || y >= inner.Y+inner.H {
			break
		}
		rowMaxX := maxX
		if ri == len(rows)-1 && dismiss != nil {
			dChip := chipFor(dismiss.chip)
			resolved := dChip
			if mg != nil {
				resolved = modalChip(*mg, resolved)
			}
			if cw := resolved.Width(); cw > 0 && rowMaxX-cw >= inner.X {
				dismissX := rowMaxX - cw
				drawModalHotkeyChip(screen, dismissX, y, rowMaxX, dChip, pal, dismiss.id, mg)
				rowMaxX = dismissX - 1
			}
		}
		bx := inner.X
		for _, b := range row {
			c := chipFor(b.chip)
			resolved := c
			if mg != nil {
				resolved = modalChip(*mg, resolved)
			}
			cw := resolved.Width()
			if cw <= 0 {
				continue
			}
			if bx > inner.X && bx+cw > rowMaxX {
				break
			}
			if drawn := drawModalHotkeyChip(screen, bx, y, rowMaxX, c, pal, b.id, mg); drawn > 0 {
				bx += drawn + 1
			}
		}
	}
}

func renderInputModal(
	screen tcell.Screen,
	full layout.Rect,
	m *state.ModalState,
	pal config.Palette,
) (int, int, bool, ModalGeometry) {
	box := centeredRect(full, 68, 12)
	inner, mg := drawBox(screen, box, state.MaskTargetIP(m.Title), modalFooter(box.W, "enter confirm  esc cancel", "enter ok · esc"), pal)
	if inner.Empty() {
		return 0, 0, false, mg
	}
	bg := modalBodyBg(pal)
	if m.Prompt != "" {
		drawText(screen, inner.X, inner.Y, inner.W, state.MaskTargetIP(m.Prompt), tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))
	}
	fieldY := inner.Y + 2
	if inner.H <= 3 {
		if m.Prompt != "" && inner.H >= 2 {
			fieldY = inner.Y + 1
		} else {
			fieldY = inner.Y
		}
	}
	if fieldY >= inner.Y+inner.H {
		fieldY = inner.Y
	}
	fillRect(screen, layout.Rect{X: inner.X, Y: fieldY, W: inner.W, H: 1}, ' ', tcell.StyleDefault.Background(pal.Surface0))
	drawText(screen, inner.X+1, fieldY, maxInt(1, inner.W-2), m.Query, tcell.StyleDefault.Background(pal.Surface0).Foreground(pal.Text))
	curX := inner.X + 1 + runewidth.StringWidth(m.Query)
	if curX >= inner.X+inner.W {
		curX = inner.X + inner.W - 1
	}
	if barH, ruleY, barY := modalFooterBarLayout(inner, 3); barH > 0 && barY > fieldY {
		drawModalActionBar(screen, inner, ruleY, barY, pal, &mg, []modalActionBtn{
			{"ok", HotkeyChip{KeyHint: "↵", Label: "OK", HotkeyIdx: -1, Tone: ChipPrimary}},
			{"cancel", HotkeyChip{KeyHint: "esc", Label: "Cancel", HotkeyIdx: -1, Tone: ChipIdle}},
		})
	}
	return curX, fieldY, true, mg
}

func renderConfirmModal(screen tcell.Screen, full layout.Rect, m *state.ModalState, pal config.Palette) ModalGeometry {
	estW := minInt(64, maxInt(24, full.W-8)) - 4
	estLines := len(wrapTextLines(state.MaskTargetIP(m.ConfirmMessage), maxInt(16, estW), 8))
	desiredH := modalChromeH + maxInt(2, estLines+1) + 3
	box := centeredRect(full, 64, maxInt(11, desiredH))
	inner, mg := drawBox(screen, box, state.MaskTargetIP(m.Title), modalFooter(box.W, "y confirm  n/esc cancel  tab/←→ select", "y · n/esc"), pal)
	if inner.Empty() {
		return mg
	}
	bg := modalBodyBg(pal)
	avail := inner.W
	actionBarH, actionRuleY, actionBarY := modalFooterBarLayout(inner, 2)
	msgRows := maxInt(1, inner.H-actionBarH)
	lines := wrapTextLines(state.MaskTargetIP(m.ConfirmMessage), avail, msgRows)
	startY := inner.Y
	if len(lines) < msgRows {
		startY = inner.Y + (msgRows-len(lines))/2
	}
	for i, line := range lines {
		if startY+i >= inner.Y+msgRows {
			break
		}
		drawText(screen, inner.X, startY+i, inner.W, line, tcell.StyleDefault.Background(bg).Foreground(pal.Text).Bold(true))
	}
	if actionBarH > 0 {
		// Safe default: Selected == 0 focuses Cancel; Selected == 1 focuses Confirm.
		cancelTone := ChipActive
		confirmTone := ChipDanger
		if m.Selected == 1 {
			cancelTone = ChipIdle
			confirmTone = ChipDangerFill
		}
		drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, []modalActionBtn{
			{"confirm", HotkeyChip{KeyHint: "y", Label: "Confirm", HotkeyIdx: -1, Tone: confirmTone}},
			{"cancel", HotkeyChip{KeyHint: "n", Label: "Cancel", HotkeyIdx: -1, Tone: cancelTone}},
		})
	}
	return mg
}

func wrapTextLines(s string, maxW, maxLines int) []string {
	if maxW <= 0 || maxLines <= 0 {
		return nil
	}
	if runewidth.StringWidth(s) <= maxW || maxLines == 1 {
		return []string{s}
	}
	words := strings.Fields(s)
	if len(words) == 0 {
		return nil
	}
	var out []string
	cur := words[0]
	for _, w := range words[1:] {
		if runewidth.StringWidth(cur)+1+runewidth.StringWidth(w) <= maxW {
			cur += " " + w
			continue
		}
		out = append(out, cur)
		cur = w
		if len(out) == maxLines-1 {
			break
		}
	}
	if len(out) < maxLines {
		// Append any remaining words onto the last line so drawText can ellipsize cleanly.
		used := 0
		for _, ln := range out {
			used += len(strings.Fields(ln))
		}
		if used < len(words) {
			out = append(out, strings.Join(words[used:], " "))
		}
	}
	return out
}

// dialogRowLayout chooses a clean vertically-centered row pitch (3-row centered cells when all
// items fit comfortably, falling back to 1-row scrollable cells for long lists). Because modals
// auto-fit their height to their content, yOffset is always 0 (no void gap below the title bar).
func dialogRowLayout(itemCount, listH int) (rowH, yOffset, visible int) {
	if itemCount <= 0 || listH <= 0 {
		return 1, 0, 0
	}
	if itemCount*3 <= listH {
		return 3, 0, itemCount
	}
	if itemCount <= listH {
		return 1, 0, itemCount
	}
	return 1, 0, listH
}
