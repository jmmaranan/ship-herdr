package workspace

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmmaranan/ship-herdr/internal/hc"
)

func runHistoryGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_AUTHOR_NAME=Test Dev",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test Dev",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %v failed: %v\nstderr: %s", args, err, errBuf.String())
	}
	return strings.TrimSpace(out.String())
}

func TestValidateCommitOID(t *testing.T) {
	valid := []string{
		"abcd",
		"1234567",
		"deadBEEF0123456789abcdef0123456789abcdef",
		strings.Repeat("a1", 32), // SHA-256 (64 chars)
	}
	for _, oid := range valid {
		if got, err := ValidateCommitOID(oid); err != nil || got != oid {
			t.Fatalf("expected valid OID %q, got (%q, %v)", oid, got, err)
		}
	}

	invalid := []string{
		"",
		"abc",
		strings.Repeat("a", 65),
		"--output=/tmp/pwn",
		"-n1",
		"HEAD",
		"main~1",
		"abcd..ef01",
		"abcd\nef01",
		" abcd",
		"abcd ",
		"abcd;ls",
		"xyz1234",
	}
	for _, oid := range invalid {
		if _, err := ValidateCommitOID(oid); err == nil {
			t.Fatalf("expected invalid OID %q to be rejected", oid)
		}
	}
}

func TestParseGitLogAndTruncatedDrop(t *testing.T) {
	// Include a spoofed \x1e/\x1f sequence inside the subject of commit 2 to verify
	// NUL-delimited parsing cannot emit a fabricated record.
	spoof := "innocent\x1e9999999999999999999999999999999999999999\x1f9999999\x1fMallory\x1f1 sec ago\x1ftag: v9.9\x1f\x1fFAKE COMMIT\x1e"
	raw := "1111111111111111111111111111111111111111\x001111111\x00Alice\x002 hours ago\x00HEAD -> main, tag: v1.0\x00aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb\x00Merge branch 'feat'\x00\n" +
		"2222222222222222222222222222222222222222\x002222222\x00Bob\x001 day ago\x00\x00cccccccccccccccccccccccccccccccccccccccc\x00" + spoof + "\x00\n" +
		"3333333333333333333333333333333333333333\x003333333\x00Partial"

	all := ParseGitLog(raw, false)
	if len(all) != 2 {
		t.Fatalf("expected 2 complete records (no spoofed row), got %d: %+v", len(all), all)
	}
	if all[0].Parents != 2 || len(all[0].Refs) != 2 || all[0].Refs[0] != "HEAD -> main" || all[0].Refs[1] != "tag: v1.0" {
		t.Fatalf("unexpected merge record: %+v", all[0])
	}
	if all[1].Parents != 1 || all[1].Author != "Bob" || !strings.HasPrefix(all[1].Subject, "innocent") {
		t.Fatalf("unexpected second record: %+v", all[1])
	}

	// Defense in depth: drop records with invalid/short OID or invalid parent hash.
	bad := "not-an-oid\x00bad\x00Eve\x00now\x00\x00\x00x\x00" +
		"deadbeef\x00deadbee\x00Eve\x00now\x00\x00\x00short\x00" +
		"4444444444444444444444444444444444444444\x004444444\x00Eve\x00now\x00\x00badparent\x00x\x00"
	if got := ParseGitLog(bad, false); len(got) != 0 {
		t.Fatalf("expected malformed records to be dropped, got %+v", got)
	}

	trunc := ParseGitLog(raw, true)
	if len(trunc) != 2 {
		t.Fatalf("expected truncated parse to drop partial tail and keep 2 records, got %d", len(trunc))
	}
	if got := ParseGitLog("no-terminator", true); len(got) != 0 {
		t.Fatalf("expected empty result for truncated input without terminator, got %+v", got)
	}
}

