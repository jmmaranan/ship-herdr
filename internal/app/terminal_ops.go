package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/layout"
	"github.com/jmmaranan/ship-herdr/internal/programs"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/ui"
	"github.com/jmmaranan/ship-herdr/internal/vt"
)

func (a *App) isTerminalVisible(addr string) bool {
	if addr == "" {
		return false
	}
	tab := a.state.CurrentTab()
	if tab == nil {
		return false
	}
	for _, pr := range a.geom.Panes {
		if p := tab.Panes[pr.ID]; p != nil && p.TerminalAddr == addr {
			return true
		}
	}
	return false
}

// syncSeenLabels writes `herdr.seen=<turn>` for visible agent terminals (once per turn while
// continuously visible, only raising it or populating when missing) per herdr-app/docs/labels.md.
func (a *App) syncSeenLabels() {
	c := a.currentClient()
	if c == nil || !a.state.CoreConnected || !a.windowFocused {
		return
	}
	tab := a.state.CurrentTab()
	looking := make(map[string]bool)
	if tab != nil {
		for _, pr := range a.geom.Panes {
			if p := tab.Panes[pr.ID]; p != nil && !p.IsWidget() && p.TerminalAddr != "" {
				looking[p.TerminalAddr] = true
			}
		}
	}
	for addr := range a.lookedTurn {
		if !looking[addr] {
			delete(a.lookedTurn, addr)
		}
	}
	for addr := range looking {
		t := a.state.Terminals[addr]
		if t == nil || !t.IsLive() {
			continue
		}
		if t.Status == nil && !t.Reported && t.Turn == 0 {
			continue
		}
		turn := t.Turn
		if prevLooked, ok := a.lookedTurn[addr]; ok && prevLooked == turn {
			continue
		}
		a.lookedTurn[addr] = turn

		labelSeen, hasLabel := state.ParseSeenTurn(t)
		knownSeen := labelSeen
		if w, ok := a.writtenSeen[addr]; ok && (!hasLabel || w > knownSeen) {
			knownSeen = w
			hasLabel = true
		}
		if hasLabel && knownSeen >= turn {
			continue
		}

		// Optimistically update local label & cache so UI transitions immediately.
		a.writtenSeen[addr] = turn
		if t.Labels == nil {
			t.Labels = make(map[string]string)
		}
		turnStr := strconv.FormatUint(turn, 10)
		t.Labels["herdr.seen"] = turnStr
		a.state.MarkTerminalNotificationsRead(addr)
		if _, pane, found := a.state.FindPaneByTerminal(addr); found && pane != nil && pane.SeenSeq < pane.LastStatusChangeSeq {
			pane.SeenSeq = pane.LastStatusChangeSeq
		}
		a.markDirty()

		addrCopy := addr
		go func() {
			lctx, cancel := context.WithTimeout(a.bgCtx(), 3*time.Second)
			defer cancel()
			if err := c.LabelTerminal(lctx, addrCopy, map[string]string{"herdr.seen": turnStr}); err != nil {
				a.post(func() {
					if a.writtenSeen[addrCopy] == turn {
						delete(a.writtenSeen, addrCopy)
						delete(a.lookedTurn, addrCopy)
					}
				})
			}
		}()
	}
}

// syncWhereLabels maintains the `where` label ("<space> / <tab>") on every mounted terminal
// and its descendant sub-agents, writing only when the value actually changes.
func (a *App) syncWhereLabels() {
	c := a.currentClient()
	if c == nil || !a.state.CoreConnected {
		return
	}
	want := make(map[string]string)
	for _, ws := range a.state.Workspaces {
		for ti, tab := range ws.Tabs {
			place := state.WhereLabelForTab(ws, ti)
			for _, pane := range tab.Panes {
				if pane != nil && !pane.IsWidget() && pane.TerminalAddr != "" {
					want[pane.TerminalAddr] = place
				}
			}
		}
	}
	// Sub-agents inherit their mounted parent's `where` label.
	for addr, t := range a.state.Terminals {
		if t == nil || !t.IsLive() {
			continue
		}
		if _, ok := want[addr]; ok {
			continue
		}
		cur := addr
		for hop := 0; hop < 32; hop++ {
			rec := a.state.Terminals[cur]
			if rec == nil || rec.Parent == nil || *rec.Parent == "" || *rec.Parent == cur {
				break
			}
			if place, ok := want[*rec.Parent]; ok {
				want[addr] = place
				break
			}
			cur = *rec.Parent
		}
	}
	for addr := range a.writtenWhere {
		if t := a.state.Terminals[addr]; t == nil || !t.IsLive() {
			delete(a.writtenWhere, addr)
		}
	}
	for addr, place := range want {
		t := a.state.Terminals[addr]
		if t == nil || !t.IsLive() {
			continue
		}
		if a.writtenWhere[addr] == place {
			continue
		}
		if t.Labels != nil && t.Labels["where"] == place {
			a.writtenWhere[addr] = place
			continue
		}
		a.writtenWhere[addr] = place
		addrCopy, placeCopy := addr, place
		go func() {
			lctx, cancel := context.WithTimeout(a.bgCtx(), 3*time.Second)
			defer cancel()
			if err := c.LabelTerminal(lctx, addrCopy, map[string]string{"where": placeCopy}); err != nil {
				a.post(func() {
					if a.writtenWhere[addrCopy] == placeCopy {
						delete(a.writtenWhere, addrCopy)
					}
				})
			}
		}()
	}
}

