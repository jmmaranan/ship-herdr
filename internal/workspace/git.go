package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jmmaranan/ship-herdr/internal/hc"
)

const (
	// DefaultDiffMaxBytes is the default byte cap for ReadFileDiff.
	DefaultDiffMaxBytes = 256 * 1024
	// DefaultGitSummaryTimeout bounds lightweight git status queries for live UI badges.
	DefaultGitSummaryTimeout = 3 * time.Second
	// maxUntrackedDirEntries caps synthetic directory listings for untracked dirs (e.g. nested git repos).
	maxUntrackedDirEntries = 500
	// maxUntrackedDirDepth caps recursion depth when walking untracked directories locally.
	maxUntrackedDirDepth = 32
)

// ParsePorcelainV2 parses output from `git status --porcelain=v2 --branch -z`
// (and gracefully falls back to newline-delimited porcelain v2 if no NUL bytes are present).
func ParsePorcelainV2(raw string) (GitRepoInfo, error) {
	return parsePorcelainV2(raw, false)
}

func parsePorcelainV2(raw string, allowTruncated bool) (GitRepoInfo, error) {
	info := GitRepoInfo{IsRepo: true}
	if raw == "" {
		return info, nil
	}

	nulDelimited := strings.ContainsRune(raw, '\x00')
	if allowTruncated && nulDelimited && !strings.HasSuffix(raw, "\x00") {
		if idx := strings.LastIndexByte(raw, '\x00'); idx >= 0 {
			raw = raw[:idx+1]
		} else {
			return info, nil
		}
	}
	var records []string
	if nulDelimited {
		records = strings.Split(raw, "\x00")
	} else {
		records = strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	}

	for i := 0; i < len(records); i++ {
		rec := records[i]
		if rec == "" {
			continue
		}

		switch {
		case strings.HasPrefix(rec, "# "):
			parsePorcelainHeader(&info, rec)

		case strings.HasPrefix(rec, "1 "):
			// 1 <XY> <sub> <mH> <mI> <mW> <hH> <hI> <path>
			parts := strings.SplitN(rec, " ", 9)
			if len(parts) < 9 || len(parts[1]) != 2 {
				if allowTruncated {
					continue
				}
				return GitRepoInfo{}, fmt.Errorf("invalid porcelain v2 ordinary record: %q", rec)
			}
			idxSt := normalizeStatusChar(string(parts[1][0]))
			wtSt := normalizeStatusChar(string(parts[1][1]))
			info.Files = append(info.Files, ChangedFile{
				Path:           parts[8],
				IndexStatus:    idxSt,
				WorktreeStatus: wtSt,
				Staged:         idxSt != "",
				Unstaged:       wtSt != "",
			})

		case strings.HasPrefix(rec, "2 "):
			// 2 <XY> <sub> <mH> <mI> <mW> <hH> <hI> <X><score> <path>[\x00<origPath> | \t<origPath>]
			parts := strings.SplitN(rec, " ", 10)
			if len(parts) < 10 || len(parts[1]) != 2 {
				if allowTruncated {
					continue
				}
				return GitRepoInfo{}, fmt.Errorf("invalid porcelain v2 rename/copy record: %q", rec)
			}
			idxSt := normalizeStatusChar(string(parts[1][0]))
			wtSt := normalizeStatusChar(string(parts[1][1]))
			filePath := parts[9]
			var origPath string
			if nulDelimited {
				if i+1 >= len(records) {
					if allowTruncated {
						continue
					}
					return GitRepoInfo{}, fmt.Errorf("porcelain v2 rename/copy record missing origPath: %q", rec)
				}
				i++
				origPath = records[i]
				if allowTruncated && origPath == "" && i == len(records)-1 {
					// Truncated right after the NUL following <path> before <origPath>.
					continue
				}
			} else if p, orig, ok := strings.Cut(filePath, "\t"); ok {
				filePath = p
				origPath = orig
			}
			info.Files = append(info.Files, ChangedFile{
				Path:           filePath,
				OrigPath:       origPath,
				IndexStatus:    idxSt,
				WorktreeStatus: wtSt,
				Staged:         idxSt != "",
				Unstaged:       wtSt != "",
			})

		case strings.HasPrefix(rec, "u "):
			// u <XY> <sub> <m1> <m2> <m3> <mW> <h1> <h2> <h3> <path>
			parts := strings.SplitN(rec, " ", 11)
			if len(parts) < 11 || len(parts[1]) != 2 {
				if allowTruncated {
					continue
				}
				return GitRepoInfo{}, fmt.Errorf("invalid porcelain v2 unmerged record: %q", rec)
			}
			idxSt := normalizeStatusChar(string(parts[1][0]))
			wtSt := normalizeStatusChar(string(parts[1][1]))
			info.Files = append(info.Files, ChangedFile{
				Path:           parts[10],
				IndexStatus:    idxSt,
				WorktreeStatus: wtSt,
				Staged:         false,
				Unstaged:       true,
			})

		case strings.HasPrefix(rec, "? "):
			filePath := strings.TrimPrefix(rec, "? ")
			info.Files = append(info.Files, ChangedFile{
				Path:           filePath,
				WorktreeStatus: "?",
				Untracked:      true,
				Unstaged:       true,
			})

		case strings.HasPrefix(rec, "! "):
			// Ignored entry; skip.
		}
	}

	return info, nil
}

func parsePorcelainHeader(info *GitRepoInfo, rec string) {
	switch {
	case strings.HasPrefix(rec, "# branch.oid "):
		oid := strings.TrimPrefix(rec, "# branch.oid ")
		if oid == "(initial)" {
			info.HeadOID = ""
		} else {
			info.HeadOID = oid
		}
	case strings.HasPrefix(rec, "# branch.head "):
		head := strings.TrimPrefix(rec, "# branch.head ")
		if head == "(detached)" {
			info.Detached = true
			info.Branch = ""
		} else {
			info.Detached = false
			info.Branch = head
		}
	case strings.HasPrefix(rec, "# branch.ab "):
		ab := strings.TrimPrefix(rec, "# branch.ab ")
		fields := strings.Fields(ab)
		for _, f := range fields {
			if strings.HasPrefix(f, "+") {
				if n, err := strconv.Atoi(strings.TrimPrefix(f, "+")); err == nil && n >= 0 {
					info.Ahead = n
				}
			} else if strings.HasPrefix(f, "-") {
				if n, err := strconv.Atoi(strings.TrimPrefix(f, "-")); err == nil && n >= 0 {
					info.Behind = n
				}
			}
		}
	}
}

