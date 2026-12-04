package app

import (
	"context"
	"strings"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/control"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/ui"
)

type cliPromptResult struct {
	OK        bool
	Cancelled bool
	Value     string
	Index     int
}

func (a *App) resolveCLIPrompt(id uint64, res cliPromptResult) {
	if id == 0 || a.cliPromptWaiters == nil {
		return
	}
	ch, ok := a.cliPromptWaiters[id]
	if !ok {
		return
	}
	delete(a.cliPromptWaiters, id)
	select {
	case ch <- res:
	default:
	}
}

func (a *App) sweepOrphanedCLIPrompts() {
	if len(a.cliPromptWaiters) == 0 {
		return
	}
	var activeID uint64
	if a.state.Modal != nil {
		activeID = a.state.Modal.PromptID
	}
	for id := range a.cliPromptWaiters {
		if id != activeID {
			a.resolveCLIPrompt(id, cliPromptResult{Cancelled: true})
		}
	}
}

func (a *App) handlePickerModalKey(m *state.ModalState, ev *tcell.EventKey) {
	matches := ui.FilterPickerItems(m.PickerItems, m.Query)
	switch ev.Key() {
	case tcell.KeyEscape:
		a.state.Modal = nil
		a.resolveCLIPrompt(m.PromptID, cliPromptResult{Cancelled: true})
	case tcell.KeyEnter:
		if len(matches) == 0 {
			return
		}
		sel := m.Selected
		if sel < 0 {
			sel = 0
		}
		if sel >= len(matches) {
			sel = len(matches) - 1
		}
		chosen := matches[sel]
		a.state.Modal = nil
		a.resolveCLIPrompt(m.PromptID, cliPromptResult{OK: true, Value: chosen.Label, Index: chosen.OrigIndex})
	case tcell.KeyUp, tcell.KeyCtrlP:
		if len(matches) > 0 {
			m.Selected = (m.Selected - 1 + len(matches)) % len(matches)
		}
	case tcell.KeyDown, tcell.KeyCtrlN:
		if len(matches) > 0 {
			m.Selected = (m.Selected + 1) % len(matches)
		}
	case tcell.KeyBackspace, tcell.KeyBackspace2:
		runes := []rune(m.Query)
		if len(runes) > 0 {
			m.Query = string(runes[:len(runes)-1])
			m.Selected = 0
			m.Scroll = 0
		}
	case tcell.KeyCtrlU:
		m.Query = ""
		m.Selected = 0
		m.Scroll = 0
	case tcell.KeyRune:
		m.Query += string(ev.Rune())
		m.Selected = 0
		m.Scroll = 0
	}
}

func (a *App) handleInteractivePromptControlRequest(appCtx, reqCtx context.Context, req control.Request) control.Response {
	title := strings.TrimSpace(argString(req.Args, "title"))
	prompt := strings.TrimSpace(argString(req.Args, "prompt"))
	defVal := argString(req.Args, "default")
	var choices []string
	if req.Command == "ui.pick" {
		choices = argStringSlice(req.Args, "choices")
		if len(choices) == 0 {
			return control.Response{OK: false, Error: "ui.pick requires at least one choice in --choices"}
		}
		if title == "" {
			title = "Select Option"
		}
	} else {
		if title == "" {
			title = "Input"
		}
	}

	type openOutcome struct {
		id    uint64
		resCh chan cliPromptResult
		err   string
	}
	opened := make(chan openOutcome, 1)
	a.post(func() {
		if a.quit {
			opened <- openOutcome{err: "ship is shutting down"}
			return
		}
		if a.state.Modal != nil {
			opened <- openOutcome{err: "another modal is currently open in ship"}
			return
		}
		if a.cliPromptWaiters == nil {
			a.cliPromptWaiters = make(map[uint64]chan cliPromptResult)
		}
		a.cliPromptSeq++
		id := a.cliPromptSeq
		ch := make(chan cliPromptResult, 1)
		a.cliPromptWaiters[id] = ch
		if req.Command == "ui.pick" {
			a.state.Modal = &state.ModalState{
				Kind:        state.ModalPicker,
				Title:       title,
				Prompt:      prompt,
				PickerItems: append([]string(nil), choices...),
				PromptID:    id,
			}
		} else {
			a.state.Modal = &state.ModalState{
				Kind:        state.ModalInput,
				Title:       title,
				Prompt:      prompt,
				Query:       defVal,
				InputAction: state.InputCLIPrompt,
				PromptID:    id,
			}
		}
		a.markDirty()
		opened <- openOutcome{id: id, resCh: ch}
	})

	var out openOutcome
	select {
	case out = <-opened:
	case <-reqCtx.Done():
		return control.Response{OK: false, Error: "prompt timed out"}
	case <-appCtx.Done():
		return control.Response{OK: false, Error: "ship stopped"}
	}
	if out.err != "" {
		return control.Response{OK: false, Error: out.err}
	}

	select {
	case res := <-out.resCh:
		if res.Cancelled || !res.OK {
			return control.Response{
				OK:    false,
				Error: "cancelled",
				Data:  map[string]any{"cancelled": true},
			}
		}
		data := map[string]any{"value": res.Value}
		if req.Command == "ui.pick" {
			data["index"] = res.Index
		}
		return control.Response{OK: true, Data: data}
	case <-reqCtx.Done():
		a.post(func() {
			if a.state.Modal != nil && a.state.Modal.PromptID == out.id {
				a.state.Modal = nil
				a.markDirty()
			}
			delete(a.cliPromptWaiters, out.id)
		})
		return control.Response{OK: false, Error: "prompt timed out"}
	case <-appCtx.Done():
		return control.Response{OK: false, Error: "ship stopped"}
	}
}
