package state

import (
	"encoding/json"
	"testing"

	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/workspace"
)

func TestSpacesPinnedFocusGroupLocalAndRemote(t *testing.T) {
	st := NewAppState()
	wsA, _, _ := st.AddWorkspace("alpha", "/repo/a", "", "t1")
	wsB, _, _ := st.AddWorkspace("beta", "/repo/b", "", "t2")
	wsC, _, _ := st.AddWorkspace("gamma", "/repo/c", "", "t3")

	// 0 pinned: zero clutter, no section headers.
	rows0 := st.SidebarSpaceRows()
	if len(rows0) != 3 {
		t.Fatalf("expected 3 flat rows with 0 pinned, got %d (%+v)", len(rows0), rows0)
	}
	for i, r := range rows0 {
		if r.Kind != SidebarSpaceRowWorkspace || r.VisualIndex != i+1 {
			t.Fatalf("row %d unexpected: %+v", i, r)
		}
	}

	// Pin wsC (index 2): PINNED (1) at top, SPACES (2) below, no duplicates, visual order C=1, A=2, B=3.
	if pinned, ok := st.ToggleWorkspacePinned(2); !ok || !pinned {
		t.Fatalf("expected wsC pinned")
	}
	rows1 := st.SidebarSpaceRows()
	if len(rows1) != 5 {
		t.Fatalf("expected 5 rows (PINNED hdr + C + SPACES hdr + A + B), got %d (%+v)", len(rows1), rows1)
	}
	if rows1[0].Kind != SidebarSpaceRowSectionHeader || rows1[0].SectionTitle != "PINNED" || rows1[0].SectionCount != 1 {
		t.Fatalf("row 0 want PINNED (1), got %+v", rows1[0])
	}
	if rows1[1].WorkspaceIdx != 2 || !rows1[1].IsPinned || rows1[1].VisualIndex != 1 {
		t.Fatalf("row 1 want pinned gamma VisualIndex=1, got %+v", rows1[1])
	}
	if rows1[2].Kind != SidebarSpaceRowSectionHeader || rows1[2].SectionTitle != "SPACES" || rows1[2].SectionCount != 2 {
		t.Fatalf("row 2 want SPACES (2), got %+v", rows1[2])
	}
	if rows1[3].WorkspaceIdx != 0 || rows1[3].VisualIndex != 2 || rows1[4].WorkspaceIdx != 1 || rows1[4].VisualIndex != 3 {
		t.Fatalf("unexpected lower rows: %+v %+v", rows1[3], rows1[4])
	}
	if idx, ok := st.WorkspaceAtVisualIndex(1); !ok || idx != 2 {
		t.Fatalf("WorkspaceAtVisualIndex(1) = (%d, %v), want (2, true)", idx, ok)
	}
	if idx, ok := st.WorkspaceAtVisualIndex(2); !ok || idx != 0 {
		t.Fatalf("WorkspaceAtVisualIndex(2) = (%d, %v), want (0, true)", idx, ok)
	}

	// Collapsing SPACES (M) enables Focus Mode: only PINNED (1) + gamma + collapsed SPACES (2) header remain.
	st.ToggleSidebarGroupCollapse(SpaceUnpinnedGroupKey)
	focusRows := st.SidebarSpaceRows()
	if len(focusRows) != 3 {
		t.Fatalf("Focus Mode expected 3 rows, got %d (%+v)", len(focusRows), focusRows)
	}
	if focusRows[2].SectionTitle != "SPACES" || !focusRows[2].Collapsed {
		t.Fatalf("expected collapsed SPACES header, got %+v", focusRows[2])
	}
	st.ToggleSidebarGroupCollapse(SpaceUnpinnedGroupKey)

	// Add a remote workspace and pin it: remote pinned moves out of its machine section.
	wsR, _, _ := st.AddWorkspace("prod", "/srv/app", "vps", "t4")
	wsR.Pinned = true
	wsC.Pinned = false
	_ = wsA
	_ = wsB
	remoteRows := st.SidebarSpaceRows()
	if remoteRows[0].SectionTitle != "PINNED" || remoteRows[0].SectionCount != 1 {
		t.Fatalf("expected PINNED (1) with remote space, got %+v", remoteRows[0])
	}
	if remoteRows[1].WorkspaceIdx != 3 || remoteRows[1].Machine != "vps" || !remoteRows[1].IsPinned {
		t.Fatalf("expected pinned remote space at row 1, got %+v", remoteRows[1])
	}
	seenVPS := false
	for _, r := range remoteRows {
		if r.Kind == SidebarSpaceRowMachineHeader && r.Machine == "vps" {
			seenVPS = true
			if r.MachineCount != 0 {
				t.Fatalf("expected vps MachineCount=0 after pinning its sole workspace, got %d", r.MachineCount)
			}
		}
		if r.Kind == SidebarSpaceRowWorkspace && !r.IsPinned && r.WorkspaceIdx == 3 {
			t.Fatalf("pinned remote workspace rendered twice in lower section")
		}
	}
	if !seenVPS {
		t.Fatalf("expected empty vps machine header retained for reconnect/new")
	}
}

