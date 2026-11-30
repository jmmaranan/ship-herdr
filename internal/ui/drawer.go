package ui

import (
	"fmt"
	"math"
	"path"
	"strings"
	"unicode"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/workspace"
)

// DrawerTab selects which top-level tab is active in the Files & Changes drawer.
type DrawerTab int

const (
	DrawerTabFiles DrawerTab = iota
	DrawerTabChanges
)

// DrawerFocus indicates which region inside the drawer currently holds keyboard focus.
type DrawerFocus int

const (
	DrawerFocusList DrawerFocus = iota
	DrawerFocusDetail
	DrawerFocusFilter
)

// DrawerViewModel carries all pure display data required to render the Files & Changes panel
// without coupling package ui to internal/state.
type DrawerViewModel struct {
	PanelMode      string        // "split" (mirrored FILES + CHANGES), "tabbed", or "" (legacy tabbed+stacked)
	PanelFocused   bool          // true when the Code panel holds keyboard focus (ModeDrawer)
	SplitRatio     float64       // FILES vs CHANGES split ratio in split mode (0.15..0.85)
	Dock           PanelDockEdge // DockRight (default), DockLeft, DockTop, DockBottom, or DockNone
	RowStep        int           // vertical row pitch (1=compact, 2=comfortable; <=1 treated as 1)
	Tab            DrawerTab
	Focus          DrawerFocus
	Mobile         bool
	ShowDetail     bool
	WorkspaceName  string
	RootDir        string
	Machine        string
	Loading        bool
	Error          string
	Filter         string
	IncludeHidden  bool
	FilesTruncated bool
	TreeEntries    []workspace.TreeEntry
	FileSelected   int
	FileScroll     int
	Preview        *workspace.FilePreview
	PreviewScroll  int
	PreviewCursor  int // 1-based line, 0=none
	Repo           workspace.GitRepoInfo
	ChangeSelected int
	ChangeScroll   int
	ShowStaged     bool
	Diff           *workspace.FileDiff
	DiffScroll     int
	DiffCursor     int // 0-based index into Diff.Lines, -1=none
}

// DrawerGeometry holds the computed regions and hit-test targets for a rendered drawer frame.
type DrawerGeometry struct {
	Rect            layout.Rect
	ResizeX         int // desktop horizontal resize border X (-1 if none)
	ResizeY         int // desktop vertical resize border Y (-1 if none)
	ListRect        layout.Rect
	FilesListRect   layout.Rect
	ChangesListRect layout.Rect
	DividerRect     layout.Rect
	DividerVertical bool
	DetailRect      layout.Rect
	Buttons         []ModalButtonHit
	ListRows        []HitRow
	FilesRows       []HitRow
	ChangesRows     []HitRow
	DetailRows      []HitRow
}

// FormatByteSize formats a byte count into a compact human-readable string (B, KB, MB, GB).
func FormatByteSize(n int64) string {
	if n < 0 {
		n = 0
	}
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case n < kb:
		return fmt.Sprintf("%d B", n)
	case n < mb:
		return fmt.Sprintf("%.1f KB", float64(n)/float64(kb))
	case n < gb:
		return fmt.Sprintf("%.1f MB", float64(n)/float64(mb))
	default:
		return fmt.Sprintf("%.1f GB", float64(n)/float64(gb))
	}
}

// RenderDrawer renders the Files & Changes drawer inside rect using single-pass lineBuf flushing,
// returning cursor position (when the filter input is focused) and hit-test geometry.
func RenderDrawer(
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

	// Unified mirrored panel renderer (split or tabbed + drill-in detail + all 4 dock edges).
	if vm.PanelMode == "split" || vm.PanelMode == "tabbed" {
		return renderMirroredDrawer(screen, rect, pal, vm)
	}

	hasLeftBorder := !vm.Mobile && rect.W >= 2
	innerX := rect.X
	innerW := rect.W
	leftCol := 0
	if hasLeftBorder {
		geom.ResizeX = rect.X
		innerX = rect.X + 1
		innerW = rect.W - 1
		leftCol = 1
	}

	bg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	borderCol := pal.Surface1
	if vm.PanelFocused {
		borderCol = pal.Focus
	}
	borderStyle := tcell.StyleDefault.Background(bg).Foreground(borderCol)
	headerBg := m3SurfaceBg(pal, pal.PanelBg, pal.Surface)
	headerBorderStyle := tcell.StyleDefault.Background(headerBg).Foreground(borderCol)
	innerBounds := layout.Rect{X: innerX, Y: rect.Y, W: innerW, H: rect.H}

	var lb lineBuf
	flushRow := func(y int, bStyle tcell.Style) {
		if hasLeftBorder {
			lb.setRune(0, '│', bStyle)
		}
		lb.flush(screen, rect.X, y)
	}

	// --- Row 0: Header tabs + [↻] + [✕] ---
	renderDrawerHeaderRow(&lb, rect, leftCol, innerX, innerW, innerBounds, pal, vm, &geom)
	flushRow(rect.Y, headerBorderStyle)
	if rect.H == 1 {
		return 0, 0, false, geom
	}

	// --- Row 1: Context bar (Files filter + [.dot], or Changes branch + [Unstaged]/[Staged]) ---
	curX, curY, curVisible = renderDrawerContextRow(&lb, rect, leftCol, innerX, innerW, innerBounds, pal, vm, &geom)
	flushRow(rect.Y+1, borderStyle)
	if rect.H == 2 {
		return curX, curY, curVisible, geom
	}

	// Determine body and footer layout.
	hasFooter := rect.H >= 4
	bodyH := rect.H - 2
	if hasFooter {
		bodyH = rect.H - 3
	}
	bodyRect := layout.Rect{X: innerX, Y: rect.Y + 2, W: innerW, H: bodyH}

	// Responsive split calculation.
	hasDetail := (vm.Tab == DrawerTabFiles && vm.Preview != nil) || (vm.Tab == DrawerTabChanges && vm.Diff != nil)
	sideBySide := !vm.Mobile && innerW >= 72
	stacked := false

	switch {
	case vm.Mobile:
		if vm.ShowDetail {
			geom.DetailRect = bodyRect
		} else {
			geom.ListRect = bodyRect
		}
	case sideBySide:
		listW := int(math.Round(float64(innerW) * 0.38))
		if listW < 26 {
			listW = 26
		}
		if maxListW := innerW - 21; listW > maxListW {
			listW = maxListW
		}
		if listW < 1 {
			listW = 1
		}
		geom.ListRect = layout.Rect{X: innerX, Y: bodyRect.Y, W: listW, H: bodyRect.H}
		detailW := innerW - listW - 1
		if detailW > 0 {
			geom.DetailRect = layout.Rect{X: innerX + listW + 1, Y: bodyRect.Y, W: detailW, H: bodyRect.H}
		}
	default:
		// Docked desktop (< 72 cols): stacked list + detail when detail is present and height allows.
		if hasDetail && bodyRect.H >= 6 {
			stacked = true
			listH := int(math.Round(float64(bodyRect.H) * 0.40))
			if bodyRect.H >= 8 && listH < 5 {
				listH = 5
			} else if listH < 3 {
				listH = 3
			}
			if maxListH := bodyRect.H - 3; listH > maxListH {
				listH = maxListH
			}
			geom.ListRect = layout.Rect{X: innerX, Y: bodyRect.Y, W: innerW, H: listH}
			geom.DetailRect = layout.Rect{
				X: innerX,
				Y: bodyRect.Y + listH + 1,
				W: innerW,
				H: bodyRect.H - listH - 1,
			}
		} else {
			geom.ListRect = bodyRect
		}
	}

	// Render body rows using single-pass lineBuf flushing.
	switch {
	case sideBySide:
		renderDrawerSideBySide(&lb, rect, leftCol, innerBounds, pal, vm, &geom, flushRow, borderStyle)
	case stacked:
		renderDrawerListSection(&lb, rect, leftCol, pal, vm, &geom, flushRow, borderStyle)
		// Horizontal divider between stacked list and detail.
		divY := geom.ListRect.Y + geom.ListRect.H
		divColor := pal.Surface1
		if vm.Focus == DrawerFocusDetail {
			if vm.PanelFocused {
				divColor = pal.Focus
			} else {
				divColor = pal.Accent
			}
		}
		lb.reset(rect.W, "─", tcell.StyleDefault.Background(bg).Foreground(divColor))
		if hasLeftBorder {
			lb.setRune(0, '├', borderStyle)
		}
		lb.flush(screen, rect.X, divY)
		renderDrawerDetailSection(&lb, rect, leftCol, innerBounds, pal, vm, &geom, flushRow, borderStyle)
	default:
		if !geom.ListRect.Empty() {
			renderDrawerListSection(&lb, rect, leftCol, pal, vm, &geom, flushRow, borderStyle)
		}
		if !geom.DetailRect.Empty() {
			renderDrawerDetailSection(&lb, rect, leftCol, innerBounds, pal, vm, &geom, flushRow, borderStyle)
		}
	}

	// --- Footer row ---
	if hasFooter {
		footerY := rect.Y + rect.H - 1
		renderDrawerFooterRow(&lb, rect, leftCol, innerW, pal, vm)
		flushRow(footerY, headerBorderStyle)
	}

	return curX, curY, curVisible, geom
}

