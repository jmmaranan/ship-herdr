package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jmmaranan/ship-herdr/internal/config"
	"github.com/jmmaranan/ship-herdr/internal/hc"
)

const (
	maxShipConfigBytes  = 64 * 1024        // 64 KiB cap for <repo>/.ship.toml
	maxCopyFileBytes    = 10 * 1024 * 1024 // 10 MiB cap per copied untracked file
	worktreeSetupTimout = 60 * time.Second
)

// WorktreeInfo describes one entry from `git worktree list --porcelain`.
type WorktreeInfo struct {
	Path       string `json:"path"`
	HeadOID    string `json:"head_oid"`
	Branch     string `json:"branch,omitempty"`
	Detached   bool   `json:"detached,omitempty"`
	Bare       bool   `json:"bare,omitempty"`
	Main       bool   `json:"main,omitempty"`
	Locked     bool   `json:"locked,omitempty"`
	LockReason string `json:"lock_reason,omitempty"`
	Prunable   bool   `json:"prunable,omitempty"`
	DirtyCount int    `json:"dirty_count"`
	Ahead      int    `json:"ahead"`
	Behind     int    `json:"behind"`
}

// WorktreeRepoMeta describes the git repository owning a directory/worktree.
type WorktreeRepoMeta struct {
	RepoRoot    string `json:"repo_root"`
	MainRoot    string `json:"main_root"`
	RepoName    string `json:"repo_name"`
	CommonDir   string `json:"common_dir"`
	DefaultBase string `json:"default_base,omitempty"`
	IsWorktree  bool   `json:"is_worktree"`
}

// CreateWorktreeParams configures git worktree creation, file copying, and setup hooks.
type CreateWorktreeParams struct {
	Dir                string
	Machine            string
	Branch             string
	Base               string
	Layout             string // "sibling" | "dedicated"
	BaseDir            string
	BaseDirFromProject bool
	ExplicitPath       string
	DataHome           string // optional XDG_DATA_HOME override (resolved automatically when empty)
	CopyFiles          []string
	SetupCmd           string // caller must enforce trust before setting
}

// CreateWorktreeResult reports the outcome of CreateWorktree.
type CreateWorktreeResult struct {
	Path        string           `json:"path"`
	Branch      string           `json:"branch"`
	Layout      string           `json:"layout"`
	Repo        WorktreeRepoMeta `json:"repo"`
	CopiedFiles []string         `json:"copied_files,omitempty"`
	Warnings    []string         `json:"warnings,omitempty"`
	SetupRan    bool             `json:"setup_ran,omitempty"`
	SetupOutput string           `json:"setup_output,omitempty"`
	SetupError  string           `json:"setup_error,omitempty"`
}

// RemoveWorktreeResult reports the outcome of RemoveWorktree.
type RemoveWorktreeResult struct {
	Path          string `json:"path"`
	Branch        string `json:"branch,omitempty"`
	BranchDeleted bool   `json:"branch_deleted,omitempty"`
	BranchError   string `json:"branch_error,omitempty"`
}

// PruneWorktreesResult reports the outcome of PruneWorktrees.
type PruneWorktreesResult struct {
	DryRun  bool     `json:"dry_run,omitempty"`
	Pruned  []string `json:"pruned,omitempty"`
	Summary string   `json:"summary,omitempty"`
}

// DetectLocalIsWorktree reports whether dir sits inside a linked git worktree
// (where `.git` is a regular gitfile rather than a directory) without forking git.
func DetectLocalIsWorktree(dir string) bool {
	isWT, _ := DetectLocalWorktreeMeta(dir)
	return isWT
}

// DetectLocalWorktreeMeta inspects `.git` walking upward from dir with zero git subprocesses,
// returning whether dir belongs to a linked worktree and its canonical git common directory path.
func DetectLocalWorktreeMeta(dir string) (isWorktree bool, commonDir string) {
	if strings.TrimSpace(dir) == "" {
		return false, ""
	}
	cur := filepath.Clean(dir)
	for {
		dotGit := filepath.Join(cur, ".git")
		fi, err := os.Lstat(dotGit)
		if err == nil {
			if fi.IsDir() {
				return false, canonicalLocalPath(dotGit)
			}
			gitDir := readLocalGitFileDir(cur)
			if gitDir == "" {
				return true, ""
			}
			if cd := readLocalCommonDir(gitDir); cd != "" {
				return true, canonicalLocalPath(cd)
			}
			return true, inferCommonDirFromWorktreeGitDir(gitDir)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return false, ""
		}
		cur = parent
	}
}

func canonicalLocalPath(p string) string {
	clean := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != "" {
		return filepath.Clean(resolved)
	}
	return clean
}

func readBoundedRootFile(dir, name string, limit int64) (string, bool) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", false
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(name)
	if err != nil {
		return "", false
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(data)), true
}

func readLocalGitFileDir(repoRoot string) string {
	raw, ok := readBoundedRootFile(repoRoot, ".git", 4096)
	if !ok {
		return ""
	}
	line, _, _ := strings.Cut(raw, "\n")
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "gitdir:") {
		return ""
	}
	target := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
	if target == "" {
		return ""
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(repoRoot, target)
	}
	return filepath.Clean(target)
}

func readLocalCommonDir(gitDir string) string {
	raw, ok := readBoundedRootFile(gitDir, "commondir", 4096)
	if !ok || raw == "" {
		return ""
	}
	line, _, _ := strings.Cut(raw, "\n")
	target := strings.TrimSpace(line)
	if target == "" {
		return ""
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(gitDir, target)
	}
	return filepath.Clean(target)
}

func inferCommonDirFromWorktreeGitDir(gitDir string) string {
	clean := filepath.Clean(gitDir)
	slash := filepath.ToSlash(clean)
	if idx := strings.LastIndex(slash, "/worktrees/"); idx > 0 {
		return canonicalLocalPath(filepath.FromSlash(slash[:idx]))
	}
	return canonicalLocalPath(clean)
}

