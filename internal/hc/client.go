package hc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const eventChannelBuffer = 64

// Client defines the herdr-core OpenRPC 1.3.2 client operations.
type Client interface {
	Hello(ctx context.Context, params HelloParams) (HelloResult, error)
	TerminalRun(ctx context.Context, params RunParams) (RunResult, error)
	TerminalList(ctx context.Context, params ListParams) (ListResult, error)
	TerminalGet(ctx context.Context, params GetParams) (Terminal, error)
	TerminalKill(ctx context.Context, params KillParams) error
	TerminalRm(ctx context.Context, params RmParams) error
	TerminalLabel(ctx context.Context, params LabelParams) (Terminal, error)
	TerminalSend(ctx context.Context, params SendParams) (SendResult, error)
	TerminalWait(ctx context.Context, params WaitParams) (WaitResult, error)
	TerminalRead(ctx context.Context, params ReadParams) (ReadResult, error)
	TerminalPut(ctx context.Context, terminal, name string, data []byte) (PutResult, error)
	TemplatesList(ctx context.Context) (TemplatesResult, error)
	SubscribeEvents(ctx context.Context, params SubscribeParams) (<-chan EventFrame, error)
	Close() error
}

// RPCClient implements Client over newline-delimited JSON-RPC 2.0.
type RPCClient struct {
	conn   io.ReadWriteCloser
	dialFn func(context.Context) (io.ReadWriteCloser, error)

	writeMu sync.Mutex
	nextID  atomic.Int64

	mu       sync.Mutex
	pending  map[int64]chan rpcMessage
	closed   bool
	closeErr error

	done     chan struct{}
	readDone chan struct{}
	wg       sync.WaitGroup
}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc,omitempty"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

