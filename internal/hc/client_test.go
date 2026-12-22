package hc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sync"
	"testing"
	"time"
)

type serverRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type fakeServer struct {
	ln     net.Listener
	sock   string
	mu     sync.Mutex
	calls  []serverRequest
	wg     sync.WaitGroup
	closed chan struct{}
	subGo  func(w io.Writer, params SubscribeParams, stop <-chan struct{})
}

func shortTempSock(t *testing.T) string {
	t.Helper()
	var dir string
	if runtime.GOOS == "windows" {
		dir = t.TempDir()
	} else {
		var err error
		dir, err = os.MkdirTemp("/tmp", "hc-*")
		if err != nil {
			t.Fatalf("MkdirTemp /tmp: %v", err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
	}
	return filepath.Join(dir, "hc.sock")
}

func startFakeUnixServer(t *testing.T, subGo func(w io.Writer, params SubscribeParams, stop <-chan struct{})) *fakeServer {
	t.Helper()
	sock := shortTempSock(t)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen unix %s: %v", sock, err)
	}
	s := &fakeServer{
		ln:     ln,
		sock:   sock,
		closed: make(chan struct{}),
		subGo:  subGo,
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			s.wg.Add(1)
			go func(c net.Conn) {
				defer s.wg.Done()
				defer c.Close()
				s.serveConn(c)
			}(conn)
		}
	}()
	t.Cleanup(func() {
		close(s.closed)
		_ = ln.Close()
		s.wg.Wait()
	})
	return s
}

func (s *fakeServer) record(req serverRequest) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, req)
}

func (s *fakeServer) writeJSON(w io.Writer, mu *sync.Mutex, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if mu != nil {
		mu.Lock()
		defer mu.Unlock()
	}
	_, err = w.Write(b)
	return err
}

func (s *fakeServer) serveConn(conn net.Conn) {
	reader := bufio.NewReader(conn)
	var writeMu sync.Mutex
	for {
		line, err := readJSONLine(reader)
		if err != nil {
			return
		}
		if len(line) == 0 {
			continue
		}
		var req serverRequest
		if err := json.Unmarshal(line, &req); err != nil {
			return
		}
		s.record(req)

		if req.Method == "events.subscribe" {
			var params SubscribeParams
			_ = json.Unmarshal(req.Params, &params)
			if err := s.writeJSON(conn, &writeMu, map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": SubscribeResult{
					SubscriptionID: "sub-1",
					Seq:            10,
					Subscribed:     true,
				},
			}); err != nil {
				return
			}
			if s.subGo != nil {
				s.subGo(&lockedWriter{w: conn, mu: &writeMu}, params, s.closed)
			}
			// Keep connection open until client disconnects or server closes.
			_, _ = io.Copy(io.Discard, reader)
			return
		}

		s.handleRPC(conn, &writeMu, req)
	}
}

type lockedWriter struct {
	w  io.Writer
	mu *sync.Mutex
}

func (lw *lockedWriter) Write(p []byte) (int, error) {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	return lw.w.Write(p)
}