// resolveRemoteGitMeta queries canonical git common-dir and worktree status on a remote
// machine in a single `git --no-optional-locks rev-parse` invocation.
func resolveRemoteGitMeta(ctx context.Context, ex Executor, machine, dir string, timeoutSec *float64) (isWorktree bool, commonDir string) {
	if ex == nil || machine == "" || dir == "" {
		return false, ""
	}
	res, err := ex.Exec(ctx, hc.ExecParams{
		Argv:    []string{"git", "--no-optional-locks", "rev-parse", "--git-common-dir", "--git-dir"},
		On:      machine,
		Cwd:     dir,
		Timeout: timeoutSec,
	})
	if err != nil || res.TimedOut || res.Code == nil || *res.Code != 0 {
		return false, ""
	}
	out, err := decodeExecOutput(res.Stdout)
	if err != nil {
		return false, ""
	}
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(out), "\r\n", "\n")), "\n")
	if len(lines) < 2 {
		return false, ""
	}
	normalizeRemote := func(p string) string {
		p = strings.TrimSpace(p)
		if p == "" {
			return ""
		}
		if strings.HasPrefix(p, "/") {
			return path.Clean(p)
		}
		return path.Clean(path.Join(dir, p))
	}
	common := normalizeRemote(lines[0])
	gitDir := normalizeRemote(lines[1])
	if common == "" {
		return false, ""
	}
	return gitDir != "" && common != gitDir, common
}

// SanitizeBranchSlug converts a git branch name (e.g. "feat/auth_v2") into a
// single path-safe directory slug ("feat-auth_v2").
func SanitizeBranchSlug(branch string) (string, error) {
	b := strings.TrimSpace(branch)
	if b == "" {
		return "", errors.New("branch name must not be empty")
	}
	if strings.HasPrefix(b, "-") {
		return "", fmt.Errorf("invalid branch name %q: must not start with '-'", branch)
	}
	var sb strings.Builder
	lastDash := false
	for _, r := range b {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '.':
			sb.WriteRune(r)
			lastDash = false
		case r == '/' || r == '\\' || r == '-' || r == ' ' || r == '\t' || r == ':':
			if sb.Len() > 0 && !lastDash {
				sb.WriteByte('-')
				lastDash = true
			}
		case r < 0x20 || r == 0x7f:
			return "", fmt.Errorf("invalid branch name %q: control character not allowed", branch)
		default:
			if sb.Len() > 0 && !lastDash {
				sb.WriteByte('-')
				lastDash = true
			}
		}
	}
	slug := strings.Trim(sb.String(), "-.")
	if slug == "" || slug == "." || slug == ".." {
		return "", fmt.Errorf("invalid branch name %q: empty path slug", branch)
	}
	return slug, nil
}

// ParseWorktreePorcelain parses output of `git worktree list --porcelain` (with or without `-z`).
func ParseWorktreePorcelain(raw string) ([]WorktreeInfo, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var lines []string
	if strings.ContainsRune(raw, '\x00') {
		lines = strings.Split(raw, "\x00")
	} else {
		lines = strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	}

	var out []WorktreeInfo
	var cur *WorktreeInfo
	flush := func() {
		if cur != nil && cur.Path != "" {
			if len(out) == 0 {
				cur.Main = true
			}
			out = append(out, *cur)
		}
		cur = nil
	}

	for _, ln := range lines {
		if ln == "" {
			flush()
			continue
		}
		switch {
		case strings.HasPrefix(ln, "worktree "):
			flush()
			cur = &WorktreeInfo{Path: strings.TrimPrefix(ln, "worktree ")}
		case cur == nil:
			continue
		case strings.HasPrefix(ln, "HEAD "):
			cur.HeadOID = strings.TrimSpace(strings.TrimPrefix(ln, "HEAD "))
		case strings.HasPrefix(ln, "branch "):
			ref := strings.TrimSpace(strings.TrimPrefix(ln, "branch "))
			cur.Branch = strings.TrimPrefix(ref, "refs/heads/")
		case ln == "detached":
			cur.Detached = true
		case ln == "bare":
			cur.Bare = true
		case ln == "locked":
			cur.Locked = true
		case strings.HasPrefix(ln, "locked "):
			cur.Locked = true
			cur.LockReason = strings.TrimSpace(strings.TrimPrefix(ln, "locked "))
		case ln == "prunable" || strings.HasPrefix(ln, "prunable "):
			cur.Prunable = true
		}
	}
	flush()
	return out, nil
}

// ResolveWorktreePath computes the destination path for a new worktree.
//
// Security invariant: when baseDirFromProject is true (sourced from <repo>/.ship.toml),
// baseDir MUST be a relative path strictly confined inside meta.MainRoot (no leading /,
// no ~, no .., no .git, and for local paths no symlink resolving outside MainRoot).
// Invalid project baseDir values (or invalid layouts) are refused with a warning and
// fall back cleanly to the XDG dedicated path.
func ResolveWorktreePath(
	meta WorktreeRepoMeta,
	machine, branch, layout, baseDir, explicitPath, dataHome string,
	baseDirFromProject bool,
) (dest string, effectiveLayout string, warning string, err error) {
	return resolveWorktreePathWithHome(meta, machine, branch, layout, baseDir, explicitPath, dataHome, "", baseDirFromProject)
}