// tryAdoptTerminal adopts live terminals labeled with `herdr.space` without stealing focus.
func (a *App) tryAdoptTerminal(ctx context.Context, t *hc.Terminal) {
	if t == nil || !t.IsLive() || a.closingAddrs[t.Address] || a.detachingAddrs[t.Address] > 0 {
		return
	}
	adopted, wsIdx, tabIdx, _ := a.state.AdoptLiveTerminal(t, a.herdrAppDocs)
	if !adopted {
		return
	}
	if a.cfg.KeepTerminals && !t.Keep {
		if c := a.currentClient(); c != nil {
			addrCopy := t.Address
			go func() {
				kctx, cancel := context.WithTimeout(a.bgCtx(), 3*time.Second)
				defer cancel()
				_ = c.KeepTerminal(kctx, addrCopy, true)
			}()
		}
	}
	// Only re-attach/recompute panes if the adopted terminal landed in the currently active tab.
	if wsIdx == a.state.ActiveWorkspace {
		if ws := a.state.CurrentWorkspace(); ws != nil && tabIdx == ws.ActiveTab {
			a.recomputeAndSync(ctx)
		}
	}
	a.syncWhereLabels()
}

// togglePinFocusedAgent toggles the shared `herdr.pinned` label on the focused pane's terminal
// (or the highlighted HERD agent when invoked from HERD navigation).
func (a *App) togglePinFocusedAgent(fromHerd bool) {
	addr := ""
	if fromHerd {
		if e, ok := a.selectedHerdAgent(); ok {
			addr = e.TerminalAddr
		}
	}
	if addr == "" {
		if _, _, pane := a.state.FocusedPane(); pane != nil {
			addr = pane.TerminalAddr
		}
	}
	a.togglePinTerminal(addr)
}

// togglePinTerminal toggles the shared `herdr.pinned` label on terminal addr.
func (a *App) togglePinTerminal(addr string) {
	if addr == "" {
		return
	}
	t := a.state.Terminals[addr]
	if t == nil {
		return
	}
	c := a.currentClient()
	if c == nil || !a.state.CoreConnected {
		a.state.SetToast("Not connected to herdr-core", true, 2*time.Second)
		return
	}
	nextPinned := !state.IsTerminalPinned(t)
	val := ""
	if nextPinned {
		val = "1"
	}
	if t.Labels == nil {
		t.Labels = make(map[string]string)
	}
	if nextPinned {
		t.Labels["herdr.pinned"] = "1"
		a.state.SetToast("Pinned "+t.DisplayName(), false, 2*time.Second)
	} else {
		delete(t.Labels, "herdr.pinned")
		a.state.SetToast("Unpinned "+t.DisplayName(), false, 2*time.Second)
	}
	addrCopy := addr
	go func() {
		lctx, cancel := context.WithTimeout(a.bgCtx(), 3*time.Second)
		defer cancel()
		if err := c.LabelTerminal(lctx, addrCopy, map[string]string{"herdr.pinned": val}); err != nil {
			a.post(func() {
				a.reportRuntimeError("hc", "pin failed: "+err.Error(), err, 3*time.Second)
				a.markDirty()
			})
		}
	}()
}

// isTerminalCurrentlyUnread reports whether addr currently presents an unread / unseen state
// via `herdr.seen < turn`, local pane status sequence, or unread notifications.
func (a *App) isTerminalCurrentlyUnread(addr string) bool {
	if addr == "" {
		return false
	}
	t := a.state.Terminals[addr]
	_, pane, _ := a.state.FindPaneByTerminal(addr)
	if _, _, _, _, unseen := state.EffectiveTerminalStatus(t, pane); unseen {
		return true
	}
	if seenTurn, ok := state.ParseSeenTurn(t); ok && t != nil && t.Turn > seenTurn {
		return true
	}
	return a.state.HasUnreadNotification(addr)
}

