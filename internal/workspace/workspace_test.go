package workspace

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jmmaranan/ship-herdr/internal/hc"
)

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Ship Test",
		"GIT_AUTHOR_EMAIL=test@ship.local",
		"GIT_COMMITTER_NAME=Ship Test",
		"GIT_COMMITTER_EMAIL=test@ship.local",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return string(out)
}

func writeTestFile(t *testing.T, root, rel string, content []byte) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
	if err := os.WriteFile(full, content, 0o644); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
}

func initTempRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not found on PATH")
	}
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	return dir
}

func TestLocalExecutorBasics(t *testing.T) {
	ctx := context.Background()
	ex := LocalExecutor{}

	// Reject remote machine.
	if _, err := ex.Exec(ctx, hc.ExecParams{On: "prod", Argv: []string{"echo", "hi"}}); err == nil {
		t.Fatal("expected error when LocalExecutor called with On != ''")
	}

	// Argv + Env + Cwd.
	dir := t.TempDir()
	res, err := ex.Exec(ctx, hc.ExecParams{
		Line: "printf '%s|%s' \"$PWD\" \"$SHIP_TEST_VAR\"",
		Cwd:  dir,
		Env:  map[string]string{"SHIP_TEST_VAR": "ok123"},
	})
	if err != nil {
		t.Fatalf("Exec line: %v", err)
	}
	if res.Code == nil || *res.Code != 0 {
		t.Fatalf("unexpected code: %v", res.Code)
	}
	out, err := decodeExecOutput(res.Stdout)
	if err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if !strings.HasSuffix(string(out), "|ok123") {
		t.Fatalf("unexpected output %q", string(out))
	}

	// Non-zero exit is a result, not an error.
	resFail, err := ex.Exec(ctx, hc.ExecParams{Line: "echo boom >&2; exit 7"})
	if err != nil {
		t.Fatalf("expected nil error on non-zero exit, got %v", err)
	}
	if resFail.Code == nil || *resFail.Code != 7 {
		t.Fatalf("expected exit code 7, got %v", resFail.Code)
	}
	errBytes, err := decodeExecOutput(resFail.Stderr)
	if err != nil || strings.TrimSpace(string(errBytes)) != "boom" {
		t.Fatalf("unexpected stderr: %q err=%v", string(errBytes), err)
	}

	// Timeout returns TimedOut=true.
	short := 0.05
	resTO, err := ex.Exec(ctx, hc.ExecParams{Line: "sleep 2", Timeout: &short})
	if err != nil {
		t.Fatalf("expected nil error on timeout, got %v", err)
	}
	if !resTO.TimedOut {
		t.Fatalf("expected TimedOut=true, got %+v", resTO)
	}

	// Timeout must kill subshell grandchildren holding stdout/stderr pipes open (PGID kill).
	pgTimeout := 0.08
	resPG, err := ex.Exec(ctx, hc.ExecParams{Line: "sleep 10 & wait", Timeout: &pgTimeout})
	if err != nil {
		t.Fatalf("expected nil error on subshell timeout, got %v", err)
	}
	if !resPG.TimedOut {
		t.Fatalf("expected TimedOut=true for subshell grandchild, got %+v", resPG)
	}
}

func TestListFilesGitAndNonGit(t *testing.T) {
	ctx := context.Background()
	ex := LocalExecutor{}

	// 1. Git repo respecting .gitignore, spaces, hidden option, and MaxEntries.
	repo := initTempRepo(t)
	writeTestFile(t, repo, ".gitignore", []byte("ignored.log\nbuild/\n"))
	writeTestFile(t, repo, ".env", []byte("SECRET=1\n"))
	writeTestFile(t, repo, "ignored.log", []byte("skip me\n"))
	writeTestFile(t, repo, "build/out.bin", []byte("skip dir\n"))
	writeTestFile(t, repo, "src/main.go", []byte("package main\n"))
	writeTestFile(t, repo, "docs/my notes.md", []byte("# notes\n"))
	runGit(t, repo, "add", ".gitignore", "src/main.go")
	runGit(t, repo, "commit", "-m", "initial")

	paths, truncated, err := ListFiles(ctx, ex, "", repo, ListOptions{})
	if err != nil {
		t.Fatalf("ListFiles git: %v", err)
	}
	if truncated {
		t.Fatal("did not expect truncation")
	}
	slices.Sort(paths)
	want := []string{"docs/my notes.md", "src/main.go"}
	if !reflect.DeepEqual(paths, want) {
		t.Fatalf("ListFiles git = %v, want %v", paths, want)
	}

	// IncludeHidden=true includes .gitignore and .env, still respects .gitignore.
	pathsHidden, _, err := ListFiles(ctx, ex, "", repo, ListOptions{IncludeHidden: true})
	if err != nil {
		t.Fatalf("ListFiles git hidden: %v", err)
	}
	slices.Sort(pathsHidden)
	wantHidden := []string{".env", ".gitignore", "docs/my notes.md", "src/main.go"}
	if !reflect.DeepEqual(pathsHidden, wantHidden) {
		t.Fatalf("ListFiles git hidden = %v, want %v", pathsHidden, wantHidden)
	}

	// MaxEntries truncation.
	pathsCap, truncCap, err := ListFiles(ctx, ex, "", repo, ListOptions{MaxEntries: 1})
	if err != nil {
		t.Fatalf("ListFiles git capped: %v", err)
	}
	if !truncCap || len(pathsCap) != 1 {
		t.Fatalf("expected truncated=true and len=1, got truncated=%v paths=%v", truncCap, pathsCap)
	}

	// 2. Non-git directory fallback skips .git and node_modules.
	nonGit := t.TempDir()
	writeTestFile(t, nonGit, "a.txt", []byte("a"))
	writeTestFile(t, nonGit, "sub/b file.txt", []byte("b"))
	writeTestFile(t, nonGit, ".hidden/secret.txt", []byte("h"))
	writeTestFile(t, nonGit, "node_modules/pkg/index.js", []byte("nm"))
	writeTestFile(t, nonGit, ".git/HEAD", []byte("ref: refs/heads/main\n"))

	ngPaths, ngTrunc, err := ListFiles(ctx, ex, "", nonGit, ListOptions{})
	if err != nil {
		t.Fatalf("ListFiles non-git: %v", err)
	}
	if ngTrunc {
		t.Fatal("did not expect non-git truncation")
	}
	slices.Sort(ngPaths)
	wantNG := []string{"a.txt", "sub/b file.txt"}
	if !reflect.DeepEqual(ngPaths, wantNG) {
		t.Fatalf("ListFiles non-git = %v, want %v", ngPaths, wantNG)
	}

	ngHidden, _, err := ListFiles(ctx, ex, "", nonGit, ListOptions{IncludeHidden: true})
	if err != nil {
		t.Fatalf("ListFiles non-git hidden: %v", err)
	}
	slices.Sort(ngHidden)
	wantNGHidden := []string{".hidden/secret.txt", "a.txt", "sub/b file.txt"}
	if !reflect.DeepEqual(ngHidden, wantNGHidden) {
		t.Fatalf("ListFiles non-git hidden = %v, want %v", ngHidden, wantNGHidden)
	}

	// Verify the POSIX find fallback argv executes cleanly against real `find`.
	if _, ferr := exec.LookPath("find"); ferr == nil {
		findAdapter := &mockExecutor{
			handler: func(p hc.ExecParams) (hc.ExecResult, error) {
				p.On = ""
				return ex.Exec(ctx, p)
			},
		}
		gotFind, _, err := listRemoteFindFiles(ctx, findAdapter, "remote-test", nonGit, 100, false)
		if err != nil {
			t.Fatalf("listRemoteFindFiles real find (no hidden): %v", err)
		}
		slices.Sort(gotFind)
		if !reflect.DeepEqual(gotFind, wantNG) {
			t.Fatalf("real find (no hidden) = %v, want %v", gotFind, wantNG)
		}
		gotFindHidden, _, err := listRemoteFindFiles(ctx, findAdapter, "remote-test", nonGit, 100, true)
		if err != nil {
			t.Fatalf("listRemoteFindFiles real find (hidden): %v", err)
		}
		slices.Sort(gotFindHidden)
		if !reflect.DeepEqual(gotFindHidden, wantNGHidden) {
			t.Fatalf("real find (hidden) = %v, want %v", gotFindHidden, wantNGHidden)
		}
	}
}

func TestBuildTreeAndFlattenTree(t *testing.T) {
	paths := []string{
		"zeta.go",
		"Alpha.go",
		"src/ui/render.go",
		"src/app/main.go",
		"docs/Guide.md",
		"src/ui/render.go", // duplicate ignored
	}
	gitStatus := map[string]string{
		"src/ui/render.go": "M",
		"src/app/main.go":  "?",
		"docs/Guide.md":    "A",
	}

	root := BuildTree(paths, gitStatus)
	if len(root.Children) != 4 {
		t.Fatalf("expected 4 top-level children, got %d", len(root.Children))
	}
	// Deterministic order: dirs first (case-insensitive), then files (case-insensitive).
	gotTop := []string{
		root.Children[0].Name,
		root.Children[1].Name,
		root.Children[2].Name,
		root.Children[3].Name,
	}
	wantTop := []string{"docs", "src", "Alpha.go", "zeta.go"}
	if !reflect.DeepEqual(gotTop, wantTop) {
		t.Fatalf("top-level sort = %v, want %v", gotTop, wantTop)
	}

	// Dirty propagation: src has both M and ?, M has higher priority than ?.
	if root.Children[0].GitStatus != "A" {
		t.Fatalf("docs dir GitStatus = %q, want A", root.Children[0].GitStatus)
	}
	if root.Children[1].GitStatus != "M" {
		t.Fatalf("src dir GitStatus = %q, want M", root.Children[1].GitStatus)
	}

	// Collapsed by default when expanded is empty.
	flatCollapsed := FlattenTree(root, nil, "")
	if len(flatCollapsed) != 4 {
		t.Fatalf("collapsed FlattenTree len = %d, want 4", len(flatCollapsed))
	}
	if flatCollapsed[1].RelPath != "src" || flatCollapsed[1].Expanded {
		t.Fatalf("expected src collapsed, got %+v", flatCollapsed[1])
	}

	// Expanded src shows app & ui dirs at depth 1 (still collapsed themselves).
	flatExpanded := FlattenTree(root, map[string]bool{"src": true}, "")
	var expPaths []string
	for _, e := range flatExpanded {
		expPaths = append(expPaths, e.RelPath)
	}
	wantExp := []string{"docs", "src", "src/app", "src/ui", "Alpha.go", "zeta.go"}
	if !reflect.DeepEqual(expPaths, wantExp) {
		t.Fatalf("expanded FlattenTree = %v, want %v", expPaths, wantExp)
	}

	// Multi-token case-insensitive substring + fuzzy filter auto-expands ancestor dirs.
	flatFiltered := FlattenTree(root, nil, "SRC rndr")
	var filt []string
	for _, e := range flatFiltered {
		filt = append(filt, e.RelPath)
		if e.IsDir && !e.Expanded {
			t.Fatalf("expected ancestor dir %q auto-expanded under filter", e.RelPath)
		}
	}
	wantFilt := []string{"src", "src/ui", "src/ui/render.go"}
	if !reflect.DeepEqual(filt, wantFilt) {
		t.Fatalf("filtered FlattenTree = %v, want %v", filt, wantFilt)
	}
}