func resolveWorktreePathWithHome(
	meta WorktreeRepoMeta,
	machine, branch, layout, baseDir, explicitPath, dataHome, remoteHome string,
	baseDirFromProject bool,
) (dest string, effectiveLayout string, warning string, err error) {
	if strings.TrimSpace(meta.MainRoot) == "" {
		return "", "", "", errors.New("repository root must not be empty")
	}
	slug, err := SanitizeBranchSlug(branch)
	if err != nil {
		return "", "", "", err
	}
	repoName := strings.TrimSpace(meta.RepoName)
	if repoName == "" {
		if machine != "" {
			repoName = path.Base(meta.MainRoot)
		} else {
			repoName = filepath.Base(meta.MainRoot)
		}
	}
	if repoName == "" || repoName == "." || repoName == "/" {
		repoName = "repo"
	}

	if dataHome == "" && machine == "" {
		dataHome = filepath.Dir(config.DefaultDataDir())
	}

	dedicatedDest := func() (string, error) {
		if machine != "" {
			dh := strings.TrimSpace(dataHome)
			if !path.IsAbs(dh) {
				if path.IsAbs(remoteHome) {
					dh = path.Join(remoteHome, ".local", "share")
				} else {
					return "", errors.New("cannot resolve absolute remote XDG_DATA_HOME or HOME for dedicated worktree path")
				}
			}
			return path.Join(dh, "ship-herdr", "worktrees", repoName, slug), nil
		}
		return filepath.Join(dataHome, "ship-herdr", "worktrees", repoName, slug), nil
	}
	siblingDest := func() string {
		if machine != "" {
			parent := path.Dir(path.Clean(meta.MainRoot))
			return path.Join(parent, ".worktrees", repoName+"-"+slug)
		}
		parent := filepath.Dir(filepath.Clean(meta.MainRoot))
		return filepath.Join(parent, ".worktrees", repoName+"-"+slug)
	}

	// 1. Explicit user CLI --path always wins.
	if ep := strings.TrimSpace(explicitPath); ep != "" {
		if machine == "" {
			ep = expandLocalHome(ep)
			ep = filepath.Clean(ep)
		} else {
			ep, err = expandRemoteHome(ep, remoteHome)
			if err != nil {
				return "", "", "", err
			}
			ep = path.Clean(ep)
		}
		return ep, "custom", "", nil
	}

	// 2. BaseDir override (strictly confined when sourced from .ship.toml).
	if bd := strings.TrimSpace(baseDir); bd != "" {
		if baseDirFromProject {
			cleanRel, verr := validateProjectWorktreeBaseDir(meta.MainRoot, machine, bd)
			if verr != nil {
				d, derr := dedicatedDest()
				if derr != nil {
					return "", "", "", derr
				}
				warn := fmt.Sprintf("refused project worktree base_dir %q (%v); falling back to XDG dedicated path", bd, verr)
				return d, config.WorktreeLayoutDedicated, warn, nil
			}
			if machine != "" {
				return path.Join(meta.MainRoot, cleanRel, slug), "project", "", nil
			}
			return filepath.Join(meta.MainRoot, filepath.FromSlash(cleanRel), slug), "project", "", nil
		}
		// User-owned config.toml base_dir.
		if machine == "" {
			bd = expandLocalHome(bd)
			return filepath.Join(filepath.Clean(bd), repoName+"-"+slug), "custom", "", nil
		}
		bd, err = expandRemoteHome(bd, remoteHome)
		if err != nil {
			return "", "", "", err
		}
		return path.Join(path.Clean(bd), repoName+"-"+slug), "custom", "", nil
	}

	// 3. Built-in layout: "sibling" vs "dedicated".
	normLayout, ok := config.NormalizeWorktreeLayout(layout)
	if !ok {
		d, derr := dedicatedDest()
		if derr != nil {
			return "", "", "", derr
		}
		warn := fmt.Sprintf("invalid worktree layout %q; falling back to XDG dedicated path", layout)
		return d, config.WorktreeLayoutDedicated, warn, nil
	}
	if normLayout == config.WorktreeLayoutDedicated {
		d, derr := dedicatedDest()
		if derr != nil {
			return "", "", "", derr
		}
		return d, config.WorktreeLayoutDedicated, "", nil
	}
	return siblingDest(), config.WorktreeLayoutSibling, "", nil
}

func expandRemoteHome(p, remoteHome string) (string, error) {
	if p == "~" {
		if !path.IsAbs(remoteHome) {
			return "", errors.New("cannot expand '~' on remote machine: remote HOME is unknown")
		}
		return remoteHome, nil
	}
	if strings.HasPrefix(p, "~/") {
		if !path.IsAbs(remoteHome) {
			return "", errors.New("cannot expand '~/' on remote machine: remote HOME is unknown")
		}
		return path.Join(remoteHome, p[2:]), nil
	}
	return p, nil
}

func validateProjectWorktreeBaseDir(mainRoot, machine, baseDir string) (string, error) {
	raw := strings.TrimSpace(baseDir)
	if raw == "" {
		return "", errors.New("empty path")
	}
	if strings.HasPrefix(raw, "~") {
		return "", errors.New("home-relative path not allowed in .ship.toml")
	}
	cleanRel, err := validateRelPath(raw)
	if err != nil {
		return "", err
	}
	if cleanRel == ".git" || strings.HasPrefix(cleanRel, ".git/") {
		return "", errors.New("cannot place worktrees inside .git")
	}
	// On local repos, verify no existing prefix component is a symlink escaping MainRoot.
	if machine == "" && mainRoot != "" {
		evalRoot, err := filepath.EvalSymlinks(mainRoot)
		if err != nil {
			evalRoot = filepath.Clean(mainRoot)
		}
		target := filepath.Join(mainRoot, filepath.FromSlash(cleanRel))
		if err := ensureLocalPathWithinRoot(evalRoot, target); err != nil {
			return "", err
		}
	}
	return cleanRel, nil
}