func TestSpacesWorktreeClusteringOrphansPinnedPrecedenceAndPersistence(t *testing.T) {
	st := NewAppState()
	wsOther, _, _ := st.AddWorkspace("notes", "/notes", "", "t1")
	wsMain, _, _ := st.AddWorkspace("ship", "/code/ship", "", "t2")
	wsWT1, _, _ := st.AddWorkspace("ship-feat", "/code/ship-feat", "", "t3")
	wsWT2, _, _ := st.AddWorkspace("ship-fix", "/code/ship-fix", "", "t4")
	wsSoloWT, _, _ := st.AddWorkspace("solo-wt", "/code/solo-wt", "", "t5")
	wsOrph1, _, _ := st.AddWorkspace("api-a", "/code/api-a", "", "t6")
	wsOrph2, _, _ := st.AddWorkspace("api-b", "/code/api-b", "", "t7")

	wsMain.GitCommonDir, wsMain.IsWorktree = "/code/ship/.git", false
	wsWT1.GitCommonDir, wsWT1.IsWorktree = "/code/ship/.git", true
	wsWT2.GitCommonDir, wsWT2.IsWorktree = "/code/ship/.git", true
	wsSoloWT.GitCommonDir, wsSoloWT.IsWorktree = "/code/solo/.git", true
	wsOrph1.GitCommonDir, wsOrph1.IsWorktree = "/code/api/.git", true
	wsOrph2.GitCommonDir, wsOrph2.IsWorktree = "/code/api/.git", true
	_ = wsOther

	// Reorder wsWT1 before wsMain in slice to prove clustering pulls children right under main.
	st.MoveWorkspaceTo(2, 0) // [wsWT1, wsOther, wsMain, wsWT2, wsSoloWT, wsOrph1, wsOrph2]

	rows := st.SidebarSpaceRows()
	var summary []string
	for _, r := range rows {
		switch r.Kind {
		case SidebarSpaceRowSectionHeader:
			summary = append(summary, "HDR:"+r.SectionTitle)
		case SidebarSpaceRowWorkspace:
			tag := ""
			if r.IsWorktreeClusterChild {
				tag = "CHILD:"
			}
			summary = append(summary, tag+st.Workspaces[r.WorkspaceIdx].Name)
		}
	}
	want := []string{
		"ship", "CHILD:ship-feat", "CHILD:ship-fix",
		"notes",
		"solo-wt",
		"HDR:api", "CHILD:api-a", "CHILD:api-b",
	}
	if len(summary) != len(want) {
		t.Fatalf("clustered summary = %v, want %v", summary, want)
	}
	for i := range want {
		if summary[i] != want[i] {
			t.Fatalf("clustered summary[%d] = %q, want %q (all=%v)", i, summary[i], want[i], summary)
		}
	}

	// PINNED takes precedence: pinning wsWT1 promotes ONLY wsWT1, leaving main + wsWT2 clustered.
	for i, ws := range st.Workspaces {
		if ws == wsWT1 {
			st.SetWorkspacePinned(i, true)
			break
		}
	}
	pinnedRows := st.SidebarSpaceRows()
	if pinnedRows[0].SectionTitle != "PINNED" || pinnedRows[0].SectionCount != 1 {
		t.Fatalf("expected PINNED (1), got %+v", pinnedRows[0])
	}
	if st.Workspaces[pinnedRows[1].WorkspaceIdx] != wsWT1 || pinnedRows[1].IsWorktreeClusterChild {
		t.Fatalf("expected pinned worktree standalone inside PINNED, got %+v", pinnedRows[1])
	}

	// Toggling clustering off restores flat unpinned order.
	st.ToggleSpacesGroupWorktrees()
	flatRows := st.SidebarSpaceRows()
	for _, r := range flatRows {
		if r.IsWorktreeClusterChild || r.IsWorktreeClusterHeader {
			t.Fatalf("expected no worktree clustering when disabled, got %+v", r)
		}
	}
	st.ToggleSpacesGroupWorktrees()

	// Persistence round-trip keeps Pinned, GitCommonDir, IsWorktree, and SpacesGroupWorktrees for frame 1.
	doc := st.ExportDoc()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal doc: %v", err)
	}
	live := []hc.Terminal{
		{Address: "t1", State: "live"},
		{Address: "t2", State: "live"},
		{Address: "t3", State: "live"},
		{Address: "t4", State: "live"},
		{Address: "t5", State: "live"},
		{Address: "t6", State: "live"},
		{Address: "t7", State: "live"},
	}
	restored := NewAppState()
	restored.RestoreAndReconcile(raw, live)
	if !restored.SpacesGroupWorktrees {
		t.Fatalf("expected SpacesGroupWorktrees restored true")
	}
	rRows := restored.SidebarSpaceRows()
	if rRows[0].SectionTitle != "PINNED" || rRows[0].SectionCount != 1 {
		t.Fatalf("frame-1 restored PINNED missing: %+v", rRows[0])
	}
	foundChild := false
	for _, r := range rRows {
		if r.IsWorktreeClusterChild && restored.Workspaces[r.WorkspaceIdx].Name == "ship-fix" {
			foundChild = true
		}
	}
	if !foundChild {
		t.Fatalf("frame-1 restored doc lost cached worktree cluster for ship-fix")
	}

	// Live WorkspaceGit overrides cached GitCommonDir/IsWorktree.
	restored.WorkspaceGit[restored.Workspaces[0].ID] = workspace.GitSummary{
		IsRepo:     true,
		IsWorktree: false,
		CommonDir:  "/other/.git",
	}
	isWT, cd := restored.WorkspaceWorktreeMeta(restored.Workspaces[0])
	if isWT || cd != "/other/.git" {
		t.Fatalf("expected live WorkspaceGit override, got (%v, %q)", isWT, cd)
	}
}