func addDrawerButton(geom *DrawerGeometry, id string, x, y, w int, bounds layout.Rect) bool {
	if w <= 0 || id == "" {
		return false
	}
	r := layout.Rect{X: x, Y: y, W: w, H: 1}
	if r.X < bounds.X || r.Y < bounds.Y || r.X+r.W > bounds.X+bounds.W || r.Y+r.H > bounds.Y+bounds.H {
		return false
	}
	for _, existing := range geom.Buttons {
		if rectsOverlap(existing.Rect, r) {
			return false
		}
	}
	geom.Buttons = append(geom.Buttons, ModalButtonHit{ID: id, Rect: r})
	return true
}

func rectsOverlap(a, b layout.Rect) bool {
	if a.Empty() || b.Empty() {
		return false
	}
	return a.X < b.X+b.W && b.X < a.X+a.W && a.Y < b.Y+b.H && b.Y < a.Y+a.H
}

func renderDrawerHeaderRow(
	lb *lineBuf,
	rect layout.Rect,
	leftCol, innerX, innerW int,
	bounds layout.Rect,
	pal config.Palette,
	vm DrawerViewModel,
	geom *DrawerGeometry,
) {
	bg := m3SurfaceBg(pal, pal.PanelBg, pal.Surface)
	baseStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0)
	lb.reset(rect.W, " ", baseStyle)
	if innerW <= 0 {
		return
	}

	y := rect.Y
	rightLimit := leftCol + innerW // exclusive column in lb

	// Right-aligned close and refresh chips.
	closeChip := HotkeyChip{Label: "✕", HotkeyIdx: -1, Tone: ChipIdle}
	closeW := closeChip.Width()
	if innerW >= closeW {
		cx := rightLimit - closeW
		if addDrawerButton(geom, "close", rect.X+cx, y, closeW, bounds) {
			drawHotkeyChipInto(lb, cx, closeChip, pal)
			rightLimit = cx - 1
		}
	}

	refChip := HotkeyChip{Label: "↻", HotkeyIdx: -1, Tone: ChipIdle}
	if vm.Loading {
		refChip = HotkeyChip{Label: "↻", HotkeyIdx: 0, Tone: ChipWarn}
	}
	refW := refChip.Width()
	if rightLimit-leftCol >= refW+1 {
		rx := rightLimit - refW
		if addDrawerButton(geom, "refresh", rect.X+rx, y, refW, bounds) {
			drawHotkeyChipInto(lb, rx, refChip, pal)
			rightLimit = rx - 1
		}
	}

	// Left-aligned Files and Changes (N) tab chips with adaptive compact labels on tiny widths.
	availTabs := rightLimit - leftCol
	if availTabs <= 0 {
		return
	}

	filesLbl := "Files"
	changesLbl := "Changes"
	if n := len(vm.Repo.Files); n > 0 {
		changesLbl = fmt.Sprintf("Changes (%d)", n)
	}
	fw := runewidth.StringWidth(filesLbl) + 2
	cw := runewidth.StringWidth(changesLbl) + 2

	if fw+1+cw > availTabs {
		if n := len(vm.Repo.Files); n > 0 {
			changesLbl = fmt.Sprintf("Chg(%d)", n)
		} else {
			changesLbl = "Chg"
		}
		cw = runewidth.StringWidth(changesLbl) + 2
	}
	if fw+1+cw > availTabs {
		filesLbl = "F"
		changesLbl = "C"
		fw = 3
		cw = 3
	}

	activeTone := ChipPrimary
	if vm.PanelFocused {
		activeTone = ChipFocused
	}
	col := leftCol
	if col+fw <= rightLimit {
		chip := HotkeyChip{Label: filesLbl, HotkeyIdx: 0, Tone: ChipIdle}
		if vm.Tab == DrawerTabFiles {
			chip.Tone = activeTone
		}
		if addDrawerButton(geom, "tab:files", rect.X+col, y, fw, bounds) {
			drawHotkeyChipInto(lb, col, chip, pal)
			col += fw + 1
		}
	}

	if col+cw <= rightLimit {
		chip := HotkeyChip{Label: changesLbl, HotkeyIdx: 0, Tone: ChipIdle}
		if vm.Tab == DrawerTabChanges {
			chip.Tone = activeTone
		}
		if addDrawerButton(geom, "tab:changes", rect.X+col, y, cw, bounds) {
			drawHotkeyChipInto(lb, col, chip, pal)
			col += cw + 1
		}
	}

	// Optional workspace / machine context badge when wide space remains.
	if rightLimit-col >= 8 && (vm.WorkspaceName != "" || vm.Machine != "") {
		ctxLbl := vm.WorkspaceName
		if vm.Machine != "" {
			if ctxLbl != "" {
				ctxLbl += "@" + vm.Machine
			} else {
				ctxLbl = "@" + vm.Machine
			}
		}
		if ctxLbl != "" {
			lb.drawText(col+1, rightLimit-col-1, ctxLbl, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		}
	}
}