func ensureLocalPathWithinRoot(evalRoot, candidate string) error {
	// Walk up until we find an existing ancestor, then verify its real path stays inside evalRoot.
	cur := filepath.Clean(candidate)
	for {
		if _, err := os.Lstat(cur); err == nil {
			resolved, rerr := filepath.EvalSymlinks(cur)
			if rerr != nil {
				return fmt.Errorf("resolve symlink %q: %w", cur, rerr)
			}
			rel, rerr := filepath.Rel(evalRoot, resolved)
			if rerr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
				return fmt.Errorf("path escapes repository root via symlink (%s)", resolved)
			}
			return nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return nil
		}
		cur = parent
	}
}

func expandLocalHome(p string) string {
	if p == "~" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return home
		}
	}
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

// ResolveDataHome returns the absolute XDG data home directory for local or remote machines.
// Returns "" on remote machines if neither XDG_DATA_HOME nor HOME could be resolved as an absolute path.
func ResolveDataHome(ctx context.Context, exec Executor, machine string) string {
	dh, _ := resolveHostDirs(ctx, exec, machine)
	return dh
}

func resolveHostDirs(ctx context.Context, exec Executor, machine string) (dataHome, homeDir string) {
	if machine == "" {
		h, _ := os.UserHomeDir()
		return filepath.Dir(config.DefaultDataDir()), h
	}
	ex, err := resolveExecutor(exec, machine)
	if err != nil {
		return "", ""
	}
	timeout := 5.0
	res, err := ex.Exec(ctx, hc.ExecParams{
		Argv:    []string{"sh", "-c", `printf '%s\n%s' "${XDG_DATA_HOME:-}" "${HOME:-}"`},
		On:      machine,
		Timeout: &timeout,
	})
	if err != nil || res.Code == nil || *res.Code != 0 {
		return "", ""
	}
	out, derr := decodeExecOutput(res.Stdout)
	if derr != nil {
		return "", ""
	}
	parts := strings.SplitN(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n", 2)
	xdg := ""
	home := ""
	if len(parts) >= 1 {
		xdg = strings.TrimSpace(parts[0])
	}
	if len(parts) >= 2 {
		home = strings.TrimSpace(parts[1])
	}
	if path.IsAbs(home) {
		homeDir = path.Clean(home)
	}
	if path.IsAbs(xdg) {
		dataHome = path.Clean(xdg)
	} else if homeDir != "" {
		dataHome = path.Join(homeDir, ".local", "share")
	}
	return dataHome, homeDir
}

func verifyRemoteProjectBaseDir(ctx context.Context, ex Executor, machine, mainRoot, cleanRel string) error {
	script := `main_real=$(cd -P -- "$1" 2>/dev/null && pwd -P) || exit 46
cur="$1/$2"
while [ ! -e "$cur" ] && [ "$cur" != "/" ] && [ "$cur" != "." ]; do
  cur=$(dirname "$cur")
done
cur_real=$(cd -P -- "$cur" 2>/dev/null && pwd -P) || exit 45
case "$cur_real/" in "$main_real/"*) exit 0;; *) exit 45;; esac`
	timeout := 5.0
	res, err := ex.Exec(ctx, hc.ExecParams{
		Argv:    []string{"sh", "-c", script, "_", mainRoot, cleanRel},
		On:      machine,
		Timeout: &timeout,
	})
	if err != nil {
		return err
	}
	if res.Code == nil || *res.Code != 0 {
		return errors.New("path escapes repository root via symlink on remote host")
	}
	return nil
}

// InspectWorktreeRepo inspects git repository metadata for dir, including the main worktree root.
func InspectWorktreeRepo(ctx context.Context, exec Executor, machine, dir string) (WorktreeRepoMeta, []WorktreeInfo, error) {
	if strings.TrimSpace(dir) == "" {
		return WorktreeRepoMeta{}, nil, errors.New("dir must not be empty")
	}
	ex, err := resolveExecutor(exec, machine)
	if err != nil {
		return WorktreeRepoMeta{}, nil, err
	}
	timeout := 8.0
	revRes, err := ex.Exec(ctx, hc.ExecParams{
		Argv:    []string{"git", "rev-parse", "--show-toplevel", "--git-dir", "--git-common-dir", "--abbrev-ref", "HEAD"},
		On:      machine,
		Cwd:     dir,
		Timeout: &timeout,
	})
	if err != nil {
		return WorktreeRepoMeta{}, nil, err
	}
	if revRes.Code == nil || *revRes.Code != 0 {
		stderrBytes, _ := decodeExecOutput(revRes.Stderr)
		msg := strings.TrimSpace(string(stderrBytes))
		if msg == "" {
			msg = "not inside a git repository"
		}
		return WorktreeRepoMeta{}, nil, errors.New(msg)
	}
	revOut, err := decodeExecOutput(revRes.Stdout)
	if err != nil {
		return WorktreeRepoMeta{}, nil, err
	}
	lines := strings.Split(strings.TrimRight(strings.ReplaceAll(string(revOut), "\r\n", "\n"), "\n"), "\n")
	if len(lines) < 3 {
		return WorktreeRepoMeta{}, nil, errors.New("unexpected git rev-parse output")
	}
	repoRoot := strings.TrimSpace(lines[0])
	gitDir := strings.TrimSpace(lines[1])
	commonDir := strings.TrimSpace(lines[2])
	defaultBase := ""
	if len(lines) >= 4 {
		b := strings.TrimSpace(lines[3])
		if b != "" && b != "HEAD" {
			defaultBase = b
		}
	}
	resolveRel := func(base, p string) string {
		if p == "" {
			return ""
		}
		if machine != "" {
			if path.IsAbs(p) {
				return path.Clean(p)
			}
			return path.Clean(path.Join(base, p))
		}
		if filepath.IsAbs(p) {
			return filepath.Clean(p)
		}
		return filepath.Clean(filepath.Join(base, p))
	}
	absGitDir := resolveRel(dir, gitDir)
	absCommonDir := resolveRel(dir, commonDir)
	isWT := absGitDir != "" && absCommonDir != "" && absGitDir != absCommonDir

	wtRes, err := ex.Exec(ctx, hc.ExecParams{
		Argv:    []string{"git", "worktree", "list", "--porcelain", "-z"},
		On:      machine,
		Cwd:     repoRoot,
		Timeout: &timeout,
	})
	if err != nil {
		return WorktreeRepoMeta{}, nil, err
	}
	if wtRes.Code == nil || *wtRes.Code != 0 {
		stderrBytes, _ := decodeExecOutput(wtRes.Stderr)
		return WorktreeRepoMeta{}, nil, fmt.Errorf("git worktree list failed: %s", strings.TrimSpace(string(stderrBytes)))
	}
	wtOut, err := decodeExecOutput(wtRes.Stdout)
	if err != nil {
		return WorktreeRepoMeta{}, nil, err
	}
	wts, err := ParseWorktreePorcelain(string(wtOut))
	if err != nil {
		return WorktreeRepoMeta{}, nil, err
	}

	mainRoot := repoRoot
	for _, wt := range wts {
		if wt.Main && !wt.Bare && wt.Path != "" {
			mainRoot = wt.Path
			break
		}
	}
	repoName := filepath.Base(mainRoot)
	if machine != "" {
		repoName = path.Base(mainRoot)
	}
	meta := WorktreeRepoMeta{
		RepoRoot:    repoRoot,
		MainRoot:    mainRoot,
		RepoName:    repoName,
		CommonDir:   absCommonDir,
		DefaultBase: defaultBase,
		IsWorktree:  isWT,
	}
	return meta, wts, nil
}

// ListWorktrees lists all git worktrees for the repository containing dir, optionally
// enriching each non-bare worktree with dirty/ahead/behind status.
func ListWorktrees(ctx context.Context, exec Executor, machine, dir string, withStatus bool) (WorktreeRepoMeta, []WorktreeInfo, error) {
	meta, wts, err := InspectWorktreeRepo(ctx, exec, machine, dir)
	if err != nil {
		return WorktreeRepoMeta{}, nil, err
	}
	if !withStatus || len(wts) == 0 {
		return meta, wts, nil
	}

	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i := range wts {
		if wts[i].Bare || wts[i].Prunable || wts[i].Path == "" {
			continue
		}
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			sum, serr := InspectGitSummary(ctx, exec, machine, wts[idx].Path)
			if serr == nil && sum.IsRepo {
				wts[idx].DirtyCount = sum.DirtyCount
				wts[idx].Ahead = sum.Ahead
				wts[idx].Behind = sum.Behind
			}
		}()
	}
	wg.Wait()
	return meta, wts, nil
}

