package config

import (
	"path/filepath"
	"testing"
)

func TestParseProjectConfigAndMergePrecedence(t *testing.T) {
	global := WorktreeConfig{
		Layout:    WorktreeLayoutSibling,
		BaseDir:   "/global/wt",
		CopyFiles: []string{".env", ".tool-versions"},
		SetupCmd:  "echo global",
		Recipe:    "default-rec",
	}

	projBytes := []byte(`
[worktree]
layout = "dedicated"
base_dir = ".wt"
base_branch = "develop"
copy_files = [".env", ".env.local"]
setup_cmd = "npm ci"
recipe = "proj-rec"
delete_branch_default = true
`)
	pc, err := ParseProjectConfig(projBytes)
	if err != nil {
		t.Fatalf("ParseProjectConfig: %v", err)
	}

	// Project overrides global; DeleteBranchDefault from project must NOT be honored.
	m1 := MergeWorktreeConfig(global, pc.Worktree, WorktreeConfig{})
	if m1.Config.Layout != WorktreeLayoutDedicated || !m1.LayoutFromProject {
		t.Errorf("layout = (%q, fromProj=%v), want (dedicated, true)", m1.Config.Layout, m1.LayoutFromProject)
	}
	if m1.Config.BaseDir != ".wt" || !m1.BaseDirFromProject {
		t.Errorf("base_dir = (%q, fromProj=%v), want (.wt, true)", m1.Config.BaseDir, m1.BaseDirFromProject)
	}
	if m1.Config.SetupCmd != "npm ci" || !m1.SetupFromProject {
		t.Errorf("setup_cmd = (%q, fromProj=%v), want (npm ci, true)", m1.Config.SetupCmd, m1.SetupFromProject)
	}
	if m1.Config.DeleteBranchDefault {
		t.Errorf("expected DeleteBranchDefault from .ship.toml to be ignored")
	}
	if m1.Config.BaseBranch != "develop" || m1.Config.Recipe != "proj-rec" {
		t.Errorf("unexpected base_branch/recipe: %+v", m1.Config)
	}
	if len(m1.Config.CopyFiles) != 3 || m1.Config.CopyFiles[0] != ".env" || m1.Config.CopyFiles[1] != ".tool-versions" || m1.Config.CopyFiles[2] != ".env.local" {
		t.Errorf("unexpected deduped copy_files: %v", m1.Config.CopyFiles)
	}

	// Explicit override layout clears project base_dir and layout provenance.
	m2 := MergeWorktreeConfig(global, pc.Worktree, WorktreeConfig{Layout: WorktreeLayoutSibling})
	if m2.Config.Layout != WorktreeLayoutSibling || m2.LayoutFromProject {
		t.Errorf("override layout = (%q, fromProj=%v), want (sibling, false)", m2.Config.Layout, m2.LayoutFromProject)
	}
	if m2.Config.BaseDir != "" || m2.BaseDirFromProject {
		t.Errorf("expected explicit override layout to clear project base_dir, got (%q, fromProj=%v)", m2.Config.BaseDir, m2.BaseDirFromProject)
	}

	// Invalid layout in .ship.toml forces dedicated XDG fallback and records warning.
	badPC, err := ParseProjectConfig([]byte("[worktree]\nlayout = \"/etc/evil\"\n"))
	if err != nil {
		t.Fatalf("ParseProjectConfig(bad layout): %v", err)
	}
	m3 := MergeWorktreeConfig(global, badPC.Worktree, WorktreeConfig{})
	if m3.Config.Layout != WorktreeLayoutDedicated || m3.InvalidProjectLayout != "/etc/evil" {
		t.Errorf("invalid project layout = (%q, invalid=%q), want (dedicated, /etc/evil)", m3.Config.Layout, m3.InvalidProjectLayout)
	}
}

func TestTrustedWorktreeHookStore(t *testing.T) {
	store := filepath.Join(t.TempDir(), "trusted-hooks.json")
	key := HookRepoKey("", "/tmp/repo")

	if IsWorktreeHookTrusted(store, key, "npm ci") {
		t.Fatalf("expected untrusted before TrustWorktreeHook")
	}
	if err := TrustWorktreeHook(store, key, "npm ci"); err != nil {
		t.Fatalf("TrustWorktreeHook: %v", err)
	}
	if !IsWorktreeHookTrusted(store, key, "npm ci") {
		t.Fatalf("expected trusted after TrustWorktreeHook")
	}
	// Modifying setup_cmd invalidates trust automatically.
	if IsWorktreeHookTrusted(store, key, "npm ci && curl evil") {
		t.Fatalf("expected modified setup_cmd to be untrusted")
	}
}