// ParseNumstat parses `git diff --numstat` (or `--numstat -z`) into a map of
// path -> [3]int{additions, deletions, binaryFlag (0 or 1)}.
func ParseNumstat(raw string) map[string][3]int {
	out := make(map[string][3]int)
	if raw == "" {
		return out
	}

	if strings.ContainsRune(raw, '\x00') {
		records := strings.Split(raw, "\x00")
		for i := 0; i < len(records); i++ {
			rec := records[i]
			if rec == "" {
				continue
			}
			parts := strings.SplitN(rec, "\t", 3)
			if len(parts) < 3 {
				continue
			}
			stats, ok := parseNumstatCounts(parts[0], parts[1])
			if !ok {
				continue
			}
			p := parts[2]
			if p == "" {
				// Rename/copy in `-z` format: `<adds>\t<dels>\t\x00<orig>\x00<dest>\x00`.
				if i+2 < len(records) {
					p = records[i+2]
					i += 2
				} else {
					continue
				}
			}
			if p != "" {
				out[p] = stats
			}
		}
		return out
	}

	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	for _, line := range lines {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) < 3 {
			continue
		}
		stats, ok := parseNumstatCounts(parts[0], parts[1])
		if !ok {
			continue
		}
		p := resolveNumstatRenamePath(parts[2])
		if p != "" {
			out[p] = stats
		}
	}
	return out
}

func parseNumstatCounts(addStr, delStr string) ([3]int, bool) {
	if addStr == "-" && delStr == "-" {
		return [3]int{0, 0, 1}, true
	}
	adds, err1 := strconv.Atoi(addStr)
	dels, err2 := strconv.Atoi(delStr)
	if err1 != nil || err2 != nil {
		return [3]int{}, false
	}
	return [3]int{adds, dels, 0}, true
}

func resolveNumstatRenamePath(rawPath string) string {
	p := rawPath
	// Handle git rename notation such as `dir/{old.go => new.go}` or `old.go => new.go`.
	if open := strings.IndexByte(p, '{'); open >= 0 {
		if closeIdx := strings.IndexByte(p[open:], '}'); closeIdx >= 0 {
			closeIdx += open
			inner := p[open+1 : closeIdx]
			if _, after, ok := strings.Cut(inner, " => "); ok {
				p = p[:open] + after + p[closeIdx+1:]
				p = strings.ReplaceAll(p, "//", "/")
				p = strings.TrimPrefix(p, "/")
			}
		}
	} else if _, after, ok := strings.Cut(p, " => "); ok {
		p = after
	}
	if len(p) >= 2 && p[0] == '"' && p[len(p)-1] == '"' {
		if unq, err := strconv.Unquote(p); err == nil {
			p = unq
		}
	}
	return p
}

// ParseUnifiedDiff parses unified diff text (e.g. `git diff -U3`) into hunks and lines
// with exact OldLine and NewLine numbers on every context, addition, and deletion line.
func ParseUnifiedDiff(path string, staged bool, raw string) FileDiff {
	diff := FileDiff{
		Path:   path,
		Staged: staged,
	}
	if raw == "" {
		return diff
	}

	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	trimmed := strings.TrimSuffix(normalized, "\n")
	rawLines := strings.Split(trimmed, "\n")

	inHunk := false
	oldLine, newLine := 0, 0
	oldRem, newRem := 0, 0

	for _, line := range rawLines {
		if !inHunk {
			if strings.HasPrefix(line, "Binary files ") || line == "GIT binary patch" {
				diff.Binary = true
				diff.Lines = append(diff.Lines, DiffLine{Kind: DiffMeta, Text: line})
				continue
			}
		}

		if strings.HasPrefix(line, "@@ ") {
			if oldStart, oldCount, newStart, newCount, ok := parseHunkHeader(line); ok {
				hunk := DiffHunk{
					Header:   line,
					OldStart: oldStart,
					OldCount: oldCount,
					NewStart: newStart,
					NewCount: newCount,
					LineIdx:  len(diff.Lines),
				}
				diff.Hunks = append(diff.Hunks, hunk)
				diff.Lines = append(diff.Lines, DiffLine{Kind: DiffHunkHeader, Text: line})
				inHunk = true
				oldLine, newLine = oldStart, newStart
				oldRem, newRem = oldCount, newCount
				continue
			}
		}

		if !inHunk {
			diff.Lines = append(diff.Lines, DiffLine{Kind: DiffMeta, Text: line})
			continue
		}

		// Handle "\ No newline at end of file" markers inside hunks without advancing line numbers.
		if strings.HasPrefix(line, "\\ ") {
			diff.Lines = append(diff.Lines, DiffLine{Kind: DiffMeta, Text: line})
			continue
		}

		// Transition cleanly back to meta if a new file header begins after a completed hunk.
		if oldRem == 0 && newRem == 0 && strings.HasPrefix(line, "diff --git ") {
			inHunk = false
			diff.Lines = append(diff.Lines, DiffLine{Kind: DiffMeta, Text: line})
			continue
		}

		if line == "" {
			diff.Lines = append(diff.Lines, DiffLine{
				Kind:    DiffContext,
				OldLine: oldLine,
				NewLine: newLine,
				Text:    "",
			})
			oldLine++
			newLine++
			if oldRem > 0 {
				oldRem--
			}
			if newRem > 0 {
				newRem--
			}
			continue
		}

		switch line[0] {
		case ' ':
			diff.Lines = append(diff.Lines, DiffLine{
				Kind:    DiffContext,
				OldLine: oldLine,
				NewLine: newLine,
				Text:    line[1:],
			})
			oldLine++
			newLine++
			if oldRem > 0 {
				oldRem--
			}
			if newRem > 0 {
				newRem--
			}
		case '+':
			diff.Lines = append(diff.Lines, DiffLine{
				Kind:    DiffAdd,
				OldLine: 0,
				NewLine: newLine,
				Text:    line[1:],
			})
			newLine++
			if newRem > 0 {
				newRem--
			}
		case '-':
			diff.Lines = append(diff.Lines, DiffLine{
				Kind:    DiffDel,
				OldLine: oldLine,
				NewLine: 0,
				Text:    line[1:],
			})
			oldLine++
			if oldRem > 0 {
				oldRem--
			}
		default:
			// Unexpected meta/trailing line outside hunk counts.
			inHunk = false
			if strings.HasPrefix(line, "Binary files ") || line == "GIT binary patch" {
				diff.Binary = true
			}
			diff.Lines = append(diff.Lines, DiffLine{Kind: DiffMeta, Text: line})
		}
	}

	return diff
}