// LoadRepoShipConfig reads and parses <mainRoot>/.ship.toml (capped at 64 KiB).
// Returns (zero, false, nil) when no .ship.toml exists.
func LoadRepoShipConfig(ctx context.Context, exec Executor, machine, mainRoot string) (config.ProjectConfig, bool, error) {
	if strings.TrimSpace(mainRoot) == "" {
		return config.ProjectConfig{}, false, nil
	}
	if machine == "" {
		root, err := os.OpenRoot(mainRoot)
		if err != nil {
			if os.IsNotExist(err) {
				return config.ProjectConfig{}, false, nil
			}
			return config.ProjectConfig{}, false, err
		}
		defer root.Close()
		f, err := root.Open(".ship.toml")
		if err != nil {
			if os.IsNotExist(err) {
				return config.ProjectConfig{}, false, nil
			}
			if strings.Contains(err.Error(), "escapes from parent") {
				return config.ProjectConfig{}, false, fmt.Errorf(".ship.toml ignored: it must live inside the repository (symlinks pointing outside the repo are not followed)")
			}
			return config.ProjectConfig{}, false, err
		}
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, maxShipConfigBytes+1))
		if err != nil {
			return config.ProjectConfig{}, false, err
		}
		if len(data) > maxShipConfigBytes {
			return config.ProjectConfig{}, true, fmt.Errorf(".ship.toml exceeds %d byte limit", maxShipConfigBytes)
		}
		pc, err := config.ParseProjectConfig(data)
		return pc, true, err
	}

	ex, err := resolveExecutor(exec, machine)
	if err != nil {
		return config.ProjectConfig{}, false, err
	}
	p := path.Join(mainRoot, ".ship.toml")
	timeout := 5.0
	res, err := ex.Exec(ctx, hc.ExecParams{
		Argv:    []string{"sh", "-c", `if [ ! -f "$1" ]; then exit 44; fi; head -c 65537 -- "$1"`, "_", p},
		On:      machine,
		Timeout: &timeout,
	})
	if err != nil {
		return config.ProjectConfig{}, false, err
	}
	if res.Code != nil && *res.Code == 44 {
		return config.ProjectConfig{}, false, nil
	}
	if res.Code == nil || *res.Code != 0 {
		return config.ProjectConfig{}, false, nil
	}
	data, err := decodeExecOutput(res.Stdout)
	if err != nil {
		return config.ProjectConfig{}, false, err
	}
	if len(data) > maxShipConfigBytes {
		return config.ProjectConfig{}, true, fmt.Errorf(".ship.toml exceeds %d byte limit", maxShipConfigBytes)
	}
	pc, err := config.ParseProjectConfig(data)
	return pc, true, err
}

