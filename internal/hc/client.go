package hc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
)

// ConnectOptions configures how Client connects to herdr-core.
type ConnectOptions struct {
	// Socket dials a Unix domain socket directly instead of spawning `hc connect`.
	Socket string
	// Session sets HC_SESSION when spawning `hc connect`.
	Session string
	// HCBinary overrides the `hc` executable path (defaults to "hc").
	HCBinary string
	// ExtraEnv appends additional KEY=VALUE environment entries when spawning `hc connect`.
	ExtraEnv []string
}

// StreamEvent is delivered from an attached terminal channel.
type StreamEvent struct {
	Kind        uint8 // FrameData, FrameResize, FrameClose
	Data        []byte
	Cols        uint16
	Rows        uint16
	CloseReason *CloseReason
}

// Stream represents an active terminal.attach channel.
type Stream struct {
	Channel             uint32
	Terminal            Terminal
	ResizeNotifications bool
	AutomaticInput      bool

	client    *Client
	events    chan StreamEvent
	done      chan struct{}
	closeOnce sync.Once
	closed    atomic.Bool
}

// Events returns the channel receiving output, resize, and close frames.
func (s *Stream) Events() <-chan StreamEvent {
	return s.events
}

// Done is closed when the stream detaches locally or remotely.
func (s *Stream) Done() <-chan struct{} {
	return s.done
}

func (s *Stream) markDone() {
	s.closeOnce.Do(func() {
		close(s.done)
	})
}

// SendInput writes human typing/key bytes to the terminal.
func (s *Stream) SendInput(data []byte) error {
	if len(data) == 0 || s.closed.Load() {
		return nil
	}
	return s.client.writeFrame(s.Channel, FrameData, data)
}

// SendAutomaticInput writes terminal-generated query replies without stealing active-viewer focus
// or resetting the draft-wait timer (when negotiated with core; falls back to DATA otherwise).
func (s *Stream) SendAutomaticInput(data []byte) error {
	if len(data) == 0 || s.closed.Load() {
		return nil
	}
	kind := FrameData
	if s.AutomaticInput && s.client.hello.HasFeature("automatic_input") {
		kind = FrameAutomaticInput
	}
	return s.client.writeFrame(s.Channel, kind, data)
}

// SendCredit acknowledges consumed stream bytes to replenish flow-control credit.
func (s *Stream) SendCredit(n uint32) error {
	if n == 0 || s.closed.Load() {
		return nil
	}
	return s.client.writeFrame(s.Channel, FrameCredit, EncodeCreditPayload(n))
}

// Resize sends a viewer RESIZE frame for this attached channel.
func (s *Stream) Resize(cols, rows uint16) error {
	if cols == 0 || rows == 0 || s.closed.Load() {
		return nil
	}
	return s.client.writeFrame(s.Channel, FrameResize, EncodeResizePayload(cols, rows))
}

// Focus notifies core whether this viewer gained (true) or lost (false) focus.
func (s *Stream) Focus(focused bool) error {
	if s.closed.Load() {
		return nil
	}
	var b [1]byte
	if focused {
		b[0] = 1
	}
	return s.client.writeFrame(s.Channel, FrameFocus, b[:])
}

// SendFacts sends updated Display facts (colors / cell pixel size).
func (s *Stream) SendFacts(d Display) error {
	if s.closed.Load() {
		return nil
	}
	payload, err := json.Marshal(d)
	if err != nil {
		return err
	}
	return s.client.writeFrame(s.Channel, FrameFacts, payload)
}

// Close detaches this stream cleanly.
func (s *Stream) Close() error {
	if s.closed.Swap(true) {
		return nil
	}
	s.markDone()
	s.client.removeStream(s.Channel)
	return s.client.writeFrame(s.Channel, FrameClose, nil)
}

// EventStream receives live EventNotifications from events.subscribe.
type EventStream struct {
	Channel   uint32
	Initial   SubscribeResult
	client    *Client
	events    chan EventNotification
	done      chan struct{}
	closeOnce sync.Once
	closed    atomic.Bool
	lineBuf   bytes.Buffer
	lineMu    sync.Mutex
}