// applyTerminalReadUnread applies a "toggle", "unread", or "read" state transition to addr.
// When syncRPC is true, the `herdr.seen` label write executes synchronously and returns any RPC error.
func (a *App) applyTerminalReadUnread(addr, mode string, syncRPC bool) (finalUnread bool, msg string, err error) {
	t := a.state.Terminals[addr]
	if t == nil {
		return false, "", fmt.Errorf("terminal %q not found", addr)
	}
	c := a.currentClient()
	if c == nil || !a.state.CoreConnected {
		return false, "", errors.New("not connected to herdr-core")
	}
	_, pane, _ := a.state.FindPaneByTerminal(addr)

	currentlyUnread := a.isTerminalCurrentlyUnread(addr)
	var wantUnread bool
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", "toggle":
		wantUnread = !currentlyUnread
	case "unread", "on", "true", "1":
		wantUnread = true
	case "read", "off", "false", "0":
		wantUnread = false
	default:
		return false, "", fmt.Errorf("invalid mode %q (want toggle|unread|read)", mode)
	}

	if !wantUnread {
		// Mark read: raise `herdr.seen` to t.Turn, clear local pane unseen seq & alert inbox notifications.
		wantSeen := t.Turn
		seenStr := strconv.FormatUint(wantSeen, 10)
		a.lookedTurn[addr] = t.Turn
		a.writtenSeen[addr] = wantSeen
		if t.Labels == nil {
			t.Labels = make(map[string]string)
		}
		t.Labels["herdr.seen"] = seenStr
		if pane != nil {
			pane.SeenSeq = pane.LastStatusChangeSeq
		}
		a.state.MarkTerminalNotificationsRead(addr)
		toastMsg := "Marked " + t.DisplayName() + " read"

		if syncRPC {
			lctx, cancel := context.WithTimeout(a.bgCtx(), 3*time.Second)
			defer cancel()
			if lerr := c.LabelTerminal(lctx, addr, map[string]string{"herdr.seen": seenStr}); lerr != nil {
				return false, "", lerr
			}
			return false, toastMsg, nil
		}
		addrCopy := addr
		go func() {
			lctx, cancel := context.WithTimeout(a.bgCtx(), 3*time.Second)
			defer cancel()
			if lerr := c.LabelTerminal(lctx, addrCopy, map[string]string{"herdr.seen": seenStr}); lerr != nil {
				a.post(func() {
					a.reportRuntimeError("hc", "mark read failed: "+lerr.Error(), lerr, 3*time.Second)
					a.markDirty()
				})
			}
		}()
		return false, toastMsg, nil
	}

	// Mark unread: lower `herdr.seen` to `turn - 1` (per herdr-app/docs/labels.md) so both ship and
	// herdr-app reflect unread state. For turn 0 blocked/error/done terminals, fall back to local seq.
	if t.Turn == 0 {
		if pane != nil && t.Status != nil && (t.Status.State == "blocked" || t.Status.State == "error" || t.Status.State == "done") {
			pane.LastStatusChangeSeq = a.state.NextStatusSeq()
			if pane.SeenSeq >= pane.LastStatusChangeSeq {
				pane.SeenSeq = 0
			}
			a.state.EnsureUnreadNotification(addr)
			return true, "Marked " + t.DisplayName() + " unread", nil
		}
		return false, "", errors.New("nothing finished yet (turn 0)")
	}

	wantSeen := t.Turn - 1
	seenStr := strconv.FormatUint(wantSeen, 10)
	// Keep lookedTurn pinned to t.Turn so syncSeenLabels does not immediately undo mark-unread
	// while the pane stays visible.
	a.lookedTurn[addr] = t.Turn
	a.writtenSeen[addr] = wantSeen
	if t.Labels == nil {
		t.Labels = make(map[string]string)
	}
	t.Labels["herdr.seen"] = seenStr
	if pane != nil && t.Status != nil && (t.Status.State == "blocked" || t.Status.State == "error") {
		pane.LastStatusChangeSeq = a.state.NextStatusSeq()
		if pane.SeenSeq >= pane.LastStatusChangeSeq {
			pane.SeenSeq = 0
		}
	}
	a.state.EnsureUnreadNotification(addr)
	toastMsg := "Marked " + t.DisplayName() + " unread"

	if syncRPC {
		lctx, cancel := context.WithTimeout(a.bgCtx(), 3*time.Second)
		defer cancel()
		if lerr := c.LabelTerminal(lctx, addr, map[string]string{"herdr.seen": seenStr}); lerr != nil {
			return false, "", lerr
		}
		return true, toastMsg, nil
	}
	addrCopy := addr
	go func() {
		lctx, cancel := context.WithTimeout(a.bgCtx(), 3*time.Second)
		defer cancel()
		if lerr := c.LabelTerminal(lctx, addrCopy, map[string]string{"herdr.seen": seenStr}); lerr != nil {
			a.post(func() {
				a.reportRuntimeError("hc", "mark unread failed: "+lerr.Error(), lerr, 3*time.Second)
				a.markDirty()
			})
		}
	}()
	return true, toastMsg, nil
}

// renameAgent sets (or clears when empty) a custom agent/terminal name via the `ship.name`
// herdr-core label (since herdr-core has no terminal.rename RPC) and syncs any mounted pane's
// CustomName so HERD, pane headers, auto-named tabs, Board, and restarts stay in sync.
func (a *App) renameAgent(addr, name string, syncRPC bool) error {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return errors.New("no target agent")
	}
	t := a.state.Terminals[addr]
	if t == nil {
		return fmt.Errorf("terminal %q not found", addr)
	}
	trimmed := strings.TrimSpace(name)
	if t.Labels == nil {
		t.Labels = make(map[string]string)
	}
	if trimmed == "" {
		delete(t.Labels, "ship.name")
	} else {
		t.Labels["ship.name"] = trimmed
	}
	if _, pane, ok := a.state.FindPaneByTerminal(addr); ok && pane != nil {
		pane.CustomName = trimmed
		a.state.StateDirty = true
	}

	c := a.currentClient()
	if c == nil || !a.state.CoreConnected {
		if syncRPC {
			return errors.New("not connected to herdr-core")
		}
		return nil
	}
	if syncRPC {
		lctx, cancel := context.WithTimeout(a.bgCtx(), 3*time.Second)
		defer cancel()
		return c.LabelTerminal(lctx, addr, map[string]string{"ship.name": trimmed})
	}
	addrCopy, valCopy := addr, trimmed
	go func() {
		lctx, cancel := context.WithTimeout(a.bgCtx(), 3*time.Second)
		defer cancel()
		if err := c.LabelTerminal(lctx, addrCopy, map[string]string{"ship.name": valCopy}); err != nil {
			a.post(func() {
				a.reportRuntimeError("hc", "rename agent failed: "+err.Error(), err, 3*time.Second)
				a.markDirty()
			})
		}
	}()
	return nil
}

