package hc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFrameEncodeDecode(t *testing.T) {
	payload := []byte("hello world")
	raw := EncodeFrame(42, FrameData, payload)
	f, err := ReadFrame(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if f.Channel != 42 || f.Kind != FrameData || string(f.Payload) != "hello world" {
		t.Fatalf("unexpected frame: %+v", f)
	}

	rp := EncodeResizePayload(132, 43)
	c, r, err := DecodeResizePayload(rp)
	if err != nil || c != 132 || r != 43 {
		t.Fatalf("resize round-trip failed: %d x %d err=%v", c, r, err)
	}
}

// TestLiveHerdrCoreIntegration spins up a completely isolated hc daemon in a scratch
// session/XDG directory, exercises framed RPC, terminal.run, terminal.attach, events.subscribe
// (including OSC 7501 status), and doc.set/doc.get, then stops the scratch daemon cleanly.
func TestLiveHerdrCoreIntegration(t *testing.T) {
	hcPath, err := exec.LookPath("hc")
	if err != nil {
		t.Skip("hc binary not on PATH; skipping live integration test")
	}

	// Keep socket path short (Unix socket path length limit).
	tmpDir, err := os.MkdirTemp("/tmp", "sh-hc-")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmpDir) })

	session := fmt.Sprintf("sh%d", os.Getpid())
	sockPath := filepath.Join(tmpDir, "s.sock")
	env := []string{
		"HC_SESSION=" + session,
		"HC_SOCKET=" + sockPath,
		"XDG_STATE_HOME=" + filepath.Join(tmpDir, "state"),
		"XDG_CONFIG_HOME=" + filepath.Join(tmpDir, "config"),
		"XDG_RUNTIME_DIR=" + filepath.Join(tmpDir, "run"),
	}
	for _, d := range []string{"state", "config", "run"} {
		_ = os.MkdirAll(filepath.Join(tmpDir, d), 0o700)
	}

	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(stopCtx, hcPath, "server", "stop")
		cmd.Env = append(os.Environ(), env...)
		_ = cmd.Run()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	client, err := Connect(ctx, ConnectOptions{
		Session:  session,
		HCBinary: hcPath,
		ExtraEnv: env,
	})
	if err != nil {
		t.Fatalf("hc.Connect failed: %v", err)
	}
	defer client.Close()

	if !client.Hello().Framed || client.Hello().Generation != 1 {
		t.Fatalf("unexpected hello: %+v", client.Hello())
	}

	// 1. Subscribe to events.
	sub, err := client.Subscribe(ctx, SubscribeParams{})
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Close()

	// 2. Test doc.get / doc.set + optimistic concurrency.
	dg, err := client.DocGet(ctx, "ship-herdr", "")
	if err != nil {
		t.Fatalf("DocGet initial: %v", err)
	}
	v1, err := client.DocSet(ctx, "ship-herdr", map[string]any{"hello": "ship"}, dg.Version, "")
	if err != nil || v1 <= dg.Version {
		t.Fatalf("DocSet: ver=%d err=%v", v1, err)
	}
	dg2, err := client.DocGet(ctx, "ship-herdr", "")
	if err != nil || dg2.Version != v1 || !strings.Contains(string(dg2.Value), "ship") {
		t.Fatalf("DocGet after set: %+v err=%v", dg2, err)
	}

	// 3. Start a real shell terminal, emit an OSC 7501 status and marker output, and verify attach + events.
	term, err := client.RunTerminal(ctx, RunParams{
		Argv: []string{"/bin/sh"},
		Cwd:  tmpDir,
		Size: &InitialSize{Cols: 80, Rows: 24},
	})
	if err != nil {
		t.Fatalf("RunTerminal: %v", err)
	}

	stream, err := client.Attach(ctx, AttachParams{
		Terminal: term.Address,
		Cols:     80,
		Rows:     24,
		History:  100,
	})
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	defer stream.Close()

	if err := stream.SendInput([]byte("printf '\\033]7501;state=working:message=building\\033\\\\SHIP_MARKER_OK\\n'\n")); err != nil {
		t.Fatalf("SendInput: %v", err)
	}

	// Wait for SHIP_MARKER_OK in attach stream.
	var gotOutput bytes.Buffer
	deadline := time.After(6 * time.Second)
	foundOutput := false
	for !foundOutput {
		select {
		case ev, ok := <-stream.Events():
			if !ok {
				t.Fatalf("attach stream closed early; output=%q", gotOutput.String())
			}
			if ev.Kind == FrameData {
				gotOutput.Write(ev.Data)
				_ = stream.SendCredit(uint32(len(ev.Data)))
				if strings.Contains(gotOutput.String(), "SHIP_MARKER_OK") {
					foundOutput = true
				}
			}
		case <-deadline:
			t.Fatalf("timed out waiting for SHIP_MARKER_OK; got %q", gotOutput.String())
		}
	}

	// Wait for OSC 7501 status event on events.subscribe.
	foundStatus := false
	statusDeadline := time.After(5 * time.Second)
	for !foundStatus {
		select {
		case notif, ok := <-sub.Events():
			if !ok {
				t.Fatalf("event stream closed early")
			}
			if notif.Method == "event" && notif.Type == "status" && notif.Terminal == term.Address {
				var d struct {
					Status *Status `json:"status"`
				}
				if err := json.Unmarshal(notif.Data, &d); err == nil && d.Status != nil && d.Status.State == "working" {
					foundStatus = true
				}
			}
		case <-statusDeadline:
			t.Fatalf("timed out waiting for OSC 7501 status event")
		}
	}

	// Kill terminal cleanly.
	if err := client.KillTerminal(ctx, term.Address); err != nil {
		t.Fatalf("KillTerminal: %v", err)
	}
}
