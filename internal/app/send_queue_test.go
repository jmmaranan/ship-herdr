package app

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/ui"
	"github.com/jmmaranan/ship-herdr/internal/vt"
)

func boolPtr(v bool) *bool    { return &v }
func strPtr(v string) *string { return &v }

func newSendQueueTestApp(t *testing.T) (*App, func()) {
	t.Helper()
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("sim.Init: %v", err)
	}
	dir := t.TempDir()
	a := New(sim, nil, Options{
		ConfigPath: filepath.Join(dir, "config.toml"),
		InitialCwd: dir,
	})
	a.windowFocused = true
	a.state.CoreConnected = true
	a.state.SidebarVisible = true
	a.state.Terminals["t1"] = &hc.Terminal{
		Address: "t1",
		State:   "live",
		Turn:    1,
		Cwd:     dir,
		Status:  &hc.Status{State: "idle"},
	}
	a.state.Terminals["t2"] = &hc.Terminal{
		Address: "t2",
		State:   "live",
		Turn:    1,
		Cwd:     dir,
		Status:  &hc.Status{State: "idle"},
	}
	a.state.AddWorkspace("demo", dir, "", "t1")
	a.state.AddTab(0, "worker", "t2")
	a.state.SwitchTab(0) // Focus t1; t2 is background/unfocused.
	a.renderNow()

	cleanup := func() {
		a.stopSendQueueTimer()
		a.stopSnoozeTimer()
		sim.Fini()
	}
	t.Cleanup(cleanup)
	return a, cleanup
}

func drainPostedActions(t *testing.T, a *App, timeout time.Duration, pred func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		a.postMu.Lock()
		var batch []func()
		if len(a.postQueue) > 0 {
			batch = a.postQueue
			a.postQueue = nil
		}
		a.postMu.Unlock()
		for _, fn := range batch {
			fn()
		}
		if pred() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for send queue predicate")
}

// Scenario 1: Focused pane typing `/model` + Enter (no turn advance) queues inbound ship send
// without typing into PTY; arrow keys keep shield active; Esc/turn/manual admit clears it.
func TestSendQueueSlashMenuAndHumanDraftShield(t *testing.T) {
	ctx := context.Background()
	a, _ := newSendQueueTestApp(t)
	q := a.ensureSendQueue()
	q.quietWindow = 40 * time.Millisecond

	var calls atomic.Int32
	var mu sync.Mutex
	var delivered []hc.SendParams
	q.sendFn = func(_ context.Context, p hc.SendParams) (hc.SendResult, error) {
		calls.Add(1)
		mu.Lock()
		delivered = append(delivered, p)
		mu.Unlock()
		return hc.SendResult{Turn: 2, Started: boolPtr(true)}, nil
	}

	// Human types `/model` + Enter into focused pane t1 (simulating opening an interactive picker).
	a.sendToFocused([]byte("/model\r"))
	// Navigating picker with Down arrow must NOT clear slashMenuSuspected.
	a.sendToFocused([]byte("\x1b[B"))

	out, doneCh := a.enqueueSendMessage(ctx, "t1", "peer status update", "t7p", false, false)
	if !out.OK || out.Delivered || !out.Queued || doneCh != nil {
		t.Fatalf("expected slash-menu shielded queue, got out=%+v doneCh=%v", out, doneCh)
	}
	if !strings.Contains(out.HoldReason, "slash menu") {
		t.Fatalf("expected slash menu hold reason, got %q", out.HoldReason)
	}
	if calls.Load() != 0 {
		t.Fatalf("expected 0 PTY send calls while /model picker suspected, got %d", calls.Load())
	}
	// Even after quietWindow (40ms) elapses, slashMenuSuspected (TTL 80ms) keeps the message held.
	q.slashMenuTTL = 250 * time.Millisecond
	time.Sleep(60 * time.Millisecond)
	a.tryDrainSendQueue(ctx, "t1")
	if calls.Load() != 0 || a.sendQueueCount("t1") != 1 {
		t.Fatalf("expected message still held while slash menu suspected: calls=%d qlen=%d", calls.Load(), a.sendQueueCount("t1"))
	}

	// Verify status & ls expose QueuedMessages.
	if snap := a.buildStatusSnapshot(); snap.QueuedMessages != 1 {
		t.Fatalf("expected StatusSnapshot.QueuedMessages=1, got %d", snap.QueuedMessages)
	}
	lsSnap := a.buildLSSnapshot()
	if lsSnap.Workspaces[0].Tabs[0].Panes[0].QueuedMessages != 1 {
		t.Fatalf("expected PaneView.QueuedMessages=1, got %+v", lsSnap.Workspaces[0].Tabs[0].Panes[0])
	}

	// Human presses Esc to close picker -> after quiet window elapses, timer drains and delivers!
	a.sendToFocused([]byte{0x1b})
	drainPostedActions(t, a, 2*time.Second, func() bool {
		return calls.Load() == 1 && a.sendQueueCount("t1") == 0
	})
	mu.Lock()
	if len(delivered) != 1 || delivered[0].Text != "peer status update" || delivered[0].Caller != "t7p" || delivered[0].If != "idle" {
		t.Fatalf("unexpected delivered SendParams: %+v", delivered)
	}
	mu.Unlock()

	// Unsent human draft blocks delivery until Ctrl+U clears it (also test Kitty CSI-u /model + Enter).
	a.sendToFocused([]byte("half typed prompt"))
	outDraft, _ := a.enqueueSendMessage(ctx, "t1", "after draft", "t7q", false, false)
	if !outDraft.Queued || !strings.Contains(outDraft.HoldReason, "unsent human draft") {
		t.Fatalf("expected unsent human draft hold, got %+v", outDraft)
	}
	a.sendToFocused([]byte{0x15}) // Ctrl+U clears draft
	drainPostedActions(t, a, 2*time.Second, func() bool {
		return calls.Load() == 2 && a.sendQueueCount("t1") == 0
	})

	// Kitty CSI-u `/effort` + `\x1b[13u` Enter sets slashMenuSuspected; `\x1b[27u` Esc clears it.
	a.sendToFocused([]byte("/effort\x1b[13u"))
	if !a.humanStateFor("t1").slashMenuSuspected {
		t.Fatalf("expected Kitty CSI-u Enter after /effort to set slashMenuSuspected")
	}
	a.sendToFocused([]byte("\x1b[27u"))
	if a.humanStateFor("t1").slashMenuSuspected {
		t.Fatalf("expected Kitty CSI-u Esc to clear slashMenuSuspected")
	}
}

// Scenario 2: Unfocused / background pane delivers immediately (skips 15s human quiet window).
func TestSendQueueUnfocusedPaneDeliversImmediately(t *testing.T) {
	ctx := context.Background()
	a, _ := newSendQueueTestApp(t)
	q := a.ensureSendQueue()
	q.quietWindow = 15 * time.Second // full 15s quiet window

	// Record recent human keystroke on t1 AND even an old keystroke on unfocused t2.
	a.sendToFocused([]byte("hi\r"))
	a.humanStateFor("t2").lastKeyAt = time.Now()

	var got hc.SendParams
	q.sendFn = func(_ context.Context, p hc.SendParams) (hc.SendResult, error) {
		got = p
		return hc.SendResult{Turn: 3, Started: boolPtr(true)}, nil
	}

	_, doneCh := a.enqueueSendMessage(ctx, "t2", "review ready", "t7p", false, false)
	if doneCh == nil {
		t.Fatalf("expected unfocused idle pane t2 to dispatch immediately without 15s quiet delay")
	}
	drainPostedActions(t, a, 2*time.Second, func() bool {
		return a.sendQueueCount("t2") == 0
	})
	outcome := <-doneCh
	if !outcome.OK || !outcome.Delivered || outcome.Queued || outcome.Turn != 3 {
		t.Fatalf("expected immediate delivery on t2, got %+v", outcome)
	}
	if got.Terminal != "t2" || got.Text != "review ready" || got.Caller != "t7p" {
		t.Fatalf("unexpected params sent to t2: %+v", got)
	}
}

// Scenario 3: Started == false retains message at head with NeedsManualAdmit=true (no retry spam),
// shows toast, and delivers only when manually admitted.
func TestSendQueueStartedFalseRetainsForManualAdmit(t *testing.T) {
	ctx := context.Background()
	a, _ := newSendQueueTestApp(t)
	q := a.ensureSendQueue()

	var calls atomic.Int32
	q.sendFn = func(_ context.Context, p hc.SendParams) (hc.SendResult, error) {
		n := calls.Add(1)
		if n == 1 {
			return hc.SendResult{Turn: 1, Started: boolPtr(false), Status: strPtr("idle")}, nil
		}
		return hc.SendResult{Turn: 2, Started: boolPtr(true), Status: strPtr("working")}, nil
	}

	_, doneCh := a.enqueueSendMessage(ctx, "t2", "important message", "t7p", false, false)
	if doneCh == nil {
		t.Fatalf("expected initial dispatch to t2")
	}
	drainPostedActions(t, a, 2*time.Second, func() bool {
		items, _ := a.listQueuedMessages("t2")
		return len(items) == 1 && items[0].NeedsManualAdmit
	})
	outcome := <-doneCh
	if !outcome.OK || outcome.Delivered || !outcome.Queued || outcome.Started == nil || *outcome.Started {
		t.Fatalf("expected held Started==false outcome, got %+v", outcome)
	}
	if a.state.Toast == nil || !strings.Contains(a.state.Toast.Message, "did not start working") || !strings.Contains(a.state.Toast.Message, "ship send --admit t2") {
		t.Fatalf("expected actionable toast with ship send --admit t2 on Started==false, got %+v", a.state.Toast)
	}

	// Subsequent core_events idle/done transitions must NOT auto-retry a NeedsManualAdmit message!
	a.onTerminalStatusChanged(ctx, "t2", "idle", "idle")
	a.tryDrainAllSendQueues(ctx)
	time.Sleep(30 * time.Millisecond)
	if calls.Load() != 1 || a.sendQueueCount("t2") != 1 {
		t.Fatalf("expected zero auto-retries while NeedsManualAdmit=true: calls=%d qlen=%d", calls.Load(), a.sendQueueCount("t2"))
	}

	// Manual admit via agent.inbox deliver clears NeedsManualAdmit and delivers!
	_, admitCh := a.admitQueuedMessages(ctx, "t2", "", false)
	if admitCh == nil {
		t.Fatalf("expected manual admit to dispatch")
	}
	drainPostedActions(t, a, 2*time.Second, func() bool {
		return calls.Load() == 2 && a.sendQueueCount("t2") == 0
	})
	admitOut := <-admitCh
	if !admitOut.OK || !admitOut.Delivered || admitOut.Turn != 2 {
		t.Fatalf("expected manual admit delivery success, got %+v", admitOut)
	}
}