func (s *fakeServer) handleRPC(w io.Writer, mu *sync.Mutex, req serverRequest) {
	reply := func(res any) {
		_ = s.writeJSON(w, mu, map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result":  res,
		})
	}
	replyErr := func(code int, msg string, data any) {
		_ = s.writeJSON(w, mu, map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"error": map[string]any{
				"code":    code,
				"message": msg,
				"data":    data,
			},
		})
	}

	turn0 := 0
	exit0 := 0
	progress := 75
	finished := int64(1700000005000)

	switch req.Method {
	case "hello":
		reply(HelloResult{
			Version:  "0.1.23",
			Protocol: "1.3.2",
			Session:  "test",
			Machine:  "local",
			Server:   "herdr-core",
			OS:       runtime.GOOS,
			Methods:  []string{"hello", "terminal.run", "events.subscribe"},
		})
	case "terminal.run":
		var p RunParams
		_ = json.Unmarshal(req.Params, &p)
		reply(RunResult{
			Address:       "t1",
			Argv:          p.Argv,
			Cwd:           p.Cwd,
			DieWithParent: !p.OutliveParent && !p.NoParent,
			CreatedMs:     1700000000000,
			Labels:        p.Labels,
			Name:          p.Name,
			Parent:        p.Parent,
			State:         "live",
			Status: &Status{
				App:      "codex",
				State:    "working",
				Kind:     "turn",
				Progress: &progress,
				Title:    "running",
				Msg:      "step 1",
			},
			Turn: 1,
			FirstMessage: &FirstMessage{
				Sent:    true,
				Started: true,
				Turn:    &turn0,
			},
		})
	case "terminal.list":
		reply(ListResult{
			Terminals: []Terminal{
				{Address: "t1", Name: "worker-1", State: "live", Labels: map[string]string{"caliper.role": "engineer"}},
			},
		})
	case "terminal.get":
		var p GetParams
		_ = json.Unmarshal(req.Params, &p)
		reply(Terminal{
			Address:    p.Terminal,
			Name:       "worker-1",
			State:      "exited",
			ExitCode:   &exit0,
			FinishedMs: &finished,
			Turn:       2,
		})
	case "terminal.label":
		var p LabelParams
		_ = json.Unmarshal(req.Params, &p)
		reply(Terminal{
			Address: p.Terminal,
			Labels:  p.Labels,
		})
	case "terminal.read":
		var p ReadParams
		_ = json.Unmarshal(req.Params, &p)
		reply(ReadResult{
			Terminal: p.Terminal,
			Text:     "hello world\n",
			Lines:    []string{"hello world"},
			State:    "live",
		})
	case "terminal.wait":
		var p WaitParams
		_ = json.Unmarshal(req.Params, &p)
		reply(WaitResult{
			Terminal: p.Terminal,
			State:    "exited",
			ExitCode: &exit0,
			Turn:     &turn0,
		})
	case "terminal.send":
		var p SendParams
		_ = json.Unmarshal(req.Params, &p)
		if p.If == "working" {
			replyErr(ErrCodeServer, "terminal status mismatch", map[string]string{
				"kind": "status_mismatch",
				"hint": "inspect terminal status before resending",
			})
			return
		}
		reply(SendResult{
			Sent:    true,
			Started: true,
			Turn:    &turn0,
			State:   "live",
		})
	case "terminal.put":
		var p PutParams
		_ = json.Unmarshal(req.Params, &p)
		raw, err := base64.StdEncoding.DecodeString(p.Data)
		if err != nil {
			replyErr(ErrCodeServer, "invalid base64", map[string]string{"kind": "invalid_params"})
			return
		}
		if len(raw) > MaxPutBytes {
			replyErr(ErrCodeServer, "payload too large", map[string]string{"kind": "too_large"})
			return
		}
		reply(PutResult{
			Path: "/tmp/hc-put/" + p.Terminal + "/" + p.Name,
			Size: int64(len(raw)),
		})
	case "terminal.kill":
		reply(map[string]any{"ok": true})
	case "terminal.rm":
		reply(map[string]any{"ok": true})
	case "templates.list":
		reply(TemplatesResult{
			Templates: []TemplateInfo{
				{Name: "codex-impl", Description: "codex worker"},
			},
		})
	case "slow.hang":
		<-s.closed
	default:
		replyErr(-32601, "method not found", "unknown")
	}
}