func TestReadFilePreviewAndPathValidation(t *testing.T) {
	ctx := context.Background()
	ex := LocalExecutor{}
	dir := t.TempDir()

	// CRLF text file.
	writeTestFile(t, dir, "notes.txt", []byte("line 1\r\nline 2\r\nline 3\r\n"))
	prev, err := ReadFilePreview(ctx, ex, "", dir, "notes.txt", 0, 0)
	if err != nil {
		t.Fatalf("ReadFilePreview CRLF: %v", err)
	}
	if prev.Binary || prev.Truncated || prev.TotalLines != 3 {
		t.Fatalf("unexpected CRLF preview: %+v", prev)
	}
	if !reflect.DeepEqual(prev.Lines, []string{"line 1", "line 2", "line 3"}) {
		t.Fatalf("CRLF lines = %#v", prev.Lines)
	}

	// Line truncation.
	prevLines, err := ReadFilePreview(ctx, ex, "", dir, "notes.txt", 1024, 2)
	if err != nil {
		t.Fatalf("ReadFilePreview maxLines: %v", err)
	}
	if !prevLines.Truncated || len(prevLines.Lines) != 2 || prevLines.TotalLines != 3 {
		t.Fatalf("expected line truncation (2 of 3), got %+v", prevLines)
	}

	// Byte truncation on multi-byte UTF-8 boundary must NOT false-positive as binary.
	utf8Text := "hello 世界 world\n"
	writeTestFile(t, dir, "utf8.txt", []byte(utf8Text))
	// Byte 7 cuts into the 3-byte '世' rune (bytes 6..8).
	prevUTF8, err := ReadFilePreview(ctx, ex, "", dir, "utf8.txt", 7, 100)
	if err != nil {
		t.Fatalf("ReadFilePreview truncated UTF-8: %v", err)
	}
	if prevUTF8.Binary || !prevUTF8.Truncated || prevUTF8.SizeBytes != int64(len(utf8Text)) {
		t.Fatalf("unexpected truncated UTF-8 preview: %+v", prevUTF8)
	}

	// Binary detection: NUL byte.
	writeTestFile(t, dir, "bin.dat", []byte{0x89, 'P', 'N', 'G', 0x00, 0x01})
	prevBin, err := ReadFilePreview(ctx, ex, "", dir, "bin.dat", 0, 0)
	if err != nil {
		t.Fatalf("ReadFilePreview binary NUL: %v", err)
	}
	if !prevBin.Binary || len(prevBin.Lines) != 0 || prevBin.SizeBytes != 6 {
		t.Fatalf("expected Binary=true for NUL file, got %+v", prevBin)
	}

	// Binary detection: invalid UTF-8 without NUL.
	writeTestFile(t, dir, "badutf8.dat", []byte{0xff, 0xfe, 0xfd})
	prevBad, err := ReadFilePreview(ctx, ex, "", dir, "badutf8.dat", 0, 0)
	if err != nil {
		t.Fatalf("ReadFilePreview invalid UTF-8: %v", err)
	}
	if !prevBad.Binary {
		t.Fatalf("expected Binary=true for invalid UTF-8, got %+v", prevBad)
	}

	// Path traversal and absolute paths rejected.
	badPaths := []string{
		"",
		".",
		"..",
		"../outside.txt",
		"sub/../../outside.txt",
		"/etc/passwd",
		"\\etc\\passwd",
		"C:/Windows/win.ini",
		"a\x00b",
	}
	for _, bp := range badPaths {
		if _, err := ReadFilePreview(ctx, ex, "", dir, bp, 0, 0); err == nil {
			t.Fatalf("expected ReadFilePreview to reject %q", bp)
		}
	}
}

func TestReadFilePreviewRejectsSymlinkEscape(t *testing.T) {
	ctx := context.Background()
	ex := LocalExecutor{}
	outside := t.TempDir()
	writeTestFile(t, outside, "secret.txt", []byte("top-secret\n"))

	repo := t.TempDir()
	writeTestFile(t, repo, "safe.txt", []byte("hello safe\n"))
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(repo, "leak.txt")); err != nil {
		t.Fatalf("symlink file: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(repo, "linkdir")); err != nil {
		t.Fatalf("symlink dir: %v", err)
	}
	if err := os.Symlink("safe.txt", filepath.Join(repo, "safe-link.txt")); err != nil {
		t.Fatalf("symlink internal: %v", err)
	}

	if _, err := ReadFilePreview(ctx, ex, "", repo, "leak.txt", 0, 0); err == nil {
		t.Fatalf("expected ReadFilePreview to reject file symlink escaping workspace root")
	}
	if _, err := ReadFilePreview(ctx, ex, "", repo, "linkdir/secret.txt", 0, 0); err == nil {
		t.Fatalf("expected ReadFilePreview to reject directory symlink escaping workspace root")
	}
	prev, err := ReadFilePreview(ctx, ex, "", repo, "safe-link.txt", 0, 0)
	if err != nil || len(prev.Lines) != 1 || prev.Lines[0] != "hello safe" {
		t.Fatalf("expected in-root relative symlink to succeed, got prev=%+v err=%v", prev, err)
	}
}

func TestFormatAgentRef(t *testing.T) {
	tests := []struct {
		path       string
		start, end int
		want       string
	}{
		{"internal/workspace/files.go", 0, 0, "@internal/workspace/files.go"},
		{"./internal\\workspace\\files.go", 42, 0, "@internal/workspace/files.go:42"},
		{"internal/workspace/files.go", 42, 42, "@internal/workspace/files.go:42"},
		{"internal/workspace/files.go", 42, 58, "@internal/workspace/files.go:42-58"},
		{"internal/workspace/files.go", 58, 42, "@internal/workspace/files.go:42-58"},
		{"docs/my notes.md", 0, 0, `@"docs/my notes.md"`},
		{"docs/my notes.md", 10, 20, `@"docs/my notes.md":10-20`},
	}
	for _, tc := range tests {
		got := FormatAgentRef(tc.path, tc.start, tc.end)
		if got != tc.want {
			t.Errorf("FormatAgentRef(%q, %d, %d) = %q, want %q", tc.path, tc.start, tc.end, got, tc.want)
		}
	}
}