func TestParseNameStatus(t *testing.T) {
	// Include leading newline mimicking `git show -m --name-status --format= -z`.
	raw := "\nA\x00new.go\x00M\x00mod.go\x00D\x00gone.go\x00R100\x00old.go\x00renamed.go\x00C090\x00src.go\x00copy.go\x00"
	files := ParseNameStatus(raw)
	if len(files) != 5 {
		t.Fatalf("expected 5 files, got %d: %+v", len(files), files)
	}
	if files[0].PrimaryStatus() != "A" || files[0].Path != "new.go" {
		t.Fatalf("unexpected file[0]: %+v", files[0])
	}
	if files[3].PrimaryStatus() != "R" || files[3].OrigPath != "old.go" || files[3].Path != "renamed.go" {
		t.Fatalf("unexpected rename file[3]: %+v", files[3])
	}
	if files[4].IndexStatus != "C" || files[4].OrigPath != "src.go" || files[4].Path != "copy.go" {
		t.Fatalf("unexpected copy file[4]: %+v", files[4])
	}
}

func TestBuildHistoryRowsAndFilter(t *testing.T) {
	commits := []CommitSummary{
		{OID: "aaaa1111", ShortOID: "aaaa111", Author: "Alice", Subject: "feat: add cache", Refs: []string{"HEAD -> main"}},
		{OID: "bbbb2222", ShortOID: "bbbb222", Author: "Bob", Subject: "fix: typo"},
	}
	if !CommitMatchesFilter(commits[0], "CACHE") || !CommitMatchesFilter(commits[0], "main") || !CommitMatchesFilter(commits[0], "aaaa") {
		t.Fatalf("expected commit 0 to match filter terms")
	}
	if CommitMatchesFilter(commits[0], "bob") {
		t.Fatalf("did not expect commit 0 to match 'bob'")
	}

	rows := BuildHistoryRows(
		commits,
		"",
		map[string]bool{"aaaa1111": true},
		map[string][]ChangedFile{"aaaa1111": {{Path: "cache.go", IndexStatus: "A", Additions: 10}}},
		nil,
		true,
	)
	// commit0, fullDiff, file0, commit1, loadMore
	if len(rows) != 5 {
		t.Fatalf("expected 5 rows, got %d: %+v", len(rows), rows)
	}
	if rows[0].Kind != HistoryRowCommit || !rows[0].Expanded ||
		rows[1].Kind != HistoryRowFullDiff ||
		rows[2].Kind != HistoryRowFile || rows[2].File.Path != "cache.go" ||
		rows[3].Kind != HistoryRowCommit || rows[3].Expanded ||
		rows[4].Kind != HistoryRowLoadMore {
		t.Fatalf("unexpected row order: %+v", rows)
	}

	// Filtered view shows only matching commits and keeps loading placeholder.
	filtered := BuildHistoryRows(commits, "alice", map[string]bool{"aaaa1111": true}, nil, map[string]bool{"aaaa1111": true}, false)
	if len(filtered) != 3 || filtered[2].Kind != HistoryRowLoading {
		t.Fatalf("unexpected filtered loading rows: %+v", filtered)
	}
}