func TestMoveWorkspaceBlockToPreservesClusterOrderAndFocus(t *testing.T) {
	st := NewAppState()
	wsMain, _, _ := st.AddWorkspace("main", "/m", "", "t1")
	wsOther, _, _ := st.AddWorkspace("other", "/o", "", "t2")
	wsWT, _, _ := st.AddWorkspace("wt", "/wt", "", "t3")
	wsTail, _, _ := st.AddWorkspace("tail", "/t", "", "t4")
	st.ActiveWorkspace = 2 // wsWT active

	if !st.MoveWorkspaceBlockTo([]int{0, 2}, 3) {
		t.Fatalf("expected MoveWorkspaceBlockTo down to succeed")
	}
	gotNames := []string{st.Workspaces[0].Name, st.Workspaces[1].Name, st.Workspaces[2].Name, st.Workspaces[3].Name}
	wantNames := []string{"other", "tail", "main", "wt"}
	for i := range wantNames {
		if gotNames[i] != wantNames[i] {
			t.Fatalf("after move down: got %v, want %v", gotNames, wantNames)
		}
	}
	if st.CurrentWorkspace() != wsWT {
		t.Fatalf("expected ActiveWorkspace to track wsWT, got %v", st.CurrentWorkspace().Name)
	}
	_ = wsMain
	_ = wsOther
	_ = wsTail
}

func TestMonorepoSubdirAndDuplicateMainSpacesStayUnclustered(t *testing.T) {
	st := NewAppState()
	fe, _, _ := st.AddWorkspace("frontend", "/src/mono/frontend", "", "t1")
	notes, _, _ := st.AddWorkspace("notes", "/src/notes", "", "t2")
	be, _, _ := st.AddWorkspace("backend", "/src/mono/backend", "", "t3")
	api1, _, _ := st.AddWorkspace("api", "/src/api", "", "t4")
	docs, _, _ := st.AddWorkspace("docs", "/src/docs", "", "t5")
	api2, _, _ := st.AddWorkspace("api-review", "/src/api", "", "t6")

	fe.GitCommonDir, fe.IsWorktree = "/src/mono/.git", false
	be.GitCommonDir, be.IsWorktree = "/src/mono/.git", false
	api1.GitCommonDir, api1.IsWorktree = "/src/api/.git", false
	api2.GitCommonDir, api2.IsWorktree = "/src/api/.git", false
	_ = notes
	_ = docs

	rows := st.SidebarSpaceRows()
	wantOrder := []string{"frontend", "notes", "backend", "api", "docs", "api-review"}
	if len(rows) != len(wantOrder) {
		t.Fatalf("expected %d flat unclustered rows, got %d (%+v)", len(wantOrder), len(rows), rows)
	}
	for i, r := range rows {
		if r.Kind != SidebarSpaceRowWorkspace || r.IsWorktreeClusterChild || r.IsWorktreeClusterHeader {
			t.Fatalf("row %d should remain standalone, got %+v", i, r)
		}
		if got := st.Workspaces[r.WorkspaceIdx].Name; got != wantOrder[i] {
			t.Fatalf("row %d = %q, want %q", i, got, wantOrder[i])
		}
	}

	// Adding one linked worktree to mono clusters ONLY that linked worktree beneath the first
	// main checkout (frontend), leaving backend standalone in its own manual slot.
	wt, _, _ := st.AddWorkspace("mono-wt", "/src/mono-wt", "", "t7")
	wt.GitCommonDir, wt.IsWorktree = "/src/mono/.git", true
	rows2 := st.SidebarSpaceRows()
	var summary []string
	for _, r := range rows2 {
		tag := ""
		if r.IsWorktreeClusterChild {
			tag = "CHILD:"
		}
		summary = append(summary, tag+st.Workspaces[r.WorkspaceIdx].Name)
	}
	want2 := []string{"frontend", "CHILD:mono-wt", "notes", "backend", "api", "docs", "api-review"}
	if len(summary) != len(want2) {
		t.Fatalf("mixed monorepo+wt summary = %v, want %v", summary, want2)
	}
	for i := range want2 {
		if summary[i] != want2[i] {
			t.Fatalf("mixed monorepo+wt[%d] = %q, want %q (all=%v)", i, summary[i], want2[i], summary)
		}
	}
}