func TestPureGitParsers(t *testing.T) {
	// Porcelain v2 NUL-delimited with branch headers, ordinary, rename with spaces, unmerged, untracked with spaces.
	rawPorcelain := strings.Join([]string{
		"# branch.oid 0123456789abcdef0123456789abcdef01234567",
		"# branch.head feature/drawers",
		"# branch.upstream origin/feature/drawers",
		"# branch.ab +3 -2",
		"1 M. N... 100644 100644 100644 aaaa bbbb internal/a file.go",
		"1 .M N... 100644 100644 100644 aaaa bbbb modified.go",
		"1 D. N... 100644 000000 000000 aaaa 0000 deleted.go",
		"2 R. N... 100644 100644 100644 aaaa bbbb R100 new dir/renamed file.go",
		"old dir/orig file.go",
		"u UU N... 100644 100644 100644 100644 aaaa bbbb cccc conflict file.go",
		"? untracked with space.txt",
		"! ignored.tmp",
		"",
	}, "\x00")

	info, err := ParsePorcelainV2(rawPorcelain)
	if err != nil {
		t.Fatalf("ParsePorcelainV2: %v", err)
	}
	if !info.IsRepo || info.Branch != "feature/drawers" || info.Detached {
		t.Fatalf("unexpected branch info: %+v", info)
	}
	if info.HeadOID != "0123456789abcdef0123456789abcdef01234567" || info.Ahead != 3 || info.Behind != 2 {
		t.Fatalf("unexpected oid/ab: %+v", info)
	}
	if len(info.Files) != 6 {
		t.Fatalf("expected 6 changed files, got %d: %+v", len(info.Files), info.Files)
	}
	if info.Files[0].Path != "internal/a file.go" || !info.Files[0].Staged || info.Files[0].PrimaryStatus() != "M" {
		t.Fatalf("file[0] mismatch: %+v", info.Files[0])
	}
	if info.Files[2].PrimaryStatus() != "D" {
		t.Fatalf("file[2] primary status = %q, want D", info.Files[2].PrimaryStatus())
	}
	if info.Files[3].Path != "new dir/renamed file.go" || info.Files[3].OrigPath != "old dir/orig file.go" || info.Files[3].PrimaryStatus() != "R" {
		t.Fatalf("file[3] rename mismatch: %+v", info.Files[3])
	}
	if info.Files[4].Path != "conflict file.go" || info.Files[4].PrimaryStatus() != "U" {
		t.Fatalf("file[4] conflict mismatch: %+v", info.Files[4])
	}
	if info.Files[5].Path != "untracked with space.txt" || !info.Files[5].Untracked || info.Files[5].PrimaryStatus() != "?" {
		t.Fatalf("file[5] untracked mismatch: %+v", info.Files[5])
	}

	// Detached & initial headers.
	detInfo, err := ParsePorcelainV2("# branch.oid (initial)\x00# branch.head (detached)\x00")
	if err != nil {
		t.Fatalf("ParsePorcelainV2 detached: %v", err)
	}
	if !detInfo.Detached || detInfo.Branch != "" || detInfo.HeadOID != "" {
		t.Fatalf("unexpected detached/initial info: %+v", detInfo)
	}

	// ParseNumstat: standard & -z.
	numStd := ParseNumstat("12\t3\tsrc/a file.go\n-\t-\timg/logo.png\n4\t1\tsrc/{old.go => new.go}\n")
	if numStd["src/a file.go"] != [3]int{12, 3, 0} {
		t.Fatalf("numstat normal = %v", numStd["src/a file.go"])
	}
	if numStd["img/logo.png"] != [3]int{0, 0, 1} {
		t.Fatalf("numstat binary = %v", numStd["img/logo.png"])
	}
	if numStd["src/new.go"] != [3]int{4, 1, 0} {
		t.Fatalf("numstat rename = %v", numStd["src/new.go"])
	}
	numZ := ParseNumstat("5\t2\t\x00old name.go\x00new name.go\x007\t0\tplain.go\x00")
	if numZ["new name.go"] != [3]int{5, 2, 0} || numZ["plain.go"] != [3]int{7, 0, 0} {
		t.Fatalf("numstat -z = %v", numZ)
	}

	// ParseUnifiedDiff with exact OldLine / NewLine tracking.
	rawDiff := strings.Join([]string{
		"diff --git a/foo.go b/foo.go",
		"index 1111..2222 100644",
		"--- a/foo.go",
		"+++ b/foo.go",
		"@@ -10,4 +10,5 @@ func hello() {",
		" ctx1",
		"-oldLine",
		"+newLine1",
		"+newLine2",
		" ctx2",
		"\\ No newline at end of file",
		"",
	}, "\n")
	fd := ParseUnifiedDiff("foo.go", true, rawDiff)
	if fd.Path != "foo.go" || !fd.Staged || fd.Binary || len(fd.Hunks) != 1 {
		t.Fatalf("unexpected FileDiff header: %+v", fd)
	}
	h := fd.Hunks[0]
	if h.OldStart != 10 || h.OldCount != 4 || h.NewStart != 10 || h.NewCount != 5 || h.LineIdx != 4 {
		t.Fatalf("unexpected hunk: %+v", h)
	}
	wantLines := []DiffLine{
		{Kind: DiffContext, OldLine: 10, NewLine: 10, Text: "ctx1"},
		{Kind: DiffDel, OldLine: 11, NewLine: 0, Text: "oldLine"},
		{Kind: DiffAdd, OldLine: 0, NewLine: 11, Text: "newLine1"},
		{Kind: DiffAdd, OldLine: 0, NewLine: 12, Text: "newLine2"},
		{Kind: DiffContext, OldLine: 12, NewLine: 13, Text: "ctx2"},
		{Kind: DiffMeta, OldLine: 0, NewLine: 0, Text: "\\ No newline at end of file"},
	}
	gotBody := fd.Lines[h.LineIdx+1:]
	if !reflect.DeepEqual(gotBody, wantLines) {
		t.Fatalf("diff body mismatch:\ngot:  %+v\nwant: %+v", gotBody, wantLines)
	}

	// Binary unified diff & omitted hunk count + deleted "---" inside hunk.
	binDiff := ParseUnifiedDiff("img.png", false, "diff --git a/img.png b/img.png\nBinary files a/img.png and b/img.png differ\n")
	if !binDiff.Binary {
		t.Fatalf("expected Binary=true for binary unified diff, got %+v", binDiff)
	}
	multiRaw := strings.Join([]string{
		"diff --git a/doc.md b/doc.md",
		"@@ -1 +1,2 @@",
		"----",
		"+===",
		"+more",
		"@@ -20,2 +21,2 @@",
		" keep",
		"-bye",
		"+hi",
		"",
	}, "\n")
	multiDiff := ParseUnifiedDiff("doc.md", false, multiRaw)
	if len(multiDiff.Hunks) != 2 || multiDiff.Hunks[0].OldCount != 1 || multiDiff.Hunks[1].NewStart != 21 {
		t.Fatalf("unexpected multi-hunk parse: %+v", multiDiff.Hunks)
	}
	firstBody := multiDiff.Lines[multiDiff.Hunks[0].LineIdx+1]
	if firstBody.Kind != DiffDel || firstBody.OldLine != 1 || firstBody.Text != "---" {
		t.Fatalf("expected deleted '---' line inside hunk, got %+v", firstBody)
	}
}

func TestRealGitRepoInspectDiffStageUnstage(t *testing.T) {
	ctx := context.Background()
	ex := LocalExecutor{}

	// 0. Non-git directory returns IsRepo=false without error.
	nonGit := t.TempDir()
	ngInfo, err := InspectRepo(ctx, ex, "", nonGit)
	if err != nil {
		t.Fatalf("InspectRepo non-git error: %v", err)
	}
	if ngInfo.IsRepo {
		t.Fatalf("expected IsRepo=false for non-git dir, got %+v", ngInfo)
	}

	// 1. Unborn HEAD: StageFile and UnstageFile via git rm --cached fallback.
	unborn := initTempRepo(t)
	writeTestFile(t, unborn, "first file.txt", []byte("hello unborn\n"))
	if err := StageFile(ctx, ex, "", unborn, "first file.txt"); err != nil {
		t.Fatalf("StageFile unborn: %v", err)
	}
	uInfo, err := InspectRepo(ctx, ex, "", unborn)
	if err != nil {
		t.Fatalf("InspectRepo unborn staged: %v", err)
	}
	if !uInfo.IsRepo || uInfo.HeadOID != "" || uInfo.Branch != "main" {
		t.Fatalf("unexpected unborn repo info: %+v", uInfo)
	}
	if len(uInfo.Files) != 1 || !uInfo.Files[0].Staged || uInfo.Files[0].PrimaryStatus() != "A" {
		t.Fatalf("expected 1 staged A file on unborn HEAD, got %+v", uInfo.Files)
	}
	if err := UnstageFile(ctx, ex, "", unborn, "first file.txt"); err != nil {
		t.Fatalf("UnstageFile unborn: %v", err)
	}
	uInfo2, err := InspectRepo(ctx, ex, "", unborn)
	if err != nil {
		t.Fatalf("InspectRepo unborn after unstage: %v", err)
	}
	if len(uInfo2.Files) != 1 || !uInfo2.Files[0].Untracked || uInfo2.Files[0].Staged {
		t.Fatalf("expected untracked file after unborn unstage, got %+v", uInfo2.Files)
	}

	// 2. Full repo with upstream bare remote (ahead/behind), modified, staged, renamed, deleted, untracked, binary.
	bare := t.TempDir()
	runGit(t, bare, "init", "--bare", "-b", "main")
	repo := initTempRepo(t)
	runGit(t, repo, "remote", "add", "origin", bare)

	writeTestFile(t, repo, "keep.txt", []byte("a\nb\nc\nd\n"))
	writeTestFile(t, repo, "rename me.txt", []byte("line1\nline2\n"))
	writeTestFile(t, repo, "delete me.txt", []byte("bye\n"))
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "base")
	runGit(t, repo, "push", "-u", "origin", "main")

	// Make 1 local commit ahead of origin/main.
	writeTestFile(t, repo, "ahead.txt", []byte("ahead\n"))
	runGit(t, repo, "add", "ahead.txt")
	runGit(t, repo, "commit", "-m", "local ahead")

	// Create diverse working tree & index changes.
	writeTestFile(t, repo, "keep.txt", []byte("a\nB_MOD\nc\nd\nextra\n"))
	runGit(t, repo, "mv", "rename me.txt", "renamed file.txt")
	runGit(t, repo, "rm", "delete me.txt")
	writeTestFile(t, repo, "new untracked.txt", []byte("u1\nu2\n"))
	writeTestFile(t, repo, "untracked.bin", []byte{0x00, 0x01, 0x02, 0xff})

	info, err := InspectRepo(ctx, ex, "", repo)
	if err != nil {
		t.Fatalf("InspectRepo full: %v", err)
	}
	if !info.IsRepo || info.Branch != "main" || info.HeadOID == "" || info.Ahead != 1 || info.Behind != 0 {
		t.Fatalf("unexpected repo metadata: %+v", info)
	}

	byPath := make(map[string]ChangedFile)
	for _, f := range info.Files {
		byPath[f.Path] = f
	}

	keepF, ok := byPath["keep.txt"]
	if !ok || keepF.PrimaryStatus() != "M" || !keepF.Unstaged || keepF.Additions != 2 || keepF.Deletions != 1 {
		t.Fatalf("keep.txt status/numstat mismatch: %+v", keepF)
	}
	renF, ok := byPath["renamed file.txt"]
	if !ok || renF.PrimaryStatus() != "R" || renF.OrigPath != "rename me.txt" || !renF.Staged {
		t.Fatalf("renamed file.txt mismatch: %+v", renF)
	}
	delF, ok := byPath["delete me.txt"]
	if !ok || delF.PrimaryStatus() != "D" || !delF.Staged || delF.Deletions != 1 {
		t.Fatalf("delete me.txt mismatch: %+v", delF)
	}
	untrF, ok := byPath["new untracked.txt"]
	if !ok || !untrF.Untracked || untrF.PrimaryStatus() != "?" {
		t.Fatalf("new untracked.txt mismatch: %+v", untrF)
	}

	// Tracked unstaged diff + maxBytes truncation.
	keepDiff, err := ReadFileDiff(ctx, ex, "", info.Root, keepF, false, 0)
	if err != nil {
		t.Fatalf("ReadFileDiff keep.txt: %v", err)
	}
	if len(keepDiff.Hunks) == 0 || keepDiff.Binary {
		t.Fatalf("expected non-empty text diff for keep.txt: %+v", keepDiff)
	}
	truncDiff, err := ReadFileDiff(ctx, ex, "", info.Root, keepF, false, 40)
	if err != nil || !truncDiff.Truncated {
		t.Fatalf("expected Truncated=true for small maxBytes, got %+v err=%v", truncDiff, err)
	}
	foundAdd, foundDel := false, false
	for _, ln := range keepDiff.Lines {
		if ln.Kind == DiffAdd && ln.Text == "B_MOD" && ln.NewLine == 2 {
			foundAdd = true
		}
		if ln.Kind == DiffDel && ln.Text == "b" && ln.OldLine == 2 {
			foundDel = true
		}
	}
	if !foundAdd || !foundDel {
		t.Fatalf("expected B_MOD add and b del at line 2, got %+v", keepDiff.Lines)
	}

	// Untracked synthetic all-DiffAdd diff.
	untrDiff, err := ReadFileDiff(ctx, ex, "", info.Root, untrF, false, 0)
	if err != nil {
		t.Fatalf("ReadFileDiff untracked text: %v", err)
	}
	if untrDiff.Binary || len(untrDiff.Hunks) != 1 || untrDiff.Hunks[0].NewCount != 2 {
		t.Fatalf("unexpected untracked synthetic diff: %+v", untrDiff)
	}
	var added []DiffLine
	for _, ln := range untrDiff.Lines {
		if ln.Kind == DiffAdd {
			added = append(added, ln)
		}
	}
	wantAdded := []DiffLine{
		{Kind: DiffAdd, OldLine: 0, NewLine: 1, Text: "u1"},
		{Kind: DiffAdd, OldLine: 0, NewLine: 2, Text: "u2"},
	}
	if !reflect.DeepEqual(added, wantAdded) {
		t.Fatalf("untracked diff lines = %+v, want %+v", added, wantAdded)
	}

	// Untracked binary file -> Binary=true.
	binF := byPath["untracked.bin"]
	binDiff, err := ReadFileDiff(ctx, ex, "", info.Root, binF, false, 0)
	if err != nil {
		t.Fatalf("ReadFileDiff untracked bin: %v", err)
	}
	if !binDiff.Binary {
		t.Fatalf("expected Binary=true for untracked binary, got %+v", binDiff)
	}

	// Stage & Unstage on normal HEAD.
	if err := StageFile(ctx, ex, "", info.Root, "keep.txt"); err != nil {
		t.Fatalf("StageFile keep.txt: %v", err)
	}
	stagedDiff, err := ReadFileDiff(ctx, ex, "", info.Root, keepF, true, 0)
	if err != nil || len(stagedDiff.Hunks) == 0 {
		t.Fatalf("expected staged diff after StageFile: diff=%+v err=%v", stagedDiff, err)
	}
	if err := UnstageFile(ctx, ex, "", info.Root, "keep.txt"); err != nil {
		t.Fatalf("UnstageFile keep.txt: %v", err)
	}
	stagedDiffAfter, err := ReadFileDiff(ctx, ex, "", info.Root, keepF, true, 0)
	if err != nil || len(stagedDiffAfter.Hunks) != 0 {
		t.Fatalf("expected empty staged diff after UnstageFile: diff=%+v err=%v", stagedDiffAfter, err)
	}
}

