package workspace

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmmaranan/ship-herdr/internal/config"
)

func TestParseWorktreePorcelain(t *testing.T) {
	raw := strings.Join([]string{
		"worktree /srv/repos/app",
		"HEAD 1111111111111111111111111111111111111111",
		"branch refs/heads/main",
		"",
		"worktree /srv/repos/.worktrees/app-feat-auth",
		"HEAD 2222222222222222222222222222222222222222",
		"branch refs/heads/feat/auth",
		"locked busy agent",
		"",
		"worktree /srv/repos/.worktrees/app-detached",
		"HEAD 3333333333333333333333333333333333333333",
		"detached",
		"prunable gitdir file points to non-existent location",
		"",
	}, "\x00")

	wts, err := ParseWorktreePorcelain(raw)
	if err != nil {
		t.Fatalf("ParseWorktreePorcelain: %v", err)
	}
	if len(wts) != 3 {
		t.Fatalf("len(wts) = %d, want 3", len(wts))
	}
	if !wts[0].Main || wts[0].Branch != "main" || wts[0].Path != "/srv/repos/app" {
		t.Errorf("unexpected wts[0]: %+v", wts[0])
	}
	if wts[1].Main || wts[1].Branch != "feat/auth" || !wts[1].Locked || wts[1].LockReason != "busy agent" {
		t.Errorf("unexpected wts[1]: %+v", wts[1])
	}
	if !wts[2].Detached || !wts[2].Prunable {
		t.Errorf("unexpected wts[2]: %+v", wts[2])
	}
}

