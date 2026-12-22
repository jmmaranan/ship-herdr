package ui

import (
	"fmt"
	"math"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"
	"github.com/rivo/uniseg"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/state"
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
	PanelMode        string        // "split" (mirrored FILES + CHANGES), "tabbed", or "" (legacy tabbed+stacked)
	EmbedInPane      bool          // true when rendered inside a PaneWidget frame (no outer box/resize handle)
	PanelFocused     bool          // true when the Code panel holds keyboard focus (ModeDrawer)
	PanelZoomed      bool          // true when the Code panel is desktop group-zoomed full-width
	SplitRatio       float64       // FILES vs CHANGES split ratio in split mode (0.15..0.85)
	Dock             PanelDockEdge // DockRight (default), DockLeft, DockTop, DockBottom, or DockNone
	RowStep          int           // vertical row pitch (1=compact, 2=comfortable; <=1 treated as 1)
	Tab              DrawerTab
	Focus            DrawerFocus
	Mobile           bool
	ShowDetail       bool
	WorkspaceName    string
	RootDir          string
	Machine          string
	Loading          bool
	Error            string
	Filter           string
	IncludeHidden    bool
	FilesTruncated   bool
	TreeEntries      []workspace.TreeEntry
	FileSelected     int
	FileScroll       int
	Preview          *workspace.FilePreview
	PreviewRev       uint64
	PreviewScroll    int
	PreviewCursor    int // 1-based line, 0=none
	PreviewWrap      bool
	PreviewColScroll int
	Repo             workspace.GitRepoInfo
	ChangeSelected   int
	ChangeScroll     int
	ShowStaged       bool
	Diff             *workspace.FileDiff
	DiffRev          uint64
	DiffScroll       int
	DiffColScroll    int
	DiffCursor       int // 0-based index into Diff.Lines, -1=none
	DetailCache      *DrawerDetailCache

	// Git History sub-mode (inside Changes view)
	HistoryMode         bool
	HistoryFilter       string
	HistoryCommits      []workspace.CommitSummary
	HistoryHasMore      bool
	HistoryLoading      bool
	HistorySelected     int
	HistoryScroll       int
	HistoryExpanded     map[string]bool
	HistoryCommitFiles  map[string][]workspace.ChangedFile
	HistoryFilesLoading map[string]bool
	HistoryRows         []workspace.HistoryRow
	DiffLoading         bool
	DiffCommitOID       string
	DiffCommitSubject   string
	DiffFileStatus      string
}

