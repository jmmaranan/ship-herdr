package ui

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/workspace"
)

func renderWorktreesModal(
	screen tcell.Screen,
	full layout.Rect,
	st *state.AppState,
	m *state.ModalState,
	pal config.Palette,
) ModalGeometry {
	title := "Worktrees"
	if m.WorktreeRepoName != "" {
		title += " · " + state.MaskTargetIP(m.WorktreeRepoName)
	}
	if m.WorktreeMachine != "" {
		_, comp := st.MachineLabels(m.WorktreeMachine)
		title += " @" + comp
	}
	box := centeredRect(full, 82, 22)
	footer := modalFooter(box.W, "enter open/switch  n new  d remove  p prune  r refresh  esc close", "tap/enter · n/d/p · esc")
	inner, mg := drawBox(screen, box, title, footer, pal)
	if inner.Empty() {
		return mg
	}
	bg := modalBodyBg(pal)

	actionBarH := 0
	if inner.H >= 5 {
		actionBarH = 2
	}
	listH := inner.H - actionBarH

	if m.WorktreeLoading && len(m.Worktrees) == 0 {
		drawText(screen, inner.X+1, inner.Y+1, inner.W-2, "Inspecting git worktrees…", tcell.StyleDefault.Background(bg).Foreground(pal.Subtext0))
	} else if m.WorktreeError != "" {
		errLines := wrapTextLines(state.MaskTargetIP(m.WorktreeError), maxInt(8, inner.W-2), maxInt(1, listH-1))
		for i, ln := range errLines {
			drawText(screen, inner.X+1, inner.Y+i, inner.W-2, ln, tcell.StyleDefault.Background(bg).Foreground(pal.Red))
		}
	} else if len(m.Worktrees) == 0 {
		drawText(screen, inner.X+1, inner.Y+1, inner.W-2, "No worktrees found. Press 'n' to create one.", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
	} else {
		sel := m.Selected
		if sel < 0 {
			sel = 0
		}
		if sel >= len(m.Worktrees) {
			sel = len(m.Worktrees) - 1
		}
		m.Selected = sel

		rowH, yOff, visRows := dialogRowLayout(len(m.Worktrees), listH)
		top := m.Scroll
		if sel < top {
			top = sel
		}
		if visRows > 0 && sel >= top+visRows {
			top = sel - visRows + 1
		}
		if top > len(m.Worktrees)-visRows {
			top = len(m.Worktrees) - visRows
		}
		if top < 0 {
			top = 0
		}
		m.Scroll = top

		for ri := 0; ri < visRows && top+ri < len(m.Worktrees); ri++ {
			idx := top + ri
			it := m.Worktrees[idx]
			y := inner.Y + yOff + ri*rowH
			textY := y + rowH/2
			isSel := idx == sel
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
			}

			col := inner.X + 2
			endX := inner.X + inner.W - 1

			// Open-in-ship indicator dot.
			dot := '○'
			dotCol := pal.Overlay0
			if it.WorkspaceIdx >= 0 {
				dot = '●'
				dotCol = pal.Green
			} else if it.Info.Prunable {
				dotCol = pal.Red
			}
			if col < endX {
				screen.SetContent(col, textY, dot, nil, tcell.StyleDefault.Background(rowBg).Foreground(dotCol))
				col += 2
			}

			// Linked worktree glyph or main marker.
			if it.Info.Main {
				if col+5 < endX {
					drawText(screen, col, textY, 4, "main", tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay1))
					col += 5
				}
			} else {
				if col+2 < endX {
					screen.SetContent(col, textY, '⎇', nil, tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent))
					col += 2
				}
			}

			// Right-aligned metadata: linked workspace badge + masked path.
			rightX := endX
			if inner.W >= 54 {
				shownPath := state.MaskTargetIP(compactWorktreeDisplayPath(it.Info.Path, m.WorktreeMainRoot))
				maxPW := minInt(32, inner.W/3)
				if runewidth.StringWidth(shownPath) > maxPW {
					shownPath = truncateRunewidth(shownPath, maxPW)
				}
				pw := runewidth.StringWidth(shownPath)
				if pw > 0 && rightX-pw > col+10 {
					drawText(screen, rightX-pw, textY, pw, shownPath, tcell.StyleDefault.Background(rowBg).Foreground(pal.Overlay0))
					rightX -= pw + 2
				}
			}
			if it.WorkspaceIdx >= 0 {
				wsBadge := fmt.Sprintf("ws%d", it.WorkspaceIdx+1)
				if it.AgentCount > 0 {
					wsBadge += fmt.Sprintf("·%d", it.AgentCount)
				}
				bw := runewidth.StringWidth(wsBadge)
				if bw > 0 && rightX-bw > col+8 {
					drawText(screen, rightX-bw, textY, bw, wsBadge, tcell.StyleDefault.Background(rowBg).Foreground(pal.Green).Bold(true))
					rightX -= bw + 2
				}
			}

			// Branch name.
			br := it.Info.Branch
			if br == "" {
				if it.Info.Bare {
					br = "(bare)"
				} else if it.Info.Detached && len(it.Info.HeadOID) >= 7 {
					br = "detached@" + it.Info.HeadOID[:7]
				} else {
					br = filepath.Base(it.Info.Path)
				}
			}
			br = state.MaskTargetIP(br)

			// Status badges after branch.
			var badges []struct {
				txt string
				col tcell.Color
			}
			if it.Info.DirtyCount > 0 {
				badges = append(badges, struct {
					txt string
					col tcell.Color
				}{fmt.Sprintf("±%d", it.Info.DirtyCount), pal.Yellow})
			}
			if it.Info.Ahead > 0 {
				badges = append(badges, struct {
					txt string
					col tcell.Color
				}{fmt.Sprintf("↑%d", it.Info.Ahead), pal.Green})
			}
			if it.Info.Behind > 0 {
				badges = append(badges, struct {
					txt string
					col tcell.Color
				}{fmt.Sprintf("↓%d", it.Info.Behind), pal.Red})
			}
			if it.Info.Locked {
				badges = append(badges, struct {
					txt string
					col tcell.Color
				}{"locked", pal.Yellow})
			}
			if it.Info.Prunable {
				badges = append(badges, struct {
					txt string
					col tcell.Color
				}{"prunable", pal.Red})
			}

			badgesW := 0
			for _, b := range badges {
				badgesW += 1 + runewidth.StringWidth(b.txt)
			}
			availBr := rightX - col - badgesW
			if availBr < 6 {
				availBr = rightX - col
				badges = nil
			}
			if availBr > 0 {
				shownBr := br
				if runewidth.StringWidth(shownBr) > availBr {
					shownBr = truncateRunewidth(shownBr, availBr)
				}
				drawText(screen, col, textY, availBr, shownBr, tcell.StyleDefault.Background(rowBg).Foreground(pal.Text).Bold(isSel || it.WorkspaceIdx >= 0))
				col += runewidth.StringWidth(shownBr)
				for _, b := range badges {
					col++
					bw := runewidth.StringWidth(b.txt)
					if col+bw <= rightX {
						drawText(screen, col, textY, bw, b.txt, tcell.StyleDefault.Background(rowBg).Foreground(b.col).Bold(true))
						col += bw
					}
				}
			}
		}
	}

	if actionBarH == 2 {
		ruleY := inner.Y + inner.H - 2
		barY := inner.Y + inner.H - 1
		for x := inner.X; x < inner.X+inner.W; x++ {
			screen.SetContent(x, ruleY, '─', nil, tcell.StyleDefault.Background(bg).Foreground(pal.Surface1))
		}
		maxX := inner.X + inner.W
		bx := inner.X + 1
		if len(m.Worktrees) > 0 {
			openLbl := "Open"
			if m.Selected >= 0 && m.Selected < len(m.Worktrees) && m.Worktrees[m.Selected].WorkspaceIdx >= 0 {
				openLbl = "Switch"
			}
			bx += drawModalHotkeyChip(screen, bx, barY, maxX, HotkeyChip{Label: openLbl, HotkeyIdx: 0, Tone: ChipPrimary}, pal, "wt:open", &mg)
			bx++
		}
		bx += drawModalHotkeyChip(screen, bx, barY, maxX, HotkeyChip{Label: "New", HotkeyIdx: 0, Tone: ChipIdle}, pal, "wt:new", &mg)
		if m.Selected >= 0 && m.Selected < len(m.Worktrees) && !m.Worktrees[m.Selected].Info.Main {
			bx++
			bx += drawModalHotkeyChip(screen, bx, barY, maxX, HotkeyChip{Label: "Delete", HotkeyIdx: 0, Tone: ChipDanger}, pal, "wt:remove", &mg)
		}
		bx++
		bx += drawModalHotkeyChip(screen, bx, barY, maxX, HotkeyChip{Label: "Prune", HotkeyIdx: 0, Tone: ChipIdle}, pal, "wt:prune", &mg)
		bx++
		drawModalHotkeyChip(screen, bx, barY, maxX, HotkeyChip{Label: "Refresh", HotkeyIdx: 0, Tone: ChipIdle}, pal, "wt:refresh", &mg)
	}
	return mg
}