// CreateWorktree creates a new git worktree, copies configured untracked files from
// the main worktree, and optionally runs a trusted setup command.
func CreateWorktree(ctx context.Context, exec Executor, params CreateWorktreeParams) (CreateWorktreeResult, error) {
	branch := strings.TrimSpace(params.Branch)
	if branch == "" {
		return CreateWorktreeResult{}, errors.New("branch name is required")
	}
	if strings.HasPrefix(branch, "-") {
		return CreateWorktreeResult{}, fmt.Errorf("invalid branch name %q", branch)
	}
	base := strings.TrimSpace(params.Base)
	if strings.HasPrefix(base, "-") {
		return CreateWorktreeResult{}, fmt.Errorf("invalid base ref %q", base)
	}

	ex, err := resolveExecutor(exec, params.Machine)
	if err != nil {
		return CreateWorktreeResult{}, err
	}
	meta, _, err := InspectWorktreeRepo(ctx, ex, params.Machine, params.Dir)
	if err != nil {
		return CreateWorktreeResult{}, err
	}

	// Validate branch ref syntax via git itself.
	chkRes, err := ex.Exec(ctx, hc.ExecParams{
		Argv: []string{"git", "check-ref-format", "--branch", branch},
		On:   params.Machine,
		Cwd:  meta.MainRoot,
	})
	if err != nil {
		return CreateWorktreeResult{}, err
	}
	if chkRes.Code == nil || *chkRes.Code != 0 {
		return CreateWorktreeResult{}, fmt.Errorf("invalid git branch name %q", branch)
	}

	dataHome := strings.TrimSpace(params.DataHome)
	remoteHome := ""
	if params.Machine != "" {
		dh, rh := resolveHostDirs(ctx, ex, params.Machine)
		if dataHome == "" {
			dataHome = dh
		}
		remoteHome = rh
	} else if dataHome == "" {
		dataHome = filepath.Dir(config.DefaultDataDir())
	}

	baseDir := params.BaseDir
	baseDirFromProj := params.BaseDirFromProject
	var warnings []string

	// On remote machines, also verify symlink confinement of project base_dir on the remote host.
	if params.Machine != "" && baseDirFromProj && strings.TrimSpace(baseDir) != "" && strings.TrimSpace(params.ExplicitPath) == "" {
		if cleanRel, verr := validateProjectWorktreeBaseDir(meta.MainRoot, params.Machine, baseDir); verr == nil {
			if rerr := verifyRemoteProjectBaseDir(ctx, ex, params.Machine, meta.MainRoot, cleanRel); rerr != nil {
				warnings = append(warnings, fmt.Sprintf("refused project worktree base_dir %q (%v); falling back to XDG dedicated path", baseDir, rerr))
				baseDir = ""
				baseDirFromProj = false
				params.Layout = config.WorktreeLayoutDedicated
			}
		}
	}

	dest, effLayout, pathWarn, err := resolveWorktreePathWithHome(
		meta, params.Machine, branch, params.Layout, baseDir, params.ExplicitPath, dataHome, remoteHome, baseDirFromProj,
	)
	if err != nil {
		return CreateWorktreeResult{}, err
	}

	if pathWarn != "" {
		warnings = append(warnings, pathWarn)
	}

	// Ensure parent directory exists.
	if params.Machine == "" {
		// #nosec G301 -- git worktree parent directory is a user project dir (0755, subject to umask)
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return CreateWorktreeResult{}, fmt.Errorf("create worktree parent dir: %w", err)
		}
	} else {
		parentDir := path.Dir(dest)
		mkRes, mkErr := ex.Exec(ctx, hc.ExecParams{
			Argv: []string{"mkdir", "-p", "--", parentDir},
			On:   params.Machine,
		})
		if mkErr != nil {
			return CreateWorktreeResult{}, mkErr
		}
		if mkRes.Code == nil || *mkRes.Code != 0 {
			se, _ := decodeExecOutput(mkRes.Stderr)
			return CreateWorktreeResult{}, fmt.Errorf("create remote worktree dir: %s", strings.TrimSpace(string(se)))
		}
	}

	// Determine whether branch already exists locally, on origin, or is new.
	var addArgv []string
	if base != "" {
		addArgv = []string{"git", "worktree", "add", "-b", branch, "--", dest, base}
	} else if gitRefExists(ctx, ex, params.Machine, meta.MainRoot, "refs/heads/"+branch) {
		addArgv = []string{"git", "worktree", "add", "--", dest, branch}
	} else if gitRefExists(ctx, ex, params.Machine, meta.MainRoot, "refs/remotes/origin/"+branch) {
		addArgv = []string{"git", "worktree", "add", "--track", "-b", branch, "--", dest, "origin/" + branch}
	} else {
		addArgv = []string{"git", "worktree", "add", "-b", branch, "--", dest}
	}

	addRes, err := ex.Exec(ctx, hc.ExecParams{
		Argv: addArgv,
		On:   params.Machine,
		Cwd:  meta.MainRoot,
	})
	if err != nil {
		return CreateWorktreeResult{}, err
	}
	if addRes.Code == nil || *addRes.Code != 0 {
		se, _ := decodeExecOutput(addRes.Stderr)
		return CreateWorktreeResult{}, fmt.Errorf("git worktree add failed: %s", strings.TrimSpace(string(se)))
	}

	result := CreateWorktreeResult{
		Path:     dest,
		Branch:   branch,
		Layout:   effLayout,
		Repo:     meta,
		Warnings: warnings,
	}

	// Copy configured relative files from MainRoot into dest.
	for _, rawFile := range params.CopyFiles {
		copied, cwarn := copyWorktreeFile(ctx, ex, params.Machine, meta.MainRoot, dest, rawFile)
		if copied {
			result.CopiedFiles = append(result.CopiedFiles, rawFile)
		}
		if cwarn != "" {
			result.Warnings = append(result.Warnings, cwarn)
		}
	}

	// Run optional trusted setup command inside dest.
	if setupCmd := strings.TrimSpace(params.SetupCmd); setupCmd != "" {
		result.SetupRan = true
		timeout := worktreeSetupTimout.Seconds()
		sRes, sErr := ex.Exec(ctx, hc.ExecParams{
			Line:    setupCmd,
			On:      params.Machine,
			Cwd:     dest,
			Timeout: &timeout,
		})
		if sErr != nil {
			result.SetupError = sErr.Error()
		} else if sRes.TimedOut {
			result.SetupError = "setup_cmd timed out"
		} else if sRes.Code == nil || *sRes.Code != 0 {
			se, _ := decodeExecOutput(sRes.Stderr)
			so, _ := decodeExecOutput(sRes.Stdout)
			msg := strings.TrimSpace(string(se))
			if msg == "" {
				msg = strings.TrimSpace(string(so))
			}
			if msg == "" && sRes.Code != nil {
				msg = fmt.Sprintf("exit code %d", *sRes.Code)
			}
			result.SetupError = msg
		} else {
			so, _ := decodeExecOutput(sRes.Stdout)
			result.SetupOutput = strings.TrimSpace(string(so))
		}
	}

	return result, nil
}