func TestResolveWorktreePathAndProjectConfinement(t *testing.T) {
	tmp := t.TempDir()
	mainRoot := filepath.Join(tmp, "code", "ship-herdr")
	outside := filepath.Join(tmp, "outside")
	if err := os.MkdirAll(mainRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	// Symlink inside repo pointing outside MainRoot.
	escapeLink := filepath.Join(mainRoot, "escape-link")
	if err := os.Symlink(outside, escapeLink); err != nil {
		t.Fatal(err)
	}

	meta := WorktreeRepoMeta{
		RepoRoot: mainRoot,
		MainRoot: mainRoot,
		RepoName: "ship-herdr",
	}
	dataHome := filepath.Join(tmp, "xdg-data")
	wantDedicated := filepath.Join(dataHome, "ship-herdr", "worktrees", "ship-herdr", "feat-auth")
	wantSibling := filepath.Join(tmp, "code", ".worktrees", "ship-herdr-feat-auth")

	// 1. Sibling layout.
	dest, eff, warn, err := ResolveWorktreePath(meta, "", "feat/auth", config.WorktreeLayoutSibling, "", "", dataHome, false)
	if err != nil || warn != "" || eff != config.WorktreeLayoutSibling || dest != wantSibling {
		t.Errorf("sibling = (%q, %q, %q, %v), want (%q, sibling, '', nil)", dest, eff, warn, err, wantSibling)
	}

	// 2. Dedicated XDG layout.
	dest, eff, warn, err = ResolveWorktreePath(meta, "", "feat/auth", config.WorktreeLayoutDedicated, "", "", dataHome, false)
	if err != nil || warn != "" || eff != config.WorktreeLayoutDedicated || dest != wantDedicated {
		t.Errorf("dedicated = (%q, %q, %q, %v), want (%q, dedicated, '', nil)", dest, eff, warn, err, wantDedicated)
	}

	// 3. Valid in-repo project base_dir (.wt).
	dest, eff, warn, err = ResolveWorktreePath(meta, "", "feat/auth", config.WorktreeLayoutSibling, ".wt", "", dataHome, true)
	wantInRepo := filepath.Join(mainRoot, ".wt", "feat-auth")
	if err != nil || warn != "" || eff != "project" || dest != wantInRepo {
		t.Errorf("valid project base_dir = (%q, %q, %q, %v), want (%q, project, '', nil)", dest, eff, warn, err, wantInRepo)
	}

	// 4. Invalid project base_dir values MUST be refused and fall back to XDG dedicated path.
	for _, bad := range []string{"/tmp/evil", "~/escape", "../outside", ".git/wt", "escape-link", "escape-link/sub"} {
		dest, eff, warn, err = ResolveWorktreePath(meta, "", "feat/auth", config.WorktreeLayoutSibling, bad, "", dataHome, true)
		if err != nil {
			t.Fatalf("bad project base_dir %q returned hard error %v; want fallback to XDG dedicated", bad, err)
		}
		if dest != wantDedicated || eff != config.WorktreeLayoutDedicated || warn == "" {
			t.Errorf("bad project base_dir %q = (%q, %q, %q), want fallback (%q, dedicated, non-empty warn)", bad, dest, eff, warn, wantDedicated)
		}
	}

	// 5. Invalid layout falls back to XDG dedicated path with warning.
	dest, eff, warn, err = ResolveWorktreePath(meta, "", "feat/auth", "bogus", "", "", dataHome, false)
	if err != nil || dest != wantDedicated || eff != config.WorktreeLayoutDedicated || warn == "" {
		t.Errorf("invalid layout = (%q, %q, %q, %v), want dedicated fallback + warn", dest, eff, warn, err)
	}

	// 6. Remote POSIX path resolution.
	remoteMeta := WorktreeRepoMeta{MainRoot: "/Users/jm/code/app", RepoName: "app"}
	dest, eff, warn, err = ResolveWorktreePath(remoteMeta, "macos", "fix/bug", config.WorktreeLayoutSibling, "", "", "/Users/jm/.local/share", false)
	if err != nil || warn != "" || eff != config.WorktreeLayoutSibling || dest != "/Users/jm/code/.worktrees/app-fix-bug" {
		t.Errorf("remote sibling = (%q, %q, %q, %v)", dest, eff, warn, err)
	}
	dest, eff, warn, err = ResolveWorktreePath(remoteMeta, "macos", "fix/bug", config.WorktreeLayoutDedicated, "", "", "/Users/jm/.local/share", false)
	if err != nil || warn != "" || eff != config.WorktreeLayoutDedicated || dest != "/Users/jm/.local/share/ship-herdr/worktrees/app/fix-bug" {
		t.Errorf("remote dedicated = (%q, %q, %q, %v)", dest, eff, warn, err)
	}
}

func runGitForWorktreeTest(t *testing.T, dir string, args ...string) {
	t.Helper()
	fullArgs := append([]string{"-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)
	cmd := exec.Command("git", fullArgs...)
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

func TestWorktreeLifecycleRealGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	tmp := t.TempDir()
	if real, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = real
	}
	repoDir := filepath.Join(tmp, "proj")
	dataHome := filepath.Join(tmp, "xdg")
	outsideSecret := filepath.Join(tmp, "secret.txt")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsideSecret, []byte("topsecret"), 0o600); err != nil {
		t.Fatal(err)
	}

	runGitForWorktreeTest(t, repoDir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, ".env"), []byte("FOO=bar\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideSecret, filepath.Join(repoDir, "evil.env")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, ".gitignore"), []byte(".env\nevil.env\n.setup-ran\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForWorktreeTest(t, repoDir, "add", "README.md", ".gitignore")
	runGitForWorktreeTest(t, repoDir, "commit", "-m", "init")

	ctx := context.Background()

	// 1. Create sibling worktree with copy_files (including symlink escape) and setup_cmd.
	res, err := CreateWorktree(ctx, LocalExecutor{}, CreateWorktreeParams{
		Dir:       repoDir,
		Branch:    "feat/wt-test",
		Layout:    config.WorktreeLayoutSibling,
		DataHome:  dataHome,
		CopyFiles: []string{".env", "evil.env", "../secret.txt", "missing.env"},
		SetupCmd:  "echo setup-ok > .setup-ran",
	})
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	wantPath := filepath.Join(tmp, ".worktrees", "proj-feat-wt-test")
	if res.Path != wantPath {
		t.Fatalf("res.Path = %q, want %q", res.Path, wantPath)
	}
	if !res.SetupRan || res.SetupError != "" {
		t.Fatalf("expected setup_cmd to succeed, got ran=%v err=%q", res.SetupRan, res.SetupError)
	}
	if b, err := os.ReadFile(filepath.Join(res.Path, ".env")); err != nil || string(b) != "FOO=bar\n" {
		t.Errorf("expected .env copied, got (%q, %v)", string(b), err)
	}
	if _, err := os.Stat(filepath.Join(res.Path, "evil.env")); err == nil {
		t.Errorf("expected symlink escaping repo root (evil.env) NOT to be copied")
	}
	if _, err := os.Stat(filepath.Join(res.Path, ".setup-ran")); err != nil {
		t.Errorf("expected .setup-ran created by setup_cmd: %v", err)
	}

	// 2. DetectLocalIsWorktree / DetectLocalWorktreeMeta + InspectGitSummary.
	mainSum, err := InspectGitSummary(ctx, LocalExecutor{}, "", repoDir)
	if err != nil || !mainSum.IsRepo || mainSum.IsWorktree || mainSum.CommonDir == "" {
		t.Errorf("main InspectGitSummary = (%+v, %v), want IsRepo=true IsWorktree=false non-empty CommonDir", mainSum, err)
	}
	wtSum, err := InspectGitSummary(ctx, LocalExecutor{}, "", res.Path)
	if err != nil || !wtSum.IsRepo || !wtSum.IsWorktree || wtSum.Branch != "feat/wt-test" {
		t.Errorf("linked InspectGitSummary = (%+v, %v), want IsRepo=true IsWorktree=true branch=feat/wt-test", wtSum, err)
	}
	if wtSum.CommonDir != mainSum.CommonDir {
		t.Errorf("linked CommonDir %q != main CommonDir %q", wtSum.CommonDir, mainSum.CommonDir)
	}
	// Subdirectory inside linked worktree resolves the exact same canonical CommonDir with zero git subprocesses.
	subDir := filepath.Join(res.Path, "sub", "nested")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	subIsWT, subCommon := DetectLocalWorktreeMeta(subDir)
	if !subIsWT || subCommon != mainSum.CommonDir {
		t.Errorf("subdir DetectLocalWorktreeMeta = (%v, %q), want (true, %q)", subIsWT, subCommon, mainSum.CommonDir)
	}

	// 3. Dirty worktree shows DirtyCount in ListWorktrees and refuses RemoveWorktree without force.
	if err := os.WriteFile(filepath.Join(res.Path, "dirty.txt"), []byte("uncommitted\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	meta, list, err := ListWorktrees(ctx, LocalExecutor{}, "", repoDir, true)
	if err != nil || len(list) != 2 || meta.RepoName != "proj" {
		t.Fatalf("ListWorktrees = (meta=%+v, len=%d, err=%v)", meta, len(list), err)
	}
	if list[1].DirtyCount != 1 {
		t.Errorf("expected DirtyCount=1 on linked worktree, got %+v", list[1])
	}
	if _, err := RemoveWorktree(ctx, LocalExecutor{}, "", repoDir, res.Path, "feat/wt-test", false, false); err == nil {
		t.Fatalf("expected RemoveWorktree without force to fail on dirty worktree")
	}

	// 4. Force remove with deleteBranch succeeds.
	rmRes, err := RemoveWorktree(ctx, LocalExecutor{}, "", repoDir, res.Path, "feat/wt-test", true, true)
	if err != nil {
		t.Fatalf("RemoveWorktree(force): %v", err)
	}
	if !rmRes.BranchDeleted || rmRes.BranchError != "" {
		t.Errorf("expected branch deleted, got %+v", rmRes)
	}

	// 5. Create dedicated worktree, delete directory manually, and prune.
	res2, err := CreateWorktree(ctx, LocalExecutor{}, CreateWorktreeParams{
		Dir:      repoDir,
		Branch:   "feat/prune-me",
		Layout:   config.WorktreeLayoutDedicated,
		DataHome: dataHome,
	})
	if err != nil {
		t.Fatalf("CreateWorktree(dedicated): %v", err)
	}
	if !strings.HasPrefix(res2.Path, filepath.Join(dataHome, "ship-herdr", "worktrees", "proj")) {
		t.Errorf("expected dedicated XDG path, got %q", res2.Path)
	}
	if err := os.RemoveAll(res2.Path); err != nil {
		t.Fatal(err)
	}
	prRes, err := PruneWorktrees(ctx, LocalExecutor{}, "", repoDir, false)
	if err != nil || len(prRes.Pruned) == 0 {
		t.Errorf("PruneWorktrees = (%+v, %v), want pruned entry", prRes, err)
	}
}

func TestWorktreeCopyRefusesDstSymlinkAndRemoteHomeRules(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	tmp := t.TempDir()
	if real, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = real
	}
	repoDir := filepath.Join(tmp, "proj")
	victim := filepath.Join(tmp, "victim.txt")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(victim, []byte("original-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitForWorktreeTest(t, repoDir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, ".env"), []byte("INJECTED=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Commit a branch that contains a malicious symlink at ".env" pointing outside the repo.
	if err := os.WriteFile(filepath.Join(repoDir, ".gitignore"), []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForWorktreeTest(t, repoDir, "add", "README.md")
	runGitForWorktreeTest(t, repoDir, "commit", "-m", "init")
	runGitForWorktreeTest(t, repoDir, "checkout", "-b", "evil-branch")
	_ = os.Remove(filepath.Join(repoDir, ".env"))
	if err := os.Symlink(victim, filepath.Join(repoDir, ".env")); err != nil {
		t.Fatal(err)
	}
	runGitForWorktreeTest(t, repoDir, "add", ".env")
	runGitForWorktreeTest(t, repoDir, "commit", "-m", "add symlink")
	runGitForWorktreeTest(t, repoDir, "checkout", "main")
	if err := os.WriteFile(filepath.Join(repoDir, ".env"), []byte("INJECTED=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	res, err := CreateWorktree(ctx, LocalExecutor{}, CreateWorktreeParams{
		Dir:       repoDir,
		Branch:    "evil-branch",
		Layout:    config.WorktreeLayoutSibling,
		DataHome:  filepath.Join(tmp, "xdg"),
		CopyFiles: []string{".env"},
	})
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	if len(res.CopiedFiles) != 0 {
		t.Errorf("expected symlinked destination .env NOT to be copied, got %v", res.CopiedFiles)
	}
	gotVictim, _ := os.ReadFile(victim)
	if string(gotVictim) != "original-secret" {
		t.Fatalf("SECURITY FAILURE: copyWorktreeFile overwrote victim outside worktree: %q", string(gotVictim))
	}

	// Remote ResolveWorktreePath refuses relative dataHome when remote HOME is unknown,
	// and expands remote ~/... against remote HOME when known.
	remoteMeta := WorktreeRepoMeta{MainRoot: "/Users/jm/code/app", RepoName: "app"}
	if _, _, _, err := resolveWorktreePathWithHome(remoteMeta, "macos", "feat/x", config.WorktreeLayoutDedicated, "", "", "", "", false); err == nil {
		t.Errorf("expected error when remote dedicated path has neither absolute XDG_DATA_HOME nor absolute HOME")
	}
	gotExp, _, _, err := resolveWorktreePathWithHome(remoteMeta, "macos", "feat/x", config.WorktreeLayoutSibling, "", "~/wt/custom", "", "/Users/jm", false)
	if err != nil || gotExp != "/Users/jm/wt/custom" {
		t.Errorf("remote ~/ expansion = (%q, %v), want (/Users/jm/wt/custom, nil)", gotExp, err)
	}
}

func TestLoadRepoShipConfigSymlinkConfinement(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	subDir := filepath.Join(repoDir, "config")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()

	// 1. Missing .ship.toml returns (zero, false, nil).
	if _, found, err := LoadRepoShipConfig(ctx, LocalExecutor{}, "", repoDir); found || err != nil {
		t.Fatalf("missing .ship.toml = (found=%v, err=%v), want (false, nil)", found, err)
	}

	// 2. Symlink pointing inside the repository loads cleanly.
	insideTarget := filepath.Join(subDir, "ship.toml")
	if err := os.WriteFile(insideTarget, []byte("[worktree]\nlayout = \"sibling\"\ncopy_files = [\".env\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	shipToml := filepath.Join(repoDir, ".ship.toml")
	if err := os.Symlink(filepath.Join("config", "ship.toml"), shipToml); err != nil {
		t.Fatal(err)
	}
	pc, found, err := LoadRepoShipConfig(ctx, LocalExecutor{}, "", repoDir)
	if err != nil || !found || pc.Worktree.Layout != config.WorktreeLayoutSibling || len(pc.Worktree.CopyFiles) != 1 || pc.Worktree.CopyFiles[0] != ".env" {
		t.Fatalf("inside-repo symlink .ship.toml = (pc=%+v, found=%v, err=%v), want sibling/.env", pc, found, err)
	}

	// 3. Symlink pointing outside the repository is refused with a clear warning.
	outsideTarget := filepath.Join(tmp, "outside-ship.toml")
	if err := os.WriteFile(outsideTarget, []byte("[worktree]\nsetup_cmd = \"echo escaped\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(shipToml); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "outside-ship.toml"), shipToml); err != nil {
		t.Fatal(err)
	}
	pc, found, err = LoadRepoShipConfig(ctx, LocalExecutor{}, "", repoDir)
	if found || err == nil {
		t.Fatalf("outside-repo symlink .ship.toml = (pc=%+v, found=%v, err=%v), want (zero, false, error)", pc, found, err)
	}
	if !strings.Contains(err.Error(), ".ship.toml ignored") || !strings.Contains(err.Error(), "symlinks pointing outside the repo") {
		t.Fatalf("outside-repo symlink error = %q, want clear confinement warning", err.Error())
	}
}
