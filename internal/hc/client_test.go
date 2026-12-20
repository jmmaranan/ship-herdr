package hc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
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

func TestWriteFrameRejectsOversizedPayload(t *testing.T) {
	oversized := bytes.Repeat([]byte("x"), MaxPayload+1)

	// 1. Direct writeFrame boundary: MaxPayload+1 fails with 0 bytes written; exact MaxPayload succeeds.
	var wireBuf bytes.Buffer
	rawClient := &Client{
		w:       &wireBuf,
		pending: make(map[uint64]chan rpcResponse),
		done:    make(chan struct{}),
	}
	if err := rawClient.writeFrame(7, FrameData, oversized); err == nil || !strings.Contains(err.Error(), "exceeds max") {
		t.Fatalf("writeFrame(MaxPayload+1) = %v, want exceeds max error", err)
	}
	if wireBuf.Len() != 0 {
		t.Fatalf("writeFrame(MaxPayload+1) wrote %d bytes, want 0", wireBuf.Len())
	}
	if err := rawClient.writeFrame(7, FrameData, oversized[:MaxPayload]); err != nil {
		t.Fatalf("writeFrame(MaxPayload) unexpected error: %v", err)
	}
	gotFrame, err := ReadFrame(&wireBuf)
	if err != nil {
		t.Fatalf("ReadFrame(MaxPayload): %v", err)
	}
	if gotFrame.Channel != 7 || gotFrame.Kind != FrameData || len(gotFrame.Payload) != MaxPayload {
		t.Fatalf("unexpected decoded boundary frame: ch=%d kind=%d len=%d", gotFrame.Channel, gotFrame.Kind, len(gotFrame.Payload))
	}

	// 2. Call and Stream.SendInput reject oversized payloads without writing to the pipe,
	//    clean up c.pending, and leave the connection healthy for subsequent RPCs.
	c := newPipeClient(t, func(conn net.Conn) {
		for {
			f, err := ReadFrame(conn)
			if err != nil {
				return
			}
			var req struct {
				ID     uint64 `json:"id"`
				Method string `json:"method"`
			}
			_ = json.Unmarshal(f.Payload, &req)
			reply, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"echo": req.Method},
			})
			if _, err := conn.Write(EncodeFrame(0, FrameData, reply)); err != nil {
				return
			}
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Marshaled JSON-RPC request exceeds MaxPayload due to the envelope around a MaxPayload string.
	err = c.Call(ctx, "doc.set", map[string]string{"blob": string(oversized[:MaxPayload])}, nil)
	if err == nil || !strings.Contains(err.Error(), "exceeds max") {
		t.Fatalf("Call(oversized) = %v, want exceeds max error", err)
	}
	c.pendingMu.Lock()
	pendingCount := len(c.pending)
	c.pendingMu.Unlock()
	if pendingCount != 0 {
		t.Fatalf("Call(oversized) leaked %d pending RPC entries, want 0", pendingCount)
	}

	// Stream.SendInput also routes through writeFrame and fails fast on oversized data.
	st := &Stream{client: c, Channel: 5}
	if err := st.SendInput(oversized); err == nil || !strings.Contains(err.Error(), "exceeds max") {
		t.Fatalf("Stream.SendInput(oversized) = %v, want exceeds max error", err)
	}

	// Follow-up normal RPC succeeds cleanly, confirming no corrupt bytes hit the wire.
	var out struct {
		Echo string `json:"echo"`
	}
	if err := c.Call(ctx, "ping", nil, &out); err != nil {
		t.Fatalf("follow-up Call after oversized rejection failed: %v", err)
	}
	if out.Echo != "ping" {
		t.Fatalf("follow-up Call echo = %q, want %q", out.Echo, "ping")
	}
}