// openRenameAgentModal opens the Rename Agent prompt targeting the highlighted HERD agent (when
// fromHerd is true) or the focused terminal pane.
func (a *App) openRenameAgentModal(fromHerd bool) {
	addr := ""
	if fromHerd {
		if e, ok := a.selectedHerdAgent(); ok {
			addr = e.TerminalAddr
		}
	}
	if addr == "" {
		if _, _, pane := a.state.FocusedPane(); pane != nil {
			addr = pane.TerminalAddr
		}
	}
	if addr == "" {
		return
	}
	t := a.state.Terminals[addr]
	_, pane, _ := a.state.FindPaneByTerminal(addr)
	cur := state.TerminalCustomName(t, pane)
	a.state.Modal = &state.ModalState{
		Kind:        state.ModalInput,
		Title:       "Rename Agent (" + addr + ")",
		Prompt:      "Agent name (saved via ship.name label; empty resets to auto):",
		Query:       cur,
		InputAction: state.InputRenameAgent,
		TargetAddr:  addr,
	}
}

// toggleFocusedReadUnread toggles unread/read state for the highlighted HERD agent (when fromHerd)
// or the focused terminal pane.
func (a *App) toggleFocusedReadUnread(fromHerd bool) {
	addr := ""
	if fromHerd {
		if e, ok := a.selectedHerdAgent(); ok {
			addr = e.TerminalAddr
		}
	}
	if addr == "" {
		if _, _, pane := a.state.FocusedPane(); pane != nil {
			addr = pane.TerminalAddr
		}
	}
	if addr == "" {
		return
	}
	_, msg, err := a.applyTerminalReadUnread(addr, "toggle", false)
	if err != nil {
		isErr := !strings.Contains(err.Error(), "turn 0")
		a.state.SetToast(err.Error(), isErr, 2*time.Second)
		return
	}
	if msg != "" {
		a.state.SetToast(msg, false, 2*time.Second)
	}
}

func (a *App) closePaneByLocation(ctx context.Context, loc state.PaneLocation, paneID layout.PaneID) {
	if loc.WorkspaceIdx < 0 || loc.WorkspaceIdx >= len(a.state.Workspaces) {
		return
	}
	ws := a.state.Workspaces[loc.WorkspaceIdx]
	if loc.TabIdx < 0 || loc.TabIdx >= len(ws.Tabs) {
		return
	}
	tab := ws.Tabs[loc.TabIdx]
	a.disposePaneRuntime(paneID)
	if tab.Layout.PaneCount() > 1 {
		tab.Layout.ClosePane(paneID)
		delete(tab.Panes, paneID)
		tab.Zoomed = false
	} else {
		a.state.CloseTab(loc.WorkspaceIdx, loc.TabIdx)
	}
	a.state.StateDirty = true
	a.recomputeAndSync(ctx)
}

func (a *App) disposePaneRuntime(paneID layout.PaneID) {
	a.paneCache.Drop(paneID)
	a.runtimesMu.Lock()
	rt := a.runtimes[paneID]
	delete(a.runtimes, paneID)
	a.runtimesMu.Unlock()
	if rt != nil {
		if rt.stream != nil {
			_ = rt.stream.Close()
		}
		if rt.vt != nil {
			_ = rt.vt.Close()
		}
	}
}

func (a *App) persistDoc(ctx context.Context, c *hc.Client, doc state.PersistedDoc, version uint64) {
	newVer, err := a.persistDocSnapshot(ctx, c, doc, version)
	a.post(func() {
		a.persistInFlight = false
		if err == nil {
			a.state.DocVersion = newVer
		} else {
			// Retain dirty state so the next persist tick retries after transient failures.
			a.state.StateDirty = true
		}
	})
}

// persistDocSync saves layout state directly from the UI loop goroutine (used during clean detach
// after the event loop has exited so a.post cannot deadlock).
func (a *App) persistDocSync(ctx context.Context) {
	c := a.currentClient()
	if c == nil {
		return
	}
	doc := a.state.ExportDoc()
	if newVer, err := a.persistDocSnapshot(ctx, c, doc, a.state.DocVersion); err == nil {
		a.state.DocVersion = newVer
		a.state.StateDirty = false
	}
}

func (a *App) persistDocSnapshot(ctx context.Context, c *hc.Client, doc state.PersistedDoc, version uint64) (uint64, error) {
	docName := state.EffectiveDocName()
	newVer, err := c.DocSet(ctx, docName, doc, version, "")
	if err != nil {
		// Retry once on optimistic concurrency conflict.
		var rpcErr *hc.RPCError
		if errors.As(err, &rpcErr) && rpcErr.Data.Kind == "conflict" {
			if cur, gerr := c.DocGet(ctx, docName, ""); gerr == nil {
				if nv, serr := c.DocSet(ctx, docName, doc, cur.Version, ""); serr == nil {
					return nv, nil
				}
			}
		}
		return 0, err
	}
	return newVer, nil
}

// Spawn helpers wired to herdr-core

