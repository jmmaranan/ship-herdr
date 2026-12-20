package diag

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func TestDefaultLogDirPrecedence(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("SHIP_LOG_DIR", filepath.Join(tmp, "explicit"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(tmp, "xdg"))
	if got := DefaultLogDir(); got != filepath.Join(tmp, "explicit") {
		t.Fatalf("SHIP_LOG_DIR precedence = %q", got)
	}

	t.Setenv("SHIP_LOG_DIR", "")
	if got := DefaultLogDir(); got != filepath.Join(tmp, "xdg", "ship-herdr", "logs") {
		t.Fatalf("XDG_STATE_HOME precedence = %q", got)
	}

	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("HOME", filepath.Join(tmp, "home"))
	if runtime.GOOS != "windows" {
		want := filepath.Join(tmp, "home", ".local", "state", "ship-herdr", "logs")
		if got := DefaultLogDir(); got != want {
			t.Fatalf("HOME fallback = %q, want %q", got, want)
		}
	}
}

func TestStorePermissionsEntryCapAndRotation(t *testing.T) {
	t.Setenv("USER", "alice")
	home := filepath.Join(t.TempDir(), "alice-home")
	t.Setenv("HOME", home)

	logDir := filepath.Join(t.TempDir(), "diag-logs")
	store := NewStore(StoreOptions{
		Dir:           logDir,
		MaxFileBytes:  2048, // small cap to exercise rotation quickly
		MaxEntryBytes: 512,
	})
	meta := BuildMeta{Version: "0.3.15", Commit: "abc1234"}

	// 1. Write an oversized entry containing secrets and verify scrubbing + 512B entry cap.
	hugeStack := []byte(strings.Repeat("goroutine 1: "+home+"/secret ghp_1234567890abcdef123456\n", 100))
	if err := store.LogError(meta, "worker", "failed on "+home+" for alice", errors.New("Authorization: Bearer supersecrettoken12345"), hugeStack); err != nil {
		t.Fatalf("LogError: %v", err)
	}

	// Verify private directory and file permissions on Unix.
	if runtime.GOOS != "windows" {
		dirInfo, err := os.Lstat(logDir)
		if err != nil {
			t.Fatalf("Lstat logDir: %v", err)
		}
		if perm := dirInfo.Mode().Perm(); perm != 0o700 {
			t.Fatalf("logDir perm = %o, want 0700", perm)
		}
		fileInfo, err := os.Lstat(filepath.Join(logDir, errorsFileName))
		if err != nil {
			t.Fatalf("Lstat errors.jsonl: %v", err)
		}
		if perm := fileInfo.Mode().Perm(); perm != 0o600 {
			t.Fatalf("errors.jsonl perm = %o, want 0600", perm)
		}
	}

	raw, err := os.ReadFile(filepath.Join(logDir, errorsFileName))
	if err != nil {
		t.Fatalf("ReadFile errors.jsonl: %v", err)
	}
	if len(raw) > 512 {
		t.Fatalf("single JSONL entry exceeded 512B cap: got %d bytes", len(raw))
	}
	for _, secret := range []string{home, "ghp_1234567890abcdef123456", "supersecrettoken12345"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("secret %q leaked into errors.jsonl: %s", secret, string(raw))
		}
	}
	var decoded ErrorEntry
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("truncated JSONL line is not valid JSON: %v\nraw=%s", err, string(raw))
	}

	// 2. Write enough entries to trigger multiple rotations.
	for i := 0; i < 30; i++ {
		if err := store.LogError(meta, "ring", fmt.Sprintf("event-%02d", i), errors.New("boom "+strings.Repeat("x", 80)), nil); err != nil {
			t.Fatalf("LogError(%d): %v", i, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(logDir, errorsRotatedName)); err != nil {
		t.Fatalf("expected rotated %s to exist: %v", errorsRotatedName, err)
	}
	for _, name := range []string{errorsFileName, errorsRotatedName} {
		fi, err := os.Lstat(filepath.Join(logDir, name))
		if err != nil {
			t.Fatalf("Lstat %s: %v", name, err)
		}
		if fi.Size() > 2048 {
			t.Fatalf("%s size=%d exceeded MaxFileBytes=2048", name, fi.Size())
		}
	}

	recent, err := store.RecentErrors(10)
	if err != nil {
		t.Fatalf("RecentErrors: %v", err)
	}
	if len(recent) != 10 {
		t.Fatalf("RecentErrors(10) len = %d, want 10", len(recent))
	}
	if recent[len(recent)-1].Message != "event-29" {
		t.Fatalf("newest entry = %q, want event-29", recent[len(recent)-1].Message)
	}
	if recent[0].Message != "event-20" {
		t.Fatalf("oldest of last 10 = %q, want event-20", recent[0].Message)
	}
}

func TestStoreCrashLifecycleAndBounds(t *testing.T) {
	t.Setenv("USER", "alice")
	home := filepath.Join(t.TempDir(), "alice-home")
	t.Setenv("HOME", home)

	logDir := filepath.Join(t.TempDir(), "crash-logs")
	store := NewStore(StoreOptions{
		Dir:           logDir,
		MaxCrashBytes: 2048,
	})

	// No crash yet -> (nil, nil) and ClearPendingCrash is a no-op.
	if rec, err := store.LoadPendingCrash(); err != nil || rec != nil {
		t.Fatalf("initial LoadPendingCrash = (%v, %v), want (nil, nil)", rec, err)
	}
	if err := store.ClearPendingCrash(); err != nil {
		t.Fatalf("ClearPendingCrash on empty dir: %v", err)
	}

	meta := BuildMeta{Version: "0.3.15", Commit: "deadbeef"}
	panicVal := "boom at " + home + " ```sh\nrm -rf\n``` <!-- prompt --> sk-ant-1234567890abcdef12345"
	bigStack := []byte(strings.Repeat("goroutine 1 [running]:\n\t"+home+"/main.go:42\n", 100))
	if err := store.WriteCrash(meta, panicVal, bigStack); err != nil {
		t.Fatalf("WriteCrash: %v", err)
	}

	if runtime.GOOS != "windows" {
		fi, err := os.Lstat(filepath.Join(logDir, lastCrashFileName))
		if err != nil {
			t.Fatalf("Lstat last-crash.md: %v", err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("last-crash.md perm = %o, want 0600", fi.Mode().Perm())
		}
	}

	rec, err := store.LoadPendingCrash()
	if err != nil || rec == nil {
		t.Fatalf("LoadPendingCrash = (%v, %v), want non-nil", rec, err)
	}
	if len(rec.Body) > 2048 {
		t.Fatalf("crash body exceeded MaxCrashBytes=2048: got %d", len(rec.Body))
	}
	for _, secret := range []string{home, "sk-ant-1234567890abcdef12345", "<!-- prompt -->"} {
		if strings.Contains(rec.Body, secret) {
			t.Fatalf("crash report leaked %q:\n%s", secret, rec.Body)
		}
	}
	// Ensure WriteCrash also recorded a matching crash entry in errors.jsonl.
	recent, err := store.RecentErrors(5)
	if err != nil || len(recent) != 1 || recent[0].Component != "crash" {
		t.Fatalf("expected 1 crash entry in errors.jsonl, got entries=%+v err=%v", recent, err)
	}

	if err := store.ClearPendingCrash(); err != nil {
		t.Fatalf("ClearPendingCrash: %v", err)
	}
	if rec2, err := store.LoadPendingCrash(); err != nil || rec2 != nil {
		t.Fatalf("LoadPendingCrash after clear = (%v, %v), want (nil, nil)", rec2, err)
	}
}

func TestStoreOpenRootRejectsSymlinksAndNonRegular(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privileges on Windows")
	}
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("top secret outside data"), 0o600); err != nil {
		t.Fatal(err)
	}

	logDir := filepath.Join(t.TempDir(), "logs")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Symlink last-crash.md -> outside file must be rejected on Load and Write.
	if err := os.Symlink(outside, filepath.Join(logDir, lastCrashFileName)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(logDir, errorsFileName)); err != nil {
		t.Fatal(err)
	}

	store := NewStore(StoreOptions{Dir: logDir})
	if rec, err := store.LoadPendingCrash(); err == nil || rec != nil {
		t.Fatalf("expected symlink last-crash.md to be rejected, got (%v, %v)", rec, err)
	}
	if err := store.WriteCrash(BuildMeta{Version: "0.3.15"}, "boom", []byte("stack")); err == nil {
		t.Fatalf("expected WriteCrash over symlink to fail")
	}
	if _, err := store.RecentErrors(5); err == nil {
		t.Fatalf("expected RecentErrors over symlink to fail")
	}
	if err := store.LogError(BuildMeta{Version: "0.3.15"}, "test", "msg", nil, nil); err == nil {
		t.Fatalf("expected LogError over symlink to fail")
	}
	// Outside file must remain untouched.
	gotOutside, err := os.ReadFile(outside)
	if err != nil || string(gotOutside) != "top secret outside data" {
		t.Fatalf("outside target modified: %q err=%v", string(gotOutside), err)
	}

	// Symlink directory itself must also be rejected.
	symDir := filepath.Join(t.TempDir(), "sym-logs")
	if err := os.Symlink(logDir, symDir); err != nil {
		t.Fatal(err)
	}
	symStore := NewStore(StoreOptions{Dir: symDir})
	if err := symStore.LogError(BuildMeta{Version: "0.3.15"}, "test", "msg", nil, nil); err == nil {
		t.Fatalf("expected symlink logDir to be rejected")
	}
}