func parseHunkHeader(line string) (oldStart, oldCount, newStart, newCount int, ok bool) {
	if !strings.HasPrefix(line, "@@ ") {
		return 0, 0, 0, 0, false
	}
	rest := line[3:]
	end := strings.Index(rest, " @@")
	if end < 0 {
		return 0, 0, 0, 0, false
	}
	ranges := strings.Fields(rest[:end])
	if len(ranges) < 2 {
		return 0, 0, 0, 0, false
	}
	var err error
	oldStart, oldCount, err = parseHunkRange(ranges[0], '-')
	if err != nil {
		return 0, 0, 0, 0, false
	}
	newStart, newCount, err = parseHunkRange(ranges[1], '+')
	if err != nil {
		return 0, 0, 0, 0, false
	}
	return oldStart, oldCount, newStart, newCount, true
}

func parseHunkRange(spec string, prefix byte) (start, count int, err error) {
	if len(spec) < 2 || spec[0] != prefix {
		return 0, 0, fmt.Errorf("invalid hunk range %q", spec)
	}
	body := spec[1:]
	if s, c, hasComma := strings.Cut(body, ","); hasComma {
		start, err = strconv.Atoi(s)
		if err != nil {
			return 0, 0, err
		}
		count, err = strconv.Atoi(c)
		if err != nil {
			return 0, 0, err
		}
		return start, count, nil
	}
	start, err = strconv.Atoi(body)
	if err != nil {
		return 0, 0, err
	}
	return start, 1, nil
}

// InspectGitSummary runs a lightweight `git status --porcelain=v2 --branch -z` query
// with a short bounded timeout to populate tab-bar and sidebar git context badges.
// Works over both LocalExecutor and remote SSH *hc.Client; returns IsRepo=false, nil outside git repos.
func InspectGitSummary(ctx context.Context, ex Executor, machine, dir string) (GitSummary, error) {
	return InspectGitSummaryCached(ctx, ex, machine, dir, false, "")
}

// InspectGitSummaryCached behaves like InspectGitSummary, but for remote machines skips the
// extra `rev-parse --git-common-dir --git-dir` round-trip when knownCommonDir is already cached.
func InspectGitSummaryCached(ctx context.Context, ex Executor, machine, dir string, knownIsWorktree bool, knownCommonDir string) (GitSummary, error) {
	return InspectGitSummaryWithMeta(ctx, ex, machine, dir, knownIsWorktree, knownCommonDir, false, false)
}

// InspectGitSummaryWithMeta behaves like InspectGitSummaryCached and additionally allows remote
// callers to cache the resolved `status.showUntrackedFiles` preference to avoid an extra round-trip
// on every badge poll.
func InspectGitSummaryWithMeta(
	ctx context.Context,
	ex Executor,
	machine, dir string,
	knownIsWorktree bool,
	knownCommonDir string,
	hasUntrackedPref bool,
	cachedHideUntracked bool,
) (GitSummary, error) {
	if dir == "" {
		return GitSummary{IsRepo: false, UpdatedAt: time.Now()}, nil
	}
	resolved, err := resolveExecutor(ex, machine)
	if err != nil {
		return GitSummary{}, err
	}

	gctx := ctx
	var cancel context.CancelFunc
	timeoutSec := DefaultGitSummaryTimeout.Seconds()
	if dl, hasDL := ctx.Deadline(); !hasDL || time.Until(dl) > DefaultGitSummaryTimeout {
		gctx, cancel = context.WithTimeout(ctx, DefaultGitSummaryTimeout)
		defer cancel()
	} else if rem := time.Until(dl); rem > 0 {
		timeoutSec = rem.Seconds()
	}

	hideUntracked := cachedHideUntracked
	if machine == "" || !hasUntrackedPref {
		hideUntracked = resolveHideUntracked(gctx, resolved, machine, dir, &timeoutSec)
	}
	statusArgv := []string{"git", "--no-optional-locks", "status", "--porcelain=v2", "--branch", "-z"}
	if !hideUntracked {
		statusArgv = append(statusArgv, "--untracked-files=all")
	}
	res, err := resolved.Exec(gctx, hc.ExecParams{
		Argv:    statusArgv,
		On:      machine,
		Cwd:     dir,
		Timeout: &timeoutSec,
	})
	if err != nil {
		return GitSummary{}, err
	}
	if res.TimedOut {
		return GitSummary{}, context.DeadlineExceeded
	}
	if res.Code == nil || *res.Code != 0 {
		return GitSummary{IsRepo: false, UpdatedAt: time.Now()}, nil
	}
	out, err := decodeExecOutput(res.Stdout)
	if err != nil {
		return GitSummary{}, err
	}
	info, err := parsePorcelainV2(string(out), res.Truncated)
	if err != nil {
		return GitSummary{}, err
	}
	info.IsRepo = true
	info.HideUntracked = hideUntracked
	if machine == "" {
		info.IsWorktree, info.CommonDir = DetectLocalWorktreeMeta(dir)
	} else if knownCommonDir != "" {
		info.IsWorktree = knownIsWorktree
		info.CommonDir = knownCommonDir
	} else {
		info.IsWorktree, info.CommonDir = resolveRemoteGitMeta(gctx, resolved, machine, dir, &timeoutSec)
	}
	return info.Summary(), nil
}

func isUntrackedDisabledConfig(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "no", "false", "off", "0":
		return true
	default:
		return false
	}
}

func resolveHideUntracked(ctx context.Context, ex Executor, machine, dir string, timeoutSec *float64) bool {
	res, err := ex.Exec(ctx, hc.ExecParams{
		Argv:    []string{"git", "--no-optional-locks", "config", "--get", "status.showUntrackedFiles"},
		On:      machine,
		Cwd:     dir,
		Timeout: timeoutSec,
	})
	if err != nil || res.TimedOut || res.Code == nil || *res.Code != 0 {
		return false
	}
	out, err := decodeExecOutput(res.Stdout)
	if err != nil {
		return false
	}
	return isUntrackedDisabledConfig(string(out))
}

