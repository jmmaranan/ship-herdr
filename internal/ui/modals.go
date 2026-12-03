package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/programs"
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
	case state.ModalTemplates:
		mg = renderTemplatesModal(screen, full, st, m, pal)
		return 0, 0, false, mg
	case state.ModalLauncher:
		return renderLauncherModal(screen, full, st, m, cfg, pal)
	case state.ModalPalette:
		return renderPaletteModal(screen, full, m, pal)
	case state.ModalNotifications:
		return renderNotificationsModal(screen, full, st, m, cfg, pal)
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
		mg = renderBoardModal(screen, full, st, m, cfg, pal, now)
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
	//   r.Y+1 : centered title text + ✕ close button in headerBg
	//   r.Y+2 : '▔' (upper 1/8 block in headerBg over modalBodyBg) = ~2px bottom padding + breathing gap
	// Falls back cleanly to a 1-row title bar on ultra-short boxes (r.H < 6).
	useSubCellPad := r.H >= 6
	hdrH := 1
	titleY := r.Y
	closeHitH := 1
	if useSubCellPad {
		hdrH = 3
		titleY = r.Y + 1
		closeHitH = 3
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

	closeStartX := r.X + r.W - hdrPadX
	if r.W >= 12 {
		cw := 3
		cx := r.X + r.W - hdrPadX - cw
		if cx < r.X+1 {
			cx = r.X + r.W - cw
		}
		drawText(screen, cx, titleY, cw, " ✕ ", tcell.StyleDefault.Background(headerBg).Foreground(pal.Subtext0).Bold(true))
		mg.Buttons = append(mg.Buttons, ModalButtonHit{
			ID:   "close",
			Rect: layout.Rect{X: cx, Y: r.Y, W: cw, H: closeHitH},
		})
		closeStartX = cx - 1
	}
	if title != "" {
		leftMin := r.X + hdrPadX
		maxTitleW := closeStartX - leftMin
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
			if tx+tw > closeStartX {
				tx = maxInt(leftMin, closeStartX-tw)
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
	return 0, -1, -1
}

// drawModalActionBar draws the optional horizontal divider and left-aligned action buttons
// with 1-cell spacing between buttons.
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
	for _, b := range buttons {
		if cw := drawModalHotkeyChip(screen, bx, barY, maxX, b.chip, pal, b.id, mg); cw > 0 {
			bx += cw + 1
		}
	}
}

func renderPaneTransferModal(
	screen tcell.Screen,
	full layout.Rect,
	st *state.AppState,
	m *state.ModalState,
	cfg config.Config,
	pal config.Palette,
) (int, int, bool, ModalGeometry) {
	mode := m.Extra
	if mode != "join" {
		mode = "move"
	}
	title := m.Title
	if title == "" {
		if mode == "join" {
			title = "Join Pane Into Current Tab"
		} else {
			title = "Move Pane"
		}
	}
	splitLabel := "vertical"
	if m.LaunchTarget == "horizontal" {
		splitLabel = "horizontal"
	}
	items := st.BuildPaneTransferItems(mode, m.Query)
	pitch := modalRowPitch(full, len(items))
	if full.W >= 80 {
		pitch = 1
	}
	desiredH := modalChromeH + 2 + maxInt(1, len(items))*pitch
	box := centeredRect(full, 78, minInt(24, desiredH))
	footer := modalFooter(box.W, "↑↓ move  tab split:"+splitLabel+"  enter/click apply  esc close", "↑↓ · tab dir · enter · esc")
	inner, mg := drawBox(screen, box, title, footer, pal)
	if inner.Empty() {
		return 0, 0, false, mg
	}
	bg := modalBodyBg(pal)

	// Prompt line with clickable split-direction toggle chip on the right.
	dirChip := HotkeyChip{Label: "split: " + splitLabel, HotkeyIdx: -1, Tone: ChipActive}
	chipW := dirChip.Width()
	queryRight := inner.X + inner.W - 1
	if inner.W >= chipW+14 {
		cx := inner.X + inner.W - chipW
		drawModalHotkeyChip(screen, cx, inner.Y, inner.X+inner.W, dirChip, pal, "pane:split_dir", &mg)
		queryRight = cx - 2
	}
	promptPrefix := " / "
	drawText(screen, inner.X, inner.Y, 3, promptPrefix, tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
	maxQ := queryRight - (inner.X + 3)
	if maxQ > 0 {
		drawText(screen, inner.X+3, inner.Y, maxQ, m.Query, tcell.StyleDefault.Background(bg).Foreground(pal.Text))
	}
	curX := inner.X + 3 + runewidth.StringWidth(m.Query)
	if curX > queryRight {
		curX = queryRight
	}
	if curX < inner.X+3 {
		curX = inner.X + 3
	}
	curY := inner.Y

	if inner.H > 1 {
		for x := inner.X; x < inner.X+inner.W; x++ {
			screen.SetContent(x, inner.Y+1, '─', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Surface1))
		}
	}

	listY := inner.Y + 2
	listH := inner.H - 2
	if listH <= 0 {
		return curX, curY, true, mg
	}
	sel := m.Selected
	if sel >= len(items) {
		sel = len(items) - 1
	}
	if sel < 0 {
		sel = 0
	}
	step := modalListRowStep(full, listH)
	slots := VisibleRowSlots(listH, step)
	if slots < 1 {
		slots = 1
	}
	top := m.Scroll
	if sel < top {
		top = sel
	}
	if sel >= top+slots {
		top = sel - slots + 1
	}
	if top > len(items)-slots {
		top = len(items) - slots
	}
	if top < 0 {
		top = 0
	}
	m.Scroll = top

	if len(items) == 0 {
		drawText(screen, inner.X+2, listY, inner.W-4, "no matching targets", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		return curX, curY, true, mg
	}

	listBottom := listY + listH
	for slot := 0; slot < slots && top+slot < len(items); slot++ {
		idx := top + slot
		it := items[idx]
		y := listY + slot*step
		rowBg := bg
		if idx == sel {
			rowBg = pal.SelectionBg
		}
		hitH := minInt(step, listBottom-y)
		if hitH < 1 {
			hitH = 1
		}
		textY := y + hitH/2
		rowRect := layout.Rect{X: inner.X, Y: y, W: inner.W, H: hitH}
		mg.Rows = append(mg.Rows, HitRow{Index: idx, Rect: rowRect})
		fillRect(screen, rowRect, ' ', tcell.StyleDefault.Background(rowBg))
		x := inner.X + 1

		dot, dotCol := StatusDotForWordStyled(it.Status, false, cfg.StatusIndicators, pal)
		screen.SetContent(x, textY, dot, nil, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
		x += 2

		if it.HasProgram {
			if icon := it.Program.Icon(programs.IconStyle(cfg.IconStyle)); icon != 0 {
				iconCol := it.Program.Color
				if iconCol == tcell.ColorDefault {
					iconCol = pal.Overlay1
				}
				screen.SetContent(x, textY, icon, nil, tcell.StyleDefault.Background(rowBg).Foreground(iconCol))
				x += 2
			}
		}

		kindW := 5
		kindTag := fmt.Sprintf("%-4s", it.Kind)
		switch it.Kind {
		case "break":
			kindTag = "brk "
		case "workspace":
			kindTag = "ws  "
		case "tab":
			kindTag = "tab "
		case "pane":
			kindTag = "pane"
		}
		if inner.W < 46 {
			kindW = 3
			kindTag = strings.TrimSpace(kindTag)
			if len(kindTag) > 2 {
				kindTag = kindTag[:2]
			}
		}
		drawText(screen, x, textY, kindW, kindTag, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
		x += kindW

		rem := inner.X + inner.W - x - 1
		if rem > 0 {
			lblStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Text)
			if idx == sel {
				lblStyle = lblStyle.Bold(true)
			}
			lblW := runewidth.StringWidth(it.Label)
			drawText(screen, x, textY, rem, it.Label, lblStyle)
			if it.Sublabel != "" && rem-lblW > 3 {
				subX := x + lblW + 2
				subMax := inner.X + inner.W - subX - 1
				if subMax > 0 {
					drawText(screen, subX, textY, subMax, it.Sublabel, tcell.StyleDefault.Background(rowBg).Foreground(pal.Subtext0))
				}
			}
		}
	}
	return curX, curY, true, mg
}

func renderNavigatorModal(
	screen tcell.Screen,
	full layout.Rect,
	st *state.AppState,
	m *state.ModalState,
	cfg config.Config,
	pal config.Palette,
) (int, int, bool, ModalGeometry) {
	items := st.BuildNavigatorItems(m.Query)
	pitch := 1
	if full.W < 80 {
		pitch = 3
	}
	desiredH := modalChromeH + 2 + maxInt(1, len(items))*pitch
	box := centeredRect(full, 78, minInt(24, desiredH))
	inner, mg := drawBox(screen, box, "Session Navigator", modalFooter(box.W, "↑↓ move  enter/click jump  esc close", "↑↓ · tap/enter · esc"), pal)
	if inner.Empty() {
		return 0, 0, false, mg
	}
	bg := modalBodyBg(pal)
	// Prompt line.
	promptPrefix := " / "
	drawText(screen, inner.X, inner.Y, 3, promptPrefix, tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
	drawText(screen, inner.X+3, inner.Y, inner.W-4, m.Query, tcell.StyleDefault.Background(bg).Foreground(pal.Text))
	curX := inner.X + 3 + runewidth.StringWidth(m.Query)
	if curX >= inner.X+inner.W {
		curX = inner.X + inner.W - 1
	}
	curY := inner.Y

	// Rule line.
	if inner.H > 1 {
		for x := inner.X; x < inner.X+inner.W; x++ {
			screen.SetContent(x, inner.Y+1, '─', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Surface1))
		}
	}

	listY := inner.Y + 2
	listH := inner.H - 2
	if listH <= 0 {
		return curX, curY, true, mg
	}
	sel := m.Selected
	if sel >= len(items) {
		sel = len(items) - 1
	}
	if sel < 0 {
		sel = 0
	}
	step := modalListRowStep(full, listH)
	slots := VisibleRowSlots(listH, step)
	if slots < 1 {
		slots = 1
	}
	top := m.Scroll
	if sel < top {
		top = sel
	}
	if sel >= top+slots {
		top = sel - slots + 1
	}
	if top > len(items)-slots {
		top = len(items) - slots
	}
	if top < 0 {
		top = 0
	}
	m.Scroll = top

	if len(items) == 0 {
		drawText(screen, inner.X+2, listY, inner.W-4, "no matches", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		return curX, curY, true, mg
	}

	listBottom := listY + listH
	for slot := 0; slot < slots && top+slot < len(items); slot++ {
		idx := top + slot
		it := items[idx]
		y := listY + slot*step
		rowBg := bg
		if idx == sel {
			rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHighest)
		}
		hitH := minInt(step, listBottom-y)
		if hitH < 1 {
			hitH = 1
		}
		textY := y + hitH/2
		mg.Rows = append(mg.Rows, HitRow{Index: idx, Rect: layout.Rect{X: inner.X, Y: y, W: inner.W, H: hitH}})
		fillRect(screen, layout.Rect{X: inner.X, Y: y, W: inner.W, H: hitH}, ' ', tcell.StyleDefault.Background(rowBg))
		if idx == sel {
			for dy := 0; dy < hitH; dy++ {
				putActiveBar(screen, inner.X, y+dy, pal.Accent)
			}
		}
		x := inner.X + 2

		dot, dotCol := StatusDotForWordStyled(it.Status, false, cfg.StatusIndicators, pal)
		screen.SetContent(x, textY, dot, nil, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
		x += 2

		if it.HasProgram {
			if icon := it.Program.Icon(programs.IconStyle(cfg.IconStyle)); icon != 0 {
				iconCol := it.Program.Color
				if iconCol == tcell.ColorDefault {
					iconCol = pal.Overlay1
				}
				screen.SetContent(x, textY, icon, nil, tcell.StyleDefault.Background(rowBg).Foreground(iconCol))
				x += 2
			}
		}

		kindW := 5
		kindTag := fmt.Sprintf("%-4s", it.Kind)
		if inner.W < 46 {
			kindW = 3
			switch it.Kind {
			case "workspace":
				kindTag = "ws"
			case "terminal":
				kindTag = "lv"
			default:
				kindTag = "pn"
			}
		} else if it.Kind == "workspace" {
			kindTag = "ws  "
		} else if it.Kind == "terminal" {
			kindTag = "live"
		}
		drawText(screen, x, textY, kindW, kindTag, tcell.StyleDefault.Background(rowBg).Foreground(pal.Mauve))
		x += kindW

		sub := ""
		if it.Sublabel != "" {
			sub = "  " + it.Sublabel
		}
		lblStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Text)
		if idx == sel {
			lblStyle = lblStyle.Bold(true)
		}
		lw := runewidth.StringWidth(it.Label)
		avail := inner.X + inner.W - x - 1
		drawText(screen, x, textY, avail, it.Label, lblStyle)
		if sub != "" && lw < avail {
			drawText(screen, x+lw, textY, avail-lw, sub, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
		}
	}

	return curX, curY, true, mg
}

// HelpDisplayLine represents one row (section header or bindable action) in the Keybindings modal.
type HelpDisplayLine struct {
	Header     bool
	Title      string
	EntryIndex int
	Entry      config.HelpEntry
}

// BuildHelpDisplay builds the filtered display lines and flat selectable entries for ModalHelp.
func BuildHelpDisplay(km *config.Keymap, query string) ([]HelpDisplayLine, []config.HelpEntry) {
	groups := config.FilterHelpGroups(km.HelpGroups(), query)
	var lines []HelpDisplayLine
	var entries []config.HelpEntry
	for _, g := range groups {
		lines = append(lines, HelpDisplayLine{Header: true, Title: strings.ToUpper(g.Title), EntryIndex: -1})
		for _, e := range g.Entries {
			idx := len(entries)
			entries = append(entries, e)
			lines = append(lines, HelpDisplayLine{EntryIndex: idx, Entry: e})
		}
	}
	return lines, entries
}

func renderHelpModal(
	screen tcell.Screen,
	full layout.Rect,
	m *state.ModalState,
	pal config.Palette,
	km *config.Keymap,
) (int, int, bool, ModalGeometry) {
	box := centeredRect(full, 84, 28)
	title := "Keybindings"
	if m.KeysDirty {
		title = "Keybindings *"
	}
	footer := modalFooter(box.W, "type to filter  ↑↓ select  enter rebind  ctrl+r reset  ctrl+s save  esc close", "/ filter · enter rebind · ^s save · esc")
	if m.CaptureKey {
		if m.PendingSpec != "" {
			footer = modalFooter(box.W, "enter override conflict  esc cancel", "enter override · esc")
		} else {
			footer = modalFooter(box.W, "press new key  ctrl+d direct  backspace unbind  esc cancel", "press key · esc cancel")
		}
	}
	inner, mg := drawBox(screen, box, title, footer, pal)
	if inner.Empty() {
		return 0, 0, false, mg
	}
	bg := modalBodyBg(pal)
	drawText(screen, inner.X, inner.Y, 3, " / ", tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
	if m.Query == "" {
		drawText(screen, inner.X+3, inner.Y, inner.W-4, "filter keybindings…", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
	} else {
		drawText(screen, inner.X+3, inner.Y, inner.W-4, m.Query, tcell.StyleDefault.Background(bg).Foreground(pal.Text))
	}
	curX := inner.X + 3 + runewidth.StringWidth(m.Query)
	if curX >= inner.X+inner.W {
		curX = inner.X + inner.W - 1
	}

	if inner.H > 1 {
		for x := inner.X; x < inner.X+inner.W; x++ {
			screen.SetContent(x, inner.Y+1, '─', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Surface1))
		}
	}

	lines, entries := BuildHelpDisplay(km, m.Query)
	actionBarH, actionRuleY, actionBarY := modalFooterBarLayout(inner, 4)
	listY := inner.Y + 2
	listH := inner.H - 2 - actionBarH
	if listH < 0 {
		listH = 0
	}
	mg.ListH = listH

	sel := m.Selected
	if sel >= len(entries) {
		sel = len(entries) - 1
	}
	if sel < 0 {
		sel = 0
	}
	m.Selected = sel

	selLine := -1
	for i, ln := range lines {
		if !ln.Header && ln.EntryIndex == sel {
			selLine = i
			break
		}
	}
	top := m.Scroll
	if selLine >= 0 && listH > 0 {
		if selLine < top {
			top = selLine
			// Keep section header directly above the first item visible when possible.
			if top > 0 && lines[top-1].Header {
				top--
			}
		}
		if selLine >= top+listH {
			top = selLine - listH + 1
		}
	}
	if top > len(lines)-listH {
		top = len(lines) - listH
	}
	if top < 0 {
		top = 0
	}
	m.Scroll = top

	keyColW := 28
	if inner.W < 64 {
		keyColW = maxInt(10, minInt(22, inner.W*2/5))
	}
	for row := 0; row < listH && top+row < len(lines); row++ {
		ln := lines[top+row]
		y := listY + row
		if ln.Header {
			drawText(screen, inner.X+1, y, inner.W-2, ln.Title, tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
			continue
		}
		isSel := ln.EntryIndex == sel
		rowBg := bg
		if isSel {
			rowBg = pal.SelectionBg
		}
		rowRect := layout.Rect{X: inner.X, Y: y, W: inner.W, H: 1}
		mg.Rows = append(mg.Rows, HitRow{Index: ln.EntryIndex, Rect: rowRect})
		fillRect(screen, rowRect, ' ', tcell.StyleDefault.Background(rowBg))
		if isSel {
			putActiveBar(screen, inner.X, y, pal.Accent)
		}
		keyStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Yellow)
		lblStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Text)
		if isSel {
			keyStyle = keyStyle.Bold(true)
			lblStyle = lblStyle.Bold(true)
		}
		drawText(screen, inner.X+2, y, keyColW, ln.Entry.Keys, keyStyle)
		rightW := inner.W - keyColW - 4
		if rightW > 0 {
			drawText(screen, inner.X+2+keyColW+1, y, rightW, ln.Entry.Label, lblStyle)
		}
	}

	if actionBarH > 0 {
		barY := actionBarY
		if actionRuleY >= inner.Y {
			for x := inner.X; x < inner.X+inner.W; x++ {
				screen.SetContent(x, actionRuleY, '─', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Surface1))
			}
		}
		maxX := inner.X + inner.W
		if m.CaptureKey {
			if m.PendingSpec != "" {
				// Conflict override prompt.
				barBg := pal.Surface0
				fillRect(screen, layout.Rect{X: inner.X, Y: barY, W: inner.W, H: 1}, ' ', tcell.StyleDefault.Background(barBg))
				// Place Override / Cancel chips on the right, conflict message on the left.
				overChip := modalChip(mg, HotkeyChip{Label: "Override", HotkeyIdx: -1, Tone: ChipDangerFill})
				cancelChip := modalChip(mg, HotkeyChip{Label: "Cancel", HotkeyIdx: -1, Tone: ChipIdle})
				btnStart := maxX - cancelChip.Width() - overChip.Width() - 1
				if btnStart < inner.X+10 {
					btnStart = inner.X + 10
				}
				msg := fmt.Sprintf(" %s conflicts with %s", m.PendingSpec, m.ConflictSummary)
				drawText(screen, inner.X, barY, btnStart-inner.X-1, msg, tcell.StyleDefault.Background(barBg).Foreground(pal.Yellow).Bold(true))
				bx := btnStart
				bx += drawModalHotkeyChip(screen, bx, barY, maxX, overChip, pal, "override", &mg)
				bx++
				drawModalHotkeyChip(screen, bx, barY, maxX, cancelChip, pal, "cancel", &mg)
			} else {
				barBg := pal.Surface0
				fillRect(screen, layout.Rect{X: inner.X, Y: barY, W: inner.W, H: 1}, ' ', tcell.StyleDefault.Background(barBg))
				modeTag := "prefix+KEY"
				if m.CaptureField == "prefix" {
					modeTag = "direct"
				} else if m.CaptureDirect {
					modeTag = "direct"
				}
				cancelChip := modalChip(mg, HotkeyChip{Label: "Cancel", HotkeyIdx: -1, Tone: ChipIdle})
				dTone := ChipIdle
				if m.CaptureDirect {
					dTone = ChipPrimary
				}
				directChip := modalChip(mg, HotkeyChip{Label: "Direct", HotkeyIdx: 0, Tone: dTone})
				directW := 0
				if m.CaptureField != "prefix" && inner.W >= 44 {
					directW = directChip.Width() + 1
				}
				btnStart := maxX - cancelChip.Width() - directW
				prompt := fmt.Sprintf(" Press key for %s (%s)…", m.CaptureLabel, modeTag)
				drawText(screen, inner.X, barY, maxInt(4, btnStart-inner.X-1), prompt, tcell.StyleDefault.Background(barBg).Foreground(pal.Accent).Bold(true))
				bx := btnStart
				if directW > 0 {
					bx += drawModalHotkeyChip(screen, bx, barY, maxX, directChip, pal, "toggle_direct", &mg)
					bx++
				}
				drawModalHotkeyChip(screen, bx, barY, maxX, cancelChip, pal, "cancel", &mg)
			}
			return 0, 0, false, mg
		}

		// Standard action chips: Rebind, Reset, Save / Save* (left-aligned, 1-cell spacing).
		saveChip := HotkeyChip{Label: "Save", HotkeyIdx: 0, Tone: ChipSuccess}
		if m.KeysDirty {
			saveChip = HotkeyChip{Label: "Save*", HotkeyIdx: 0, Tone: ChipSuccessFill}
		}
		drawModalActionBar(screen, inner, -1, barY, pal, &mg, []modalActionBtn{
			{"rebind", HotkeyChip{Label: "Rebind", HotkeyIdx: -1, Tone: ChipPrimary}},
			{"reset", HotkeyChip{Label: "Reset", HotkeyIdx: 0, Tone: ChipIdle}},
			{"save", saveChip},
		})
	}
	return curX, inner.Y, true, mg
}

// SettingsRow lists one editable row in the interactive Settings modal.
type SettingsRow struct {
	Key   string
	Label string
	Value string
}

func BuildSettingsRows(cfg config.Config) []SettingsRow {
	boolStr := func(b bool) string {
		if b {
			return "on"
		}
		return "off"
	}
	themeDisplay := cfg.Theme
	if config.IsDynamicOmarchyTheme(cfg.Theme) {
		if omName := config.OmarchyThemeName(); omName != "" {
			if cfg.Theme == "auto" {
				themeDisplay = "auto (omarchy: " + omName + ")"
			} else {
				themeDisplay = "omarchy (" + omName + ")"
			}
		} else if cfg.Theme == "auto" {
			themeDisplay = "auto (catppuccin)"
		}
	}
	return []SettingsRow{
		{"theme", "Theme", themeDisplay},
		{"focus_color", "Focus color", cfg.FocusColor},
		{"row_density", "Row spacing", cfg.RowDensity},
		{"icon_style", "Agent icons", cfg.IconStyle},
		{"status_indicators", "Status indicators", cfg.StatusIndicators},
		{"animate_spinner", "Working spinner", boolStr(cfg.AnimateSpinner)},
		{"notifications", "Desktop alerts", cfg.Notifications},
		{"bell_on_alert", "Alert bell", boolStr(cfg.BellOnAlert)},
		{"layout_mode", "Layout mode", cfg.LayoutMode},
		{"panel_orientation", "Panel orientation", cfg.PanelOrientation},
		{"panel_swapped", "Swap panel sides", boolStr(cfg.PanelSwapped)},
		{"sidebar_panel_mode", "Spaces panel layout", cfg.SidebarPanelMode},
		{"drawer_panel_mode", "Code panel layout", cfg.DrawerPanelMode},
		{"sidebar_visible", "Spaces panel visible", boolStr(cfg.SidebarVisible)},
		{"sidebar_width", "Sidebar width", fmt.Sprintf("%d cols", cfg.SidebarWidth)},
		{"sidebar_group_by", "Sidebar group", cfg.SidebarGroupBy},
		{"sidebar_sort_by", "Sidebar sort", cfg.SidebarSortBy},
		{"sidebar_sort_dir", "Sort order", cfg.SidebarSortDir},
		{"sidebar_attention_only", "Attention filter", boolStr(cfg.SidebarAttentionOnly)},
		{"show_tab_bar", "Tab bar", boolStr(cfg.ShowTabBar)},
		{"show_status_bar", "Status bar", boolStr(cfg.ShowStatusBar)},
		{"mouse", "Mouse support", boolStr(cfg.Mouse)},
		{"confirm_close", "Confirm before close", boolStr(cfg.ConfirmClose)},
		{"keep_terminals", "Keep terminals on loss (--keep)", boolStr(cfg.KeepTerminals)},
		{"check_updates", "Update checks", boolStr(cfg.CheckUpdates)},
		{"scrollback_lines", "Scrollback buffer", fmt.Sprintf("%d lines", cfg.ScrollbackLines)},
		{"keybindings", "Keybindings", "edit ›"},
		{"save", "Save config to disk", config.DefaultConfigPath()},
	}
}

// FilterSettingsRows returns Settings rows matching all whitespace-separated query tokens
// across label, key, and formatted current value (case-insensitive).
func FilterSettingsRows(cfg config.Config, query string) []SettingsRow {
	all := BuildSettingsRows(cfg)
	q := strings.TrimSpace(strings.ToLower(query))
	if q == "" {
		return all
	}
	tokens := strings.Fields(q)
	out := make([]SettingsRow, 0, len(all))
	for _, r := range all {
		hay := strings.ToLower(r.Label + " " + r.Key + " " + r.Value)
		matched := true
		for _, tok := range tokens {
			if !strings.Contains(hay, tok) {
				matched = false
				break
			}
		}
		if matched {
			out = append(out, r)
		}
	}
	return out
}

func renderSettingsModal(
	screen tcell.Screen,
	full layout.Rect,
	m *state.ModalState,
	cfg config.Config,
	pal config.Palette,
) (int, int, bool, ModalGeometry) {
	allRows := BuildSettingsRows(cfg)
	rows := FilterSettingsRows(cfg, m.Query)
	pitch := 1
	if full.W < 80 {
		pitch = 3
	}
	desiredH := modalChromeH + 2 + maxInt(1, len(rows))*pitch
	box := centeredRect(full, 68, minInt(30, desiredH))
	inner, mg := drawBox(screen, box, "Settings", modalFooter(box.W, "type to search  ↑↓ select  ←→/enter/tap change  esc close", "/ search · ↑↓ · tap · esc"), pal)
	if inner.Empty() {
		return 0, 0, false, mg
	}
	bg := modalBodyBg(pal)

	// --- Row 0: Live search field ---
	fieldBg := m3SurfaceBg(pal, pal.Surface0, pal.SurfaceHighest)
	fillRect(screen, layout.Rect{X: inner.X, Y: inner.Y, W: inner.W, H: 1}, ' ', tcell.StyleDefault.Background(fieldBg).Foreground(pal.Text))
	drawText(screen, inner.X, inner.Y, 3, " / ", tcell.StyleDefault.Background(fieldBg).Foreground(pal.Focus).Bold(true))

	badgeTxt := ""
	badgeFg := pal.Overlay1
	if strings.TrimSpace(m.Query) != "" && inner.W >= 24 {
		if len(rows) == 0 {
			badgeTxt = " 0 matches "
			badgeFg = pal.Red
		} else {
			badgeTxt = fmt.Sprintf(" %d/%d ", len(rows), len(allRows))
			badgeFg = pal.Accent
		}
	}
	badgeW := runewidth.StringWidth(badgeTxt)
	if badgeW > 0 {
		drawText(screen, inner.X+inner.W-badgeW, inner.Y, badgeW, badgeTxt, tcell.StyleDefault.Background(fieldBg).Foreground(badgeFg).Bold(true))
	}

	textX := inner.X + 3
	textAvail := inner.W - 3 - badgeW - 1
	if textAvail < 1 {
		textAvail = maxInt(0, inner.W-3)
	}
	curX := textX
	if m.Query == "" {
		if textAvail > 0 {
			drawText(screen, textX, inner.Y, textAvail, "search settings…", tcell.StyleDefault.Background(fieldBg).Foreground(pal.Overlay0))
		}
	} else if textAvail > 0 {
		shown := tailToWidth(m.Query, textAvail)
		drawText(screen, textX, inner.Y, textAvail, shown, tcell.StyleDefault.Background(fieldBg).Foreground(pal.Text))
		curX = textX + runewidth.StringWidth(shown)
		if curX >= textX+textAvail {
			curX = textX + textAvail - 1
		}
		if curX < textX {
			curX = textX
		}
	}

	// --- Row 1: Subtle divider rule ---
	if inner.H > 1 {
		for x := inner.X; x < inner.X+inner.W; x++ {
			screen.SetContent(x, inner.Y+1, '─', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Surface1))
		}
	}

	listY := inner.Y + 2
	listH := inner.H - 2
	if listH <= 0 {
		return curX, inner.Y, true, mg
	}
	if len(rows) == 0 {
		m.Selected = 0
		m.Scroll = 0
		drawText(screen, inner.X+2, listY, maxInt(1, inner.W-4), "No matching settings — press Esc to clear search", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
		return curX, inner.Y, true, mg
	}

	sel := m.Selected
	if sel < 0 {
		sel = 0
	}
	if sel >= len(rows) {
		sel = len(rows) - 1
	}
	m.Selected = sel
	step := modalListRowStep(full, listH)
	slots := VisibleRowSlots(listH, step)
	if slots < 1 {
		slots = 1
	}
	top := m.Scroll
	if sel < top {
		top = sel
	}
	if sel >= top+slots {
		top = sel - slots + 1
	}
	if top > len(rows)-slots {
		top = len(rows) - slots
	}
	if top < 0 {
		top = 0
	}
	m.Scroll = top

	hasAbove := top > 0
	hasBelow := top+slots < len(rows)
	listBottom := listY + listH
	for slot := 0; slot < slots && top+slot < len(rows); slot++ {
		i := top + slot
		r := rows[i]
		y := listY + slot*step
		hitH := minInt(step, listBottom-y)
		if hitH < 1 {
			hitH = 1
		}
		textY := y + hitH/2
		rowBg := bg
		if i == sel {
			rowBg = pal.SelectionBg
		}
		rowRect := layout.Rect{X: inner.X, Y: y, W: inner.W, H: hitH}
		mg.Rows = append(mg.Rows, HitRow{Index: i, Rect: rowRect})
		fillRect(screen, rowRect, ' ', tcell.StyleDefault.Background(rowBg))
		lblStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Text)
		if i == sel {
			lblStyle = lblStyle.Bold(true)
			for dy := 0; dy < hitH; dy++ {
				putActiveBar(screen, inner.X, y+dy, pal.Accent)
			}
		}

		rightPad := 1
		if hasAbove || hasBelow {
			rightPad = 2
			if slot == 0 && hasAbove {
				screen.SetContent(inner.X+inner.W-1, textY, '▲', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
			} else if slot == slots-1 && hasBelow {
				screen.SetContent(inner.X+inner.W-1, textY, '▼', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
			}
		}

		valText := r.Value
		valStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent)
		if r.Key == "focus_color" {
			valText = "● " + r.Value
			valStyle = tcell.StyleDefault.Background(rowBg).Foreground(pal.Focus).Bold(true)
		} else if r.Key == "save" {
			valStyle = tcell.StyleDefault.Background(rowBg).Foreground(pal.Green).Bold(true)
		} else if r.Key == "keybindings" {
			valStyle = tcell.StyleDefault.Background(rowBg).Foreground(pal.Yellow).Bold(true)
		}
		maxValW := maxInt(8, inner.W*45/100)
		vw := minInt(runewidth.StringWidth(valText), maxValW)
		lblW := maxInt(6, inner.W-vw-3-rightPad)
		drawText(screen, inner.X+2, textY, lblW, r.Label, lblStyle)
		vx := inner.X + inner.W - vw - rightPad
		if vx < inner.X+2+lblW+1 {
			vx = inner.X + 2 + lblW + 1
		}
		if availVal := inner.X + inner.W - vx - rightPad; availVal > 0 {
			drawText(screen, vx, textY, availVal, valText, valStyle)
		}
	}
	return curX, inner.Y, true, mg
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
	if fieldY >= inner.Y+inner.H {
		fieldY = inner.Y
	}
	fillRect(screen, layout.Rect{X: inner.X, Y: fieldY, W: inner.W, H: 1}, ' ', tcell.StyleDefault.Background(pal.Surface0))
	drawText(screen, inner.X+1, fieldY, maxInt(1, inner.W-2), m.Query, tcell.StyleDefault.Background(pal.Surface0).Foreground(pal.Text))
	curX := inner.X + 1 + runewidth.StringWidth(m.Query)
	if curX >= inner.X+inner.W {
		curX = inner.X + inner.W - 1
	}
	if barH, ruleY, barY := modalFooterBarLayout(inner, 3); barH > 0 {
		drawModalActionBar(screen, inner, ruleY, barY, pal, &mg, []modalActionBtn{
			{"ok", HotkeyChip{Label: "OK", HotkeyIdx: -1, Tone: ChipPrimary}},
			{"cancel", HotkeyChip{Label: "Cancel", HotkeyIdx: -1, Tone: ChipIdle}},
		})
	}
	return curX, fieldY, true, mg
}

func renderNewWorkspaceModal(
	screen tcell.Screen,
	full layout.Rect,
	m *state.ModalState,
	pal config.Palette,
) (int, int, bool, ModalGeometry) {
	box := centeredRect(full, 76, 23)
	title := m.Title
	if title == "" {
		title = "New Workspace"
	}
	inner, mg := drawBox(screen, box, title, modalFooter(box.W, "enter open  tab/→ browse  ← up  ↑↓ move  esc cancel", "tap folder · Open Here · esc"), pal)
	if inner.Empty() {
		return 0, 0, false, mg
	}
	bg := modalBodyBg(pal)

	// --- Row 0: Path input box with live validation / match status badge ---
	fieldY := inner.Y
	fieldX := inner.X
	fieldW := inner.W
	fieldBg := m3SurfaceBg(pal, pal.Surface0, pal.SurfaceHighest)
	fillRect(screen, layout.Rect{X: fieldX, Y: fieldY, W: fieldW, H: 1}, ' ', tcell.StyleDefault.Background(fieldBg).Foreground(pal.Text))

	prompt := "▸ "
	promptW := runewidth.StringWidth(prompt)
	drawText(screen, fieldX+1, fieldY, promptW, prompt, tcell.StyleDefault.Background(fieldBg).Foreground(pal.Focus).Bold(true))

	// Count matching child dirs for live feedback.
	childDirCount := 0
	for _, e := range m.DirEntries {
		if e.Kind == "dir" {
			childDirCount++
		}
	}

	badgeTxt := ""
	badgeFg := pal.Overlay1
	if fieldW >= 28 {
		switch {
		case m.DirExists:
			badgeTxt = " ✓ dir "
			badgeFg = pal.Green
		case m.DirFilter != "" && childDirCount > 0:
			badgeTxt = fmt.Sprintf(" %d match ", childDirCount)
			badgeFg = pal.Accent
		case m.DirError != "" || strings.TrimSpace(m.Query) != "":
			badgeTxt = " ✗ missing "
			badgeFg = pal.Red
		}
	}
	badgeW := runewidth.StringWidth(badgeTxt)
	if badgeW > 0 && fieldW < promptW+badgeW+10 {
		badgeTxt = ""
		badgeW = 0
	}

	textX := fieldX + 1 + promptW
	textAvail := (fieldX + fieldW - 1) - badgeW - textX
	if textAvail < 1 {
		textAvail = 1
	}
	shownQuery := tailToWidth(m.Query, textAvail)
	drawText(screen, textX, fieldY, textAvail, shownQuery, tcell.StyleDefault.Background(fieldBg).Foreground(pal.Text))
	if badgeW > 0 {
		drawText(screen, fieldX+fieldW-badgeW, fieldY, badgeW, badgeTxt, tcell.StyleDefault.Background(fieldBg).Foreground(badgeFg).Bold(true))
	}
	curX := textX + runewidth.StringWidth(shownQuery)
	if curX >= textX+textAvail {
		curX = textX + textAvail - 1
	}
	if curX < textX {
		curX = textX
	}

	// --- Row 2: Quick helper toolbar ([↑ Up] [~ Home] [.dot] + folder count) ---
	listY := inner.Y + 2
	if inner.H >= 7 {
		barY := inner.Y + 2
		bx := fieldX
		maxX := fieldX + fieldW
		upLbl := "↑ Up"
		homeLbl := "~ Home"
		chipGap := 2
		if fieldW < 34 {
			upLbl = "↑"
			homeLbl = "~"
			chipGap = 1
		}
		bx += drawModalHotkeyChip(screen, bx, barY, maxX, HotkeyChip{Label: upLbl, HotkeyIdx: -1, Tone: ChipIdle}, pal, "nw:up", &mg)
		bx += chipGap
		bx += drawModalHotkeyChip(screen, bx, barY, maxX, HotkeyChip{Label: homeLbl, HotkeyIdx: -1, Tone: ChipIdle}, pal, "nw:home", &mg)
		bx += chipGap
		dotTone := ChipIdle
		if m.DirShowHidden {
			dotTone = ChipSecondary
		}
		bx += drawModalHotkeyChip(screen, bx, barY, maxX, HotkeyChip{Label: ".dot", HotkeyIdx: -1, Tone: dotTone}, pal, "nw:hidden", &mg)

		countLbl := fmt.Sprintf("%d folders", childDirCount)
		if childDirCount == 1 {
			countLbl = "1 folder"
		}
		cw := runewidth.StringWidth(countLbl)
		if maxX-bx >= cw+2 {
			drawText(screen, maxX-cw, barY, cw, countLbl, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
		}
		listY = inner.Y + 4
	}

	// Reserve bottom action bar ([Open Here] [Cancel]).
	actionBarH, actionRuleY, actionBarY := modalFooterBarLayout(inner, 6)
	listH := (inner.Y + inner.H - actionBarH) - listY
	if listH < 0 {
		listH = 0
	}

	// --- Scrollable Folder Tree ---
	entries := m.DirEntries
	sel := m.Selected
	if sel >= len(entries) {
		sel = len(entries) - 1
	}
	if sel < 0 {
		sel = 0
	}
	m.Selected = sel

	top := m.Scroll
	if listH > 0 {
		if sel < top {
			top = sel
		}
		if sel >= top+listH {
			top = sel - listH + 1
		}
		if maxTop := len(entries) - listH; top > maxTop {
			top = maxTop
		}
	}
	if top < 0 {
		top = 0
	}
	m.Scroll = top

	if listH > 0 {
		if m.DirError != "" {
			drawText(screen, fieldX+1, listY, maxInt(1, fieldW-2), "Cannot read folder: "+m.DirError, tcell.StyleDefault.Background(bg).Foreground(pal.Yellow))
		} else if len(entries) == 0 {
			msg := "No matching folders"
			if m.DirFilter == "" {
				msg = "No subfolders — press Enter to open here"
			}
			drawText(screen, fieldX+1, listY, maxInt(1, fieldW-2), msg, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		} else {
			hasAbove := top > 0
			hasBelow := top+listH < len(entries)
			for row := 0; row < listH && top+row < len(entries); row++ {
				idx := top + row
				e := entries[idx]
				y := listY + row
				isSel := idx == sel
				rowBg := bg
				if isSel {
					rowBg = pal.SelectionBg
				}
				rowRect := layout.Rect{X: inner.X, Y: y, W: inner.W, H: 1}
				mg.Rows = append(mg.Rows, HitRow{Index: idx, Rect: rowRect})
				fillRect(screen, rowRect, ' ', tcell.StyleDefault.Background(rowBg))
				if isSel {
					putActiveBar(screen, inner.X, y, pal.Focus)
				}

				contentRight := inner.X + inner.W - 1
				if hasAbove || hasBelow {
					contentRight--
					if row == 0 && hasAbove {
						screen.SetContent(inner.X+inner.W-1, y, '▲', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
					} else if row == listH-1 && hasBelow {
						screen.SetContent(inner.X+inner.W-1, y, '▼', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
					}
				}

				// Right-aligned tag(s): git / current / parent.
				var rightTag string
				var rightCol tcell.Color
				switch e.Kind {
				case "current":
					rightTag = "current"
					if e.IsGit {
						rightTag = "git · current"
					}
					rightCol = pal.Overlay1
				case "parent":
					rightTag = "parent"
					rightCol = pal.Overlay0
				default:
					if e.IsGit {
						rightTag = "git"
						rightCol = pal.Green
					}
				}
				rw := runewidth.StringWidth(rightTag)
				labelRight := contentRight
				if rw > 0 && labelRight-(inner.X+4) > rw+4 {
					drawText(screen, labelRight-rw, y, rw, rightTag, tcell.StyleDefault.Background(rowBg).Foreground(rightCol))
					labelRight -= rw + 2
				}

				col := inner.X + 2
				switch e.Kind {
				case "current":
					glyphStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent).Bold(true)
					nameStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent).Bold(true)
					if isSel {
						glyphStyle = tcell.StyleDefault.Background(rowBg).Foreground(pal.Focus).Bold(true)
						nameStyle = tcell.StyleDefault.Background(rowBg).Foreground(pal.Focus).Bold(true)
					}
					drawText(screen, col, y, 2, "▾ ", glyphStyle)
					col += 2
					if avail := labelRight - col; avail > 0 {
						drawText(screen, col, y, avail, e.Name, nameStyle)
					}
				case "parent":
					stPar := tcell.StyleDefault.Background(rowBg).Foreground(pal.Subtext0)
					if isSel {
						stPar = tcell.StyleDefault.Background(rowBg).Foreground(pal.Text).Bold(true)
					}
					drawText(screen, col, y, maxInt(1, labelRight-col), "↑ ..", stPar)
				default:
					if m.DirFilter == "" {
						conn := "├─ "
						if e.IsLast {
							conn = "└─ "
						}
						connW := runewidth.StringWidth(conn)
						if col+connW < labelRight {
							drawText(screen, col, y, connW, conn, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay0))
							col += connW
						}
					}
					if col+2 < labelRight {
						drawText(screen, col, y, 2, "▸ ", tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent))
						col += 2
					}
					nameStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Text)
					if isSel {
						nameStyle = nameStyle.Bold(true)
					}
					if avail := labelRight - col; avail > 0 {
						drawText(screen, col, y, avail, e.Name, nameStyle)
					}
				}
			}
		}
	}

	// --- Bottom action buttons: [Open Here] [Cancel] (left-aligned, vertically centered, 1-cell gap) ---
	if actionBarH > 0 {
		openLbl := "Open Here"
		if fieldW < 28 {
			openLbl = "Open"
		}
		drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, []modalActionBtn{
			{"nw:create", HotkeyChip{Label: openLbl, HotkeyIdx: -1, Tone: ChipPrimary}},
			{"cancel", HotkeyChip{Label: "Cancel", HotkeyIdx: -1, Tone: ChipIdle}},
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
			{"cancel", HotkeyChip{Label: "Cancel", HotkeyIdx: -1, Tone: cancelTone}},
			{"confirm", HotkeyChip{Label: "Confirm", HotkeyIdx: -1, Tone: confirmTone}},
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

func renderMachinesModal(screen tcell.Screen, full layout.Rect, st *state.AppState, m *state.ModalState, pal config.Palette) ModalGeometry {
	rowCount := 1 + len(st.Machines)
	pitch := modalRowPitch(full, rowCount)
	desiredH := modalChromeH + rowCount*pitch + 3
	box := centeredRect(full, 74, minInt(22, desiredH))
	inner, mg := drawBox(screen, box, "Machines (Local & SSH)", modalFooter(box.W, "enter open workspace  a add  c reconnect  d remove  esc close", "tap/enter · a/c/d · esc"), pal)
	if inner.Empty() {
		return mg
	}
	bg := modalBodyBg(pal)

	type row struct {
		name  string
		state string
		info  string
	}
	rows := []row{{
		name:  "local (" + st.CoreInfo.Name + ")",
		state: "connected",
		info:  "this machine · hc " + st.CoreVersion,
	}}
	for _, mc := range st.Machines {
		stLabel := mc.State
		if stLabel == "" {
			stLabel = mc.Line
		}
		if stLabel == "" {
			stLabel = "configured"
		}
		effTarget := mc.EffectiveTarget()
		fullLbl, _ := state.FormatMachineLabel(mc.Name, effTarget)
		info := state.MaskTargetIP(effTarget)
		if mc.Why != "" {
			info = state.MaskTargetIP(mc.Why)
		} else if mc.Error != "" {
			info = state.MaskTargetIP(mc.Error)
		}
		rows = append(rows, row{name: fullLbl, state: stLabel, info: info})
	}

	sel := m.Selected
	if sel < 0 {
		sel = 0
	}
	if sel >= len(rows) {
		sel = len(rows) - 1
	}
	m.Selected = sel

	actionBarH, actionRuleY, actionBarY := modalFooterBarLayout(inner, 3)
	listH := inner.H - actionBarH
	rowH, yOff, visRows := dialogRowLayout(len(rows), listH)
	top := m.Scroll
	if sel < top {
		top = sel
	}
	if visRows > 0 && sel >= top+visRows {
		top = sel - visRows + 1
	}
	if top > len(rows)-visRows {
		top = len(rows) - visRows
	}
	if top < 0 {
		top = 0
	}
	m.Scroll = top

	for ri := 0; ri < visRows && top+ri < len(rows); ri++ {
		i := top + ri
		r := rows[i]
		y := inner.Y + yOff + ri*rowH
		textY := y + rowH/2
		rowBg := bg
		if i == sel {
			rowBg = pal.SelectionBg
		}
		rowRect := layout.Rect{X: inner.X, Y: y, W: inner.W, H: rowH}
		mg.Rows = append(mg.Rows, HitRow{Index: i, Rect: rowRect})
		fillRect(screen, rowRect, ' ', tcell.StyleDefault.Background(rowBg))
		if i == sel {
			for dy := 0; dy < rowH; dy++ {
				putActiveBar(screen, inner.X, y+dy, pal.Focus)
			}
		}
		dotCol := pal.Green
		stLow := strings.ToLower(r.state)
		if strings.Contains(stLow, "fail") || strings.Contains(stLow, "lost") || strings.Contains(stLow, "unreachable") || strings.Contains(stLow, "needs_login") || strings.Contains(stLow, "disconnect") {
			dotCol = pal.Red
		} else if strings.Contains(stLow, "connect") && stLow != "connected" {
			dotCol = pal.Yellow
		}
		screen.SetContent(inner.X+2, textY, '●', nil, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))

		if inner.W >= 58 {
			nameW := minInt(22, maxInt(12, inner.W*32/100))
			stateW := 12
			nameX := inner.X + 4
			stateX := nameX + nameW + 1
			infoX := stateX + stateW + 1
			infoW := inner.X + inner.W - infoX - 1
			drawText(screen, nameX, textY, nameW, r.name, tcell.StyleDefault.Background(rowBg).Foreground(pal.Text).Bold(i == sel))
			drawText(screen, stateX, textY, stateW, r.state, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
			if infoW > 0 {
				drawText(screen, infoX, textY, infoW, r.info, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
			}
		} else {
			// Compact narrow layout: name on left, right-aligned status badge.
			stateW := minInt(runewidth.StringWidth(r.state), maxInt(6, inner.W/3))
			nameW := inner.W - stateW - 6
			if nameW > 0 {
				drawText(screen, inner.X+4, textY, nameW, r.name, tcell.StyleDefault.Background(rowBg).Foreground(pal.Text).Bold(i == sel))
			}
			if stateW > 0 {
				drawText(screen, inner.X+inner.W-stateW-1, textY, stateW, r.state, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
			}
		}
	}

	if actionBarH > 0 {
		btns := []modalActionBtn{
			{"open", HotkeyChip{Label: "Open", HotkeyIdx: 0, Tone: ChipPrimary}},
			{"add", HotkeyChip{Label: "Add", HotkeyIdx: 0, Tone: ChipIdle}},
		}
		if sel > 0 {
			reconnChip := HotkeyChip{Label: "Reconnect", HotkeyIdx: 0, Tone: ChipWarn}
			remChip := HotkeyChip{Label: "Delete", HotkeyIdx: 0, Tone: ChipDanger}
			if inner.W < 46 {
				reconnChip = HotkeyChip{Label: "Retry", HotkeyIdx: 0, Tone: ChipWarn}
				remChip = HotkeyChip{Label: "Del", HotkeyIdx: 0, Tone: ChipDanger}
			}
			btns = append(btns,
				modalActionBtn{"reconnect", reconnChip},
				modalActionBtn{"remove", remChip},
			)
		}
		drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, btns)
	}
	return mg
}

func renderTemplatesModal(screen tcell.Screen, full layout.Rect, st *state.AppState, m *state.ModalState, pal config.Palette) ModalGeometry {
	rowCount := maxInt(1, len(st.Templates))
	pitch := modalRowPitch(full, rowCount)
	desiredH := modalChromeH + rowCount*pitch
	box := centeredRect(full, 74, minInt(20, desiredH))
	inner, mg := drawBox(screen, box, "Agent Templates", modalFooter(box.W, "↑↓ select  enter/tap launch  esc close", "↑↓ · tap/enter · esc"), pal)
	if inner.Empty() {
		return mg
	}
	bg := modalBodyBg(pal)
	if len(st.Templates) == 0 {
		drawText(screen, inner.X+2, inner.Y+1, inner.W-4, "No templates found in ~/.config/herdr-core/templates/", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
		return mg
	}
	sel := m.Selected
	if sel < 0 {
		sel = 0
	}
	if sel >= len(st.Templates) {
		sel = len(st.Templates) - 1
	}
	m.Selected = sel
	rowH, yOff, visRows := dialogRowLayout(len(st.Templates), inner.H)
	top := m.Scroll
	if sel < top {
		top = sel
	}
	if visRows > 0 && sel >= top+visRows {
		top = sel - visRows + 1
	}
	if top > len(st.Templates)-visRows {
		top = len(st.Templates) - visRows
	}
	if top < 0 {
		top = 0
	}
	m.Scroll = top

	nameW := minInt(22, maxInt(10, inner.W*38/100))
	for ri := 0; ri < visRows && top+ri < len(st.Templates); ri++ {
		i := top + ri
		tpl := st.Templates[i]
		y := inner.Y + yOff + ri*rowH
		textY := y + rowH/2
		rowBg := bg
		if i == sel {
			rowBg = pal.SelectionBg
		}
		rowRect := layout.Rect{X: inner.X, Y: y, W: inner.W, H: rowH}
		mg.Rows = append(mg.Rows, HitRow{Index: i, Rect: rowRect})
		fillRect(screen, rowRect, ' ', tcell.StyleDefault.Background(rowBg))
		if i == sel {
			for dy := 0; dy < rowH; dy++ {
				putActiveBar(screen, inner.X, y+dy, pal.Focus)
			}
		}
		nameFg := pal.Accent
		desc := tpl.Description
		if desc == "" {
			desc = tpl.Command
		}
		descFg := pal.Subtext0
		if strings.TrimSpace(tpl.Error) != "" {
			nameFg = pal.Red
			desc = "! " + strings.TrimSpace(tpl.Error)
			descFg = pal.Red
		}
		drawText(screen, inner.X+2, textY, nameW, tpl.Name, tcell.StyleDefault.Background(rowBg).Foreground(nameFg).Bold(i == sel))
		descX := inner.X + 2 + nameW + 1
		descW := inner.X + inner.W - descX - 1
		if descW > 2 {
			drawText(screen, descX, textY, descW, desc, tcell.StyleDefault.Background(rowBg).Foreground(descFg))
		}
	}
	return mg
}

func renderLauncherModal(
	screen tcell.Screen,
	full layout.Rect,
	st *state.AppState,
	m *state.ModalState,
	cfg config.Config,
	pal config.Palette,
) (int, int, bool, ModalGeometry) {
	title := "Launch Agent / Terminal"
	if ws := st.CurrentWorkspace(); ws != nil && ws.Machine != "" {
		title += " @" + state.MaskTargetIP(ws.Machine)
	}
	box := centeredRect(full, 76, minInt(26, modalChromeH+4+maxInt(1, len(m.LauncherItems))*modalRowPitch(full, len(m.LauncherItems))))
	footer := modalFooter(box.W, "1-9/enter/tap launch  ctrl+v split-v  ctrl+s split-h  tab +prompt  esc close", "1-9/tap · tab prompt · esc")
	if m.PromptMode {
		footer = modalFooter(box.W, "enter launch tab  ctrl+v split-v  ctrl+s split-h  tab/esc back", "enter · ^v/^s · esc")
	}
	inner, mg := drawBox(screen, box, title, footer, pal)
	if inner.Empty() {
		return 0, 0, false, mg
	}
	bg := modalBodyBg(pal)

	// Top input line: filter query OR optional initial task prompt.
	var promptPrefix, promptText string
	if m.PromptMode {
		promptPrefix = " Task › "
		promptText = m.TaskPrompt
	} else {
		promptPrefix = " / "
		promptText = m.Query
	}
	pw := runewidth.StringWidth(promptPrefix)
	drawText(screen, inner.X, inner.Y, pw, promptPrefix, tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
	if promptText == "" && !m.PromptMode {
		drawText(screen, inner.X+pw, inner.Y, inner.W-pw-1, "filter agents, templates, or press 1-9…", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
	} else if promptText == "" && m.PromptMode {
		drawText(screen, inner.X+pw, inner.Y, inner.W-pw-1, "optional initial prompt for "+m.Extra+"…", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
	} else {
		drawText(screen, inner.X+pw, inner.Y, inner.W-pw-1, promptText, tcell.StyleDefault.Background(bg).Foreground(pal.Text))
	}
	curX := inner.X + pw + runewidth.StringWidth(promptText)
	if curX >= inner.X+inner.W {
		curX = inner.X + inner.W - 1
	}

	// Clickable target chips row ([Tab] [Split V] [Split H] [Task]) with a 1-row breathing gap above.
	ruleY := inner.Y + 1
	if inner.H >= 6 {
		chipY := inner.Y + 1
		if inner.H >= 10 {
			chipY = inner.Y + 2
		}
		ruleY = chipY + 1
		target := m.LaunchTarget
		if target == "" {
			target = "tab"
		}
		vLbl, hLbl := "Split V", "Split H"
		vKey, hKey := 6, 0
		if inner.W < 42 {
			vLbl, hLbl = "V", "S"
			vKey, hKey = 0, 0
		}
		bx := inner.X
		maxX := inner.X + inner.W
		drawTarget := func(lbl, val string, keyIdx int) {
			tone := ChipIdle
			if target == val {
				tone = ChipPrimary
			}
			if w := drawModalHotkeyChip(screen, bx, chipY, maxX, HotkeyChip{Label: lbl, HotkeyIdx: keyIdx, Tone: tone}, pal, "target:"+val, &mg); w > 0 {
				bx += w + 1
			}
		}
		drawTarget("Tab", "tab", 0)
		drawTarget(vLbl, "split-v", vKey)
		drawTarget(hLbl, "split-h", hKey)
		taskTone := ChipWarn
		if m.PromptMode {
			taskTone = ChipWarnFill
		}
		drawModalHotkeyChip(screen, bx, chipY, maxX, HotkeyChip{Label: "TasK", HotkeyIdx: 3, Tone: taskTone}, pal, "prompt", &mg)
	}

	if ruleY < inner.Y+inner.H {
		for x := inner.X; x < inner.X+inner.W; x++ {
			screen.SetContent(x, ruleY, '─', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Surface1))
		}
	}

	listY := ruleY + 1
	listH := (inner.Y + inner.H) - listY
	if listH <= 0 {
		return curX, inner.Y, true, mg
	}

	items := m.LauncherItems
	if len(items) == 0 {
		drawText(screen, inner.X+2, listY, inner.W-4, "no matching agents or templates", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		return curX, inner.Y, true, mg
	}
	sel := m.Selected
	if sel >= len(items) {
		sel = len(items) - 1
	}
	if sel < 0 {
		sel = 0
	}
	step := modalListRowStep(full, listH)
	slots := VisibleRowSlots(listH, step)
	if slots < 1 {
		slots = 1
	}
	top := m.Scroll
	if sel < top {
		top = sel
	}
	if sel >= top+slots {
		top = sel - slots + 1
	}
	if top > len(items)-slots {
		top = len(items) - slots
	}
	if top < 0 {
		top = 0
	}
	m.Scroll = top

	listBottom := listY + listH
	iconStyle := programs.IconStyle(cfg.IconStyle)
	for slot := 0; slot < slots && top+slot < len(items); slot++ {
		idx := top + slot
		it := items[idx]
		y := listY + slot*step
		rowBg := bg
		if idx == sel {
			rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHighest)
		}
		hitH := minInt(step, listBottom-y)
		if hitH < 1 {
			hitH = 1
		}
		textY := y + hitH/2
		mg.Rows = append(mg.Rows, HitRow{Index: idx, Rect: layout.Rect{X: inner.X, Y: y, W: inner.W, H: hitH}})
		fillRect(screen, layout.Rect{X: inner.X, Y: y, W: inner.W, H: hitH}, ' ', tcell.StyleDefault.Background(rowBg))
		x := inner.X + 2
		maxX := inner.X + inner.W - 1

		if idx == sel {
			for dy := 0; dy < hitH; dy++ {
				putActiveBar(screen, inner.X, y+dy, pal.Accent)
			}
		}

		// Program icon.
		if icon := it.Program.Icon(iconStyle); icon != 0 && x+2 < maxX {
			ic := it.Program.Color
			if !it.Installed {
				ic = pal.Overlay0
			} else if ic == tcell.ColorDefault {
				ic = pal.Overlay1
			}
			screen.SetContent(x, textY, icon, nil, tcell.StyleDefault.Background(rowBg).Foreground(ic))
			x += 2
		}

		// Kind badge (omitted on very narrow viewports so agent names & hotkeys stay readable).
		if inner.W >= 48 {
			badge := "agent"
			badgeCol := pal.Accent
			switch it.Kind {
			case "shell":
				badge = "shell"
				badgeCol = pal.Green
			case "template":
				badge = "tpl  "
				badgeCol = pal.Mauve
			}
			if !it.Installed {
				badgeCol = pal.Overlay0
			}
			drawText(screen, x, textY, 6, badge, tcell.StyleDefault.Background(rowBg).Foreground(badgeCol))
			x += 6
		}

		// Right-aligned hotkey, "error", or "not installed" badge.
		right := ""
		rightCol := pal.Yellow
		if it.Error != "" {
			right = "error"
			rightCol = pal.Red
		} else if !it.Installed {
			if inner.W < 48 {
				right = "n/a"
			} else {
				right = "not installed"
			}
			rightCol = pal.Overlay0
		} else if it.Hotkey != 0 && !m.PromptMode && m.Query == "" {
			right = string(it.Hotkey)
		}
		rw := runewidth.StringWidth(right)

		// Name + description.
		nameCol := pal.Text
		if it.Error != "" {
			nameCol = pal.Red
		} else if !it.Installed {
			nameCol = pal.Overlay0
		}
		nameStyle := tcell.StyleDefault.Background(rowBg).Foreground(nameCol)
		if idx == sel && (it.Installed || it.Error != "") {
			nameStyle = nameStyle.Bold(true)
		}
		avail := maxX - x - rw
		if rw > 0 {
			avail -= 2
		}
		if avail > 0 {
			nw := runewidth.StringWidth(it.Name)
			drawText(screen, x, textY, avail, it.Name, nameStyle)
			if (it.Installed || it.Error != "") && it.Description != "" && nw+2 < avail {
				descCol := pal.Overlay1
				if it.Error != "" {
					descCol = pal.Red
				}
				drawText(screen, x+nw+2, textY, avail-nw-2, it.Description, tcell.StyleDefault.Background(rowBg).Foreground(descCol))
			}
		}
		if rw > 0 && maxX-rw >= x {
			drawText(screen, maxX-rw, textY, rw, right, tcell.StyleDefault.Background(rowBg).Foreground(rightCol))
		}
	}
	return curX, inner.Y, true, mg
}

func renderPaletteModal(
	screen tcell.Screen,
	full layout.Rect,
	m *state.ModalState,
	pal config.Palette,
) (int, int, bool, ModalGeometry) {
	pitch := 1
	if full.W < 80 {
		pitch = 3
	}
	desiredH := modalChromeH + 2 + maxInt(1, len(m.PaletteItems))*pitch
	box := centeredRect(full, 78, minInt(24, desiredH))
	inner, mg := drawBox(screen, box, "Command Palette", modalFooter(box.W, "↑↓ move  enter/tap run  esc close", "↑↓ · tap/enter · esc"), pal)
	if inner.Empty() {
		return 0, 0, false, mg
	}
	bg := modalBodyBg(pal)
	drawText(screen, inner.X, inner.Y, 3, " / ", tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
	if m.Query == "" {
		drawText(screen, inner.X+3, inner.Y, inner.W-4, "search commands, themes, layouts…", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
	} else {
		drawText(screen, inner.X+3, inner.Y, inner.W-4, m.Query, tcell.StyleDefault.Background(bg).Foreground(pal.Text))
	}
	curX := inner.X + 3 + runewidth.StringWidth(m.Query)
	if curX >= inner.X+inner.W {
		curX = inner.X + inner.W - 1
	}

	if inner.H > 1 {
		for x := inner.X; x < inner.X+inner.W; x++ {
			screen.SetContent(x, inner.Y+1, '─', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Surface1))
		}
	}

	listY := inner.Y + 2
	listH := inner.H - 2
	if listH <= 0 {
		return curX, inner.Y, true, mg
	}

	items := m.PaletteItems
	if len(items) == 0 {
		drawText(screen, inner.X+2, listY, inner.W-4, "no matching commands", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		return curX, inner.Y, true, mg
	}
	sel := m.Selected
	if sel >= len(items) {
		sel = len(items) - 1
	}
	if sel < 0 {
		sel = 0
	}
	step := modalListRowStep(full, listH)
	slots := VisibleRowSlots(listH, step)
	if slots < 1 {
		slots = 1
	}
	top := m.Scroll
	if sel < top {
		top = sel
	}
	if sel >= top+slots {
		top = sel - slots + 1
	}
	if top > len(items)-slots {
		top = len(items) - slots
	}
	if top < 0 {
		top = 0
	}
	m.Scroll = top

	listBottom := listY + listH
	for slot := 0; slot < slots && top+slot < len(items); slot++ {
		idx := top + slot
		it := items[idx]
		y := listY + slot*step
		rowBg := bg
		if idx == sel {
			rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHighest)
		}
		hitH := minInt(step, listBottom-y)
		if hitH < 1 {
			hitH = 1
		}
		textY := y + hitH/2
		mg.Rows = append(mg.Rows, HitRow{Index: idx, Rect: layout.Rect{X: inner.X, Y: y, W: inner.W, H: hitH}})
		fillRect(screen, layout.Rect{X: inner.X, Y: y, W: inner.W, H: hitH}, ' ', tcell.StyleDefault.Background(rowBg))
		if idx == sel {
			for dy := 0; dy < hitH; dy++ {
				putActiveBar(screen, inner.X, y+dy, pal.Accent)
			}
		}

		x := inner.X + 2
		maxX := inner.X + inner.W - 1
		if inner.W >= 44 && it.Category != "" {
			catCol := pal.Mauve
			switch it.Category {
			case "Theme":
				catCol = pal.Green
			case "Layout":
				catCol = pal.Accent
			case "Sidebar":
				catCol = pal.Peach
			case "Custom":
				catCol = pal.Yellow
			}
			drawText(screen, x, textY, 8, fmt.Sprintf("%-7s", it.Category), tcell.StyleDefault.Background(rowBg).Foreground(catCol))
			x += 8
		}

		sw := 0
		if it.Shortcut != "" && inner.W >= 40 {
			sw = minInt(runewidth.StringWidth(it.Shortcut), maxInt(8, inner.W/3))
		}
		avail := maxX - x - sw
		if sw > 0 {
			avail -= 2
		}
		lblStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Text)
		if idx == sel {
			lblStyle = lblStyle.Bold(true)
		}
		if avail > 0 {
			drawText(screen, x, textY, avail, it.Label, lblStyle)
		}
		if sw > 0 && maxX-sw >= x {
			drawText(screen, maxX-sw, textY, sw, it.Shortcut, tcell.StyleDefault.Background(rowBg).Foreground(pal.Yellow))
		}
	}
	return curX, inner.Y, true, mg
}

func formatRelativeAge(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

func renderNotificationsModal(
	screen tcell.Screen,
	full layout.Rect,
	st *state.AppState,
	m *state.ModalState,
	cfg config.Config,
	pal config.Palette,
) (int, int, bool, ModalGeometry) {
	unread := st.UnreadNotificationCount()
	title := "Alert Inbox"
	if unread > 0 {
		title = fmt.Sprintf("Alert Inbox (%d unread)", unread)
	}
	items := st.FilteredNotifications(m.NotifFilter, m.Query)
	pitch := 1
	if full.W < 80 {
		pitch = 3
	}
	desiredH := modalChromeH + 2 + maxInt(2, len(items))*pitch + 3
	box := centeredRect(full, 84, minInt(26, desiredH))
	inner, mg := drawBox(screen, box, title, modalFooter(box.W, "↑↓ select  enter jump  y/n approve  r reply  d dismiss  C clear  esc close", "↑↓ · enter · y/n/r · d · esc"), pal)
	if inner.Empty() {
		return 0, 0, false, mg
	}
	bg := modalBodyBg(pal)
	compact := inner.W < 52

	// Row 0: filter chips (All / Unread / Blocked) + optional inline search query.
	x := inner.X + 1
	maxX := inner.X + inner.W - 1
	filters := []struct {
		id    string
		key   string
		label string
	}{
		{"notif:all", "", "All"},
		{"notif:unread", "unread", fmt.Sprintf("Unread(%d)", unread)},
		{"notif:blocked", "blocked", "Blocked"},
	}
	for _, f := range filters {
		tone := ChipIdle
		if strings.EqualFold(m.NotifFilter, f.key) {
			tone = ChipPrimary
		}
		cw := drawModalHotkeyChip(screen, x, inner.Y, maxX, HotkeyChip{Label: f.label, HotkeyIdx: -1, Tone: tone, Compact: compact}, pal, f.id, &mg)
		if cw > 0 {
			x += cw + 1
		}
	}
	curX, curY, curVis := 0, 0, false
	if maxX-x >= 10 {
		if m.PromptMode || m.Query != "" {
			drawText(screen, x+1, inner.Y, 3, "› ", tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
			qStart := x + 3
			qMax := maxX - qStart
			if qMax > 0 {
				drawText(screen, qStart, inner.Y, qMax, m.Query, tcell.StyleDefault.Background(bg).Foreground(pal.Text))
				if m.PromptMode {
					curX = qStart + runewidth.StringWidth(m.Query)
					if curX >= maxX {
						curX = maxX - 1
					}
					curY = inner.Y
					curVis = true
				}
			}
		} else {
			drawText(screen, x+1, inner.Y, maxX-x-1, "/ filter", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		}
	}

	if inner.H < 3 {
		return curX, curY, curVis, mg
	}
	// Row 1: hairline separator.
	for sx := inner.X; sx < inner.X+inner.W; sx++ {
		screen.SetContent(sx, inner.Y+1, '─', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Surface1))
	}

	items = st.FilteredNotifications(m.NotifFilter, m.Query)
	sel := m.Selected
	if sel < 0 {
		sel = 0
	}
	if len(items) > 0 && sel >= len(items) {
		sel = len(items) - 1
	}

	// Reserve vertically centered bottom action bar.
	footerH, actionRuleY, actionBarY := modalFooterBarLayout(inner, 4)
	listY := inner.Y + 2
	listH := inner.H - 2 - footerH
	if listH < 1 {
		listH = 1
	}

	if len(items) == 0 {
		msg := "No notifications yet"
		if m.NotifFilter == "unread" {
			msg = "All caught up — no unread alerts"
		} else if m.NotifFilter == "blocked" {
			msg = "No blocked agents"
		} else if m.Query != "" {
			msg = "No matching notifications"
		}
		drawText(screen, inner.X+2, listY, inner.W-4, msg, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
	} else {
		step := modalListRowStep(full, listH)
		slots := VisibleRowSlots(listH, step)
		if slots < 1 {
			slots = 1
		}
		scroll := m.Scroll
		if sel < scroll {
			scroll = sel
		}
		if sel >= scroll+slots {
			scroll = sel - slots + 1
		}
		if scroll > len(items)-slots {
			scroll = len(items) - slots
		}
		if scroll < 0 {
			scroll = 0
		}
		m.Scroll = scroll
		listBottom := listY + listH
		now := time.Now()
		iconStyle := programs.IconStyle(cfg.IconStyle)
		for slot := 0; slot < slots && scroll+slot < len(items); slot++ {
			idx := scroll + slot
			n := items[idx]
			y := listY + slot*step
			rowBg := bg
			rowFg := pal.Subtext0
			if idx == sel {
				rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHighest)
				rowFg = pal.Text
			} else if !n.Read {
				rowFg = pal.Text
			}
			hitH := minInt(step, listBottom-y)
			if hitH < 1 {
				hitH = 1
			}
			textY := y + hitH/2
			fillRect(screen, layout.Rect{X: inner.X, Y: y, W: inner.W, H: hitH}, ' ', tcell.StyleDefault.Background(rowBg).Foreground(rowFg))
			mg.Rows = append(mg.Rows, HitRow{
				Index: idx,
				Rect:  layout.Rect{X: inner.X, Y: y, W: inner.W, H: hitH},
			})

			rx := inner.X
			if idx == sel {
				for dy := 0; dy < hitH; dy++ {
					putActiveBar(screen, rx, y+dy, pal.Focus)
				}
			} else if !n.Read {
				for dy := 0; dy < hitH; dy++ {
					putActiveBar(screen, rx, y+dy, pal.Accent)
				}
			}
			rx += 2

			liveStatus, _, liveMsg := st.NotificationLiveStatus(n)
			termName, wsName := st.NotificationLiveNames(n)
			dot, dotCol := StatusDotForWordStyled(liveStatus, !n.Read, cfg.StatusIndicators, pal)
			screen.SetContent(rx, textY, dot, nil, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
			rx += 2

			if n.HasProgram {
				if icon := n.Program.Icon(iconStyle); icon != 0 && rx+2 < maxX {
					ic := n.Program.Color
					if ic == tcell.ColorDefault {
						ic = pal.Overlay1
					}
					screen.SetContent(rx, textY, icon, nil, tcell.StyleDefault.Background(rowBg).Foreground(ic))
					rx += 2
				}
			}

			age := formatRelativeAge(now.Sub(n.CreatedAt))
			ageW := runewidth.StringWidth(age)
			avail := (maxX - ageW - 1) - rx
			if avail > 0 {
				label := termName
				if label == "" {
					label = n.Target.TerminalAddr
				}
				if wsName != "" && !compact {
					label += " · " + wsName
				}
				detail := liveMsg
				if detail == "" {
					detail = liveStatus
				}
				if detail != "" {
					label += " — " + detail
				}
				label = state.MaskTargetIP(label)
				stLbl := tcell.StyleDefault.Background(rowBg).Foreground(rowFg)
				if idx == sel || !n.Read {
					stLbl = stLbl.Bold(true)
				}
				drawText(screen, rx, textY, avail, label, stLbl)
			}
			if ageW > 0 && maxX-ageW >= rx {
				drawText(screen, maxX-ageW, textY, ageW, age, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay0))
			}
		}
	}

	var selNotif *state.Notification
	if len(items) > 0 && sel >= 0 && sel < len(items) {
		selNotif = &items[sel]
	}

	// Bottom action chips (left-aligned, vertically centered, 1-cell spacing).
	if footerH > 0 {
		var btns []modalActionBtn
		if selNotif != nil {
			liveStatus, _, _ := st.NotificationLiveStatus(*selNotif)
			btns = append(btns, modalActionBtn{"notif:jump", HotkeyChip{Label: "Jump", HotkeyIdx: 0, Tone: ChipPrimary, Compact: compact}})
			if liveStatus == "blocked" {
				btns = append(btns,
					modalActionBtn{"notif:yes", HotkeyChip{Label: "Yes", HotkeyIdx: 0, Tone: ChipSuccess, Compact: compact}},
					modalActionBtn{"notif:no", HotkeyChip{Label: "No", HotkeyIdx: -1, Tone: ChipDanger, Compact: compact}},
				)
			}
			btns = append(btns,
				modalActionBtn{"notif:reply", HotkeyChip{Label: "Reply", HotkeyIdx: 0, Tone: ChipActive, Compact: compact}},
				modalActionBtn{"notif:dismiss", HotkeyChip{Label: "Dismiss", HotkeyIdx: 0, Tone: ChipIdle, Compact: compact}},
			)
		}
		if len(st.Notifications) > 0 {
			btns = append(btns, modalActionBtn{"notif:clear", HotkeyChip{Label: "Clear", HotkeyIdx: 0, Tone: ChipIdle, Compact: compact}})
		}
		drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, btns)
	}
	return curX, curY, curVis, mg
}

func wrapPlainText(s string, maxW int) []string {
	if maxW <= 4 {
		return []string{s}
	}
	var lines []string
	rem := s
	for len(rem) > 0 {
		if runewidth.StringWidth(rem) <= maxW {
			lines = append(lines, rem)
			break
		}
		// Find last rune boundary within maxW (preferring whitespace if nearby).
		cut := 0
		lastSpace := -1
		w := 0
		for i, r := range rem {
			rw := runewidth.RuneWidth(r)
			if w+rw > maxW {
				break
			}
			w += rw
			cut = i + len(string(r))
			if r == ' ' {
				lastSpace = cut
			}
		}
		if cut == 0 {
			for i := range rem {
				if i > 0 {
					cut = i
					break
				}
			}
			if cut == 0 {
				cut = len(rem)
			}
		} else if lastSpace > cut/2 {
			cut = lastSpace
		}
		lines = append(lines, strings.TrimRight(rem[:cut], " "))
		rem = strings.TrimLeft(rem[cut:], " ")
	}
	return lines
}

func renderUpdateModal(
	screen tcell.Screen,
	full layout.Rect,
	st *state.AppState,
	pal config.Palette,
) ModalGeometry {
	u := st.Update
	title := "Software Update"
	footerWide := "u/enter run in tab  c copy  o notes  s skip  esc later"
	footerCompact := "u run · c copy · o notes · s skip · esc"
	switch {
	case st.UpdateChecking:
		title = "Checking for Updates…"
		footerWide = "esc close"
		footerCompact = "esc close"
	case u != nil && u.HasUpdate:
		title = fmt.Sprintf("Update Available · ship v%s → v%s", u.CurrentVersion, u.LatestVersion)
	case u != nil && u.Error != "":
		title = "Update Check Failed"
		footerWide = "r retry  esc close"
		footerCompact = "r retry · esc"
	case u != nil:
		title = "ship is Up to Date"
		footerWide = "r recheck  esc close"
		footerCompact = "r recheck · esc"
	}

	desiredH := 19
	if st.UpdateChecking || u == nil {
		desiredH = modalChromeH + 3 + 3
	} else if u.Error != "" {
		desiredH = modalChromeH + 4 + 3
	} else if !u.HasUpdate {
		desiredH = modalChromeH + 5 + 3
	}
	box := centeredRect(full, 80, desiredH)
	compact := box.W < 56
	inner, mg := drawBox(screen, box, title, modalFooter(box.W, footerWide, footerCompact), pal)
	if inner.Empty() {
		return mg
	}
	bg := modalBodyBg(pal)
	y := inner.Y
	contentW := maxInt(1, inner.W-4)
	actionBarH, actionRuleY, actionBarY := modalFooterBarLayout(inner, 4)
	btnY := actionBarY
	if btnY < inner.Y {
		btnY = inner.Y + inner.H - 1
	}

	switch {
	case st.UpdateChecking:
		drawText(screen, inner.X+2, y+1, contentW, "Checking GitHub Releases for a newer version of ship-herdr…", tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))
	case u == nil:
		drawText(screen, inner.X+2, y+1, contentW, "No update status available yet.", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
	case u.Error != "":
		drawText(screen, inner.X+2, y, contentW, "Could not reach GitHub Releases:", tcell.StyleDefault.Background(bg).Foreground(pal.Red).Bold(true))
		drawText(screen, inner.X+2, y+1, contentW, u.Error, tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))
	case !u.HasUpdate:
		cur := u.CurrentVersion
		if cur == "" {
			cur = st.ShipVersion
		}
		drawText(screen, inner.X+2, y, contentW, fmt.Sprintf("● Running the latest release (v%s).", cur), tcell.StyleDefault.Background(bg).Foreground(pal.Green).Bold(true))
		if u.InstallMethod != "" {
			drawText(screen, inner.X+2, y+2, contentW, "Installed via: "+u.InstallMethod, tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))
		}
		if u.ExecPath != "" {
			drawText(screen, inner.X+2, y+3, contentW, "Binary:        "+u.ExecPath, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
		}
	default:
		// Version comparison line.
		verLine := fmt.Sprintf("↑ New release ready:  v%s  →  v%s", u.CurrentVersion, u.LatestVersion)
		drawText(screen, inner.X+2, y, contentW, verLine, tcell.StyleDefault.Background(bg).Foreground(pal.Yellow).Bold(true))
		y++
		if u.InstallMethod != "" && y < btnY-2 {
			drawText(screen, inner.X+2, y, contentW, "Installed via: "+u.InstallMethod, tcell.StyleDefault.Background(bg).Foreground(pal.Text))
			y++
		}
		if u.ExecPath != "" && y < btnY-2 {
			drawText(screen, inner.X+2, y, contentW, "Binary:        "+u.ExecPath, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
			y++
		}
		if y < btnY-2 {
			y++ // blank spacer
		}
		if u.UpdateCommand != "" && y < btnY-1 {
			drawText(screen, inner.X+2, y, contentW, "Upgrade command:", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1).Bold(true))
			y++
			cmdLines := wrapPlainText(u.UpdateCommand, maxInt(12, contentW-4))
			maxCmdLines := minInt(len(cmdLines), maxInt(1, btnY-y-2))
			for i := 0; i < maxCmdLines && y < btnY-1; i++ {
				fillRect(screen, layout.Rect{X: inner.X + 2, Y: y, W: contentW, H: 1}, ' ', tcell.StyleDefault.Background(pal.Surface0).Foreground(pal.Text))
				prefix := "  "
				if i == 0 {
					prefix = "▸ "
				}
				drawText(screen, inner.X+3, y, maxInt(1, contentW-2), prefix+cmdLines[i], tcell.StyleDefault.Background(pal.Surface0).Foreground(pal.Green).Bold(i == 0))
				y++
			}
		}
		if y+1 < btnY {
			y++
			drawText(screen, inner.X+2, y, contentW, "Terminals stay alive in herdr-core — detach (ctrl+b q) and re-run ship after updating.", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		}
	}

	// Bottom separator + clickable action chips (left-aligned, vertically centered, 1-cell spacing).
	if actionBarH > 0 {
		var btns []modalActionBtn
		if !st.UpdateChecking && u != nil && u.HasUpdate {
			if u.CanRunInTab {
				btns = append(btns, modalActionBtn{"update:run", HotkeyChip{Label: "Run in tab", HotkeyIdx: 0, Tone: ChipSuccessFill, Compact: compact}})
			}
			btns = append(btns,
				modalActionBtn{"update:copy", HotkeyChip{Label: "Copy", HotkeyIdx: 0, Tone: ChipActive, Compact: compact}},
				modalActionBtn{"update:notes", HotkeyChip{Label: "Notes", HotkeyIdx: -1, Tone: ChipIdle, Compact: compact}},
				modalActionBtn{"update:skip", HotkeyChip{Label: "Skip", HotkeyIdx: 0, Tone: ChipIdle, Compact: compact}},
				modalActionBtn{"update:later", HotkeyChip{Label: "Later", HotkeyIdx: 0, Tone: ChipIdle, Compact: compact}},
			)
		} else if !st.UpdateChecking {
			btns = append(btns,
				modalActionBtn{"update:recheck", HotkeyChip{Label: "Recheck", HotkeyIdx: 0, Tone: ChipActive, Compact: compact}},
				modalActionBtn{"update:later", HotkeyChip{Label: "Close", HotkeyIdx: -1, Tone: ChipIdle, Compact: compact}},
			)
		} else {
			btns = append(btns, modalActionBtn{"update:later", HotkeyChip{Label: "Close", HotkeyIdx: -1, Tone: ChipIdle, Compact: compact}})
		}
		drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, btns)
	}
	return mg
}

// ShipMenuItem defines one selectable entry in the Ship quick-navigation menu modal
// (or the mobile M3 Ship Quick Sheet opened from the top-left ≡ hamburger button).
type ShipMenuItem struct {
	ID          string
	Section     string // "NAVIGATE" or "ACTIONS" (desktop)
	Icon        string
	Label       string
	Sublabel    string
	Badge       string
	BadgeDanger bool
	Hotkey      rune
}

// BuildShipMenuItems returns the desktop Ship quick-menu entries.
func BuildShipMenuItems(st *state.AppState) []ShipMenuItem {
	return BuildShipMenuItemsForViewport(st, false)
}

// BuildShipMenuItemsForViewport returns the Ship menu items tailored to the viewport:
//   - Mobile (< 80 cols): M3 Ship Quick Sheet (New Tab / Launch Agent, Command Palette, Alert Inbox, Check Updates)
//     since Ship / Spaces / Herd / Code live in the Bottom Navigation Bar.
//   - Desktop: full navigation + action menu.
func BuildShipMenuItemsForViewport(st *state.AppState, isMobile bool) []ShipMenuItem {
	updBadge := ""
	updSub := "Check for newer ship releases"
	if st != nil && st.Update != nil && st.Update.HasUpdate && !st.Update.Skipped {
		updBadge = "↑v" + st.Update.LatestVersion
		updSub = "Update available: v" + st.Update.LatestVersion
	} else if st != nil && st.ShipVersion != "" {
		updBadge = "v" + st.ShipVersion
		updSub = "Up to date · check releases"
	}

	if isMobile {
		attnCount := 0
		if st != nil {
			attnCount, _ = st.AttentionSummary()
		}
		alertSub := "Live agent notifications & triage"
		alertBadge := "›"
		alertDanger := false
		if attnCount == 1 {
			alertSub = "1 agent waiting for attention"
			alertBadge = "1"
			alertDanger = true
		} else if attnCount > 1 {
			alertSub = fmt.Sprintf("%d agents waiting for attention", attnCount)
			alertBadge = fmt.Sprintf("%d", attnCount)
			alertDanger = true
		}
		return []ShipMenuItem{
			{ID: "menu:new_tab", Label: "New Tab / Launch Agent", Sublabel: "Claude · Codex · Gemini · Shell", Badge: "›", Hotkey: '1'},
			{ID: "menu:palette", Label: "Command Palette", Sublabel: "Layouts · Themes · Recipes · Settings", Badge: "›", Hotkey: '2'},
			{ID: "menu:alerts", Label: "Alert Inbox", Sublabel: alertSub, Badge: alertBadge, BadgeDanger: alertDanger, Hotkey: '3'},
			{ID: "menu:check_updates", Label: "Check Updates", Sublabel: updSub, Badge: updBadge, Hotkey: '4'},
		}
	}

	tabBadge := ""
	if st != nil {
		if tab := st.CurrentTab(); tab != nil {
			tabBadge = truncateRunewidth(st.TabDisplayName(tab), 12)
		}
	}
	return []ShipMenuItem{
		{ID: "menu:active_tab", Section: "NAVIGATE", Icon: "↩", Label: "Back to Tab", Badge: tabBadge, Hotkey: '1'},
		{ID: "menu:spaces", Section: "NAVIGATE", Icon: "▤", Label: "Spaces", Hotkey: '2'},
		{ID: "menu:herd", Section: "NAVIGATE", Icon: "✦", Label: "Herd", Hotkey: '3'},
		{ID: "menu:files", Section: "NAVIGATE", Icon: "⊞", Label: "Files", Hotkey: '4'},
		{ID: "menu:changes", Section: "NAVIGATE", Icon: "⎇", Label: "Changes", Hotkey: '5'},
		{ID: "menu:new_tab", Section: "ACTIONS", Icon: "+", Label: "New Tab / Launch Agent", Hotkey: '6'},
		{ID: "menu:new_space", Section: "ACTIONS", Icon: "＋", Label: "New Space", Hotkey: '7'},
		{ID: "menu:run_cmd", Section: "ACTIONS", Icon: ">", Label: "Run Command", Hotkey: '8'},
		{ID: "menu:check_updates", Section: "ACTIONS", Icon: "↑", Label: "Check Updates", Badge: updBadge, Hotkey: '9'},
	}
}

func renderShipMenuModal(
	screen tcell.Screen,
	full layout.Rect,
	st *state.AppState,
	isMobile bool,
	pal config.Palette,
) ModalGeometry {
	items := BuildShipMenuItemsForViewport(st, isMobile)
	m := st.Modal
	sel := 0
	if m != nil {
		sel = m.Selected
	}
	if sel < 0 {
		sel = 0
	}
	if sel >= len(items) && len(items) > 0 {
		sel = len(items) - 1
	}

	if isMobile {
		return renderMobileShipQuickSheet(screen, full, st, m, items, sel, pal)
	}

	rowStep := 1
	contentRows := len(items)*rowStep + 3
	boxH := contentRows + modalChromeH
	bottomDockH := 1
	maxH := full.H - bottomDockH
	if maxH < 7 {
		maxH = full.H
	}
	if boxH > maxH {
		boxH = maxH
	}
	boxW := 38
	if full.W-2 < boxW {
		boxW = maxInt(22, full.W-2)
	}
	boxX := full.X + (full.W-boxW)/2
	boxY := full.Y + (full.H-boxH)/2
	box := layout.Rect{X: boxX, Y: boxY, W: boxW, H: boxH}

	title := "Ship"
	if st != nil && st.ShipVersion != "" {
		title = "Ship " + st.ShipVersion
	}
	inner, mg := drawBox(screen, box, title, modalFooter(box.W, "↑↓/1-9 select · enter open · esc close", "tap · 1-9 · esc"), pal)
	if inner.Empty() {
		return mg
	}

	bg := modalBodyBg(pal)
	type shipLine struct {
		isHeader bool
		isBlank  bool
		section  string
		itemIdx  int
	}
	var lines []shipLine
	lastSection := ""
	selLine := 0
	for i, it := range items {
		if it.Section != lastSection {
			if lastSection != "" {
				lines = append(lines, shipLine{isBlank: true})
			}
			lines = append(lines, shipLine{isHeader: true, section: it.Section})
			lastSection = it.Section
		}
		if i == sel {
			selLine = len(lines)
		}
		lines = append(lines, shipLine{itemIdx: i})
	}
	top := 0
	if m != nil {
		top = m.Scroll
	}
	if selLine < top {
		top = selLine
		if top > 0 && lines[top-1].isHeader {
			top--
		}
	}
	if inner.H > 0 && selLine >= top+inner.H {
		top = selLine - inner.H + 1
	}
	if top > len(lines)-inner.H {
		top = len(lines) - inner.H
	}
	if top < 0 {
		top = 0
	}
	if m != nil {
		m.Scroll = top
	}
	mg.ListH = inner.H

	y := inner.Y
	maxY := inner.Y + inner.H
	for li := top; li < len(lines) && y < maxY; li++ {
		ln := lines[li]
		if ln.isBlank {
			y++
			continue
		}
		if ln.isHeader {
			drawText(screen, inner.X+1, y, inner.W-2, ln.section, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1).Bold(true))
			y++
			continue
		}
		i := ln.itemIdx
		it := items[i]
		isSel := i == sel
		rowBg := bg
		rowFg := pal.Text
		if isSel {
			rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHighest)
		} else if i%2 == 1 && pal.AltRowBg != tcell.ColorDefault {
			rowBg = pal.AltRowBg
		}
		fillRect(screen, layout.Rect{X: inner.X, Y: y, W: inner.W, H: 1}, ' ', tcell.StyleDefault.Background(rowBg).Foreground(rowFg))
		mg.Rows = append(mg.Rows, HitRow{Index: i, Rect: layout.Rect{X: inner.X, Y: y, W: inner.W, H: 1}})

		col := inner.X
		if isSel {
			putActiveBar(screen, col, y, pal.Focus)
		}
		col += 2

		keyStr := string(it.Hotkey)
		drawText(screen, col, y, 2, keyStr, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay0))
		col += 2

		iconCol := pal.Accent
		if it.Section == "ACTIONS" {
			iconCol = pal.Focus
		}
		if it.ID == "menu:check_updates" && it.Badge != "" {
			iconCol = pal.Yellow
		}
		drawText(screen, col, y, 2, it.Icon, tcell.StyleDefault.Background(rowBg).Foreground(iconCol).Bold(true))
		col += 2

		rightLimit := inner.X + inner.W - 1
		if it.Badge != "" {
			bw := runewidth.StringWidth(it.Badge)
			if rightLimit-bw > col+3 {
				badgeStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1)
				if it.ID == "menu:check_updates" {
					badgeStyle = tcell.StyleDefault.Background(rowBg).Foreground(pal.Yellow).Bold(true)
				}
				drawText(screen, rightLimit-bw, y, bw, it.Badge, badgeStyle)
				rightLimit -= bw + 1
			}
		}
		if avail := rightLimit - col; avail > 0 {
			stLbl := tcell.StyleDefault.Background(rowBg).Foreground(rowFg)
			if isSel {
				stLbl = stLbl.Bold(true)
			}
			drawText(screen, col, y, avail, it.Label, stLbl)
		}
		y++
	}
	return mg
}

// renderMobileShipQuickSheet draws the mobile hamburger popup opened from the top-left ≡ button,
// auto-fitted to content with 4-cell side margins and clean, vertically centered rows.
func renderMobileShipQuickSheet(
	screen tcell.Screen,
	full layout.Rect,
	st *state.AppState,
	m *state.ModalState,
	items []ShipMenuItem,
	sel int,
	pal config.Palette,
) ModalGeometry {
	desiredH := modalChromeH + maxInt(1, len(items))*3
	box := mobileModalRect(full, desiredH)

	title := "Ship"
	if st != nil && st.ShipVersion != "" {
		title = "Ship v" + st.ShipVersion
	}
	inner, mg := drawBox(screen, box, title, "", pal)
	if inner.Empty() {
		return mg
	}

	bg := modalBodyBg(pal)
	rowH, yOff, visRows := dialogRowLayout(len(items), inner.H)
	top := 0
	if m != nil {
		top = m.Scroll
	}
	if sel < top {
		top = sel
	}
	if visRows > 0 && sel >= top+visRows {
		top = sel - visRows + 1
	}
	if top > len(items)-visRows {
		top = len(items) - visRows
	}
	if top < 0 {
		top = 0
	}
	if m != nil {
		m.Scroll = top
	}
	y := inner.Y + yOff
	maxY := inner.Y + inner.H

	for ri := 0; ri < visRows && top+ri < len(items); ri++ {
		if y >= maxY {
			break
		}
		i := top + ri
		it := items[i]
		isSel := i == sel
		rowBg := bg
		if isSel {
			rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHigh)
		}
		hitH := minInt(rowH, maxY-y)
		if hitH < 1 {
			hitH = 1
		}
		textY := y + hitH/2
		rowRect := layout.Rect{X: inner.X, Y: y, W: inner.W, H: hitH}
		fillRect(screen, rowRect, ' ', tcell.StyleDefault.Background(rowBg).Foreground(pal.Text))
		mg.Rows = append(mg.Rows, HitRow{Index: i, Rect: rowRect})

		if isSel {
			for dy := 0; dy < hitH; dy++ {
				putActiveBar(screen, rowRect.X, y+dy, pal.Focus)
			}
		}

		col := rowRect.X + 2
		if it.Icon != "" {
			iconCol := pal.Accent
			if it.BadgeDanger {
				iconCol = pal.Red
			} else if it.ID == "menu:check_updates" && strings.HasPrefix(it.Badge, "↑") {
				iconCol = pal.Yellow
			}
			drawText(screen, col, textY, 2, it.Icon, tcell.StyleDefault.Background(rowBg).Foreground(iconCol).Bold(true))
			col += 2
		}

		rightEnd := rowRect.X + rowRect.W - 2
		if rightEnd < col {
			rightEnd = rowRect.X + rowRect.W - 1
		}
		if it.Badge != "" {
			if it.BadgeDanger {
				pill := " " + it.Badge + " "
				pw := runewidth.StringWidth(pill)
				if rightEnd-pw > col+4 {
					drawText(screen, rightEnd-pw, textY, pw, pill, tcell.StyleDefault.Background(pal.Red).Foreground(pal.AccentFg).Bold(true))
					rightEnd -= pw + 1
				}
			} else {
				bw := runewidth.StringWidth(it.Badge)
				if rightEnd-bw > col+4 {
					bCol := pal.Overlay1
					if it.ID == "menu:check_updates" {
						bCol = pal.Green
						if strings.HasPrefix(it.Badge, "↑") {
							bCol = pal.Yellow
						}
					}
					drawText(screen, rightEnd-bw, textY, bw, it.Badge, tcell.StyleDefault.Background(rowBg).Foreground(bCol).Bold(it.ID == "menu:check_updates"))
					rightEnd -= bw + 1
				}
			}
		}
		if avail := rightEnd - col; avail > 0 {
			lblStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Text).Bold(true)
			drawText(screen, col, textY, avail, it.Label, lblStyle)
		}
		y += hitH
	}

	return mg
}

// renderTabListModal displays every tab in the active workspace in exact tab order
// (tabs to the left of the active tab above, active tab highlighted, tabs to the right below),
// opened by tapping the single active tab pill on mobile.
func renderTabListModal(
	screen tcell.Screen,
	full layout.Rect,
	st *state.AppState,
	m *state.ModalState,
	cfg config.Config,
	pal config.Palette,
) ModalGeometry {
	ws := st.CurrentWorkspace()
	title := "Tabs"
	if ws != nil && ws.Name != "" {
		title = "Tabs · " + state.MaskTargetIP(ws.Name)
	}
	tabCount := 1
	if ws != nil && len(ws.Tabs) > 0 {
		tabCount = len(ws.Tabs)
	}
	desiredH := modalChromeH + tabCount*modalRowPitch(full, tabCount) + 3
	maxW := 62
	if m.HasAnchor {
		maxW = 54
	}
	box := anchoredModalRect(full, maxW, minInt(22, desiredH), m)
	inner, mg := drawBox(screen, box, title, modalFooter(box.W, "↑↓ select  enter switch  n new  r rename  d close tab  esc close", "tap · n new · r rename · d close"), pal)
	if inner.Empty() {
		return mg
	}
	bg := modalBodyBg(pal)

	actionBarH, actionRuleY, actionBarY := modalFooterBarLayout(inner, 3)
	listH := inner.H - actionBarH
	if listH < 0 {
		listH = 0
	}

	if ws == nil || len(ws.Tabs) == 0 {
		if listH > 0 {
			drawText(screen, inner.X+2, inner.Y+listH/2, maxInt(1, inner.W-4), "No tabs open", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
		}
	} else {
		sel := m.Selected
		if sel < 0 {
			sel = 0
		}
		if sel >= len(ws.Tabs) {
			sel = len(ws.Tabs) - 1
		}
		m.Selected = sel

		rowH, yOff, visRows := dialogRowLayout(len(ws.Tabs), listH)
		top := m.Scroll
		if sel < top {
			top = sel
		}
		if visRows > 0 && sel >= top+visRows {
			top = sel - visRows + 1
		}
		if top > len(ws.Tabs)-visRows {
			top = len(ws.Tabs) - visRows
		}
		if top < 0 {
			top = 0
		}
		m.Scroll = top

		iconStyle := programs.IconStyle(cfg.IconStyle)
		for ri := 0; ri < visRows && top+ri < len(ws.Tabs); ri++ {
			idx := top + ri
			tab := ws.Tabs[idx]
			y := inner.Y + yOff + ri*rowH
			textY := y + rowH/2
			isSel := idx == sel
			isActive := idx == ws.ActiveTab

			rowBg := bg
			if isSel {
				rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHigh)
			}
			rowRect := layout.Rect{X: inner.X, Y: y, W: inner.W, H: rowH}
			mg.Rows = append(mg.Rows, HitRow{Index: idx, Rect: rowRect})
			fillRect(screen, rowRect, ' ', tcell.StyleDefault.Background(rowBg))
			if isSel {
				for dy := 0; dy < rowH; dy++ {
					putActiveBar(screen, inner.X, y+dy, pal.Focus)
				}
			} else if isActive {
				for dy := 0; dy < rowH; dy++ {
					putActiveBar(screen, inner.X, y+dy, pal.Accent)
				}
			}

			col := inner.X + 2
			rightX := inner.X + inner.W - 2
			if rightX <= col {
				rightX = inner.X + inner.W - 1
			}

			status, unseen := st.TabStatus(tab)
			if status == "working" || status == "blocked" || status == "error" || status == "done" {
				dot, dotCol := StatusDotForWordStyled(status, unseen, cfg.StatusIndicators, pal)
				if rightX > col+4 {
					screen.SetContent(rightX, textY, dot, nil, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
					rightX -= 2
				}
			}
			if isActive {
				badge := "current"
				bw := runewidth.StringWidth(badge)
				if rightX-bw > col+6 {
					drawText(screen, rightX-bw, textY, bw, badge, tcell.StyleDefault.Background(rowBg).Foreground(pal.Focus).Bold(true))
					rightX -= bw + 2
				}
			} else if tab.Layout != nil && tab.Layout.PaneCount() > 1 {
				badge := fmt.Sprintf("%dp", tab.Layout.PaneCount())
				bw := runewidth.StringWidth(badge)
				if rightX-bw > col+6 {
					drawText(screen, rightX-bw, textY, bw, badge, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
					rightX -= bw + 2
				}
			}

			numStr := fmt.Sprintf("%d: ", idx+1)
			numW := runewidth.StringWidth(numStr)
			drawText(screen, col, textY, numW, numStr, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1).Bold(isActive || isSel))
			col += numW

			_, _, prog := st.TabLeadPane(tab)
			if ic := prog.Icon(iconStyle); ic != 0 && col+2 < rightX {
				icCol := prog.Color
				if icCol == tcell.ColorDefault {
					icCol = pal.Accent
				}
				screen.SetContent(col, textY, ic, nil, tcell.StyleDefault.Background(rowBg).Foreground(icCol))
				col += 2
			}

			if avail := rightX - col; avail > 0 {
				name := state.MaskTargetIP(st.TabDisplayName(tab))
				stLbl := tcell.StyleDefault.Background(rowBg).Foreground(pal.Text)
				if isSel || isActive {
					stLbl = stLbl.Bold(true)
				}
				drawText(screen, col, textY, avail, name, stLbl)
			}
		}
	}

	if actionBarH > 0 {
		var btns []modalActionBtn
		hasTabs := ws != nil && len(ws.Tabs) > 0
		if inner.W >= 46 {
			if hasTabs {
				btns = append(btns, modalActionBtn{"tab:switch", HotkeyChip{Label: "Switch", HotkeyIdx: 0, Tone: ChipPrimary}})
			}
			btns = append(btns, modalActionBtn{"tab:new", HotkeyChip{Label: "New Tab", HotkeyIdx: 0, Tone: ChipIdle}})
			if hasTabs {
				btns = append(btns, modalActionBtn{"tab:rename", HotkeyChip{Label: "Rename", HotkeyIdx: 0, Tone: ChipIdle}})
				btns = append(btns, modalActionBtn{"tab:close", HotkeyChip{Label: "Close Tab", HotkeyIdx: 0, Tone: ChipDanger}})
			}
		} else {
			if hasTabs {
				swLbl, swIdx := "Switch", 0
				if inner.W < 31 {
					swLbl, swIdx = "Go", -1
				}
				btns = append(btns, modalActionBtn{"tab:switch", HotkeyChip{Label: swLbl, HotkeyIdx: swIdx, Tone: ChipPrimary}})
			}
			btns = append(btns, modalActionBtn{"tab:new", HotkeyChip{Label: "New", HotkeyIdx: 0, Tone: ChipIdle}})
			if hasTabs {
				btns = append(btns, modalActionBtn{"tab:rename", HotkeyChip{Label: "Rename", HotkeyIdx: 0, Tone: ChipIdle}})
				btns = append(btns, modalActionBtn{"tab:close", HotkeyChip{Label: "Close", HotkeyIdx: 0, Tone: ChipDanger}})
			}
		}
		drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, btns)
	}
	return mg
}

// renderPaneListModal displays every pane in the active tab in layout order alongside live
// status indicators and pane actions (focus, split, zoom, rename, close pane), opened by
// clicking or tapping any pane's title bar.
func renderPaneListModal(
	screen tcell.Screen,
	full layout.Rect,
	st *state.AppState,
	m *state.ModalState,
	cfg config.Config,
	pal config.Palette,
) ModalGeometry {
	tab := st.CurrentTab()
	title := "Panes"
	if tab != nil {
		if tn := state.MaskTargetIP(st.TabDisplayName(tab)); tn != "" {
			title = "Panes · " + tn
		}
	}
	var paneIDs []layout.PaneID
	if tab != nil && tab.Layout != nil {
		paneIDs = tab.Layout.PaneIDs()
	}
	paneCount := len(paneIDs)
	if paneCount < 1 {
		paneCount = 1
	}
	desiredH := modalChromeH + paneCount*modalRowPitch(full, paneCount) + 3
	box := anchoredModalRect(full, 76, minInt(22, desiredH), m)
	inner, mg := drawBox(screen, box, title, modalFooter(box.W, "↑↓ select  enter focus  v/s split  z zoom  ! break  r rename  d close pane  esc close", "tap · v split · r rename · d close"), pal)
	if inner.Empty() {
		return mg
	}
	bg := modalBodyBg(pal)

	actionBarH, actionRuleY, actionBarY := modalFooterBarLayout(inner, 3)
	listH := inner.H - actionBarH
	if listH < 0 {
		listH = 0
	}
	mg.ListH = listH

	if tab == nil || len(paneIDs) == 0 {
		if listH > 0 {
			drawText(screen, inner.X+2, inner.Y+listH/2, maxInt(1, inner.W-4), "No panes open", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
		}
	} else {
		sel := m.Selected
		if sel < 0 {
			sel = 0
		}
		if sel >= len(paneIDs) {
			sel = len(paneIDs) - 1
		}
		m.Selected = sel

		rowH, yOff, visRows := dialogRowLayout(len(paneIDs), listH)
		top := m.Scroll
		if sel < top {
			top = sel
		}
		if visRows > 0 && sel >= top+visRows {
			top = sel - visRows + 1
		}
		if top > len(paneIDs)-visRows {
			top = len(paneIDs) - visRows
		}
		if top < 0 {
			top = 0
		}
		m.Scroll = top

		iconStyle := programs.IconStyle(cfg.IconStyle)
		for ri := 0; ri < visRows && top+ri < len(paneIDs); ri++ {
			idx := top + ri
			pid := paneIDs[idx]
			pane := tab.Panes[pid]
			y := inner.Y + yOff + ri*rowH
			textY := y + rowH/2
			isSel := idx == sel
			isFocused := tab.Layout != nil && tab.Layout.Focus == pid

			rowBg := bg
			if isSel {
				rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHigh)
			}
			rowRect := layout.Rect{X: inner.X, Y: y, W: inner.W, H: rowH}
			mg.Rows = append(mg.Rows, HitRow{Index: idx, Rect: rowRect})
			fillRect(screen, rowRect, ' ', tcell.StyleDefault.Background(rowBg))
			if isSel {
				for dy := 0; dy < rowH; dy++ {
					putActiveBar(screen, inner.X, y+dy, pal.Focus)
				}
			} else if isFocused {
				for dy := 0; dy < rowH; dy++ {
					putActiveBar(screen, inner.X, y+dy, pal.Accent)
				}
			}

			col := inner.X + 2
			rightX := inner.X + inner.W - 2
			if rightX <= col {
				rightX = inner.X + inner.W - 1
			}

			var addr, word string
			var t *hc.Terminal
			if pane != nil {
				addr = state.MaskTargetIP(pane.TerminalAddr)
				t = st.Terminals[pane.TerminalAddr]
				word, _, _, _ = st.TerminalStatus(pane.TerminalAddr)
			}

			dot, dotCol := StatusDotForWordStyled(word, false, cfg.StatusIndicators, pal)
			if rightX > col+4 {
				screen.SetContent(rightX, textY, dot, nil, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
				rightX -= 2
			}
			var rightMeta []string
			if word != "" {
				rightMeta = append(rightMeta, word)
			}
			if addr != "" && inner.W >= 42 {
				rightMeta = append(rightMeta, addr)
			}
			if isFocused {
				if tab.Zoomed {
					rightMeta = append(rightMeta, "zoomed")
				} else if len(paneIDs) > 1 {
					rightMeta = append(rightMeta, "focused")
				}
			}
			if len(rightMeta) > 0 {
				metaStr := strings.Join(rightMeta, " · ")
				mw := runewidth.StringWidth(metaStr)
				if rightX-mw > col+8 {
					metaStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1)
					if isFocused {
						metaStyle = tcell.StyleDefault.Background(rowBg).Foreground(pal.Focus).Bold(true)
					}
					drawText(screen, rightX-mw, textY, mw, metaStr, metaStyle)
					rightX -= mw + 2
				}
			}

			numStr := fmt.Sprintf("%d: ", idx+1)
			numW := runewidth.StringWidth(numStr)
			drawText(screen, col, textY, numW, numStr, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1).Bold(isFocused || isSel))
			col += numW

			prog := programs.Resolve(t)
			if ic := prog.Icon(iconStyle); ic != 0 && col+2 < rightX {
				icCol := prog.Color
				if icCol == tcell.ColorDefault {
					icCol = pal.Accent
				}
				screen.SetContent(col, textY, ic, nil, tcell.StyleDefault.Background(rowBg).Foreground(icCol))
				col += 2
			}

			if avail := rightX - col; avail > 0 {
				name := state.TerminalCustomName(t, pane)
				if name == "" {
					if prog.Name != "" {
						name = prog.Name
					} else if t != nil {
						name = t.DisplayName()
					}
				}
				if name == "" {
					name = addr
				}
				name = state.MaskTargetIP(name)
				stLbl := tcell.StyleDefault.Background(rowBg).Foreground(pal.Text)
				if isSel || isFocused {
					stLbl = stLbl.Bold(true)
				}
				drawText(screen, col, textY, avail, name, stLbl)
			}
		}
	}

	if actionBarH > 0 {
		var btns []modalActionBtn
		hasPanes := tab != nil && len(paneIDs) > 0
		multiOrZoomed := tab != nil && (len(paneIDs) > 1 || tab.Zoomed)
		switch {
		case inner.W >= 72:
			if hasPanes {
				btns = append(btns, modalActionBtn{"pane:focus", HotkeyChip{Label: "Focus", HotkeyIdx: 0, Tone: ChipPrimary}})
			}
			btns = append(btns, modalActionBtn{"pane:split_v", HotkeyChip{Label: "V-Split", HotkeyIdx: 0, Tone: ChipIdle}})
			btns = append(btns, modalActionBtn{"pane:split_h", HotkeyChip{Label: "H-Split", HotkeyIdx: 2, Tone: ChipIdle}})
			if multiOrZoomed {
				zoomLbl, zoomIdx := "Zoom", 0
				if tab.Zoomed {
					zoomLbl, zoomIdx = "Unzoom", 2
				}
				btns = append(btns, modalActionBtn{"pane:zoom", HotkeyChip{Label: zoomLbl, HotkeyIdx: zoomIdx, Tone: ChipIdle}})
			}
			if tab != nil && len(paneIDs) > 1 {
				btns = append(btns, modalActionBtn{"pane:break", HotkeyChip{Label: "Break", HotkeyIdx: -1, Tone: ChipIdle}})
			}
			if hasPanes {
				btns = append(btns, modalActionBtn{"pane:rename", HotkeyChip{Label: "Rename", HotkeyIdx: 0, Tone: ChipIdle}})
				btns = append(btns, modalActionBtn{"pane:close", HotkeyChip{Label: "Close Pane", HotkeyIdx: 0, Tone: ChipDanger}})
			}
		case inner.W >= 60:
			if hasPanes {
				btns = append(btns, modalActionBtn{"pane:focus", HotkeyChip{Label: "Focus", HotkeyIdx: 0, Tone: ChipPrimary}})
			}
			btns = append(btns, modalActionBtn{"pane:split_v", HotkeyChip{Label: "V-Split", HotkeyIdx: 0, Tone: ChipIdle}})
			btns = append(btns, modalActionBtn{"pane:split_h", HotkeyChip{Label: "H-Split", HotkeyIdx: 2, Tone: ChipIdle}})
			if multiOrZoomed {
				zoomLbl, zoomIdx := "Zoom", 0
				if tab.Zoomed {
					zoomLbl, zoomIdx = "Unzoom", 2
				}
				btns = append(btns, modalActionBtn{"pane:zoom", HotkeyChip{Label: zoomLbl, HotkeyIdx: zoomIdx, Tone: ChipIdle}})
			}
			if hasPanes {
				btns = append(btns, modalActionBtn{"pane:rename", HotkeyChip{Label: "Rename", HotkeyIdx: 0, Tone: ChipIdle}})
				btns = append(btns, modalActionBtn{"pane:close", HotkeyChip{Label: "Close", HotkeyIdx: 0, Tone: ChipDanger}})
			}
		case inner.W >= 32:
			if hasPanes {
				btns = append(btns, modalActionBtn{"pane:focus", HotkeyChip{Label: "Focus", HotkeyIdx: 0, Tone: ChipPrimary}})
			}
			btns = append(btns, modalActionBtn{"pane:split_v", HotkeyChip{Label: "Split", HotkeyIdx: -1, Tone: ChipIdle}})
			if hasPanes {
				btns = append(btns, modalActionBtn{"pane:rename", HotkeyChip{Label: "Rename", HotkeyIdx: 0, Tone: ChipIdle}})
				btns = append(btns, modalActionBtn{"pane:close", HotkeyChip{Label: "Close", HotkeyIdx: 0, Tone: ChipDanger}})
			}
		case inner.W >= 26:
			if hasPanes {
				btns = append(btns, modalActionBtn{"pane:focus", HotkeyChip{Label: "Go", HotkeyIdx: -1, Tone: ChipPrimary}})
			}
			btns = append(btns, modalActionBtn{"pane:split_v", HotkeyChip{Label: "Split", HotkeyIdx: -1, Tone: ChipIdle}})
			if hasPanes {
				btns = append(btns, modalActionBtn{"pane:rename", HotkeyChip{Label: "Ren", HotkeyIdx: -1, Tone: ChipIdle}})
				btns = append(btns, modalActionBtn{"pane:close", HotkeyChip{Label: "Close", HotkeyIdx: 0, Tone: ChipDanger}})
			}
		default:
			if hasPanes {
				btns = append(btns, modalActionBtn{"pane:focus", HotkeyChip{Label: "Go", HotkeyIdx: -1, Tone: ChipPrimary}})
			}
			btns = append(btns, modalActionBtn{"pane:split_v", HotkeyChip{Label: "Split", HotkeyIdx: -1, Tone: ChipIdle}})
			if hasPanes {
				btns = append(btns, modalActionBtn{"pane:close", HotkeyChip{Label: "Close", HotkeyIdx: 0, Tone: ChipDanger}})
			}
		}
		drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, btns)
	}
	return mg
}

func formatUptimeMs(ms uint64) string {
	d := time.Duration(ms) * time.Millisecond
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm %ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	hours := int(d.Hours())
	if hours >= 24 {
		return fmt.Sprintf("%dd %dh", hours/24, hours%24)
	}
	return fmt.Sprintf("%dh %dm", hours, int(d.Minutes())%60)
}

func posixQuoteModalArg(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func renderCoreHealthModal(screen tcell.Screen, full layout.Rect, m *state.ModalState, pal config.Palette) ModalGeometry {
	desiredH := 16
	showCopyLinger := false
	if m != nil && m.CoreStatus != nil {
		extra := len(m.CoreStatus.Holders)
		if extra > 4 {
			extra = 4
		}
		desiredH = 14 + extra
		if m.CoreStatus.KeepsRunningAfterLogout != nil && !*m.CoreStatus.KeepsRunningAfterLogout {
			showCopyLinger = true
			desiredH += 2
		}
	}
	box := centeredRect(full, 72, minInt(22, desiredH))
	footer := modalFooter(box.W, "r refresh  esc close", "r · esc")
	if showCopyLinger {
		footer = modalFooter(box.W, "r refresh  c copy linger cmd  esc close", "r · c · esc")
	}
	inner, mg := drawBox(screen, box, "herdr-core Health", footer, pal)
	if inner.Empty() {
		return mg
	}
	bg := modalBodyBg(pal)
	lblStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1)
	valStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Text)
	okStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Green)
	warnStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Yellow)
	errStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Red)

	actionRuleY := inner.Y + inner.H - 2
	actionBarY := inner.Y + inner.H - 1
	bodyBottom := actionRuleY
	if inner.H < 5 {
		bodyBottom = inner.Y + inner.H
	}

	y := inner.Y + 1
	labelW := 14
	valX := inner.X + 2 + labelW
	valW := inner.X + inner.W - valX - 1
	putKV := func(k, v string, st tcell.Style) {
		if y >= bodyBottom {
			return
		}
		drawText(screen, inner.X+2, y, labelW-1, k, lblStyle)
		if valW > 1 {
			drawText(screen, valX, y, valW, v, st)
		}
		y++
	}

	switch {
	case m == nil || m.CoreStatusLoading:
		drawText(screen, inner.X+2, y, inner.W-4, "Querying herdr-core server.status…", lblStyle)
	case m.CoreStatusErr != "":
		drawText(screen, inner.X+2, y, inner.W-4, "Error: "+m.CoreStatusErr, errStyle)
	case m.CoreStatus != nil:
		st := m.CoreStatus
		coreDesc := st.Core.Name
		if st.Core.ID != "" {
			if coreDesc != "" {
				coreDesc += " (" + st.Core.ID + ")"
			} else {
				coreDesc = st.Core.ID
			}
		}
		putKV("Core", coreDesc, valStyle.Bold(true))
		putKV("Version", fmt.Sprintf("%s  (pid %d, up %s)", st.Version, st.PID, formatUptimeMs(st.UptimeMs)), valStyle)
		putKV("Terminals", fmt.Sprintf("%d live, %d finished", st.Live, st.Finished), valStyle)

		installDesc := "plain install (hc update supported)"
		if st.InstalledBy != nil && strings.TrimSpace(*st.InstalledBy) != "" {
			installDesc = strings.TrimSpace(*st.InstalledBy) + " (managed externally)"
		}
		putKV("Installed by", installDesc, valStyle)

		// Logout persistence / systemd linger.
		if st.KeepsRunningAfterLogout != nil {
			if *st.KeepsRunningAfterLogout {
				putKV("At logout", "keeps running (linger enabled)", okStyle)
			} else {
				putKV("At logout", "! stops at logout (linger disabled)", warnStyle.Bold(true))
				lingerUser := "<user>"
				if st.LogoutLingerUser != nil && strings.TrimSpace(*st.LogoutLingerUser) != "" {
					lingerUser = posixQuoteModalArg(strings.TrimSpace(*st.LogoutLingerUser))
				}
				putKV("Enable cmd", "sudo loginctl enable-linger -- "+lingerUser, valStyle)
			}
		} else {
			putKV("At logout", "n/a", lblStyle)
		}

		// Holders (current + draining after an hc upgrade).
		draining := 0
		for _, h := range st.Holders {
			if !h.Current {
				draining++
			}
		}
		holderSummary := fmt.Sprintf("%d active", len(st.Holders))
		holderSt := okStyle
		if draining > 0 {
			holderSummary = fmt.Sprintf("%d total (%d draining from older hc build)", len(st.Holders), draining)
			holderSt = warnStyle
		}
		putKV("Holders", holderSummary, holderSt)
		for _, h := range st.Holders {
			if y >= bodyBottom {
				break
			}
			tag := "current"
			hSt := valStyle
			if !h.Current {
				tag = "draining"
				hSt = warnStyle
			}
			line := fmt.Sprintf("pid %-6d  %-8s  %d live", h.PID, tag, h.Terminals)
			putKV("", line, hSt)
		}
	}

	if inner.H >= 5 {
		btns := []modalActionBtn{
			{"core:refresh", HotkeyChip{Label: "Refresh", HotkeyIdx: 0, Tone: ChipPrimary}},
		}
		if showCopyLinger {
			btns = append(btns, modalActionBtn{"core:copy_linger", HotkeyChip{Label: "Copy Linger Cmd", HotkeyIdx: 0, Tone: ChipIdle}})
		}
		btns = append(btns, modalActionBtn{"close", HotkeyChip{Label: "Close", HotkeyIdx: -1, Tone: ChipIdle}})
		drawModalActionBar(screen, inner, actionRuleY, actionBarY, pal, &mg, btns)
	}
	return mg
}