func gitRefExists(ctx context.Context, ex Executor, machine, cwd, ref string) bool {
	res, err := ex.Exec(ctx, hc.ExecParams{
		Argv: []string{"git", "show-ref", "--verify", "--quiet", ref},
		On:   machine,
		Cwd:  cwd,
	})
	return err == nil && res.Code != nil && *res.Code == 0
}

func copyWorktreeFile(ctx context.Context, ex Executor, machine, mainRoot, destRoot, rawRel string) (bool, string) {
	rawRel = strings.TrimSpace(rawRel)
	if rawRel == "" {
		return false, ""
	}
	if strings.HasPrefix(rawRel, "~") {
		return false, fmt.Sprintf("skipped unsafe copy_files entry %q", rawRel)
	}
	cleanRel, err := validateRelPath(rawRel)
	if err != nil || cleanRel == ".git" || strings.HasPrefix(cleanRel, ".git/") {
		return false, fmt.Sprintf("skipped unsafe copy_files entry %q", rawRel)
	}

	if machine == "" {
		evalRoot, err := filepath.EvalSymlinks(mainRoot)
		if err != nil {
			evalRoot = filepath.Clean(mainRoot)
		}
		evalDest, err := filepath.EvalSymlinks(destRoot)
		if err != nil {
			evalDest = filepath.Clean(destRoot)
		}
		src := filepath.Join(mainRoot, filepath.FromSlash(cleanRel))
		fi, err := os.Lstat(src)
		if err != nil {
			if os.IsNotExist(err) {
				return false, ""
			}
			return false, fmt.Sprintf("copy %s: %v", cleanRel, err)
		}
		if err := ensureLocalPathWithinRoot(evalRoot, src); err != nil {
			return false, fmt.Sprintf("skipped copy_files entry %q: %v", cleanRel, err)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			fi, err = os.Stat(src)
			if err != nil {
				return false, fmt.Sprintf("copy %s: %v", cleanRel, err)
			}
		}
		if !fi.Mode().IsRegular() {
			return false, fmt.Sprintf("skipped non-regular copy_files entry %q", cleanRel)
		}
		if fi.Size() > maxCopyFileBytes {
			return false, fmt.Sprintf("skipped %s (exceeds %d MiB copy limit)", cleanRel, maxCopyFileBytes/(1024*1024))
		}

		dst := filepath.Join(destRoot, filepath.FromSlash(cleanRel))
		// Verify destination and all existing ancestor directories stay strictly inside destRoot
		// and refuse to overwrite a symlink at dst (e.g. checked-out branch with .env -> ~/.bashrc).
		if err := ensureLocalPathWithinRoot(evalDest, dst); err != nil {
			return false, fmt.Sprintf("skipped copy_files target %q: %v", cleanRel, err)
		}
		if dfi, derr := os.Lstat(dst); derr == nil {
			if dfi.Mode()&os.ModeSymlink != 0 || !dfi.Mode().IsRegular() {
				return false, fmt.Sprintf("skipped copy_files target %q: destination is a symlink or non-regular file", cleanRel)
			}
		}
		dstParent := filepath.Dir(dst)
		// #nosec G301 -- worktree subdirectory is a user project dir (0755, subject to umask)
		if err := os.MkdirAll(dstParent, 0o755); err != nil {
			return false, fmt.Sprintf("copy %s: %v", cleanRel, err)
		}
		if err := ensureLocalPathWithinRoot(evalDest, dstParent); err != nil {
			return false, fmt.Sprintf("skipped copy_files target %q: %v", cleanRel, err)
		}
		if dfi, derr := os.Lstat(dst); derr == nil {
			if dfi.Mode()&os.ModeSymlink != 0 || !dfi.Mode().IsRegular() {
				return false, fmt.Sprintf("skipped copy_files target %q: destination is a symlink or non-regular file", cleanRel)
			}
		}
		// #nosec G304 -- src confined inside mainRoot via ensureLocalPathWithinRoot and regular-file/size checks above
		data, err := os.ReadFile(src)
		if err != nil {
			return false, fmt.Sprintf("copy %s: %v", cleanRel, err)
		}
		// #nosec G703 -- dst confined inside evalDest via ensureLocalPathWithinRoot and Lstat symlink checks above
		if err := os.WriteFile(dst, data, fi.Mode().Perm()); err != nil {
			return false, fmt.Sprintf("copy %s: %v", cleanRel, err)
		}
		return true, ""
	}

	// Remote machine copy using positional parameters and POSIX cd -P / pwd -P confinement
	// on BOTH source (inside mainRoot) and destination (inside destRoot), plus 10 MiB size cap.
	script := `main_real=$(cd -P -- "$1" 2>/dev/null && pwd -P) || exit 46
dest_real=$(cd -P -- "$2" 2>/dev/null && pwd -P) || exit 46
src="$1/$3"
if [ ! -e "$src" ]; then exit 44; fi
if [ -L "$src" ] || [ ! -f "$src" ]; then exit 45; fi
src_dir_real=$(cd -P -- "$(dirname "$src")" 2>/dev/null && pwd -P) || exit 45
case "$src_dir_real/" in "$main_real/"*) ;; *) exit 45;; esac
sz=$(wc -c < "$src" 2>/dev/null | tr -d '[:space:]')
if [ -z "$sz" ] || [ "$sz" -gt "$4" ]; then exit 47; fi
dst="$2/$3"
if [ -L "$dst" ]; then exit 48; fi
if [ -e "$dst" ] && [ ! -f "$dst" ]; then exit 48; fi
dst_parent=$(dirname "$dst")
cur="$dst_parent"
while [ ! -e "$cur" ] && [ "$cur" != "/" ] && [ "$cur" != "." ]; do cur=$(dirname "$cur"); done
cur_real=$(cd -P -- "$cur" 2>/dev/null && pwd -P) || exit 48
case "$cur_real/" in "$dest_real/"*) ;; *) exit 48;; esac
mkdir -p -- "$dst_parent" || exit 48
dst_dir_real=$(cd -P -- "$dst_parent" 2>/dev/null && pwd -P) || exit 48
case "$dst_dir_real/" in "$dest_real/"*) ;; *) exit 48;; esac
if [ -L "$dst" ]; then exit 48; fi
cp -p -- "$src" "$dst"`
	res, err := ex.Exec(ctx, hc.ExecParams{
		Argv: []string{"sh", "-c", script, "_", mainRoot, destRoot, cleanRel, fmt.Sprintf("%d", maxCopyFileBytes)},
		On:   machine,
	})
	if err != nil {
		return false, fmt.Sprintf("copy %s: %v", cleanRel, err)
	}
	if res.Code != nil && *res.Code == 44 {
		return false, ""
	}
	if res.Code != nil && *res.Code == 45 {
		return false, fmt.Sprintf("skipped non-regular/escaping copy_files source %q", cleanRel)
	}
	if res.Code != nil && *res.Code == 47 {
		return false, fmt.Sprintf("skipped %s (exceeds %d MiB copy limit)", cleanRel, maxCopyFileBytes/(1024*1024))
	}
	if res.Code != nil && *res.Code == 48 {
		return false, fmt.Sprintf("skipped copy_files target %q: destination is a symlink or escapes worktree", cleanRel)
	}
	if res.Code == nil || *res.Code != 0 {
		se, _ := decodeExecOutput(res.Stderr)
		return false, fmt.Sprintf("copy %s failed: %s", cleanRel, strings.TrimSpace(string(se)))
	}
	return true, ""
}