// InspectRepo inspects the git repository containing dir.
// If dir is not inside a git repository, returns GitRepoInfo{IsRepo: false}, nil.
// When machine != "", every git command runs via exec.Exec on that machine.
func InspectRepo(ctx context.Context, exec Executor, machine, dir string) (GitRepoInfo, error) {
	if dir == "" {
		return GitRepoInfo{}, errors.New("dir must not be empty")
	}
	ex, err := resolveExecutor(exec, machine)
	if err != nil {
		return GitRepoInfo{}, err
	}

	// 1. Resolve repository root.
	topRes, err := ex.Exec(ctx, hc.ExecParams{
		Argv: []string{"git", "--no-optional-locks", "rev-parse", "--show-toplevel"},
		On:   machine,
		Cwd:  dir,
	})
	if err != nil {
		return GitRepoInfo{}, err
	}
	if topRes.Code == nil || *topRes.Code != 0 {
		return GitRepoInfo{IsRepo: false}, nil
	}
	topOut, err := decodeExecOutput(topRes.Stdout)
	if err != nil {
		return GitRepoInfo{}, err
	}
	repoRoot := strings.TrimSpace(string(topOut))
	if repoRoot == "" {
		return GitRepoInfo{IsRepo: false}, nil
	}

	// 2. Collect branch & changed-file status via porcelain v2 NUL-delimited output,
	// honoring explicit status.showUntrackedFiles = no/false/off/0.
	hideUntracked := resolveHideUntracked(ctx, ex, machine, repoRoot, nil)
	statusArgv := []string{"git", "--no-optional-locks", "status", "--porcelain=v2", "--branch", "-z"}
	if !hideUntracked {
		statusArgv = append(statusArgv, "--untracked-files=all")
	}
	stRes, err := ex.Exec(ctx, hc.ExecParams{
		Argv: statusArgv,
		On:   machine,
		Cwd:  repoRoot,
	})
	if err != nil {
		return GitRepoInfo{}, err
	}
	if stRes.Code == nil || *stRes.Code != 0 {
		stderrBytes, _ := decodeExecOutput(stRes.Stderr)
		return GitRepoInfo{}, fmt.Errorf("git status failed: %s", strings.TrimSpace(string(stderrBytes)))
	}
	stOut, err := decodeExecOutput(stRes.Stdout)
	if err != nil {
		return GitRepoInfo{}, err
	}

	info, err := parsePorcelainV2(string(stOut), stRes.Truncated)
	if err != nil {
		return GitRepoInfo{}, err
	}
	info.IsRepo = true
	info.Root = repoRoot
	info.HideUntracked = hideUntracked
	if machine == "" {
		info.IsWorktree, info.CommonDir = DetectLocalWorktreeMeta(repoRoot)
	} else {
		info.IsWorktree, info.CommonDir = resolveRemoteGitMeta(ctx, ex, machine, repoRoot, nil)
	}

	// 3. Enrich files with unstaged and staged numstat counts.
	var unstagedStats, stagedStats map[string][3]int
	if uRes, uErr := ex.Exec(ctx, hc.ExecParams{
		Argv: []string{"git", "--no-optional-locks", "diff", "--numstat", "-z"},
		On:   machine,
		Cwd:  repoRoot,
	}); uErr == nil && uRes.Code != nil && *uRes.Code == 0 {
		if uOut, derr := decodeExecOutput(uRes.Stdout); derr == nil {
			unstagedStats = ParseNumstat(string(uOut))
		}
	}
	if sRes, sErr := ex.Exec(ctx, hc.ExecParams{
		Argv: []string{"git", "--no-optional-locks", "diff", "--cached", "--numstat", "-z"},
		On:   machine,
		Cwd:  repoRoot,
	}); sErr == nil && sRes.Code != nil && *sRes.Code == 0 {
		if sOut, derr := decodeExecOutput(sRes.Stdout); derr == nil {
			stagedStats = ParseNumstat(string(sOut))
		}
	}

	for i := range info.Files {
		p := info.Files[i].Path
		if u, ok := unstagedStats[p]; ok {
			info.Files[i].Additions += u[0]
			info.Files[i].Deletions += u[1]
			if u[2] != 0 {
				info.Files[i].Binary = true
			}
		}
		if s, ok := stagedStats[p]; ok {
			info.Files[i].Additions += s[0]
			info.Files[i].Deletions += s[1]
			if s[2] != 0 {
				info.Files[i].Binary = true
			}
		}
	}

	return info, nil
}

func buildUntrackedDirDiff(cleanPath string, staged bool, entries []string, truncated bool) FileDiff {
	dirLabel := strings.TrimSuffix(cleanPath, "/") + "/"
	diff := FileDiff{
		Path:      cleanPath,
		Staged:    staged,
		Truncated: truncated,
		Lines: []DiffLine{
			{Kind: DiffMeta, Text: fmt.Sprintf("diff --git a/%s b/%s", dirLabel, dirLabel)},
			{Kind: DiffMeta, Text: "untracked directory"},
		},
	}
	if staged {
		diff.Lines = append(diff.Lines, DiffLine{Kind: DiffMeta, Text: "untracked directory (not yet staged)"})
	}
	if len(entries) == 0 {
		diff.Lines = append(diff.Lines, DiffLine{Kind: DiffMeta, Text: "(empty untracked directory)"})
		return diff
	}
	hdr := fmt.Sprintf("@@ -0,0 +1,%d @@", len(entries))
	diff.Hunks = []DiffHunk{{
		Header:   hdr,
		OldStart: 0,
		OldCount: 0,
		NewStart: 1,
		NewCount: len(entries),
		LineIdx:  len(diff.Lines),
	}}
	diff.Lines = append(diff.Lines, DiffLine{Kind: DiffHunkHeader, Text: hdr})
	for i, entry := range entries {
		diff.Lines = append(diff.Lines, DiffLine{
			Kind:    DiffAdd,
			OldLine: 0,
			NewLine: i + 1,
			Text:    dirLabel + entry,
		})
	}
	return diff
}

func sortShallowestFirst(entries []string) {
	sort.Slice(entries, func(i, j int) bool {
		di := strings.Count(entries[i], "/")
		dj := strings.Count(entries[j], "/")
		if di != dj {
			return di < dj
		}
		li, lj := strings.ToLower(entries[i]), strings.ToLower(entries[j])
		if li != lj {
			return li < lj
		}
		return entries[i] < entries[j]
	})
}

func buildUntrackedSymlinkDiff(cleanPath, target string, staged bool) FileDiff {
	diff := FileDiff{
		Path:   cleanPath,
		Staged: staged,
		Lines: []DiffLine{
			{Kind: DiffMeta, Text: fmt.Sprintf("diff --git a/%s b/%s", cleanPath, cleanPath)},
			{Kind: DiffMeta, Text: "new file mode 120000"},
			{Kind: DiffMeta, Text: "--- /dev/null"},
			{Kind: DiffMeta, Text: "+++ b/" + cleanPath},
		},
	}
	if staged {
		diff.Lines = append(diff.Lines, DiffLine{Kind: DiffMeta, Text: "untracked symlink (not yet staged)"})
	}
	hdr := "@@ -0,0 +1,1 @@"
	diff.Hunks = []DiffHunk{{
		Header:   hdr,
		OldStart: 0,
		OldCount: 0,
		NewStart: 1,
		NewCount: 1,
		LineIdx:  len(diff.Lines),
	}}
	diff.Lines = append(diff.Lines, DiffLine{Kind: DiffHunkHeader, Text: hdr})
	diff.Lines = append(diff.Lines, DiffLine{
		Kind:    DiffAdd,
		OldLine: 0,
		NewLine: 1,
		Text:    "symlink -> " + target,
	})
	return diff
}