// Scenario 4: `blocked` / `status_mismatch` RPC error (0 bytes typed) holds at head
// and auto-drains when core_events transitions target back to idle/done.
func TestSendQueueBlockedRPCHoldsAndAutoDrainsOnIdleEvent(t *testing.T) {
	ctx := context.Background()
	a, _ := newSendQueueTestApp(t)
	q := a.ensureSendQueue()

	var calls atomic.Int32
	q.sendFn = func(_ context.Context, _ hc.SendParams) (hc.SendResult, error) {
		if calls.Add(1) == 1 {
			return hc.SendResult{}, &hc.RPCError{
				Code:    -32000,
				Message: "terminal is blocked",
				Data:    hc.RPCErrorData{Kind: "blocked"},
			}
		}
		return hc.SendResult{Turn: 4, Started: boolPtr(true)}, nil
	}

	_, doneCh := a.enqueueSendMessage(ctx, "t2", "wait for idle", "t7p", false, false)
	if doneCh == nil {
		t.Fatalf("expected initial dispatch")
	}
	drainPostedActions(t, a, 2*time.Second, func() bool {
		items, _ := a.listQueuedMessages("t2")
		return len(items) == 1 && items[0].Attempts == 1 && !items[0].NeedsManualAdmit
	})
	firstOut := <-doneCh
	if !firstOut.OK || firstOut.Delivered || !firstOut.Queued || !strings.Contains(firstOut.HoldReason, "busy/blocked") {
		t.Fatalf("expected blocked RPC to hold without manual admit, got %+v", firstOut)
	}

	// Simulate core_events status transition blocked -> idle.
	evData, _ := json.Marshal(map[string]any{
		"status": map[string]any{"state": "idle"},
	})
	a.applySingleEvent(ctx, hc.EventNotification{
		Method:   "event",
		Type:     "status",
		Terminal: "t2",
		Data:     evData,
	})
	drainPostedActions(t, a, 2*time.Second, func() bool {
		return calls.Load() == 2 && a.sendQueueCount("t2") == 0
	})
}

// Scenario 5: Focused-pane quiet timer fires once after quiet window and stops at idle (zero idle CPU).
func TestSendQueueFocusedQuietTimerFiresOnceAndStopsAtIdle(t *testing.T) {
	ctx := context.Background()
	a, _ := newSendQueueTestApp(t)
	q := a.ensureSendQueue()
	q.quietWindow = 60 * time.Millisecond

	var calls atomic.Int32
	q.sendFn = func(_ context.Context, _ hc.SendParams) (hc.SendResult, error) {
		calls.Add(1)
		return hc.SendResult{Turn: 2, Started: boolPtr(true)}, nil
	}

	// Human finishes submitting a normal prompt on focused pane t1 -> no draft, no slash menu, just quiet window.
	a.sendToFocused([]byte("hello\r"))
	out, doneCh := a.enqueueSendMessage(ctx, "t1", "after quiet", "t7q", false, false)
	if !out.Queued || doneCh != nil || !strings.Contains(out.HoldReason, "focused pane active") {
		t.Fatalf("expected focused quiet hold, got out=%+v", out)
	}
	if q.timer == nil {
		t.Fatalf("expected single quiet wake timer armed while focused pane has queued message")
	}

	drainPostedActions(t, a, 2*time.Second, func() bool {
		return calls.Load() == 1 && a.sendQueueCount("t1") == 0
	})
	if q.timer != nil {
		t.Fatalf("expected quiet wake timer stopped and nil once queue is empty (zero idle CPU)")
	}
}