type mockExecCall struct {
	params hc.ExecParams
}

type mockExecutor struct {
	mu      sync.Mutex
	calls   []mockExecCall
	handler func(params hc.ExecParams) (hc.ExecResult, error)
}

func (m *mockExecutor) Exec(_ context.Context, params hc.ExecParams) (hc.ExecResult, error) {
	m.mu.Lock()
	m.calls = append(m.calls, mockExecCall{params: params})
	m.mu.Unlock()
	return m.handler(params)
}

func execOK(stdout []byte) hc.ExecResult {
	code := int32(0)
	return hc.ExecResult{
		Code:   &code,
		Stdout: base64.StdEncoding.EncodeToString(stdout),
	}
}

func execFail(code int32, stderr string) hc.ExecResult {
	return hc.ExecResult{
		Code:   &code,
		Stderr: base64.StdEncoding.EncodeToString([]byte(stderr)),
	}
}

func TestRemoteExecutorRoutingNeverTouchesLocalDisk(t *testing.T) {
	ctx := context.Background()
	// Intentionally non-existent local path: any accidental local os.* call would fail.
	remoteRoot := "/remote-only/nonexistent-workspace-prod"

	unbornMode := false
	mock := &mockExecutor{
		handler: func(p hc.ExecParams) (hc.ExecResult, error) {
			if p.On != "prod" {
				t.Errorf("expected On=prod, got %q for argv=%v", p.On, p.Argv)
			}
			cmd := strings.Join(p.Argv, " ")
			switch {
			case strings.HasPrefix(cmd, "git --no-optional-locks ls-files "):
				if unbornMode {
					return execFail(128, "not a git repository"), nil
				}
				return execOK([]byte("src/app.go\x00README.md\x00.secret\x00")), nil
			case strings.HasPrefix(cmd, "find . "):
				return execOK([]byte("./alpha.go\n./sub/beta.go\n")), nil
			case strings.HasPrefix(cmd, "head -c "):
				target := p.Argv[len(p.Argv)-1]
				if target == "big.txt" {
					// Return 11 bytes for maxBytes=10 to trigger truncation + wc -c.
					return execOK([]byte("0123456789X")), nil
				}
				return execOK([]byte("remote line 1\r\nremote line 2\r\n")), nil
			case strings.HasPrefix(cmd, "wc -c "):
				return execOK([]byte("4096 big.txt\n")), nil
			case cmd == "git --no-optional-locks rev-parse --git-common-dir --git-dir":
				return execOK([]byte(remoteRoot + "/.git\n" + remoteRoot + "/.git\n")), nil
			case cmd == "git --no-optional-locks rev-parse --show-toplevel":
				return execOK([]byte(remoteRoot + "\n")), nil
			case cmd == "git --no-optional-locks config --get status.showUntrackedFiles":
				return execFail(1, ""), nil
			case cmd == "git --no-optional-locks status --porcelain=v2 --branch -z --untracked-files=all":
				out := strings.Join([]string{
					"# branch.oid deadbeef",
					"# branch.head main",
					"# branch.ab +1 -0",
					"1 .M N... 100644 100644 100644 111 222 src/app.go",
					"? fresh.txt",
					"",
				}, "\x00")
				return execOK([]byte(out)), nil
			case cmd == "git --no-optional-locks diff --numstat -z":
				return execOK([]byte("3\t1\tsrc/app.go\x00")), nil
			case cmd == "git --no-optional-locks diff --cached --numstat -z":
				return execOK(nil), nil
			case strings.HasPrefix(cmd, "git --no-optional-locks --literal-pathspecs diff --no-color -U3 -- "):
				diff := "diff --git a/src/app.go b/src/app.go\n@@ -1,2 +1,3 @@\n line1\n-old\n+new1\n+new2\n"
				return execOK([]byte(diff)), nil
			case strings.HasPrefix(cmd, "git --literal-pathspecs add -- "):
				return execOK(nil), nil
			case strings.HasPrefix(cmd, "git --literal-pathspecs reset HEAD -- "):
				if unbornMode {
					return execFail(128, "fatal: ambiguous argument 'HEAD'"), nil
				}
				return execOK(nil), nil
			case cmd == "git rev-parse --verify --quiet HEAD":
				if unbornMode {
					return execFail(1, ""), nil
				}
				return execOK([]byte("deadbeef\n")), nil
			case strings.HasPrefix(cmd, "git --literal-pathspecs rm --cached -- "):
				return execOK(nil), nil
			default:
				t.Errorf("unexpected remote command: %v", p.Argv)
				return execFail(1, "unexpected"), nil
			}
		},
	}

	// 1. Remote ListFiles (git repo).
	paths, trunc, err := ListFiles(ctx, mock, "prod", remoteRoot, ListOptions{})
	if err != nil || trunc {
		t.Fatalf("remote ListFiles git: paths=%v trunc=%v err=%v", paths, trunc, err)
	}
	if !reflect.DeepEqual(paths, []string{"src/app.go", "README.md"}) {
		t.Fatalf("remote ListFiles git = %v", paths)
	}

	// 2. Remote ListFiles (non-git POSIX find fallback).
	unbornMode = true
	findPaths, _, err := ListFiles(ctx, mock, "prod", remoteRoot, ListOptions{})
	if err != nil || !reflect.DeepEqual(findPaths, []string{"alpha.go", "sub/beta.go"}) {
		t.Fatalf("remote ListFiles find = %v err=%v", findPaths, err)
	}
	unbornMode = false

	// 3. Remote ReadFilePreview (normal + truncated with wc -c).
	prev, err := ReadFilePreview(ctx, mock, "prod", remoteRoot, "src/app.go", 0, 0)
	if err != nil || !reflect.DeepEqual(prev.Lines, []string{"remote line 1", "remote line 2"}) {
		t.Fatalf("remote ReadFilePreview = %+v err=%v", prev, err)
	}
	bigPrev, err := ReadFilePreview(ctx, mock, "prod", remoteRoot, "big.txt", 10, 100)
	if err != nil || !bigPrev.Truncated || bigPrev.SizeBytes != 4096 {
		t.Fatalf("remote truncated ReadFilePreview = %+v err=%v", bigPrev, err)
	}

	// 4. Remote InspectRepo & ReadFileDiff (tracked + untracked synthetic).
	repoInfo, err := InspectRepo(ctx, mock, "prod", remoteRoot)
	if err != nil || !repoInfo.IsRepo || repoInfo.Root != remoteRoot || len(repoInfo.Files) != 2 {
		t.Fatalf("remote InspectRepo = %+v err=%v", repoInfo, err)
	}
	if repoInfo.Files[0].Additions != 3 || repoInfo.Files[0].Deletions != 1 {
		t.Fatalf("remote numstat enrichment failed: %+v", repoInfo.Files[0])
	}
	trackedDiff, err := ReadFileDiff(ctx, mock, "prod", remoteRoot, repoInfo.Files[0], false, 0)
	if err != nil || len(trackedDiff.Hunks) != 1 {
		t.Fatalf("remote ReadFileDiff tracked = %+v err=%v", trackedDiff, err)
	}
	untrackedDiff, err := ReadFileDiff(ctx, mock, "prod", remoteRoot, repoInfo.Files[1], false, 0)
	if err != nil || len(untrackedDiff.Hunks) != 1 || untrackedDiff.Hunks[0].NewCount != 2 {
		t.Fatalf("remote ReadFileDiff untracked = %+v err=%v", untrackedDiff, err)
	}

	// 5. Remote StageFile & UnstageFile (normal + unborn HEAD fallback).
	if err := StageFile(ctx, mock, "prod", remoteRoot, "src/app.go"); err != nil {
		t.Fatalf("remote StageFile: %v", err)
	}
	if err := UnstageFile(ctx, mock, "prod", remoteRoot, "src/app.go"); err != nil {
		t.Fatalf("remote UnstageFile: %v", err)
	}
	unbornMode = true
	if err := UnstageFile(ctx, mock, "prod", remoteRoot, "src/app.go"); err != nil {
		t.Fatalf("remote UnstageFile unborn fallback: %v", err)
	}

	// Verify EVERY call routed through prod with remoteRoot Cwd.
	if len(mock.calls) == 0 {
		t.Fatal("expected remote exec calls")
	}
	for i, c := range mock.calls {
		if c.params.On != "prod" {
			t.Fatalf("call[%d] had On=%q, want prod", i, c.params.On)
		}
		if c.params.Cwd != remoteRoot {
			t.Fatalf("call[%d] had Cwd=%q, want %q", i, c.params.Cwd, remoteRoot)
		}
	}
}