func renderDrawerContextRow(
	lb *lineBuf,
	rect layout.Rect,
	leftCol, innerX, innerW int,
	bounds layout.Rect,
	pal config.Palette,
	vm DrawerViewModel,
	geom *DrawerGeometry,
) (curX, curY int, curVisible bool) {
	bg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	baseStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0)
	lb.reset(rect.W, " ", baseStyle)
	if innerW <= 0 {
		return 0, 0, false
	}
	y := rect.Y + 1
	rightLimit := leftCol + innerW

	if vm.Tab == DrawerTabFiles {
		// Right-aligned .dot hidden-files toggle chip.
		dotTone := ChipIdle
		if vm.IncludeHidden {
			dotTone = ChipActive
		}
		dotChip := HotkeyChip{Label: ".dot", HotkeyIdx: 0, Tone: dotTone}
		dotW := dotChip.Width()
		if innerW >= dotW+2 {
			dx := rightLimit - dotW
			if addDrawerButton(geom, "hidden", rect.X+dx, y, dotW, bounds) {
				drawHotkeyChipInto(lb, dx, dotChip, pal)
				rightLimit = dx - 1
			}
		}

		// Optional truncated indicator when file listing hit MaxEntries.
		if vm.FilesTruncated && rightLimit-leftCol >= 14 {
			truncLbl := "trunc"
			tw := runewidth.StringWidth(truncLbl)
			tx := rightLimit - tw
			lb.drawText(tx, tw, truncLbl, tcell.StyleDefault.Background(bg).Foreground(pal.Yellow))
			rightLimit = tx - 1
		}

		// Filter field takes remaining width on the left.
		filterW := rightLimit - leftCol
		if filterW >= 3 {
			filterBg := pal.Surface0
			prefixCol := pal.Overlay1
			if vm.Focus == DrawerFocusFilter {
				prefixCol = pal.Accent
			}
			lb.fillRange(leftCol, filterW, " ", tcell.StyleDefault.Background(filterBg).Foreground(pal.Text))
			addDrawerButton(geom, "filter", rect.X+leftCol, y, filterW, bounds)

			prefix := "/ "
			pw := runewidth.StringWidth(prefix)
			lb.drawText(leftCol, minInt(pw, filterW), prefix, tcell.StyleDefault.Background(filterBg).Foreground(prefixCol).Bold(vm.Focus == DrawerFocusFilter))

			textCol := leftCol + pw
			textMax := filterW - pw
			if textMax > 0 {
				if vm.Filter == "" {
					placeholder := "filter files"
					if textMax < runewidth.StringWidth(placeholder) {
						placeholder = "filter"
					}
					lb.drawText(textCol, textMax, placeholder, tcell.StyleDefault.Background(filterBg).Foreground(pal.Overlay0))
				} else {
					visibleFilter := tailToWidth(vm.Filter, textMax)
					lb.drawText(textCol, textMax, visibleFilter, tcell.StyleDefault.Background(filterBg).Foreground(pal.Text))
					if vm.Focus == DrawerFocusFilter {
						curX = rect.X + textCol + runewidth.StringWidth(visibleFilter)
						if curX >= rect.X+leftCol+filterW {
							curX = rect.X + leftCol + filterW - 1
						}
						curY = y
						curVisible = true
					}
				}
			}
			if vm.Focus == DrawerFocusFilter && !curVisible {
				curX = rect.X + minInt(leftCol+pw, leftCol+filterW-1)
				curY = y
				curVisible = true
			}
		}
		return curX, curY, curVisible
	}

	// Changes tab context row: branch summary + Unstaged / Staged toggle chips when Repo.IsRepo.
	if vm.Repo.IsRepo {
		stagedLbl := "Staged"
		unstagedLbl := "Unstaged"
		if innerW < 38 {
			stagedLbl = "Stg"
			unstagedLbl = "Unstg"
		}
		stgChip := HotkeyChip{Label: stagedLbl, HotkeyIdx: 0, Tone: ChipIdle}
		ustgChip := HotkeyChip{Label: unstagedLbl, HotkeyIdx: 0, Tone: ChipIdle}
		if vm.ShowStaged {
			stgChip.Tone = ChipPrimary
		} else {
			ustgChip.Tone = ChipPrimary
		}
		sw := stgChip.Width()
		uw := ustgChip.Width()

		if rightLimit-leftCol >= sw {
			sx := rightLimit - sw
			if addDrawerButton(geom, "diff:staged", rect.X+sx, y, sw, bounds) {
				drawHotkeyChipInto(lb, sx, stgChip, pal)
				rightLimit = sx - 1
			}
		}
		if rightLimit-leftCol >= uw {
			ux := rightLimit - uw
			if addDrawerButton(geom, "diff:unstaged", rect.X+ux, y, uw, bounds) {
				drawHotkeyChipInto(lb, ux, ustgChip, pal)
				rightLimit = ux - 1
			}
		}

		avail := rightLimit - leftCol
		if avail > 0 {
			col := leftCol
			branchText := vm.Repo.Branch
			if vm.Repo.Detached {
				if len(vm.Repo.HeadOID) >= 7 {
					branchText = "detached@" + vm.Repo.HeadOID[:7]
				} else {
					branchText = "detached"
				}
			} else if branchText == "" {
				branchText = "HEAD"
			}

			// Reserve room for +ahead/-behind badges if present.
			abAhead := ""
			abBehind := ""
			if vm.Repo.Ahead > 0 {
				abAhead = fmt.Sprintf("+%d", vm.Repo.Ahead)
			}
			if vm.Repo.Behind > 0 {
				abBehind = fmt.Sprintf("-%d", vm.Repo.Behind)
			}
			abW := 0
			if abAhead != "" {
				abW += 1 + runewidth.StringWidth(abAhead)
			}
			if abBehind != "" {
				abW += 1 + runewidth.StringWidth(abBehind)
			}

			// Draw branch glyph + name.
			prefix := "⎇ "
			if avail < 6 {
				prefix = ""
			}
			if prefix != "" {
				lb.drawText(col, 2, prefix, tcell.StyleDefault.Background(bg).Foreground(pal.Mauve).Bold(true))
				col += 2
			}
			rem := rightLimit - col
			branchMax := rem
			if abW > 0 && rem-abW >= 4 {
				branchMax = rem - abW
			} else {
				abAhead, abBehind = "", ""
			}
			if branchMax > 0 {
				drawn := truncateRunewidth(branchText, branchMax)
				if runewidth.StringWidth(branchText) <= branchMax {
					drawn = branchText
				}
				lb.drawText(col, branchMax, drawn, tcell.StyleDefault.Background(bg).Foreground(pal.Text).Bold(true))
				col += runewidth.StringWidth(drawn)
			}
			if abAhead != "" && col+1+runewidth.StringWidth(abAhead) <= rightLimit {
				col++
				w := runewidth.StringWidth(abAhead)
				lb.drawText(col, w, abAhead, tcell.StyleDefault.Background(bg).Foreground(pal.Green).Bold(true))
				col += w
			}
			if abBehind != "" && col+1+runewidth.StringWidth(abBehind) <= rightLimit {
				col++
				w := runewidth.StringWidth(abBehind)
				lb.drawText(col, w, abBehind, tcell.StyleDefault.Background(bg).Foreground(pal.Red).Bold(true))
			}
		}
	} else {
		lb.drawText(leftCol, innerW, "Not a git repo", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
	}
	return 0, 0, false
}

// --- Side-by-side body rendering (wide desktop) ---

func renderDrawerSideBySide(
	lb *lineBuf,
	rect layout.Rect,
	leftCol int,
	bounds layout.Rect,
	pal config.Palette,
	vm DrawerViewModel,
	geom *DrawerGeometry,
	flushRow func(y int, bStyle tcell.Style),
	borderStyle tcell.Style,
) {
	listRect := geom.ListRect
	detailRect := geom.DetailRect
	bodyH := listRect.H
	if detailRect.H > bodyH {
		bodyH = detailRect.H
	}
	if bodyH <= 0 {
		return
	}

	bg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	baseStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Text)

	listState := prepareListState(vm, listRect.H)
	detailState := prepareDetailState(vm, maxInt(0, detailRect.H-1))

	splitCol := leftCol + listRect.W
	detailStartCol := splitCol + 1
	splitStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Surface1)
	if vm.Focus == DrawerFocusDetail {
		splitStyle = tcell.StyleDefault.Background(bg).Foreground(pal.Accent)
	}
	scrollCueStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true)

	for r := 0; r < bodyH; r++ {
		y := listRect.Y + r
		lb.reset(rect.W, " ", baseStyle)

		// Left half: Files or Changes list row.
		if r < listRect.H {
			drawListRowInto(lb, leftCol, listRect.W, y, r, listState, pal, vm, geom, false)
		}

		// Center vertical divider (with list scroll cue on first/last row).
		if splitCol < rect.W {
			ch := '│'
			st := splitStyle
			if r == 0 && listState.hasAbove {
				ch, st = '▲', scrollCueStyle
			} else if r == listRect.H-1 && listState.hasBelow {
				ch, st = '▼', scrollCueStyle
			}
			lb.setRune(splitCol, ch, st)
		}

		// Right half: Detail action bar (r == 0) or detail body row (r > 0).
		if !detailRect.Empty() && r < detailRect.H && detailStartCol < rect.W {
			if r == 0 {
				drawDetailActionBarInto(lb, detailStartCol, detailRect.W, rect.X+detailStartCol, y, bounds, pal, vm, geom)
			} else {
				drawDetailBodyRowInto(lb, detailStartCol, detailRect.W, rect.X+detailStartCol, y, r-1, detailState, pal, vm, geom)
			}
		}

		flushRow(y, borderStyle)
	}
}

// --- Full-width list & detail sections (docked stacked desktop and mobile) ---

func renderDrawerListSection(
	lb *lineBuf,
	rect layout.Rect,
	leftCol int,
	pal config.Palette,
	vm DrawerViewModel,
	geom *DrawerGeometry,
	flushRow func(y int, bStyle tcell.Style),
	borderStyle tcell.Style,
) {
	listRect := geom.ListRect
	if listRect.Empty() {
		return
	}
	bg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	baseStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Text)
	ls := prepareListState(vm, listRect.H)

	for r := 0; r < listRect.H; r++ {
		y := listRect.Y + r
		lb.reset(rect.W, " ", baseStyle)
		drawListRowInto(lb, leftCol, listRect.W, y, r, ls, pal, vm, geom, true)
		flushRow(y, borderStyle)
	}
}

func renderDrawerDetailSection(
	lb *lineBuf,
	rect layout.Rect,
	leftCol int,
	bounds layout.Rect,
	pal config.Palette,
	vm DrawerViewModel,
	geom *DrawerGeometry,
	flushRow func(y int, bStyle tcell.Style),
	borderStyle tcell.Style,
) {
	detailRect := geom.DetailRect
	if detailRect.Empty() {
		return
	}
	bg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	baseStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Text)
	ds := prepareDetailState(vm, maxInt(0, detailRect.H-1))

	for r := 0; r < detailRect.H; r++ {
		y := detailRect.Y + r
		lb.reset(rect.W, " ", baseStyle)
		if r == 0 {
			drawDetailActionBarInto(lb, leftCol, detailRect.W, detailRect.X, y, bounds, pal, vm, geom)
		} else {
			drawDetailBodyRowInto(lb, leftCol, detailRect.W, detailRect.X, y, r-1, ds, pal, vm, geom)
		}
		flushRow(y, borderStyle)
	}
}