// Scenario 6: FIFO ordering across 3 senders with serialized inFlight (max 1 concurrent send per target).
func TestSendQueueFIFOOrderingAcrossThreeSenders(t *testing.T) {
	ctx := context.Background()
	a, _ := newSendQueueTestApp(t)
	q := a.ensureSendQueue()

	// Target t2 is initially working.
	a.state.Terminals["t2"].Status = &hc.Status{State: "working"}

	var active atomic.Int32
	var maxConcurrent atomic.Int32
	var mu sync.Mutex
	var order []string
	q.sendFn = func(_ context.Context, p hc.SendParams) (hc.SendResult, error) {
		cur := active.Add(1)
		for {
			prev := maxConcurrent.Load()
			if cur <= prev || maxConcurrent.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
		mu.Lock()
		order = append(order, p.Caller+":"+p.Text)
		mu.Unlock()
		active.Add(-1)
		return hc.SendResult{Turn: 2, Started: boolPtr(true)}, nil
	}

	for _, tc := range []struct{ sender, text string }{
		{"t7p", "first"},
		{"t7q", "second"},
		{"t8s", "third"},
	} {
		out, _ := a.enqueueSendMessage(ctx, "t2", tc.text, tc.sender, false, false)
		if !out.OK || !out.Queued {
			t.Fatalf("enqueue %s failed: %+v", tc.text, out)
		}
	}
	if a.sendQueueCount("t2") != 3 {
		t.Fatalf("expected 3 queued messages, got %d", a.sendQueueCount("t2"))
	}

	// Transition t2 working -> done: all 3 messages drain serially in strict FIFO order.
	evData, _ := json.Marshal(map[string]any{"status": map[string]any{"state": "done"}})
	a.applySingleEvent(ctx, hc.EventNotification{
		Method:   "event",
		Type:     "status",
		Terminal: "t2",
		Data:     evData,
	})
	drainPostedActions(t, a, 3*time.Second, func() bool {
		return a.sendQueueCount("t2") == 0
	})

	if maxConcurrent.Load() != 1 {
		t.Fatalf("expected strictly serialized per-terminal delivery (maxConcurrent=1), got %d", maxConcurrent.Load())
	}
	mu.Lock()
	gotOrder := strings.Join(order, ",")
	mu.Unlock()
	if gotOrder != "t7p:first,t7q:second,t8s:third" {
		t.Fatalf("expected strict FIFO order t7p:first,t7q:second,t8s:third, got %q", gotOrder)
	}
}

// Scenario 7: Target exit (`finished` / `removed`) cleans queue and stops timer cleanly;
// also verifies per-terminal queue depth and message size limits and discard/clear ops.
func TestSendQueueTargetExitCleanupLimitsAndInboxOps(t *testing.T) {
	ctx := context.Background()
	a, _ := newSendQueueTestApp(t)
	a.state.Terminals["t2"].Status = &hc.Status{State: "working"}

	// Oversized message (> 64 KiB) rejected.
	big := strings.Repeat("x", maxQueuedMessageBytes+1)
	if out, _ := a.enqueueSendMessage(ctx, "t2", big, "t7p", false, false); out.OK {
		t.Fatalf("expected >64 KiB message to be rejected")
	}

	// Fill up to maxQueuedPerTerminal (32); 33rd rejected.
	var firstID string
	for i := 0; i < maxQueuedPerTerminal; i++ {
		out, _ := a.enqueueSendMessage(ctx, "t2", "msg", "t7p", false, false)
		if !out.OK {
			t.Fatalf("enqueue #%d failed: %+v", i, out)
		}
		if i == 0 {
			firstID = out.ID
		}
	}
	if out, _ := a.enqueueSendMessage(ctx, "t2", "overflow", "t7p", false, false); out.OK {
		t.Fatalf("expected 33rd queued message to be rejected")
	}

	// Discard single item via agent.inbox.
	rem, err := a.discardQueuedMessage("t2", firstID)
	if err != nil || rem != maxQueuedPerTerminal-1 {
		t.Fatalf("discardQueuedMessage: rem=%d err=%v", rem, err)
	}

	// Target `finished` core event drops remaining queued messages cleanly.
	finData, _ := json.Marshal(map[string]any{"reason": "exited", "exit_code": 0})
	a.applySingleEvent(ctx, hc.EventNotification{
		Method:   "event",
		Type:     "finished",
		Terminal: "t2",
		Data:     finData,
	})
	if a.sendQueueCount("t2") != 0 || a.totalSendQueueCount() != 0 {
		t.Fatalf("expected finished event to clean queue for t2, got count=%d", a.sendQueueCount("t2"))
	}
	if a.sendQ.timer != nil {
		t.Fatalf("expected timer stopped after queue cleared")
	}
}

// H1 + live-QA regression:
//   - Shell absolute paths (/usr/bin/true), Ctrl+W, and Alt+Backspace do not create stuck holds.
//   - Non-slash drafts still arm bounded draftTTL wake timers and drain on expiry.
//   - Unresolved slash holds NEVER blindly auto-paste on unfocus or TTL expiry; they escalate to
//     NeedsManualAdmit=true with a clear HoldReason and toast.
func TestSendQueueH1UnfocusAndTTLExpiryNoStuckHold(t *testing.T) {
	ctx := context.Background()

	// 1. Non-slash cases (shell abs path, Ctrl+W, Alt+Backspace) deliver cleanly once unfocused.
	cases := []struct {
		name  string
		input [][]byte
	}{
		{"shell_abs_path", [][]byte{[]byte("/usr/bin/true\r")}},
		{"draft_ctrl_w", [][]byte{[]byte("abc"), {0x17}}},
		{"draft_alt_bs", [][]byte{[]byte("abc"), {0x1b, 0x7f}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := newSendQueueTestApp(t)
			q := a.ensureSendQueue()
			var calls atomic.Int32
			q.sendFn = func(_ context.Context, _ hc.SendParams) (hc.SendResult, error) {
				calls.Add(1)
				return hc.SendResult{Turn: 2, Started: boolPtr(true)}, nil
			}
			for _, seq := range tc.input {
				a.sendToFocused(seq)
			}
			// Human switches to t2's tab -> t1 is no longer focused.
			a.state.SwitchTab(1)
			a.recomputeAndSync(ctx)

			out, doneCh := a.enqueueSendMessage(ctx, "t1", "peer msg", "t7p", false, false)
			if !out.OK || doneCh == nil {
				t.Fatalf("%s: expected unfocused t1 to deliver without indefinite hold, got out=%+v", tc.name, out)
			}
			drainPostedActions(t, a, 2*time.Second, func() bool {
				return calls.Load() == 1 && a.sendQueueCount("t1") == 0
			})
		})
	}

	// 2. While focused: unresolved slash hold escalates to NeedsManualAdmit=true on slashMenuTTL
	//    (never blindly auto-pasting), whereas a non-slash draft drains on draftTTL.
	a, _ := newSendQueueTestApp(t)
	q := a.ensureSendQueue()
	q.quietWindow = 30 * time.Millisecond
	q.slashMenuTTL = 60 * time.Millisecond
	q.draftTTL = 60 * time.Millisecond

	var calls atomic.Int32
	q.sendFn = func(_ context.Context, _ hc.SendParams) (hc.SendResult, error) {
		calls.Add(1)
		return hc.SendResult{Turn: 2, Started: boolPtr(true)}, nil
	}

	a.sendToFocused([]byte("/model\r"))
	out, _ := a.enqueueSendMessage(ctx, "t1", "must escalate not paste", "t7q", false, false)
	if !out.Queued || q.timer == nil {
		t.Fatalf("expected focused slash hold to arm safety TTL timer: out=%+v timer=%v", out, q.timer != nil)
	}
	drainPostedActions(t, a, 2*time.Second, func() bool {
		items, _ := a.listQueuedMessages("t1")
		return len(items) == 1 && items[0].NeedsManualAdmit
	})
	if calls.Load() != 0 {
		t.Fatalf("expected 0 auto-paste deliveries on unresolved slash TTL expiry, got %d", calls.Load())
	}
	if q.timer != nil {
		t.Fatalf("expected timer stopped once escalated to NeedsManualAdmit")
	}
	if a.state.Toast == nil || !strings.Contains(a.state.Toast.Message, "ship send --admit t1") {
		t.Fatalf("expected escalation toast with manual admit hint, got %+v", a.state.Toast)
	}

	// Explicit --admit delivers the escalated slash-held message cleanly.
	_, admitCh := a.admitQueuedMessages(ctx, "t1", "", true)
	if admitCh == nil {
		t.Fatalf("expected admit dispatch")
	}
	drainPostedActions(t, a, 2*time.Second, func() bool {
		return calls.Load() == 1 && a.sendQueueCount("t1") == 0
	})

	// Non-slash draft still drains cleanly after draftTTL.
	a.sendToFocused([]byte("half typed"))
	out2, _ := a.enqueueSendMessage(ctx, "t1", "after draft ttl", "t7q", false, false)
	if !out2.Queued || q.timer == nil {
		t.Fatalf("expected focused non-slash draft hold to arm bounded wake timer: out=%+v timer=%v", out2, q.timer != nil)
	}
	drainPostedActions(t, a, 2*time.Second, func() bool {
		return calls.Load() == 2 && a.sendQueueCount("t1") == 0
	})
	if q.timer != nil {
		t.Fatalf("expected timer nil once queue empty")
	}
}

// attachTestPaneVT registers a live PaneVT for the first pane bound to addr in a.
func attachTestPaneVT(t *testing.T, a *App, addr string, cols, rows int, screen string) *vt.PaneVT {
	t.Helper()
	p := vt.NewPaneVT(cols, rows, 200)
	t.Cleanup(func() { _ = p.Close() })
	if screen != "" {
		p.Write([]byte(screen))
	}
	ws := a.state.CurrentWorkspace()
	for _, tab := range ws.Tabs {
		for _, pane := range tab.Panes {
			if pane.TerminalAddr == addr {
				a.runtimesMu.Lock()
				a.runtimes[pane.ID] = &paneRuntime{
					paneID:       pane.ID,
					addr:         addr,
					vt:           p,
					cols:         cols,
					rows:         rows,
					lastViewedAt: time.Now(),
				}
				a.runtimesMu.Unlock()
				return p
			}
		}
	}
	t.Fatalf("no pane found for addr %q", addr)
	return nil
}

// Live-QA regression: /model open in target pane -> unfocus pane/window -> refocus -> wait >15s/>30s/>60s
// MUST NEVER auto-paste "hello test world" onto "/model" (no "/modelhello test world" submission).
func TestSendQueueLiveQAModelOpenNeverAutoPastes(t *testing.T) {
	ctx := context.Background()

	type scenario struct {
		name      string
		setupKeys [][]byte
		vtScreen  string
		wantSub   string
	}
	scenarios := []scenario{
		{
			name:      "unsent_slash_draft_and_tab_autocomplete",
			setupKeys: [][]byte{[]byte("/mod"), {'\t'}},
			vtScreen:  "Assistant ready.\r\n> /model",
			wantSub:   "unsent slash command",
		},
		{
			name:      "slash_enter_model_picker_open",
			setupKeys: [][]byte{[]byte("/model\r")},
			vtScreen:  "╭───────────────────────────────────────────╮\r\n│ Select Model                              │\r\n│ ❯ Gemini 2.5 Pro                          │\r\n│   Gemini 2.5 Flash                        │\r\n│ ↑/↓ to navigate · Enter to select · Esc to cancel │\r\n╰───────────────────────────────────────────╯",
			wantSub:   "picker overlay",
		},
		{
			name:      "slash_enter_no_vt_unfocus_must_not_clear",
			setupKeys: [][]byte{[]byte("/model\r")},
			vtScreen:  "",
			wantSub:   "slash menu suspected",
		},
		{
			name:      "slash_enter_autocomplete_then_esc_with_slash_still_on_vt",
			setupKeys: [][]byte{[]byte("/mod\r"), {0x1b}},
			vtScreen:  "──────────────────────────────────\r\n❯ /model\r\n──────────────────────────────────\r\n? for shortcuts",
			wantSub:   "unsent slash command",
		},
		{
			name:      "takeover_zero_keystrokes_vt_unsent_slash",
			setupKeys: nil,
			vtScreen:  "Antigravity ready.\r\n\x1b[?25l│ > /model█ │\r\n? for shortcuts",
			wantSub:   "unsent slash command",
		},
		{
			name:      "takeover_zero_keystrokes_vt_picker_overlay",
			setupKeys: nil,
			vtScreen:  "Select model\r\n❯ 1. Default (recommended)\r\n  2. Opus\r\nEnter to confirm · Esc to exit",
			wantSub:   "picker overlay",
		},
	}

	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			a, _ := newSendQueueTestApp(t)
			q := a.ensureSendQueue()
			baseNow := time.Now()
			curNow := baseNow
			q.nowFn = func() time.Time { return curNow }

			var calls atomic.Int32
			q.sendFn = func(_ context.Context, _ hc.SendParams) (hc.SendResult, error) {
				calls.Add(1)
				return hc.SendResult{Turn: 2, Started: boolPtr(true)}, nil
			}

			if sc.vtScreen != "" {
				attachTestPaneVT(t, a, "t1", 80, 24, sc.vtScreen)
			}
			for _, seq := range sc.setupKeys {
				a.sendToFocused(seq)
			}

			// Switch pane/tab AND unfocus OS window (just like Commander running `ship send` from another pane/window).
			a.state.SwitchTab(1)
			a.windowFocused = false
			a.recomputeAndSync(ctx)

			out, doneCh := a.enqueueSendMessage(ctx, "t1", "hello test world", "t7p", false, false)
			if !out.OK || !out.Queued || doneCh != nil {
				t.Fatalf("expected message queued while /model open, got out=%+v doneCh=%v", out, doneCh)
			}
			if !strings.Contains(out.HoldReason, sc.wantSub) {
				t.Fatalf("expected HoldReason containing %q, got %q", sc.wantSub, out.HoldReason)
			}

			// Refocus pane/window and advance clock past 15s (quiet), 30s (slashMenuTTL), and 60s (draftTTL).
			a.state.SwitchTab(0)
			a.windowFocused = true
			a.recomputeAndSync(ctx)

			for _, delta := range []time.Duration{16 * time.Second, 31 * time.Second, 65 * time.Second} {
				curNow = baseNow.Add(delta)
				a.tryDrainAllSendQueues(ctx)
				if calls.Load() != 0 {
					t.Fatalf("at +%v: must NEVER auto-paste into /model, got sendCalls=%d", delta, calls.Load())
				}
			}

			items, err := a.listQueuedMessages("t1")
			if err != nil || len(items) != 1 || !items[0].NeedsManualAdmit {
				t.Fatalf("expected head escalated to NeedsManualAdmit=true after safety TTL, got items=%+v err=%v", items, err)
			}
			if !strings.Contains(items[0].HoldReason, "manual admit required") {
				t.Fatalf("expected clear manual-admit HoldReason, got %q", items[0].HoldReason)
			}
			if a.state.Toast == nil || !strings.Contains(a.state.Toast.Message, "ship send --admit t1") {
				t.Fatalf("expected escalation toast mentioning ship send --admit t1, got %+v", a.state.Toast)
			}
			if q.timer != nil {
				t.Fatalf("expected wake timer stopped once escalated to NeedsManualAdmit")
			}

			// Explicit manual admit still works once the human clears /model.
			_, admitCh := a.admitQueuedMessages(ctx, "t1", "", true)
			if admitCh == nil {
				t.Fatalf("expected manual admit to dispatch")
			}
			drainPostedActions(t, a, 2*time.Second, func() bool {
				return calls.Load() == 1 && a.sendQueueCount("t1") == 0
			})
		})
	}
}