func TestHistoryRealGitEndToEnd(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	runHistoryGit(t, dir, "init", "-b", "main")

	// 1. Unborn repo returns (nil, false, nil).
	commits, hasMore, err := ListCommits(ctx, LocalExecutor{}, "", dir, 10, 0)
	if err != nil || hasMore || len(commits) != 0 {
		t.Fatalf("expected empty unborn repo, got commits=%v hasMore=%v err=%v", commits, hasMore, err)
	}

	// 2. Root commit with two files.
	if err := os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("line1\nline2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "old.txt"), []byte("alpha\nbeta\ngamma\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runHistoryGit(t, dir, "add", ".")
	runHistoryGit(t, dir, "commit", "-m", "root commit")
	rootOID := runHistoryGit(t, dir, "rev-parse", "HEAD")

	// 3. Rename + mixed text & binary commit.
	runHistoryGit(t, dir, "mv", "old.txt", "renamed.txt")
	if err := os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("line1\nchanged\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	binData := []byte{0x89, 0x50, 0x4e, 0x47, 0x00, 0x01, 0x02, 0xff}
	if err := os.WriteFile(filepath.Join(dir, "img.bin"), binData, 0o600); err != nil {
		t.Fatal(err)
	}
	runHistoryGit(t, dir, "add", ".")
	runHistoryGit(t, dir, "commit", "-m", "mixed rename and binary")
	mixedOID := runHistoryGit(t, dir, "rev-parse", "HEAD")

	// 4. Feature branch + merge commit (--no-ff).
	runHistoryGit(t, dir, "checkout", "-b", "feat")
	if err := os.WriteFile(filepath.Join(dir, "feat.txt"), []byte("feature line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runHistoryGit(t, dir, "add", "feat.txt")
	runHistoryGit(t, dir, "commit", "-m", "feature commit")
	runHistoryGit(t, dir, "checkout", "main")
	if err := os.WriteFile(filepath.Join(dir, "main.txt"), []byte("main line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runHistoryGit(t, dir, "add", "main.txt")
	runHistoryGit(t, dir, "commit", "-m", "main commit")
	runHistoryGit(t, dir, "merge", "--no-ff", "feat", "-m", "merge feat")
	mergeOID := runHistoryGit(t, dir, "rev-parse", "HEAD")

	// Pagination: limit=2 should return 2 commits and hasMore=true.
	page1, more1, err := ListCommits(ctx, LocalExecutor{}, "", dir, 2, 0)
	if err != nil {
		t.Fatalf("ListCommits page1: %v", err)
	}
	if !more1 || len(page1) != 2 {
		t.Fatalf("expected 2 commits with hasMore=true, got len=%d hasMore=%v", len(page1), more1)
	}
	if page1[0].OID != mergeOID || page1[0].Parents != 2 {
		t.Fatalf("expected merge commit at top, got %+v", page1[0])
	}
	page2, more2, err := ListCommits(ctx, LocalExecutor{}, "", dir, 10, 2)
	if err != nil || more2 || len(page2) != 3 {
		t.Fatalf("expected 3 remaining commits with hasMore=false, got len=%d more=%v err=%v", len(page2), more2, err)
	}

	// Root commit files & diff (--root).
	rootFiles, err := InspectCommitFiles(ctx, LocalExecutor{}, "", dir, rootOID)
	if err != nil {
		t.Fatalf("InspectCommitFiles root: %v", err)
	}
	if len(rootFiles) != 2 || rootFiles[0].PrimaryStatus() != "A" {
		t.Fatalf("unexpected root files: %+v", rootFiles)
	}
	rootDiff, err := ReadCommitDiff(ctx, LocalExecutor{}, "", dir, rootOID, "", DefaultDiffMaxBytes)
	if err != nil || len(rootDiff.Hunks) == 0 {
		t.Fatalf("expected root diff hunks, got hunks=%d err=%v", len(rootDiff.Hunks), err)
	}

	// Mixed commit files: rename + text + binary.
	mixedFiles, err := InspectCommitFiles(ctx, LocalExecutor{}, "", dir, mixedOID)
	if err != nil {
		t.Fatalf("InspectCommitFiles mixed: %v", err)
	}
	var sawRename, sawBin, sawMod bool
	for _, f := range mixedFiles {
		switch f.Path {
		case "renamed.txt":
			sawRename = f.PrimaryStatus() == "R" && f.OrigPath == "old.txt"
		case "img.bin":
			sawBin = f.Binary
		case "hello.txt":
			sawMod = f.PrimaryStatus() == "M" && f.Additions == 1 && f.Deletions == 1
		}
	}
	if !sawRename || !sawBin || !sawMod {
		t.Fatalf("expected rename, binary, and mod in mixed files, got %+v", mixedFiles)
	}

	// Full commit diff keeps Binary=false when text hunks exist.
	mixedFull, err := ReadCommitDiff(ctx, LocalExecutor{}, "", dir, mixedOID, "", DefaultDiffMaxBytes)
	if err != nil {
		t.Fatalf("ReadCommitDiff mixed full: %v", err)
	}
	if mixedFull.Binary || len(mixedFull.Hunks) == 0 {
		t.Fatalf("expected mixed full diff to stay viewable (Binary=false, hunks>0), got binary=%v hunks=%d", mixedFull.Binary, len(mixedFull.Hunks))
	}
	// Single binary file diff reports Binary=true.
	binDiff, err := ReadCommitDiff(ctx, LocalExecutor{}, "", dir, mixedOID, "img.bin", DefaultDiffMaxBytes)
	if err != nil || !binDiff.Binary {
		t.Fatalf("expected binary flag on img.bin diff, got binary=%v err=%v", binDiff.Binary, err)
	}
	// Truncation cap.
	truncDiff, err := ReadCommitDiff(ctx, LocalExecutor{}, "", dir, mixedOID, "", 20)
	if err != nil || !truncDiff.Truncated {
		t.Fatalf("expected truncation at 20 bytes, got trunc=%v err=%v", truncDiff.Truncated, err)
	}

	// Renamed single-file diff pairs origPath + path so git emits rename metadata instead of new-file mode.
	renameDiff, err := ReadCommitFileDiff(ctx, LocalExecutor{}, "", dir, mixedOID, "renamed.txt", "old.txt", DefaultDiffMaxBytes)
	if err != nil {
		t.Fatalf("ReadCommitFileDiff rename: %v", err)
	}
	joinedRename := ""
	for _, dl := range renameDiff.Lines {
		joinedRename += dl.Text + "\n"
	}
	if !strings.Contains(joinedRename, "rename from old.txt") || !strings.Contains(joinedRename, "rename to renamed.txt") || strings.Contains(joinedRename, "new file mode") {
		t.Fatalf("expected rename diff without new file mode, got:\n%s", joinedRename)
	}

	// Literal pathspecs: committing both a1.txt and a[1].txt must return only a[1].txt.
	if err := os.WriteFile(filepath.Join(dir, "a1.txt"), []byte("plain\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a[1].txt"), []byte("bracket\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runHistoryGit(t, dir, "add", "--", "a1.txt", "a[1].txt")
	runHistoryGit(t, dir, "commit", "-m", "glob chars")
	globOID := runHistoryGit(t, dir, "rev-parse", "HEAD")
	globDiff, err := ReadCommitDiff(ctx, LocalExecutor{}, "", dir, globOID, "a[1].txt", DefaultDiffMaxBytes)
	if err != nil {
		t.Fatalf("ReadCommitDiff glob: %v", err)
	}
	var globText strings.Builder
	for _, dl := range globDiff.Lines {
		globText.WriteString(dl.Text)
		globText.WriteByte('\n')
	}
	if strings.Contains(globText.String(), "diff --git a/a1.txt") || !strings.Contains(globText.String(), "diff --git a/a[1].txt") {
		t.Fatalf("expected only a[1].txt in literal-pathspec diff, got:\n%s", globText.String())
	}

	// Merge commit files & diff (-m --first-parent).
	mergeFiles, err := InspectCommitFiles(ctx, LocalExecutor{}, "", dir, mergeOID)
	if err != nil || len(mergeFiles) != 1 || mergeFiles[0].Path != "feat.txt" {
		t.Fatalf("expected merge commit first-parent file feat.txt, got %+v err=%v", mergeFiles, err)
	}
	mergeDiff, err := ReadCommitDiff(ctx, LocalExecutor{}, "", dir, mergeOID, "feat.txt", DefaultDiffMaxBytes)
	if err != nil || len(mergeDiff.Hunks) == 0 {
		t.Fatalf("expected merge diff hunks for feat.txt, got hunks=%d err=%v", len(mergeDiff.Hunks), err)
	}
}

type historyExecFunc func(ctx context.Context, p hc.ExecParams) (hc.ExecResult, error)

func (f historyExecFunc) Exec(ctx context.Context, p hc.ExecParams) (hc.ExecResult, error) {
	return f(ctx, p)
}

func TestHistoryUsesNoOptionalLocksAndOptionTerminator(t *testing.T) {
	var seen [][]string
	execFn := historyExecFunc(func(_ context.Context, p hc.ExecParams) (hc.ExecResult, error) {
		seen = append(seen, append([]string(nil), p.Argv...))
		zero := int32(0)
		return hc.ExecResult{Code: &zero}, nil
	})
	ctx := context.Background()
	_, _, _ = ListCommits(ctx, execFn, "", "/repo", 10, 0)
	_, _ = InspectCommitFiles(ctx, execFn, "", "/repo", "deadbeef")
	_, _ = ReadCommitDiff(ctx, execFn, "", "/repo", "deadbeef", "file.go", 1024)

	if len(seen) != 4 {
		t.Fatalf("expected 4 git calls, got %d: %v", len(seen), seen)
	}
	for i, argv := range seen {
		if len(argv) < 2 || argv[0] != "git" || argv[1] != "--no-optional-locks" {
			t.Fatalf("call %d missing --no-optional-locks: %v", i, argv)
		}
		hasNoSig := false
		for _, a := range argv {
			if a == "--no-show-signature" {
				hasNoSig = true
				break
			}
		}
		if !hasNoSig {
			t.Fatalf("call %d missing --no-show-signature: %v", i, argv)
		}
	}
	last := seen[3]
	if last[2] != "--literal-pathspecs" {
		t.Fatalf("ReadCommitDiff missing --literal-pathspecs: %v", last)
	}
	if last[len(last)-2] != "--" || last[len(last)-1] != "file.go" {
		t.Fatalf("expected -- terminator before file path, got %v", last)
	}
}

func TestHistoryWithSignedCommitsAndShowSignature(t *testing.T) {
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen not installed")
	}
	ctx := context.Background()
	dir := t.TempDir()
	keyDir := t.TempDir()
	keyPath := filepath.Join(keyDir, "id_ed25519")
	kg := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", keyPath, "-C", "test@example.com")
	if out, err := kg.CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen failed: %v\n%s", err, out)
	}
	pub, err := os.ReadFile(keyPath + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	allowed := filepath.Join(keyDir, "allowed_signers")
	if err := os.WriteFile(allowed, []byte("test@example.com "+strings.TrimSpace(string(pub))+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	runHistoryGit(t, dir, "init", "-b", "main")
	runHistoryGit(t, dir, "config", "gpg.format", "ssh")
	runHistoryGit(t, dir, "config", "user.signingkey", keyPath)
	runHistoryGit(t, dir, "config", "gpg.ssh.allowedSignersFile", allowed)
	runHistoryGit(t, dir, "config", "log.showSignature", "true")

	if err := os.WriteFile(filepath.Join(dir, "signed.txt"), []byte("hello signed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runHistoryGit(t, dir, "add", "signed.txt")
	// Commit explicitly signed (override helper's gpgsign=false).
	scmd := exec.Command("git", "commit", "-S", "-m", "signed commit")
	scmd.Dir = dir
	scmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_AUTHOR_NAME=Test Dev",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test Dev",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	if out, err := scmd.CombinedOutput(); err != nil {
		t.Fatalf("signed commit failed: %v\n%s", err, out)
	}
	headOID := runHistoryGit(t, dir, "rev-parse", "HEAD")

	commits, _, err := ListCommits(ctx, LocalExecutor{}, "", dir, 10, 0)
	if err != nil || len(commits) != 1 || commits[0].OID != headOID {
		t.Fatalf("expected clean signed OID %s with log.showSignature=true, got %+v err=%v", headOID, commits, err)
	}
	files, err := InspectCommitFiles(ctx, LocalExecutor{}, "", dir, headOID)
	if err != nil || len(files) != 1 || files[0].PrimaryStatus() != "A" || files[0].Path != "signed.txt" {
		t.Fatalf("expected clean status A for signed.txt, got %+v err=%v", files, err)
	}
	diff, err := ReadCommitDiff(ctx, LocalExecutor{}, "", dir, headOID, "", DefaultDiffMaxBytes)
	if err != nil || len(diff.Hunks) == 0 {
		t.Fatalf("expected signed commit diff hunks, got %+v err=%v", diff, err)
	}
	for _, dl := range diff.Lines {
		if strings.Contains(dl.Text, "signature for") {
			t.Fatalf("unexpected signature verdict leaked into diff: %q", dl.Text)
		}
	}
}
