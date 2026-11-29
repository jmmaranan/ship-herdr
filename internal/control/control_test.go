package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSocketPathDerivationAndOverride(t *testing.T) {
	t.Setenv("SHIP_CONTROL_SOCKET", "")
	t.Setenv("HC_SESSION", "")
	t.Setenv("XDG_RUNTIME_DIR", "/tmp/sh-rt")

	if got := SocketPath("", "", "/tmp/custom.sock"); got != "/tmp/custom.sock" {
		t.Fatalf("explicit override = %q", got)
	}
	if got := SocketPath("work", "", ""); got != "/tmp/sh-rt/ship-herdr/control-work.sock" {
		t.Fatalf("named session = %q", got)
	}
	if got := SocketPath("", "", ""); got != "/tmp/sh-rt/ship-herdr/control-default.sock" {
		t.Fatalf("default session = %q", got)
	}

	sockDerived := SocketPath("", "/tmp/test-123/s.sock", "")
	if !strings.Contains(sockDerived, "control-sock-") || strings.Contains(sockDerived, "control-default") {
		t.Fatalf("expected hashed hc-socket derivation, got %q", sockDerived)
	}

	// Very long XDG_RUNTIME_DIR must fall back to short /tmp path under sun_path limit.
	t.Setenv("XDG_RUNTIME_DIR", "/tmp/"+strings.Repeat("a", 120))
	short := SocketPath("demo", "", "")
	if len(short) > 96 {
		t.Fatalf("socket path too long (%d bytes): %q", len(short), short)
	}
}

func TestParseDoArgsFlagsAndJSON(t *testing.T) {
	args, err := ParseDoArgs([]string{"--name", "api", "--focus", "false", "--index", "2", "--argv", `["claude"]`})
	if err != nil {
		t.Fatalf("ParseDoArgs flags: %v", err)
	}
	if args["name"] != "api" || args["focus"] != false || args["index"] != float64(2) {
		t.Fatalf("unexpected parsed flags: %#v", args)
	}
	arr, ok := args["argv"].([]any)
	if !ok || len(arr) != 1 || arr[0] != "claude" {
		t.Fatalf("unexpected argv parse: %#v", args["argv"])
	}

	eqArgs, err := ParseDoArgs([]string{"--direction=right", "--focus=true"})
	if err != nil || eqArgs["direction"] != "right" || eqArgs["focus"] != true {
		t.Fatalf("ParseDoArgs --k=v failed: %#v err=%v", eqArgs, err)
	}

	jsonArgs, err := ParseDoArgs([]string{`{"direction":"down","pane":"p4"}`})
	if err != nil || jsonArgs["direction"] != "down" || jsonArgs["pane"] != "p4" {
		t.Fatalf("ParseDoArgs JSON failed: %#v err=%v", jsonArgs, err)
	}

	if _, err := ParseDoArgs([]string{"badflag"}); err == nil {
		t.Fatalf("expected error on non--- flag")
	}
	if _, err := ParseDoArgs([]string{"--name"}); err == nil {
		t.Fatalf("expected error on missing value")
	}
}