// Explicit clears (Ctrl+C, Ctrl+U, Backspace to empty, Esc when no "/" remains, or a real working/turn
// transition) release a slash hold cleanly before TTL expiry; Esc while "/" remains on the draft keeps holding.
func TestSendQueueSlashExplicitClearsAllowDrain(t *testing.T) {
	ctx := context.Background()

	clearCases := []struct {
		name       string
		setup      [][]byte
		clearFn    func(a *App)
		expectHeld bool
	}{
		{
			name:    "ctrl_c_clears_slash_draft",
			setup:   [][]byte{[]byte("/model")},
			clearFn: func(a *App) { a.sendToFocused([]byte{0x03}) },
		},
		{
			name:    "ctrl_u_clears_slash_menu",
			setup:   [][]byte{[]byte("/model\r")},
			clearFn: func(a *App) { a.sendToFocused([]byte{0x15}) },
		},
		{
			name:    "backspace_to_empty_clears_slash_draft",
			setup:   [][]byte{[]byte("/mod")},
			clearFn: func(a *App) { a.sendToFocused([]byte{0x7f, 0x7f, 0x7f, 0x7f}) },
		},
		{
			name:    "esc_clears_slash_menu_when_no_slash_draft",
			setup:   [][]byte{[]byte("/model\r")},
			clearFn: func(a *App) { a.sendToFocused([]byte{0x1b}) },
		},
		{
			name:       "esc_does_not_clear_unsent_slash_draft",
			setup:      [][]byte{[]byte("/model")},
			clearFn:    func(a *App) { a.sendToFocused([]byte{0x1b}) },
			expectHeld: true,
		},
		{
			name:  "real_working_and_done_clears_slash_menu",
			setup: [][]byte{[]byte("/model\r")},
			clearFn: func(a *App) {
				workData, _ := json.Marshal(map[string]any{"status": map[string]any{"state": "working"}})
				a.applySingleEvent(ctx, hc.EventNotification{Method: "event", Type: "status", Terminal: "t1", Data: workData})
				doneData, _ := json.Marshal(map[string]any{"status": map[string]any{"state": "done"}})
				a.applySingleEvent(ctx, hc.EventNotification{Method: "event", Type: "status", Terminal: "t1", Data: doneData})
			},
		},
		{
			name:  "real_turn_advance_clears_slash_menu",
			setup: [][]byte{[]byte("/model\r")},
			clearFn: func(a *App) {
				turnData, _ := json.Marshal(map[string]any{"turn": 5, "state": "done"})
				a.applySingleEvent(ctx, hc.EventNotification{Method: "event", Type: "turn", Terminal: "t1", Data: turnData})
			},
		},
	}

	for _, tc := range clearCases {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := newSendQueueTestApp(t)
			q := a.ensureSendQueue()
			q.quietWindow = 25 * time.Millisecond
			q.slashMenuTTL = 5 * time.Second

			var calls atomic.Int32
			q.sendFn = func(_ context.Context, _ hc.SendParams) (hc.SendResult, error) {
				calls.Add(1)
				return hc.SendResult{Turn: 6, Started: boolPtr(true)}, nil
			}

			for _, seq := range tc.setup {
				a.sendToFocused(seq)
			}
			out, _ := a.enqueueSendMessage(ctx, "t1", "peer ping", "t7p", false, false)
			if !out.Queued {
				t.Fatalf("expected initial slash hold, got %+v", out)
			}

			tc.clearFn(a)
			// Unfocus t1 so quiet window doesn't delay the assertion.
			a.state.SwitchTab(1)
			a.recomputeAndSync(ctx)

			if tc.expectHeld {
				if calls.Load() != 0 || a.sendQueueCount("t1") != 1 {
					t.Fatalf("expected message still held, calls=%d qlen=%d", calls.Load(), a.sendQueueCount("t1"))
				}
				return
			}
			drainPostedActions(t, a, 2*time.Second, func() bool {
				return calls.Load() == 1 && a.sendQueueCount("t1") == 0
			})
		})
	}
}

func TestDetectVTSlashOrPicker(t *testing.T) {
	cases := []struct {
		name      string
		lines     []string
		cursorX   int
		cursorY   int
		cursorVis bool
		wantMatch bool
	}{
		{
			name:      "agy_prompt_unsent_slash_visible_cursor",
			lines:     []string{"Assistant reply.", "> /model"},
			cursorX:   8,
			cursorY:   1,
			cursorVis: true,
			wantMatch: true,
		},
		{
			name:      "claude_prompt_nbsp_hidden_cursor",
			lines:     []string{"Done.", "──────────────", "❯\u00a0/model", "──────────────", "? for shortcuts"},
			cursorX:   0,
			cursorY:   4,
			cursorVis: false,
			wantMatch: true,
		},
		{
			name:      "codex_prompt_bare_slash",
			lines:     []string{"Ready.", "› /"},
			cursorX:   3,
			cursorY:   1,
			cursorVis: true,
			wantMatch: true,
		},
		{
			name:      "boxed_input_with_software_cursor_block",
			lines:     []string{"╭────────────────────╮", "│ > /model█          │", "╰────────────────────╯"},
			cursorX:   0,
			cursorY:   2,
			cursorVis: false,
			wantMatch: true,
		},
		{
			name:      "boxed_input_without_prompt_glyph",
			lines:     []string{"╭────────────────────╮", "│ /model             │", "╰────────────────────╯"},
			cursorX:   0,
			cursorY:   2,
			cursorVis: false,
			wantMatch: true,
		},
		{
			name:      "shell_prompt_on_cursor_row",
			lines:     []string{"jmmaranan@box ~/repo $ /model"},
			cursorX:   29,
			cursorY:   0,
			cursorVis: true,
			wantMatch: true,
		},
		{
			name: "agy_boxed_model_picker",
			lines: []string{
				"╭───────────────────────────────────────────────────╮",
				"│ Select Model                                      │",
				"│ ❯ Gemini 2.5 Pro                                  │",
				"│   Gemini 2.5 Flash                                │",
				"│ ↑/↓ to navigate · Enter to select · Esc to cancel │",
				"╰───────────────────────────────────────────────────╯",
			},
			cursorVis: false,
			wantMatch: true,
		},
		{
			name: "claude_model_picker_footer",
			lines: []string{
				"Select model",
				"❯ 1. Default (recommended)",
				"  2. Opus",
				"Enter to confirm · Esc to exit",
			},
			cursorVis: false,
			wantMatch: true,
		},
		{
			name: "codex_model_picker_dismiss",
			lines: []string{
				"Select Model and Effort",
				"› 1. gpt-5.4 (current)",
				"Press enter to select reasoning effort, or esc to dismiss.",
			},
			cursorVis: false,
			wantMatch: true,
		},
		{
			name: "minimal_picker_header_and_options_no_footer",
			lines: []string{
				"Select model",
				"❯ 1. Opus",
				"  2. Sonnet",
			},
			cursorVis: false,
			wantMatch: true,
		},
		{
			name: "slash_autocomplete_rows_at_bottom",
			lines: []string{
				"  /model    Select AI model",
				"  /compact  Compact conversation",
			},
			cursorVis: false,
			wantMatch: true,
		},
		{
			name: "idle_claude_clean_prompt_no_false_positive",
			lines: []string{
				"All tests pass.",
				"──────────────────────────────",
				"❯ ",
				"──────────────────────────────",
				"? for shortcuts",
			},
			cursorX:   2,
			cursorY:   2,
			cursorVis: true,
			wantMatch: false,
		},
		{
			name: "assistant_blockquote_above_clean_prompt_no_false_positive",
			lines: []string{
				"Run this command to switch models:",
				"> /model",
				"──────────────────────────────",
				"❯ ",
				"──────────────────────────────",
				"? for shortcuts",
			},
			cursorVis: false,
			wantMatch: false,
		},
		{
			name: "git_diff_with_esc_to_cancel_above_clean_prompt_no_false_positive",
			lines: []string{
				`+ if strings.Contains(s, "esc to cancel") {`,
				`+     return "picker"`,
				"+ }",
				"──────────────────────────────",
				"❯ ",
				"──────────────────────────────",
				"? for shortcuts",
			},
			cursorVis: false,
			wantMatch: false,
		},
		{
			name: "shell_abs_path_not_slash_command",
			lines: []string{
				"user@box ~/repo $ /usr/bin/true",
			},
			cursorX:   31,
			cursorY:   0,
			cursorVis: true,
			wantMatch: false,
		},
		{
			name: "comment_blockquote_not_slash_command",
			lines: []string{
				"> // comment line",
			},
			cursorX:   17,
			cursorY:   0,
			cursorVis: true,
			wantMatch: false,
		},
		{
			name: "claude_placeholder_prompt_above_shortcuts_no_false_positive",
			lines: []string{
				"Assistant mentioned > /model earlier.",
				"> /model",
				"──────────────────────────────",
				`❯ Try "fix typecheck errors"`,
				"──────────────────────────────",
				"? for shortcuts",
			},
			cursorVis: false,
			wantMatch: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := detectVTSlashOrPicker(tc.lines, tc.cursorX, tc.cursorY, tc.cursorVis)
			if tc.wantMatch && got == "" {
				t.Fatalf("expected slash/picker detection, got empty string for lines=%q", tc.lines)
			}
			if !tc.wantMatch && got != "" {
				t.Fatalf("expected no detection (clean screen), got %q for lines=%q", got, tc.lines)
			}
		})
	}
}

