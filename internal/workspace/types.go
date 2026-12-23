package workspace

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/jmmaranan/ship-herdr/internal/hc"
)

const (
	localMaxStdoutBytes = 8 << 20 // 8 MiB, matching herdr-core machine.exec
	localMaxStderrBytes = 1 << 20 // 1 MiB, matching herdr-core machine.exec
)

// Executor runs commands locally or on a remote machine via herdr-core's machine.exec contract.
// ExecResult.Stdout and ExecResult.Stderr are standard base64-encoded bytes (matching *hc.Client.Exec).
type Executor interface {
	Exec(ctx context.Context, params hc.ExecParams) (hc.ExecResult, error)
}

// FileReader is optionally implemented by Executors (such as *hc.Client) that support
// herdr-core's native file.read RPC for remote text previews without spawning a shell.
type FileReader interface {
	FileRead(ctx context.Context, params hc.FileReadParams) (hc.FileReadResult, error)
}

// Compile-time checks that *hc.Client satisfies Executor and FileReader.
var (
	_ Executor   = (*hc.Client)(nil)
	_ FileReader = (*hc.Client)(nil)
)

// LocalExecutor implements Executor using local os/exec, matching herdr-core's machine.exec
// base64 stdout/stderr and exit-status semantics so local workspaces and tests work without an hc daemon.
type LocalExecutor struct{}

// Exec runs params locally via os/exec. It refuses remote requests (params.On != "").
func (LocalExecutor) Exec(ctx context.Context, params hc.ExecParams) (hc.ExecResult, error) {
	if params.On != "" {
		return hc.ExecResult{}, fmt.Errorf("local executor cannot run on remote machine %q", params.On)
	}
	if len(params.Argv) > 0 && params.Line != "" {
		return hc.ExecResult{}, errors.New("provide either argv or line, not both")
	}
	if len(params.Argv) == 0 && params.Line == "" {
		return hc.ExecResult{}, errors.New("empty command: provide argv or line")
	}

	execCtx := ctx
	var cancel context.CancelFunc
	if params.Timeout != nil && *params.Timeout > 0 {
		d := time.Duration(*params.Timeout * float64(time.Second))
		execCtx, cancel = context.WithTimeout(ctx, d)
		defer cancel()
	}

	var cmd *exec.Cmd
	if len(params.Argv) > 0 {
		// #nosec G204 -- local executor runs explicit argv commands (git / trusted worktree hooks)
		cmd = exec.CommandContext(execCtx, params.Argv[0], params.Argv[1:]...)
	} else {
		// #nosec G204 -- local executor runs user-approved worktree hook shell lines
		cmd = exec.CommandContext(execCtx, "/bin/sh", "-c", params.Line)
	}
	if params.Cwd != "" {
		cmd.Dir = params.Cwd
	}
	if len(params.Env) > 0 {
		cmd.Env = mergeEnv(os.Environ(), params.Env)
	}
	configureLocalCmd(cmd)

	stdout := &limitedBuffer{limit: localMaxStdoutBytes}
	stderr := &limitedBuffer{limit: localMaxStderrBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	start := time.Now()
	err := cmd.Run()
	elapsedMs := uint64(max(time.Since(start).Milliseconds(), 0))

	res := hc.ExecResult{
		Stdout:    base64.StdEncoding.EncodeToString(stdout.buf.Bytes()),
		Stderr:    base64.StdEncoding.EncodeToString(stderr.buf.Bytes()),
		Truncated: stdout.truncated || stderr.truncated,
		Ms:        elapsedMs,
	}

	if err == nil {
		code := int32(0)
		res.Code = &code
		return res, nil
	}

	if errors.Is(execCtx.Err(), context.DeadlineExceeded) {
		res.TimedOut = true
		return res, nil
	}

	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			sig := clampInt32(int(ws.Signal()))
			res.Signal = &sig
		} else {
			code := clampInt32(exitErr.ExitCode())
			res.Code = &code
		}
		return res, nil
	}

	return res, err
}

func clampInt32(v int) int32 {
	if v < math.MinInt32 {
		return math.MinInt32
	}
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(v)
}

type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if l.limit <= 0 {
		l.truncated = true
		return len(p), nil
	}
	rem := l.limit - l.buf.Len()
	if rem <= 0 {
		l.truncated = true
		return len(p), nil
	}
	if len(p) > rem {
		_, _ = l.buf.Write(p[:rem])
		l.truncated = true
		return len(p), nil
	}
	_, _ = l.buf.Write(p)
	return len(p), nil
}

func mergeEnv(base []string, overrides map[string]string) []string {
	out := make([]string, 0, len(base)+len(overrides))
	for _, entry := range base {
		k, _, ok := strings.Cut(entry, "=")
		if ok {
			if _, overridden := overrides[k]; overridden {
				continue
			}
		}
		out = append(out, entry)
	}
	for k, v := range overrides {
		out = append(out, k+"="+v)
	}
	return out
}