func (a *App) spawnTerminalFor(ctx context.Context, cwd, machine, spaceID, tabID string, argv []string, line string, cols, rows int) (hc.Terminal, error) {
	c := a.currentClient()
	if c == nil {
		return hc.Terminal{}, errors.New("not connected to herdr-core")
	}
	if cols < 1 {
		cols = 80
	}
	if rows < 1 {
		rows = 24
	}
	labels := map[string]string{"herdr.seen": "0"}
	if localSp := state.LocalLabelID(spaceID, machine); localSp != "" {
		labels["herdr.space"] = localSp
	}
	if localTb := state.LocalLabelID(tabID, machine); localTb != "" {
		labels["herdr.tab"] = localTb
	}
	params := hc.RunParams{
		Argv:   argv,
		Line:   line,
		Cwd:    cwd,
		On:     machine,
		Keep:   a.cfg.KeepTerminals,
		Labels: labels,
		Size:   &hc.InitialSize{Cols: uint16(cols), Rows: uint16(rows)},
	}
	if disp := a.currentDisplayFacts(); !displayEmpty(disp) {
		params.Display = &disp
	}
	t, err := c.RunTerminal(ctx, params)
	if err != nil {
		return hc.Terminal{}, err
	}
	a.state.Terminals[t.Address] = &t
	return t, nil
}

func (a *App) createWorkspace(ctx context.Context, path, machine string) {
	cwd := strings.TrimSpace(path)
	if cwd == "" && machine == "" {
		cwd = a.opts.InitialCwd
	}
	if machine == "" && strings.HasPrefix(cwd, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			cwd = filepath.Join(home, cwd[2:])
		}
	}
	w, h := a.screen.Size()
	cols, rows := a.defaultPaneSize(w, h)
	spaceID := a.state.NewSharedSpaceID(machine)
	tabID := a.state.NewSharedTabID(machine)
	t, err := a.spawnTerminalFor(ctx, cwd, machine, spaceID, tabID, nil, "", cols, rows)
	if err != nil {
		a.reportRuntimeError("spawn", "new workspace failed: "+state.MaskTargetIP(err.Error()), err, 4*time.Second)
		return
	}
	name := filepath.Base(cwd)
	if name == "" || name == "." || name == "/" {
		if machine != "" {
			name = state.MaskTargetIP(machine)
		} else {
			name = "workspace"
		}
	}
	ws, tab, _ := a.state.AddWorkspace(name, cwd, machine, t.Address)
	if ws != nil {
		ws.SourceSpaceID = spaceID
	}
	if tab != nil {
		tab.SourceTabID = tabID
	}
	a.recomputeAndSync(ctx)
	a.syncWhereLabels()
}

func (a *App) createTab(ctx context.Context) {
	a.createTabWithArgv(ctx, nil, "")
}

func (a *App) createTabWithArgv(ctx context.Context, argv []string, line string) {
	ws := a.state.CurrentWorkspace()
	if ws == nil {
		a.createWorkspace(ctx, a.opts.InitialCwd, "")
		return
	}
	if ws.SourceSpaceID == "" {
		ws.SourceSpaceID = a.state.NewSharedSpaceID(ws.Machine)
	}
	tabID := a.state.NewSharedTabID(ws.Machine)
	w, h := a.screen.Size()
	cols, rows := a.defaultPaneSize(w, h)
	t, err := a.spawnTerminalFor(ctx, ws.Cwd, ws.Machine, ws.SourceSpaceID, tabID, argv, line, cols, rows)
	if err != nil {
		a.reportRuntimeError("spawn", "new tab failed: "+err.Error(), err, 4*time.Second)
		return
	}
	tab, _ := a.state.AddTab(a.state.ActiveWorkspace, "", t.Address)
	if tab != nil {
		tab.SourceTabID = tabID
	}
	a.recomputeAndSync(ctx)
	a.syncWhereLabels()
}

func (a *App) emitHostAlert(addr, title, body string) {
	if a.cfg.Notifications == "off" && !a.cfg.BellOnAlert {
		return
	}
	now := time.Now()
	if last, ok := a.lastAlertAt[addr]; ok && now.Sub(last) < 2*time.Second {
		return
	}
	a.lastAlertAt[addr] = now
	fn := a.alertFn
	if fn == nil {
		fn = ui.SendHostAlert
	}
	mode := a.cfg.Notifications
	bell := a.cfg.BellOnAlert
	screen := a.screen
	go fn(mode, bell, screen, title, body)
}

func (a *App) installedAgentsForCurrentWorkspace() map[string]bool {
	machine := ""
	if ws := a.state.CurrentWorkspace(); ws != nil {
		machine = ws.Machine
	}
	if m, ok := a.installedAgents[machine]; ok {
		return m
	}
	if machine == "" {
		found := programs.DetectLocalInstalled(programs.StartableAgents())
		a.installedAgents[""] = found
		return found
	}
	return nil
}

func (a *App) handleFirstMessageOutcome(t *hc.Terminal, name, task string) {
	if t == nil || t.FirstMessage == nil {
		return
	}
	if name == "" {
		name = t.DisplayName()
	}
	if !t.FirstMessage.Sent {
		reason := "agent not ready"
		if t.FirstMessage.Reason != nil && strings.TrimSpace(*t.FirstMessage.Reason) != "" {
			reason = strings.TrimSpace(*t.FirstMessage.Reason)
		}
		if task != "" {
			if a.failedFirstTasks == nil {
				a.failedFirstTasks = make(map[string]string)
			}
			a.failedFirstTasks[t.Address] = task
		}
		if loc, _, ok := a.state.FindPaneByTerminal(t.Address); ok {
			a.state.PushNotification(loc, "error", fmt.Sprintf("Task not sent (%s)", reason))
		}
		a.state.SetToast(fmt.Sprintf("%s: task not sent (%s) — press r or prefix+i to resend", name, reason), true, 5*time.Second)
		return
	}
	if t.FirstMessage.Started != nil && !*t.FirstMessage.Started {
		a.state.SetToast(fmt.Sprintf("%s: task sent, but agent did not start working", name), true, 4*time.Second)
	}
}