func TestInspectGitSummaryLocalDetachedNonRepoAndRemote(t *testing.T) {
	ctx := context.Background()
	ex := LocalExecutor{}

	// 1. Non-git directory returns IsRepo=false without error.
	nonGit := t.TempDir()
	ngSum, err := InspectGitSummary(ctx, ex, "", nonGit)
	if err != nil {
		t.Fatalf("InspectGitSummary non-git error: %v", err)
	}
	if ngSum.IsRepo || ngSum.UpdatedAt.IsZero() {
		t.Fatalf("unexpected non-git summary: %+v", ngSum)
	}

	// 2. Real local repo with upstream bare remote: ahead 1, behind 1, dirty 2.
	bare := t.TempDir()
	runGit(t, bare, "init", "--bare", "-b", "main")
	repo := initTempRepo(t)
	runGit(t, repo, "remote", "add", "origin", bare)
	writeTestFile(t, repo, "base.txt", []byte("v1\n"))
	runGit(t, repo, "add", "base.txt")
	runGit(t, repo, "commit", "-m", "initial")
	runGit(t, repo, "push", "-u", "origin", "main")

	// Push an upstream commit from a second clone so repo is 1 behind after fetch.
	peer := t.TempDir()
	runGit(t, peer, "clone", bare, ".")
	runGit(t, peer, "checkout", "main")
	writeTestFile(t, peer, "remote.txt", []byte("from remote\n"))
	runGit(t, peer, "add", "remote.txt")
	runGit(t, peer, "commit", "-m", "remote commit")
	runGit(t, peer, "push", "origin", "main")

	// Make 1 local commit ahead and fetch remote.
	writeTestFile(t, repo, "local.txt", []byte("local commit\n"))
	runGit(t, repo, "add", "local.txt")
	runGit(t, repo, "commit", "-m", "local commit")
	runGit(t, repo, "fetch", "origin")

	// Create 1 modified tracked file + 1 untracked file.
	writeTestFile(t, repo, "base.txt", []byte("v2\n"))
	writeTestFile(t, repo, "scratch.txt", []byte("untracked\n"))

	sum, err := InspectGitSummary(ctx, ex, "", repo)
	if err != nil {
		t.Fatalf("InspectGitSummary local repo: %v", err)
	}
	if !sum.IsRepo || sum.Branch != "main" || sum.Detached || sum.HeadOID == "" ||
		sum.DirtyCount != 2 || sum.Ahead != 1 || sum.Behind != 1 || sum.UpdatedAt.IsZero() {
		t.Fatalf("unexpected local GitSummary: %+v", sum)
	}

	// 3. Detached HEAD formats branch as detached@<7-char-oid>.
	runGit(t, repo, "checkout", "--detach", "HEAD")
	detSum, err := InspectGitSummary(ctx, ex, "", repo)
	if err != nil {
		t.Fatalf("InspectGitSummary detached: %v", err)
	}
	if !detSum.IsRepo || !detSum.Detached || !strings.HasPrefix(detSum.Branch, "detached@") || len(detSum.Branch) != len("detached@")+7 {
		t.Fatalf("unexpected detached GitSummary: %+v", detSum)
	}

	// 4. Remote SSH executor routes exclusively to machine="prod" with bounded timeout.
	remoteDir := "/remote-only/nonexistent-git-summary"
	timedOutMode := false
	mock := &mockExecutor{
		handler: func(p hc.ExecParams) (hc.ExecResult, error) {
			if timedOutMode {
				return hc.ExecResult{TimedOut: true}, nil
			}
			if len(p.Argv) >= 4 && p.Argv[2] == "rev-parse" {
				return execOK([]byte("/remote-repo/.git\n/remote-repo/.git/worktrees/wt1\n")), nil
			}
			out := strings.Join([]string{
				"# branch.oid 0123456789abcdef0123456789abcdef01234567",
				"# branch.head release",
				"# branch.ab +3 -1",
				"1 .M N... 100644 100644 100644 aaa bbb main.go",
				"? extra.txt",
				"",
			}, "\x00")
			return execOK([]byte(out)), nil
		},
	}

	remSum, err := InspectGitSummary(ctx, mock, "prod", remoteDir)
	if err != nil {
		t.Fatalf("InspectGitSummary remote: %v", err)
	}
	if !remSum.IsRepo || !remSum.IsWorktree || remSum.CommonDir != "/remote-repo/.git" || remSum.Branch != "release" || remSum.DirtyCount != 2 || remSum.Ahead != 3 || remSum.Behind != 1 {
		t.Fatalf("unexpected remote GitSummary: %+v", remSum)
	}
	if len(mock.calls) != 3 {
		t.Fatalf("expected 3 remote git calls (config + status + rev-parse common-dir), got %d", len(mock.calls))
	}
	call := mock.calls[1].params
	if call.On != "prod" || call.Cwd != remoteDir || call.Timeout == nil || *call.Timeout <= 0 {
		t.Fatalf("unexpected remote exec params: %+v", call)
	}
	wantArgv := []string{"git", "--no-optional-locks", "status", "--porcelain=v2", "--branch", "-z", "--untracked-files=all"}
	if !reflect.DeepEqual(call.Argv, wantArgv) {
		t.Fatalf("remote argv = %v, want %v", call.Argv, wantArgv)
	}
	wantMetaArgv := []string{"git", "--no-optional-locks", "rev-parse", "--git-common-dir", "--git-dir"}
	if !reflect.DeepEqual(mock.calls[2].params.Argv, wantMetaArgv) {
		t.Fatalf("remote meta argv = %v, want %v", mock.calls[2].params.Argv, wantMetaArgv)
	}

	// Cached remote summary skips both config --get and rev-parse (1 git status call total).
	mock.calls = nil
	if _, err := InspectGitSummaryWithMeta(ctx, mock, "prod", remoteDir, true, "/remote-repo/.git", true, false); err != nil {
		t.Fatalf("cached InspectGitSummaryWithMeta: %v", err)
	}
	if len(mock.calls) != 1 || !reflect.DeepEqual(mock.calls[0].params.Argv, wantArgv) {
		t.Fatalf("expected 1 cached status call, got %+v", mock.calls)
	}

	// Timeout returns context.DeadlineExceeded.
	timedOutMode = true
	if _, err := InspectGitSummary(ctx, mock, "prod", remoteDir); err != context.DeadlineExceeded {
		t.Fatalf("expected context.DeadlineExceeded on remote timeout, got %v", err)
	}
}

func TestReadFilePreviewPNGImageAndCorruptFallback(t *testing.T) {
	dir := t.TempDir()
	img := image.NewNRGBA(image.Rect(0, 0, 320, 160))
	for y := 0; y < 160; y++ {
		for x := 0; x < 320; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 255, G: 100, B: 40, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "hero.png"), buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "broken.png"), []byte{0x89, 'P', 'N', 'G', 0x00, 0xff}, 0o600); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	prev, err := ReadFilePreview(ctx, LocalExecutor{}, "", dir, "hero.png", 0, 0)
	if err != nil {
		t.Fatalf("ReadFilePreview hero.png: %v", err)
	}
	if !prev.Binary || prev.Image == nil {
		t.Fatalf("expected decoded ImagePreview metadata, got %+v", prev)
	}
	if prev.Image.Format != "png" || prev.Image.Width != 320 || prev.Image.Height != 160 {
		t.Fatalf("unexpected image metadata: %+v", prev.Image)
	}

	bad, err := ReadFilePreview(ctx, LocalExecutor{}, "", dir, "broken.png", 0, 0)
	if err != nil {
		t.Fatalf("ReadFilePreview broken.png: %v", err)
	}
	if !bad.Binary || bad.Image != nil {
		t.Fatalf("expected corrupt PNG to fall back cleanly to binary metadata without Image, got %+v", bad)
	}
}

type mockFileReaderExec struct {
	mockExecutor
	fileReadCalls []hc.FileReadParams
	fileReadFn    func(hc.FileReadParams) (hc.FileReadResult, error)
}

func (m *mockFileReaderExec) FileRead(_ context.Context, params hc.FileReadParams) (hc.FileReadResult, error) {
	m.fileReadCalls = append(m.fileReadCalls, params)
	return m.fileReadFn(params)
}

