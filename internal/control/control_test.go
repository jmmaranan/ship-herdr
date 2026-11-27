package control

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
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