func resolveExecutor(exec Executor, machine string) (Executor, error) {
	if exec != nil {
		return exec, nil
	}
	if machine != "" {
		return nil, fmt.Errorf("executor is required for remote machine %q", machine)
	}
	return LocalExecutor{}, nil
}

func decodeExecOutput(encoded string) ([]byte, error) {
	if encoded == "" {
		return nil, nil
	}
	b, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("decode exec base64 output: %w", err)
	}
	return b, nil
}

// FileNode represents a directory or file in a workspace file tree.
type FileNode struct {
	Name      string
	RelPath   string
	IsDir     bool
	GitStatus string
	Children  []*FileNode
}

// TreeEntry is a flattened, render-ready row produced by FlattenTree.
type TreeEntry struct {
	Name      string
	RelPath   string
	Depth     int
	IsDir     bool
	Expanded  bool
	GitStatus string
}

// ImagePreview holds decoded image header metadata (format and dimensions) for
// workspace image files so the Files drawer can show dimensions and offer Shift+O system open.
type ImagePreview struct {
	Format string // "png", "jpeg", "gif"
	Width  int    // pixel width
	Height int    // pixel height
}

// FilePreview holds bounded text lines, decoded image preview, or binary metadata for a workspace file.
type FilePreview struct {
	RelPath    string
	Lines      []string
	Binary     bool
	Truncated  bool
	SizeBytes  int64
	TotalLines int
	Image      *ImagePreview
}

// GitSummary is a lightweight snapshot of a workspace's git branch, dirty count,
// upstream delta, HEAD OID, and porcelain status fingerprint.
type GitSummary struct {
	IsRepo            bool
	IsWorktree        bool
	CommonDir         string
	Branch            string
	HeadOID           string
	Detached          bool
	DirtyCount        int
	Ahead             int
	Behind            int
	StatusFingerprint uint64
	HideUntracked     bool
	UpdatedAt         time.Time
}

// EqualState reports whether two GitSummary snapshots represent the same repository state
// (ignoring UpdatedAt). Any commit, amend, branch switch, upstream delta, stage/unstage,
// or changed-file swap produces a different HeadOID or StatusFingerprint.
func (s GitSummary) EqualState(other GitSummary) bool {
	return s.IsRepo == other.IsRepo &&
		s.IsWorktree == other.IsWorktree &&
		s.CommonDir == other.CommonDir &&
		s.Branch == other.Branch &&
		s.HeadOID == other.HeadOID &&
		s.Detached == other.Detached &&
		s.DirtyCount == other.DirtyCount &&
		s.Ahead == other.Ahead &&
		s.Behind == other.Behind &&
		s.StatusFingerprint == other.StatusFingerprint
}

// GitRepoInfo summarizes repository metadata and changed files from git status/diff.
type GitRepoInfo struct {
	IsRepo        bool
	IsWorktree    bool
	Root          string
	CommonDir     string
	Branch        string
	HeadOID       string
	Detached      bool
	Ahead         int
	Behind        int
	HideUntracked bool
	Files         []ChangedFile
}

// Summary projects a full GitRepoInfo into a lightweight GitSummary.
func (r GitRepoInfo) Summary() GitSummary {
	if !r.IsRepo {
		return GitSummary{IsRepo: false, UpdatedAt: time.Now()}
	}
	branch := r.Branch
	if r.Detached {
		if len(r.HeadOID) >= 7 {
			branch = "detached@" + r.HeadOID[:7]
		} else {
			branch = "detached"
		}
	}
	return GitSummary{
		IsRepo:            true,
		IsWorktree:        r.IsWorktree,
		CommonDir:         r.CommonDir,
		Branch:            branch,
		HeadOID:           r.HeadOID,
		Detached:          r.Detached,
		DirtyCount:        len(r.Files),
		Ahead:             r.Ahead,
		Behind:            r.Behind,
		StatusFingerprint: computeGitStatusFingerprint(r),
		HideUntracked:     r.HideUntracked,
		UpdatedAt:         time.Now(),
	}
}

func computeGitStatusFingerprint(r GitRepoInfo) uint64 {
	h := fnv.New64a()
	writeField := func(s string) {
		_, _ = h.Write([]byte(s))
		_, _ = h.Write([]byte{0})
	}
	writeField(r.HeadOID)
	writeField(r.Branch)
	if r.Detached {
		writeField("1")
	} else {
		writeField("0")
	}
	writeField(fmt.Sprintf("%d:%d", r.Ahead, r.Behind))
	for _, f := range r.Files {
		writeField(f.Path)
		writeField(f.OrigPath)
		writeField(f.IndexStatus)
		writeField(f.WorktreeStatus)
		var flags byte
		if f.Untracked {
			flags |= 1
		}
		if f.Staged {
			flags |= 2
		}
		if f.Unstaged {
			flags |= 4
		}
		_, _ = h.Write([]byte{flags, 0})
	}
	return h.Sum64()
}