func normalizeSession(session string) (string, error) {
	sess := strings.TrimSpace(session)
	if sess == "" {
		return "default", nil
	}
	if strings.ContainsAny(sess, `/\`) || strings.Contains(sess, "..") {
		return "", fmt.Errorf("hc: invalid session name %q", sess)
	}
	return sess, nil
}

func newRPCClient(conn io.ReadWriteCloser, dialFn func(context.Context) (io.ReadWriteCloser, error)) *RPCClient {
	c := &RPCClient{
		conn:     conn,
		dialFn:   dialFn,
		pending:  make(map[int64]chan rpcMessage),
		done:     make(chan struct{}),
		readDone: make(chan struct{}),
	}
	if conn == nil {
		c.closed = true
		c.closeErr = ErrClosed
		close(c.done)
		close(c.readDone)
		return c
	}
	go c.readLoop()
	return c
}

// NewSocketClient resolves the local herdr-core endpoint for session and dials it.
func NewSocketClient(ctx context.Context, session string) (*RPCClient, error) {
	addr, err := ResolveEndpoint(session)
	if err != nil {
		return nil, err
	}
	conn, err := dialEndpoint(ctx, addr)
	if err != nil {
		return nil, err
	}
	return newRPCClient(conn, func(subCtx context.Context) (io.ReadWriteCloser, error) {
		return dialEndpoint(subCtx, addr)
	}), nil
}

// NewDialClient wraps an established net.Conn and optional dialFn for dedicated
// SubscribeEvents connections.
func NewDialClient(conn net.Conn, dialFn func(context.Context) (net.Conn, error)) *RPCClient {
	var streamDial func(context.Context) (io.ReadWriteCloser, error)
	if dialFn != nil {
		streamDial = func(subCtx context.Context) (io.ReadWriteCloser, error) {
			return dialFn(subCtx)
		}
	}
	return newRPCClient(conn, streamDial)
}

// NewConnectClient spawns `<hcBin> connect [--session <session>]` and speaks
// newline-delimited JSON-RPC 2.0 over stdin/stdout. SubscribeEvents spawns a
// dedicated subprocess so control RPC calls are unaffected.
func NewConnectClient(ctx context.Context, hcBin, session string) (*RPCClient, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	bin := strings.TrimSpace(hcBin)
	if bin == "" {
		bin = "hc"
	}
	var sess string
	if strings.TrimSpace(session) != "" {
		var err error
		sess, err = normalizeSession(session)
		if err != nil {
			return nil, err
		}
	}

	conn, err := spawnConnect(ctx, bin, sess)
	if err != nil {
		return nil, err
	}
	return newRPCClient(conn, func(subCtx context.Context) (io.ReadWriteCloser, error) {
		return spawnConnect(subCtx, bin, sess)
	}), nil
}

type procConn struct {
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	stdout    io.ReadCloser
	waitDone  chan struct{}
	closeOnce sync.Once
	closeErr  error
}

func spawnConnect(ctx context.Context, hcBin, session string) (*procConn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	args := []string{"connect"}
	if session != "" {
		args = append(args, "--session", session)
	}
	cmd := exec.Command(hcBin, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, err
	}
	waitDone := make(chan struct{})
	go func() {
		defer close(waitDone)
		_ = cmd.Wait()
	}()
	return &procConn{
		cmd:      cmd,
		stdin:    stdin,
		stdout:   stdout,
		waitDone: waitDone,
	}, nil
}

func (p *procConn) Read(b []byte) (int, error)  { return p.stdout.Read(b) }
func (p *procConn) Write(b []byte) (int, error) { return p.stdin.Write(b) }

func (p *procConn) Close() error {
	p.closeOnce.Do(func() {
		_ = p.stdin.Close()
		_ = p.stdout.Close()
		select {
		case <-p.waitDone:
		case <-time.After(200 * time.Millisecond):
			if p.cmd.Process != nil {
				p.closeErr = p.cmd.Process.Kill()
			}
			<-p.waitDone
		}
	})
	return p.closeErr
}

func (c *RPCClient) readLoop() {
	defer close(c.readDone)
	reader := bufio.NewReader(c.conn)
	for {
		line, err := readJSONLine(reader)
		if err != nil {
			c.fail(err)
			return
		}
		if len(line) == 0 {
			continue
		}
		var msg rpcMessage
		if err := json.Unmarshal(line, &msg); err != nil {
			continue
		}
		if len(msg.ID) == 0 || string(msg.ID) == "null" {
			// Ignore unsolicited notifications on the control connection.
			continue
		}
		id, ok := parseID(msg.ID)
		if !ok {
			continue
		}
		c.mu.Lock()
		ch, found := c.pending[id]
		if found {
			delete(c.pending, id)
		}
		c.mu.Unlock()
		if found {
			ch <- msg
			close(ch)
		}
	}
}

func (c *RPCClient) fail(err error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	if err == nil {
		err = ErrClosed
	}
	c.closeErr = err
	pending := c.pending
	c.pending = make(map[int64]chan rpcMessage)
	close(c.done)
	c.mu.Unlock()

	for _, ch := range pending {
		close(ch)
	}
	if c.conn != nil {
		_ = c.conn.Close()
	}
}

func (c *RPCClient) getCloseErr() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closeErr != nil {
		return c.closeErr
	}
	return ErrClosed
}

// Close shuts down the control connection and cancels active event subscriptions.
func (c *RPCClient) Close() error {
	var connErr error
	c.mu.Lock()
	alreadyClosed := c.closed
	if !alreadyClosed {
		c.closed = true
		c.closeErr = ErrClosed
		close(c.done)
		pending := c.pending
		c.pending = make(map[int64]chan rpcMessage)
		c.mu.Unlock()
		for _, ch := range pending {
			close(ch)
		}
		if c.conn != nil {
			connErr = c.conn.Close()
		}
	} else {
		c.mu.Unlock()
	}
	<-c.readDone
	c.wg.Wait()
	return connErr
}

func (c *RPCClient) call(ctx context.Context, method string, params any, out any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	id := c.nextID.Add(1)
	ch := make(chan rpcMessage, 1)

	c.mu.Lock()
	if c.closed {
		err := c.closeErr
		if err == nil {
			err = ErrClosed
		}
		c.mu.Unlock()
		return err
	}
	c.pending[id] = ch
	c.mu.Unlock()

	if err := writeRequest(c.conn, &c.writeMu, rpcRequest{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  params,
	}); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return err
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			return c.getCloseErr()
		}
		if resp.Error != nil {
			return resp.Error
		}
		if out != nil && len(resp.Result) > 0 && string(resp.Result) != "null" {
			if err := json.Unmarshal(resp.Result, out); err != nil {
				return fmt.Errorf("hc: decode %s result: %w", method, err)
			}
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
	case <-c.done:
		return c.getCloseErr()
	}
}

func writeRequest(w io.Writer, mu *sync.Mutex, req rpcRequest) error {
	payload, err := json.Marshal(req)
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	if mu != nil {
		mu.Lock()
		defer mu.Unlock()
	}
	for len(payload) > 0 {
		n, err := w.Write(payload)
		if err != nil {
			return err
		}
		payload = payload[n:]
	}
	return nil
}

func readJSONLine(r *bufio.Reader) ([]byte, error) {
	line, err := r.ReadBytes('\n')
	if err != nil {
		if errors.Is(err, io.EOF) && len(bytes.TrimSpace(line)) > 0 {
			return bytes.TrimSpace(line), nil
		}
		return nil, err
	}
	return bytes.TrimSpace(line), nil
}

func parseID(raw json.RawMessage) (int64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return 0, false
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return 0, false
		}
		id, err := strconv.ParseInt(s, 10, 64)
		return id, err == nil
	}
	var id int64
	if err := json.Unmarshal(trimmed, &id); err != nil {
		return 0, false
	}
	return id, true
}

func decodeEventNotification(method string, params json.RawMessage) (EventFrame, bool) {
	var frame EventFrame
	trimmed := bytes.TrimSpace(params)
	if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		if err := json.Unmarshal(trimmed, &frame); err != nil {
			return EventFrame{}, false
		}
	}
	if frame.Kind == "" {
		switch {
		case method == "event" || method == "events.event" || method == "events" || strings.HasSuffix(method, ".event"):
			frame.Kind = "event"
		case method == "heartbeat" || method == "events.heartbeat" || strings.HasSuffix(method, ".heartbeat"):
			frame.Kind = "heartbeat"
		case method == "missed" || method == "events.missed" || strings.HasSuffix(method, ".missed"):
			frame.Kind = "missed"
		}
	}
	switch frame.Kind {
	case "event", "heartbeat", "missed":
		return frame, true
	default:
		return EventFrame{}, false
	}
}

// Hello performs the hello handshake.
func (c *RPCClient) Hello(ctx context.Context, params HelloParams) (HelloResult, error) {
	var res HelloResult
	err := c.call(ctx, "hello", params, &res)
	return res, err
}

// TerminalRun launches a terminal via terminal.run.
func (c *RPCClient) TerminalRun(ctx context.Context, params RunParams) (RunResult, error) {
	var res RunResult
	err := c.call(ctx, "terminal.run", params, &res)
	return res, err
}

// TerminalList lists terminals matching params via terminal.list.
func (c *RPCClient) TerminalList(ctx context.Context, params ListParams) (ListResult, error) {
	var res ListResult
	err := c.call(ctx, "terminal.list", params, &res)
	return res, err
}

// TerminalGet retrieves one terminal record via terminal.get.
func (c *RPCClient) TerminalGet(ctx context.Context, params GetParams) (Terminal, error) {
	var res Terminal
	err := c.call(ctx, "terminal.get", params, &res)
	return res, err
}

// TerminalKill signals a terminal via terminal.kill.
func (c *RPCClient) TerminalKill(ctx context.Context, params KillParams) error {
	return c.call(ctx, "terminal.kill", params, nil)
}

// TerminalRm removes a finished terminal via terminal.rm.
func (c *RPCClient) TerminalRm(ctx context.Context, params RmParams) error {
	return c.call(ctx, "terminal.rm", params, nil)
}

// TerminalLabel updates labels on a terminal via terminal.label.
func (c *RPCClient) TerminalLabel(ctx context.Context, params LabelParams) (Terminal, error) {
	var res Terminal
	err := c.call(ctx, "terminal.label", params, &res)
	return res, err
}

// TerminalSend delivers text to a terminal via terminal.send.
func (c *RPCClient) TerminalSend(ctx context.Context, params SendParams) (SendResult, error) {
	var res SendResult
	err := c.call(ctx, "terminal.send", params, &res)
	return res, err
}

// TerminalWait waits for terminal completion or status change via terminal.wait.
func (c *RPCClient) TerminalWait(ctx context.Context, params WaitParams) (WaitResult, error) {
	var res WaitResult
	err := c.call(ctx, "terminal.wait", params, &res)
	return res, err
}

// TerminalRead reads output from a terminal via terminal.read.
func (c *RPCClient) TerminalRead(ctx context.Context, params ReadParams) (ReadResult, error) {
	var res ReadResult
	err := c.call(ctx, "terminal.read", params, &res)
	return res, err
}

// TerminalPut uploads raw bytes (up to MaxPutBytes) via terminal.put as base64.
func (c *RPCClient) TerminalPut(ctx context.Context, terminal, name string, data []byte) (PutResult, error) {
	if len(data) > MaxPutBytes {
		return PutResult{}, fmt.Errorf("%w: %d > %d", ErrPutTooLarge, len(data), MaxPutBytes)
	}
	params := PutParams{
		Terminal: terminal,
		Name:     name,
		Data:     base64.StdEncoding.EncodeToString(data),
	}
	var res PutResult
	err := c.call(ctx, "terminal.put", params, &res)
	return res, err
}

// TemplatesList fetches templates via templates.list.
func (c *RPCClient) TemplatesList(ctx context.Context) (TemplatesResult, error) {
	var res TemplatesResult
	err := c.call(ctx, "templates.list", struct{}{}, &res)
	return res, err
}

// SubscribeEvents opens a dedicated connection, invokes events.subscribe, and
// streams EventFrame notifications until ctx is canceled, Close is called, or
// the server closes the stream.
func (c *RPCClient) SubscribeEvents(ctx context.Context, params SubscribeParams) (<-chan EventFrame, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.dialFn == nil {
		return nil, ErrSubscribeUnsupported
	}

	c.mu.Lock()
	if c.closed {
		err := c.closeErr
		if err == nil {
			err = ErrClosed
		}
		c.mu.Unlock()
		return nil, err
	}
	c.wg.Add(1)
	c.mu.Unlock()

	subCtx, subCancel := context.WithCancel(ctx)
	subConn, err := c.dialFn(subCtx)
	if err != nil {
		subCancel()
		c.wg.Done()
		return nil, err
	}

	subDone := make(chan struct{})
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		select {
		case <-subCtx.Done():
			_ = subConn.Close()
		case <-c.done:
			subCancel()
			_ = subConn.Close()
		case <-subDone:
		}
	}()

	cleanupConn := func() {
		subCancel()
		close(subDone)
		_ = subConn.Close()
		<-watcherDone
	}
	cleanup := func() {
		cleanupConn()
		c.wg.Done()
	}

	if err := writeRequest(subConn, nil, rpcRequest{
		JSONRPC: "2.0",
		ID:      1,
		Method:  "events.subscribe",
		Params:  params,
	}); err != nil {
		cleanup()
		if subCtx.Err() != nil {
			return nil, subCtx.Err()
		}
		return nil, err
	}

	reader := bufio.NewReader(subConn)
	var early []EventFrame
	for {
		line, err := readJSONLine(reader)
		if err != nil {
			cleanup()
			if subCtx.Err() != nil {
				return nil, subCtx.Err()
			}
			return nil, err
		}
		if len(line) == 0 {
			continue
		}
		var msg rpcMessage
		if err := json.Unmarshal(line, &msg); err != nil {
			cleanup()
			return nil, fmt.Errorf("hc: decode events.subscribe frame: %w", err)
		}
		if len(msg.ID) == 0 || string(msg.ID) == "null" {
			if msg.Method != "" {
				if frame, ok := decodeEventNotification(msg.Method, msg.Params); ok && len(early) < eventChannelBuffer {
					early = append(early, frame)
				}
			}
			continue
		}
		id, ok := parseID(msg.ID)
		if !ok || id != 1 {
			continue
		}
		if msg.Error != nil {
			cleanup()
			return nil, msg.Error
		}
		var ack SubscribeResult
		if len(msg.Result) > 0 && string(msg.Result) != "null" {
			if err := json.Unmarshal(msg.Result, &ack); err != nil {
				cleanup()
				return nil, fmt.Errorf("hc: decode events.subscribe result: %w", err)
			}
		}
		break
	}

	ch := make(chan EventFrame, eventChannelBuffer)
	go func() {
		defer c.wg.Done()
		defer close(ch)
		defer cleanupConn()

		for _, frame := range early {
			select {
			case ch <- frame:
			case <-subCtx.Done():
				return
			}
		}

		for {
			line, err := readJSONLine(reader)
			if err != nil {
				return
			}
			if len(line) == 0 {
				continue
			}
			var msg rpcMessage
			if err := json.Unmarshal(line, &msg); err != nil {
				return
			}
			if msg.Method == "" {
				continue
			}
			frame, ok := decodeEventNotification(msg.Method, msg.Params)
			if !ok {
				continue
			}
			select {
			case ch <- frame:
			case <-subCtx.Done():
				return
			}
		}
	}()

	return ch, nil
}
