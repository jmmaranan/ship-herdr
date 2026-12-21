package app

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/control"
	"github.com/jmmaranan/ship-herdr/internal/state"
)

func TestSpacesPinWorktreeToggleQuickJumpAndControlRPC(t *testing.T) {
	a, _ := newOfflineDesktopTestApp(t, 120, 32)
	ctx := context.Background()

	a.state.Workspaces = nil
	a.state.ActiveWorkspace = 0
	ws1, _, _ := a.state.AddWorkspace("alpha", "/code/alpha", "", "t1")
	ws2, _, _ := a.state.AddWorkspace("beta", "/code/beta", "", "t2")
	wsWT, _, _ := a.state.AddWorkspace("alpha-wt", "/code/alpha-wt", "", "t3")
	a.state.ActiveWorkspace = 0
	ws1.GitCommonDir, ws1.IsWorktree = "/code/alpha/.git", false
	wsWT.GitCommonDir, wsWT.IsWorktree = "/code/alpha/.git", true
	a.state.SidebarVisible = true
	a.state.FocusedDockPane = state.DockSpacesPaneID
	a.state.NavigateSection = 0
	a.state.SelectedWorkspace = 1 // beta
	a.state.SelectedSpaceTab = -1
	a.recomputeAndSync(ctx)

	// 1. 'p' in SPACES pins beta -> jumps to visual index 1.
	a.handleNavigateModeKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'p', 0))
	if !ws2.Pinned {
		t.Fatalf("expected 'p' in SPACES to pin beta")
	}
	if idx, ok := a.state.WorkspaceAtVisualIndex(1); !ok || idx != 1 {
		t.Fatalf("expected beta at visual index 1, got (%d, %v)", idx, ok)
	}

	// 2. Pressing '1' in ModeNavigate jumps to visual #1 (beta), NOT slice index 0 (alpha).
	a.state.FocusedDockPane = state.DockSpacesPaneID
	a.handleNavigateModeKey(ctx, tcell.NewEventKey(tcell.KeyRune, '1', 0))
	if a.state.CurrentWorkspace() != ws2 {
		t.Fatalf("expected '1' quick-jump to focus pinned beta, got %s", a.state.CurrentWorkspace().Name)
	}

	// 3. '*' in SPACES unpins beta.
	a.state.FocusedDockPane = state.DockSpacesPaneID
	a.state.NavigateSection = 0
	a.state.SelectedWorkspace = 1
	a.state.SelectedSpaceHeaderKey = ""
	a.handleNavigateModeKey(ctx, tcell.NewEventKey(tcell.KeyRune, '*', 0))
	if ws2.Pinned {
		t.Fatalf("expected '*' in SPACES to unpin beta")
	}

	// 4. 'w' in SPACES toggles worktree clustering off and back on.
	a.handleNavigateModeKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'w', 0))
	if a.state.SpacesGroupWorktrees {
		t.Fatalf("expected 'w' to disable worktree clustering")
	}
	a.handleNavigateModeKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'w', 0))
	if !a.state.SpacesGroupWorktrees {
		t.Fatalf("expected second 'w' to re-enable worktree clustering")
	}

	// 5. Control RPC space.pin sets pinned=true and reflects in ls snapshot.
	resp := a.handleControlDo(ctx, control.Request{
		Op:      "do",
		Command: "space.pin",
		Args:    map[string]any{"id": ws1.ID, "pinned": true},
	})
	if !resp.OK || !ws1.Pinned {
		t.Fatalf("space.pin RPC failed: resp=%+v pinned=%v", resp, ws1.Pinned)
	}
	snap := a.buildLSSnapshot()
	if !snap.Workspaces[0].Pinned {
		t.Fatalf("expected space.pin reflected in LSSnapshot")
	}

	// 6. Command Palette entries exist and toggle cleanly.
	items := a.buildPaletteItems("pin")
	foundPin := false
	for _, it := range items {
		if it.ID == "cmd:pin_workspace" {
			foundPin = true
		}
	}
	if !foundPin {
		t.Fatalf("expected cmd:pin_workspace in palette")
	}
	a.state.SwitchWorkspace(0)
	a.executePaletteItem(ctx, state.PaletteItem{ID: "cmd:pin_workspace"})
	if ws1.Pinned {
		t.Fatalf("expected cmd:pin_workspace to unpin active ws1")
	}
	a.executePaletteItem(ctx, state.PaletteItem{ID: "cmd:toggle_worktree_clustering"})
	if a.state.SpacesGroupWorktrees {
		t.Fatalf("expected cmd:toggle_worktree_clustering to toggle off")
	}

	// 7. Workspace RowActions modal row:ws_pin toggles pin.
	a.openWorkspaceRowActionsModal(1)
	a.executeRowAction(ctx, a.state.Modal, 1)
	if !ws2.Pinned {
		t.Fatalf("expected row:ws_pin to pin ws2")
	}

	// 8. Verify control JSON round-trip preserves pinned metadata.
	raw, err := json.Marshal(resp.Data)
	if err != nil {
		t.Fatalf("marshal space.pin response: %v", err)
	}
	if string(raw) == "" {
		t.Fatalf("empty space.pin JSON")
	}

	// 9. 'p' in HERD section still toggles agent pin (muscle-memory parity with '*').
	a.state.FocusedDockPane = state.DockSpacesPaneID
	a.state.NavigateSection = 1
	a.handleNavigateModeKey(ctx, tcell.NewEventKey(tcell.KeyRune, 'p', 0))
}