func (a *App) pasteClipboardImage(ctx context.Context, explicit bool) {
	ws, _, pane := a.state.FocusedPane()
	if pane == nil {
		return
	}
	paneID := pane.ID
	addr := pane.TerminalAddr
	machine := ""
	if ws != nil {
		machine = ws.Machine
	}
	c := a.currentClient()
	connected := c != nil && a.state.CoreConnected && addr != ""

	parentCtx := a.bgCtx()
	go func() {
		rctx, cancel := context.WithTimeout(parentCtx, 3*time.Second)
		defer cancel()
		img, err := ui.ReadClipboardImage(rctx)
		if err != nil {
			if explicit {
				a.post(func() {
					a.state.SetToast("No image in clipboard", false, 2*time.Second)
					a.markDirty()
				})
			}
			return
		}
		var rnd [4]byte
		_, _ = rand.Read(rnd[:])
		ext := strings.TrimSpace(img.Ext)
		if ext == "" {
			ext = "png"
		}
		name := fmt.Sprintf("clip-%s-%s.%s", time.Now().Format("20060102-150405"), hex.EncodeToString(rnd[:]), ext)

		// Prefer herdr-core's native terminal.put (up to 8 MB, works on local/Linux/macOS/Windows
		// terminals, zero shell escaping, auto-cleaned when the terminal exits).
		if connected {
			if len(img.Bytes) > hc.MaxPutBytes {
				a.post(func() {
					a.state.SetToast("Image too large for paste (>8 MB)", true, 3*time.Second)
					a.markDirty()
				})
				return
			}
			pctx, pcancel := context.WithTimeout(parentCtx, putTimeoutForBytes(len(img.Bytes)))
			res, perr := c.PutTerminal(pctx, addr, name, img.Bytes)
			pcancel()
			if perr == nil && strings.TrimSpace(res.Path) != "" {
				destPath := formatPutPastePath(strings.TrimSpace(res.Path))
				a.post(func() {
					a.bracketPasteToPane(paneID, destPath)
					label := "Pasted image: " + name
					if machine != "" {
						label = "Pasted remote image: " + name
					}
					a.state.SetToast(label, false, 2*time.Second)
					a.markDirty()
				})
				return
			}
			if machine != "" {
				a.post(func() {
					msg := "Remote image paste failed"
					if perr != nil {
						msg += ": " + perr.Error()
					}
					a.state.SetToast(msg, true, 3500*time.Millisecond)
					a.markDirty()
				})
				return
			}
			// Local fallback if an older herdr-core build does not support terminal.put.
		} else if machine != "" {
			a.post(func() {
				a.state.SetToast("Not connected to herdr-core", true, 3*time.Second)
				a.markDirty()
			})
			return
		}

		path, serr := ui.SaveClipboardImage(img)
		a.post(func() {
			if serr != nil {
				a.reportRuntimeError("put", "Image paste failed: "+serr.Error(), serr, 3*time.Second)
			} else {
				a.bracketPasteToPane(paneID, path)
				a.state.SetToast("Pasted image: "+filepath.Base(path), false, 2*time.Second)
			}
			a.markDirty()
		})
	}()
}

func (a *App) bracketPasteToPane(paneID layout.PaneID, text string) {
	if text == "" {
		return
	}
	payload := append([]byte("\x1b[200~"), []byte(text)...)
	payload = append(payload, []byte("\x1b[201~")...)
	if tab := a.state.CurrentTab(); tab != nil && tab.Broadcast && !tab.Zoomed && tab.Layout != nil && tab.Layout.PaneCount() > 1 {
		a.sendToVisibleTabPanes(payload)
		return
	}
	var stream *hc.Stream
	var pvt *vt.PaneVT
	a.runtimesMu.RLock()
	if rt := a.runtimes[paneID]; rt != nil {
		stream = rt.stream
		pvt = rt.vt
	}
	a.runtimesMu.RUnlock()
	if stream == nil {
		return
	}
	if pvt != nil {
		pvt.ScrollToBottom()
		pvt.ClearSelection()
	}
	_ = stream.SendInput(payload)
}