func TestUnixSocketRPCAndErrors(t *testing.T) {
	srv := startFakeUnixServer(t, nil)
	t.Setenv("HC_SOCKET", srv.sock)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := NewSocketClient(ctx, "test")
	if err != nil {
		t.Fatalf("NewSocketClient: %v", err)
	}
	defer func() {
		if err := client.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	// Hello
	hello, err := client.Hello(ctx, HelloParams{Client: "caliper", Version: "3.0.0"})
	if err != nil {
		t.Fatalf("Hello: %v", err)
	}
	if hello.Version != "0.1.23" || hello.Protocol != "1.3.2" {
		t.Fatalf("unexpected HelloResult: %+v", hello)
	}

	// TerminalRun with direct argv
	timeout := 30.0
	argv := []string{"codex", "--no-daemon", "--sandbox", "read-only"}
	labels := map[string]string{"caliper.swarm": "sw-1", "caliper.member": "rev"}
	runRes, err := client.TerminalRun(ctx, RunParams{
		Argv:          argv,
		Cwd:           "/tmp/repo",
		Name:          "rev",
		Labels:        labels,
		OutliveParent: true,
		NoNotify:      true,
		Timeout:       &timeout,
	})
	if err != nil {
		t.Fatalf("TerminalRun: %v", err)
	}
	if runRes.Address != "t1" || !reflect.DeepEqual(runRes.Argv, argv) || runRes.Cwd != "/tmp/repo" {
		t.Fatalf("unexpected RunResult: %+v", runRes)
	}
	if runRes.DieWithParent {
		t.Fatalf("expected DieWithParent=false when OutliveParent=true")
	}
	if runRes.FirstMessage == nil || !runRes.FirstMessage.Sent || !runRes.FirstMessage.Started {
		t.Fatalf("unexpected FirstMessage: %+v", runRes.FirstMessage)
	}
	if runRes.Status == nil || runRes.Status.Progress == nil || *runRes.Status.Progress != 75 {
		t.Fatalf("unexpected Status: %+v", runRes.Status)
	}

	// List
	listRes, err := client.TerminalList(ctx, ListParams{Labels: labels})
	if err != nil {
		t.Fatalf("TerminalList: %v", err)
	}
	if len(listRes.Terminals) != 1 || listRes.Terminals[0].Address != "t1" {
		t.Fatalf("unexpected ListResult: %+v", listRes)
	}

	// Get
	got, err := client.TerminalGet(ctx, GetParams{Terminal: "t1"})
	if err != nil {
		t.Fatalf("TerminalGet: %v", err)
	}
	if got.ExitCode == nil || *got.ExitCode != 0 || got.FinishedMs == nil {
		t.Fatalf("unexpected TerminalGet: %+v", got)
	}

	// Label
	lblRes, err := client.TerminalLabel(ctx, LabelParams{
		Terminal: "t1",
		Labels:   map[string]string{"caliper.role": "reviewer"},
	})
	if err != nil {
		t.Fatalf("TerminalLabel: %v", err)
	}
	if lblRes.Labels["caliper.role"] != "reviewer" {
		t.Fatalf("unexpected TerminalLabel: %+v", lblRes)
	}

	// Read
	readRes, err := client.TerminalRead(ctx, ReadParams{Terminal: "t1", Lines: 20, Tail: true})
	if err != nil {
		t.Fatalf("TerminalRead: %v", err)
	}
	if readRes.Text != "hello world\n" {
		t.Fatalf("unexpected ReadResult: %+v", readRes)
	}

	// Wait
	waitRes, err := client.TerminalWait(ctx, WaitParams{Terminal: "t1", Children: "all", Timeout: &timeout})
	if err != nil {
		t.Fatalf("TerminalWait: %v", err)
	}
	if waitRes.State != "exited" || waitRes.ExitCode == nil || *waitRes.ExitCode != 0 {
		t.Fatalf("unexpected WaitResult: %+v", waitRes)
	}

	// Send ok
	sendOK, err := client.TerminalSend(ctx, SendParams{Terminal: "t1", Text: "ping"})
	if err != nil {
		t.Fatalf("TerminalSend ok: %v", err)
	}
	if !sendOK.Sent || !sendOK.Started {
		t.Fatalf("unexpected SendResult: %+v", sendOK)
	}

	// Send -32000 status_mismatch
	_, err = client.TerminalSend(ctx, SendParams{Terminal: "t1", Text: "steer", If: "working"})
	if err == nil {
		t.Fatal("expected status_mismatch error, got nil")
	}
	var rpcErr *RPCError
	if !errors.As(err, &rpcErr) {
		t.Fatalf("expected *RPCError, got %T: %v", err, err)
	}
	if rpcErr.Code != ErrCodeServer {
		t.Fatalf("expected code %d, got %d", ErrCodeServer, rpcErr.Code)
	}
	if !IsErrorKind(err, "status_mismatch") {
		t.Fatalf("expected IsErrorKind(status_mismatch)=true, got false: %+v", rpcErr)
	}
	if IsErrorKind(err, "other_kind") {
		t.Fatalf("expected IsErrorKind(other_kind)=false")
	}
	if rpcErr.Data == nil || rpcErr.Data.Hint != "inspect terminal status before resending" {
		t.Fatalf("unexpected RPCError.Data: %+v", rpcErr.Data)
	}

	// Non-object error data resilience
	var nonObj RPCError
	if err := json.Unmarshal([]byte(`{"code":-32601,"message":"missing","data":"unknown"}`), &nonObj); err != nil {
		t.Fatalf("unmarshal non-object data: %v", err)
	}
	if nonObj.Data != nil || string(nonObj.RawData) != `"unknown"` || IsErrorKind(&nonObj, "missing") {
		t.Fatalf("unexpected non-object RPCError: %+v raw=%s", nonObj, string(nonObj.RawData))
	}

	// TemplatesList
	tpls, err := client.TemplatesList(ctx)
	if err != nil {
		t.Fatalf("TemplatesList: %v", err)
	}
	if len(tpls.Templates) != 1 || tpls.Templates[0].Name != "codex-impl" {
		t.Fatalf("unexpected TemplatesResult: %+v", tpls)
	}

	// Kill & Rm
	if err := client.TerminalKill(ctx, KillParams{Terminal: "t1", Signal: "TERM"}); err != nil {
		t.Fatalf("TerminalKill: %v", err)
	}
	if err := client.TerminalRm(ctx, RmParams{Terminal: "t1", Force: true}); err != nil {
		t.Fatalf("TerminalRm: %v", err)
	}
}

func TestTerminalPutValidMaxAndRejectOversize(t *testing.T) {
	srv := startFakeUnixServer(t, nil)
	t.Setenv("HC_SOCKET", srv.sock)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	client, err := NewSocketClient(ctx, "put-test")
	if err != nil {
		t.Fatalf("NewSocketClient: %v", err)
	}
	defer client.Close()

	// Valid small payload
	small := []byte("diff --git a/x b/x\n+hello\n")
	res, err := client.TerminalPut(ctx, "t1", "patch.diff", small)
	if err != nil {
		t.Fatalf("TerminalPut small: %v", err)
	}
	if res.Size != int64(len(small)) || res.Path != "/tmp/hc-put/t1/patch.diff" {
		t.Fatalf("unexpected PutResult: %+v", res)
	}

	// Exact MaxPutBytes boundary (8 MiB) must succeed without hitting line caps.
	exact := bytes.Repeat([]byte("A"), MaxPutBytes)
	resExact, err := client.TerminalPut(ctx, "t1", "exact.bin", exact)
	if err != nil {
		t.Fatalf("TerminalPut exact MaxPutBytes: %v", err)
	}
	if resExact.Size != MaxPutBytes {
		t.Fatalf("expected size %d, got %d", MaxPutBytes, resExact.Size)
	}

	// MaxPutBytes + 1 must be rejected client-side before sending.
	oversize := make([]byte, MaxPutBytes+1)
	_, err = client.TerminalPut(ctx, "t1", "too-big.bin", oversize)
	if !errors.Is(err, ErrPutTooLarge) {
		t.Fatalf("expected ErrPutTooLarge, got %v", err)
	}
}

func TestSubscribeEventsUnixAndCancel(t *testing.T) {
	srv := startFakeUnixServer(t, func(w io.Writer, params SubscribeParams, stop <-chan struct{}) {
		frames := []map[string]any{
			{
				"jsonrpc": "2.0",
				"method":  "events.event",
				"params": map[string]any{
					"seq":      11,
					"type":     "status",
					"terminal": params.Terminal,
					"machine":  "local",
					"data":     map[string]any{"state": "working"},
				},
			},
			{
				"jsonrpc": "2.0",
				"method":  "events.heartbeat",
				"params": map[string]any{
					"seq": 11,
				},
			},
			{
				"jsonrpc": "2.0",
				"method":  "events.missed",
				"params": map[string]any{
					"seq":  15,
					"data": map[string]any{"dropped": 3},
				},
			},
		}
		for _, f := range frames {
			b, _ := json.Marshal(f)
			b = append(b, '\n')
			_, _ = w.Write(b)
		}
		<-stop
	})
	t.Setenv("HC_SOCKET", srv.sock)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := NewSocketClient(ctx, "sub-test")
	if err != nil {
		t.Fatalf("NewSocketClient: %v", err)
	}
	defer client.Close()

	subCtx, subCancel := context.WithCancel(ctx)
	ch, err := client.SubscribeEvents(subCtx, SubscribeParams{
		Terminal: "t1",
		Labels:   map[string]string{"caliper.swarm": "sw-1"},
	})
	if err != nil {
		t.Fatalf("SubscribeEvents: %v", err)
	}

	var got []EventFrame
	for i := 0; i < 3; i++ {
		select {
		case f, ok := <-ch:
			if !ok {
				t.Fatalf("channel closed prematurely after %d frames", i)
			}
			got = append(got, f)
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for frame %d", i)
		}
	}

	if got[0].Kind != "event" || got[0].Seq != 11 || got[0].Type != "status" || got[0].Terminal != "t1" {
		t.Fatalf("unexpected event frame: %+v", got[0])
	}
	if got[1].Kind != "heartbeat" || got[1].Seq != 11 {
		t.Fatalf("unexpected heartbeat frame: %+v", got[1])
	}
	if got[2].Kind != "missed" || got[2].Seq != 15 || !bytes.Contains(got[2].Data, []byte(`"dropped":3`)) {
		t.Fatalf("unexpected missed frame: %+v data=%s", got[2], string(got[2].Data))
	}

	// Ensure control RPC stays responsive while subscription is open.
	hello, err := client.Hello(ctx, HelloParams{Client: "caliper"})
	if err != nil || hello.Version != "0.1.23" {
		t.Fatalf("control RPC during subscription failed: %+v err=%v", hello, err)
	}

	// Cancel subscription and verify channel closes cleanly.
	subCancel()
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("expected channel to close after cancel")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for event channel close after cancel")
	}
}