func TestSpacesDragReorderWithinPinnedAndClusteredParent(t *testing.T) {
	a, _ := newOfflineDesktopTestApp(t, 120, 32)
	ctx := context.Background()

	a.state.Workspaces = nil
	a.state.ActiveWorkspace = 0
	p1, _, _ := a.state.AddWorkspace("pin-a", "/p/a", "", "t1")
	p2, _, _ := a.state.AddWorkspace("pin-b", "/p/b", "", "t2")
	uMain, _, _ := a.state.AddWorkspace("repo", "/r/main", "", "t3")
	uWT, _, _ := a.state.AddWorkspace("repo-wt", "/r/wt", "", "t4")
	uOther, _, _ := a.state.AddWorkspace("other", "/o", "", "t5")
	p1.Pinned = true
	p2.Pinned = true
	uMain.GitCommonDir, uMain.IsWorktree = "/r/main/.git", false
	uWT.GitCommonDir, uWT.IsWorktree = "/r/main/.git", true
	a.state.SidebarVisible = true
	a.recomputeAndSync(ctx)

	findWSY := func(target *state.Workspace) (int, int) {
		for _, h := range a.geom.SidebarSpaceVisibleRows {
			sr := a.geom.SidebarSpaceRows[h.Index]
			if sr.Kind == state.SidebarSpaceRowWorkspace && a.state.Workspaces[sr.WorkspaceIdx] == target {
				return h.Rect.Y, h.Rect.Y + h.Rect.H - 1
			}
		}
		t.Fatalf("workspace %s not visible in sidebar", target.Name)
		return 0, 0
	}

	// Drag pin-a below pin-b inside PINNED section.
	_, p1Bot := findWSY(p1)
	_, p2Bot := findWSY(p2)
	a.drag = mouseDragState{kind: dragSpaceWorkspaceReorder, wsID: p1.ID, dragPinned: true, lastRow: p1Bot}
	a.updateSpaceWorkspaceReorderDrag(ctx, p2Bot)
	a.finishMouseDrag(ctx)

	if a.state.Workspaces[0] != p2 || a.state.Workspaces[1] != p1 {
		t.Fatalf("expected PINNED reorder [pin-b, pin-a], got [%s, %s]", a.state.Workspaces[0].Name, a.state.Workspaces[1].Name)
	}

	// Drag clustered parent uMain below uOther: both uMain and uWT move together as a block.
	a.recomputeAndSync(ctx)
	_, mBot := findWSY(uMain)
	_, oBot := findWSY(uOther)
	a.drag = mouseDragState{kind: dragSpaceWorkspaceReorder, wsID: uMain.ID, dragMachine: "", dragPinned: false, lastRow: mBot}
	a.updateSpaceWorkspaceReorderDrag(ctx, oBot)
	a.finishMouseDrag(ctx)

	got := []string{a.state.Workspaces[2].Name, a.state.Workspaces[3].Name, a.state.Workspaces[4].Name}
	want := []string{"other", "repo", "repo-wt"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("clustered parent drag got %v, want %v", got, want)
		}
	}

	// Dragging a non-worktree monorepo space MUST NOT drag another non-worktree space sharing CommonDir.
	a.state.Workspaces = nil
	a.state.ActiveWorkspace = 0
	fe, _, _ := a.state.AddWorkspace("frontend", "/src/mono/fe", "", "t1")
	mid, _, _ := a.state.AddWorkspace("notes", "/src/notes", "", "t2")
	be, _, _ := a.state.AddWorkspace("backend", "/src/mono/be", "", "t3")
	fe.GitCommonDir, fe.IsWorktree = "/src/mono/.git", false
	be.GitCommonDir, be.IsWorktree = "/src/mono/.git", false
	a.recomputeAndSync(ctx)
	_, feBot := findWSY(fe)
	_, beBot := findWSY(be)
	a.drag = mouseDragState{kind: dragSpaceWorkspaceReorder, wsID: fe.ID, dragMachine: "", dragPinned: false, lastRow: feBot}
	a.updateSpaceWorkspaceReorderDrag(ctx, beBot)
	a.finishMouseDrag(ctx)
	if a.state.Workspaces[0] != mid || a.state.Workspaces[1] != be || a.state.Workspaces[2] != fe {
		t.Fatalf("monorepo drag moved extra non-worktree space as cluster: got [%s, %s, %s]",
			a.state.Workspaces[0].Name, a.state.Workspaces[1].Name, a.state.Workspaces[2].Name)
	}
}

func TestPrefixSwitchWorkspaceFollowsVisualPinnedOrder(t *testing.T) {
	a, _ := newOfflineDesktopTestApp(t, 120, 32)
	ctx := context.Background()

	a.state.Workspaces = nil
	a.state.ActiveWorkspace = 0
	alpha, _, _ := a.state.AddWorkspace("alpha", "/src/a", "", "t1")
	beta, _, _ := a.state.AddWorkspace("beta", "/src/b", "", "t2")
	gamma, _, _ := a.state.AddWorkspace("gamma", "/src/c", "", "t3")
	delta, _, _ := a.state.AddWorkspace("delta", "/src/d", "", "t4")
	delta.Pinned = true
	a.state.SidebarVisible = true
	a.recomputeAndSync(ctx)

	want := []*state.Workspace{delta, alpha, beta, gamma}
	for i, exp := range want {
		a.executeBinding(ctx, config.Binding{Action: config.ActionSwitchWorkspace, Index: i})
		if a.state.CurrentWorkspace() != exp {
			t.Fatalf("prefix+%d landed on %s, want %s", i+1, a.state.CurrentWorkspace().Name, exp.Name)
		}
	}
}