func (e *EventStream) Events() <-chan EventNotification {
	return e.events
}

// Done is closed when the event stream closes locally or when the underlying client disconnects.
func (e *EventStream) Done() <-chan struct{} {
	return e.done
}

func (e *EventStream) markDone() {
	e.closeOnce.Do(func() {
		close(e.done)
	})
}

func (e *EventStream) Close() error {
	if e.closed.Swap(true) {
		return nil
	}
	e.markDone()
	e.client.removeEventStream(e.Channel)
	return e.client.writeFrame(e.Channel, FrameClose, nil)
}

// Client is a multiplexed framed JSON-RPC + stream client for herdr-core.
type Client struct {
	hello HelloResult

	r      io.Reader
	w      io.Writer
	closer func() error

	writeMu sync.Mutex
	nextID  atomic.Uint64

	pendingMu sync.Mutex
	pending   map[uint64]chan rpcResponse

	streamsMu    sync.Mutex
	streams      map[uint32]*Stream
	earlyFrames  map[uint32][]Frame
	eventStreams map[uint32]*EventStream

	done   chan struct{}
	errMu  sync.Mutex
	err    error
	closed atomic.Bool
}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      uint64 `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      uint64          `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// Connect establishes a framed connection to herdr-core via Unix socket or `hc connect`.
func Connect(ctx context.Context, opts ConnectOptions) (*Client, error) {
	if opts.Socket != "" {
		var d net.Dialer
		conn, err := d.DialContext(ctx, "unix", opts.Socket)
		if err != nil {
			return nil, fmt.Errorf("dial hc socket %s: %w", opts.Socket, err)
		}
		return NewClient(ctx, conn, conn, conn.Close)
	}

	bin := opts.HCBinary
	if bin == "" {
		bin = "hc"
	}
	cmd := exec.Command(bin, "connect")
	env := os.Environ()
	if opts.Session != "" {
		env = append(env, "HC_SESSION="+opts.Session)
	}
	if len(opts.ExtraEnv) > 0 {
		env = append(env, opts.ExtraEnv...)
	}
	cmd.Env = env

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("hc connect stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("hc connect stdout pipe: %w", err)
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s connect: %w", bin, err)
	}

	closer := func() error {
		_ = stdin.Close()
		_ = stdout.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
		return nil
	}

	client, err := NewClient(ctx, stdout, stdin, closer)
	if err != nil {
		_ = closer()
		if msg := bytes.TrimSpace(stderrBuf.Bytes()); len(msg) > 0 {
			return nil, fmt.Errorf("%w: %s", err, string(msg))
		}
		return nil, err
	}
	return client, nil
}

// NewClient performs the plain-mode `hello` handshake and switches the transport to framed mode.
func NewClient(ctx context.Context, r io.Reader, w io.Writer, closer func() error) (*Client, error) {
	br := bufio.NewReaderSize(r, 64*1024)
	gen := uint32(1)
	helloReq := rpcRequest{
		JSONRPC: "2.0",
		ID:      0,
		Method:  "hello",
		Params: HelloParams{
			Generation: &gen,
			Framed:     true,
			Features:   []string{"resize_notifications", "automatic_input"},
		},
	}
	line, err := json.Marshal(helloReq)
	if err != nil {
		return nil, err
	}
	line = append(line, '\n')
	if _, err := w.Write(line); err != nil {
		return nil, fmt.Errorf("write hello: %w", err)
	}

	type helloOut struct {
		line []byte
		err  error
	}
	ch := make(chan helloOut, 1)
	go func() {
		l, e := br.ReadBytes('\n')
		ch <- helloOut{l, e}
	}()

	var replyLine []byte
	select {
	case <-ctx.Done():
		if closer != nil {
			_ = closer()
		}
		return nil, ctx.Err()
	case out := <-ch:
		if out.err != nil {
			return nil, fmt.Errorf("read hello reply: %w", out.err)
		}
		replyLine = out.line
	}

	var resp rpcResponse
	if err := json.Unmarshal(replyLine, &resp); err != nil {
		return nil, fmt.Errorf("decode hello reply: %w", err)
	}
	if resp.Error != nil {
		return nil, resp.Error
	}
	var hello HelloResult
	if err := json.Unmarshal(resp.Result, &hello); err != nil {
		return nil, fmt.Errorf("decode hello result: %w", err)
	}
	if !hello.Framed {
		return nil, errors.New("herdr-core refused framed mode")
	}

	c := &Client{
		hello:        hello,
		r:            br,
		w:            w,
		closer:       closer,
		pending:      make(map[uint64]chan rpcResponse),
		streams:      make(map[uint32]*Stream),
		earlyFrames:  make(map[uint32][]Frame),
		eventStreams: make(map[uint32]*EventStream),
		done:         make(chan struct{}),
	}
	go c.readLoop()
	return c, nil
}