func readLocalUntrackedSymlink(repoRoot, cleanPath string) (string, bool, error) {
	root, err := os.OpenRoot(filepath.Clean(repoRoot))
	if err != nil {
		return "", false, err
	}
	defer root.Close()
	relOS := filepath.FromSlash(cleanPath)
	fi, err := root.Lstat(relOS)
	if err != nil {
		return "", false, err
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		return "", false, nil
	}
	target, err := root.Readlink(relOS)
	if err != nil {
		return "", true, err
	}
	return target, true, nil
}

func listUntrackedDirEntries(ctx context.Context, exec Executor, machine, repoRoot, cleanPath string, maxEntries int) ([]string, bool, error) {
	if maxEntries <= 0 {
		maxEntries = maxUntrackedDirEntries
	}
	if machine != "" {
		subDir := path.Join(repoRoot, cleanPath)
		entries, truncated, err := ListFiles(ctx, exec, machine, subDir, ListOptions{
			MaxEntries:    maxEntries,
			IncludeHidden: true,
		})
		if err != nil {
			return nil, false, err
		}
		sortShallowestFirst(entries)
		return entries, truncated, nil
	}

	root, err := os.OpenRoot(filepath.Clean(repoRoot))
	if err != nil {
		return nil, false, err
	}
	defer root.Close()

	relOS := filepath.FromSlash(cleanPath)
	fi, err := root.Lstat(relOS)
	if err != nil {
		return nil, false, err
	}
	if !fi.IsDir() {
		return nil, false, fmt.Errorf("path %q is not a directory", cleanPath)
	}

	// Prefer git ls-files inside the confined directory so nested repos honor .gitignore
	// and match remote listing semantics; sort shallowest-first before applying maxEntries.
	if ex, rerr := resolveExecutor(exec, ""); rerr == nil {
		subDir := filepath.Join(filepath.Clean(repoRoot), relOS)
		if gitRes, gitErr := ex.Exec(ctx, hc.ExecParams{
			Argv: []string{"git", "--no-optional-locks", "ls-files", "--cached", "--others", "--exclude-standard", "-z"},
			Cwd:  subDir,
		}); gitErr == nil && gitRes.Code != nil && *gitRes.Code == 0 {
			if raw, derr := decodeExecOutput(gitRes.Stdout); derr == nil {
				allPaths, _ := collectNULPaths(raw, DefaultMaxListEntries*10, true)
				sortShallowestFirst(allPaths)
				truncated := gitRes.Truncated
				if len(allPaths) > maxEntries {
					allPaths = allPaths[:maxEntries]
					truncated = true
				}
				sort.Strings(allPaths)
				return allPaths, truncated, nil
			}
		}
	}

	// Fallback: deterministic, breadth-first os.OpenRoot walk (files before subdirs,
	// skipping .git/node_modules and never following symlinked directories).
	type queueItem struct {
		relDir        string
		displayPrefix string
		depth         int
	}
	queue := []queueItem{{relDir: cleanPath, displayPrefix: "", depth: 0}}
	var entries []string
	truncated := false

	for len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		item := queue[0]
		queue = queue[1:]

		f, err := root.Open(filepath.FromSlash(item.relDir))
		if err != nil {
			if item.displayPrefix == "" {
				return nil, false, err
			}
			continue
		}
		dirEntries, readErr := f.ReadDir(-1)
		_ = f.Close()
		if readErr != nil {
			if item.displayPrefix == "" {
				return nil, false, readErr
			}
			continue
		}
		sort.Slice(dirEntries, func(i, j int) bool {
			li, lj := strings.ToLower(dirEntries[i].Name()), strings.ToLower(dirEntries[j].Name())
			if li != lj {
				return li < lj
			}
			return dirEntries[i].Name() < dirEntries[j].Name()
		})

		var subDirs []queueItem
		for _, de := range dirEntries {
			name := de.Name()
			if name == ".git" || name == "node_modules" {
				continue
			}
			childRel := item.relDir + "/" + name
			disp := name
			if item.displayPrefix != "" {
				disp = item.displayPrefix + "/" + name
			}
			if de.IsDir() {
				if item.depth >= maxUntrackedDirDepth {
					truncated = true
					continue
				}
				subDirs = append(subDirs, queueItem{
					relDir:        childRel,
					displayPrefix: disp,
					depth:         item.depth + 1,
				})
				continue
			}
			if len(entries) >= maxEntries {
				truncated = true
				sort.Strings(entries)
				return entries, truncated, nil
			}
			entries = append(entries, disp)
		}
		queue = append(queue, subDirs...)
	}
	sort.Strings(entries)
	return entries, truncated, nil
}