func TestServerRoundTripStaleRecoveryAndLiveGuard(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "sh-ctrl-")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "c.sock")

	// Seed a stale file at sock to verify stale socket replacement.
	if err := os.WriteFile(sock, []byte("stale"), 0o600); err != nil {
		t.Fatalf("seed stale file: %v", err)
	}

	srv, err := Listen(sock, func(_ context.Context, req Request) Response {
		if req.Op == "ping" {
			return Response{OK: true, Data: PingResult{PID: 42, Session: "s1", HasTerminal: req.CallerTerminal == "t7"}}
		}
		return Response{OK: false, Error: "unknown op"}
	})
	if err != nil {
		t.Fatalf("Listen failed: %v", err)
	}

	// Second Listen on same path must return ErrAlreadyServing without disrupting first server.
	if _, err := Listen(sock, func(_ context.Context, _ Request) Response { return Response{OK: true} }); !errors.Is(err, ErrAlreadyServing) {
		t.Fatalf("expected ErrAlreadyServing, got %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	rep, err := Send(ctx, sock, Request{Op: "ping", CallerTerminal: "t7"})
	if err != nil || !rep.OK {
		t.Fatalf("Send ping failed: rep=%+v err=%v", rep, err)
	}
	var pr PingResult
	if err := json.Unmarshal(rep.Data, &pr); err != nil || pr.PID != 42 || !pr.HasTerminal {
		t.Fatalf("unexpected ping data: %s (err=%v)", string(rep.Data), err)
	}

	if err := srv.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(sock); !os.IsNotExist(err) {
		t.Fatalf("expected socket file to be removed on Close")
	}
}

func TestServerOwnershipLockPermissionsIdleConnAndInodeGuard(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "sh-ctrl-lock-")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sockDir := filepath.Join(dir, "sub")
	sock := filepath.Join(sockDir, "c.sock")

	// 1. Concurrent Listen race: exactly one winner, all others get ErrAlreadyServing.
	const racers = 8
	var wg sync.WaitGroup
	winners := make(chan *Server, racers)
	errs := make(chan error, racers)
	start := make(chan struct{})
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			srv, err := Listen(sock, func(_ context.Context, _ Request) Response {
				return Response{OK: true}
			})
			if err != nil {
				errs <- err
				return
			}
			winners <- srv
		}()
	}
	close(start)
	wg.Wait()
	close(winners)
	close(errs)

	var srv *Server
	winCount := 0
	for w := range winners {
		winCount++
		srv = w
	}
	if winCount != 1 || srv == nil {
		t.Fatalf("expected exactly 1 Listen winner, got %d", winCount)
	}
	for e := range errs {
		if !errors.Is(e, ErrAlreadyServing) {
			t.Fatalf("expected ErrAlreadyServing for losing racers, got %v", e)
		}
	}

	// 2. Verify private directory (0700) and socket (0600) permissions.
	if fi, err := os.Lstat(sockDir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("socket dir perm = %v (err=%v), want 0700", fi.Mode().Perm(), err)
	}
	if fi, err := os.Lstat(sock); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket perm = %v (err=%v), want 0600", fi.Mode().Perm(), err)
	}

	// 3. Idle connected client must not stall Server.Close() for the 5s read deadline.
	idleConn, err := net.DialTimeout("unix", sock, time.Second)
	if err != nil {
		t.Fatalf("dial idle conn: %v", err)
	}
	defer idleConn.Close()
	time.Sleep(30 * time.Millisecond)

	closeStart := time.Now()
	if err := srv.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if elapsed := time.Since(closeStart); elapsed > 750*time.Millisecond {
		t.Fatalf("Server.Close with idle client took %v, want < 750ms", elapsed)
	}

	// 4. Inode guard: Close must not remove a replacement file with a different inode.
	srv2, err := Listen(sock, func(_ context.Context, _ Request) Response { return Response{OK: true} })
	if err != nil {
		t.Fatalf("re-Listen after Close failed: %v", err)
	}
	if err := os.Remove(sock); err != nil {
		t.Fatalf("remove sock: %v", err)
	}
	if err := os.WriteFile(sock, []byte("replacement"), 0o600); err != nil {
		t.Fatalf("write replacement: %v", err)
	}
	if err := srv2.Close(); err != nil {
		t.Fatalf("srv2.Close: %v", err)
	}
	got, err := os.ReadFile(sock)
	if err != nil || string(got) != "replacement" {
		t.Fatalf("expected inode guard to preserve replacement file, got %q err=%v", string(got), err)
	}

	// 5. Long XDG_RUNTIME_DIR fallback uses UID-scoped private directory.
	t.Setenv("SHIP_CONTROL_SOCKET", "")
	t.Setenv("HC_SESSION", "")
	t.Setenv("XDG_RUNTIME_DIR", "/tmp/"+strings.Repeat("x", 120))
	fallback := SocketPath("demo", "", "")
	if len(fallback) > 96 {
		t.Fatalf("fallback socket path too long (%d): %q", len(fallback), fallback)
	}
	wantDirSuffix := fmt.Sprintf("sh-%d", os.Getuid())
	if filepath.Base(filepath.Dir(fallback)) != wantDirSuffix {
		t.Fatalf("fallback socket %q should sit inside private %q dir", fallback, wantDirSuffix)
	}

	// 6. Sticky shared directory (e.g. --control-socket /tmp/custom.sock) must NOT be chmodded to 0700.
	stickyDir := filepath.Join(dir, "sticky")
	if err := os.Mkdir(stickyDir, 0o777); err != nil {
		t.Fatalf("mkdir sticky: %v", err)
	}
	if err := os.Chmod(stickyDir, os.ModeSticky|0o777); err != nil {
		t.Fatalf("chmod sticky: %v", err)
	}
	stickySock := filepath.Join(stickyDir, "custom.sock")
	srvSticky, err := Listen(stickySock, func(_ context.Context, _ Request) Response { return Response{OK: true} })
	if err != nil {
		t.Fatalf("Listen in sticky dir failed: %v", err)
	}
	defer srvSticky.Close()
	if fi, err := os.Lstat(stickyDir); err != nil || fi.Mode()&os.ModeSticky == 0 {
		t.Fatalf("sticky bit stripped on shared dir: mode=%v err=%v", fi.Mode(), err)
	}
	if fi, err := os.Lstat(stickySock); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket inside sticky dir perm = %v (err=%v), want 0600", fi.Mode().Perm(), err)
	}
}

func TestListenNearSunPathLimitFallsBackToDirectBind(t *testing.T) {
	base, err := os.MkdirTemp("/tmp", "sh-ctrl-")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	// Construct a directory so len(dir/.s12345678) > 103 while len(dir/qa.sock) <= 103 (portable Linux+macOS).
	padLen := 94 - len(base) - 1
	if padLen < 1 {
		t.Skipf("TempDir already long (%d bytes)", len(base))
	}
	longDir := filepath.Join(base, strings.Repeat("a", padLen))
	sock := filepath.Join(longDir, "qa.sock")
	srv, err := Listen(sock, func(_ context.Context, _ Request) Response { return Response{OK: true} })
	if err != nil {
		t.Fatalf("Listen near sun_path limit (%d bytes) failed: %v", len(sock), err)
	}
	defer srv.Close()
	if _, err := os.Lstat(sock); err != nil {
		t.Fatalf("expected socket at %s: %v", sock, err)
	}
}
