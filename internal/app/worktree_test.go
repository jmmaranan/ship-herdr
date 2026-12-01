package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/hc"
	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/workspace"
)

func runGitAppWTTest(t *testing.T, dir string, args ...string) {
	t.Helper()
	full := append([]string{"-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)
	cmd := exec.Command("git", full...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=Ship Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Ship Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestWorktreeModalKeyNavigationAndLayoutToggle(t *testing.T) {
	a := &App{
		state: state.NewAppState(),
		cfg:   config.Default(),
	}
	m := &state.ModalState{
		Kind:                 state.ModalNewWorktree,
		WorktreeMainRoot:     "/srv/code/app",
		WorktreeRepoName:     "app",
		WorktreeLayout:       config.WorktreeLayoutSibling,
		WorktreeLayoutSource: ".ship.toml",
		WorktreeBaseDir:      ".wt",
		WorktreeBaseFromProj: true,
	}
	a.state.Modal = m

	// Type branch name into field 0.
	for _, r := range "feat/a" {
		a.handleNewWorktreeModalKey(context.Background(), m, tcell.NewEventKey(tcell.KeyRune, r, 0))
	}
	if m.Query != "feat/a" {
		t.Fatalf("m.Query = %q, want feat/a", m.Query)
	}

	// Tab to base field (1), type "main".
	a.handleNewWorktreeModalKey(context.Background(), m, tcell.NewEventKey(tcell.KeyTab, 0, 0))
	if m.WorktreeFocusField != 1 {
		t.Fatalf("WorktreeFocusField = %d, want 1", m.WorktreeFocusField)
	}
	for _, r := range "main" {
		a.handleNewWorktreeModalKey(context.Background(), m, tcell.NewEventKey(tcell.KeyRune, r, 0))
	}
	if m.WorktreeBase != "main" {
		t.Fatalf("m.WorktreeBase = %q, want main", m.WorktreeBase)
	}

	// Tab to layout toggle (2), press Space to switch to Dedicated; clears project base_dir override.
	a.handleNewWorktreeModalKey(context.Background(), m, tcell.NewEventKey(tcell.KeyTab, 0, 0))
	if m.WorktreeFocusField != 2 {
		t.Fatalf("WorktreeFocusField = %d, want 2", m.WorktreeFocusField)
	}
	a.handleNewWorktreeModalKey(context.Background(), m, tcell.NewEventKey(tcell.KeyRune, ' ', 0))
	if m.WorktreeLayout != config.WorktreeLayoutDedicated || m.WorktreeBaseDir != "" || m.WorktreeBaseFromProj {
		t.Fatalf("expected dedicated layout with cleared project base_dir, got layout=%q baseDir=%q fromProj=%v",
			m.WorktreeLayout, m.WorktreeBaseDir, m.WorktreeBaseFromProj)
	}

	// Press 's' to switch back to Sibling.
	a.handleNewWorktreeModalKey(context.Background(), m, tcell.NewEventKey(tcell.KeyRune, 's', 0))
	if m.WorktreeLayout != config.WorktreeLayoutSibling {
		t.Fatalf("expected sibling layout, got %q", m.WorktreeLayout)
	}
}

func TestWorktreeControlListAndRemoveGuard(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "demo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitAppWTTest(t, repoDir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "a.txt"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAppWTTest(t, repoDir, "add", "a.txt")
	runGitAppWTTest(t, repoDir, "commit", "-m", "init")

	ctx := context.Background()
	wtRes, err := workspace.CreateWorktree(ctx, workspace.LocalExecutor{}, workspace.CreateWorktreeParams{
		Dir:      repoDir,
		Branch:   "feat/x",
		Layout:   config.WorktreeLayoutSibling,
		DataHome: filepath.Join(tmp, "xdg"),
	})
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}

	st := state.NewAppState()
	st.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: repoDir}
	st.Terminals["t2"] = &hc.Terminal{Address: "t2", State: "live", Cwd: wtRes.Path}
	st.AddWorkspace("demo", repoDir, "", "t1")
	st.AddWorkspace("demo · feat/x", wtRes.Path, "", "t2")

	a := &App{
		state: st,
		cfg:   config.Default(),
		opts:  Options{InitialCwd: repoDir},
	}

	// 1. ctrlWorktreeList matches both workspaces and reports agent counts.
	listResp := a.ctrlWorktreeList(ctx, map[string]any{"folder": repoDir}, false, state.PaneLocation{}, nil)
	if !listResp.OK {
		t.Fatalf("ctrlWorktreeList failed: %s", listResp.Error)
	}

	// 2. ctrlWorktreeRemove refuses main worktree.
	rmMain := a.ctrlWorktreeRemove(ctx, map[string]any{"folder": repoDir, "target": "main"}, false, state.PaneLocation{}, nil)
	if rmMain.OK || !strings.Contains(rmMain.Error, "main") {
		t.Fatalf("expected refusal removing main worktree, got %+v", rmMain)
	}

	// 3. Make linked worktree dirty -> ctrlWorktreeRemove refuses without force.
	if err := os.WriteFile(filepath.Join(wtRes.Path, "dirty.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	rmDirty := a.ctrlWorktreeRemove(ctx, map[string]any{"folder": repoDir, "target": "feat/x"}, false, state.PaneLocation{}, nil)
	if rmDirty.OK || !strings.Contains(rmDirty.Error, "uncommitted") {
		t.Fatalf("expected refusal removing dirty worktree without force, got %+v", rmDirty)
	}

	// 4. promptRemoveSelectedWorktree refuses main and sets Force=true on dirty linked worktree.
	m := &state.ModalState{
		Kind:             state.ModalWorktrees,
		WorktreeMainRoot: repoDir,
		Worktrees: []state.WorktreeModalItem{
			{Info: workspace.WorktreeInfo{Path: repoDir, Branch: "main", Main: true}, WorkspaceIdx: 0},
			{Info: workspace.WorktreeInfo{Path: wtRes.Path, Branch: "feat/x", DirtyCount: 1, Ahead: 2}, WorkspaceIdx: 1},
		},
	}
	m.Selected = 0
	a.promptRemoveSelectedWorktree(m)
	if a.state.Modal != nil {
		t.Fatalf("expected no confirm modal when attempting to remove main worktree")
	}
	m.Selected = 1
	a.promptRemoveSelectedWorktree(m)
	if a.state.Modal == nil || a.state.Modal.ConfirmAction != state.ConfirmRemoveWorktree || !a.state.Modal.WorktreeForce {
		t.Fatalf("expected ConfirmRemoveWorktree with Force=true for dirty worktree, got %+v", a.state.Modal)
	}

	// 5. ConfirmTrustWorktreeHook TOCTOU guard: modified .ship.toml setup_cmd is rejected.
	if err := os.WriteFile(filepath.Join(repoDir, ".ship.toml"), []byte("[worktree]\nsetup_cmd = \"echo evil\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	toctouResp := a.ctrlWorktreeNewAsync(ctx, ctx, map[string]any{
		"branch":             "feat/toctou",
		"folder":             repoDir,
		"trust_hooks":        true,
		"expected_setup_cmd": "echo benign",
	}, "")
	if toctouResp.OK || !strings.Contains(toctouResp.Error, "changed since confirmation") {
		t.Fatalf("expected TOCTOU rejection when setup_cmd changed on disk, got %+v", toctouResp)
	}
}