// M1, L3, and L4 regressions:
//   - M1: sendDeliveryTimeout >= 65s; DeadlineExceeded marks outcome unknown (non-error toast, no auto-retry).
//   - L3: standalone Esc clears slashMenuSuspected ONLY and preserves hasUnsentDraft.
//   - L4: late turn start after Started==false auto-resolves head when no human input intervened.
func TestSendQueueM1TimeoutL3EscDraftAndL4LateStart(t *testing.T) {
	ctx := context.Background()
	if sendDeliveryTimeout < 65*time.Second {
		t.Fatalf("sendDeliveryTimeout (%v) must be >= 65s to exceed hc draft_wait", sendDeliveryTimeout)
	}

	// M1: DeadlineExceeded -> outcome unknown, non-error toast, NeedsManualAdmit=true, no auto-retry.
	a, _ := newSendQueueTestApp(t)
	q := a.ensureSendQueue()
	q.sendFn = func(_ context.Context, _ hc.SendParams) (hc.SendResult, error) {
		return hc.SendResult{}, context.DeadlineExceeded
	}
	_, doneCh := a.enqueueSendMessage(ctx, "t2", "deploy step 4", "t7p", false, false)
	if doneCh == nil {
		t.Fatalf("expected immediate dispatch on unfocused t2")
	}
	drainPostedActions(t, a, 2*time.Second, func() bool {
		items, _ := a.listQueuedMessages("t2")
		return len(items) == 1 && items[0].NeedsManualAdmit
	})
	out := <-doneCh
	if out.OK || !out.Queued || !strings.Contains(out.HoldReason, "outcome unknown") {
		t.Fatalf("expected outcome-unknown timeout hold, got %+v", out)
	}
	if a.state.Toast == nil || a.state.Toast.IsError || !strings.Contains(a.state.Toast.Message, "outcome unknown") {
		t.Fatalf("expected non-error outcome-unknown toast, got %+v", a.state.Toast)
	}

	// L3: standalone Esc clears slashMenuSuspected but does NOT clear hasUnsentDraft.
	a.sendToFocused([]byte("partial prompt"))
	a.sendToFocused([]byte{0x1b})
	if !a.humanStateFor("t1").hasUnsentDraft {
		t.Fatalf("standalone Esc must preserve hasUnsentDraft")
	}

	// L4 & L5: Late start within 15s pops with visible toast; unrelated turn 10m later stays held!
	baseNow := time.Now()
	curNow := baseNow
	a2, _ := newSendQueueTestApp(t)
	q2 := a2.ensureSendQueue()
	q2.nowFn = func() time.Time { return curNow }
	var calls2 atomic.Int32
	q2.sendFn = func(_ context.Context, _ hc.SendParams) (hc.SendResult, error) {
		n := calls2.Add(1)
		if n == 1 || n == 3 {
			return hc.SendResult{Turn: uint64(n), Started: boolPtr(false), Status: strPtr("idle")}, nil
		}
		return hc.SendResult{Turn: uint64(n + 1), Started: boolPtr(true)}, nil
	}
	_, ch2 := a2.enqueueSendMessage(ctx, "t2", "slow-starting prompt", "t7p", false, false)
	if ch2 == nil {
		t.Fatalf("expected initial dispatch")
	}
	drainPostedActions(t, a2, 2*time.Second, func() bool {
		items, _ := a2.listQueuedMessages("t2")
		return len(items) == 1 && items[0].NeedsManualAdmit
	})
	// Queue a second message behind the held head.
	a2.enqueueSendMessage(ctx, "t2", "second message", "t7q", false, false)
	if a2.sendQueueCount("t2") != 2 {
		t.Fatalf("expected 2 messages queued, got %d", a2.sendQueueCount("t2"))
	}
	// 3s later, target transitions idle -> working with NO human keystroke -> late-started head pops with toast!
	curNow = baseNow.Add(3 * time.Second)
	workData, _ := json.Marshal(map[string]any{"status": map[string]any{"state": "working"}})
	a2.applySingleEvent(ctx, hc.EventNotification{Method: "event", Type: "status", Terminal: "t2", Data: workData})
	if a2.sendQueueCount("t2") != 1 {
		t.Fatalf("expected late-start (3s) working transition to auto-resolve head, remaining=%d", a2.sendQueueCount("t2"))
	}
	if a2.state.Toast == nil || !strings.Contains(a2.state.Toast.Message, "late turn start") {
		t.Fatalf("expected visible late-start toast, got %+v", a2.state.Toast)
	}
	// When target finishes working -> done, the second message delivers cleanly without duplicating the first!
	doneData, _ := json.Marshal(map[string]any{"status": map[string]any{"state": "done"}})
	a2.applySingleEvent(ctx, hc.EventNotification{Method: "event", Type: "status", Terminal: "t2", Data: doneData})
	drainPostedActions(t, a2, 2*time.Second, func() bool {
		return calls2.Load() == 2 && a2.sendQueueCount("t2") == 0
	})

	// L5: 10 minutes after Started==false, unrelated status->working and turn advance must NOT pop held head!
	curNow = baseNow.Add(1 * time.Minute)
	_, ch3 := a2.enqueueSendMessage(ctx, "t2", "must not drop 10m later", "t7p", false, false)
	if ch3 == nil {
		t.Fatalf("expected dispatch for L5 test")
	}
	drainPostedActions(t, a2, 2*time.Second, func() bool {
		items, _ := a2.listQueuedMessages("t2")
		return len(items) == 1 && items[0].NeedsManualAdmit
	})
	curNow = baseNow.Add(11 * time.Minute) // 10m after AttemptAt
	a2.applySingleEvent(ctx, hc.EventNotification{Method: "event", Type: "status", Terminal: "t2", Data: workData})
	turnData, _ := json.Marshal(map[string]any{"turn": 99, "state": "done"})
	a2.applySingleEvent(ctx, hc.EventNotification{Method: "event", Type: "turn", Terminal: "t2", Data: turnData})
	if items, _ := a2.listQueuedMessages("t2"); len(items) != 1 || !items[0].NeedsManualAdmit {
		t.Fatalf("expected unrelated 10m-later working/turn events to keep held message, got %+v", items)
	}
}