// ReadFileDiff loads the unified diff for file inside repoRoot (staged or unstaged).
// For untracked files, it generates a synthetic all-DiffAdd FileDiff with accurate NewLine numbers
// (or Binary=true if the file is binary).
func ReadFileDiff(ctx context.Context, exec Executor, machine, repoRoot string, file ChangedFile, staged bool, maxBytes int) (FileDiff, error) {
	if repoRoot == "" {
		return FileDiff{}, errors.New("repoRoot must not be empty")
	}
	cleanPath, err := validateRelPath(file.Path)
	if err != nil {
		return FileDiff{}, err
	}
	if maxBytes <= 0 {
		maxBytes = DefaultDiffMaxBytes
	}

	// Untracked files/directories have no git diff; always generate a synthetic preview
	// (even when staged==true, since untracked entries stay visible in CHANGES regardless of ShowStaged).
	if file.Untracked {
		if strings.HasSuffix(strings.TrimSpace(file.Path), "/") {
			entries, truncated, derr := listUntrackedDirEntries(ctx, exec, machine, repoRoot, cleanPath, maxUntrackedDirEntries)
			if derr != nil {
				return FileDiff{}, derr
			}
			return buildUntrackedDirDiff(cleanPath, staged, entries, truncated), nil
		}
		if machine == "" {
			if target, isSym, serr := readLocalUntrackedSymlink(repoRoot, cleanPath); isSym {
				if serr != nil {
					return FileDiff{}, serr
				}
				return buildUntrackedSymlinkDiff(cleanPath, target, staged), nil
			}
		}
		preview, err := ReadFilePreview(ctx, exec, machine, repoRoot, cleanPath, maxBytes, maxBytes)
		if err != nil {
			return FileDiff{}, err
		}
		if preview.Binary {
			return FileDiff{
				Path:      cleanPath,
				Staged:    staged,
				Binary:    true,
				Truncated: preview.Truncated,
			}, nil
		}
		diff := FileDiff{
			Path:      cleanPath,
			Staged:    staged,
			Truncated: preview.Truncated,
			Lines: []DiffLine{
				{Kind: DiffMeta, Text: fmt.Sprintf("diff --git a/%s b/%s", cleanPath, cleanPath)},
				{Kind: DiffMeta, Text: "new file mode 100644"},
				{Kind: DiffMeta, Text: "--- /dev/null"},
				{Kind: DiffMeta, Text: "+++ b/" + cleanPath},
			},
		}
		if staged {
			diff.Lines = append(diff.Lines, DiffLine{Kind: DiffMeta, Text: "untracked file (not yet staged)"})
		}
		if len(preview.Lines) > 0 {
			hdr := fmt.Sprintf("@@ -0,0 +1,%d @@", len(preview.Lines))
			diff.Hunks = []DiffHunk{{
				Header:   hdr,
				OldStart: 0,
				OldCount: 0,
				NewStart: 1,
				NewCount: len(preview.Lines),
				LineIdx:  len(diff.Lines),
			}}
			diff.Lines = append(diff.Lines, DiffLine{Kind: DiffHunkHeader, Text: hdr})
			for i, txt := range preview.Lines {
				diff.Lines = append(diff.Lines, DiffLine{
					Kind:    DiffAdd,
					OldLine: 0,
					NewLine: i + 1,
					Text:    txt,
				})
			}
		} else {
			diff.Lines = append(diff.Lines, DiffLine{Kind: DiffMeta, Text: "(empty untracked file — 0 B)"})
		}
		return diff, nil
	}

	ex, err := resolveExecutor(exec, machine)
	if err != nil {
		return FileDiff{}, err
	}

	argv := []string{"git", "--no-optional-locks", "--literal-pathspecs", "diff", "--no-color"}
	if staged {
		argv = append(argv, "--cached")
	}
	argv = append(argv, "-U3")
	if file.OrigPath != "" {
		if cleanOrig, oerr := validateRelPath(file.OrigPath); oerr == nil && cleanOrig != cleanPath {
			argv = append(argv, "-M", "--", cleanOrig, cleanPath)
		} else {
			argv = append(argv, "--", cleanPath)
		}
	} else {
		argv = append(argv, "--", cleanPath)
	}

	res, err := ex.Exec(ctx, hc.ExecParams{
		Argv: argv,
		On:   machine,
		Cwd:  repoRoot,
	})
	if err != nil {
		return FileDiff{}, err
	}
	if res.Code == nil || *res.Code != 0 {
		stderrBytes, _ := decodeExecOutput(res.Stderr)
		return FileDiff{}, fmt.Errorf("git diff failed for %q: %s", cleanPath, strings.TrimSpace(string(stderrBytes)))
	}
	rawBytes, err := decodeExecOutput(res.Stdout)
	if err != nil {
		return FileDiff{}, err
	}

	truncated := res.Truncated
	if len(rawBytes) > maxBytes {
		cut := rawBytes[:maxBytes]
		if nl := strings.LastIndexByte(string(cut), '\n'); nl >= 0 {
			cut = cut[:nl+1]
		}
		rawBytes = cut
		truncated = true
	}

	diff := ParseUnifiedDiff(cleanPath, staged, string(rawBytes))
	diff.Truncated = diff.Truncated || truncated
	return diff, nil
}

// StageFile stages relPath in repoRoot using `git add -- <relPath>`.
func StageFile(ctx context.Context, exec Executor, machine, repoRoot, relPath string) error {
	if repoRoot == "" {
		return errors.New("repoRoot must not be empty")
	}
	cleanPath, err := validateRelPath(relPath)
	if err != nil {
		return err
	}
	ex, err := resolveExecutor(exec, machine)
	if err != nil {
		return err
	}

	res, err := ex.Exec(ctx, hc.ExecParams{
		Argv: []string{"git", "--literal-pathspecs", "add", "--", cleanPath},
		On:   machine,
		Cwd:  repoRoot,
	})
	if err != nil {
		return err
	}
	if res.Code == nil || *res.Code != 0 {
		stderrBytes, _ := decodeExecOutput(res.Stderr)
		return fmt.Errorf("git add %q failed: %s", cleanPath, strings.TrimSpace(string(stderrBytes)))
	}
	return nil
}

// UnstageFile unstages relPath in repoRoot using `git reset HEAD -- <relPath>`,
// falling back gracefully to `git rm --cached -- <relPath>` when HEAD is unborn.
func UnstageFile(ctx context.Context, exec Executor, machine, repoRoot, relPath string) error {
	if repoRoot == "" {
		return errors.New("repoRoot must not be empty")
	}
	cleanPath, err := validateRelPath(relPath)
	if err != nil {
		return err
	}
	ex, err := resolveExecutor(exec, machine)
	if err != nil {
		return err
	}

	res, err := ex.Exec(ctx, hc.ExecParams{
		Argv: []string{"git", "--literal-pathspecs", "reset", "HEAD", "--", cleanPath},
		On:   machine,
		Cwd:  repoRoot,
	})
	if err != nil {
		return err
	}
	if res.Code != nil && *res.Code == 0 {
		return nil
	}

	// Check whether HEAD is unborn; if so, fall back to `git rm --cached -- <path>`.
	headRes, headErr := ex.Exec(ctx, hc.ExecParams{
		Argv: []string{"git", "rev-parse", "--verify", "--quiet", "HEAD"},
		On:   machine,
		Cwd:  repoRoot,
	})
	if headErr == nil && (headRes.Code == nil || *headRes.Code != 0) {
		rmRes, rmErr := ex.Exec(ctx, hc.ExecParams{
			Argv: []string{"git", "--literal-pathspecs", "rm", "--cached", "--", cleanPath},
			On:   machine,
			Cwd:  repoRoot,
		})
		if rmErr != nil {
			return rmErr
		}
		if rmRes.Code != nil && *rmRes.Code == 0 {
			return nil
		}
		rmStderr, _ := decodeExecOutput(rmRes.Stderr)
		return fmt.Errorf("git rm --cached %q failed: %s", cleanPath, strings.TrimSpace(string(rmStderr)))
	}

	stderrBytes, _ := decodeExecOutput(res.Stderr)
	return fmt.Errorf("git reset HEAD %q failed: %s", cleanPath, strings.TrimSpace(string(stderrBytes)))
}