func TestCallPrefersBufferedReplyOverImmediateClose(t *testing.T) {
	// Reproduce the teardown race where the server writes a valid JSON-RPC reply
	// and immediately closes the connection back-to-back, making both respCh and
	// c.done ready in Client.Call's select (Fixes #39).
	for i := 0; i < 200; i++ {
		c := newPipeClient(t, func(conn net.Conn) {
			f, err := ReadFrame(conn)
			if err != nil {
				return
			}
			var req struct {
				ID uint64 `json:"id"`
			}
			_ = json.Unmarshal(f.Payload, &req)
			reply, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"iter": i},
			})
			_, _ = conn.Write(EncodeFrame(0, FrameData, reply))
			// Return immediately so newPipeClient's deferred serverConn.Close() fires right after reply.
		})

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		var out struct {
			Iter int `json:"iter"`
		}
		err := c.Call(ctx, "ping", nil, &out)
		cancel()
		if err != nil {
			t.Fatalf("iter %d: Call returned %v instead of buffered reply", i, err)
		}
		if out.Iter != i {
			t.Fatalf("iter %d: Call result iter = %d, want %d", i, out.Iter, i)
		}
		_ = c.Close()
	}
}

func newPipeClient(t *testing.T, serverFn func(conn net.Conn)) *Client {
	t.Helper()
	clientConn, serverConn := net.Pipe()
	t.Cleanup(func() {
		_ = clientConn.Close()
		_ = serverConn.Close()
	})

	go func() {
		defer serverConn.Close()
		br := bufio.NewReader(serverConn)
		if _, err := br.ReadBytes('\n'); err != nil {
			return
		}
		helloReply := `{"jsonrpc":"2.0","id":0,"result":{"generation":1,"framed":true,"version":"test","features":["resize_notifications","automatic_input"]}}` + "\n"
		if _, err := serverConn.Write([]byte(helloReply)); err != nil {
			return
		}
		serverFn(serverConn)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, err := NewClient(ctx, clientConn, clientConn, clientConn.Close)
	if err != nil {
		t.Fatalf("NewClient handshake: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestClientCallReturnsErrorOnMidRPCDrop(t *testing.T) {
	for iter := 0; iter < 20; iter++ {
		c := newPipeClient(t, func(conn net.Conn) {
			// Read the RPC request frame, then drop the connection immediately.
			_, _ = ReadFrame(conn)
			_ = conn.Close()
		})
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		var res ServerStatusResult
		err := c.Call(ctx, "server.status", nil, &res)
		cancel()
		if err == nil {
			t.Fatalf("iter %d: expected non-nil error when peer drops connection mid-RPC", iter)
		}
	}
}

func TestClientAttachManyEarlyFramesNoDeadlock(t *testing.T) {
	const totalFrames = 350
	c := newPipeClient(t, func(conn net.Conn) {
		reqFrame, err := ReadFrame(conn)
		if err != nil {
			return
		}
		var req struct {
			ID uint64 `json:"id"`
		}
		if err := json.Unmarshal(reqFrame.Payload, &req); err != nil {
			return
		}
		// Flood >256 frames on channel 7 BEFORE replying to terminal.attach on channel 0.
		for i := 0; i < totalFrames; i++ {
			payload := []byte(fmt.Sprintf("frame-%03d", i))
			if _, err := conn.Write(EncodeFrame(7, FrameData, payload)); err != nil {
				return
			}
		}
		replyPayload, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result": map[string]any{
				"channel": 7,
				"terminal": map[string]any{
					"address": "t7",
					"running": true,
				},
			},
		})
		if _, err := conn.Write(EncodeFrame(0, FrameData, replyPayload)); err != nil {
			return
		}
		_, _ = conn.Write(EncodeFrame(7, FrameClose, []byte(`{"reason":"exited"}`)))
		// Keep pipe open until client closes so EOF doesn't race FrameClose delivery.
		_, _ = ReadFrame(conn)
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	stream, err := c.Attach(ctx, AttachParams{Terminal: "t7", Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	defer stream.Close()

	gotData := 0
	gotClose := false
	for ev := range stream.Events() {
		switch ev.Kind {
		case FrameData:
			want := fmt.Sprintf("frame-%03d", gotData)
			if string(ev.Data) != want {
				t.Fatalf("frame %d = %q, want %q", gotData, string(ev.Data), want)
			}
			gotData++
		case FrameClose:
			gotClose = true
		}
	}
	if gotData != totalFrames || !gotClose {
		t.Fatalf("got %d data frames (want %d), gotClose=%v", gotData, totalFrames, gotClose)
	}
	select {
	case <-stream.Done():
	case <-time.After(time.Second):
		t.Fatalf("expected stream.Done() to close after FrameClose")
	}
}

func TestClientSlowStreamConsumerDoesNotBlockRPC(t *testing.T) {
	const floodFrames = 400
	floodDone := make(chan struct{})
	c := newPipeClient(t, func(conn net.Conn) {
		// 1. Handle terminal.attach
		reqFrame, err := ReadFrame(conn)
		if err != nil {
			return
		}
		var attachReq struct {
			ID uint64 `json:"id"`
		}
		_ = json.Unmarshal(reqFrame.Payload, &attachReq)
		replyPayload, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      attachReq.ID,
			"result":  map[string]any{"channel": 9, "terminal": map[string]any{"address": "t9", "running": true}},
		})
		_, _ = conn.Write(EncodeFrame(0, FrameData, replyPayload))

		// 2. Flood >256 frames on channel 9 while client never drains stream.Events().
		for i := 0; i < floodFrames; i++ {
			if _, err := conn.Write(EncodeFrame(9, FrameData, []byte("x"))); err != nil {
				return
			}
		}
		close(floodDone)

		// 3. Handle subsequent channel 0 RPC (server.status) while stream 9 is still unread.
		for {
			f, err := ReadFrame(conn)
			if err != nil {
				return
			}
			if f.Channel != 0 {
				continue
			}
			var statusReq struct {
				ID uint64 `json:"id"`
			}
			_ = json.Unmarshal(f.Payload, &statusReq)
			statusReply, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      statusReq.ID,
				"result":  map[string]any{"version": "0.9.9"},
			})
			_, _ = conn.Write(EncodeFrame(0, FrameData, statusReply))
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	stream, err := c.Attach(ctx, AttachParams{Terminal: "t9", Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	<-floodDone

	// Do NOT read stream.Events(); channel 0 RPC must still succeed immediately.
	st, err := c.ServerStatus(ctx)
	if err != nil || st.Version != "0.9.9" {
		t.Fatalf("ServerStatus blocked or failed while stream unread: st=%+v err=%v", st, err)
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("stream.Close: %v", err)
	}
}

func TestClientStreamCloseAfterRemoteFrameCloseOnUnreadBuffer(t *testing.T) {
	const floodFrames = 350
	remoteClosed := make(chan struct{})
	c := newPipeClient(t, func(conn net.Conn) {
		reqFrame, err := ReadFrame(conn)
		if err != nil {
			return
		}
		var attachReq struct {
			ID uint64 `json:"id"`
		}
		_ = json.Unmarshal(reqFrame.Payload, &attachReq)
		replyPayload, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      attachReq.ID,
			"result":  map[string]any{"channel": 11, "terminal": map[string]any{"address": "t11", "running": true}},
		})
		_, _ = conn.Write(EncodeFrame(0, FrameData, replyPayload))

		// Flood >256 frames followed by remote FrameClose while consumer never reads Events().
		for i := 0; i < floodFrames; i++ {
			if _, err := conn.Write(EncodeFrame(11, FrameData, []byte("payload"))); err != nil {
				return
			}
		}
		_, _ = conn.Write(EncodeFrame(11, FrameClose, []byte(`{"reason":"exited"}`)))
		close(remoteClosed)

		// Keep client connection open so pumpLoop is NOT unblocked by client disconnect.
		_, _ = ReadFrame(conn)
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	stream, err := c.Attach(ctx, AttachParams{Terminal: "t11", Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	<-remoteClosed
	// Give readLoop time to process remote FrameClose and set s.closed=true.
	time.Sleep(30 * time.Millisecond)

	// Consumer never reads stream.Events(); calling Close() must still unblock pumpLoop immediately.
	if err := stream.Close(); err != nil {
		t.Fatalf("stream.Close: %v", err)
	}
	select {
	case <-stream.Done():
	case <-time.After(500 * time.Millisecond):
		t.Fatalf("stream.Done() did not close after local Close() on remote-closed unread stream")
	}

	closedCh := make(chan struct{})
	go func() {
		for range stream.Events() {
		}
		close(closedCh)
	}()
	select {
	case <-closedCh:
	case <-time.After(500 * time.Millisecond):
		t.Fatalf("stream.Events() did not close (pumpLoop leaked)")
	}
}

func TestClientClosedChannelDropsTrailingFramesNoEarlyLeak(t *testing.T) {
	trailSent := make(chan struct{})
	c := newPipeClient(t, func(conn net.Conn) {
		reqFrame, err := ReadFrame(conn)
		if err != nil {
			return
		}
		var attachReq struct {
			ID uint64 `json:"id"`
		}
		_ = json.Unmarshal(reqFrame.Payload, &attachReq)
		replyPayload, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      attachReq.ID,
			"result":  map[string]any{"channel": 13, "terminal": map[string]any{"address": "t13", "running": true}},
		})
		_, _ = conn.Write(EncodeFrame(0, FrameData, replyPayload))

		// Wait for client's FrameClose on channel 13.
		for {
			f, err := ReadFrame(conn)
			if err != nil {
				return
			}
			if f.Channel == 13 && f.Kind == FrameClose {
				break
			}
		}

		// Send trailing data frames after client closed, followed by peer FrameClose.
		for i := 0; i < 20; i++ {
			_, _ = conn.Write(EncodeFrame(13, FrameData, []byte("trailing")))
		}
		_, _ = conn.Write(EncodeFrame(13, FrameClose, nil))
		close(trailSent)

		// Serve one follow-up RPC so we know readLoop processed all trailing frames.
		for {
			f, err := ReadFrame(conn)
			if err != nil {
				return
			}
			if f.Channel != 0 {
				continue
			}
			var statusReq struct {
				ID uint64 `json:"id"`
			}
			_ = json.Unmarshal(f.Payload, &statusReq)
			statusReply, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      statusReq.ID,
				"result":  map[string]any{"version": "ok"},
			})
			_, _ = conn.Write(EncodeFrame(0, FrameData, statusReply))
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	stream, err := c.Attach(ctx, AttachParams{Terminal: "t13", Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("stream.Close: %v", err)
	}
	<-trailSent

	// Synchronize with readLoop via a channel 0 RPC.
	if st, err := c.ServerStatus(ctx); err != nil || st.Version != "ok" {
		t.Fatalf("ServerStatus: st=%+v err=%v", st, err)
	}

	c.streamsMu.Lock()
	earlyLen := len(c.earlyFrames[13])
	_, stillClosedMark := c.closedCh[13]
	c.streamsMu.Unlock()
	if earlyLen != 0 {
		t.Fatalf("trailing frames leaked into earlyFrames[13]: len=%d", earlyLen)
	}
	if stillClosedMark {
		t.Fatalf("expected closedCh[13] tombstone to be cleared after peer FrameClose")
	}
}

func TestConnectAndRemoveMachineSendMachineParam(t *testing.T) {
	seen := make(chan [2]string, 2)
	c := newPipeClient(t, func(conn net.Conn) {
		for i := 0; i < 2; i++ {
			f, err := ReadFrame(conn)
			if err != nil {
				return
			}
			var req struct {
				ID     uint64            `json:"id"`
				Method string            `json:"method"`
				Params map[string]string `json:"params"`
			}
			_ = json.Unmarshal(f.Payload, &req)
			seen <- [2]string{req.Method, req.Params["machine"]}
			reply, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{},
			})
			_, _ = conn.Write(EncodeFrame(0, FrameData, reply))
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := c.ConnectMachine(ctx, "macos"); err != nil {
		t.Fatalf("ConnectMachine: %v", err)
	}
	if err := c.RemoveMachine(ctx, "macos"); err != nil {
		t.Fatalf("RemoveMachine: %v", err)
	}
	got1 := <-seen
	got2 := <-seen
	if got1 != [2]string{"machine.connect", "macos"} {
		t.Fatalf("ConnectMachine sent %+v, want [machine.connect macos]", got1)
	}
	if got2 != [2]string{"machine.rm", "macos"} {
		t.Fatalf("RemoveMachine sent %+v, want [machine.rm macos]", got2)
	}
}

func TestSendInterruptWaitAndServerStatusDecoders(t *testing.T) {
	c := newPipeClient(t, func(conn net.Conn) {
		for {
			f, err := ReadFrame(conn)
			if err != nil {
				return
			}
			var req struct {
				ID     uint64          `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			_ = json.Unmarshal(f.Payload, &req)
			var result any
			switch req.Method {
			case "terminal.send":
				result = map[string]any{"turn": 4, "started": false, "status": "idle"}
			case "terminal.interrupt":
				result = map[string]any{"key": "esc", "outcome": "stopped"}
			case "terminal.wait":
				result = map[string]any{"terminal": "t9", "ended": true, "reason": "output", "turn": 2}
			case "templates.list":
				result = map[string]any{"templates": []map[string]any{
					{"name": "good", "description": "Valid", "command": "claude"},
					{"name": "bad", "description": "", "command": "", "error": "missing command field"},
				}}
			case "terminal.run":
				result = map[string]any{
					"address": "t12",
					"state":   "live",
					"first_message": map[string]any{
						"sent":   false,
						"reason": "trust prompt open",
					},
				}
			case "server.status":
				result = map[string]any{
					"core":                       map[string]any{"id": "c1", "name": "devbox"},
					"version":                    "0.9.1",
					"pid":                        4242,
					"uptime_ms":                  125000,
					"installed_by":               "mise",
					"keeps_running_after_logout": false,
					"logout_linger_user":         "alice",
					"live":                       3,
					"finished":                   1,
					"holders": []map[string]any{
						{"pid": 4243, "instance": "i2", "current": true, "terminals": 2},
						{"pid": 3100, "instance": "i1", "current": false, "terminals": 1},
					},
				}
			}
			reply, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  result,
			})
			_, _ = conn.Write(EncodeFrame(0, FrameData, reply))
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	sres, err := c.SendTerminalResult(ctx, "t1", "hi", true)
	if err != nil || sres.Turn != 4 || sres.Started == nil || *sres.Started {
		t.Fatalf("SendTerminalResult: res=%+v err=%v", sres, err)
	}
	ires, err := c.InterruptTerminalResult(ctx, "t1", nil)
	if err != nil || ires.Key != "esc" || ires.Outcome != "stopped" {
		t.Fatalf("InterruptTerminalResult: res=%+v err=%v", ires, err)
	}
	wres, err := c.WaitTerminal(ctx, WaitParams{Terminal: "t9", Output: "Listening on"})
	if err != nil || !wres.Ended || wres.Reason != "output" || wres.Terminal != "t9" {
		t.Fatalf("WaitTerminal: res=%+v err=%v", wres, err)
	}
	tpls, err := c.ListTemplates(ctx)
	if err != nil || len(tpls) != 2 || tpls[0].Error != "" || tpls[1].Error != "missing command field" {
		t.Fatalf("ListTemplates: tpls=%+v err=%v", tpls, err)
	}
	term, err := c.RunTerminal(ctx, RunParams{Argv: []string{"good", "task"}})
	if err != nil || term.FirstMessage == nil || term.FirstMessage.Sent || term.FirstMessage.Reason == nil || *term.FirstMessage.Reason != "trust prompt open" {
		t.Fatalf("RunTerminal first_message: term=%+v err=%v", term, err)
	}
	st, err := c.ServerStatus(ctx)
	if err != nil || st.Version != "0.9.1" || len(st.Holders) != 2 || st.InstalledBy == nil || *st.InstalledBy != "mise" ||
		st.KeepsRunningAfterLogout == nil || *st.KeepsRunningAfterLogout || st.LogoutLingerUser == nil || *st.LogoutLingerUser != "alice" {
		t.Fatalf("ServerStatus: st=%+v err=%v", st, err)
	}
}

func TestPutTerminalDirectChunkedAbortAndLimit(t *testing.T) {
	var methods []string
	var received []byte
	var aborted bool
	failSecondChunk := false

	c := newPipeClient(t, func(conn net.Conn) {
		for {
			f, err := ReadFrame(conn)
			if err != nil {
				return
			}
			var req struct {
				ID     uint64          `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			_ = json.Unmarshal(f.Payload, &req)
			methods = append(methods, req.Method)
			switch req.Method {
			case "terminal.put":
				var p PutParams
				_ = json.Unmarshal(req.Params, &p)
				raw, _ := base64.StdEncoding.DecodeString(p.Data)
				received = raw
				reply, _ := json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{"path": "/tmp/hc-put/" + p.Name, "bytes": len(raw)},
				})
				_, _ = conn.Write(EncodeFrame(0, FrameData, reply))
			case "terminal.put_begin":
				var p PutBeginParams
				_ = json.Unmarshal(req.Params, &p)
				received = nil
				reply, _ := json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{"transfer": p.Transfer},
				})
				_, _ = conn.Write(EncodeFrame(0, FrameData, reply))
			case "terminal.put_chunk":
				var p PutChunkParams
				_ = json.Unmarshal(req.Params, &p)
				if failSecondChunk && p.Offset > 0 {
					reply, _ := json.Marshal(map[string]any{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"error":   map[string]any{"code": -32000, "message": "chunk rejected"},
					})
					_, _ = conn.Write(EncodeFrame(0, FrameData, reply))
					continue
				}
				raw, _ := base64.StdEncoding.DecodeString(p.Data)
				received = append(received, raw...)
				reply, _ := json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{},
				})
				_, _ = conn.Write(EncodeFrame(0, FrameData, reply))
			case "terminal.put_finish":
				reply, _ := json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{"path": "/tmp/hc-put/big.bin", "bytes": len(received)},
				})
				_, _ = conn.Write(EncodeFrame(0, FrameData, reply))
			case "terminal.put_abort":
				aborted = true
				reply, _ := json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{},
				})
				_, _ = conn.Write(EncodeFrame(0, FrameData, reply))
			}
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Small local file uses single terminal.put RPC and sanitizes path separators & "..".
	res, err := c.PutTerminal(ctx, "t7", "/weird/path/clip.png", []byte("png-bytes"))
	if err != nil || res.Path != "/tmp/hc-put/clip.png" || res.Bytes != 9 || string(received) != "png-bytes" {
		t.Fatalf("small PutTerminal: res=%+v err=%v received=%q", res, err, string(received))
	}
	resDotDot, err := c.PutTerminal(ctx, "t7", "..", []byte("x"))
	if err != nil || resDotDot.Path != "/tmp/hc-put/file" {
		t.Fatalf("PutTerminal '..' sanitization: res=%+v err=%v", resDotDot, err)
	}

	// 2. Remote terminal (>1 MiB) uses single terminal.put so hc handles remote link chunking.
	big := bytes.Repeat([]byte("A"), MaxPutChunkBytes+42)
	methods = nil
	res, err = c.PutTerminal(ctx, "devbox/t3", "remote.png", big)
	if err != nil || len(methods) != 1 || methods[0] != "terminal.put" || res.Bytes != len(big) {
		t.Fatalf("remote large PutTerminal: methods=%v res=%+v err=%v", methods, res, err)
	}

	// 3. Local terminal (>1 MiB) uses chunked put_begin / put_chunk / put_finish.
	methods = nil
	res, err = c.PutTerminal(ctx, "t7", "big.bin", big)
	if err != nil || res.Bytes != len(big) || !bytes.Equal(received, big) {
		t.Fatalf("local chunked PutTerminal: methods=%v res=%+v err=%v", methods, res, err)
	}
	if len(methods) != 4 || methods[0] != "terminal.put_begin" || methods[1] != "terminal.put_chunk" || methods[2] != "terminal.put_chunk" || methods[3] != "terminal.put_finish" {
		t.Fatalf("unexpected chunked RPC sequence: %v", methods)
	}

	// 4. Chunk failure triggers terminal.put_abort.
	failSecondChunk = true
	aborted = false
	if _, err := c.PutTerminal(ctx, "t7", "big.bin", big); err == nil {
		t.Fatalf("expected error on rejected chunk")
	}
	if !aborted {
		t.Fatalf("expected terminal.put_abort after chunk failure")
	}

	// 5. >8 MiB rejected locally before RPC.
	tooBig := make([]byte, MaxPutBytes+1)
	if _, err := c.PutTerminal(ctx, "t7", "huge.bin", tooBig); err == nil || !strings.Contains(err.Error(), "8 MB") {
		t.Fatalf("expected 8 MB limit error, got %v", err)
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

	session := filepath.Base(tmpDir)
	sockPath := filepath.Join(tmpDir, "s.sock")
	homeDir := filepath.Join(tmpDir, "home")
	env := []string{
		"HC_SESSION=" + session,
		"HC_SOCKET=" + sockPath,
		"HOME=" + homeDir,
		"SHELL=/bin/sh",
		"ZDOTDIR=" + homeDir,
		"ENV=",
		"BASH_ENV=",
		"XDG_STATE_HOME=" + filepath.Join(tmpDir, "state"),
		"XDG_CONFIG_HOME=" + filepath.Join(tmpDir, "config"),
		"XDG_RUNTIME_DIR=" + filepath.Join(tmpDir, "run"),
		"XDG_CACHE_HOME=" + filepath.Join(tmpDir, "cache"),
	}
	for _, d := range []string{"home", "state", "config", "run", "cache"} {
		_ = os.MkdirAll(filepath.Join(tmpDir, d), 0o700)
	}

	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(stopCtx, hcPath, "server", "stop")
		cmd.Env = append(os.Environ(), env...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("hc server stop (%s): %v: %s", session, err, strings.TrimSpace(string(out)))
		}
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

func TestSendTerminalWithParamsAndIsRPCErrorKind(t *testing.T) {
	var gotParams SendParams
	c := newPipeClient(t, func(conn net.Conn) {
		for i := 0; i < 2; i++ {
			f, err := ReadFrame(conn)
			if err != nil {
				return
			}
			var req struct {
				ID     uint64     `json:"id"`
				Method string     `json:"method"`
				Params SendParams `json:"params"`
			}
			_ = json.Unmarshal(f.Payload, &req)
			if i == 0 {
				gotParams = req.Params
				started := false
				reply, _ := json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{"turn": 4, "started": started, "status": "idle"},
				})
				_, _ = conn.Write(EncodeFrame(0, FrameData, reply))
			} else {
				reply, _ := json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"error": map[string]any{
						"code":    -32000,
						"message": "terminal is blocked",
						"data":    map[string]any{"kind": "blocked", "hint": "pass force=true"},
					},
				})
				_, _ = conn.Write(EncodeFrame(0, FrameData, reply))
			}
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	res, err := c.SendTerminalWithParams(ctx, SendParams{
		Terminal: "t85",
		Text:     "hello",
		Caller:   "t7p",
		If:       "idle",
	})
	if err != nil {
		t.Fatalf("SendTerminalWithParams: %v", err)
	}
	if gotParams.Terminal != "t85" || gotParams.Text != "hello" || gotParams.Caller != "t7p" || gotParams.If != "idle" || gotParams.Force {
		t.Fatalf("unexpected wire SendParams: %+v", gotParams)
	}
	if res.Turn != 4 || res.Started == nil || *res.Started {
		t.Fatalf("unexpected SendResult: %+v", res)
	}

	_, err = c.SendTerminalWithParams(ctx, SendParams{Terminal: "t85", Text: "second"})
	if !IsRPCErrorKind(err, "blocked") {
		t.Fatalf("expected IsRPCErrorKind(err, blocked) == true, got err=%v", err)
	}
	wrapped := fmt.Errorf("wrap: %w", err)
	if !IsRPCErrorKind(wrapped, "blocked") {
		t.Fatalf("expected wrapped RPCError to match blocked")
	}
	if IsRPCErrorKind(wrapped, "status_mismatch") || IsRPCErrorKind(nil, "blocked") {
		t.Fatalf("unexpected IsRPCErrorKind false positive")
	}
}