func compactWorktreeDisplayPath(wtPath, mainRoot string) string {
	if wtPath == "" {
		return ""
	}
	if wtPath == mainRoot {
		return filepath.Base(wtPath)
	}
	parent := filepath.Dir(mainRoot)
	if parent != "" && parent != "/" && strings.HasPrefix(wtPath, parent+"/") {
		return "../" + strings.TrimPrefix(wtPath, parent+"/")
	}
	return wtPath
}

func renderNewWorktreeModal(
	screen tcell.Screen,
	full layout.Rect,
	st *state.AppState,
	m *state.ModalState,
	pal config.Palette,
) (int, int, bool, ModalGeometry) {
	title := "New Worktree"
	if m.WorktreeRepoName != "" {
		title += " · " + state.MaskTargetIP(m.WorktreeRepoName)
	}
	if m.WorktreeMachine != "" {
		_, comp := st.MachineLabels(m.WorktreeMachine)
		title += " @" + comp
	}
	box := centeredRect(full, 78, 18)
	footer := modalFooter(box.W, "enter create  tab switch field  ←→/space layout  esc cancel", "enter create · tab · esc")
	inner, mg := drawBox(screen, box, title, footer, pal)
	if inner.Empty() {
		return 0, 0, false, mg
	}
	bg := modalBodyBg(pal)
	fieldBg := m3SurfaceBg(pal, pal.Surface0, pal.SurfaceHighest)
	focusBg := m3SurfaceBg(pal, pal.SelectionBg, pal.SurfaceHigh)

	curX, curY, showCur := 0, 0, false
	y := inner.Y

	// Field 0: Branch name.
	if y < inner.Y+inner.H {
		lblCol := pal.Subtext0
		if m.WorktreeFocusField == 0 {
			lblCol = pal.Focus
		}
		drawText(screen, inner.X, y, inner.W, "Branch name (new or existing):", tcell.StyleDefault.Background(bg).Foreground(lblCol).Bold(m.WorktreeFocusField == 0))
		y++
	}
	if y < inner.Y+inner.H {
		fbg := fieldBg
		if m.WorktreeFocusField == 0 {
			fbg = focusBg
		}
		rect := layout.Rect{X: inner.X, Y: y, W: inner.W, H: 1}
		fillRect(screen, rect, ' ', tcell.StyleDefault.Background(fbg))
		mg.Buttons = append(mg.Buttons, ModalButtonHit{ID: "wt:field_branch", Rect: rect})
		if m.WorktreeFocusField == 0 {
			putActiveBar(screen, inner.X, y, pal.Focus)
		}
		textAvail := maxInt(1, inner.W-3)
		if m.Query != "" {
			shown := tailToWidth(m.Query, textAvail)
			drawText(screen, inner.X+2, y, textAvail, shown, tcell.StyleDefault.Background(fbg).Foreground(pal.Text))
			if m.WorktreeFocusField == 0 {
				curX = minInt(inner.X+2+runewidth.StringWidth(shown), inner.X+inner.W-1)
				curY = y
				showCur = true
			}
		} else {
			drawText(screen, inner.X+2, y, textAvail, "feat/my-branch", tcell.StyleDefault.Background(fbg).Foreground(pal.Overlay0))
			if m.WorktreeFocusField == 0 {
				curX = inner.X + 2
				curY = y
				showCur = true
			}
		}
		y += 2
	}

	// Field 1: Base ref (optional).
	if y < inner.Y+inner.H {
		lblCol := pal.Subtext0
		if m.WorktreeFocusField == 1 {
			lblCol = pal.Focus
		}
		drawText(screen, inner.X, y, inner.W, "Base branch / ref (blank = HEAD):", tcell.StyleDefault.Background(bg).Foreground(lblCol).Bold(m.WorktreeFocusField == 1))
		y++
	}
	if y < inner.Y+inner.H {
		fbg := fieldBg
		if m.WorktreeFocusField == 1 {
			fbg = focusBg
		}
		rect := layout.Rect{X: inner.X, Y: y, W: inner.W, H: 1}
		fillRect(screen, rect, ' ', tcell.StyleDefault.Background(fbg))
		mg.Buttons = append(mg.Buttons, ModalButtonHit{ID: "wt:field_base", Rect: rect})
		if m.WorktreeFocusField == 1 {
			putActiveBar(screen, inner.X, y, pal.Focus)
		}
		textAvail := maxInt(1, inner.W-3)
		if m.WorktreeBase != "" {
			shown := tailToWidth(m.WorktreeBase, textAvail)
			drawText(screen, inner.X+2, y, textAvail, shown, tcell.StyleDefault.Background(fbg).Foreground(pal.Text))
			if m.WorktreeFocusField == 1 {
				curX = minInt(inner.X+2+runewidth.StringWidth(shown), inner.X+inner.W-1)
				curY = y
				showCur = true
			}
		} else {
			drawText(screen, inner.X+2, y, textAvail, "HEAD", tcell.StyleDefault.Background(fbg).Foreground(pal.Overlay0))
			if m.WorktreeFocusField == 1 {
				curX = inner.X + 2
				curY = y
				showCur = true
			}
		}
		y += 2
	}

	// Field 2: Location toggle [Sibling] / [Dedicated].
	if y < inner.Y+inner.H {
		lblCol := pal.Subtext0
		if m.WorktreeFocusField == 2 {
			lblCol = pal.Focus
		}
		col := inner.X
		lbl := "Location: "
		drawText(screen, col, y, runewidth.StringWidth(lbl), lbl, tcell.StyleDefault.Background(bg).Foreground(lblCol).Bold(m.WorktreeFocusField == 2))
		col += runewidth.StringWidth(lbl)

		sibTone := ChipIdle
		dedTone := ChipIdle
		if m.WorktreeLayout == config.WorktreeLayoutDedicated {
			dedTone = ChipActive
		} else {
			sibTone = ChipActive
		}
		sibLbl := "○ Sibling"
		dedLbl := "○ Dedicated (XDG)"
		if sibTone == ChipActive {
			sibLbl = "● Sibling"
		} else {
			dedLbl = "● Dedicated (XDG)"
		}
		maxX := inner.X + inner.W
		col += drawModalHotkeyChip(screen, col, y, maxX, HotkeyChip{Label: sibLbl, HotkeyIdx: -1, Tone: sibTone}, pal, "wt:layout_sibling", &mg)
		col++
		col += drawModalHotkeyChip(screen, col, y, maxX, HotkeyChip{Label: dedLbl, HotkeyIdx: -1, Tone: dedTone}, pal, "wt:layout_dedicated", &mg)
		if m.WorktreeLayoutSource != "" && m.WorktreeLayoutSource != "manual" && col+4 < maxX {
			src := " (" + m.WorktreeLayoutSource + ")"
			drawText(screen, col, y, maxX-col, src, tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		}
		y += 2
	}

	// Live destination path preview.
	if y < inner.Y+inner.H-2 {
		sampleBranch := strings.TrimSpace(m.Query)
		if sampleBranch == "" {
			sampleBranch = "branch"
		}
		meta := workspace.WorktreeRepoMeta{
			RepoRoot: m.WorktreeRepoRoot,
			MainRoot: m.WorktreeMainRoot,
			RepoName: m.WorktreeRepoName,
		}
		dest, _, warn, perr := workspace.ResolveWorktreePath(
			meta, m.WorktreeMachine, sampleBranch, m.WorktreeLayout, m.WorktreeBaseDir, "", m.WorktreeDataHome, m.WorktreeBaseFromProj,
		)
		if perr == nil && dest != "" {
			drawText(screen, inner.X, y, inner.W, "Path: "+state.MaskTargetIP(dest), tcell.StyleDefault.Background(bg).Foreground(pal.Overlay1))
			y++
		}
		if warn != "" && y < inner.Y+inner.H-2 {
			drawText(screen, inner.X, y, inner.W, "Note: "+state.MaskTargetIP(warn), tcell.StyleDefault.Background(bg).Foreground(pal.Yellow))
			y++
		}
	}

	// Error line if validation failed.
	if m.WorktreeError != "" && y < inner.Y+inner.H-1 {
		drawText(screen, inner.X, y, inner.W, state.MaskTargetIP(m.WorktreeError), tcell.StyleDefault.Background(bg).Foreground(pal.Red).Bold(true))
	}

	// Bottom action buttons.
	if inner.H >= 4 {
		btnY := inner.Y + inner.H - 1
		createChip := modalChip(mg, HotkeyChip{Label: "Create & Open", HotkeyIdx: 0, Tone: ChipPrimary})
		cancelChip := modalChip(mg, HotkeyChip{Label: "Cancel", HotkeyIdx: 0, Tone: ChipIdle})
		bx := inner.X + inner.W - createChip.Width() - cancelChip.Width() - 2
		if bx < inner.X {
			bx = inner.X
		}
		bx += drawModalHotkeyChip(screen, bx, btnY, inner.X+inner.W, createChip, pal, "wt:create", &mg)
		bx += 2
		drawModalHotkeyChip(screen, bx, btnY, inner.X+inner.W, cancelChip, pal, "wt:cancel", &mg)
	}

	return curX, curY, showCur, mg
}