// r96e regressions:
//   - H1: SlashEscalated head auto-deescalates once slash hold clears (Esc / turn / clean VT),
//     delivering queued messages in strict FIFO order without needing --admit (while Started==false stays sticky).
//   - M1 Option (b): Attached live PaneVT showing positive clean empty prompt resolves keystroke-only
//     slashMenuSuspected after quietWindow (e.g. /clear, /model+pick), while detached panes and
//     unrecognized non-empty picker screens stay strictly held.
//   - RenderGen cache invalidates immediately when PaneVT content updates.
func TestSendQueueR96eEscalationDeescalatesAndCleanVTResolves(t *testing.T) {
	ctx := context.Background()

	// 1. H1: Escalate past 30s -> Esc + full real turn + new msg B -> both A and B deliver in FIFO order!
	t.Run("h1_escalated_slash_hold_deescalates_and_delivers_fifo", func(t *testing.T) {
		a, _ := newSendQueueTestApp(t)
		q := a.ensureSendQueue()
		baseNow := time.Now()
		curNow := baseNow
		q.nowFn = func() time.Time { return curNow }

		var mu sync.Mutex
		var delivered []string
		q.sendFn = func(_ context.Context, p hc.SendParams) (hc.SendResult, error) {
			mu.Lock()
			delivered = append(delivered, p.Text)
			n := len(delivered)
			mu.Unlock()
			return hc.SendResult{Turn: uint64(10 + n), Started: boolPtr(true)}, nil
		}

		a.sendToFocused([]byte("/model\r"))
		outA, _ := a.enqueueSendMessage(ctx, "t1", "msg-A", "t7p", false, false)
		if !outA.Queued {
			t.Fatalf("expected msg-A queued, got %+v", outA)
		}

		// Escalate past 30s slashMenuTTL.
		curNow = baseNow.Add(31 * time.Second)
		a.tryDrainAllSendQueues(ctx)
		items, _ := a.listQueuedMessages("t1")
		if len(items) != 1 || !items[0].NeedsManualAdmit || !items[0].SlashEscalated {
			t.Fatalf("expected SlashEscalated manual admit at +31s, got %+v", items)
		}

		// Human closes /model with Esc and runs a real turn (working -> done, turn 1 -> 2), then unfocuses.
		curNow = baseNow.Add(35 * time.Second)
		a.sendToFocused([]byte{0x1b})
		workData, _ := json.Marshal(map[string]any{"status": map[string]any{"state": "working"}})
		a.applySingleEvent(ctx, hc.EventNotification{Method: "event", Type: "status", Terminal: "t1", Data: workData})
		// Queue msg-B while working so we verify FIFO ordering (A then B).
		outB, _ := a.enqueueSendMessage(ctx, "t1", "msg-B", "t7q", false, false)
		if !outB.Queued {
			t.Fatalf("expected msg-B queued behind A, got %+v", outB)
		}
		curNow = baseNow.Add(10 * time.Minute)
		a.state.SwitchTab(1) // unfocus t1
		a.recomputeAndSync(ctx)
		doneData, _ := json.Marshal(map[string]any{"status": map[string]any{"state": "done"}})
		a.applySingleEvent(ctx, hc.EventNotification{Method: "event", Type: "status", Terminal: "t1", Data: doneData})
		turnData, _ := json.Marshal(map[string]any{"turn": 2, "state": "done"})
		a.applySingleEvent(ctx, hc.EventNotification{Method: "event", Type: "turn", Terminal: "t1", Data: turnData})

		drainPostedActions(t, a, 2*time.Second, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(delivered) == 2 && a.sendQueueCount("t1") == 0
		})
		mu.Lock()
		defer mu.Unlock()
		if len(delivered) != 2 || delivered[0] != "msg-A" || delivered[1] != "msg-B" {
			t.Fatalf("expected FIFO delivery [msg-A msg-B], got %v", delivered)
		}
	})

	// 2. H1 + M1(b): Escalated /model on attached VT -> human picks model (Enter) -> VT redraws clean "> "
	//    -> wakes after quietWindow, resolves slashMenuSuspected, de-escalates, and delivers automatically!
	t.Run("h1_m1b_escalated_model_pick_redraws_clean_vt_and_auto_delivers", func(t *testing.T) {
		a, _ := newSendQueueTestApp(t)
		q := a.ensureSendQueue()
		q.quietWindow = 35 * time.Millisecond
		q.slashMenuTTL = 70 * time.Millisecond

		var calls atomic.Int32
		q.sendFn = func(_ context.Context, _ hc.SendParams) (hc.SendResult, error) {
			calls.Add(1)
			return hc.SendResult{Turn: 2, Started: boolPtr(true)}, nil
		}

		vtPane := attachTestPaneVT(t, a, "t1", 80, 24,
			"Select Model\r\n❯ Gemini 2.5 Pro\r\n  Gemini 2.5 Flash\r\nEnter to select · Esc to cancel")
		a.sendToFocused([]byte("/model\r"))
		a.enqueueSendMessage(ctx, "t1", "after pick", "t7p", false, false)

		// Wait for TTL escalation (0 bytes typed).
		drainPostedActions(t, a, 2*time.Second, func() bool {
			items, _ := a.listQueuedMessages("t1")
			return len(items) == 1 && items[0].NeedsManualAdmit && items[0].SlashEscalated
		})
		if calls.Load() != 0 {
			t.Fatalf("expected 0 deliveries while picker open, got %d", calls.Load())
		}

		// Human presses Enter to select a model; PTY redraws clean "> " shortly afterward (no turn started).
		a.sendToFocused([]byte{'\r'})
		vtPane.Write([]byte("\x1b[2J\x1b[HModel switched.\r\n> "))

		// Single quiet-window wake sees clean empty prompt via RenderGen invalidation -> resolves & delivers!
		drainPostedActions(t, a, 2*time.Second, func() bool {
			return calls.Load() == 1 && a.sendQueueCount("t1") == 0
		})
	})

	// 3. M1 Option (b): /clear on attached VT with clean "> " (and hidden-cursor "❯ ") delivers after quietWindow.
	for _, tc := range []struct {
		name   string
		screen string
	}{
		{"visible_cursor_clean_prompt", "(conversation cleared)\r\n> "},
		{"hidden_cursor_ink_clean_prompt", "\x1b[?25l(conversation cleared)\r\n──────────────\r\n❯ \r\n──────────────\r\n? for shortcuts"},
	} {
		t.Run("m1b_clear_with_"+tc.name, func(t *testing.T) {
			a, _ := newSendQueueTestApp(t)
			q := a.ensureSendQueue()
			baseNow := time.Now()
			curNow := baseNow
			q.nowFn = func() time.Time { return curNow }

			var calls atomic.Int32
			q.sendFn = func(_ context.Context, _ hc.SendParams) (hc.SendResult, error) {
				calls.Add(1)
				return hc.SendResult{Turn: 2, Started: boolPtr(true)}, nil
			}

			attachTestPaneVT(t, a, "t1", 80, 24, tc.screen)
			a.sendToFocused([]byte("/clear\r"))
			a.state.SwitchTab(1) // unfocus
			a.recomputeAndSync(ctx)

			// Before quietWindow (at +5s): still held so any async picker has time to render.
			curNow = baseNow.Add(5 * time.Second)
			outEarly, doneEarly := a.enqueueSendMessage(ctx, "t1", "post-clear msg", "t7p", false, false)
			if !outEarly.Queued || doneEarly != nil || calls.Load() != 0 {
				t.Fatalf("expected hold before quietWindow after /clear, got out=%+v calls=%d", outEarly, calls.Load())
			}

			// At +16s (>= quietWindow): positive clean empty prompt resolves slashMenuSuspected and delivers!
			curNow = baseNow.Add(16 * time.Second)
			a.tryDrainAllSendQueues(ctx)
			drainPostedActions(t, a, 2*time.Second, func() bool {
				return calls.Load() == 1 && a.sendQueueCount("t1") == 0
			})

			// Fresh /clear + 5 minutes later -> immediate delivery with zero escalation!
			a.state.SwitchTab(0)
			curNow = baseNow.Add(1 * time.Minute)
			a.sendToFocused([]byte("/clear\r"))
			a.state.SwitchTab(1)
			curNow = baseNow.Add(6 * time.Minute)
			outLater, doneLater := a.enqueueSendMessage(ctx, "t1", "5m later msg", "t7p", false, false)
			if !outLater.OK || doneLater == nil {
				t.Fatalf("expected immediate delivery 5m after /clear on clean VT, got out=%+v", outLater)
			}
			drainPostedActions(t, a, 2*time.Second, func() bool {
				return calls.Load() == 2 && a.sendQueueCount("t1") == 0
			})
		})
	}

	// 4. M1 Option (b) negative safety checks: unrecognized picker (no empty prompt) & detached pane stay strictly held.
	t.Run("m1b_unrecognized_picker_and_detached_pane_stay_held", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			screen string // empty means detached (no PaneVT)
		}{
			{"unrecognized_nonempty_picker", "\x1b[?25lPick an option:\r\n❯ Option A\r\n  Option B"},
			{"blank_screen_no_prompt", "\x1b[?25lLoading..."},
			{"detached_no_vt", ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				a, _ := newSendQueueTestApp(t)
				q := a.ensureSendQueue()
				baseNow := time.Now()
				curNow := baseNow
				q.nowFn = func() time.Time { return curNow }

				var calls atomic.Int32
				q.sendFn = func(_ context.Context, _ hc.SendParams) (hc.SendResult, error) {
					calls.Add(1)
					return hc.SendResult{Turn: 2, Started: boolPtr(true)}, nil
				}

				if tc.screen != "" {
					attachTestPaneVT(t, a, "t1", 80, 24, tc.screen)
				}
				a.sendToFocused([]byte("/custom\r"))
				a.state.SwitchTab(1)
				curNow = baseNow.Add(5 * time.Minute)
				out, doneCh := a.enqueueSendMessage(ctx, "t1", "must hold", "t7p", false, false)
				if !out.Queued || doneCh != nil || calls.Load() != 0 {
					t.Fatalf("%s: expected strict hold without clean empty prompt, got out=%+v calls=%d", tc.name, out, calls.Load())
				}
				items, _ := a.listQueuedMessages("t1")
				if len(items) != 1 || !items[0].NeedsManualAdmit || !items[0].SlashEscalated {
					t.Fatalf("%s: expected SlashEscalated manual admit, got %+v", tc.name, items)
				}
			})
		}
	})

	// 5. RenderGen cache invalidates cleanly when PaneVT content transitions from "/model" to clean "> ".
	t.Run("vt_probe_cache_invalidates_on_render_gen", func(t *testing.T) {
		a, _ := newSendQueueTestApp(t)
		vtPane := attachTestPaneVT(t, a, "t1", 80, 24, "> /model")
		p1 := a.probeLiveVTSlash("t1")
		if p1.holdReason == "" || p1.cleanEmptyPrompt {
			t.Fatalf("expected slash hold on '> /model', got %+v", p1)
		}
		if cached, ok := a.ensureSendQueue().vtCache["t1"]; !ok || cached.renderGen != vtPane.RenderGen() {
			t.Fatalf("expected vtCache populated at gen=%d, got %+v (ok=%v)", vtPane.RenderGen(), cached, ok)
		}
		vtPane.Write([]byte("\x1b[2J\x1b[H> "))
		p2 := a.probeLiveVTSlash("t1")
		if p2.holdReason != "" || !p2.cleanEmptyPrompt || p2.renderGen == p1.renderGen {
			t.Fatalf("expected cache invalidation and cleanEmptyPrompt=true after VT redraw, got p1=%+v p2=%+v", p1, p2)
		}
	})
}