// Hello returns the negotiated server handshake details.
func (c *Client) Hello() HelloResult {
	return c.hello
}

// Done is closed when the underlying connection terminates.
func (c *Client) Done() <-chan struct{} {
	return c.done
}

// Err returns the read error that caused the connection to close, if any.
func (c *Client) Err() error {
	c.errMu.Lock()
	defer c.errMu.Unlock()
	return c.err
}

// Close closes the underlying transport and cancels all pending RPCs and streams.
func (c *Client) Close() error {
	if c.closed.Swap(true) {
		return nil
	}
	if c.closer != nil {
		return c.closer()
	}
	return nil
}

func (c *Client) writeFrame(channel uint32, kind uint8, payload []byte) error {
	if c.closed.Load() {
		return net.ErrClosed
	}
	frame := EncodeFrame(channel, kind, payload)
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err := c.w.Write(frame)
	return err
}

// Call invokes a JSON-RPC method on channel 0 and decodes the result into out (if non-nil).
func (c *Client) Call(ctx context.Context, method string, params any, out any) error {
	if params == nil {
		params = struct{}{}
	}
	id := c.nextID.Add(1)
	req := rpcRequest{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  params,
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return err
	}

	respCh := make(chan rpcResponse, 1)
	c.pendingMu.Lock()
	select {
	case <-c.done:
		c.pendingMu.Unlock()
		return c.closedErr()
	default:
		c.pending[id] = respCh
	}
	c.pendingMu.Unlock()

	if err := c.writeFrame(0, FrameData, payload); err != nil {
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
		return err
	}

	select {
	case <-ctx.Done():
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
		return ctx.Err()
	case <-c.done:
		return c.closedErr()
	case resp := <-respCh:
		if resp.Error != nil {
			return resp.Error
		}
		if out != nil && len(resp.Result) > 0 {
			if err := json.Unmarshal(resp.Result, out); err != nil {
				return fmt.Errorf("decode %s result: %w", method, err)
			}
		}
		return nil
	}
}

func (c *Client) closedErr() error {
	if err := c.Err(); err != nil {
		return err
	}
	return io.EOF
}

func (c *Client) readLoop() {
	defer func() {
		close(c.done)
		c.pendingMu.Lock()
		for id, ch := range c.pending {
			close(ch)
			delete(c.pending, id)
		}
		c.pendingMu.Unlock()

		c.streamsMu.Lock()
		for ch, s := range c.streams {
			s.closed.Store(true)
			s.markDone()
			close(s.events)
			delete(c.streams, ch)
		}
		for ch, e := range c.eventStreams {
			e.closed.Store(true)
			e.markDone()
			close(e.events)
			delete(c.eventStreams, ch)
		}
		c.streamsMu.Unlock()
	}()

	for {
		frame, err := ReadFrame(c.r)
		if err != nil {
			c.errMu.Lock()
			c.err = err
			c.errMu.Unlock()
			return
		}
		if frame.Channel == 0 {
			if frame.Kind == FrameData {
				c.handleControl(frame.Payload)
			}
			continue
		}
		c.dispatchChannelFrame(frame)
	}
}