func TestNetPipeDialClientAndUnsupportedSubscribe(t *testing.T) {
	srv := &fakeServer{closed: make(chan struct{})}
	defer close(srv.closed)

	clientConn, serverConn := net.Pipe()
	go func() {
		defer serverConn.Close()
		srv.serveConn(serverConn)
	}()

	// Without dialFn, SubscribeEvents returns ErrSubscribeUnsupported.
	client := NewDialClient(clientConn, nil)
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	hello, err := client.Hello(ctx, HelloParams{Client: "pipe"})
	if err != nil || hello.Protocol != "1.3.2" {
		t.Fatalf("net.Pipe Hello failed: %+v err=%v", hello, err)
	}
	if _, err := client.SubscribeEvents(ctx, SubscribeParams{}); !errors.Is(err, ErrSubscribeUnsupported) {
		t.Fatalf("expected ErrSubscribeUnsupported, got %v", err)
	}

	// With dialFn over net.Pipe, SubscribeEvents uses dedicated pipe.
	c2, s2 := net.Pipe()
	go func() {
		defer s2.Close()
		srv.serveConn(s2)
	}()
	srvSub := &fakeServer{
		closed: srv.closed,
		subGo: func(w io.Writer, params SubscribeParams, stop <-chan struct{}) {
			b, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"method":  "notification",
				"params":  map[string]any{"kind": "event", "seq": 1, "type": "output", "terminal": "t9"},
			})
			_, _ = w.Write(append(b, '\n'))
			<-stop
		},
	}
	dialClient := NewDialClient(c2, func(context.Context) (net.Conn, error) {
		sc, ss := net.Pipe()
		go func() {
			defer ss.Close()
			srvSub.serveConn(ss)
		}()
		return sc, nil
	})
	defer dialClient.Close()

	subCtx, subCancel := context.WithCancel(ctx)
	defer subCancel()
	ch, err := dialClient.SubscribeEvents(subCtx, SubscribeParams{})
	if err != nil {
		t.Fatalf("net.Pipe SubscribeEvents: %v", err)
	}
	select {
	case f, ok := <-ch:
		if !ok || f.Kind != "event" || f.Terminal != "t9" {
			t.Fatalf("unexpected pipe event frame: ok=%v frame=%+v", ok, f)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for net.Pipe event")
	}
	subCancel()
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("expected pipe channel close")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for pipe channel close")
	}
}

