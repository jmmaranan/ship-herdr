package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmmaranan/ship-herdr/internal/control"
	"github.com/jmmaranan/ship-herdr/internal/hc"
)

func TestCLISendLiveAndInboxSubcommands(t *testing.T) {
	if !IsSubcommand("send") {
		t.Fatalf("expected IsSubcommand(\"send\") == true")
	}

	// Use short /tmp dir to respect macOS 104-byte Unix socket path limit.
	dir, err := os.MkdirTemp("/tmp", "sh-snd-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sockPath := filepath.Join(dir, "ctrl.sock")

	var lastReq control.Request
	srv, err := control.Listen(sockPath, func(_ context.Context, req control.Request) control.Response {
		lastReq = req
		switch req.Command {
		case "agent.send":
			return control.Response{OK: true, Data: map[string]any{
				"delivered":   false,
				"queued":      true,
				"id":          "q7",
				"target":      "t85",
				"queue_len":   1,
				"hold_reason": "slash menu suspected",
			}}
		case "agent.inbox":
			switch req.Args["action"] {
			case "list":
				return control.Response{OK: true, Data: map[string]any{
					"total": 1,
					"items": []map[string]any{{
						"id":                 "q7",
						"target":             "t85",
						"sender":             "t7p",
						"text":               "hello captain",
						"hold_reason":        "slash menu suspected",
						"needs_manual_admit": true,
					}},
				}}
			case "deliver", "deliver_all":
				return control.Response{OK: true, Data: map[string]any{
					"delivered": true,
					"queued":    false,
					"target":    "t85",
					"turn":      9,
				}}
			case "discard":
				return control.Response{OK: true, Data: map[string]any{
					"discarded": true,
					"id":        req.Args["id"],
					"queue_len": 0,
				}}
			case "clear":
				return control.Response{OK: true, Data: map[string]any{
					"cleared":   2,
					"queue_len": 0,
				}}
			}
		}
		return control.Response{OK: false, Error: "unexpected command"}
	})
	if err != nil {
		t.Fatalf("control.Listen: %v", err)
	}
	defer srv.Close()

	ttyOpts := GlobalOptions{
		ControlSocket:  sockPath,
		CallerTerminal: "t7p",
		StdoutIsTTY:    true,
	}

	// 1. Live `ship send --force --immediate t85 "hello world"`
	var out, errBuf bytes.Buffer
	if code := Run(context.Background(), []string{"send", "--force", "--immediate", "t85", "hello world"}, ttyOpts, &out, &errBuf); code != 0 {
		t.Fatalf("ship send failed (%d): %s", code, errBuf.String())
	}
	if lastReq.Command != "agent.send" || lastReq.Args["terminal"] != "t85" || lastReq.Args["text"] != "hello world" ||
		lastReq.Args["caller"] != "t7p" || lastReq.Args["force"] != true || lastReq.Args["immediate"] != true {
		t.Fatalf("unexpected agent.send request: %+v", lastReq)
	}
	if !strings.Contains(out.String(), "queued q7 for t85") || !strings.Contains(out.String(), "slash menu suspected") {
		t.Fatalf("unexpected send output: %q", out.String())
	}

	// 2. `ship send --list t85`
	out.Reset()
	if code := Run(context.Background(), []string{"send", "--list", "t85"}, ttyOpts, &out, &errBuf); code != 0 {
		t.Fatalf("ship send --list failed (%d): %s", code, errBuf.String())
	}
	if lastReq.Command != "agent.inbox" || lastReq.Args["action"] != "list" || lastReq.Args["terminal"] != "t85" {
		t.Fatalf("unexpected list request: %+v", lastReq)
	}
	if !strings.Contains(out.String(), "q7") || !strings.Contains(out.String(), "[manual admit]") {
		t.Fatalf("unexpected list output: %q", out.String())
	}

	// 3. `ship send --admit t85 --all`
	out.Reset()
	if code := Run(context.Background(), []string{"send", "--admit", "t85", "--all"}, ttyOpts, &out, &errBuf); code != 0 {
		t.Fatalf("ship send --admit --all failed (%d): %s", code, errBuf.String())
	}
	if lastReq.Command != "agent.inbox" || lastReq.Args["action"] != "deliver_all" || lastReq.Args["terminal"] != "t85" {
		t.Fatalf("unexpected deliver_all request: %+v", lastReq)
	}

	// 4. `ship send --discard q7 t85` and `ship send --discard --all t85`
	out.Reset()
	if code := Run(context.Background(), []string{"send", "--discard", "q7", "t85"}, ttyOpts, &out, &errBuf); code != 0 {
		t.Fatalf("ship send --discard failed (%d): %s", code, errBuf.String())
	}
	if lastReq.Command != "agent.inbox" || lastReq.Args["action"] != "discard" || lastReq.Args["id"] != "q7" || lastReq.Args["terminal"] != "t85" {
		t.Fatalf("unexpected discard request: %+v", lastReq)
	}
	out.Reset()
	if code := Run(context.Background(), []string{"send", "--discard", "--all", "t85"}, ttyOpts, &out, &errBuf); code != 0 {
		t.Fatalf("ship send --discard --all failed (%d): %s", code, errBuf.String())
	}
	if lastReq.Command != "agent.inbox" || lastReq.Args["action"] != "clear" || lastReq.Args["terminal"] != "t85" {
		t.Fatalf("unexpected clear request: %+v", lastReq)
	}

	// 5. L2 regression: message text starting with '-' (bullet lists, separators, or after '--') is accepted.
	dashCases := []struct {
		args []string
		want string
	}{
		{[]string{"send", "t85", "- fixed the nil check"}, "- fixed the nil check"},
		{[]string{"send", "t85", "--- r2 notes ---"}, "--- r2 notes ---"},
		{[]string{"send", "t85", "--", "--force"}, "--force"},
	}
	for _, dc := range dashCases {
		out.Reset()
		errBuf.Reset()
		if code := Run(context.Background(), dc.args, ttyOpts, &out, &errBuf); code != 0 {
			t.Fatalf("ship %v: got exit %d, want 0 (stderr=%q)", dc.args, code, errBuf.String())
		}
		if lastReq.Command != "agent.send" || lastReq.Args["terminal"] != "t85" || lastReq.Args["text"] != dc.want {
			t.Fatalf("ship %v: unexpected request %+v (want text=%q)", dc.args, lastReq, dc.want)
		}
	}

	// 6. Invalid flag combinations exit 2 without dialing.
	badCases := [][]string{
		{"send"},
		{"send", "t85"},
		{"send", "--list", "--admit", "t85"},
		{"send", "--bogus", "t85", "hi"},
		{"send", "--discard", "t85"},
	}
	for _, bc := range badCases {
		out.Reset()
		errBuf.Reset()
		if code := Run(context.Background(), bc, ttyOpts, &out, &errBuf); code != 2 {
			t.Errorf("ship %v: got exit %d, want 2 (stderr=%q)", bc, code, errBuf.String())
		}
	}
}

func TestCLISendHeadlessFallbackStartedFalseExitsNonZero(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "sh-hsnd-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	missingSock := filepath.Join(dir, "missing.sock")

	// Case 1: Headless Started == false must exit non-zero with clear warning & JSON payload.
	startedFalse := false
	var gotParams hc.SendParams
	opts := GlobalOptions{
		ControlSocket:  missingSock,
		CallerTerminal: "t7p",
		JSON:           true,
		HeadlessSendFn: func(_ context.Context, params hc.SendParams) (hc.SendResult, error) {
			gotParams = params
			return hc.SendResult{Turn: 12, Started: &startedFalse}, nil
		},
	}
	var out, errBuf bytes.Buffer
	code := Run(context.Background(), []string{"send", "t85", "check this"}, opts, &out, &errBuf)
	if code != 1 {
		t.Fatalf("expected headless Started==false to exit 1, got %d (stdout=%q stderr=%q)", code, out.String(), errBuf.String())
	}
	if gotParams.Terminal != "t85" || gotParams.Text != "check this" || gotParams.Caller != "t7p" {
		t.Fatalf("unexpected headless SendParams: %+v", gotParams)
	}
	if !strings.Contains(errBuf.String(), "did not start working") {
		t.Fatalf("expected clear warning on stderr, got %q", errBuf.String())
	}
	var parsed map[string]any
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		t.Fatalf("expected valid JSON stdout, got %q (%v)", out.String(), err)
	}
	if parsed["started"] != false || parsed["delivered"] != false || parsed["headless"] != true {
		t.Fatalf("unexpected JSON payload for headless Started==false: %+v", parsed)
	}

	// Case 2: Headless Started == true exits 0.
	startedTrue := true
	opts.JSON = false
	opts.StdoutIsTTY = true
	opts.HeadlessSendFn = func(_ context.Context, _ hc.SendParams) (hc.SendResult, error) {
		return hc.SendResult{Turn: 13, Started: &startedTrue}, nil
	}
	out.Reset()
	errBuf.Reset()
	if code := Run(context.Background(), []string{"send", "t85", "ping"}, opts, &out, &errBuf); code != 0 {
		t.Fatalf("expected headless Started==true to exit 0, got %d (stderr=%q)", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "delivered to t85 (headless, turn 13)") {
		t.Fatalf("unexpected headless success output: %q", out.String())
	}
}