// RemoveWorktree removes a linked git worktree and optionally deletes its local branch.
func RemoveWorktree(ctx context.Context, exec Executor, machine, repoDir, targetPath, branchName string, force, deleteBranch bool) (RemoveWorktreeResult, error) {
	targetPath = strings.TrimSpace(targetPath)
	if targetPath == "" {
		return RemoveWorktreeResult{}, errors.New("worktree path is required")
	}
	ex, err := resolveExecutor(exec, machine)
	if err != nil {
		return RemoveWorktreeResult{}, err
	}

	argv := []string{"git", "worktree", "remove"}
	if force {
		argv = append(argv, "--force")
	}
	argv = append(argv, "--", targetPath)

	res, err := ex.Exec(ctx, hc.ExecParams{
		Argv: argv,
		On:   machine,
		Cwd:  repoDir,
	})
	if err != nil {
		return RemoveWorktreeResult{}, err
	}
	if res.Code == nil || *res.Code != 0 {
		se, _ := decodeExecOutput(res.Stderr)
		return RemoveWorktreeResult{}, fmt.Errorf("git worktree remove failed: %s", strings.TrimSpace(string(se)))
	}

	out := RemoveWorktreeResult{
		Path:   targetPath,
		Branch: strings.TrimSpace(branchName),
	}
	if deleteBranch && out.Branch != "" && !strings.HasPrefix(out.Branch, "-") {
		delFlag := "-d"
		if force {
			delFlag = "-D"
		}
		bRes, bErr := ex.Exec(ctx, hc.ExecParams{
			Argv: []string{"git", "branch", delFlag, "--", out.Branch},
			On:   machine,
			Cwd:  repoDir,
		})
		if bErr != nil {
			out.BranchError = bErr.Error()
		} else if bRes.Code == nil || *bRes.Code != 0 {
			se, _ := decodeExecOutput(bRes.Stderr)
			out.BranchError = strings.TrimSpace(string(se))
		} else {
			out.BranchDeleted = true
		}
	}
	return out, nil
}

// PruneWorktrees runs `git worktree prune [-n] -v` and returns pruned worktree summaries.
func PruneWorktrees(ctx context.Context, exec Executor, machine, repoDir string, dryRun bool) (PruneWorktreesResult, error) {
	ex, err := resolveExecutor(exec, machine)
	if err != nil {
		return PruneWorktreesResult{}, err
	}
	argv := []string{"git", "worktree", "prune", "-v"}
	if dryRun {
		argv = append(argv, "--dry-run")
	}
	res, err := ex.Exec(ctx, hc.ExecParams{
		Argv: argv,
		On:   machine,
		Cwd:  repoDir,
	})
	if err != nil {
		return PruneWorktreesResult{}, err
	}
	if res.Code == nil || *res.Code != 0 {
		se, _ := decodeExecOutput(res.Stderr)
		return PruneWorktreesResult{}, fmt.Errorf("git worktree prune failed: %s", strings.TrimSpace(string(se)))
	}
	so, _ := decodeExecOutput(res.Stdout)
	se, _ := decodeExecOutput(res.Stderr)
	combined := strings.TrimSpace(string(so) + "\n" + string(se))
	var pruned []string
	for _, ln := range strings.Split(combined, "\n") {
		ln = strings.TrimSpace(ln)
		if ln != "" {
			pruned = append(pruned, ln)
		}
	}
	return PruneWorktreesResult{
		DryRun:  dryRun,
		Pruned:  pruned,
		Summary: combined,
	}, nil
}
