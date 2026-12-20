package diag

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

//go:embed troubleshoot_brief.md
var troubleshootBriefDoc string

const (
	// TroubleshootDirPrefix is the prefix for private per-session troubleshooting temp directories.
	TroubleshootDirPrefix = "ship-diag-"
	// TroubleshootStaleAge is the minimum age before an own-UID stale troubleshoot dir is swept.
	TroubleshootStaleAge = 24 * time.Hour

	troubleshootDiagnosticsFile = "diagnostics.md"
	troubleshootBriefFile       = "BRIEF.md"
)

// TroubleshootBrief returns the embedded Markdown instructions written to BRIEF.md
// inside each private local troubleshooting directory.
func TroubleshootBrief() string {
	return troubleshootBriefDoc
}

// TroubleshootPrompt returns the concise initial prompt passed to the local coding agent
// (via direct argv / PromptFlag with zero shell interpolation).
func TroubleshootPrompt() string {
	return "Read BRIEF.md and diagnostics.md in this directory. Follow BRIEF.md strictly: start with Phase 1 local triage, never clone/fork or open PRs, and ask for explicit user approval before filing any GitHub issue."
}

// PrepareTroubleshootDir creates a private 0700 ship-diag-* directory under baseDir
// (defaulting to os.TempDir()), sweeps own-UID stale directories older than 24h,
// and writes diagnostics.md (0600) and BRIEF.md (0600) inside it via os.OpenRoot.
func PrepareTroubleshootDir(baseDir, markdown string) (string, error) {
	return PrepareTroubleshootDirExcluding(baseDir, markdown, nil)
}

// PrepareTroubleshootDirExcluding behaves like PrepareTroubleshootDir while preserving
// any stale ship-diag-* directories whose cleaned paths appear in activeDirs (e.g. cwds
// of currently open local troubleshoot panes).
func PrepareTroubleshootDirExcluding(baseDir, markdown string, activeDirs map[string]bool) (string, error) {
	if strings.TrimSpace(baseDir) == "" {
		baseDir = os.TempDir()
	}
	SweepStaleTroubleshootDirsExcluding(baseDir, time.Now(), TroubleshootStaleAge, activeDirs)

	dirPath, err := os.MkdirTemp(baseDir, TroubleshootDirPrefix)
	if err != nil {
		return "", fmt.Errorf("create troubleshoot dir: %w", err)
	}
	cleanupOnErr := true
	defer func() {
		if cleanupOnErr {
			_ = os.RemoveAll(dirPath)
		}
	}()

	root, err := os.OpenRoot(dirPath)
	if err != nil {
		return "", fmt.Errorf("open troubleshoot root: %w", err)
	}
	defer func() { _ = root.Close() }()

	if err := writePrivateRootFile(root, troubleshootDiagnosticsFile, markdown); err != nil {
		return "", fmt.Errorf("write %s: %w", troubleshootDiagnosticsFile, err)
	}
	if err := writePrivateRootFile(root, troubleshootBriefFile, troubleshootBriefDoc); err != nil {
		return "", fmt.Errorf("write %s: %w", troubleshootBriefFile, err)
	}

	cleanupOnErr = false
	return dirPath, nil
}

func writePrivateRootFile(root *os.Root, name, content string) error {
	f, err := root.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// SweepStaleTroubleshootDirs removes own-UID ship-diag-* directories under baseDir
// whose modification time is at least maxAge older than now. Symlinks, non-directories,
// and directories owned by other users are always skipped.
func SweepStaleTroubleshootDirs(baseDir string, now time.Time, maxAge time.Duration) int {
	return SweepStaleTroubleshootDirsExcluding(baseDir, now, maxAge, nil)
}

func canonicalizeDirPath(p string) string {
	clean := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != "" {
		return filepath.Clean(resolved)
	}
	return clean
}

// SweepStaleTroubleshootDirsExcluding behaves like SweepStaleTroubleshootDirs while
// skipping any directory whose cleaned or symlink-resolved path is present in activeDirs.
func SweepStaleTroubleshootDirsExcluding(baseDir string, now time.Time, maxAge time.Duration, activeDirs map[string]bool) int {
	if strings.TrimSpace(baseDir) == "" || maxAge <= 0 {
		return 0
	}
	entries, err := os.ReadDir(baseDir)
	if err != nil {
		return 0
	}
	var excluded map[string]bool
	if len(activeDirs) > 0 {
		excluded = make(map[string]bool, len(activeDirs)*2)
		for k, v := range activeDirs {
			if !v || strings.TrimSpace(k) == "" {
				continue
			}
			clean := filepath.Clean(k)
			excluded[clean] = true
			excluded[canonicalizeDirPath(clean)] = true
		}
	}
	removed := 0
	for _, ent := range entries {
		name := ent.Name()
		if !strings.HasPrefix(name, TroubleshootDirPrefix) {
			continue
		}
		candidate := filepath.Join(baseDir, name)
		fi, err := os.Lstat(candidate)
		if err != nil {
			continue
		}
		// Reject symlinks and non-directories: Lstat reports ModeSymlink so IsDir is false for symlinks.
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			continue
		}
		if len(excluded) > 0 && (excluded[filepath.Clean(candidate)] || excluded[canonicalizeDirPath(candidate)]) {
			continue
		}
		if !isOwnedByCurrentUser(fi) {
			continue
		}
		if now.Sub(fi.ModTime()) < maxAge {
			continue
		}
		if err := os.RemoveAll(candidate); err == nil {
			removed++
		}
	}
	return removed
}