func (c *Client) handleControl(payload []byte) {
	var resp rpcResponse
	if err := json.Unmarshal(payload, &resp); err != nil {
		return
	}
	c.pendingMu.Lock()
	ch, ok := c.pending[resp.ID]
	if ok {
		delete(c.pending, resp.ID)
	}
	c.pendingMu.Unlock()
	if ok {
		ch <- resp
	}
}

func (c *Client) dispatchChannelFrame(frame Frame) {
	c.streamsMu.Lock()
	if s, ok := c.streams[frame.Channel]; ok {
		c.streamsMu.Unlock()
		c.deliverStreamFrame(s, frame)
		return
	}
	if es, ok := c.eventStreams[frame.Channel]; ok {
		c.streamsMu.Unlock()
		c.deliverEventFrame(es, frame)
		return
	}
	// Frame may have arrived before the RPC reply registered the channel.
	c.earlyFrames[frame.Channel] = append(c.earlyFrames[frame.Channel], frame)
	c.streamsMu.Unlock()
}

func (c *Client) deliverStreamFrame(s *Stream, frame Frame) {
	c.deliverStreamFrameWithLock(s, frame, false)
}

func (c *Client) deliverStreamFrameWithLock(s *Stream, frame Frame, holdsStreamsMu bool) {
	if s.closed.Load() {
		return
	}
	switch frame.Kind {
	case FrameData:
		ev := StreamEvent{Kind: FrameData, Data: frame.Payload}
		select {
		case s.events <- ev:
		case <-s.done:
		case <-c.done:
		}
	case FrameResize:
		cols, rows, err := DecodeResizePayload(frame.Payload)
		if err == nil {
			select {
			case s.events <- StreamEvent{Kind: FrameResize, Cols: cols, Rows: rows}:
			case <-s.done:
			case <-c.done:
			}
		}
	case FrameClose:
		var reason CloseReason
		if len(frame.Payload) > 0 {
			_ = json.Unmarshal(frame.Payload, &reason)
		}
		if !s.closed.Swap(true) {
			if holdsStreamsMu {
				delete(c.streams, s.Channel)
			} else {
				c.removeStream(s.Channel)
			}
			select {
			case s.events <- StreamEvent{Kind: FrameClose, CloseReason: &reason}:
			case <-s.done:
			case <-c.done:
			}
			s.markDone()
			close(s.events)
		}
	}
}

func (c *Client) deliverEventFrame(es *EventStream, frame Frame) {
	c.deliverEventFrameWithLock(es, frame, false)
}

func (c *Client) deliverEventFrameWithLock(es *EventStream, frame Frame, holdsStreamsMu bool) {
	if es.closed.Load() {
		return
	}
	switch frame.Kind {
	case FrameData:
		// Acknowledge credit immediately so the event stream never stalls.
		_ = c.writeFrame(es.Channel, FrameCredit, EncodeCreditPayload(uint32(len(frame.Payload))))
		es.lineMu.Lock()
		es.lineBuf.Write(frame.Payload)
		for {
			data := es.lineBuf.Bytes()
			idx := bytes.IndexByte(data, '\n')
			if idx < 0 {
				break
			}
			line := make([]byte, idx)
			copy(line, data[:idx])
			es.lineBuf.Next(idx + 1)
			if len(bytes.TrimSpace(line)) == 0 {
				continue
			}
			if notif, ok := parseEventNotification(line); ok {
				select {
				case es.events <- notif:
				case <-es.done:
				case <-c.done:
				}
			}
		}
		es.lineMu.Unlock()
	case FrameClose:
		if !es.closed.Swap(true) {
			if holdsStreamsMu {
				delete(c.eventStreams, es.Channel)
			} else {
				c.removeEventStream(es.Channel)
			}
			es.markDone()
			close(es.events)
		}
	}
}