func (a *App) splitFocused(ctx context.Context, dir layout.SplitDir, argv []string, line string) {
	ws, tab, cur := a.state.FocusedPane()
	if ws == nil || tab == nil {
		return
	}
	if ws.SourceSpaceID == "" {
		ws.SourceSpaceID = a.state.NewSharedSpaceID(ws.Machine)
	}
	if tab.SourceTabID == "" {
		tab.SourceTabID = a.state.NewSharedTabID(ws.Machine)
	}
	cwd := ws.Cwd
	if cur != nil && cur.LastKnownCwd != "" {
		cwd = cur.LastKnownCwd
	}
	cols, rows := 80, 24
	for _, pr := range a.geom.Panes {
		if pr.IsFocused && !state.IsDockPaneID(pr.ID) {
			if dir == layout.SplitVertical {
				cols = maxInt(10, pr.Inner.W/2)
				rows = maxInt(4, pr.Inner.H)
			} else {
				cols = maxInt(10, pr.Inner.W)
				rows = maxInt(4, pr.Inner.H/2)
			}
			break
		}
	}
	t, err := a.spawnTerminalFor(ctx, cwd, ws.Machine, ws.SourceSpaceID, tab.SourceTabID, argv, line, cols, rows)
	if err != nil {
		a.reportRuntimeError("spawn", "split failed: "+err.Error(), err, 4*time.Second)
		return
	}
	a.state.SplitFocusedPane(dir, t.Address)
	a.recomputeAndSync(ctx)
	a.syncWhereLabels()
}

func (a *App) stackFocused(ctx context.Context, argv []string, line string) {
	ws, tab, cur := a.state.FocusedPane()
	if ws == nil || tab == nil || cur == nil {
		return
	}
	if ws.SourceSpaceID == "" {
		ws.SourceSpaceID = a.state.NewSharedSpaceID(ws.Machine)
	}
	if tab.SourceTabID == "" {
		tab.SourceTabID = a.state.NewSharedTabID(ws.Machine)
	}
	cwd := ws.Cwd
	if cur.LastKnownCwd != "" {
		cwd = cur.LastKnownCwd
	}
	cols, rows := 80, 24
	for _, pr := range a.geom.Panes {
		if pr.IsFocused && !state.IsDockPaneID(pr.ID) {
			cols = maxInt(10, pr.Inner.W)
			rows = maxInt(4, pr.Inner.H)
			break
		}
	}
	t, err := a.spawnTerminalFor(ctx, cwd, ws.Machine, ws.SourceSpaceID, tab.SourceTabID, argv, line, cols, rows)
	if err != nil {
		a.reportRuntimeError("spawn", "stack failed: "+err.Error(), err, 4*time.Second)
		return
	}
	a.state.StackNewPaneWithFocus(a.state.ActiveWorkspace, ws.ActiveTab, cur.ID, t.Address, true)
	a.recomputeAndSync(ctx)
	a.syncWhereLabels()
}

func (a *App) killTerminalsForClose(addrs []string, syncKill bool) {
	if len(addrs) == 0 {
		return
	}
	for _, addr := range addrs {
		if addr != "" {
			a.closingAddrs[addr] = true
			a.cancelOutputWatch(addr)
			delete(a.failedFirstTasks, addr)
		}
	}
	c := a.currentClient()
	if c == nil {
		return
	}
	if syncKill {
		if !a.state.CoreConnected {
			return
		}
		kctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		for _, addr := range addrs {
			if addr == "" || kctx.Err() != nil {
				continue
			}
			if t := a.state.Terminals[addr]; t != nil && !t.IsLive() {
				continue
			}
			_ = c.KillTerminal(kctx, addr)
		}
		return
	}
	addrsCopy := append([]string(nil), addrs...)
	go func() {
		for _, addr := range addrsCopy {
			if addr == "" {
				continue
			}
			kctx, cancel := context.WithTimeout(a.bgCtx(), 3*time.Second)
			_ = c.KillTerminal(kctx, addr)
			cancel()
		}
	}()
}

func (a *App) closeFocusedPaneNow(ctx context.Context, killTerminal bool) {
	_, _, pane := a.state.FocusedPane()
	if pane == nil {
		return
	}
	paneID := pane.ID
	addr, ok := a.state.CloseFocusedPane()
	if !ok {
		return
	}
	a.disposePaneRuntime(paneID)
	quitting := killTerminal && len(a.state.Workspaces) == 0
	if killTerminal && addr != "" {
		a.killTerminalsForClose([]string{addr}, quitting)
	} else if !killTerminal && addr != "" {
		a.clearWhereLabels([]string{addr})
	}
	if quitting {
		a.quit = true
		return
	}
	a.recomputeAndSync(ctx)
	a.syncWhereLabels()
}

// clearWhereLabels clears stale `where`, `herdr.space`, and `herdr.tab` labels on live terminals
// detached via `close --keep` and tags `ship.detached=1` so they stay unmounted across in-flight
// label events, headless `ship ls`, and TUI restarts until explicitly re-mounted.
func (a *App) clearWhereLabels(addrs []string) {
	if len(addrs) == 0 {
		return
	}
	c := a.currentClient()
	var toClear []string
	for _, addr := range addrs {
		if addr == "" {
			continue
		}
		delete(a.writtenWhere, addr)
		if t := a.state.Terminals[addr]; t != nil && t.IsLive() {
			if t.Labels == nil {
				t.Labels = make(map[string]string)
			}
			delete(t.Labels, "where")
			delete(t.Labels, "herdr.space")
			delete(t.Labels, "herdr.tab")
			t.Labels["ship.detached"] = "1"
			toClear = append(toClear, addr)
		}
	}
	if c == nil || !a.state.CoreConnected || len(toClear) == 0 {
		return
	}
	for _, addr := range toClear {
		a.detachingAddrs[addr]++
	}
	go func() {
		for _, addr := range toClear {
			lctx, cancel := context.WithTimeout(a.bgCtx(), 3*time.Second)
			_ = c.LabelTerminal(lctx, addr, map[string]string{
				"where":         "",
				"herdr.space":   "",
				"herdr.tab":     "",
				"ship.detached": "1",
			})
			cancel()
			addrCopy := addr
			a.post(func() {
				if n := a.detachingAddrs[addrCopy]; n <= 1 {
					delete(a.detachingAddrs, addrCopy)
				} else {
					a.detachingAddrs[addrCopy] = n - 1
				}
			})
		}
	}()
}