func TestConnectClientHelperProcess(t *testing.T) {
	if os.Getenv("CALIPER_TEST_HC_CONNECT") == "1" {
		srv := &fakeServer{
			closed: make(chan struct{}),
			subGo: func(w io.Writer, params SubscribeParams, stop <-chan struct{}) {
				b, _ := json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"method":  "events.heartbeat",
					"params":  map[string]any{"seq": 99},
				})
				_, _ = w.Write(append(b, '\n'))
			},
		}
		defer close(srv.closed)
		r := bufio.NewReader(os.Stdin)
		var mu sync.Mutex
		for {
			line, err := readJSONLine(r)
			if err != nil {
				return
			}
			if len(line) == 0 {
				continue
			}
			var req serverRequest
			if err := json.Unmarshal(line, &req); err != nil {
				return
			}
			if req.Method == "events.subscribe" {
				var p SubscribeParams
				_ = json.Unmarshal(req.Params, &p)
				_ = srv.writeJSON(os.Stdout, &mu, map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  SubscribeResult{Subscribed: true, Seq: 99},
				})
				srv.subGo(&lockedWriter{w: os.Stdout, mu: &mu}, p, srv.closed)
				_, _ = io.Copy(io.Discard, r)
				return
			}
			srv.handleRPC(os.Stdout, &mu, req)
		}
	}

	t.Setenv("CALIPER_TEST_HC_CONNECT", "1")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Wait: `connect` is passed as argv[1]; use a small wrapper only when needed.
	// Instead, pass os.Args[0] only when helper mode ignores args — test directly via spawnConnect?
	// No, test NewConnectClient with a tiny shell wrapper on Unix.
	if runtime.GOOS == "windows" {
		t.Skip("shell wrapper helper skipped on windows")
	}
	dir := t.TempDir()
	wrapper := filepath.Join(dir, "fake-hc")
	script := "#!/bin/sh\nexec \"" + os.Args[0] + "\" -test.run=^TestConnectClientHelperProcess$\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatalf("write wrapper: %v", err)
	}

	client, err := NewConnectClient(ctx, wrapper, "demo")
	if err != nil {
		t.Fatalf("NewConnectClient: %v", err)
	}
	defer client.Close()

	hello, err := client.Hello(ctx, HelloParams{Client: "connect-test"})
	if err != nil || hello.Version != "0.1.23" {
		t.Fatalf("connect Hello failed: %+v err=%v", hello, err)
	}

	subCtx, subCancel := context.WithCancel(ctx)
	defer subCancel()
	ch, err := client.SubscribeEvents(subCtx, SubscribeParams{})
	if err != nil {
		t.Fatalf("connect SubscribeEvents: %v", err)
	}
	select {
	case f, ok := <-ch:
		if !ok || f.Kind != "heartbeat" || f.Seq != 99 {
			t.Fatalf("unexpected connect heartbeat: ok=%v frame=%+v", ok, f)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for connect heartbeat")
	}
}

func TestResolveEndpointAndContextCancel(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Setenv("HC_SOCKET", "/tmp/explicit-hc.sock")
		got, err := ResolveEndpoint("anything")
		if err != nil || got != "/tmp/explicit-hc.sock" {
			t.Fatalf("HC_SOCKET override failed: %q err=%v", got, err)
		}

		xdg := t.TempDir()
		t.Setenv("HC_SOCKET", "")
		t.Setenv("XDG_RUNTIME_DIR", xdg)
		want := filepath.Join(xdg, "herdr-core", "default.sock")
		got, err = ResolveEndpoint("")
		if err != nil || got != want {
			t.Fatalf("XDG default endpoint: got %q want %q err=%v", got, want, err)
		}

		if _, err := ResolveEndpoint("../escape"); err == nil {
			t.Fatal("expected error for invalid session name")
		}
	}

	// In-flight RPC honors context cancellation.
	srv := startFakeUnixServer(t, nil)
	t.Setenv("HC_SOCKET", srv.sock)
	client, err := NewSocketClient(context.Background(), "cancel")
	if err != nil {
		t.Fatalf("NewSocketClient: %v", err)
	}
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err = client.call(ctx, "slow.hang", struct{}{}, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
}