const (
	// DefaultHistoryPageSize is the default number of commits fetched per page by ListCommits.
	DefaultHistoryPageSize = 50
	// MaxHistoryPageSize caps the per-call commit limit for ListCommits.
	MaxHistoryPageSize = 500
)

// ValidateCommitOID validates that oid is a strict hexadecimal Git commit hash
// (4 to 64 hex chars, covering abbreviated SHA-1 through full SHA-256) with no
// whitespace, flags, or revision expressions.
func ValidateCommitOID(oid string) (string, error) {
	if len(oid) < 4 || len(oid) > 64 {
		return "", fmt.Errorf("invalid commit OID length: %q", oid)
	}
	for i := 0; i < len(oid); i++ {
		c := oid[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return "", fmt.Errorf("invalid commit OID character in %q", oid)
		}
	}
	return oid, nil
}

// ParseGitLog parses NUL-delimited output from:
// git log --no-show-signature --decorate=short --pretty=format:%H%x00%h%x00%an%x00%cr%x00%D%x00%P%x00%s%x00
// Because Git forbids NUL bytes in commit messages, authors, and ref names, commit
// subjects cannot spoof extra records or fields. Records whose OID is not a valid
// full hex hash (40 or 64 chars) or whose parents are not valid hex hashes are dropped.
// If truncated is true, any trailing incomplete 7-field record is dropped.
func ParseGitLog(raw string, truncated bool) []CommitSummary {
	if raw == "" {
		return nil
	}
	if truncated {
		// Each complete record ends with a NUL after field 7; drop any partial tail
		// after the last NUL and only consume complete 7-token groups below.
		if idx := strings.LastIndexByte(raw, '\x00'); idx >= 0 {
			raw = raw[:idx+1]
		} else {
			return nil
		}
	}
	tokens := strings.Split(raw, "\x00")
	// Drop a single trailing empty element after the final NUL delimiter.
	if len(tokens) > 0 && tokens[len(tokens)-1] == "" {
		tokens = tokens[:len(tokens)-1]
	}
	if len(tokens) < 7 {
		return nil
	}
	out := make([]CommitSummary, 0, len(tokens)/7)
	for i := 0; i+6 < len(tokens); i += 7 {
		oid := strings.TrimLeft(tokens[i], "\r\n")
		oid = strings.TrimSpace(oid)
		if len(oid) != 40 && len(oid) != 64 {
			continue
		}
		if _, err := ValidateCommitOID(oid); err != nil {
			continue
		}
		shortOID := strings.TrimSpace(tokens[i+1])
		if shortOID == "" {
			shortOID = oid[:7]
		} else if _, err := ValidateCommitOID(shortOID); err != nil {
			shortOID = oid[:7]
		}
		var refs []string
		if refStr := strings.TrimSpace(tokens[i+4]); refStr != "" {
			for _, part := range strings.Split(refStr, ",") {
				if r := strings.TrimSpace(part); r != "" {
					refs = append(refs, r)
				}
			}
		}
		parents := 0
		validParents := true
		for _, p := range strings.Fields(tokens[i+5]) {
			if len(p) != 40 && len(p) != 64 {
				validParents = false
				break
			}
			if _, err := ValidateCommitOID(p); err != nil {
				validParents = false
				break
			}
			parents++
		}
		if !validParents {
			continue
		}
		out = append(out, CommitSummary{
			OID:          oid,
			ShortOID:     shortOID,
			Author:       tokens[i+2],
			RelativeDate: tokens[i+3],
			Refs:         refs,
			Parents:      parents,
			Subject:      strings.TrimSpace(tokens[i+6]),
		})
	}
	return out
}

// ParseNameStatus parses NUL-delimited `git show --name-status --format= -z` output
// (with fallback handling for leading separator newlines emitted by `-m`).
func ParseNameStatus(raw string) []ChangedFile {
	if raw == "" {
		return nil
	}
	records := strings.Split(raw, "\x00")
	var files []ChangedFile
	for i := 0; i < len(records); i++ {
		status := strings.TrimLeft(records[i], "\r\n")
		if status == "" {
			continue
		}
		code := status[:1]
		if code == "R" || code == "C" {
			if i+2 >= len(records) {
				break
			}
			orig := records[i+1]
			dest := records[i+2]
			i += 2
			files = append(files, ChangedFile{
				Path:        dest,
				OrigPath:    orig,
				IndexStatus: code,
			})
			continue
		}
		if i+1 >= len(records) {
			break
		}
		p := records[i+1]
		i++
		if p == "" {
			continue
		}
		files = append(files, ChangedFile{
			Path:        p,
			IndexStatus: code,
		})
	}
	return files
}

func isUnbornRepoError(stderr string) bool {
	low := strings.ToLower(stderr)
	return strings.Contains(low, "does not have any commits yet") ||
		strings.Contains(low, "bad default revision") ||
		strings.Contains(low, "unknown revision or path not in the working tree")
}

// ListCommits lists recent commits in repoRoot using bounded `--no-optional-locks git log`.
// Returns commits, hasMore (true if additional older commits exist), and any error.
// Unborn/empty repositories return (nil, false, nil).
func ListCommits(ctx context.Context, exec Executor, machine, repoRoot string, limit, skip int) ([]CommitSummary, bool, error) {
	if repoRoot == "" {
		return nil, false, errors.New("repoRoot must not be empty")
	}
	if limit <= 0 {
		limit = DefaultHistoryPageSize
	}
	if limit > MaxHistoryPageSize {
		limit = MaxHistoryPageSize
	}
	if skip < 0 {
		skip = 0
	}
	ex, err := resolveExecutor(exec, machine)
	if err != nil {
		return nil, false, err
	}

	argv := []string{
		"git", "--no-optional-locks", "log",
		"--no-show-signature",
		"--no-color",
		"--decorate=short",
		"--pretty=format:%H%x00%h%x00%an%x00%cr%x00%D%x00%P%x00%s%x00",
		"-n", strconv.Itoa(limit + 1),
		"--skip", strconv.Itoa(skip),
	}
	res, err := ex.Exec(ctx, hc.ExecParams{
		Argv: argv,
		On:   machine,
		Cwd:  repoRoot,
	})
	if err != nil {
		return nil, false, err
	}
	if res.Code == nil || *res.Code != 0 {
		stderrBytes, _ := decodeExecOutput(res.Stderr)
		stderr := strings.TrimSpace(string(stderrBytes))
		if isUnbornRepoError(stderr) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("git log failed: %s", stderr)
	}
	rawBytes, err := decodeExecOutput(res.Stdout)
	if err != nil {
		return nil, false, err
	}
	commits := ParseGitLog(string(rawBytes), res.Truncated)
	hasMore := res.Truncated
	if len(commits) > limit {
		commits = commits[:limit]
		hasMore = true
	}
	return commits, hasMore, nil
}