func TestRemoteReadFilePreviewUsesNativeFileReadAndFallsBackCleanly(t *testing.T) {
	ctx := context.Background()

	// 1. Native file.read text preview (uses wc -c for SizeBytes only when truncated).
	ex := &mockFileReaderExec{
		mockExecutor: mockExecutor{
			handler: func(params hc.ExecParams) (hc.ExecResult, error) {
				if len(params.Argv) >= 2 && params.Argv[0] == "wc" {
					return execOK([]byte("98765 " + params.Argv[len(params.Argv)-1] + "\n")), nil
				}
				if len(params.Argv) >= 2 && params.Argv[0] == "head" && params.Argv[len(params.Argv)-1] == "logo.png" {
					var buf bytes.Buffer
					_ = png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 64, 32)))
					return execOK(buf.Bytes()), nil
				}
				if len(params.Argv) >= 2 && params.Argv[0] == "head" && params.Argv[len(params.Argv)-1] == "bin.dat" {
					return execOK([]byte{0x25, 0x50, 0x44, 0x46, 0x00, 0x01}), nil
				}
				return execOK([]byte("fallback text\n")), nil
			},
		},
		fileReadFn: func(p hc.FileReadParams) (hc.FileReadResult, error) {
			switch p.Path {
			case "small.go":
				return hc.FileReadResult{Text: "package main\n", First: 1, Last: 1, Lines: 1}, nil
			case "main.go":
				return hc.FileReadResult{Text: "package main\nfunc main() {}\n", First: 1, Last: 2, Lines: 50}, nil
			case "widelog.jsonl":
				// 64 probe lines already exceed maxBytes=128 -> must NOT issue a second file.read.
				return hc.FileReadResult{Text: strings.Repeat("{\"msg\":\"wide\"}\n", 12), First: 1, Last: 64, Lines: 500}, nil
			case "twostep.go":
				if p.Offset == nil {
					return hc.FileReadResult{Text: "line1\n", First: 1, Last: 64, Lines: 80}, nil
				}
				return hc.FileReadResult{Text: "line65\n", First: 65, Last: 80, Lines: 80}, nil
			case "bin.dat":
				return hc.FileReadResult{}, &hc.RPCError{Code: -32000, Message: "not_text", Data: hc.RPCErrorData{Kind: "not_text"}}
			case "missing.go":
				return hc.FileReadResult{}, &hc.RPCError{Code: -32000, Message: "not_found", Data: hc.RPCErrorData{Kind: "not_found"}}
			case "legacy.txt":
				return hc.FileReadResult{}, &hc.RPCError{Code: -32000, Message: "needs_update", Data: hc.RPCErrorData{Kind: "needs_update"}}
			default:
				return hc.FileReadResult{}, nil
			}
		},
	}

	smallPrev, err := ReadFilePreview(ctx, ex, "prod", "/srv/app", "small.go", 4096, 20)
	if err != nil || smallPrev.Truncated || smallPrev.SizeBytes != int64(len("package main\n")) || len(ex.calls) != 0 {
		t.Fatalf("expected small file.read without any exec calls, got prev=%+v err=%v execs=%d", smallPrev, err, len(ex.calls))
	}

	prev, err := ReadFilePreview(ctx, ex, "prod", "/srv/app", "main.go", 4096, 20)
	if err != nil {
		t.Fatalf("ReadFilePreview(main.go): %v", err)
	}
	if !prev.Truncated || prev.TotalLines != 50 || len(prev.Lines) != 2 || prev.SizeBytes != 98765 {
		t.Fatalf("unexpected native file.read truncated preview: %+v", prev)
	}

	// 2. not_text falls back to head/wc so binary files still report non-zero SizeBytes.
	execBeforeBin := len(ex.calls)
	binPrev, err := ReadFilePreview(ctx, ex, "prod", "/srv/app", "bin.dat", 4096, 20)
	if err != nil || !binPrev.Binary || binPrev.SizeBytes != 6 || len(ex.calls) != execBeforeBin+1 {
		t.Fatalf("expected binary preview with SizeBytes=6 via head fallback, got prev=%+v err=%v execs=%d", binPrev, err, len(ex.calls))
	}

	// 3. not_found RPC error propagates immediately without exec fallback.
	execBeforeMissing := len(ex.calls)
	if _, err := ReadFilePreview(ctx, ex, "prod", "/srv/app", "missing.go", 4096, 20); err == nil || len(ex.calls) != execBeforeMissing {
		t.Fatalf("expected not_found error without exec fallback, got err=%v execs=%d", err, len(ex.calls))
	}

	// 4. needs_update falls back seamlessly to machine.exec head.
	execBeforeLeg := len(ex.calls)
	legPrev, err := ReadFilePreview(ctx, ex, "prod", "/srv/app", "legacy.txt", 4096, 20)
	if err != nil || len(legPrev.Lines) != 1 || legPrev.Lines[0] != "fallback text" || len(ex.calls) != execBeforeLeg+1 {
		t.Fatalf("expected needs_update fallback to exec, got prev=%+v err=%v execs=%d", legPrev, err, len(ex.calls))
	}

	// 5. Image files bypass file.read so PNG dimensions are still decoded from raw bytes.
	imgPrev, err := ReadFilePreview(ctx, ex, "prod", "/srv/app", "logo.png", 4096, 20)
	if err != nil || !imgPrev.Binary || imgPrev.Image == nil || imgPrev.Image.Width != 64 || imgPrev.Image.Height != 32 {
		t.Fatalf("expected remote image metadata via exec, got prev=%+v err=%v", imgPrev, err)
	}

	// 6. Two-step probe bounds wide files at Limit=64 and fetches offset=65 only when under maxBytes.
	frBefore := len(ex.fileReadCalls)
	widePrev, err := ReadFilePreview(ctx, ex, "prod", "/srv/app", "widelog.jsonl", 128, 200)
	if err != nil || !widePrev.Truncated || len(ex.fileReadCalls) != frBefore+1 {
		t.Fatalf("expected single probe file.read when 64 lines hit maxBytes, got prev=%+v err=%v calls=%d", widePrev, err, len(ex.fileReadCalls)-frBefore)
	}
	if ex.fileReadCalls[frBefore].Limit == nil || *ex.fileReadCalls[frBefore].Limit != fileReadProbeLines {
		t.Fatalf("expected probe Limit=%d, got %+v", fileReadProbeLines, ex.fileReadCalls[frBefore].Limit)
	}

	frBeforeTwo := len(ex.fileReadCalls)
	twoPrev, err := ReadFilePreview(ctx, ex, "prod", "/srv/app", "twostep.go", 4096, 200)
	if err != nil || len(twoPrev.Lines) != 2 || len(ex.fileReadCalls) != frBeforeTwo+2 {
		t.Fatalf("expected two-step file.read to fetch remaining lines, got prev=%+v err=%v calls=%d", twoPrev, err, len(ex.fileReadCalls)-frBeforeTwo)
	}
}

func TestGitSummaryFingerprintAndEquality(t *testing.T) {
	base := GitRepoInfo{
		IsRepo:  true,
		Branch:  "main",
		HeadOID: "1111111111111111111111111111111111111111",
		Files: []ChangedFile{
			{Path: "a.go", WorktreeStatus: "M", Unstaged: true},
		},
	}
	sBase := base.Summary()
	sSame := base.Summary()
	sSame.UpdatedAt = sBase.UpdatedAt.Add(time.Minute)
	if !sBase.EqualState(sSame) {
		t.Fatalf("expected EqualState=true when only UpdatedAt differs")
	}

	// 1. Swapping which file is dirty (same DirtyCount=1) changes StatusFingerprint.
	swapped := base
	swapped.Files = []ChangedFile{{Path: "b.go", WorktreeStatus: "M", Unstaged: true}}
	if sBase.EqualState(swapped.Summary()) || sBase.StatusFingerprint == swapped.Summary().StatusFingerprint {
		t.Fatalf("expected different StatusFingerprint when changed file path swaps")
	}

	// 2. Staging the same file (same path + DirtyCount=1, different XY status) changes StatusFingerprint.
	staged := base
	staged.Files = []ChangedFile{{Path: "a.go", IndexStatus: "M", Staged: true}}
	if sBase.EqualState(staged.Summary()) || sBase.StatusFingerprint == staged.Summary().StatusFingerprint {
		t.Fatalf("expected different StatusFingerprint when file moves from unstaged to staged")
	}

	// 3. Commit / amend without upstream (clean before & after, different HeadOID) changes HeadOID + StatusFingerprint.
	clean1 := GitRepoInfo{IsRepo: true, Branch: "main", HeadOID: "aaaa1111"}
	clean2 := GitRepoInfo{IsRepo: true, Branch: "main", HeadOID: "bbbb2222"}
	if clean1.Summary().EqualState(clean2.Summary()) {
		t.Fatalf("expected different GitSummary state across commits without upstream")
	}

	// 4. GitRepoInfoEqual detects per-file numstat changes even when porcelain status is identical.
	withStats := base
	withStats.Files = []ChangedFile{{Path: "a.go", WorktreeStatus: "M", Unstaged: true, Additions: 5, Deletions: 2}}
	if GitRepoInfoEqual(base, withStats) {
		t.Fatalf("expected GitRepoInfoEqual=false when file numstat changes")
	}

	// 5. FileDiffEqual distinguishes identical vs modified diffs.
	d1 := &FileDiff{
		Path:  "a.go",
		Hunks: []DiffHunk{{Header: "@@ -1 +1 @@", OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1, LineIdx: 0}},
		Lines: []DiffLine{{Kind: DiffAdd, NewLine: 1, Text: "hello"}},
	}
	d2 := &FileDiff{
		Path:  "a.go",
		Hunks: []DiffHunk{{Header: "@@ -1 +1 @@", OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1, LineIdx: 0}},
		Lines: []DiffLine{{Kind: DiffAdd, NewLine: 1, Text: "hello"}},
	}
	d3 := &FileDiff{
		Path:  "a.go",
		Hunks: []DiffHunk{{Header: "@@ -1 +1 @@", OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1, LineIdx: 0}},
		Lines: []DiffLine{{Kind: DiffAdd, NewLine: 1, Text: "world"}},
	}
	if !FileDiffEqual(d1, d2) {
		t.Fatalf("expected identical FileDiffs to be equal")
	}
	if FileDiffEqual(d1, d3) {
		t.Fatalf("expected different FileDiffs not to be equal")
	}
}

