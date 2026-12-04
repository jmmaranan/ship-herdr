package ui

import (
	"fmt"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/programs"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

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
	extraRows := 4
	if len(m.SquadPanes) > 0 && m.LauncherMode != state.LauncherModel {
		extraRows += 2
	}
	box := centeredRect(full, 82, minInt(28, modalChromeH+extraRows+maxInt(1, len(m.LauncherItems))*modalRowPitch(full, len(m.LauncherItems))))
	footer := modalFooter(box.W, "1-9/enter launch  ^l model  ^a +squad  ^k task  ^v/^s split  esc close", "tap · ^l model · ^a squad · esc")
	switch m.LauncherMode {
	case state.LauncherModel:
		footer = modalFooter(box.W, "type model ID or tab cycle presets  enter apply  esc back", "type/tap preset · enter · esc")
	case state.LauncherTask:
		footer = modalFooter(box.W, "enter launch  ^v split-v  ^s split-h  ^l model  tab/esc back", "enter · ^v/^s · esc")
	default:
		if len(m.SquadPanes) > 0 {
			footer = modalFooter(box.W, "enter launch squad tab  ^a add pane  ^x pop  ^w save recipe  ^k task  esc close", "enter launch · ^a add · ^x pop")
		}
	}
	inner, mg := drawBox(screen, box, title, footer, pal)
	if inner.Empty() {
		return 0, 0, false, mg
	}
	bg := modalBodyBg(pal)

	items := m.LauncherItems
	sel := m.Selected
	if sel >= len(items) {
		sel = len(items) - 1
	}
	if sel < 0 {
		sel = 0
	}
	var selItem *state.LauncherItem
	if len(items) > 0 {
		it := items[sel]
		selItem = &it
	}

	// Top input line: model picker input, task prompt, or filter query.
	var promptPrefix, promptText string
	switch m.LauncherMode {
	case state.LauncherModel:
		agentName := m.Extra
		if agentName == "" && selItem != nil {
			agentName = selItem.Name
		}
		if agentName != "" && inner.W >= 46 {
			promptPrefix = " Model (" + agentName + ") › "
		} else {
			promptPrefix = " Model › "
		}
		promptText = m.ModelInput
	case state.LauncherTask:
		promptPrefix = " Task › "
		promptText = m.TaskPrompt
	default:
		promptPrefix = " / "
		promptText = m.Query
	}
	pw := runewidth.StringWidth(promptPrefix)
	drawText(screen, inner.X, inner.Y, pw, promptPrefix, tcell.StyleDefault.Background(bg).Foreground(pal.Accent).Bold(true))
	if promptText == "" {
		switch m.LauncherMode {
		case state.LauncherModel:
			drawText(screen, inner.X+pw, inner.Y, inner.W-pw-1, "type model ID or press Tab for presets (blank = default)…", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		case state.LauncherTask:
			drawText(screen, inner.X+pw, inner.Y, inner.W-pw-1, "optional initial prompt for "+m.Extra+"…", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		default:
			drawText(screen, inner.X+pw, inner.Y, inner.W-pw-1, "filter agents, templates, or press 1-9…", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		}
	} else {
		drawText(screen, inner.X+pw, inner.Y, inner.W-pw-1, promptText, tcell.StyleDefault.Background(bg).Foreground(pal.Text))
	}
	curX := inner.X + pw + runewidth.StringWidth(promptText)
	if curX >= inner.X+inner.W {
		curX = inner.X + inner.W - 1
	}

	// Control chips row: in LauncherModel show clickable model presets + Apply/Back;
	// otherwise show [Tab] [Split V] [Split H] [Task] [Model] [+Squad].
	ruleY := inner.Y + 1
	if inner.H >= 6 {
		chipY := inner.Y + 1
		if inner.H >= 10 {
			chipY = inner.Y + 2
		}
		ruleY = chipY + 1
		bx := inner.X
		maxX := inner.X + inner.W
		if m.LauncherMode == state.LauncherModel {
			defTone := ChipIdle
			if strings.TrimSpace(m.ModelInput) == "" {
				defTone = ChipPrimary
			}
			if w := drawModalHotkeyChip(screen, bx, chipY, maxX, HotkeyChip{Label: "default", HotkeyIdx: -1, Tone: defTone}, pal, "model:default", &mg); w > 0 {
				bx += w + 1
			}
			var presets []string
			if selItem != nil {
				presets = state.ModelsForLauncherItem(cfg, *selItem)
			}
			for pi, preset := range presets {
				pTone := ChipIdle
				if strings.EqualFold(strings.TrimSpace(m.ModelInput), preset) {
					pTone = ChipPrimary
				}
				w := drawModalHotkeyChip(screen, bx, chipY, maxX, HotkeyChip{Label: preset, HotkeyIdx: -1, Tone: pTone}, pal, fmt.Sprintf("model:preset:%d", pi), &mg)
				if w <= 0 {
					break
				}
				bx += w + 1
			}
			applyChip := modalChip(mg, HotkeyChip{KeyHint: "↵", Label: "Apply", HotkeyIdx: -1, Tone: ChipSuccess})
			backChip := modalChip(mg, HotkeyChip{KeyHint: "esc", Label: "Back", HotkeyIdx: -1, Tone: ChipIdle})
			rx := maxX
			if bw := backChip.Width(); rx-bw >= bx {
				rx -= bw
				drawModalHotkeyChip(screen, rx, chipY, maxX, backChip, pal, "model:cancel", &mg)
				rx--
			}
			if aw := applyChip.Width(); rx-aw >= bx {
				rx -= aw
				drawModalHotkeyChip(screen, rx, chipY, maxX, applyChip, pal, "model:apply", &mg)
			}
		} else {
			target := m.LaunchTarget
			if target == "" {
				target = "tab"
			}
			vLbl, hLbl := "Split V", "Split H"
			if inner.W < 46 {
				vLbl, hLbl = "V", "H"
			}
			drawTarget := func(keyHint, lbl, val string) {
				tone := ChipIdle
				if target == val && len(m.SquadPanes) == 0 {
					tone = ChipPrimary
				}
				if w := drawModalHotkeyChip(screen, bx, chipY, maxX, HotkeyChip{KeyHint: keyHint, Label: lbl, HotkeyIdx: -1, Tone: tone}, pal, "target:"+val, &mg); w > 0 {
					bx += w + 1
				}
			}
			drawTarget("^t", "Tab", "tab")
			drawTarget("^v", vLbl, "split-v")
			drawTarget("^s", hLbl, "split-h")
			taskLbl := "Task"
			taskTone := ChipWarn
			taskArmed := false
			if strings.TrimSpace(m.TaskPrompt) != "" {
				if len(m.SquadPanes) > 0 {
					for _, sp := range m.SquadPanes {
						if sp.Item.Kind != "agent" {
							continue
						}
						if m.TaskPromptTarget == "" || m.TaskPromptTarget == "squad" || m.TaskPromptTarget == sp.Item.Program.Key || m.TaskPromptTarget == sp.Item.Name {
							taskArmed = true
							break
						}
					}
				} else if m.TaskPromptTarget == "" || (selItem != nil && (m.TaskPromptTarget == selItem.Program.Key || m.TaskPromptTarget == selItem.Name)) {
					taskArmed = true
				}
			}
			if m.LauncherMode == state.LauncherTask {
				taskTone = ChipWarnFill
			} else if taskArmed {
				taskLbl = "Task✓"
				taskTone = ChipSecondary
			}
			if w := drawModalHotkeyChip(screen, bx, chipY, maxX, HotkeyChip{KeyHint: "^k", Label: taskLbl, HotkeyIdx: -1, Tone: taskTone}, pal, "prompt", &mg); w > 0 {
				bx += w + 1
			}
			if selItem == nil || selItem.Kind != "agent" || selItem.Program.ModelFlag != "" {
				modelLbl := "Model"
				modelTone := ChipIdle
				if selItem != nil && selItem.Kind == "agent" && m.LauncherModels != nil {
					if chosen := strings.TrimSpace(m.LauncherModels[selItem.Program.Key]); chosen != "" {
						modelLbl = truncateRunewidth(chosen, 12)
						modelTone = ChipSecondary
					}
				}
				if w := drawModalHotkeyChip(screen, bx, chipY, maxX, HotkeyChip{KeyHint: "^l", Label: modelLbl, HotkeyIdx: -1, Tone: modelTone}, pal, "model", &mg); w > 0 {
					bx += w + 1
				}
			}
			sqLbl := "+Squad"
			if inner.W < 52 {
				sqLbl = "+Sq"
			}
			sqTone := ChipIdle
			if len(m.SquadPanes) > 0 {
				sqLbl = fmt.Sprintf("+Squad(%d)", len(m.SquadPanes))
				if inner.W < 52 {
					sqLbl = fmt.Sprintf("+Sq(%d)", len(m.SquadPanes))
				}
				sqTone = ChipPrimaryTonal
			}
			drawModalHotkeyChip(screen, bx, chipY, maxX, HotkeyChip{KeyHint: "^a", Label: sqLbl, HotkeyIdx: -1, Tone: sqTone}, pal, "squad:add", &mg)
		}
	}

	// Squad Tray strip when one or more panes are queued for a Multi-Agent Squad tab.
	if len(m.SquadPanes) > 0 && m.LauncherMode != state.LauncherModel && ruleY+2 < inner.Y+inner.H {
		trayY := ruleY
		ruleY = trayY + 1
		trayBg := m3SurfaceBg(pal, pal.Surface0, pal.Surface)
		fillRect(screen, layout.Rect{X: inner.X, Y: trayY, W: inner.W, H: 1}, ' ', tcell.StyleDefault.Background(trayBg))
		rx := inner.X + inner.W
		saveChip := modalChip(mg, HotkeyChip{KeyHint: "^w", Label: "Save", HotkeyIdx: -1, Tone: ChipIdle})
		popChip := modalChip(mg, HotkeyChip{KeyHint: "^x", Label: "Pop", HotkeyIdx: -1, Tone: ChipIdle})
		goChip := modalChip(mg, HotkeyChip{KeyHint: "↵", Label: "Launch", HotkeyIdx: -1, Tone: ChipPrimary})
		if sw := saveChip.Width(); rx-sw >= inner.X+16 {
			rx -= sw
			drawModalHotkeyChip(screen, rx, trayY, inner.X+inner.W, saveChip, pal, "squad:save", &mg)
			rx--
		}
		if pw := popChip.Width(); rx-pw >= inner.X+16 {
			rx -= pw
			drawModalHotkeyChip(screen, rx, trayY, inner.X+inner.W, popChip, pal, "squad:pop", &mg)
			rx--
		}
		if gw := goChip.Width(); rx-gw >= inner.X+12 {
			rx -= gw
			drawModalHotkeyChip(screen, rx, trayY, inner.X+inner.W, goChip, pal, "squad:launch", &mg)
			rx--
		}
		var parts []string
		for i, sp := range m.SquadPanes {
			lbl := fmt.Sprintf("%d:%s", i+1, sp.Item.Name)
			if sp.Model != "" {
				lbl += "(" + sp.Model + ")"
			}
			parts = append(parts, lbl)
		}
		trayTxt := " Squad: " + strings.Join(parts, " · ")
		if avail := rx - inner.X; avail > 4 {
			drawText(screen, inner.X, trayY, avail, trayTxt, tcell.StyleDefault.Background(trayBg).Foreground(pal.Text).Bold(true))
		}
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

	if len(items) == 0 {
		drawText(screen, inner.X+2, listY, inner.W-4, "no matching agents or templates", tcell.StyleDefault.Background(bg).Foreground(pal.Overlay0))
		return curX, inner.Y, true, mg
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
		} else if it.Hotkey != 0 && m.LauncherMode == state.LauncherFilter && len(m.SquadPanes) == 0 && m.Query == "" {
			right = string(it.Hotkey)
		}
		rw := runewidth.StringWidth(right)

		// Name + optional armed [model] badge + description.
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
			colOff := nw
			if it.Kind == "agent" && m.LauncherModels != nil {
				if chosen := strings.TrimSpace(m.LauncherModels[it.Program.Key]); chosen != "" && colOff+3 < avail {
					mTag := "[" + chosen + "]"
					drawText(screen, x+colOff+1, textY, avail-colOff-1, mTag, tcell.StyleDefault.Background(rowBg).Foreground(pal.Accent).Bold(true))
					colOff += 1 + runewidth.StringWidth(mTag)
				}
			}
			if (it.Installed || it.Error != "") && it.Description != "" && colOff+2 < avail {
				descCol := pal.Overlay1
				if it.Error != "" {
					descCol = pal.Red
				}
				drawText(screen, x+colOff+2, textY, avail-colOff-2, it.Description, tcell.StyleDefault.Background(rowBg).Foreground(descCol))
			}
		}
		if rw > 0 && maxX-rw >= x {
			drawText(screen, maxX-rw, textY, rw, right, tcell.StyleDefault.Background(rowBg).Foreground(rightCol))
		}
	}
	return curX, inner.Y, true, mg
}