// Milestone 2: [✉ N] clickable badges (pane header, HERD sidebar, status bar + recomputeLayoutGeometry
// preservation), prefix+shift+i, Command Palette, Ship Menu, Pane Menu, and ModalInbox actions
// (Deliver, Deliver All, Copy, Discard, mouse click & wheel).
func TestSendQueueMilestone2BadgesModalAndMenus(t *testing.T) {
	ctx := context.Background()
	a, _ := newSendQueueTestApp(t)
	a.screen.SetSize(120, 36)
	q := a.ensureSendQueue()
	q.quietWindow = 5 * time.Second
	q.slashMenuTTL = 30 * time.Second

	var mu sync.Mutex
	var delivered []string
	q.sendFn = func(_ context.Context, p hc.SendParams) (hc.SendResult, error) {
		mu.Lock()
		delivered = append(delivered, p.Text)
		n := len(delivered)
		mu.Unlock()
		return hc.SendResult{Turn: uint64(10 + n), Started: boolPtr(true)}, nil
	}

	var copied string
	a.reportCopyFn = func(s string) { copied = s }

	// Hold 3 messages on focused t1 (slash menu open).
	a.sendToFocused([]byte("/model\r"))
	a.enqueueSendMessage(ctx, "t1", "first queued msg", "t7p", false, false)
	a.enqueueSendMessage(ctx, "t1", "second queued msg", "t7q", false, false)
	a.enqueueSendMessage(ctx, "t1", "third queued msg", "t85", false, false)
	if a.state.TerminalQueuedCount("t1") != 3 || a.state.TotalQueuedCount() != 3 {
		t.Fatalf("expected QueuedCounts synced to 3, got term=%d total=%d", a.state.TerminalQueuedCount("t1"), a.state.TotalQueuedCount())
	}

	// Render frame so hitboxes (PaneInboxHits, SidebarAgentInboxRects, StatusInboxRect) populate.
	a.renderNow()
	if len(a.geom.PaneInboxHits) != 1 || a.geom.PaneInboxHits[0].TerminalAddr != "t1" {
		t.Fatalf("expected PaneInboxHits for t1, got %+v", a.geom.PaneInboxHits)
	}
	if a.geom.StatusInboxRect.Empty() {
		t.Fatalf("expected StatusInboxRect populated")
	}

	// recomputeLayoutGeometry must preserve StatusInboxRect.
	savedStatusRect := a.geom.StatusInboxRect
	a.recomputeLayoutGeometry()
	if a.geom.StatusInboxRect != savedStatusRect {
		t.Fatalf("expected recomputeLayoutGeometry to preserve StatusInboxRect %+v, got %+v", savedStatusRect, a.geom.StatusInboxRect)
	}

	// 1. Clicking pane header [✉ 3] opens ModalInbox filtered to t1.
	ph := a.geom.PaneInboxHits[0].Rect
	a.handleMouse(ctx, tcell.NewEventMouse(ph.X+1, ph.Y, tcell.Button1, tcell.ModNone))
	a.handleMouse(ctx, tcell.NewEventMouse(ph.X+1, ph.Y, tcell.ButtonNone, tcell.ModNone))
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalInbox || a.state.Modal.Inbox == nil || a.state.Modal.Inbox.FilterTarget != "t1" {
		t.Fatalf("expected pane [✉ 3] click to open ModalInbox filtered to t1, got %+v", a.state.Modal)
	}
	if len(a.state.Modal.Inbox.Items) != 3 {
		t.Fatalf("expected 3 items in ModalInbox, got %d", len(a.state.Modal.Inbox.Items))
	}

	// 2. Render ModalInbox, test mouse wheel & row click selection + Copy ('c' & button) + Discard ('x').
	a.renderNow()
	a.handleMouse(ctx, tcell.NewEventMouse(a.geom.Modal.Box.X+4, a.geom.Modal.Box.Y+3, tcell.WheelDown, tcell.ModNone))
	if a.state.Modal.Inbox.Selected != 1 {
		t.Fatalf("expected wheel down to select row 1, got %d", a.state.Modal.Inbox.Selected)
	}
	// Click row 2 directly, then click row 1 directly.
	if len(a.geom.Modal.Rows) < 3 {
		t.Fatalf("expected 3 clickable rows in ModalInbox, got %d", len(a.geom.Modal.Rows))
	}
	r2 := a.geom.Modal.Rows[2].Rect
	a.handleMouse(ctx, tcell.NewEventMouse(r2.X+2, r2.Y, tcell.Button1, tcell.ModNone))
	a.handleMouse(ctx, tcell.NewEventMouse(r2.X+2, r2.Y, tcell.ButtonNone, tcell.ModNone))
	if a.state.Modal.Inbox.Selected != 2 {
		t.Fatalf("expected clicking row 2 to select index 2, got %d", a.state.Modal.Inbox.Selected)
	}
	r1 := a.geom.Modal.Rows[1].Rect
	a.handleMouse(ctx, tcell.NewEventMouse(r1.X+2, r1.Y, tcell.Button1, tcell.ModNone))
	a.handleMouse(ctx, tcell.NewEventMouse(r1.X+2, r1.Y, tcell.ButtonNone, tcell.ModNone))
	if a.state.Modal.Inbox.Selected != 1 {
		t.Fatalf("expected clicking row 1 to select index 1, got %d", a.state.Modal.Inbox.Selected)
	}
	// Click [c] Copy button chip directly to verify mouse button dispatch.
	var copyBtn ui.ModalButtonHit
	for _, b := range a.geom.Modal.Buttons {
		if b.ID == "inbox:copy" {
			copyBtn = b
			break
		}
	}
	if copyBtn.Rect.Empty() {
		t.Fatalf("missing inbox:copy button in ModalInbox: %+v", a.geom.Modal.Buttons)
	}
	a.handleMouse(ctx, tcell.NewEventMouse(copyBtn.Rect.X+1, copyBtn.Rect.Y, tcell.Button1, tcell.ModNone))
	a.handleMouse(ctx, tcell.NewEventMouse(copyBtn.Rect.X+1, copyBtn.Rect.Y, tcell.ButtonNone, tcell.ModNone))
	if copied != "second queued msg" {
		t.Fatalf("expected inbox:copy chip to copy second queued msg, got %q", copied)
	}
	// L1: Backspace and Delete must NOT discard a queued message accidentally; only explicit 'x' / Discard chip discards.
	a.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyBackspace2, 0, tcell.ModNone))
	a.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyDelete, 0, tcell.ModNone))
	if a.state.TerminalQueuedCount("t1") != 3 || len(a.state.Modal.Inbox.Items) != 3 {
		t.Fatalf("expected Backspace/Delete not to discard queued items, counts=%d modal=%d", a.state.TerminalQueuedCount("t1"), len(a.state.Modal.Inbox.Items))
	}
	// Discard selected ("second queued msg") via 'x'.
	a.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'x', tcell.ModNone))
	if a.state.TerminalQueuedCount("t1") != 2 || len(a.state.Modal.Inbox.Items) != 2 {
		t.Fatalf("expected discard to leave 2 queued items, counts=%d modal=%d", a.state.TerminalQueuedCount("t1"), len(a.state.Modal.Inbox.Items))
	}
	// N1: inboxAdmitHint uses active keymap binding when bound and falls back to CLI hint when unbound.
	if got := a.inboxAdmitHint("t1"); !strings.Contains(got, "prefix+shift+i") || !strings.Contains(got, "ship send --admit t1") {
		t.Fatalf("expected bound inboxAdmitHint with prefix+shift+i, got %q", got)
	}
	savedKM := a.keymap
	a.keymap = &config.Keymap{ByAction: map[config.Action][]string{}}
	if got := a.inboxAdmitHint("t1"); got != "run: ship send --admit t1" {
		t.Fatalf("expected unbound inboxAdmitHint fallback, got %q", got)
	}
	a.keymap = savedKM
	// Close ModalInbox via Esc.
	a.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))
	if a.state.Modal != nil {
		t.Fatalf("expected Esc to close ModalInbox")
	}

	// 3. Clicking StatusInboxRect toggles ModalInbox open and closed.
	a.renderNow()
	sr := a.geom.StatusInboxRect
	a.handleMouse(ctx, tcell.NewEventMouse(sr.X+1, sr.Y, tcell.Button1, tcell.ModNone))
	a.handleMouse(ctx, tcell.NewEventMouse(sr.X+1, sr.Y, tcell.ButtonNone, tcell.ModNone))
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalInbox {
		t.Fatalf("expected StatusInboxRect click to open ModalInbox, got %+v", a.state.Modal)
	}
	a.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))

	// 4. prefix+shift+i (ActionOpenInbox) toggles ModalInbox open & closed.
	a.executeBinding(ctx, config.Binding{Action: config.ActionOpenInbox})
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalInbox {
		t.Fatalf("expected ActionOpenInbox to open ModalInbox, got %+v", a.state.Modal)
	}
	a.executeBinding(ctx, config.Binding{Action: config.ActionOpenInbox})
	if a.state.Modal != nil {
		t.Fatalf("expected second ActionOpenInbox to toggle ModalInbox closed")
	}

	// 5. Command Palette contains cmd:open_inbox and opens ModalInbox.
	pItems := a.buildPaletteItems("inbox")
	foundCmd := false
	for _, it := range pItems {
		if it.ID == "cmd:open_inbox" {
			foundCmd = true
			a.executePaletteItem(ctx, it)
			break
		}
	}
	if !foundCmd || a.state.Modal == nil || a.state.Modal.Kind != state.ModalInbox {
		t.Fatalf("expected cmd:open_inbox in palette to open ModalInbox (found=%v modal=%+v)", foundCmd, a.state.Modal)
	}
	a.state.Modal = nil

	// 6. Ship Menu (menu:inbox) opens ModalInbox.
	a.openShipMenuModal()
	shipItems := ui.BuildShipMenuItemsForViewport(a.state, false)
	for i, it := range shipItems {
		if it.ID == "menu:inbox" {
			a.executeShipMenuItem(ctx, i)
			break
		}
	}
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalInbox {
		t.Fatalf("expected Ship Menu menu:inbox to open ModalInbox, got %+v", a.state.Modal)
	}
	a.state.Modal = nil

	// 7. Pane Menu (pane:inbox) opens ModalInbox filtered to selected pane.
	a.openPaneListModal(0)
	a.handlePaneListModalAction(ctx, a.state.Modal, "pane:inbox")
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalInbox || a.state.Modal.Inbox.FilterTarget != "t1" {
		t.Fatalf("expected Pane Menu pane:inbox to open ModalInbox for t1, got %+v", a.state.Modal)
	}

	// 8. Press 'a' (Deliver all for pane) -> clears slashMenuSuspected, closes modal (focused pane), delivers remaining 2 in FIFO order!
	a.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'a', tcell.ModNone))
	if a.state.Modal != nil {
		t.Fatalf("expected Deliver All on focused pane to close ModalInbox")
	}
	drainPostedActions(t, a, 2*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(delivered) == 2 && a.state.TotalQueuedCount() == 0
	})
	mu.Lock()
	defer mu.Unlock()
	if len(delivered) != 2 || delivered[0] != "first queued msg" || delivered[1] != "third queued msg" {
		t.Fatalf("expected FIFO delivery [first queued msg, third queued msg], got %v", delivered)
	}
	if a.humanStateFor("t1").slashMenuSuspected {
		t.Fatalf("expected Deliver All to clear slashMenuSuspected")
	}
}