func TestLiteralPathspecsGlobAndMagicFilenames(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	ctx := context.Background()

	// Helper to look up a ChangedFile by exact path.
	findFile := func(t *testing.T, repo GitRepoInfo, path string) ChangedFile {
		t.Helper()
		for _, f := range repo.Files {
			if f.Path == path {
				return f
			}
		}
		t.Fatalf("path %q not found in repo files: %+v", path, repo.Files)
		return ChangedFile{}
	}

	// 1. Unborn-HEAD repo: a1.txt and a[1].txt — StageFile + UnstageFile (git rm --cached fallback)
	// must only touch a[1].txt without staging/unstaging a1.txt.
	unbornDir := t.TempDir()
	runGit(t, unbornDir, "init")
	if err := os.WriteFile(filepath.Join(unbornDir, "a1.txt"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(unbornDir, "a[1].txt"), []byte("bracket\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := StageFile(ctx, LocalExecutor{}, "", unbornDir, "a[1].txt"); err != nil {
		t.Fatalf("StageFile(a[1].txt) unborn: %v", err)
	}
	repo, err := InspectRepo(ctx, LocalExecutor{}, "", unbornDir)
	if err != nil {
		t.Fatalf("InspectRepo unborn after stage: %v", err)
	}
	if f := findFile(t, repo, "a[1].txt"); !f.Staged {
		t.Fatalf("expected a[1].txt staged on unborn HEAD, got %+v", f)
	}
	if f := findFile(t, repo, "a1.txt"); f.Staged {
		t.Fatalf("expected a1.txt to remain unstaged/untracked on unborn HEAD, got %+v", f)
	}

	// Stage a1.txt too, then unstage ONLY a[1].txt via unborn-HEAD git rm --cached fallback.
	if err := StageFile(ctx, LocalExecutor{}, "", unbornDir, "a1.txt"); err != nil {
		t.Fatalf("StageFile(a1.txt) unborn: %v", err)
	}
	if err := UnstageFile(ctx, LocalExecutor{}, "", unbornDir, "a[1].txt"); err != nil {
		t.Fatalf("UnstageFile(a[1].txt) unborn: %v", err)
	}
	repo, err = InspectRepo(ctx, LocalExecutor{}, "", unbornDir)
	if err != nil {
		t.Fatalf("InspectRepo unborn after unstage: %v", err)
	}
	if f := findFile(t, repo, "a[1].txt"); f.Staged {
		t.Fatalf("expected a[1].txt unstaged on unborn HEAD, got %+v", f)
	}
	if f := findFile(t, repo, "a1.txt"); !f.Staged {
		t.Fatalf("expected a1.txt to remain staged when unstaging a[1].txt on unborn HEAD, got %+v", f)
	}

	// 2. Normal-HEAD repo: a1.txt and a[1].txt both modified — ReadFileDiff, StageFile, and UnstageFile
	// must only affect a[1].txt.
	dir := t.TempDir()
	runGit(t, dir, "init")
	if err := os.WriteFile(filepath.Join(dir, "a1.txt"), []byte("orig-a1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a[1].txt"), []byte("orig-bracket\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "--literal-pathspecs", "add", "--", "a1.txt", "a[1].txt")
	runGit(t, dir, "commit", "-m", "init")

	if err := os.WriteFile(filepath.Join(dir, "a1.txt"), []byte("mod-a1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a[1].txt"), []byte("mod-bracket\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// ReadFileDiff on a[1].txt must NOT contain a1.txt diff lines.
	diff, err := ReadFileDiff(ctx, LocalExecutor{}, "", dir, ChangedFile{Path: "a[1].txt", WorktreeStatus: "M", Unstaged: true}, false, DefaultDiffMaxBytes)
	if err != nil {
		t.Fatalf("ReadFileDiff(a[1].txt): %v", err)
	}
	var diffText strings.Builder
	for _, dl := range diff.Lines {
		diffText.WriteString(dl.Text)
		diffText.WriteByte('\n')
	}
	if strings.Contains(diffText.String(), "a1.txt") || !strings.Contains(diffText.String(), "a[1].txt") {
		t.Fatalf("expected ReadFileDiff to contain only a[1].txt, got:\n%s", diffText.String())
	}

	// StageFile on a[1].txt leaves a1.txt unstaged.
	if err := StageFile(ctx, LocalExecutor{}, "", dir, "a[1].txt"); err != nil {
		t.Fatalf("StageFile(a[1].txt): %v", err)
	}
	repo, err = InspectRepo(ctx, LocalExecutor{}, "", dir)
	if err != nil {
		t.Fatalf("InspectRepo after stage: %v", err)
	}
	if f := findFile(t, repo, "a[1].txt"); !f.Staged {
		t.Fatalf("expected a[1].txt staged, got %+v", f)
	}
	if f := findFile(t, repo, "a1.txt"); f.Staged {
		t.Fatalf("expected a1.txt unstaged after StageFile(a[1].txt), got %+v", f)
	}

	// Stage a1.txt too, then UnstageFile on a[1].txt leaves a1.txt staged.
	if err := StageFile(ctx, LocalExecutor{}, "", dir, "a1.txt"); err != nil {
		t.Fatalf("StageFile(a1.txt): %v", err)
	}
	if err := UnstageFile(ctx, LocalExecutor{}, "", dir, "a[1].txt"); err != nil {
		t.Fatalf("UnstageFile(a[1].txt): %v", err)
	}
	repo, err = InspectRepo(ctx, LocalExecutor{}, "", dir)
	if err != nil {
		t.Fatalf("InspectRepo after unstage: %v", err)
	}
	if f := findFile(t, repo, "a[1].txt"); f.Staged {
		t.Fatalf("expected a[1].txt unstaged, got %+v", f)
	}
	if f := findFile(t, repo, "a1.txt"); !f.Staged {
		t.Fatalf("expected a1.txt to remain staged after UnstageFile(a[1].txt), got %+v", f)
	}

	// 3. Pathspec-magic filename `:(exclude)x` on Unix/non-Windows must stage ONLY `:(exclude)x`
	// rather than every modified file in the repo.
	if runtime.GOOS != "windows" {
		magicDir := t.TempDir()
		runGit(t, magicDir, "init")
		if err := os.WriteFile(filepath.Join(magicDir, "other.txt"), []byte("base\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runGit(t, magicDir, "add", "--", "other.txt")
		runGit(t, magicDir, "commit", "-m", "base")

		if err := os.WriteFile(filepath.Join(magicDir, "other.txt"), []byte("dirty\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(magicDir, ":(exclude)x"), []byte("magic\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := StageFile(ctx, LocalExecutor{}, "", magicDir, ":(exclude)x"); err != nil {
			t.Fatalf("StageFile(:(exclude)x): %v", err)
		}
		mRepo, err := InspectRepo(ctx, LocalExecutor{}, "", magicDir)
		if err != nil {
			t.Fatalf("InspectRepo magic: %v", err)
		}
		if f := findFile(t, mRepo, ":(exclude)x"); !f.Staged {
			t.Fatalf("expected :(exclude)x staged, got %+v", f)
		}
		if f := findFile(t, mRepo, "other.txt"); f.Staged {
			t.Fatalf("expected other.txt NOT staged when staging :(exclude)x, got %+v", f)
		}
	}
}

func TestUntrackedFoldersDirectoryFallbackShowStagedEmptyAndTruncation(t *testing.T) {
	ctx := context.Background()
	findFile := func(t *testing.T, repo GitRepoInfo, path string) ChangedFile {
		t.Helper()
		for _, f := range repo.Files {
			if f.Path == path {
				return f
			}
		}
		t.Fatalf("path %q not found in repo files: %+v", path, repo.Files)
		return ChangedFile{}
	}
	dir := t.TempDir()
	runGit(t, dir, "init")
	if err := os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", "--", "tracked.txt")
	runGit(t, dir, "commit", "-m", "init")

	// (a) Untracked nested folder, empty file, binary file, empty dir, and nested git repo.
	if err := os.MkdirAll(filepath.Join(dir, "newdir", "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "newdir", "sub", "a.go"), []byte("package sub\n\nfunc Hello() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "newdir", "b.md"), []byte("# Notes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "empty.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin.dat"), []byte{0x00, 0x01, 0x02, 0xff}, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "emptydir"), 0o700); err != nil {
		t.Fatal(err)
	}
	subRepo := filepath.Join(dir, "subrepo")
	if err := os.MkdirAll(subRepo, 0o700); err != nil {
		t.Fatal(err)
	}
	runGit(t, subRepo, "init")
	if err := os.WriteFile(filepath.Join(subRepo, "hello.txt"), []byte("nested\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subRepo, ".hidden"), []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	repo, err := InspectRepo(ctx, LocalExecutor{}, "", dir)
	if err != nil {
		t.Fatalf("InspectRepo: %v", err)
	}
	sum, err := InspectGitSummaryCached(ctx, LocalExecutor{}, "", dir, false, "")
	if err != nil {
		t.Fatalf("InspectGitSummaryCached: %v", err)
	}
	// (d) InspectGitSummaryCached and InspectRepo MUST agree so git poller never ping-pongs.
	if !sum.EqualState(repo.Summary()) {
		t.Fatalf("summary mismatch (ping-pong risk): sum=%+v repoSum=%+v", sum, repo.Summary())
	}
	findFile(t, repo, "newdir/sub/a.go")
	findFile(t, repo, "newdir/b.md")
	findFile(t, repo, "empty.txt")
	findFile(t, repo, "bin.dat")
	subEntry := findFile(t, repo, "subrepo/")
	if !subEntry.Untracked {
		t.Fatalf("expected subrepo/ untracked, got %+v", subEntry)
	}

	// (b) Untracked file diff renders full + lines for both unstaged and staged=true.
	aFile := findFile(t, repo, "newdir/sub/a.go")
	diffU, err := ReadFileDiff(ctx, LocalExecutor{}, "", dir, aFile, false, DefaultDiffMaxBytes)
	if err != nil {
		t.Fatalf("ReadFileDiff(newdir/sub/a.go, unstaged): %v", err)
	}
	if len(diffU.Hunks) != 1 || diffU.Hunks[0].NewCount != 3 {
		t.Fatalf("expected 1 hunk with 3 added lines, got %+v", diffU)
	}
	diffS, err := ReadFileDiff(ctx, LocalExecutor{}, "", dir, aFile, true, DefaultDiffMaxBytes)
	if err != nil {
		t.Fatalf("ReadFileDiff(newdir/sub/a.go, staged): %v", err)
	}
	var stagedText strings.Builder
	for _, l := range diffS.Lines {
		stagedText.WriteString(l.Text)
		stagedText.WriteByte('\n')
	}
	if !strings.Contains(stagedText.String(), "untracked file (not yet staged)") || !strings.Contains(stagedText.String(), "func Hello() {}") {
		t.Fatalf("expected staged untracked diff note and contents, got:\n%s", stagedText.String())
	}

	// (c) 0-byte empty and binary untracked files.
	emptyDiff, err := ReadFileDiff(ctx, LocalExecutor{}, "", dir, ChangedFile{Path: "empty.txt", Untracked: true}, false, DefaultDiffMaxBytes)
	if err != nil {
		t.Fatalf("ReadFileDiff(empty.txt): %v", err)
	}
	foundEmptyNote := false
	for _, l := range emptyDiff.Lines {
		if strings.Contains(l.Text, "empty untracked file — 0 B") {
			foundEmptyNote = true
		}
	}
	if !foundEmptyNote {
		t.Fatalf("expected empty untracked file note, got %+v", emptyDiff.Lines)
	}
	binDiff, err := ReadFileDiff(ctx, LocalExecutor{}, "", dir, ChangedFile{Path: "bin.dat", Untracked: true}, true, DefaultDiffMaxBytes)
	if err != nil {
		t.Fatalf("ReadFileDiff(bin.dat): %v", err)
	}
	if !binDiff.Binary {
		t.Fatalf("expected Binary=true for binary untracked file, got %+v", binDiff)
	}

	// (e) Local nested git repo & empty untracked directory fallback.
	subDiff, err := ReadFileDiff(ctx, LocalExecutor{}, "", dir, subEntry, false, DefaultDiffMaxBytes)
	if err != nil {
		t.Fatalf("ReadFileDiff(subrepo/): %v", err)
	}
	var subLines []string
	for _, l := range subDiff.Lines {
		if l.Kind == DiffAdd {
			subLines = append(subLines, l.Text)
		}
	}
	joined := strings.Join(subLines, ",")
	if !strings.Contains(joined, "subrepo/hello.txt") || !strings.Contains(joined, "subrepo/.hidden") {
		t.Fatalf("expected subrepo/ listing to include hello.txt and .hidden, got %+v", subLines)
	}
	emptyDirDiff, err := ReadFileDiff(ctx, LocalExecutor{}, "", dir, ChangedFile{Path: "emptydir/", Untracked: true}, false, DefaultDiffMaxBytes)
	if err != nil {
		t.Fatalf("ReadFileDiff(emptydir/): %v", err)
	}
	foundEmptyDir := false
	for _, l := range emptyDirDiff.Lines {
		if strings.Contains(l.Text, "empty untracked directory") {
			foundEmptyDir = true
		}
	}
	if !foundEmptyDir {
		t.Fatalf("expected empty untracked directory note, got %+v", emptyDirDiff.Lines)
	}

	// (f) Remote trailing-slash untracked directory listing (and L2: no isDirPreviewError fallback without '/').
	mockExec := &mockExecutor{
		handler: func(p hc.ExecParams) (hc.ExecResult, error) {
			if len(p.Argv) > 0 && p.Argv[0] == "head" {
				return execFail(1, "head: error reading 'subrepo': Is a directory\n"), nil
			}
			if len(p.Argv) > 0 && p.Argv[0] == "git" && len(p.Argv) > 2 && p.Argv[2] == "ls-files" {
				return execOK([]byte("one.go\x00two.go\x00")), nil
			}
			return execFail(1, ""), nil
		},
	}
	remDiff, err := ReadFileDiff(ctx, mockExec, "remote-box", "/srv/repo", ChangedFile{Path: "subrepo/", Untracked: true}, false, DefaultDiffMaxBytes)
	if err != nil {
		t.Fatalf("remote ReadFileDiff dir listing: %v", err)
	}
	var remAdds []string
	for _, l := range remDiff.Lines {
		if l.Kind == DiffAdd {
			remAdds = append(remAdds, l.Text)
		}
	}
	if strings.Join(remAdds, ",") != "subrepo/one.go,subrepo/two.go" {
		t.Fatalf("unexpected remote dir listing additions: %v", remAdds)
	}
	if _, err := ReadFileDiff(ctx, mockExec, "remote-box", "/srv/repo", ChangedFile{Path: "extlink", Untracked: true}, false, DefaultDiffMaxBytes); err == nil {
		t.Fatalf("L2: expected remote non-trailing-slash dir/symlink error without fallback")
	}

	// (f2) Untracked symlink pointing to a directory outside repoRoot must NOT escape os.OpenRoot:
	// extlink/ is refused by Lstat, and extlink renders "symlink -> <target>" without reading target contents.
	if runtime.GOOS != "windows" {
		outsideDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(outsideDir, "secret.txt"), []byte("top-secret\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		linkPath := filepath.Join(dir, "extlink")
		if err := os.Symlink(outsideDir, linkPath); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadFileDiff(ctx, LocalExecutor{}, "", dir, ChangedFile{Path: "extlink/", Untracked: true}, false, DefaultDiffMaxBytes); err == nil {
			t.Fatalf("expected ReadFileDiff(extlink/) escaping repoRoot to fail")
		}
		symDiff, err := ReadFileDiff(ctx, LocalExecutor{}, "", dir, ChangedFile{Path: "extlink", Untracked: true}, false, DefaultDiffMaxBytes)
		if err != nil {
			t.Fatalf("expected ReadFileDiff(extlink) to render symlink target, got err=%v", err)
		}
		var symText strings.Builder
		for _, l := range symDiff.Lines {
			symText.WriteString(l.Text)
			symText.WriteByte('\n')
		}
		if !strings.Contains(symText.String(), "symlink -> "+outsideDir) || strings.Contains(symText.String(), "secret.txt") {
			t.Fatalf("expected symlink target only (no secret.txt), got:\n%s", symText.String())
		}
		// Internal symlinked subdir inside an untracked dir must not be followed during walk.
		insideTarget := filepath.Join(dir, "newdir")
		if err := os.Symlink(insideTarget, filepath.Join(subRepo, "loopdir")); err != nil {
			t.Fatal(err)
		}
		loopDiff, err := ReadFileDiff(ctx, LocalExecutor{}, "", dir, subEntry, false, DefaultDiffMaxBytes)
		if err != nil {
			t.Fatalf("ReadFileDiff(subrepo/) with internal symlinked dir: %v", err)
		}
		for _, l := range loopDiff.Lines {
			if strings.Contains(l.Text, "loopdir/sub/a.go") {
				t.Fatalf("expected symlinked dir loopdir NOT followed, got %q", l.Text)
			}
		}
	}

	// (h) M1: explicit status.showUntrackedFiles=no suppresses untracked files in both paths with EqualState.
	noUntrDir := t.TempDir()
	runGit(t, noUntrDir, "init")
	if err := os.WriteFile(filepath.Join(noUntrDir, "tracked.txt"), []byte("ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, noUntrDir, "add", "--", "tracked.txt")
	runGit(t, noUntrDir, "commit", "-m", "init")
	runGit(t, noUntrDir, "config", "status.showUntrackedFiles", "no")
	if err := os.MkdirAll(filepath.Join(noUntrDir, "d"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(noUntrDir, "a.txt"), []byte("untracked\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(noUntrDir, "d", "b.txt"), []byte("untracked\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	noRepo, err := InspectRepo(ctx, LocalExecutor{}, "", noUntrDir)
	if err != nil {
		t.Fatalf("InspectRepo(showUntrackedFiles=no): %v", err)
	}
	noSum, err := InspectGitSummaryCached(ctx, LocalExecutor{}, "", noUntrDir, false, "")
	if err != nil {
		t.Fatalf("InspectGitSummaryCached(showUntrackedFiles=no): %v", err)
	}
	if len(noRepo.Files) != 0 || !noRepo.HideUntracked || !noSum.HideUntracked || !noSum.EqualState(noRepo.Summary()) {
		t.Fatalf("M1: expected 0 files & HideUntracked=true matching EqualState, repo=%+v sum=%+v", noRepo, noSum)
	}

	// (i) M2: nested repo honors .gitignore and preserves top-level files when bulk/ exceeds 500 cap
	// (tested both via git ls-files AND via BFS os.OpenRoot fallback).
	bigSub := filepath.Join(dir, "bigsub")
	if err := os.MkdirAll(filepath.Join(bigSub, "bulk"), 0o700); err != nil {
		t.Fatal(err)
	}
	runGit(t, bigSub, "init")
	if err := os.WriteFile(filepath.Join(bigSub, ".gitignore"), []byte("ignored.log\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"a.txt", ".hidden", "zz.txt", "ignored.log"} {
		if err := os.WriteFile(filepath.Join(bigSub, rel), []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 600; i++ {
		if err := os.WriteFile(filepath.Join(bigSub, "bulk", fmt.Sprintf("f%03d.txt", i)), []byte("b\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	bigDiff, err := ReadFileDiff(ctx, LocalExecutor{}, "", dir, ChangedFile{Path: "bigsub/", Untracked: true}, false, DefaultDiffMaxBytes)
	if err != nil {
		t.Fatalf("M2 git ls-files bigsub/: %v", err)
	}
	if !bigDiff.Truncated {
		t.Fatalf("M2: expected Truncated=true for 600+ file nested repo")
	}
	var bigGot []string
	for _, l := range bigDiff.Lines {
		if l.Kind == DiffAdd {
			bigGot = append(bigGot, l.Text)
		}
	}
	bigJoined := strings.Join(bigGot, ",")
	if len(bigGot) != 500 || !strings.Contains(bigJoined, "bigsub/a.txt") || !strings.Contains(bigJoined, "bigsub/.hidden") || !strings.Contains(bigJoined, "bigsub/zz.txt") || strings.Contains(bigJoined, "ignored.log") {
		t.Fatalf("M2: expected 500 entries keeping top-level files and ignoring ignored.log, got len=%d sample=%v", len(bigGot), bigGot[:min(10, len(bigGot))])
	}
	failGit := &mockExecutor{handler: func(hc.ExecParams) (hc.ExecResult, error) { return execFail(1, "no git"), nil }}
	bfsDiff, err := ReadFileDiff(ctx, failGit, "", dir, ChangedFile{Path: "bigsub/", Untracked: true}, false, DefaultDiffMaxBytes)
	if err != nil {
		t.Fatalf("M2 BFS fallback bigsub/: %v", err)
	}
	var bfsGot []string
	for _, l := range bfsDiff.Lines {
		if l.Kind == DiffAdd {
			bfsGot = append(bfsGot, l.Text)
		}
	}
	bfsJoined := strings.Join(bfsGot, ",")
	if !bfsDiff.Truncated || len(bfsGot) != 500 || !strings.Contains(bfsJoined, "bigsub/a.txt") || !strings.Contains(bfsJoined, "bigsub/.hidden") || !strings.Contains(bfsJoined, "bigsub/zz.txt") {
		t.Fatalf("M2 BFS: expected 500 entries keeping top-level files, got trunc=%v len=%d", bfsDiff.Truncated, len(bfsGot))
	}

	// (g) Truncated NUL-delimited porcelain v2 stdout parses cleanly without errors.
	truncRaw := "# branch.head main\x00? ok.txt\x002 RM N... 100644 100644 100644 aaa bbb R100 new.txt\x00"
	truncInfo, err := parsePorcelainV2(truncRaw, true)
	if err != nil {
		t.Fatalf("parsePorcelainV2 truncated rename missing origPath failed: %v", err)
	}
	if len(truncInfo.Files) != 1 || truncInfo.Files[0].Path != "ok.txt" {
		t.Fatalf("expected only complete ok.txt from truncated rename stream, got %+v", truncInfo.Files)
	}
	truncPartial := "# branch.head main\x00? ok.txt\x001 .M N... 100644"
	truncInfo2, err := parsePorcelainV2(truncPartial, true)
	if err != nil {
		t.Fatalf("parsePorcelainV2 truncated partial record failed: %v", err)
	}
	if len(truncInfo2.Files) != 1 || truncInfo2.Files[0].Path != "ok.txt" {
		t.Fatalf("expected only complete ok.txt from partial stream, got %+v", truncInfo2.Files)
	}
}