// --- List state & row drawing ---

func (vm DrawerViewModel) effectiveRowStep() int {
	if vm.RowStep > 1 {
		return vm.RowStep
	}
	return 1
}

type drawerListState struct {
	count    int
	scroll   int
	step     int
	hasAbove bool
	hasBelow bool
}

func prepareListState(vm DrawerViewModel, h int) drawerListState {
	step := 1
	count := len(vm.TreeEntries)
	scroll := vm.FileScroll
	if vm.Tab == DrawerTabChanges {
		step = vm.effectiveRowStep()
		count = len(vm.Repo.Files)
		scroll = vm.ChangeScroll
	}
	slots := VisibleRowSlots(h, step)
	if slots <= 0 || count <= 0 {
		return drawerListState{count: count, step: step}
	}
	maxScroll := count - slots
	if maxScroll < 0 {
		maxScroll = 0
	}
	if scroll > maxScroll {
		scroll = maxScroll
	}
	if scroll < 0 {
		scroll = 0
	}
	return drawerListState{
		count:    count,
		scroll:   scroll,
		step:     step,
		hasAbove: scroll > 0,
		hasBelow: scroll+slots < count,
	}
}

func drawListRowInto(
	lb *lineBuf,
	colStart, width, screenY, rowIdx int,
	ls drawerListState,
	pal config.Palette,
	vm DrawerViewModel,
	geom *DrawerGeometry,
	inlineScrollCue bool,
) {
	if width <= 0 {
		return
	}
	bg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	contentW := width
	if inlineScrollCue && (ls.hasAbove || ls.hasBelow) && width >= 4 {
		contentW = width - 1
		if rowIdx == 0 && ls.hasAbove {
			lb.setRune(colStart+width-1, '▲', tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
		} else if rowIdx == geom.ListRect.H-1 && ls.hasBelow {
			lb.setRune(colStart+width-1, '▼', tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
		}
	}

	// Empty / loading / error states rendered on row 0.
	if ls.count == 0 {
		if rowIdx == 0 {
			msg, fg := listEmptyMessage(vm, pal)
			lb.drawText(colStart+1, contentW-1, msg, tcell.StyleDefault.Background(bg).Foreground(fg))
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

	geom.ListRows = append(geom.ListRows, HitRow{
		Index: idx,
		Rect:  layout.Rect{X: geom.ListRect.X, Y: screenY, W: geom.ListRect.W, H: 1},
	})

	if vm.Tab == DrawerTabFiles {
		drawFileTreeRowInto(lb, colStart, contentW, idx, pal, vm)
	} else {
		drawChangeRowInto(lb, colStart, contentW, idx, pal, vm)
	}
}

func listEmptyMessage(vm DrawerViewModel, pal config.Palette) (string, tcell.Color) {
	if vm.Loading {
		if vm.Tab == DrawerTabFiles {
			return "Loading files…", pal.Yellow
		}
		return "Loading git status…", pal.Yellow
	}
	if vm.Error != "" {
		return "Error: " + vm.Error, pal.Red
	}
	if vm.Tab == DrawerTabFiles {
		if strings.TrimSpace(vm.Filter) != "" {
			return "No matching files", pal.Overlay0
		}
		return "No files found", pal.Overlay0
	}
	if !vm.Repo.IsRepo {
		return "Not a git repository", pal.Overlay0
	}
	return "Working tree clean", pal.Green
}

// fileTreePrefix builds a `tree`-CLI style box-drawing prefix (`│  `, `   `, `├─ `, `└─ `)
// for entry idx in a depth-ordered slice of workspace.TreeEntry items.
func fileTreePrefix(entries []workspace.TreeEntry, idx int) string {
	if idx < 0 || idx >= len(entries) {
		return ""
	}
	depth := entries[idx].Depth
	if depth < 0 {
		return ""
	}
	// Detect single root directory at depth 0 (e.g. "ship-herdr" wrapping all children)
	// so the root prints cleanly without a leading connector and depth >= 1 branches beneath it.
	depth0Count := 0
	for _, e := range entries {
		if e.Depth == 0 {
			depth0Count++
			if depth0Count > 1 {
				break
			}
		}
	}
	startDepth := 0
	if depth0Count == 1 && entries[0].Depth == 0 && entries[0].IsDir {
		startDepth = 1
	}
	if depth < startDepth {
		return ""
	}

	hasNextSibling := func(atDepth int) bool {
		for j := idx + 1; j < len(entries); j++ {
			if entries[j].Depth < atDepth {
				return false
			}
			if entries[j].Depth == atDepth {
				return true
			}
		}
		return false
	}

	var sb strings.Builder
	for d := startDepth; d < depth; d++ {
		if hasNextSibling(d) {
			sb.WriteString("│  ")
		} else {
			sb.WriteString("   ")
		}
	}
	if hasNextSibling(depth) {
		sb.WriteString("├─ ")
	} else {
		sb.WriteString("└─ ")
	}
	return sb.String()
}

func drawFileTreeRowInto(lb *lineBuf, colStart, width, idx int, pal config.Palette, vm DrawerViewModel) {
	entry := vm.TreeEntries[idx]
	isSelected := idx == vm.FileSelected

	rowBg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	rowFg := pal.Subtext0
	if isSelected {
		if vm.PanelFocused && vm.Focus == DrawerFocusList {
			rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHigh)
		} else {
			rowBg = m3SurfaceBg(pal, pal.ActiveRowBg, pal.SurfaceHigh)
		}
		rowFg = pal.Text
	} else {
		if entry.IsDir {
			rowFg = pal.Text
		}
	}
	rowStyle := tcell.StyleDefault.Background(rowBg).Foreground(rowFg)
	lb.fillRange(colStart, width, " ", rowStyle)

	col := colStart
	endCol := colStart + width

	if isSelected {
		barCol := pal.Accent
		if vm.PanelFocused && vm.Focus == DrawerFocusList {
			barCol = pal.Focus
		}
		lb.setRune(col, activeBarRune, tcell.StyleDefault.Background(rowBg).Foreground(barCol).Bold(true))
	}
	col++

	// `tree`-CLI style hierarchy connectors (`│  `, `├─ `, `└─ `), capped so filenames stay readable.
	prefix := fileTreePrefix(vm.TreeEntries, idx)
	if prefix != "" {
		maxPref := maxInt(0, width-10)
		pw := runewidth.StringWidth(prefix)
		if pw > maxPref && maxPref >= 3 {
			// Keep the trailing `├─ ` / `└─ ` branch intact when deeply nested.
			runes := []rune(prefix)
			if len(runes) > maxPref {
				prefix = string(runes[len(runes)-maxPref:])
				pw = runewidth.StringWidth(prefix)
			}
		}
		if pw > 0 && col+pw < endCol-2 {
			lb.drawText(col, pw, prefix, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay0))
			col += pw
		}
	}

	// Dir chevron (▾/▸) only for directories; files sit flush after `├─ ` / `└─ `.
	if entry.IsDir {
		chev := '▸'
		if entry.Expanded {
			chev = '▾'
		}
		if col < endCol {
			lb.setRune(col, chev, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
			col += 2
		}
	}

	// Right-aligned colorized GitStatus badge.
	badge := entry.GitStatus
	badgeW := 0
	if badge != "" && width >= 8 {
		badgeW = runewidth.StringWidth(badge)
		bx := endCol - badgeW - 1
		if bx > col {
			bCol := gitStatusColor(badge, pal)
			lb.drawText(bx, badgeW, badge, tcell.StyleDefault.Background(rowBg).Foreground(bCol).Bold(true))
		} else {
			badgeW = 0
		}
	}

	avail := endCol - col - 1
	if badgeW > 0 {
		avail -= badgeW + 1
	}
	if avail > 0 {
		nameStyle := rowStyle
		if isSelected || entry.IsDir {
			nameStyle = nameStyle.Bold(true)
		}
		lb.drawText(col, avail, entry.Name, nameStyle)
	}
}

func drawChangeRowInto(lb *lineBuf, colStart, width, idx int, pal config.Palette, vm DrawerViewModel) {
	f := vm.Repo.Files[idx]
	isSelected := idx == vm.ChangeSelected

	rowBg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	rowFg := pal.Subtext0
	if isSelected {
		rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHigh)
		rowFg = pal.Text
	} else if vm.effectiveRowStep() == 1 && idx%2 == 1 && pal.AltRowBg != tcell.ColorDefault {
		rowBg = pal.AltRowBg
	}
	rowStyle := tcell.StyleDefault.Background(rowBg).Foreground(rowFg)
	lb.fillRange(colStart, width, " ", rowStyle)

	col := colStart
	endCol := colStart + width

	if isSelected {
		barCol := pal.Accent
		if vm.PanelFocused && vm.Focus == DrawerFocusList {
			barCol = pal.Focus
		}
		lb.setRune(col, activeBarRune, tcell.StyleDefault.Background(rowBg).Foreground(barCol).Bold(true))
	}
	col++

	// Status badge (M/A/D/R/U/?).
	status := f.PrimaryStatus()
	if status == "" {
		status = "·"
	}
	stCol := gitStatusColor(status, pal)
	if col < endCol {
		lb.drawText(col, 1, status, tcell.StyleDefault.Background(rowBg).Foreground(stCol).Bold(true))
		col += 2
	}

	// Staged / unstaged marker (● staged, ○ unstaged, ◐ both, · untracked).
	if col+1 < endCol {
		var mark rune
		var markCol tcell.Color
		switch {
		case f.Untracked:
			mark, markCol = '·', pal.Teal
		case f.Staged && f.Unstaged:
			mark, markCol = '◐', pal.Peach
		case f.Staged:
			mark, markCol = '●', pal.Green
		default:
			mark, markCol = '○', pal.Yellow
		}
		lb.setRune(col, mark, tcell.StyleDefault.Background(rowBg).Foreground(markCol))
		col += 2
	}

	// Right-aligned +N / -N diffstats (or "bin").
	rightUsed := 0
	if f.Binary {
		binLbl := "bin"
		bw := runewidth.StringWidth(binLbl)
		if endCol-bw-1 > col+3 {
			lb.drawText(endCol-bw-1, bw, binLbl, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
			rightUsed = bw + 2
		}
	} else if f.Additions > 0 || f.Deletions > 0 {
		addStr := ""
		delStr := ""
		if f.Additions > 0 {
			addStr = fmt.Sprintf("+%d", f.Additions)
		}
		if f.Deletions > 0 {
			delStr = fmt.Sprintf("-%d", f.Deletions)
		}
		statW := runewidth.StringWidth(addStr) + runewidth.StringWidth(delStr)
		if addStr != "" && delStr != "" {
			statW++
		}
		if endCol-statW-1 > col+3 {
			sx := endCol - statW - 1
			if addStr != "" {
				aw := runewidth.StringWidth(addStr)
				lb.drawText(sx, aw, addStr, tcell.StyleDefault.Background(rowBg).Foreground(pal.Green))
				sx += aw + 1
			}
			if delStr != "" {
				dw := runewidth.StringWidth(delStr)
				lb.drawText(sx, dw, delStr, tcell.StyleDefault.Background(rowBg).Foreground(pal.Red))
			}
			rightUsed = statW + 2
		}
	}

	avail := endCol - col - rightUsed - 1
	if avail > 0 {
		displayPath := f.Path
		if vm.effectiveRowStep() > 1 {
			if slash := strings.LastIndexByte(f.Path, '/'); slash >= 0 && slash+1 < len(f.Path) {
				displayPath = f.Path[slash+1:]
			}
		} else if f.OrigPath != "" && avail >= runewidth.StringWidth(f.Path)+6 {
			displayPath = f.OrigPath + " → " + f.Path
		}
		nameStyle := rowStyle
		if isSelected {
			nameStyle = nameStyle.Bold(true)
		}
		lb.drawText(col, avail, displayPath, nameStyle)
	}
}

func fileEntryIcon(name string, pal config.Palette) (rune, tcell.Color) {
	ext := strings.ToLower(path.Ext(name))
	switch ext {
	case ".go":
		return '◈', pal.Teal
	case ".rs":
		return '◆', pal.Peach
	case ".ts", ".tsx", ".js", ".jsx":
		return '❖', pal.Yellow
	case ".py":
		return '◆', pal.Blue
	case ".md", ".txt", ".rst":
		return '≡', pal.Subtext0
	case ".json", ".toml", ".yaml", ".yml":
		return '#', pal.Mauve
	case ".sh", ".bash", ".zsh", ".fish":
		return '$', pal.Green
	default:
		return '·', pal.Overlay1
	}
}

func gitStatusColor(status string, pal config.Palette) tcell.Color {
	switch status {
	case "M":
		return pal.Yellow
	case "A":
		return pal.Green
	case "D":
		return pal.Red
	case "R", "C":
		return pal.Blue
	case "U":
		return pal.Peach
	case "?":
		return pal.Teal
	default:
		return pal.Overlay1
	}
}

// --- Detail state, action bar, and body drawing ---

type drawerDetailState struct {
	count    int
	scroll   int
	hasAbove bool
	hasBelow bool
	gutterW  int
	dualCols bool
}

func prepareDetailState(vm DrawerViewModel, bodyH int) drawerDetailState {
	if bodyH <= 0 {
		return drawerDetailState{}
	}
	if vm.Tab == DrawerTabFiles {
		if vm.Preview == nil || vm.Preview.Binary {
			return drawerDetailState{}
		}
		count := len(vm.Preview.Lines)
		scroll := clampScroll(vm.PreviewScroll, count, bodyH)
		maxLine := maxInt(count, vm.Preview.TotalLines)
		digits := digitWidth(maxLine)
		if digits < 3 {
			digits = 3
		}
		return drawerDetailState{
			count:    count,
			scroll:   scroll,
			hasAbove: scroll > 0,
			hasBelow: scroll+bodyH < count,
			gutterW:  digits,
		}
	}

	if vm.Diff == nil || vm.Diff.Binary {
		return drawerDetailState{}
	}
	count := len(vm.Diff.Lines)
	scroll := clampScroll(vm.DiffScroll, count, bodyH)
	maxLine := 0
	for _, ln := range vm.Diff.Lines {
		if ln.OldLine > maxLine {
			maxLine = ln.OldLine
		}
		if ln.NewLine > maxLine {
			maxLine = ln.NewLine
		}
	}
	digits := digitWidth(maxLine)
	if digits < 3 {
		digits = 3
	}
	return drawerDetailState{
		count:    count,
		scroll:   scroll,
		hasAbove: scroll > 0,
		hasBelow: scroll+bodyH < count,
		gutterW:  digits,
	}
}

func clampScroll(scroll, count, viewH int) int {
	if count <= 0 || viewH <= 0 {
		return 0
	}
	maxScroll := count - viewH
	if maxScroll < 0 {
		maxScroll = 0
	}
	if scroll > maxScroll {
		scroll = maxScroll
	}
	if scroll < 0 {
		scroll = 0
	}
	return scroll
}

func digitWidth(n int) int {
	if n < 10 {
		return 1
	}
	w := 0
	for n > 0 {
		n /= 10
		w++
	}
	return w
}

type actionChipSpec struct {
	id   string
	chip HotkeyChip
}

func drawDetailActionBarInto(
	lb *lineBuf,
	colStart, width, screenX, screenY int,
	bounds layout.Rect,
	pal config.Palette,
	vm DrawerViewModel,
	geom *DrawerGeometry,
) {
	if width <= 0 {
		return
	}
	bg := m3SurfaceBg(pal, pal.PanelBg, pal.Surface)
	baseStyle := tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0)
	lb.fillRange(colStart, width, " ", baseStyle)

	leftCol := colStart
	rightLimit := colStart + width

	// ← Back soft chip on the left when mobile or in drill-in detail view.
	if vm.Mobile || vm.ShowDetail {
		backLbl := "← Back"
		if width < 34 {
			backLbl = "←"
		}
		backChip := HotkeyChip{Label: backLbl, HotkeyIdx: 0, Tone: ChipIdle}
		bw := backChip.Width()
		if leftCol+bw <= rightLimit {
			if addDrawerButton(geom, "back", screenX+(leftCol-colStart), screenY, bw, bounds) {
				drawHotkeyChipInto(lb, leftCol, backChip, pal)
				leftCol += bw + 1
			}
		}
	}

	refChip := HotkeyChip{Label: "@Ref", HotkeyIdx: 0, Tone: ChipIdle}
	editChip := HotkeyChip{Label: "Edit", HotkeyIdx: 0, Tone: ChipIdle}
	openChip := HotkeyChip{Label: "Open", HotkeyIdx: 0, Tone: ChipPrimary}

	if vm.Tab == DrawerTabFiles {
		if vm.Preview == nil {
			return
		}
		// Right-aligned hotkey chips: Open (for images/binary), Edit, @Ref
		var chips []actionChipSpec
		if vm.Preview.Image != nil || vm.Preview.Binary {
			chips = []actionChipSpec{
				{id: "open", chip: openChip},
				{id: "ref", chip: refChip},
			}
		} else {
			chips = []actionChipSpec{
				{id: "edit", chip: editChip},
				{id: "ref", chip: refChip},
			}
		}
		for _, ch := range chips {
			cw := ch.chip.Width()
			if rightLimit-leftCol < cw {
				continue
			}
			cx := rightLimit - cw
			if addDrawerButton(geom, ch.id, screenX+(cx-colStart), screenY, cw, bounds) {
				drawHotkeyChipInto(lb, cx, ch.chip, pal)
				rightLimit = cx - 1
			}
		}

		// Left metadata: filename + FormatByteSize(SizeBytes) + truncated badge.
		avail := rightLimit - leftCol
		if avail > 0 {
			title := path.Base(vm.Preview.RelPath)
			if title == "." || title == "/" || title == "" {
				title = vm.Preview.RelPath
			}
			sizeStr := FormatByteSize(vm.Preview.SizeBytes)
			if vm.Preview.Image != nil {
				fmtLabel := strings.ToUpper(vm.Preview.Image.Format)
				if fmtLabel != "" {
					sizeStr = fmt.Sprintf("%s %d×%d · %s", fmtLabel, vm.Preview.Image.Width, vm.Preview.Image.Height, sizeStr)
				} else {
					sizeStr = fmt.Sprintf("%d×%d · %s", vm.Preview.Image.Width, vm.Preview.Image.Height, sizeStr)
				}
			}
			truncTag := ""
			if vm.Preview.Truncated {
				truncTag = " [trunc]"
			}
			suffix := " · " + sizeStr + truncTag
			sw := runewidth.StringWidth(suffix)
			if runewidth.StringWidth(title)+sw <= avail {
				lb.drawText(leftCol, avail-sw, title, tcell.StyleDefault.Background(bg).Foreground(pal.Text).Bold(true))
				c := leftCol + runewidth.StringWidth(title)
				lb.drawText(c, runewidth.StringWidth(" · "+sizeStr), " · "+sizeStr, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
				if truncTag != "" {
					lb.drawText(c+runewidth.StringWidth(" · "+sizeStr), runewidth.StringWidth(truncTag), truncTag, tcell.StyleDefault.Background(bg).Foreground(pal.Yellow).Bold(true))
				}
			} else if avail > sw+4 {
				// Truncate filename so size and [trunc] remain visible on narrow displays.
				tAvail := avail - sw
				shortTitle := truncateRunewidth(title, tAvail)
				lb.drawText(leftCol, tAvail, shortTitle, tcell.StyleDefault.Background(bg).Foreground(pal.Text).Bold(true))
				c := leftCol + runewidth.StringWidth(shortTitle)
				lb.drawText(c, runewidth.StringWidth(" · "+sizeStr), " · "+sizeStr, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
				if truncTag != "" {
					lb.drawText(c+runewidth.StringWidth(" · "+sizeStr), runewidth.StringWidth(truncTag), truncTag, tcell.StyleDefault.Background(bg).Foreground(pal.Yellow).Bold(true))
				}
			} else {
				lb.drawText(leftCol, avail, title+truncTag, tcell.StyleDefault.Background(bg).Foreground(pal.Text).Bold(true))
			}
		}
		return
	}

	if vm.Diff == nil {
		return
	}

	// Changes diff action bar: Stage/Unstage, Prev, Next, @Ref, Edit (hotkey-accented soft chips).
	isStaged := vm.ShowStaged || (vm.Diff != nil && vm.Diff.Staged)
	stageID := "stage"
	stageChip := HotkeyChip{Label: "Stage", HotkeyIdx: 0, Tone: ChipSuccess}
	if isStaged {
		stageID = "unstage"
		stageChip = HotkeyChip{Label: "Unstage", HotkeyIdx: 0, Tone: ChipWarn}
	}
	prevChip := HotkeyChip{Label: "Prev", HotkeyIdx: 0, Tone: ChipIdle}
	nextChip := HotkeyChip{Label: "Next", HotkeyIdx: 0, Tone: ChipIdle}
	if width < 56 {
		prevChip.Label = "↑"
		nextChip.Label = "↓"
	}
	if width < 42 {
		if isStaged {
			stageChip.Label = "-Stg"
		} else {
			stageChip.Label = "+Stg"
		}
	}

	ordered := []actionChipSpec{
		{id: stageID, chip: stageChip},
		{id: "hunk:prev", chip: prevChip},
		{id: "hunk:next", chip: nextChip},
		{id: "ref", chip: refChip},
		{id: "edit", chip: editChip},
	}

	// Choose maximal subset that fits within (rightLimit - leftCol), preferring Stage/Ref/Edit/Hunks.
	availForButtons := rightLimit - leftCol
	fit := selectFittingChips(ordered, availForButtons)
	// Draw selected chips right-aligned while preserving left-to-right visual order.
	totalW := 0
	for i, ch := range fit {
		totalW += ch.chip.Width()
		if i > 0 {
			totalW++
		}
	}
	cx := rightLimit - totalW
	if cx < leftCol {
		cx = leftCol
	}
	for _, ch := range fit {
		cw := ch.chip.Width()
		if cx+cw > rightLimit {
			break
		}
		if addDrawerButton(geom, ch.id, screenX+(cx-colStart), screenY, cw, bounds) {
			drawHotkeyChipInto(lb, cx, ch.chip, pal)
			cx += cw + 1
		}
	}

	// Draw diff filename in any spare left-side space before the buttons.
	leftSpare := (rightLimit - totalW) - leftCol - 1
	if leftSpare >= 5 && vm.Diff != nil && vm.Diff.Path != "" {
		lbl := path.Base(vm.Diff.Path)
		if vm.Diff.Truncated && leftSpare >= runewidth.StringWidth(lbl)+8 {
			lbl += " [trunc]"
		}
		lb.drawText(leftCol, leftSpare, lbl, tcell.StyleDefault.Background(bg).Foreground(pal.Text).Bold(true))
	}
}

func selectFittingChips(ordered []actionChipSpec, avail int) []actionChipSpec {
	if avail <= 0 {
		return nil
	}
	// Priority order when dropping chips on very small widths: stage/unstage, ref, edit, prev, next.
	total := func(list []actionChipSpec) int {
		w := 0
		for i, c := range list {
			w += c.chip.Width()
			if i > 0 {
				w++
			}
		}
		return w
	}
	if total(ordered) <= avail {
		return ordered
	}
	// Progressively drop lowest-priority IDs until remaining set fits.
	dropOrder := []string{"hunk:next", "hunk:prev", "edit", "ref"}
	keep := make(map[string]bool, len(ordered))
	for _, c := range ordered {
		keep[c.id] = true
	}
	for _, dropID := range dropOrder {
		delete(keep, dropID)
		var candidate []actionChipSpec
		for _, c := range ordered {
			if keep[c.id] {
				candidate = append(candidate, c)
			}
		}
		if total(candidate) <= avail {
			return candidate
		}
	}
	// Fallback: only first chip if it fits.
	if len(ordered) > 0 && ordered[0].chip.Width() <= avail {
		return ordered[:1]
	}
	return nil
}

func drawDetailBodyRowInto(
	lb *lineBuf,
	colStart, width, screenX, screenY, bodyRow int,
	ds drawerDetailState,
	pal config.Palette,
	vm DrawerViewModel,
	geom *DrawerGeometry,
) {
	if width <= 0 {
		return
	}
	bg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	bodyH := maxInt(0, geom.DetailRect.H-1)

	if vm.Tab == DrawerTabFiles {
		drawPreviewBodyRowInto(lb, colStart, width, screenX, screenY, bodyRow, bodyH, ds, pal, vm, geom)
		return
	}
	drawDiffBodyRowInto(lb, colStart, width, screenX, screenY, bodyRow, bodyH, ds, pal, vm, geom, bg)
}

func drawPreviewBodyRowInto(
	lb *lineBuf,
	colStart, width, screenX, screenY, bodyRow, bodyH int,
	ds drawerDetailState,
	pal config.Palette,
	vm DrawerViewModel,
	geom *DrawerGeometry,
) {
	bg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	if vm.Preview == nil {
		if bodyRow == 0 {
			msg := "Select a file to preview"
			fg := pal.Overlay0
			if vm.Loading {
				msg, fg = "Loading file…", pal.Yellow
			} else if vm.Error != "" {
				msg, fg = "Error: "+vm.Error, pal.Red
			}
			lb.drawText(colStart+1, width-1, msg, tcell.StyleDefault.Background(bg).Foreground(fg))
		}
		return
	}
	if vm.Preview.Image != nil {
		switch bodyRow {
		case 1:
			fmtLabel := strings.ToUpper(vm.Preview.Image.Format)
			if fmtLabel == "" {
				fmtLabel = "Image"
			}
			msg := fmt.Sprintf("%s image · %d×%d · %s", fmtLabel, vm.Preview.Image.Width, vm.Preview.Image.Height, FormatByteSize(vm.Preview.SizeBytes))
			lb.drawText(colStart+2, maxInt(1, width-3), msg, tcell.StyleDefault.Background(bg).Foreground(pal.Text).Bold(true))
		case 3:
			drawSystemOpenHintInto(lb, colStart+2, maxInt(1, width-3), pal, bg)
		}
		return
	}
	if vm.Preview.Binary {
		switch bodyRow {
		case 0:
			msg := fmt.Sprintf("Binary file (%s) — preview unavailable", FormatByteSize(vm.Preview.SizeBytes))
			lb.drawText(colStart+1, width-1, msg, tcell.StyleDefault.Background(bg).Foreground(pal.Yellow))
		case 2:
			drawSystemOpenHintInto(lb, colStart+1, maxInt(1, width-2), pal, bg)
		}
		return
	}
	if len(vm.Preview.Lines) == 0 {
		if bodyRow == 0 {
			lb.drawText(colStart+1, width-1, "Empty file (0 B)", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		}
		return
	}

	contentW := width
	if (ds.hasAbove || ds.hasBelow) && width >= 4 {
		contentW = width - 1
		if bodyRow == 0 && ds.hasAbove {
			lb.setRune(colStart+width-1, '▲', tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
		} else if bodyRow == bodyH-1 && ds.hasBelow {
			lb.setRune(colStart+width-1, '▼', tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
		}
	}

	lineIdx := ds.scroll + bodyRow
	if lineIdx < 0 || lineIdx >= len(vm.Preview.Lines) {
		return
	}
	lineNo := lineIdx + 1
	isCursor := vm.PreviewCursor > 0 && lineNo == vm.PreviewCursor

	rowBg := bg
	if isCursor {
		if vm.Focus == DrawerFocusDetail {
			rowBg = pal.SelectionBg
		} else {
			rowBg = pal.ActiveRowBg
		}
	}
	lb.fillRange(colStart, contentW, " ", tcell.StyleDefault.Background(rowBg).Foreground(pal.Text))

	geom.DetailRows = append(geom.DetailRows, HitRow{
		Index: lineIdx,
		Rect:  layout.Rect{X: screenX, Y: screenY, W: width, H: 1},
	})

	col := colStart
	if isCursor {
		lb.setRune(col, activeBarRune, tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent).Bold(true))
	}
	col++

	// Line number gutter.
	numStr := fmt.Sprintf("%*d ", ds.gutterW, lineNo)
	numW := runewidth.StringWidth(numStr)
	numStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay0)
	if isCursor {
		numStyle = tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent).Bold(true)
	}
	if col+numW < colStart+contentW {
		lb.drawText(col, numW, numStr, numStyle)
		col += numW
	}

	// Syntax-tinted source text.
	textAvail := colStart + contentW - col
	if textAvail > 0 {
		ext := strings.ToLower(path.Ext(vm.Preview.RelPath))
		expanded := expandTabs(vm.Preview.Lines[lineIdx], 4)
		drawSyntaxTintedLine(lb, col, textAvail, expanded, ext, rowBg, pal)
	}
}

func drawSystemOpenHintInto(lb *lineBuf, col, avail int, pal config.Palette, bg tcell.Color) {
	if avail <= 0 {
		return
	}
	prefix := "Press "
	key := "Shift+O"
	suffix := " to open in the system application"
	if avail < runewidth.StringWidth(prefix+key+suffix) {
		suffix = " to open in system app"
	}
	base := tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0)
	keySt := tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true)
	pw := runewidth.StringWidth(prefix)
	kw := runewidth.StringWidth(key)
	lb.drawText(col, avail, prefix, base)
	col += pw
	avail -= pw
	if avail <= 0 {
		return
	}
	lb.drawText(col, avail, key, keySt)
	col += kw
	avail -= kw
	if avail <= 0 {
		return
	}
	lb.drawText(col, avail, suffix, base)
}

func drawDiffBodyRowInto(
	lb *lineBuf,
	colStart, width, screenX, screenY, bodyRow, bodyH int,
	ds drawerDetailState,
	pal config.Palette,
	vm DrawerViewModel,
	geom *DrawerGeometry,
	bg tcell.Color,
) {
	if vm.Diff == nil {
		if bodyRow == 0 {
			msg := "Select a changed file to view diff"
			fg := pal.Overlay0
			if vm.Loading {
				msg, fg = "Loading diff…", pal.Yellow
			} else if vm.Error != "" {
				msg, fg = "Error: "+vm.Error, pal.Red
			}
			lb.drawText(colStart+1, width-1, msg, tcell.StyleDefault.Background(bg).Foreground(fg))
		}
		return
	}
	if vm.Diff.Binary {
		if bodyRow == 0 {
			lb.drawText(colStart+1, width-1, "Binary file — diff unavailable", tcell.StyleDefault.Background(bg).Foreground(pal.Yellow))
		}
		return
	}
	if len(vm.Diff.Lines) == 0 {
		if bodyRow == 0 {
			kind := "unstaged"
			if vm.ShowStaged || vm.Diff.Staged {
				kind = "staged"
			}
			lb.drawText(colStart+1, width-1, "No "+kind+" changes for this file", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		}
		return
	}

	contentW := width
	if (ds.hasAbove || ds.hasBelow) && width >= 4 {
		contentW = width - 1
		if bodyRow == 0 && ds.hasAbove {
			lb.setRune(colStart+width-1, '▲', tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
		} else if bodyRow == bodyH-1 && ds.hasBelow {
			lb.setRune(colStart+width-1, '▼', tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
		}
	}

	lineIdx := ds.scroll + bodyRow
	if lineIdx < 0 || lineIdx >= len(vm.Diff.Lines) {
		return
	}
	dl := vm.Diff.Lines[lineIdx]
	isCursor := vm.DiffCursor >= 0 && lineIdx == vm.DiffCursor

	rowBg := bg
	if dl.Kind == workspace.DiffHunkHeader {
		rowBg = pal.SurfaceDim
	}
	if isCursor {
		if vm.Focus == DrawerFocusDetail {
			rowBg = pal.SelectionBg
		} else {
			rowBg = pal.ActiveRowBg
		}
	}

	geom.DetailRows = append(geom.DetailRows, HitRow{
		Index: lineIdx,
		Rect:  layout.Rect{X: screenX, Y: screenY, W: width, H: 1},
	})

	lb.fillRange(colStart, contentW, " ", tcell.StyleDefault.Background(rowBg).Foreground(pal.Text))
	col := colStart
	if isCursor {
		lb.setRune(col, activeBarRune, tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent).Bold(true))
	}
	col++

	// Meta and hunk headers span the row without line-number columns.
	if dl.Kind == workspace.DiffMeta || dl.Kind == workspace.DiffHunkHeader {
		st := tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1)
		if dl.Kind == workspace.DiffHunkHeader {
			st = tcell.StyleDefault.Background(rowBg).Foreground(pal.Blue).Bold(true)
		}
		lb.drawText(col, colStart+contentW-col, expandTabs(dl.Text, 4), st)
		return
	}

	// Adaptive line-number gutter: dual (old/new) when wide (>= 54), compact single col when narrow.
	gutterStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay0)
	if isCursor {
		gutterStyle = tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent).Bold(true)
	}

	gw := ds.gutterW
	if contentW >= 54 {
		oldStr := formatOptionalLineNo(dl.OldLine, gw)
		newStr := formatOptionalLineNo(dl.NewLine, gw)
		gutter := oldStr + " " + newStr + " "
		gLen := runewidth.StringWidth(gutter)
		if col+gLen < colStart+contentW {
			lb.drawText(col, gLen, gutter, gutterStyle)
			col += gLen
		}
	} else if contentW >= gw+5 {
		n := dl.NewLine
		if n <= 0 {
			n = dl.OldLine
		}
		gutter := formatOptionalLineNo(n, gw) + " "
		gLen := runewidth.StringWidth(gutter)
		if col+gLen < colStart+contentW {
			lb.drawText(col, gLen, gutter, gutterStyle)
			col += gLen
		}
	}

	// Diff marker ('+', '-', ' ') + colored content.
	var sign rune
	var fg tcell.Color
	switch dl.Kind {
	case workspace.DiffAdd:
		sign = '+'
		fg = pal.Green
	case workspace.DiffDel:
		sign = '-'
		fg = pal.Red
	default:
		sign = ' '
		fg = pal.Text
	}
	textStyle := tcell.StyleDefault.Background(rowBg).Foreground(fg)
	if col < colStart+contentW {
		lb.setRune(col, sign, textStyle.Bold(sign != ' '))
		col++
	}
	textAvail := colStart + contentW - col
	if textAvail > 0 {
		lb.drawText(col, textAvail, expandTabs(dl.Text, 4), textStyle)
	}
}

func formatOptionalLineNo(n, width int) string {
	if n <= 0 {
		return strings.Repeat(" ", width)
	}
	return fmt.Sprintf("%*d", width, n)
}

func renderDrawerFooterRow(
	lb *lineBuf,
	rect layout.Rect,
	leftCol, innerW int,
	pal config.Palette,
	vm DrawerViewModel,
) {
	bg := m3SurfaceBg(pal, pal.PanelBg, pal.Surface)
	lb.reset(rect.W, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
	if innerW <= 0 {
		return
	}

	var hint string
	switch {
	case vm.Mobile && vm.ShowDetail:
		if vm.Tab == DrawerTabChanges {
			hint = "↑↓ scroll · s stage · @ ref · esc back"
		} else {
			hint = "↑↓ scroll · @ ref · e edit · esc back"
		}
	case innerW < 58:
		if vm.Tab == DrawerTabFiles {
			hint = "↑↓ move · enter · / filter · @ ref · esc"
		} else {
			hint = "↑↓ move · s stage · @ ref · esc"
		}
	default:
		if vm.Tab == DrawerTabFiles {
			hint = "↑↓ move · enter open · / filter · . hidden · @ ref · e edit · esc close"
		} else {
			hint = "↑↓ move · tab staged · s stage · ]/[ hunk · @ ref · e edit · esc close"
		}
	}
	lb.drawText(leftCol, innerW, hint, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
}

// --- Lightweight pure-Go syntax tinting for file previews ---

var commonKeywords = map[string]struct{}{
	"break": {}, "case": {}, "catch": {}, "chan": {}, "class": {}, "const": {},
	"continue": {}, "def": {}, "default": {}, "defer": {}, "elif": {}, "else": {},
	"enum": {}, "export": {}, "false": {}, "fn": {}, "for": {}, "from": {},
	"func": {}, "go": {}, "if": {}, "impl": {}, "import": {}, "in": {},
	"interface": {}, "let": {}, "map": {}, "match": {}, "mut": {}, "new": {},
	"nil": {}, "None": {}, "package": {}, "pub": {}, "range": {}, "return": {},
	"select": {}, "struct": {}, "switch": {}, "throw": {}, "trait": {},
	"true": {}, "try": {}, "type": {}, "use": {}, "var": {}, "while": {},
	"async": {}, "await": {}, "function": {},
}

func drawSyntaxTintedLine(lb *lineBuf, colStart, maxW int, line, ext string, rowBg tcell.Color, pal config.Palette) {
	if maxW <= 0 || line == "" {
		return
	}

	baseStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Text)
	commentStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1).Italic(true)
	stringStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Green)
	keywordStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Mauve).Bold(true)
	numberStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Peach)
	headingStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent).Bold(true)

	trimmed := strings.TrimLeft(line, " ")
	isMarkdown := ext == ".md" || ext == ".markdown"
	if isMarkdown && strings.HasPrefix(trimmed, "#") {
		lb.drawText(colStart, maxW, line, headingStyle)
		return
	}

	runes := []rune(line)
	n := len(runes)
	off := 0

	emit := func(r rune, st tcell.Style) bool {
		rw := runewidth.RuneWidth(r)
		if rw == 0 {
			return true
		}
		if off+rw > maxW {
			if maxW >= 1 && off < maxW {
				lb.setRune(colStart+maxW-1, '…', st)
			}
			return false
		}
		lb.setRune(colStart+off, r, st)
		off += rw
		return true
	}

	for i := 0; i < n; {
		r := runes[i]

		// Line comment: // or # (non-markdown) or -- (SQL/Lua/Haskell).
		if (r == '/' && i+1 < n && runes[i+1] == '/') ||
			(!isMarkdown && r == '#' && (i == 0 || unicode.IsSpace(runes[i-1]))) ||
			(r == '-' && i+1 < n && runes[i+1] == '-' && (i == 0 || unicode.IsSpace(runes[i-1]))) {
			for ; i < n; i++ {
				if !emit(runes[i], commentStyle) {
					return
				}
			}
			return
		}

		// Quoted strings: "...", '...', `...`.
		if r == '"' || r == '\'' || r == '`' {
			quote := r
			if !emit(r, stringStyle) {
				return
			}
			i++
			for i < n {
				cur := runes[i]
				if !emit(cur, stringStyle) {
					return
				}
				i++
				if cur == '\\' && quote != '`' && i < n {
					if !emit(runes[i], stringStyle) {
						return
					}
					i++
					continue
				}
				if cur == quote {
					break
				}
			}
			continue
		}

		// Identifiers / keywords.
		if isIdentStart(r) {
			j := i + 1
			for j < n && isIdentPart(runes[j]) {
				j++
			}
			word := string(runes[i:j])
			st := baseStyle
			if _, ok := commonKeywords[word]; ok {
				st = keywordStyle
			}
			for k := i; k < j; k++ {
				if !emit(runes[k], st) {
					return
				}
			}
			i = j
			continue
		}

		// Numeric literals.
		if r >= '0' && r <= '9' && (i == 0 || !isIdentPart(runes[i-1])) {
			j := i + 1
			for j < n && ((runes[j] >= '0' && runes[j] <= '9') || runes[j] == '.' || runes[j] == '_' || runes[j] == 'x' || runes[j] == 'X' || (runes[j] >= 'a' && runes[j] <= 'f') || (runes[j] >= 'A' && runes[j] <= 'F')) {
				j++
			}
			for k := i; k < j; k++ {
				if !emit(runes[k], numberStyle) {
					return
				}
			}
			i = j
			continue
		}

		if !emit(r, baseStyle) {
			return
		}
		i++
	}
}

func isIdentStart(r rune) bool {
	return r == '_' || unicode.IsLetter(r)
}

func isIdentPart(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

func expandTabs(s string, tabWidth int) string {
	if !strings.ContainsRune(s, '\t') {
		return s
	}
	if tabWidth <= 0 {
		tabWidth = 4
	}
	var sb strings.Builder
	sb.Grow(len(s) + 8)
	col := 0
	for _, r := range s {
		if r == '\t' {
			spaces := tabWidth - (col % tabWidth)
			for i := 0; i < spaces; i++ {
				sb.WriteByte(' ')
			}
			col += spaces
			continue
		}
		sb.WriteRune(r)
		w := runewidth.RuneWidth(r)
		if w > 0 {
			col += w
		}
	}
	return sb.String()
}

func tailToWidth(s string, maxW int) string {
	if runewidth.StringWidth(s) <= maxW {
		return s
	}
	runes := []rune(s)
	w := 0
	start := len(runes)
	for i := len(runes) - 1; i >= 0; i-- {
		rw := runewidth.RuneWidth(runes[i])
		if w+rw > maxW {
			break
		}
		w += rw
		start = i
	}
	return string(runes[start:])
}