// GitRepoInfoEqual reports whether two GitRepoInfo snapshots have identical metadata
// and changed-file entries (including per-file numstat additions/deletions/binary flags).
func GitRepoInfoEqual(a, b GitRepoInfo) bool {
	if a.IsRepo != b.IsRepo ||
		a.IsWorktree != b.IsWorktree ||
		a.Root != b.Root ||
		a.Branch != b.Branch ||
		a.HeadOID != b.HeadOID ||
		a.Detached != b.Detached ||
		a.Ahead != b.Ahead ||
		a.Behind != b.Behind ||
		len(a.Files) != len(b.Files) {
		return false
	}
	for i := range a.Files {
		if a.Files[i] != b.Files[i] {
			return false
		}
	}
	return true
}

// FileDiffEqual reports whether two FileDiff pointers contain identical diff content.
func FileDiffEqual(a, b *FileDiff) bool {
	if a == b {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	if a.Path != b.Path ||
		a.Staged != b.Staged ||
		a.Binary != b.Binary ||
		a.Truncated != b.Truncated ||
		len(a.Hunks) != len(b.Hunks) ||
		len(a.Lines) != len(b.Lines) {
		return false
	}
	for i := range a.Hunks {
		if a.Hunks[i] != b.Hunks[i] {
			return false
		}
	}
	for i := range a.Lines {
		if a.Lines[i] != b.Lines[i] {
			return false
		}
	}
	return true
}

// CommitSummary summarizes a single commit from `git log` for the Git History viewer.
type CommitSummary struct {
	OID          string
	ShortOID     string
	Author       string
	RelativeDate string
	Subject      string
	Refs         []string
	Parents      int
}

// ChangedFile represents a single modified, staged, renamed, conflicted, or untracked path.
type ChangedFile struct {
	Path           string
	OrigPath       string
	IndexStatus    string
	WorktreeStatus string
	Untracked      bool
	Staged         bool
	Unstaged       bool
	Binary         bool
	Additions      int
	Deletions      int
}

// PrimaryStatus returns a single-character summary badge: M, A, D, R, U, or ?.
func (f ChangedFile) PrimaryStatus() string {
	idx := normalizeStatusChar(f.IndexStatus)
	wt := normalizeStatusChar(f.WorktreeStatus)

	if isConflictStatus(idx, wt) {
		return "U"
	}
	if f.Untracked || idx == "?" || wt == "?" {
		return "?"
	}
	if idx == "R" || wt == "R" || idx == "C" || wt == "C" {
		return "R"
	}
	if wt == "D" || idx == "D" {
		return "D"
	}
	if idx == "A" || wt == "A" {
		return "A"
	}
	if wt == "M" || idx == "M" || wt == "T" || idx == "T" || f.Staged || f.Unstaged {
		return "M"
	}
	return ""
}

func normalizeStatusChar(s string) string {
	if s == "" || s == "." || s == " " {
		return ""
	}
	return s
}

func isConflictStatus(idx, wt string) bool {
	if idx == "U" || wt == "U" {
		return true
	}
	if idx == "A" && wt == "A" {
		return true
	}
	if idx == "D" && wt == "D" {
		return true
	}
	return false
}

// DiffLineKind classifies each line in a parsed FileDiff.
type DiffLineKind int

const (
	DiffMeta DiffLineKind = iota
	DiffHunkHeader
	DiffContext
	DiffAdd
	DiffDel
)

func (k DiffLineKind) String() string {
	switch k {
	case DiffMeta:
		return "meta"
	case DiffHunkHeader:
		return "hunk"
	case DiffContext:
		return "context"
	case DiffAdd:
		return "add"
	case DiffDel:
		return "del"
	default:
		return "unknown"
	}
}

// DiffLine is one line in a parsed unified diff. For DiffContext, DiffAdd, and DiffDel,
// Text holds the source line without its leading unified-diff marker (' ', '+', '-').
// For DiffMeta and DiffHunkHeader, Text holds the full raw line.
type DiffLine struct {
	Kind    DiffLineKind
	OldLine int
	NewLine int
	Text    string
}

// DiffHunk locates a parsed @@ hunk header inside FileDiff.Lines.
type DiffHunk struct {
	Header   string
	OldStart int
	OldCount int
	NewStart int
	NewCount int
	LineIdx  int
}

// FileDiff holds parsed hunks and annotated lines for a tracked or untracked file.
type FileDiff struct {
	Path      string
	Staged    bool
	Binary    bool
	Truncated bool
	Hunks     []DiffHunk
	Lines     []DiffLine
}