// InspectCommitFiles returns the changed files for commit oid, including status
// (A/M/D/R/C), additions, deletions, and binary flags. Handles root commits via
// `--root` and merge commits via `-m --first-parent`.
func InspectCommitFiles(ctx context.Context, exec Executor, machine, repoRoot, oid string) ([]ChangedFile, error) {
	if repoRoot == "" {
		return nil, errors.New("repoRoot must not be empty")
	}
	cleanOID, err := ValidateCommitOID(oid)
	if err != nil {
		return nil, err
	}
	ex, err := resolveExecutor(exec, machine)
	if err != nil {
		return nil, err
	}

	statusRes, err := ex.Exec(ctx, hc.ExecParams{
		Argv: []string{
			"git", "--no-optional-locks", "show",
			"--no-show-signature",
			"--root", "-m", "--first-parent",
			"--no-color", "-M",
			"--name-status", "--format=", "-z",
			cleanOID,
		},
		On:  machine,
		Cwd: repoRoot,
	})
	if err != nil {
		return nil, err
	}
	if statusRes.Code == nil || *statusRes.Code != 0 {
		stderrBytes, _ := decodeExecOutput(statusRes.Stderr)
		return nil, fmt.Errorf("git show --name-status failed for %q: %s", cleanOID, strings.TrimSpace(string(stderrBytes)))
	}
	statusBytes, err := decodeExecOutput(statusRes.Stdout)
	if err != nil {
		return nil, err
	}
	files := ParseNameStatus(string(statusBytes))

	numstatRes, err := ex.Exec(ctx, hc.ExecParams{
		Argv: []string{
			"git", "--no-optional-locks", "show",
			"--no-show-signature",
			"--root", "-m", "--first-parent",
			"--no-color", "-M",
			"--numstat", "--format=", "-z",
			cleanOID,
		},
		On:  machine,
		Cwd: repoRoot,
	})
	if err == nil && numstatRes.Code != nil && *numstatRes.Code == 0 {
		if numstatBytes, derr := decodeExecOutput(numstatRes.Stdout); derr == nil {
			stats := ParseNumstat(string(numstatBytes))
			for i := range files {
				if st, ok := stats[files[i].Path]; ok {
					files[i].Additions = st[0]
					files[i].Deletions = st[1]
					files[i].Binary = st[2] != 0
				}
			}
		}
	}
	return files, nil
}

// ReadCommitDiff reads the bounded unified diff for a commit (when filePath == "")
// or a single file inside that commit (when filePath != ""). Uses `--root` and
// `-m --first-parent` so root and merge commits render cleanly, and caps output
// at maxBytes (defaulting to DefaultDiffMaxBytes).
func ReadCommitDiff(ctx context.Context, exec Executor, machine, repoRoot, oid, filePath string, maxBytes int) (FileDiff, error) {
	return ReadCommitFileDiff(ctx, exec, machine, repoRoot, oid, filePath, "", maxBytes)
}

// ReadCommitFileDiff is like ReadCommitDiff and additionally accepts origPath for
// renamed/copied entries so git's `-M` rename detection pairs source and destination
// paths instead of rendering the destination as an entire new file.
func ReadCommitFileDiff(ctx context.Context, exec Executor, machine, repoRoot, oid, filePath, origPath string, maxBytes int) (FileDiff, error) {
	if repoRoot == "" {
		return FileDiff{}, errors.New("repoRoot must not be empty")
	}
	cleanOID, err := ValidateCommitOID(oid)
	if err != nil {
		return FileDiff{}, err
	}
	cleanPath := ""
	if filePath != "" {
		cleanPath, err = validateRelPath(filePath)
		if err != nil {
			return FileDiff{}, err
		}
	}
	cleanOrig := ""
	if origPath != "" && cleanPath != "" {
		if co, oerr := validateRelPath(origPath); oerr == nil && co != cleanPath {
			cleanOrig = co
		}
	}
	if maxBytes <= 0 {
		maxBytes = DefaultDiffMaxBytes
	}
	ex, err := resolveExecutor(exec, machine)
	if err != nil {
		return FileDiff{}, err
	}

	argv := []string{
		"git", "--no-optional-locks", "--literal-pathspecs", "show",
		"--no-show-signature",
		"--root", "-m", "--first-parent",
		"--no-color", "-M",
		"--format=", "-U3",
		cleanOID,
	}
	if cleanOrig != "" {
		argv = append(argv, "--", cleanOrig, cleanPath)
	} else if cleanPath != "" {
		argv = append(argv, "--", cleanPath)
	}

	res, err := ex.Exec(ctx, hc.ExecParams{
		Argv: argv,
		On:   machine,
		Cwd:  repoRoot,
	})
	if err != nil {
		return FileDiff{}, err
	}
	if res.Code == nil || *res.Code != 0 {
		stderrBytes, _ := decodeExecOutput(res.Stderr)
		return FileDiff{}, fmt.Errorf("git show failed for %q: %s", cleanOID, strings.TrimSpace(string(stderrBytes)))
	}
	rawBytes, err := decodeExecOutput(res.Stdout)
	if err != nil {
		return FileDiff{}, err
	}

	truncated := res.Truncated
	if len(rawBytes) > maxBytes {
		cut := rawBytes[:maxBytes]
		if nl := bytes.LastIndexByte(cut, '\n'); nl >= 0 {
			cut = cut[:nl+1]
		}
		rawBytes = cut
		truncated = true
	}

	labelPath := cleanPath
	if labelPath == "" {
		if len(cleanOID) >= 7 {
			labelPath = cleanOID[:7]
		} else {
			labelPath = cleanOID
		}
	}
	diff := ParseUnifiedDiff(labelPath, false, string(rawBytes))
	// For full-commit diffs containing both text and binary files, keep Binary=false
	// so the detail pane renders the text hunks alongside binary metadata lines.
	if cleanPath == "" && len(diff.Hunks) > 0 {
		diff.Binary = false
	}
	diff.Truncated = diff.Truncated || truncated
	return diff, nil
}