// clearDetachedFlag removes the `ship.detached` marker when a user explicitly re-mounts an
// unmounted terminal (via `ship focus` or `ship pane join`).
func (a *App) clearDetachedFlag(addr string) {
	if addr == "" {
		return
	}
	delete(a.detachingAddrs, addr)
	if t := a.state.Terminals[addr]; t != nil && t.Labels != nil {
		delete(t.Labels, "ship.detached")
	}
	c := a.currentClient()
	if c == nil || !a.state.CoreConnected {
		return
	}
	addrCopy := addr
	go func() {
		lctx, cancel := context.WithTimeout(a.bgCtx(), 3*time.Second)
		_ = c.LabelTerminal(lctx, addrCopy, map[string]string{"ship.detached": ""})
		cancel()
	}()
}

func (a *App) closeTabNow(ctx context.Context, wsIdx, tabIdx int, killTerminals, quitIfEmpty bool) {
	if wsIdx < 0 || wsIdx >= len(a.state.Workspaces) {
		return
	}
	ws := a.state.Workspaces[wsIdx]
	if tabIdx < 0 || tabIdx >= len(ws.Tabs) {
		return
	}
	tab := ws.Tabs[tabIdx]
	var addrs []string
	for pid, p := range tab.Panes {
		a.disposePaneRuntime(pid)
		if p.TerminalAddr != "" {
			addrs = append(addrs, p.TerminalAddr)
		}
	}
	a.state.CloseTab(wsIdx, tabIdx)
	quitting := quitIfEmpty && killTerminals && len(a.state.Workspaces) == 0
	if killTerminals {
		a.killTerminalsForClose(addrs, quitting)
	} else {
		a.clearWhereLabels(addrs)
	}
	if quitting {
		a.quit = true
		return
	}
	a.recomputeAndSync(ctx)
	a.syncWhereLabels()
}

func (a *App) closeWorkspaceNow(ctx context.Context, wsIdx int, killTerminals, quitIfEmpty bool) {
	if wsIdx < 0 || wsIdx >= len(a.state.Workspaces) {
		return
	}
	ws := a.state.Workspaces[wsIdx]
	var addrs []string
	for _, tab := range ws.Tabs {
		for pid, p := range tab.Panes {
			a.disposePaneRuntime(pid)
			if p.TerminalAddr != "" {
				addrs = append(addrs, p.TerminalAddr)
			}
		}
	}
	a.state.CloseWorkspace(wsIdx)
	quitting := quitIfEmpty && killTerminals && len(a.state.Workspaces) == 0
	if killTerminals {
		a.killTerminalsForClose(addrs, quitting)
	} else {
		a.clearWhereLabels(addrs)
	}
	if quitting {
		a.quit = true
		return
	}
	a.recomputeAndSync(ctx)
	a.syncWhereLabels()
}

func (a *App) editScrollback() {
	_, _, pane := a.state.FocusedPane()
	if pane == nil {
		return
	}
	pvt := a.PaneVT(pane.ID)
	if pvt == nil {
		return
	}
	text := pvt.DumpPlainText()
	tmp, err := os.CreateTemp("", "ship-herdr-scrollback-*.txt")
	if err != nil {
		a.reportRuntimeError("editor", "temp file error: "+err.Error(), err, 3*time.Second)
		return
	}
	path := tmp.Name()
	defer os.Remove(path)
	if _, err := tmp.WriteString(text); err != nil {
		_ = tmp.Close()
		a.reportRuntimeError("editor", "temp file write error: "+err.Error(), err, 3*time.Second)
		return
	}
	if err := tmp.Close(); err != nil {
		a.reportRuntimeError("editor", "temp file close error: "+err.Error(), err, 3*time.Second)
		return
	}

	editor := strings.TrimSpace(a.cfg.Editor)
	if editor == "" {
		editor = strings.TrimSpace(os.Getenv("VISUAL"))
	}
	if editor == "" {
		editor = strings.TrimSpace(os.Getenv("EDITOR"))
	}
	parts := splitEditorCommand(editor)

	a.cancelPaneMouseCapture()
	if err := a.screen.Suspend(); err != nil {
		a.reportRuntimeError("editor", "suspend error: "+err.Error(), err, 3*time.Second)
		return
	}
	argv := buildEditorArgv(parts, path, 0)
	// #nosec G204,G702 -- launches user-configured $EDITOR directly without shell interpolation
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	_ = cmd.Run()
	_ = a.screen.Resume()
	a.mouseMotionEnabled = false
	a.mouseCapBtn = -1
	a.mouseCapPane = 0
	a.mouseCapSwallow = false
	a.mouseHoverPane = 0
	a.rehydrateGraphicsAfterResume()
	if a.cfg.Mouse {
		a.screen.EnableMouse(tcell.MouseButtonEvents | tcell.MouseDragEvents)
	}
	a.screen.EnablePaste()
	a.screen.EnableFocus()
	a.screen.Sync()
	a.refreshGitOnFocusOrResume(a.bgCtx())
}