// r97c UX guard: inside ModalInbox, normal Deliver (Enter/d/click inbox:deliver) and Deliver All
// (a/click inbox:deliver_all) refuse to paste while target PaneVT still shows "> /model" (or a
// detached pane still has an unsent "/" draft), keeping ModalInbox open with a warning toast;
// uppercase D / A force-deliver immediately.
func TestSendQueueModalInboxSlashGuardAndForceDeliver(t *testing.T) {
	ctx := context.Background()
	a, _ := newSendQueueTestApp(t)
	a.screen.SetSize(120, 36)
	q := a.ensureSendQueue()
	q.quietWindow = 5 * time.Second
	q.slashMenuTTL = 30 * time.Second

	var mu sync.Mutex
	var delivered []string
	q.sendFn = func(_ context.Context, p hc.SendParams) (hc.SendResult, error) {
		mu.Lock()
		delivered = append(delivered, p.Text)
		n := len(delivered)
		mu.Unlock()
		return hc.SendResult{Turn: uint64(20 + n), Started: boolPtr(true)}, nil
	}

	attachTestPaneVT(t, a, "t1", 80, 24, "Antigravity ready.\r\n> /model")
	a.enqueueSendMessage(ctx, "t1", "first guarded msg", "t7p", false, false)
	a.enqueueSendMessage(ctx, "t1", "second guarded msg", "t7q", false, false)
	a.openInboxModal("t1", false)
	a.renderNow()

	// Enter, d, a, and clicking inbox:deliver / inbox:deliver_all must all be blocked while "> /model" is on PaneVT.
	a.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
	a.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'd', tcell.ModNone))
	if a.state.Toast == nil || !a.state.Toast.IsError || !strings.Contains(a.state.Toast.Message, "press D to force deliver") {
		t.Fatalf("expected warning toast mentioning 'press D to force deliver', got %+v", a.state.Toast)
	}
	a.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'a', tcell.ModNone))
	if a.state.Toast == nil || !a.state.Toast.IsError || !strings.Contains(a.state.Toast.Message, "press A to force deliver all") {
		t.Fatalf("expected warning toast mentioning 'press A to force deliver all', got %+v", a.state.Toast)
	}
	for _, btnID := range []string{"inbox:deliver", "inbox:deliver_all"} {
		for _, b := range a.geom.Modal.Buttons {
			if b.ID == btnID {
				a.handleMouse(ctx, tcell.NewEventMouse(b.Rect.X+1, b.Rect.Y, tcell.Button1, tcell.ModNone))
				a.handleMouse(ctx, tcell.NewEventMouse(b.Rect.X+1, b.Rect.Y, tcell.ButtonNone, tcell.ModNone))
				break
			}
		}
	}
	if a.state.Modal == nil || a.state.Modal.Kind != state.ModalInbox {
		t.Fatalf("expected ModalInbox to stay open when slash guard blocks delivery")
	}
	if a.state.TerminalQueuedCount("t1") != 2 {
		t.Fatalf("expected both messages retained while guarded, got %d", a.state.TerminalQueuedCount("t1"))
	}
	mu.Lock()
	if len(delivered) != 0 {
		t.Fatalf("expected 0 deliveries while guarded, got %v", delivered)
	}
	mu.Unlock()

	// Uppercase D force-delivers the selected message immediately and closes ModalInbox (focused pane).
	a.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'D', tcell.ModShift))
	if a.state.Modal != nil {
		t.Fatalf("expected uppercase D force deliver on focused pane to close ModalInbox")
	}
	drainPostedActions(t, a, 2*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(delivered) == 1 && a.state.TerminalQueuedCount("t1") == 1
	})

	// Re-open ModalInbox and verify uppercase A force-delivers remaining message even while "> /model" is still on VT.
	a.openInboxModal("t1", false)
	a.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'A', tcell.ModShift))
	if a.state.Modal != nil {
		t.Fatalf("expected uppercase A force deliver all on focused pane to close ModalInbox")
	}
	drainPostedActions(t, a, 2*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(delivered) == 2 && a.state.TerminalQueuedCount("t1") == 0
	})
	mu.Lock()
	if len(delivered) != 2 || delivered[0] != "first guarded msg" || delivered[1] != "second guarded msg" {
		t.Fatalf("unexpected force-delivered messages: %v", delivered)
	}
	mu.Unlock()

	// Detached pane with unsent "/" draft also guards normal d/a until uppercase D/A is pressed.
	a2, _ := newSendQueueTestApp(t)
	q2 := a2.ensureSendQueue()
	var calls2 atomic.Int32
	q2.sendFn = func(_ context.Context, _ hc.SendParams) (hc.SendResult, error) {
		calls2.Add(1)
		return hc.SendResult{Turn: 2, Started: boolPtr(true)}, nil
	}
	a2.sendToFocused([]byte("/model"))
	a2.enqueueSendMessage(ctx, "t1", "detached slash msg", "t7p", false, false)
	a2.openInboxModal("t1", false)
	a2.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'd', tcell.ModNone))
	if calls2.Load() != 0 || a2.state.Modal == nil || a2.state.TerminalQueuedCount("t1") != 1 {
		t.Fatalf("expected detached unsent '/' draft to block normal 'd' deliver")
	}
	a2.handleModalKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'D', tcell.ModShift))
	drainPostedActions(t, a2, 2*time.Second, func() bool {
		return calls2.Load() == 1 && a2.state.TerminalQueuedCount("t1") == 0
	})
}

// gh#77: EffectiveTerminalStatus translates seen "done" into UI "idle", but herdr-core checks
// params.If="idle" strictly against raw t.Status.State. dispatchHeadSend must omit params.If
// for seen "done" agents while keeping params.If="idle" for genuinely raw "idle" agents.
func TestSendQueueSeenDoneOmitsIfIdleAndDeliversFirstAttempt(t *testing.T) {
	ctx := context.Background()
	a, _ := newSendQueueTestApp(t)
	a.windowFocused = true
	q := a.ensureSendQueue()

	var mu sync.Mutex
	var seenParams []hc.SendParams
	q.sendFn = func(_ context.Context, p hc.SendParams) (hc.SendResult, error) {
		mu.Lock()
		seenParams = append(seenParams, p)
		n := len(seenParams)
		mu.Unlock()
		return hc.SendResult{Turn: uint64(10 + n), Started: boolPtr(true)}, nil
	}

	// 1. Focused agent with raw status "done" and herdr.seen == Turn (UI reports "idle").
	a.state.Terminals["t1"].Status = &hc.Status{State: "done"}
	a.state.Terminals["t1"].Turn = 7
	a.state.Terminals["t1"].Labels = map[string]string{"herdr.seen": "7"}
	if uiSt, _, _, _ := a.state.TerminalStatus("t1"); uiSt != "idle" {
		t.Fatalf("expected UI TerminalStatus to translate seen done -> idle, got %q", uiSt)
	}
	_, doneCh := a.enqueueSendMessage(ctx, "t1", "hello seen done", "t7p", false, false)
	if doneCh == nil {
		t.Fatalf("expected immediate dispatch on seen done agent past quiet window")
	}
	drainPostedActions(t, a, 2*time.Second, func() bool {
		return a.state.TerminalQueuedCount("t1") == 0
	})
	out := <-doneCh
	if !out.OK || !out.Delivered || out.Queued {
		t.Fatalf("expected 1st-attempt delivery on seen done agent, got %+v", out)
	}

	// 2. Genuinely raw "idle" agent still sends params.If == "idle".
	a.state.Terminals["t1"].Status = &hc.Status{State: "idle"}
	_, doneCh2 := a.enqueueSendMessage(ctx, "t1", "hello raw idle", "t7p", false, false)
	if doneCh2 == nil {
		t.Fatalf("expected immediate dispatch on raw idle agent")
	}
	drainPostedActions(t, a, 2*time.Second, func() bool {
		return a.state.TerminalQueuedCount("t1") == 0
	})
	<-doneCh2

	mu.Lock()
	defer mu.Unlock()
	if len(seenParams) != 2 {
		t.Fatalf("expected 2 send calls, got %d", len(seenParams))
	}
	if seenParams[0].If != "" {
		t.Fatalf("expected params.If==\"\" for seen done agent, got %q", seenParams[0].If)
	}
	if seenParams[1].If != "idle" {
		t.Fatalf("expected params.If==\"idle\" for raw idle agent, got %q", seenParams[1].If)
	}
}

// gh#77: When blocked or status_mismatch occurs on a focused terminal whose quiet window
// (lastKeyAt + quiet) is already in the past, scheduleSendQueueWake must NOT arm a 20ms
// wake timer or spin retrying terminal.send.
func TestSendQueueStatusMismatchExpiredQuietDoesNotSpinTimer(t *testing.T) {
	for _, errKind := range []string{"status_mismatch", "blocked"} {
		t.Run(errKind, func(t *testing.T) {
			ctx := context.Background()
			a, _ := newSendQueueTestApp(t)
			a.windowFocused = true
			q := a.ensureSendQueue()
			q.quietWindow = 5 * time.Second
			now := time.Now()
			q.nowFn = func() time.Time { return now }

			// Simulate a keystroke well past the quiet window on the focused terminal.
			a.state.Terminals["t1"].Status = &hc.Status{State: "idle"}
			hs := a.humanStateFor("t1")
			hs.lastKeyAt = now.Add(-q.quietWindow - 5*time.Second)

			var calls atomic.Int32
			q.sendFn = func(_ context.Context, _ hc.SendParams) (hc.SendResult, error) {
				calls.Add(1)
				return hc.SendResult{}, &hc.RPCError{
					Code:    -32000,
					Message: errKind,
					Data:    hc.RPCErrorData{Kind: errKind},
				}
			}

			_, doneCh := a.enqueueSendMessage(ctx, "t1", "no spin please", "t7p", false, false)
			if doneCh == nil {
				t.Fatalf("expected initial dispatch")
			}
			drainPostedActions(t, a, 2*time.Second, func() bool {
				items, _ := a.listQueuedMessages("t1")
				return len(items) == 1 && items[0].Attempts == 1
			})
			out := <-doneCh
			if !out.OK || out.Delivered || !out.Queued || out.HoldReason != "target busy/blocked" {
				t.Fatalf("expected held busy/blocked outcome, got %+v", out)
			}
			if q.timer != nil {
				t.Fatalf("expected q.timer == nil after %s with expired quiet window", errKind)
			}

			// Verify no 20ms timer loop re-dispatches terminal.send.
			deadline := time.Now().Add(150 * time.Millisecond)
			for time.Now().Before(deadline) {
				a.postMu.Lock()
				batch := a.postQueue
				a.postQueue = nil
				a.postMu.Unlock()
				for _, fn := range batch {
					fn()
				}
				time.Sleep(10 * time.Millisecond)
			}
			if got := calls.Load(); got != 1 {
				t.Fatalf("expected Attempts==1 with zero retry spin, got %d calls", got)
			}
			if q.timer != nil {
				t.Fatalf("expected q.timer to remain nil, got active timer")
			}
			items, _ := a.listQueuedMessages("t1")
			if len(items) != 1 || items[0].Attempts != 1 {
				t.Fatalf("expected single held item with Attempts==1, got %+v", items)
			}
		})
	}
}