func parseEventNotification(line []byte) (EventNotification, bool) {
	var raw struct {
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(line, &raw); err != nil || raw.Method == "" {
		return EventNotification{}, false
	}
	notif := EventNotification{Method: raw.Method}
	switch raw.Method {
	case "event":
		var p struct {
			Seq      uint64          `json:"seq"`
			Type     string          `json:"type"`
			Terminal string          `json:"terminal"`
			Machine  string          `json:"machine"`
			Data     json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(raw.Params, &p); err != nil {
			return EventNotification{}, false
		}
		notif.Seq = p.Seq
		notif.Type = p.Type
		notif.Terminal = p.Terminal
		notif.Machine = p.Machine
		notif.Data = p.Data
	case "heartbeat":
		var p struct {
			Seq uint64 `json:"seq"`
		}
		if err := json.Unmarshal(raw.Params, &p); err != nil {
			return EventNotification{}, false
		}
		notif.Seq = p.Seq
	case "missed":
		var p struct {
			Seq       uint64     `json:"seq"`
			Terminals []Terminal `json:"terminals"`
		}
		if err := json.Unmarshal(raw.Params, &p); err != nil {
			return EventNotification{}, false
		}
		notif.Seq = p.Seq
		notif.Terminals = p.Terminals
	default:
		return EventNotification{}, false
	}
	return notif, true
}

func (c *Client) removeStream(ch uint32) {
	c.streamsMu.Lock()
	delete(c.streams, ch)
	c.streamsMu.Unlock()
}

func (c *Client) removeEventStream(ch uint32) {
	c.streamsMu.Lock()
	delete(c.eventStreams, ch)
	c.streamsMu.Unlock()
}

// High-level RPC wrappers

func (c *Client) ServerStatus(ctx context.Context) (ServerStatusResult, error) {
	var res ServerStatusResult
	err := c.Call(ctx, "server.status", nil, &res)
	return res, err
}

func (c *Client) ListTerminals(ctx context.Context, params ListParams) (ListResult, error) {
	var res ListResult
	err := c.Call(ctx, "terminal.list", params, &res)
	return res, err
}

func (c *Client) GetTerminal(ctx context.Context, addr string) (Terminal, error) {
	var res Terminal
	err := c.Call(ctx, "terminal.get", TerminalParams{Terminal: addr}, &res)
	return res, err
}

func (c *Client) RunTerminal(ctx context.Context, params RunParams) (Terminal, error) {
	var raw json.RawMessage
	if err := c.Call(ctx, "terminal.run", params, &raw); err != nil {
		return Terminal{}, err
	}
	// terminal.run returns Terminal directly (or wrapped in {"terminal": ...}).
	var t Terminal
	if err := json.Unmarshal(raw, &t); err == nil && t.Address != "" {
		return t, nil
	}
	var wrapped RunResult
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return Terminal{}, fmt.Errorf("decode terminal.run result: %w", err)
	}
	return wrapped.Terminal, nil
}

func (c *Client) KillTerminal(ctx context.Context, addr string) error {
	return c.Call(ctx, "terminal.kill", TerminalParams{Terminal: addr}, nil)
}

func (c *Client) RemoveTerminal(ctx context.Context, addr string) error {
	return c.Call(ctx, "terminal.rm", TerminalParams{Terminal: addr}, nil)
}

func (c *Client) LabelTerminal(ctx context.Context, addr string, labels map[string]string) error {
	return c.Call(ctx, "terminal.label", LabelParams{Terminal: addr, Labels: labels}, nil)
}

func (c *Client) KeepTerminal(ctx context.Context, addr string, keep bool) error {
	return c.Call(ctx, "terminal.keep", KeepParams{Terminal: addr, Keep: keep}, nil)
}

func (c *Client) ReadTerminal(ctx context.Context, addr string, lines int) (ReadResult, error) {
	var res ReadResult
	err := c.Call(ctx, "terminal.read", ReadParams{Terminal: addr, Lines: lines}, &res)
	return res, err
}

func (c *Client) SendTerminal(ctx context.Context, addr, text string, force bool) error {
	return c.Call(ctx, "terminal.send", SendParams{Terminal: addr, Text: text, Force: force}, nil)
}

func (c *Client) SendKeys(ctx context.Context, addr string, keys []string) error {
	return c.Call(ctx, "terminal.keys", KeysParams{Terminal: addr, Keys: keys}, nil)
}

func (c *Client) InterruptTerminal(ctx context.Context, addr string) error {
	return c.Call(ctx, "terminal.interrupt", TerminalParams{Terminal: addr}, nil)
}

func (c *Client) ListTemplates(ctx context.Context) ([]TemplateInfo, error) {
	var res TemplatesListResult
	err := c.Call(ctx, "templates.list", nil, &res)
	return res.Templates, err
}

func (c *Client) ListMachines(ctx context.Context) ([]MachineView, error) {
	var res MachineListResult
	err := c.Call(ctx, "machine.list", nil, &res)
	return res.Machines, err
}

func (c *Client) AddMachine(ctx context.Context, params MachineAddParams) error {
	return c.Call(ctx, "machine.add", params, nil)
}

func (c *Client) RemoveMachine(ctx context.Context, name string) error {
	return c.Call(ctx, "machine.rm", map[string]string{"name": name}, nil)
}

func (c *Client) ConnectMachine(ctx context.Context, name string) error {
	return c.Call(ctx, "machine.connect", map[string]string{"name": name}, nil)
}

func (c *Client) DocGet(ctx context.Context, name, on string) (DocGetResult, error) {
	var res DocGetResult
	err := c.Call(ctx, "doc.get", DocGetParams{Name: name, On: on}, &res)
	return res, err
}

func (c *Client) DocSet(ctx context.Context, name string, value any, version uint64, on string) (uint64, error) {
	var res DocSetResult
	err := c.Call(ctx, "doc.set", DocSetParams{Name: name, Value: value, Version: version, On: on}, &res)
	return res.Version, err
}

func (c *Client) Exec(ctx context.Context, params ExecParams) (ExecResult, error) {
	var res ExecResult
	err := c.Call(ctx, "machine.exec", params, &res)
	return res, err
}

// Attach opens a live stream to a running terminal.
func (c *Client) Attach(ctx context.Context, params AttachParams) (*Stream, error) {
	var res AttachResult
	if err := c.Call(ctx, "terminal.attach", params, &res); err != nil {
		return nil, err
	}
	s := &Stream{
		Channel:             res.Channel,
		Terminal:            res.Terminal,
		ResizeNotifications: res.ResizeNotifications,
		AutomaticInput:      res.AutomaticInput,
		client:              c,
		events:              make(chan StreamEvent, 256),
		done:                make(chan struct{}),
	}
	c.streamsMu.Lock()
	early := c.earlyFrames[res.Channel]
	delete(c.earlyFrames, res.Channel)
	// Deliver buffered early frames strictly before any live frames from readLoop.
	for _, f := range early {
		c.deliverStreamFrameWithLock(s, f, true)
	}
	if !s.closed.Load() {
		c.streams[res.Channel] = s
	}
	c.streamsMu.Unlock()
	return s, nil
}

// Subscribe opens a framed events.subscribe channel and returns the initial snapshot + event stream.
func (c *Client) Subscribe(ctx context.Context, params SubscribeParams) (*EventStream, error) {
	var res SubscribeResult
	if err := c.Call(ctx, "events.subscribe", params, &res); err != nil {
		return nil, err
	}
	if res.Channel == nil {
		return nil, errors.New("events.subscribe did not return a framed channel")
	}
	ch := *res.Channel
	es := &EventStream{
		Channel: ch,
		Initial: res,
		client:  c,
		events:  make(chan EventNotification, 256),
		done:    make(chan struct{}),
	}
	c.streamsMu.Lock()
	early := c.earlyFrames[ch]
	delete(c.earlyFrames, ch)
	// Deliver buffered early frames strictly before any live frames from readLoop.
	for _, f := range early {
		c.deliverEventFrameWithLock(es, f, true)
	}
	if !es.closed.Load() {
		c.eventStreams[ch] = es
	}
	c.streamsMu.Unlock()
	return es, nil
}
