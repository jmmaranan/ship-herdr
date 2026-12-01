package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

const (
	// WorktreeLayoutSibling places worktrees in <parent>/.worktrees/<repo>-<branch>.
	WorktreeLayoutSibling = "sibling"
	// WorktreeLayoutDedicated places worktrees in <XDG_DATA_HOME>/ship-herdr/worktrees/<repo>/<branch>.
	WorktreeLayoutDedicated = "dedicated"
)

// WorktreeConfig configures git worktree creation, hooks, and cleanup defaults.
type WorktreeConfig struct {
	Layout              string   `toml:"layout,omitempty"`
	BaseDir             string   `toml:"base_dir,omitempty"`
	BaseBranch          string   `toml:"base_branch,omitempty"`
	CopyFiles           []string `toml:"copy_files,omitempty"`
	SetupCmd            string   `toml:"setup_cmd,omitempty"`
	Recipe              string   `toml:"recipe,omitempty"`
	DeleteBranchDefault bool     `toml:"delete_branch_default,omitempty"`
}

// ProjectConfig represents an optional per-repository <repo>/.ship.toml file.
type ProjectConfig struct {
	Worktree WorktreeConfig `toml:"worktree"`
}

// MergedWorktreeConfig captures the effective worktree configuration alongside
// provenance flags so callers can enforce strict confinement and hook trust on
// settings sourced from an untrusted repository's .ship.toml.
type MergedWorktreeConfig struct {
	Config               WorktreeConfig
	SetupFromProject     bool
	BaseDirFromProject   bool
	LayoutFromProject    bool
	InvalidProjectLayout string
}

// NormalizeWorktreeLayout validates and normalizes a worktree layout string.
// An empty string returns ("", true). Valid values are "sibling" and "dedicated".
func NormalizeWorktreeLayout(raw string) (string, bool) {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case "":
		return "", true
	case WorktreeLayoutSibling:
		return WorktreeLayoutSibling, true
	case WorktreeLayoutDedicated:
		return WorktreeLayoutDedicated, true
	default:
		return "", false
	}
}

// DefaultWorktreeConfig returns the built-in worktree defaults.
func DefaultWorktreeConfig() WorktreeConfig {
	return WorktreeConfig{
		Layout: WorktreeLayoutSibling,
	}
}

// ParseProjectConfig parses a repository's .ship.toml payload.
func ParseProjectConfig(data []byte) (ProjectConfig, error) {
	var pc ProjectConfig
	if len(data) == 0 {
		return pc, nil
	}
	if _, err := toml.Decode(string(data), &pc); err != nil {
		return ProjectConfig{}, fmt.Errorf("parse .ship.toml: %w", err)
	}
	return pc, nil
}

// MergeWorktreeConfig merges worktree settings with precedence:
// override (CLI/TUI dialog) > project (.ship.toml) > global (config.toml).
//
// Security invariants:
//   - SetupFromProject is true iff the effective SetupCmd came from .ship.toml.
//   - BaseDirFromProject is true iff the effective BaseDir came from .ship.toml.
//   - Invalid layout values in .ship.toml force WorktreeLayoutDedicated (XDG) and
//     record InvalidProjectLayout so callers can emit a clear warning.
//   - DeleteBranchDefault from .ship.toml is intentionally ignored so an untrusted
//     repo cannot turn on branch deletion by default.
func MergeWorktreeConfig(global, project, override WorktreeConfig) MergedWorktreeConfig {
	eff := global
	if norm, ok := NormalizeWorktreeLayout(eff.Layout); ok && norm != "" {
		eff.Layout = norm
	} else {
		eff.Layout = WorktreeLayoutSibling
	}
	eff.BaseDir = strings.TrimSpace(eff.BaseDir)
	eff.BaseBranch = strings.TrimSpace(eff.BaseBranch)
	eff.SetupCmd = strings.TrimSpace(eff.SetupCmd)
	eff.Recipe = strings.TrimSpace(eff.Recipe)
	eff.CopyFiles = dedupeNonEmptyStrings(eff.CopyFiles)

	out := MergedWorktreeConfig{Config: eff}

	// Layer 2: per-project .ship.toml.
	if raw := strings.TrimSpace(project.Layout); raw != "" {
		if norm, ok := NormalizeWorktreeLayout(raw); ok && norm != "" {
			out.Config.Layout = norm
			out.LayoutFromProject = true
		} else {
			out.Config.Layout = WorktreeLayoutDedicated
			out.LayoutFromProject = true
			out.InvalidProjectLayout = raw
		}
	}
	if bd := strings.TrimSpace(project.BaseDir); bd != "" {
		out.Config.BaseDir = bd
		out.BaseDirFromProject = true
	}
	if bb := strings.TrimSpace(project.BaseBranch); bb != "" {
		out.Config.BaseBranch = bb
	}
	if len(project.CopyFiles) > 0 {
		out.Config.CopyFiles = dedupeNonEmptyStrings(append(out.Config.CopyFiles, project.CopyFiles...))
	}
	if sc := strings.TrimSpace(project.SetupCmd); sc != "" {
		out.Config.SetupCmd = sc
		out.SetupFromProject = true
	}
	if rc := strings.TrimSpace(project.Recipe); rc != "" {
		out.Config.Recipe = rc
	}

	// Layer 3: explicit CLI flags or TUI dialog choices.
	if raw := strings.TrimSpace(override.Layout); raw != "" {
		if norm, ok := NormalizeWorktreeLayout(raw); ok && norm != "" {
			out.Config.Layout = norm
			out.LayoutFromProject = false
			out.InvalidProjectLayout = ""
			// Explicit layout toggle supersedes any inherited BaseDir unless override also sets BaseDir.
			if strings.TrimSpace(override.BaseDir) == "" {
				out.Config.BaseDir = ""
				out.BaseDirFromProject = false
			}
		}
	}
	if bd := strings.TrimSpace(override.BaseDir); bd != "" {
		out.Config.BaseDir = bd
		out.BaseDirFromProject = false
	}
	if bb := strings.TrimSpace(override.BaseBranch); bb != "" {
		out.Config.BaseBranch = bb
	}
	if len(override.CopyFiles) > 0 {
		out.Config.CopyFiles = dedupeNonEmptyStrings(append(out.Config.CopyFiles, override.CopyFiles...))
	}
	if sc := strings.TrimSpace(override.SetupCmd); sc != "" {
		out.Config.SetupCmd = sc
		out.SetupFromProject = false
	}
	if rc := strings.TrimSpace(override.Recipe); rc != "" {
		out.Config.Recipe = rc
	}
	if override.DeleteBranchDefault {
		out.Config.DeleteBranchDefault = true
	}

	return out
}

func dedupeNonEmptyStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// DefaultDataDir resolves $XDG_DATA_HOME/ship-herdr (default ~/.local/share/ship-herdr).
func DefaultDataDir() string {
	if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
		return filepath.Join(xdg, "ship-herdr")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(os.TempDir(), fmt.Sprintf("ship-herdr-data-%d", os.Getuid()))
	}
	return filepath.Join(home, ".local", "share", "ship-herdr")
}

// DefaultTrustedHooksPath returns the path storing trusted .ship.toml setup_cmd digests.
func DefaultTrustedHooksPath() string {
	return filepath.Join(DefaultDataDir(), "trusted-hooks.json")
}

// HookCommandHash returns a deterministic SHA-256 hex digest of a setup command.
func HookCommandHash(cmd string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(cmd)))
	return hex.EncodeToString(sum[:])
}

// HookRepoKey builds the trust-store key for a repository on a local or remote machine.
func HookRepoKey(machine, canonicalMainRoot string) string {
	return strings.TrimSpace(machine) + "|" + strings.TrimSpace(canonicalMainRoot)
}

type trustedHooksFile struct {
	Repos map[string]string `json:"repos"`
}

// IsWorktreeHookTrusted reports whether setupCmd for repoKey has been explicitly
// trusted in the store file at storePath (defaults to DefaultTrustedHooksPath()).
func IsWorktreeHookTrusted(storePath, repoKey, setupCmd string) bool {
	if strings.TrimSpace(repoKey) == "" || strings.TrimSpace(setupCmd) == "" {
		return false
	}
	if storePath == "" {
		storePath = DefaultTrustedHooksPath()
	}
	data, err := os.ReadFile(storePath)
	if err != nil {
		return false
	}
	var f trustedHooksFile
	if err := json.Unmarshal(data, &f); err != nil {
		return false
	}
	want := HookCommandHash(setupCmd)
	return f.Repos != nil && f.Repos[repoKey] == want
}

// TrustWorktreeHook records repoKey -> SHA-256(setupCmd) atomically in storePath.
func TrustWorktreeHook(storePath, repoKey, setupCmd string) error {
	if strings.TrimSpace(repoKey) == "" {
		return fmt.Errorf("repo key must not be empty")
	}
	if strings.TrimSpace(setupCmd) == "" {
		return fmt.Errorf("setup command must not be empty")
	}
	if storePath == "" {
		storePath = DefaultTrustedHooksPath()
	}
	var f trustedHooksFile
	if data, err := os.ReadFile(storePath); err == nil {
		_ = json.Unmarshal(data, &f)
	}
	if f.Repos == nil {
		f.Repos = make(map[string]string)
	}
	f.Repos[repoKey] = HookCommandHash(setupCmd)

	dir := filepath.Dir(storePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create trust store dir: %w", err)
	}
	encoded, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')

	tmp, err := os.CreateTemp(dir, ".trusted-hooks-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(encoded); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, storePath); err != nil {
		return err
	}
	cleanup = false
	return nil
}