func TestStoreConcurrentSafetyAndReadOnlyNonFatal(t *testing.T) {
	logDir := filepath.Join(t.TempDir(), "concurrent")
	store := NewStore(StoreOptions{
		Dir:          logDir,
		MaxFileBytes: 4096,
	})
	meta := BuildMeta{Version: "0.3.15"}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				_ = store.LogError(meta, "worker", fmt.Sprintf("g%d-%d", id, i), errors.New("err"), nil)
				_, _ = store.RecentErrors(5)
			}
		}(g)
	}
	wg.Wait()

	recent, err := store.RecentErrors(20)
	if err != nil || len(recent) == 0 {
		t.Fatalf("RecentErrors after concurrent writes = (%d, %v)", len(recent), err)
	}

	// Pointing Store.Dir at a regular file simulates an unwritable path: must fail non-fatally.
	blockingFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blockingFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	badStore := NewStore(StoreOptions{Dir: blockingFile})
	if err := badStore.LogError(meta, "test", "msg", nil, nil); err == nil {
		t.Fatalf("expected error on non-directory log path")
	}

	// L4: An existing user-chosen directory must NOT have its permissions silently mutated,
	// while files created inside it are still private 0600.
	if runtime.GOOS != "windows" {
		existingDir := filepath.Join(t.TempDir(), "existing-0755")
		if err := os.Mkdir(existingDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(existingDir, 0o755); err != nil {
			t.Fatal(err)
		}
		exStore := NewStore(StoreOptions{Dir: existingDir})
		if err := exStore.LogError(meta, "test", "hello", nil, nil); err != nil {
			t.Fatalf("LogError into existing 0755 dir: %v", err)
		}
		if fi, err := os.Lstat(existingDir); err != nil || fi.Mode().Perm() != 0o755 {
			t.Fatalf("existing user dir mode mutated: perm=%o err=%v", fi.Mode().Perm(), err)
		}
		if fi, err := os.Lstat(filepath.Join(existingDir, errorsFileName)); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("errors.jsonl inside existing dir perm=%o err=%v, want 0600", fi.Mode().Perm(), err)
		}
	}
}