// DrawerGeometry holds the computed regions and hit-test targets for a rendered drawer frame.
type DrawerGeometry struct {
	Rect            layout.Rect
	ResizeX         int // desktop horizontal resize border X (-1 if none)
	ResizeMinY      int // minimum Y where ResizeX border drag is active (below unboxed Row-1 tab/title strip)
	SplitHeaderY    int // optional unboxed lower split title strip Y excluded from ResizeX (-1 if none)
	ResizeY         int // desktop vertical resize border Y (-1 if none)
	ListRect        layout.Rect
	FilesListRect   layout.Rect
	ChangesListRect layout.Rect
	DividerRect     layout.Rect
	DividerVertical bool
	DetailRect      layout.Rect
	DetailBodyH     int         // exact visible detail body row height passed to prepareDetailState
	HScrollRect     layout.Rect // horizontal scrollbar track rect inside DetailRect when unwrapped & overflowing
	HScrollMax      int         // max horizontal scroll column offset (0 when no overflow)
	HScrollOffset   int         // clamped horizontal scroll offset
	HScrollThumbX   int         // horizontal scrollbar thumb screen X
	HScrollThumbW   int         // horizontal scrollbar thumb width in columns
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

	if !vm.Mobile {
		glyph := "⤢"
		tone := ChipIdle
		if vm.PanelZoomed {
			glyph = "⤡"
			tone = ChipActive
		}
		zoomChip := HotkeyChip{Label: glyph, HotkeyIdx: -1, Tone: tone}
		if zw := zoomChip.Width(); rightLimit-leftCol >= zw+1 {
			zx := rightLimit - zw
			if addDrawerButton(geom, "zoom", rect.X+zx, y, zw, bounds) {
				drawHotkeyChipInto(lb, zx, zoomChip, pal)
				rightLimit = zx - 1
			}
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
		ctxLbl := state.MaskTargetIP(vm.WorkspaceName)
		if vm.Machine != "" {
			mLbl := state.MaskTargetIP(vm.Machine)
			if ctxLbl != "" {
				ctxLbl += "@" + mLbl
			} else {
				ctxLbl = "@" + mLbl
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

// DrawerDetailHeaderRows returns how many top rows of DetailRect are reserved for the
// detail header/action bar plus a 1-row breathing gap before line 1 of file/diff content.
func DrawerDetailHeaderRows(detailH int) int {
	if detailH >= 5 {
		return 2
	}
	return 1
}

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
	detailHdrRows := DrawerDetailHeaderRows(detailRect.H)
	geom.DetailBodyH = maxInt(0, detailRect.H-detailHdrRows)
	detailState := prepareDetailState(vm, detailRect.W, geom.DetailBodyH)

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

		// Right half: Detail action bar (r == 0), breathing gap (r < detailHdrRows), or detail body row.
		if !detailRect.Empty() && r < detailRect.H && detailStartCol < rect.W {
			if r == 0 {
				drawDetailActionBarInto(lb, detailStartCol, detailRect.W, rect.X+detailStartCol, y, bounds, pal, vm, geom, false)
			} else if r >= detailHdrRows {
				drawDetailBodyRowInto(lb, detailStartCol, detailRect.W, rect.X+detailStartCol, y, r-detailHdrRows, detailState, pal, vm, geom)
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
	detailHdrRows := DrawerDetailHeaderRows(detailRect.H)
	geom.DetailBodyH = maxInt(0, detailRect.H-detailHdrRows)
	ds := prepareDetailState(vm, detailRect.W, geom.DetailBodyH)

	for r := 0; r < detailRect.H; r++ {
		y := detailRect.Y + r
		lb.reset(rect.W, " ", baseStyle)
		if r == 0 {
			drawDetailActionBarInto(lb, leftCol, detailRect.W, detailRect.X, y, bounds, pal, vm, geom, false)
		} else if r >= detailHdrRows {
			drawDetailBodyRowInto(lb, leftCol, detailRect.W, detailRect.X, y, r-detailHdrRows, ds, pal, vm, geom)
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
		drawActiveBarInto(lb, col, barCol)
	}
	if width >= 8 {
		col += 2
	} else {
		col++
	}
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
		drawActiveBarInto(lb, col, barCol)
	}
	if width >= 8 {
		col += 2
	} else {
		col++
	}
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

func isFullCommitDiffPath(diff *workspace.FileDiff, commitOID string) bool {
	if diff == nil || commitOID == "" {
		return false
	}
	if diff.Path == commitOID {
		return true
	}
	if len(commitOID) >= 7 && diff.Path == commitOID[:7] {
		return true
	}
	return false
}

func drawHistoryRowInto(lb *lineBuf, colStart, width, idx int, pal config.Palette, vm DrawerViewModel) {
	if idx < 0 || idx >= len(vm.HistoryRows) {
		return
	}
	row := vm.HistoryRows[idx]
	isSelected := idx == vm.HistorySelected

	rowBg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	rowFg := pal.Subtext0
	if isSelected {
		if vm.PanelFocused && vm.Focus == DrawerFocusList {
			rowBg = m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHigh)
		} else {
			rowBg = m3SurfaceBg(pal, pal.ActiveRowBg, pal.SurfaceHigh)
		}
		rowFg = pal.Text
	} else if idx%2 == 1 && pal.AltRowBg != tcell.ColorDefault {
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
		drawActiveBarInto(lb, col, barCol)
	}
	if width >= 8 {
		col += 2
	} else {
		col++
	}

	switch row.Kind {
	case workspace.HistoryRowLoadMore:
		msg := "Load more commits…"
		if vm.HistoryLoading {
			msg = "Loading more commits…"
		}
		st := tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent).Bold(isSelected)
		if avail := endCol - col - 1; avail > 0 {
			lb.drawText(col, avail, msg, st)
		}
		return

	case workspace.HistoryRowLoading:
		st := tcell.StyleDefault.Background(rowBg).Foreground(pal.Yellow)
		if avail := endCol - col - 3; avail > 0 {
			lb.drawText(col+2, avail, "Loading commit files…", st)
		}
		return

	case workspace.HistoryRowEmpty:
		st := tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay0)
		if avail := endCol - col - 3; avail > 0 {
			lb.drawText(col+2, avail, "No changed files", st)
		}
		return

	case workspace.HistoryRowFullDiff:
		if col+2 < endCol {
			lb.drawText(col, 2, "└ ", tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay0))
			col += 2
		}
		lbl := "Full commit diff"
		if row.Commit.Parents > 1 {
			lbl = "Full merge diff (first-parent)"
		}
		st := tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent)
		if isSelected {
			st = st.Bold(true)
		}
		if avail := endCol - col - 1; avail > 0 {
			lb.drawText(col, avail, lbl, st)
		}
		return

	case workspace.HistoryRowFile:
		f := row.File
		if col+2 < endCol {
			lb.drawText(col, 2, "  ", rowStyle)
			col += 2
		}
		status := f.PrimaryStatus()
		if status == "" {
			status = "·"
		}
		if col < endCol {
			lb.drawText(col, 1, status, tcell.StyleDefault.Background(rowBg).Foreground(gitStatusColor(status, pal)).Bold(true))
			col += 2
		}
		// Right-aligned diffstat or bin.
		rightUsed := 0
		if f.Binary {
			bw := 3
			if endCol-bw-1 > col+3 {
				lb.drawText(endCol-bw-1, bw, "bin", tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
				rightUsed = bw + 2
			}
		} else if f.Additions > 0 || f.Deletions > 0 {
			addStr, delStr := "", ""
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
			if f.OrigPath != "" && avail >= runewidth.StringWidth(f.Path)+6 {
				displayPath = f.OrigPath + " → " + f.Path
			}
			st := rowStyle
			if isSelected {
				st = st.Bold(true)
			}
			lb.drawText(col, avail, displayPath, st)
		}
		return
	}

	// HistoryRowCommit: [▸/▾] <shortHash> [refs] <subject>  <author · relDate>
	c := row.Commit
	chev := '▸'
	if row.Expanded {
		chev = '▾'
	}
	if col < endCol {
		lb.setRune(col, chev, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
		col += 2
	}
	short := c.ShortOID
	if short == "" && len(c.OID) >= 7 {
		short = c.OID[:7]
	}
	if short != "" && col < endCol {
		sw := runewidth.StringWidth(short)
		if col+sw < endCol {
			lb.drawText(col, sw, short, tcell.StyleDefault.Background(rowBg).Foreground(pal.Yellow).Bold(true))
			col += sw + 1
		}
	}

	// Right-aligned compact metadata ("author · 2h ago" or just "2h ago" on narrow widths).
	rightUsed := 0
	if width >= 44 && (c.Author != "" || c.RelativeDate != "") {
		meta := c.RelativeDate
		if width >= 62 && c.Author != "" {
			author := truncateRunewidth(c.Author, 16)
			if meta != "" {
				meta = author + " · " + meta
			} else {
				meta = author
			}
		}
		if meta != "" {
			mw := runewidth.StringWidth(meta)
			if endCol-mw-1 > col+10 {
				lb.drawText(endCol-mw-1, mw, meta, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
				rightUsed = mw + 2
			}
		}
	}

	avail := endCol - col - rightUsed - 1
	if avail <= 0 {
		return
	}
	if len(c.Refs) > 0 && avail >= 14 {
		refTxt := "(" + strings.Join(c.Refs, ", ") + ")"
		maxRef := avail / 2
		if maxRef < 10 {
			maxRef = 10
		}
		refTxt = truncateRunewidth(refTxt, maxRef)
		rw := runewidth.StringWidth(refTxt)
		if rw > 0 && rw+2 < avail {
			lb.drawText(col, rw, refTxt, tcell.StyleDefault.Background(rowBg).Foreground(pal.Teal).Bold(true))
			col += rw + 1
			avail -= rw + 1
		}
	}
	subj := c.Subject
	if subj == "" {
		subj = "(no subject)"
	}
	if c.Parents > 1 && avail >= 6 {
		lb.drawText(col, 2, "M ", tcell.StyleDefault.Background(rowBg).Foreground(pal.Mauve).Bold(true))
		col += 2
		avail -= 2
	}
	st := rowStyle
	if isSelected {
		st = st.Bold(true)
	}
	lb.drawText(col, avail, subj, st)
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

type previewVisualLine struct {
	lineIdx   int // 0-based index into Preview.Lines
	segIdx    int // 0 = first row of logical line; >0 = wrapped continuation row
	startByte int // start byte offset in expanded line (grapheme boundary)
	endByte   int // exclusive end byte offset in expanded line (grapheme boundary)
}

type drawerDetailState struct {
	count      int
	scroll     int
	bodyH      int
	bodyRows   int // usable content rows (bodyH - 1 when horizontal scrollbar is shown)
	hasAbove   bool
	hasBelow   bool
	gutterW    int
	dualCols   bool
	wrap       bool
	visLines   []previewVisualLine
	hasHScroll bool
	hScrollMax int
	hScrollOff int
	maxLineW   int
	textAvail  int
}

func previewGutterWidth(lineCount, totalLines int) int {
	maxLine := maxInt(lineCount, totalLines)
	digits := digitWidth(maxLine)
	if digits < 3 {
		digits = 3
	}
	return digits
}

func previewTextAvailWidth(detailW, gutterW int, hasVScroll bool) int {
	contentW := detailW
	if hasVScroll && detailW >= 4 {
		contentW = detailW - 1
	}
	// Leading accent bar + 1-col breathing gap (when wide enough) + gutter (digits + trailing space).
	leadW := 1
	if contentW >= 8 {
		leadW = 2
	}
	numW := gutterW + 1
	avail := contentW - leadW
	if leadW+numW < contentW {
		avail = contentW - leadW - numW
	}
	if avail < 1 {
		avail = 1
	}
	return avail
}

// wrapExpandedLine splits an already tab-expanded string into visual segments whose
// display width does not exceed maxW, preferring word boundaries (spaces) when available
// and never bisecting a grapheme cluster.
func wrapExpandedLine(expanded string, maxW int) [][2]int {
	if expanded == "" {
		return [][2]int{{0, 0}}
	}
	if maxW < 1 {
		maxW = 1
	}
	n := len(expanded)
	if isSimpleASCII(expanded) {
		segs := make([][2]int, 0, n/maxW+1)
		start := 0
		for start < n {
			w := 0
			end := start
			lastSpaceEnd := -1
			for end < n {
				b := expanded[end]
				rw := 0
				if b >= 0x20 && b != 0x7f {
					rw = 1
				}
				if end > start && w+rw > maxW {
					break
				}
				w += rw
				end++
				if b == ' ' && w >= maxW/2 {
					lastSpaceEnd = end
				}
				if w >= maxW {
					break
				}
			}
			if end == start {
				end = start + 1
			}
			if end < n && expanded[end] != ' ' && lastSpaceEnd > start && lastSpaceEnd < end {
				end = lastSpaceEnd
			}
			segs = append(segs, [2]int{start, end})
			start = end
		}
		return segs
	}

	var segs [][2]int
	start := 0
	for start < n {
		w := 0
		end := start
		lastSpaceEnd := -1
		rest := expanded[start:]
		st := -1
		for len(rest) > 0 {
			g, nextRest, _, nextSt := uniseg.FirstGraphemeClusterInString(rest, st)
			rw := clusterWidth(g)
			if end > start && w+rw > maxW {
				break
			}
			w += rw
			end += len(g)
			rest = nextRest
			st = nextSt
			if g == " " && w >= maxW/2 {
				lastSpaceEnd = end
			}
			if w >= maxW {
				break
			}
		}
		if end == start {
			g, _, _, _ := uniseg.FirstGraphemeClusterInString(expanded[start:], -1)
			end = start + len(g)
		}
		// Prefer breaking after a space in the right half of the line when the boundary cuts mid-word
		// (if the next grapheme is ' ', the word already fits flush at maxW).
		if end < n && lastSpaceEnd > start && lastSpaceEnd < end {
			nextG, _, _, _ := uniseg.FirstGraphemeClusterInString(expanded[end:], -1)
			if nextG != " " {
				end = lastSpaceEnd
			}
		}
		segs = append(segs, [2]int{start, end})
		start = end
	}
	return segs
}

func buildPreviewVisualLines(lines []string, maxW int) []previewVisualLine {
	if len(lines) == 0 {
		return nil
	}
	vis := make([]previewVisualLine, 0, len(lines))
	for i, raw := range lines {
		expanded := expandTabs(raw, 4)
		segs := wrapExpandedLine(expanded, maxW)
		for si, seg := range segs {
			vis = append(vis, previewVisualLine{
				lineIdx:   i,
				segIdx:    si,
				startByte: seg[0],
				endByte:   seg[1],
			})
		}
	}
	return vis
}

// PreviewCursorMetrics computes the visual row index for cursorLine (1-based), total visual rows,
// usable body rows (excluding any bottom horizontal scrollbar), and max horizontal scroll offset.
func PreviewCursorMetrics(lines []string, totalLines, detailW, bodyH, cursorLine int, wrap bool) (cursorVisRow, totalRows, bodyRows, maxColScroll int) {
	return previewCursorMetricsWithCache(nil, nil, lines, totalLines, 0, detailW, bodyH, cursorLine, wrap)
}

func diffGutterWidth(lines []workspace.DiffLine) int {
	maxLine := 0
	for _, ln := range lines {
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
	return digits
}

func diffTextAvailWidth(detailW, gutterW int, hasVScroll, isHeader bool) int {
	contentW := detailW
	if hasVScroll && detailW >= 4 {
		contentW = detailW - 1
	}
	leadW := 1
	if contentW >= 8 {
		leadW = 2
	}
	if isHeader {
		avail := contentW - leadW
		if avail < 1 {
			return 1
		}
		return avail
	}
	used := leadW
	gLen := 0
	if detailW >= 54 {
		gLen = 2*gutterW + 2
	} else if detailW >= gutterW+6 {
		gLen = gutterW + 1
	}
	if gLen > 0 && used+gLen < contentW {
		used += gLen
	}
	if used < contentW {
		used++ // diff sign column ('+', '-', ' ')
	}
	avail := contentW - used
	if avail < 1 {
		return 1
	}
	return avail
}

func buildDiffVisualLines(lines []workspace.DiffLine, codeAvail, hdrAvail int) []previewVisualLine {
	vis := make([]previewVisualLine, 0, len(lines))
	for i, dl := range lines {
		avail := codeAvail
		if dl.Kind == workspace.DiffMeta || dl.Kind == workspace.DiffHunkHeader {
			avail = hdrAvail
		}
		expanded := expandTabs(dl.Text, 4)
		segs := wrapExpandedLine(expanded, avail)
		for si, seg := range segs {
			vis = append(vis, previewVisualLine{
				lineIdx:   i,
				segIdx:    si,
				startByte: seg[0],
				endByte:   seg[1],
			})
		}
	}
	return vis
}

// DiffCursorMetrics computes the visual row index for cursorIdx (0-based), total visual rows,
// usable body rows (excluding any bottom horizontal scrollbar), and max horizontal scroll offset.
func DiffCursorMetrics(lines []workspace.DiffLine, detailW, bodyH, cursorIdx int, wrap bool) (cursorVisRow, totalRows, bodyRows, maxColScroll int) {
	return diffCursorMetricsWithCache(nil, nil, lines, 0, detailW, bodyH, cursorIdx, wrap)
}

func prepareDetailState(vm DrawerViewModel, detailW, bodyH int) drawerDetailState {
	if bodyH <= 0 {
		return drawerDetailState{}
	}
	if vm.Tab == DrawerTabFiles {
		if vm.Preview == nil || vm.Preview.Binary || vm.Preview.Image != nil {
			vm.DetailCache.InvalidatePreview()
			return drawerDetailState{bodyH: bodyH, bodyRows: bodyH}
		}
		lines := vm.Preview.Lines
		if vm.PreviewWrap {
			vis, textAvail, digits := vm.DetailCache.previewWrapLayout(vm.Preview, lines, vm.Preview.TotalLines, vm.PreviewRev, detailW, bodyH)
			count := len(vis)
			scroll := clampScroll(vm.PreviewScroll, count, bodyH)
			return drawerDetailState{
				count:     count,
				scroll:    scroll,
				bodyH:     bodyH,
				bodyRows:  bodyH,
				hasAbove:  scroll > 0,
				hasBelow:  scroll+bodyH < count,
				gutterW:   digits,
				wrap:      true,
				visLines:  vis,
				textAvail: textAvail,
			}
		}

		maxLineW, digits := vm.DetailCache.previewNoWrapMaxWidth(vm.Preview, lines, vm.Preview.TotalLines, vm.PreviewRev)
		count := len(lines)
		hasV := count > bodyH
		textAvail := previewTextAvailWidth(detailW, digits, hasV)
		bodyRows := bodyH
		hasHScroll := false
		hScrollMax := 0
		if maxLineW > textAvail && bodyH >= 2 {
			bodyRows = bodyH - 1
			hasV = count > bodyRows
			textAvail = previewTextAvailWidth(detailW, digits, hasV)
			if maxLineW > textAvail {
				hasHScroll = true
				hScrollMax = maxLineW - textAvail
			}
		}
		hScrollOff := vm.PreviewColScroll
		if hScrollOff < 0 {
			hScrollOff = 0
		}
		if hScrollOff > hScrollMax {
			hScrollOff = hScrollMax
		}
		scroll := clampScroll(vm.PreviewScroll, count, bodyRows)
		return drawerDetailState{
			count:      count,
			scroll:     scroll,
			bodyH:      bodyH,
			bodyRows:   bodyRows,
			hasAbove:   scroll > 0,
			hasBelow:   scroll+bodyRows < count,
			gutterW:    digits,
			hasHScroll: hasHScroll,
			hScrollMax: hScrollMax,
			hScrollOff: hScrollOff,
			maxLineW:   maxLineW,
			textAvail:  textAvail,
		}
	}

	if vm.Diff == nil || vm.Diff.Binary {
		vm.DetailCache.InvalidateDiff()
		return drawerDetailState{bodyH: bodyH, bodyRows: bodyH}
	}
	lines := vm.Diff.Lines
	if vm.PreviewWrap {
		vis, codeAvail, digits := vm.DetailCache.diffWrapLayout(vm.Diff, lines, vm.DiffRev, detailW, bodyH)
		count := len(vis)
		scroll := clampScroll(vm.DiffScroll, count, bodyH)
		return drawerDetailState{
			count:     count,
			scroll:    scroll,
			bodyH:     bodyH,
			bodyRows:  bodyH,
			hasAbove:  scroll > 0,
			hasBelow:  scroll+bodyH < count,
			gutterW:   digits,
			wrap:      true,
			visLines:  vis,
			textAvail: codeAvail,
		}
	}

	digits, maxCodeLineW, maxHdrLineW := vm.DetailCache.diffNoWrapMetrics(vm.Diff, lines, vm.DiffRev)
	count := len(lines)
	hasV := count > bodyH
	maxOv, codeAvail := diffMaxOverflowFromMaxWidths(maxCodeLineW, maxHdrLineW, detailW, digits, hasV)
	bodyRows := bodyH
	hasHScroll := false
	hScrollMax := 0
	if maxOv > 0 && bodyH >= 2 {
		bodyRows = bodyH - 1
		hasV = count > bodyRows
		maxOv, codeAvail = diffMaxOverflowFromMaxWidths(maxCodeLineW, maxHdrLineW, detailW, digits, hasV)
		if maxOv > 0 {
			hasHScroll = true
			hScrollMax = maxOv
		}
	}
	hScrollOff := vm.DiffColScroll
	if hScrollOff < 0 {
		hScrollOff = 0
	}
	if hScrollOff > hScrollMax {
		hScrollOff = hScrollMax
	}
	scroll := clampScroll(vm.DiffScroll, count, bodyRows)
	return drawerDetailState{
		count:      count,
		scroll:     scroll,
		bodyH:      bodyH,
		bodyRows:   bodyRows,
		hasAbove:   scroll > 0,
		hasBelow:   scroll+bodyRows < count,
		gutterW:    digits,
		hasHScroll: hasHScroll,
		hScrollMax: hScrollMax,
		hScrollOff: hScrollOff,
		maxLineW:   codeAvail + hScrollMax,
		textAvail:  codeAvail,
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

// drawMobileDetailTitleBarInto renders a clean title + metadata header for mobile drill-in
// file/diff detail views while interactive action buttons live in MobileActionBarRect (no duplicates).
func drawMobileDetailTitleBarInto(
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

	leftCol := colStart + 1
	rightLimit := colStart + width - 1
	if rightLimit <= leftCol {
		leftCol = colStart
		rightLimit = colStart + width
	}

	if vm.Tab == DrawerTabFiles {
		if vm.Preview == nil {
			return
		}
		// Keep [Open] in the title bar for images/binary files since MobileActionBarRect is for text controls.
		if vm.Preview.Image != nil || vm.Preview.Binary {
			openChip := HotkeyChip{Label: "Open", HotkeyIdx: 0, Tone: ChipPrimary}
			cw := openChip.Width()
			if rightLimit-leftCol >= cw+4 {
				cx := rightLimit - cw
				if addDrawerButton(geom, "open", screenX+(cx-colStart), screenY, cw, bounds) {
					drawHotkeyChipInto(lb, cx, openChip, pal)
					rightLimit = cx - 1
				}
			}
		}
		avail := rightLimit - leftCol
		if avail <= 0 {
			return
		}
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
		return
	}

	if vm.Diff == nil || vm.Diff.Path == "" {
		return
	}
	avail := rightLimit - leftCol
	if avail <= 0 {
		return
	}
	title := path.Base(vm.Diff.Path)
	suffix := ""
	if vm.DiffCommitOID != "" {
		short := vm.DiffCommitOID
		if len(short) > 7 {
			short = short[:7]
		}
		if isFullCommitDiffPath(vm.Diff, vm.DiffCommitOID) {
			title = short
			suffix = " · commit"
		} else {
			suffix = " · " + short
		}
	} else if vm.ShowStaged || vm.Diff.Staged {
		suffix = " · staged"
	}
	if vm.Diff.Truncated {
		suffix += " [trunc]"
	}
	sw := runewidth.StringWidth(suffix)
	if sw > 0 && runewidth.StringWidth(title)+sw <= avail {
		lb.drawText(leftCol, avail-sw, title, tcell.StyleDefault.Background(bg).Foreground(pal.Text).Bold(true))
		lb.drawText(leftCol+runewidth.StringWidth(title), sw, suffix, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
	} else {
		lb.drawText(leftCol, avail, title, tcell.StyleDefault.Background(bg).Foreground(pal.Text).Bold(true))
	}
}

func drawDetailActionBarInto(
	lb *lineBuf,
	colStart, width, screenX, screenY int,
	bounds layout.Rect,
	pal config.Palette,
	vm DrawerViewModel,
	geom *DrawerGeometry,
	unboxedStrip bool,
) {
	if width <= 0 {
		return
	}
	bg := m3SurfaceBg(pal, pal.PanelBg, pal.Surface)
	if unboxedStrip {
		bg = m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLowest)
	}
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
		backGap := 2
		if width < 40 {
			backGap = 1
		}
		if leftCol+bw <= rightLimit {
			if addDrawerButton(geom, "back", screenX+(leftCol-colStart), screenY, bw, bounds) {
				drawHotkeyChipInto(lb, leftCol, backChip, pal)
				leftCol += bw + backGap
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
		// Right-aligned hotkey chips: Open (for images/binary), or [@Ref]  [Edit]  [Wrap] for text files.
		// Placed right-to-left so Wrap sits right after Edit visually with comfortable breathing gaps.
		var chips []actionChipSpec
		putChip := HotkeyChip{Label: "Put", HotkeyIdx: 0, Tone: ChipIdle}
		if vm.Preview.Image != nil || vm.Preview.Binary {
			chips = []actionChipSpec{
				{id: "open", chip: openChip},
				{id: "ref", chip: refChip},
			}
		} else {
			wrapTone := ChipIdle
			if vm.PreviewWrap {
				wrapTone = ChipSecondary
			}
			wrapLbl := "Wrap"
			if width < 32 {
				wrapLbl = "Wrp"
			}
			wrapChip := HotkeyChip{Label: wrapLbl, HotkeyIdx: 0, Tone: wrapTone}
			chips = []actionChipSpec{
				{id: "wrap", chip: wrapChip},
				{id: "edit", chip: editChip},
				{id: "ref", chip: refChip},
			}
		}
		chipGap := 2
		if width < 38 {
			chipGap = 1
		}
		// Compute left metadata width first so optional Put chip never truncates filename/size.
		title := path.Base(vm.Preview.RelPath)
		if title == "." || title == "/" || title == "" {
			title = vm.Preview.RelPath
		}
		sizeStr := FormatByteSize(vm.Preview.SizeBytes)
		metaNeed := runewidth.StringWidth(title) + runewidth.StringWidth(" · "+sizeStr)
		if vm.Preview.Image != nil {
			fmtLabel := strings.ToUpper(vm.Preview.Image.Format)
			if fmtLabel == "" {
				fmtLabel = "IMAGE"
			}
			if vm.Preview.Image.Width > 0 && vm.Preview.Image.Height > 0 {
				metaNeed = runewidth.StringWidth(title) + runewidth.StringWidth(fmt.Sprintf(" · %s %d×%d · %s", fmtLabel, vm.Preview.Image.Width, vm.Preview.Image.Height, sizeStr))
			} else {
				metaNeed = runewidth.StringWidth(title) + runewidth.StringWidth(fmt.Sprintf(" · %s · %s", fmtLabel, sizeStr))
			}
		} else if vm.Preview.Truncated {
			metaNeed += runewidth.StringWidth(" [trunc]")
		}
		for _, ch := range chips {
			cw := ch.chip.Width()
			if rightLimit-leftCol < cw {
				continue
			}
			cx := rightLimit - cw
			if addDrawerButton(geom, ch.id, screenX+(cx-colStart), screenY, cw, bounds) {
				drawHotkeyChipInto(lb, cx, ch.chip, pal)
				rightLimit = cx - chipGap
			}
		}
		if vm.Machine == "" {
			cw := putChip.Width()
			if rightLimit-leftCol-cw-chipGap >= metaNeed+1 {
				cx := rightLimit - cw
				if addDrawerButton(geom, "put", screenX+(cx-colStart), screenY, cw, bounds) {
					drawHotkeyChipInto(lb, cx, putChip, pal)
					rightLimit = cx - chipGap
				}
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

	// Changes diff action bar: Stage/Unstage (working only), Prev, Next, @Ref, Edit, Wrap.
	isCommitted := vm.DiffCommitOID != ""
	isFullCommit := isCommitted && isFullCommitDiffPath(vm.Diff, vm.DiffCommitOID)
	prevChip := HotkeyChip{Label: "Prev", HotkeyIdx: 0, Tone: ChipIdle}
	nextChip := HotkeyChip{Label: "Next", HotkeyIdx: 0, Tone: ChipIdle}
	if width < 56 {
		prevChip.Label = "↑"
		nextChip.Label = "↓"
	}

	var ordered []actionChipSpec
	if !isCommitted {
		isStaged := vm.ShowStaged || (vm.Diff != nil && vm.Diff.Staged)
		stageID := "stage"
		stageChip := HotkeyChip{Label: "Stage", HotkeyIdx: 0, Tone: ChipSuccess}
		if isStaged {
			stageID = "unstage"
			stageChip = HotkeyChip{Label: "Unstage", HotkeyIdx: 0, Tone: ChipWarn}
		}
		if width < 48 {
			if isStaged {
				stageChip.Label = "-Stg"
			} else {
				stageChip.Label = "+Stg"
			}
		}
		ordered = append(ordered, actionChipSpec{id: stageID, chip: stageChip})
	}
	ordered = append(ordered,
		actionChipSpec{id: "hunk:prev", chip: prevChip},
		actionChipSpec{id: "hunk:next", chip: nextChip},
	)
	if !isFullCommit && vm.DiffFileStatus != "D" {
		ordered = append(ordered,
			actionChipSpec{id: "ref", chip: refChip},
			actionChipSpec{id: "edit", chip: editChip},
		)
	}
	if !vm.Diff.Binary {
		wrapTone := ChipIdle
		if vm.PreviewWrap {
			wrapTone = ChipSecondary
		}
		wrapLbl := "Wrap"
		if width < 46 {
			wrapLbl = "Wrp"
		}
		ordered = append(ordered, actionChipSpec{
			id:   "wrap",
			chip: HotkeyChip{Label: wrapLbl, HotkeyIdx: 0, Tone: wrapTone},
		})
	}

	// Choose maximal subset that fits within (rightLimit - leftCol), preferring Stage/Ref/Edit/Hunks.
	availForButtons := rightLimit - leftCol
	fit := selectFittingChips(ordered, availForButtons)
	// Draw selected chips right-aligned with 2-col breathing gaps when room permits (falling back to 1).
	measureFit := func(gap int) int {
		w := 0
		for i, ch := range fit {
			w += ch.chip.Width()
			if i > 0 {
				w += gap
			}
		}
		return w
	}
	chipGap := 2
	totalW := measureFit(2)
	if totalW > availForButtons {
		chipGap = 1
		totalW = measureFit(1)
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
			cx += cw + chipGap
		}
	}

	// Draw diff filename (or commit short hash + subject) in any spare left-side space before the buttons.
	leftSpare := (rightLimit - totalW) - leftCol - 1
	if leftSpare >= 5 && vm.Diff != nil && vm.Diff.Path != "" {
		lbl := path.Base(vm.Diff.Path)
		if vm.DiffCommitOID != "" {
			short := vm.DiffCommitOID
			if len(short) > 7 {
				short = short[:7]
			}
			if isFullCommitDiffPath(vm.Diff, vm.DiffCommitOID) {
				lbl = short
				if vm.DiffCommitSubject != "" && leftSpare >= runewidth.StringWidth(lbl)+6 {
					lbl += " · " + vm.DiffCommitSubject
				}
			} else {
				cand := lbl + " · " + short
				if leftSpare >= runewidth.StringWidth(cand) {
					lbl = cand
				}
			}
		}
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
	dropOrder := []string{"wrap", "hunk:next", "hunk:prev", "edit", "ref"}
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
	bodyH := ds.bodyH
	if bodyH <= 0 {
		bodyH = maxInt(0, geom.DetailRect.H-DrawerDetailHeaderRows(geom.DetailRect.H))
	}

	if vm.Tab == DrawerTabFiles {
		drawPreviewBodyRowInto(lb, colStart, width, screenX, screenY, bodyRow, bodyH, ds, pal, vm, geom)
		return
	}
	drawDiffBodyRowInto(lb, colStart, width, screenX, screenY, bodyRow, bodyH, ds, pal, vm, geom, bg)
}

func drawPreviewHScrollBarInto(
	lb *lineBuf,
	colStart, width, screenX, screenY int,
	ds drawerDetailState,
	pal config.Palette,
	vm DrawerViewModel,
	geom *DrawerGeometry,
) {
	bg := m3SurfaceBg(pal, pal.SidebarBg, pal.SurfaceLow)
	lb.fillRange(colStart, width, " ", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
	if width < 5 {
		return
	}
	bounds := layout.Rect{X: screenX, Y: screenY, W: width, H: 1}
	arrowFg := pal.Subtext0
	if vm.PanelFocused && vm.Focus == DrawerFocusDetail {
		arrowFg = pal.Accent
	}
	leftStyle := tcell.StyleDefault.Background(bg).Foreground(arrowFg).Bold(true)
	rightStyle := leftStyle
	if ds.hScrollOff <= 0 {
		leftStyle = tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0)
	}
	if ds.hScrollOff >= ds.hScrollMax {
		rightStyle = tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0)
	}

	leftCol := colStart + 1
	rightCol := colStart + width - 2
	if width < 8 {
		leftCol = colStart
		rightCol = colStart + width - 1
	}

	if addDrawerButton(geom, "hscroll:left", screenX+(leftCol-colStart), screenY, 1, bounds) {
		lb.setRune(leftCol, '◀', leftStyle)
	}
	if addDrawerButton(geom, "hscroll:right", screenX+(rightCol-colStart), screenY, 1, bounds) {
		lb.setRune(rightCol, '▶', rightStyle)
	}

	trackStart := leftCol + 2
	trackEnd := rightCol - 1 // exclusive
	if rightCol-leftCol < 6 {
		trackStart = leftCol + 1
		trackEnd = rightCol
	}
	trackW := trackEnd - trackStart
	if trackW <= 0 {
		return
	}

	totalW := ds.maxLineW
	if totalW < ds.textAvail+ds.hScrollMax {
		totalW = ds.textAvail + ds.hScrollMax
	}
	if totalW < 1 {
		totalW = 1
	}
	thumbW := (trackW * ds.textAvail) / totalW
	if thumbW < 2 && trackW >= 4 {
		thumbW = 2
	} else if thumbW < 1 {
		thumbW = 1
	}
	if thumbW > trackW {
		thumbW = trackW
	}
	maxThumbOff := trackW - thumbW
	thumbOff := 0
	if ds.hScrollMax > 0 && maxThumbOff > 0 {
		thumbOff = (ds.hScrollOff * maxThumbOff) / ds.hScrollMax
	}
	trackCol := m3SurfaceBg(pal, pal.Surface1, pal.OutlineVariant)
	thumbCol := pal.Accent
	if vm.PanelFocused && vm.Focus == DrawerFocusDetail {
		thumbCol = pal.Focus
	}
	trackStyle := tcell.StyleDefault.Background(bg).Foreground(trackCol)
	thumbStyle := tcell.StyleDefault.Background(bg).Foreground(thumbCol).Bold(true)
	for i := 0; i < trackW; i++ {
		if i >= thumbOff && i < thumbOff+thumbW {
			lb.setRune(trackStart+i, '━', thumbStyle)
		} else {
			lb.setRune(trackStart+i, '─', trackStyle)
		}
	}

	geom.HScrollRect = layout.Rect{X: screenX + (trackStart - colStart), Y: screenY, W: trackW, H: 1}
	geom.HScrollMax = ds.hScrollMax
	geom.HScrollOffset = ds.hScrollOff
	geom.HScrollThumbX = geom.HScrollRect.X + thumbOff
	geom.HScrollThumbW = thumbW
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

	effBodyRows := ds.bodyRows
	if effBodyRows <= 0 {
		effBodyRows = bodyH
	}
	// Bottom row: horizontal scrollbar when soft-wrap is OFF and lines overflow horizontally.
	if !ds.wrap && ds.hasHScroll && bodyRow == effBodyRows {
		drawPreviewHScrollBarInto(lb, colStart, width, screenX, screenY, ds, pal, vm, geom)
		return
	}
	if bodyRow >= effBodyRows {
		return
	}

	contentW := width
	if (ds.hasAbove || ds.hasBelow) && width >= 4 {
		contentW = width - 1
		if bodyRow == 0 && ds.hasAbove {
			lb.setRune(colStart+width-1, '▲', tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
		} else if bodyRow == effBodyRows-1 && ds.hasBelow {
			lb.setRune(colStart+width-1, '▼', tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
		}
	}

	var lineIdx int
	var segIdx int
	var startByte, endByte int
	if ds.wrap {
		visIdx := ds.scroll + bodyRow
		if visIdx < 0 || visIdx >= len(ds.visLines) {
			return
		}
		vl := ds.visLines[visIdx]
		lineIdx = vl.lineIdx
		segIdx = vl.segIdx
		startByte = vl.startByte
		endByte = vl.endByte
	} else {
		lineIdx = ds.scroll + bodyRow
		if lineIdx < 0 || lineIdx >= len(vm.Preview.Lines) {
			return
		}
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
		barCol := pal.Accent
		if vm.PanelFocused {
			barCol = pal.Focus
		}
		drawActiveBarInto(lb, col, barCol)
	}
	if contentW >= 8 {
		col += 2
	} else {
		col++
	}

	// Line number gutter (first segment shows line number; wrapped continuations show a dim marker).
	var numStr string
	if ds.wrap && segIdx > 0 {
		numStr = strings.Repeat(" ", maxInt(0, ds.gutterW-1)) + "· "
	} else {
		numStr = fmt.Sprintf("%*d ", ds.gutterW, lineNo)
	}
	numW := runewidth.StringWidth(numStr)
	numStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay0)
	if isCursor && (!ds.wrap || segIdx == 0) {
		numStyle = tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent).Bold(true)
	}
	if col+numW < colStart+contentW {
		lb.drawText(col, numW, numStr, numStyle)
		col += numW
	}

	// Syntax-tinted source text (soft-wrapped or horizontally scrolled).
	textAvail := colStart + contentW - col
	if textAvail > 0 {
		ext := strings.ToLower(path.Ext(vm.Preview.RelPath))
		expanded := expandTabs(vm.Preview.Lines[lineIdx], 4)
		if ds.wrap {
			drawSyntaxTintedRange(lb, col, textAvail, expanded, startByte, endByte, ext, rowBg, pal)
		} else {
			drawSyntaxTintedScrolled(lb, col, textAvail, expanded, ds.hScrollOff, ds.hasHScroll, ext, rowBg, pal)
		}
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
			if vm.HistoryMode {
				msg = "Select a commit or file to view diff"
			}
			fg := pal.Overlay0
			if vm.DiffLoading || (!vm.HistoryMode && vm.Loading) {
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
			msg := "No unstaged changes for this file"
			if vm.DiffCommitOID != "" {
				msg = "No changes in this commit"
			} else if vm.ShowStaged || vm.Diff.Staged {
				msg = "No staged changes for this file"
			}
			lb.drawText(colStart+1, width-1, msg, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		}
		return
	}

	effBodyRows := ds.bodyRows
	if effBodyRows <= 0 {
		effBodyRows = bodyH
	}
	if !ds.wrap && ds.hasHScroll && bodyRow == effBodyRows {
		drawPreviewHScrollBarInto(lb, colStart, width, screenX, screenY, ds, pal, vm, geom)
		return
	}
	if bodyRow >= effBodyRows {
		return
	}

	contentW := width
	if (ds.hasAbove || ds.hasBelow) && width >= 4 {
		contentW = width - 1
		if bodyRow == 0 && ds.hasAbove {
			lb.setRune(colStart+width-1, '▲', tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
		} else if bodyRow == effBodyRows-1 && ds.hasBelow {
			lb.setRune(colStart+width-1, '▼', tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
		}
	}

	visIdx := ds.scroll + bodyRow
	var lineIdx, segIdx, startByte, endByte int
	if ds.wrap {
		if visIdx < 0 || visIdx >= len(ds.visLines) {
			return
		}
		vl := ds.visLines[visIdx]
		lineIdx, segIdx, startByte, endByte = vl.lineIdx, vl.segIdx, vl.startByte, vl.endByte
	} else {
		lineIdx = visIdx
	}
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
		barCol := pal.Accent
		if vm.PanelFocused {
			barCol = pal.Focus
		}
		drawActiveBarInto(lb, col, barCol)
	}
	if contentW >= 8 {
		col += 2
	} else {
		col++
	}

	expanded := expandTabs(dl.Text, 4)

	// Meta and hunk headers span the row without line-number columns.
	if dl.Kind == workspace.DiffMeta || dl.Kind == workspace.DiffHunkHeader {
		st := tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1)
		if dl.Kind == workspace.DiffHunkHeader {
			st = tcell.StyleDefault.Background(rowBg).Foreground(pal.Blue).Bold(true)
		}
		avail := colStart + contentW - col
		if avail > 0 {
			if ds.wrap {
				if startByte < len(expanded) {
					if endByte > len(expanded) {
						endByte = len(expanded)
					}
					lb.drawText(col, avail, expanded[startByte:endByte], st)
				}
			} else {
				drawPlainTextScrolled(lb, col, avail, expanded, ds.hScrollOff, ds.hasHScroll, st, rowBg, pal)
			}
		}
		return
	}

	// Adaptive line-number gutter: dual (old/new) when wide (>= 54), compact single col when narrow.
	gutterStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay0)
	if isCursor && (!ds.wrap || segIdx == 0) {
		gutterStyle = tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent).Bold(true)
	}

	gw := ds.gutterW
	if width >= 54 {
		gLen := 2*gw + 2
		var gutter string
		if ds.wrap && segIdx > 0 {
			gutter = strings.Repeat(" ", maxInt(0, gLen-2)) + "· "
		} else {
			oldStr := formatOptionalLineNo(dl.OldLine, gw)
			newStr := formatOptionalLineNo(dl.NewLine, gw)
			gutter = oldStr + " " + newStr + " "
		}
		if col+gLen < colStart+contentW {
			lb.drawText(col, gLen, gutter, gutterStyle)
			col += gLen
		}
	} else if width >= gw+6 {
		gLen := gw + 1
		var gutter string
		if ds.wrap && segIdx > 0 {
			gutter = strings.Repeat(" ", maxInt(0, gLen-2)) + "· "
		} else {
			n := dl.NewLine
			if n <= 0 {
				n = dl.OldLine
			}
			gutter = formatOptionalLineNo(n, gw) + " "
		}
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
		drawSign := sign
		if ds.wrap && segIdx > 0 {
			drawSign = ' '
		}
		lb.setRune(col, drawSign, textStyle.Bold(drawSign != ' '))
		col++
	}
	textAvail := colStart + contentW - col
	if textAvail > 0 {
		if ds.wrap {
			if startByte < len(expanded) {
				if endByte > len(expanded) {
					endByte = len(expanded)
				}
				lb.drawText(col, textAvail, expanded[startByte:endByte], textStyle)
			}
		} else {
			drawPlainTextScrolled(lb, col, textAvail, expanded, ds.hScrollOff, ds.hasHScroll, textStyle, rowBg, pal)
		}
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
			hint = "↑↓ scroll · w wrap · @ ref · e edit · esc back"
		}
	case innerW < 58:
		if vm.Tab == DrawerTabFiles {
			hint = "↑↓ move · enter · / filter · w wrap · @ ref · esc"
		} else {
			hint = "↑↓ move · s stage · @ ref · esc"
		}
	default:
		if vm.Tab == DrawerTabFiles {
			hint = "↑↓ move · enter open · / filter · w wrap · . hidden · @ ref · e edit · esc"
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

type styledCluster struct {
	str       string
	byteStart int
	w         int
	style     tcell.Style
}

func isASCIIIdentStart(b byte) bool {
	return b == '_' || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isASCIIIdentPart(b byte) bool {
	return isASCIIIdentStart(b) || (b >= '0' && b <= '9')
}

func isASCIISpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\v' || b == '\f' || b == '\r'
}

func clusterASCIIByte(s string) byte {
	if len(s) == 1 && s[0] < 0x80 {
		return s[0]
	}
	return 0
}

func clusterFirstRune(s string) rune {
	r, _ := utf8.DecodeRuneInString(s)
	return r
}

func isClusterSpace(s string) bool {
	r, size := utf8.DecodeRuneInString(s)
	return size == len(s) && unicode.IsSpace(r)
}

func syntaxTintClusters(line, ext string, rowBg tcell.Color, pal config.Palette) []styledCluster {
	if line == "" {
		return nil
	}
	baseStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Text)
	commentStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1).Italic(true)
	stringStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Green)
	keywordStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Mauve).Bold(true)
	numberStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Peach)
	headingStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent).Bold(true)

	trimmed := strings.TrimLeft(line, " ")
	isMarkdown := ext == ".md" || ext == ".markdown"

	// Fast single-pass byte path for pure ASCII lines (no '\r'): zero uniseg/runewidth calls.
	if isSimpleASCII(line) {
		n := len(line)
		out := make([]styledCluster, n)
		if isMarkdown && strings.HasPrefix(trimmed, "#") {
			for i := 0; i < n; i++ {
				b := line[i]
				rw := 0
				if b >= 0x20 && b != 0x7f {
					rw = 1
				}
				out[i] = styledCluster{str: asciiStrings[b], byteStart: i, w: rw, style: headingStyle}
			}
			return out
		}
		emitRange := func(lo, hi int, st tcell.Style) {
			for k := lo; k < hi; k++ {
				b := line[k]
				rw := 0
				if b >= 0x20 && b != 0x7f {
					rw = 1
				}
				out[k] = styledCluster{str: asciiStrings[b], byteStart: k, w: rw, style: st}
			}
		}
		for i := 0; i < n; {
			b := line[i]
			if (b == '/' && i+1 < n && line[i+1] == '/') ||
				(!isMarkdown && b == '#' && (i == 0 || isASCIISpace(line[i-1]))) ||
				(b == '-' && i+1 < n && line[i+1] == '-' && (i == 0 || isASCIISpace(line[i-1]))) {
				emitRange(i, n, commentStyle)
				return out
			}
			if b == '"' || b == '\'' || b == '`' {
				quote := b
				start := i
				i++
				for i < n {
					cur := line[i]
					i++
					if cur == '\\' && quote != '`' && i < n {
						i++
						continue
					}
					if cur == quote {
						break
					}
				}
				emitRange(start, i, stringStyle)
				continue
			}
			if isASCIIIdentStart(b) {
				j := i + 1
				for j < n && isASCIIIdentPart(line[j]) {
					j++
				}
				st := baseStyle
				if _, ok := commonKeywords[line[i:j]]; ok {
					st = keywordStyle
				}
				emitRange(i, j, st)
				i = j
				continue
			}
			if b >= '0' && b <= '9' && (i == 0 || !isASCIIIdentPart(line[i-1])) {
				j := i + 1
				for j < n {
					nb := line[j]
					if (nb >= '0' && nb <= '9') || nb == '.' || nb == '_' || nb == 'x' || nb == 'X' || (nb >= 'a' && nb <= 'f') || (nb >= 'A' && nb <= 'F') {
						j++
						continue
					}
					break
				}
				emitRange(i, j, numberStyle)
				i = j
				continue
			}
			rw := 0
			if b >= 0x20 && b != 0x7f {
				rw = 1
			}
			out[i] = styledCluster{str: asciiStrings[b], byteStart: i, w: rw, style: baseStyle}
			i++
		}
		return out
	}

	// Non-ASCII path: segment directly into []styledCluster (single slice allocation) and tint in-place.
	defaultStyle := baseStyle
	if isMarkdown && strings.HasPrefix(trimmed, "#") {
		defaultStyle = headingStyle
	}
	out := make([]styledCluster, 0, len(line))
	rest := line
	gState := -1
	off := 0
	for len(rest) > 0 {
		var g string
		g, rest, _, gState = uniseg.FirstGraphemeClusterInString(rest, gState)
		out = append(out, styledCluster{
			str:       g,
			byteStart: off,
			w:         clusterWidth(g),
			style:     defaultStyle,
		})
		off += len(g)
	}
	if isMarkdown && strings.HasPrefix(trimmed, "#") {
		return out
	}

	n := len(out)
	for i := 0; i < n; {
		b := clusterASCIIByte(out[i].str)

		// Line comment: // or # (non-markdown) or -- (SQL/Lua/Haskell).
		if (b == '/' && i+1 < n && clusterASCIIByte(out[i+1].str) == '/') ||
			(!isMarkdown && b == '#' && (i == 0 || isClusterSpace(out[i-1].str))) ||
			(b == '-' && i+1 < n && clusterASCIIByte(out[i+1].str) == '-' && (i == 0 || isClusterSpace(out[i-1].str))) {
			for ; i < n; i++ {
				out[i].style = commentStyle
			}
			return out
		}

		// Quoted strings: "...", '...', `...`.
		if b == '"' || b == '\'' || b == '`' {
			quote := b
			out[i].style = stringStyle
			i++
			for i < n {
				cb := clusterASCIIByte(out[i].str)
				out[i].style = stringStyle
				i++
				if cb == '\\' && quote != '`' && i < n {
					out[i].style = stringStyle
					i++
					continue
				}
				if cb == quote {
					break
				}
			}
			continue
		}

		// Identifiers / keywords.
		if isIdentStart(clusterFirstRune(out[i].str)) {
			j := i + 1
			for j < n && isIdentPart(clusterFirstRune(out[j].str)) {
				j++
			}
			word := line[out[i].byteStart : out[j-1].byteStart+len(out[j-1].str)]
			if _, ok := commonKeywords[word]; ok {
				for k := i; k < j; k++ {
					out[k].style = keywordStyle
				}
			}
			i = j
			continue
		}

		// Numeric literals (only plain single-byte ASCII digits so keycaps like 1️⃣ stay intact).
		if b >= '0' && b <= '9' && (i == 0 || !isIdentPart(clusterFirstRune(out[i-1].str))) {
			j := i + 1
			for j < n {
				nb := clusterASCIIByte(out[j].str)
				if (nb >= '0' && nb <= '9') || nb == '.' || nb == '_' || nb == 'x' || nb == 'X' || (nb >= 'a' && nb <= 'f') || (nb >= 'A' && nb <= 'F') {
					j++
					continue
				}
				break
			}
			for k := i; k < j; k++ {
				out[k].style = numberStyle
			}
			i = j
			continue
		}

		i++
	}
	return out
}

func drawSyntaxTintedRange(lb *lineBuf, colStart, maxW int, line string, startByte, endByte int, ext string, rowBg tcell.Color, pal config.Palette) {
	if maxW <= 0 || line == "" {
		return
	}
	if startByte < 0 {
		startByte = 0
	}
	if endByte > len(line) {
		endByte = len(line)
	}
	if startByte >= endByte {
		return
	}
	styled := syntaxTintClusters(line, ext, rowBg, pal)
	off := 0
	for _, sc := range styled {
		if sc.byteStart < startByte {
			continue
		}
		if sc.byteStart >= endByte {
			break
		}
		if sc.w == 0 {
			continue
		}
		if off+sc.w > maxW {
			break
		}
		lb.setCluster(colStart+off, sc.str, sc.w, sc.style)
		off += sc.w
	}
}

func drawSyntaxTintedScrolled(lb *lineBuf, colStart, maxW int, line string, colScroll int, hasHScroll bool, ext string, rowBg tcell.Color, pal config.Palette) {
	if maxW <= 0 || line == "" {
		return
	}
	styled := syntaxTintClusters(line, ext, rowBg, pal)
	if colScroll < 0 {
		colScroll = 0
	}
	curCol := 0
	off := 0
	lastW := 0
	lastStartOff := 0
	clippedRight := false
	for _, sc := range styled {
		if sc.w == 0 {
			continue
		}
		nextCol := curCol + sc.w
		if nextCol <= colScroll {
			curCol = nextCol
			continue
		}
		// Wide grapheme straddling the left scroll edge: pad the visible trailing half cleanly.
		if curCol < colScroll {
			pad := nextCol - colScroll
			for p := 0; p < pad && off < maxW; p++ {
				lb.setRune(colStart+off, ' ', sc.style)
				lastStartOff = off
				lastW = 1
				off++
			}
			curCol = nextCol
			continue
		}
		if off+sc.w > maxW {
			clippedRight = true
			break
		}
		lb.setCluster(colStart+off, sc.str, sc.w, sc.style)
		lastStartOff = off
		lastW = sc.w
		off += sc.w
		curCol = nextCol
	}
	if clippedRight && !hasHScroll && maxW >= 1 {
		ellStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1)
		// If a wide grapheme ended flush at maxW, clear its leading cell(s) before placing '…'
		// so we never leave a half-overwritten wide glyph in the line buffer.
		if off == maxW && lastW > 1 {
			for c := lastStartOff; c < maxW-1; c++ {
				lb.setRune(colStart+c, ' ', ellStyle)
			}
		}
		lb.setRune(colStart+maxW-1, '…', ellStyle)
	}
}

func drawSyntaxTintedLine(lb *lineBuf, colStart, maxW int, line, ext string, rowBg tcell.Color, pal config.Palette) {
	drawSyntaxTintedScrolled(lb, colStart, maxW, line, 0, false, ext, rowBg, pal)
}

func drawPlainTextScrolled(lb *lineBuf, colStart, maxW int, line string, colScroll int, hasHScroll bool, style tcell.Style, rowBg tcell.Color, pal config.Palette) {
	if maxW <= 0 || line == "" {
		return
	}
	if colScroll < 0 {
		colScroll = 0
	}
	curCol := 0
	off := 0
	lastW := 0
	lastStartOff := 0
	clippedRight := false
	if isSimpleASCII(line) {
		for i := 0; i < len(line); i++ {
			b := line[i]
			if b < 0x20 || b == 0x7f {
				continue
			}
			if curCol < colScroll {
				curCol++
				continue
			}
			if off+1 > maxW {
				clippedRight = true
				break
			}
			lb.setCluster(colStart+off, asciiStrings[b], 1, style)
			lastStartOff = off
			lastW = 1
			off++
			curCol++
		}
	} else {
		rest := line
		st := -1
		for len(rest) > 0 {
			var g string
			g, rest, _, st = uniseg.FirstGraphemeClusterInString(rest, st)
			rw := clusterWidth(g)
			if rw <= 0 {
				continue
			}
			nextCol := curCol + rw
			if nextCol <= colScroll {
				curCol = nextCol
				continue
			}
			if curCol < colScroll {
				pad := nextCol - colScroll
				for p := 0; p < pad && off < maxW; p++ {
					lb.setRune(colStart+off, ' ', style)
					lastStartOff = off
					lastW = 1
					off++
				}
				curCol = nextCol
				continue
			}
			if off+rw > maxW {
				clippedRight = true
				break
			}
			lb.setCluster(colStart+off, g, rw, style)
			lastStartOff = off
			lastW = rw
			off += rw
			curCol = nextCol
		}
	}
	if clippedRight && !hasHScroll && maxW >= 1 {
		ellStyle := tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1)
		if off == maxW && lastW > 1 {
			for c := lastStartOff; c < maxW-1; c++ {
				lb.setRune(colStart+c, ' ', ellStyle)
			}
		}
		lb.setRune(colStart+maxW-1, '…', ellStyle)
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
	if isSimpleASCII(s) {
		for i := 0; i < len(s); i++ {
			b := s[i]
			if b == '\t' {
				spaces := tabWidth - (col % tabWidth)
				for k := 0; k < spaces; k++ {
					sb.WriteByte(' ')
				}
				col += spaces
				continue
			}
			sb.WriteByte(b)
			if b >= 0x20 && b != 0x7f {
				col++
			}
		}
		return sb.String()
	}
	rest := s
	st := -1
	for len(rest) > 0 {
		var g string
		g, rest, _, st = uniseg.FirstGraphemeClusterInString(rest, st)
		if g == "\t" {
			spaces := tabWidth - (col % tabWidth)
			for i := 0; i < spaces; i++ {
				sb.WriteByte(' ')
			}
			col += spaces
			continue
		}
		sb.WriteString(g)
		w := clusterWidth(g)
		if w > 0 {
			col += w
		}
	}
	return sb.String()
}

func tailToWidth(s string, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	if isSimpleASCII(s) {
		w := 0
		start := len(s)
		for i := len(s) - 1; i >= 0; i-- {
			b := s[i]
			rw := 0
			if b >= 0x20 && b != 0x7f {
				rw = 1
			}
			if w+rw > maxW {
				break
			}
			w += rw
			start = i
		}
		return s[start:]
	}
	if runewidth.StringWidth(s) <= maxW {
		return s
	}
	type clusterSpan struct {
		byteStart int
		w         int
	}
	spans := make([]clusterSpan, 0, len(s))
	rest := s
	st := -1
	off := 0
	for len(rest) > 0 {
		var g string
		g, rest, _, st = uniseg.FirstGraphemeClusterInString(rest, st)
		spans = append(spans, clusterSpan{byteStart: off, w: clusterWidth(g)})
		off += len(g)
	}
	w := 0
	startByte := len(s)
	for i := len(spans) - 1; i >= 0; i-- {
		if w+spans[i].w > maxW {
			break
		}
		w += spans[i].w
		startByte = spans[i].byteStart
	}
	return s[startByte:]
}

// --- Unified mirrored drawer renderer (consolidated from drawer_mirrored.go) ---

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
	addHeaderTabHit := func(id string, bx, bw, hitX, hitW int) bool {
		if bw <= 0 || id == "" {
			return false
		}
		drawn := layout.Rect{X: bx, Y: y, W: bw, H: 1}
		if drawn.X < bounds.X || drawn.Y < bounds.Y || drawn.X+drawn.W > bounds.X+bounds.W || drawn.Y+drawn.H > bounds.Y+bounds.H {
			return false
		}
		for _, existing := range geom.Buttons {
			if rectsOverlap(existing.Rect, drawn) {
				return false
			}
		}
		hitH := 1
		if unboxedStrip {
			// Include the inert top box border row directly under headerAboveBox tab pills.
			hitH = 2
		}
		geom.Buttons = append(geom.Buttons, ModalButtonHit{
			ID:   id,
			Rect: layout.Rect{X: hitX, Y: y, W: hitW, H: hitH},
		})
		return true
	}

	segX := colStart
	segAvail := rightLimit - segX
	if segAvail >= 8 {
		segGap := 1
		half := (segAvail - segGap) / 2
		fw := half
		cw := segAvail - segGap - half
		drawSeg := func(id string, x, w, hitW int, active bool, label, badge string) {
			if w <= 0 || !addHeaderTabHit(id, rectX+x, w, rectX+x, hitW) {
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
		fHitW := fw
		if unboxedStrip {
			// Absorb the 1-col visual gap between FILES and CHANGES into the FILES hit rect.
			fHitW = fw + segGap
		}
		drawSeg("tab:files", segX, fw, fHitW, vm.Tab == DrawerTabFiles, filesLabel, "")
		drawSeg("tab:changes", segX+fw+segGap, cw, cw, vm.Tab == DrawerTabChanges, chgLabel, chgBadge)
		return
	}

	filesLbl := " FLS "
	changesLbl := fmt.Sprintf(" CHG(%d) ", len(vm.Repo.Files))
	tx := segX
	fw := runewidth.StringWidth(filesLbl)
	fHitW := fw
	if unboxedStrip && tx+fw+1 <= rightLimit {
		fHitW = fw + 1
	}
	if tx+fw <= rightLimit && addHeaderTabHit("tab:files", rectX+tx, fw, rectX+tx, fHitW) {
		st := inactiveStyle
		if vm.Tab == DrawerTabFiles {
			st = activeStyle
		}
		lb.fillRange(tx, fw, " ", st)
		lb.drawText(tx, fw, filesLbl, st)
		tx += fw + 1
	}
	cw := runewidth.StringWidth(changesLbl)
	if tx+cw <= rightLimit && addHeaderTabHit("tab:changes", rectX+tx, cw, rectX+tx, cw) {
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
