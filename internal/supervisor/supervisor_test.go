package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kovarit/caliper/internal/board"
	"github.com/kovarit/caliper/internal/hc"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(t time.Time) *fakeClock {
	return &fakeClock{now: t.UTC()}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type mockHC struct {
	mu            sync.Mutex
	terminals     []hc.Terminal
	listCalls     int
	listErr       error
	listHook      func(call int, params hc.ListParams) (hc.ListResult, error)
	subCalls      int
	subErr        error
	subCh         chan hc.EventFrame
	subHook       func(call int, params hc.SubscribeParams) (<-chan hc.EventFrame, error)
	sends         []hc.SendParams
	sendHook      func(call int, params hc.SendParams) (hc.SendResult, error)
	lastSubParams hc.SubscribeParams
	lastList      hc.ListParams
}

func newMockHC() *mockHC {
	return &mockHC{
		subCh: make(chan hc.EventFrame, 64),
	}
}

func (m *mockHC) Hello(context.Context, hc.HelloParams) (hc.HelloResult, error) {
	return hc.HelloResult{}, nil
}

func (m *mockHC) TerminalRun(context.Context, hc.RunParams) (hc.RunResult, error) {
	return hc.RunResult{}, nil
}

func (m *mockHC) TerminalList(_ context.Context, params hc.ListParams) (hc.ListResult, error) {
	m.mu.Lock()
	m.listCalls++
	call := m.listCalls
	m.lastList = params
	hook := m.listHook
	err := m.listErr
	terms := append([]hc.Terminal(nil), m.terminals...)
	m.mu.Unlock()

	if hook != nil {
		return hook(call, params)
	}
	if err != nil {
		return hc.ListResult{}, err
	}
	return hc.ListResult{Terminals: terms}, nil
}

func (m *mockHC) TerminalGet(context.Context, hc.GetParams) (hc.Terminal, error) {
	return hc.Terminal{}, errors.New("not implemented")
}

func (m *mockHC) TerminalKill(context.Context, hc.KillParams) error { return nil }
func (m *mockHC) TerminalRm(context.Context, hc.RmParams) error     { return nil }
func (m *mockHC) TerminalLabel(context.Context, hc.LabelParams) (hc.Terminal, error) {
	return hc.Terminal{}, nil
}

func (m *mockHC) TerminalSend(_ context.Context, params hc.SendParams) (hc.SendResult, error) {
	m.mu.Lock()
	m.sends = append(m.sends, params)
	call := len(m.sends)
	hook := m.sendHook
	m.mu.Unlock()

	if hook != nil {
		return hook(call, params)
	}
	return hc.SendResult{Sent: true, Started: true}, nil
}

func (m *mockHC) TerminalWait(context.Context, hc.WaitParams) (hc.WaitResult, error) {
	return hc.WaitResult{}, nil
}

func (m *mockHC) TerminalRead(context.Context, hc.ReadParams) (hc.ReadResult, error) {
	return hc.ReadResult{}, nil
}

func (m *mockHC) TerminalPut(context.Context, string, string, []byte) (hc.PutResult, error) {
	return hc.PutResult{}, nil
}

func (m *mockHC) TemplatesList(context.Context) (hc.TemplatesResult, error) {
	return hc.TemplatesResult{}, nil
}

func (m *mockHC) SubscribeEvents(_ context.Context, params hc.SubscribeParams) (<-chan hc.EventFrame, error) {
	m.mu.Lock()
	m.subCalls++
	call := m.subCalls
	m.lastSubParams = params
	hook := m.subHook
	err := m.subErr
	ch := m.subCh
	m.mu.Unlock()

	if hook != nil {
		return hook(call, params)
	}
	if err != nil {
		return nil, err
	}
	return ch, nil
}

func (m *mockHC) Close() error { return nil }

func (m *mockHC) setTerminals(terms ...hc.Terminal) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.terminals = append([]hc.Terminal(nil), terms...)
}

func (m *mockHC) getSends() []hc.SendParams {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]hc.SendParams(nil), m.sends...)
}

func (m *mockHC) getListCalls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.listCalls
}

func (m *mockHC) getSubCalls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.subCalls
}

func initTestSwarm(t *testing.T, swarmID string) *board.Store {
	t.Helper()
	store, err := board.InitSwarm(t.TempDir(), board.Meta{
		SwarmID:            swarmID,
		Title:              "test swarm",
		RepoRoot:           t.TempDir(),
		SupervisorTerminal: "t-sup",
		CoordinatorMember:  "coordinator",
	}, board.Member{
		Name:         "coordinator",
		Role:         "lead",
		Engine:       "claude",
		Terminal:     "t-coord",
		State:        board.StateWaiting,
		StatusSource: statusSourceOSC7501,
	})
	if err != nil {
		t.Fatalf("InitSwarm: %v", err)
	}
	return store
}

func startSupervisor(t *testing.T, cfg Config) (cancel context.CancelFunc, done <-chan error) {
	t.Helper()
	sup, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancelFn := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- sup.Run(ctx)
	}()
	return cancelFn, errCh
}

func waitFor(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %v waiting for: %s", timeout, desc)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func stopSupervisor(t *testing.T, cancel context.CancelFunc, done <-chan error) {
	t.Helper()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("supervisor did not stop after cancel")
	}
}

func countEvents(t *testing.T, store *board.Store, evType string) int {
	t.Helper()
	evs, err := store.ReadEvents(0)
	if err != nil {
		t.Fatalf("ReadEvents: %v", err)
	}
	n := 0
	for _, ev := range evs {
		if ev.Type == evType {
			n++
		}
	}
	return n
}

func TestNewValidationAndDefaults(t *testing.T) {
	store := initTestSwarm(t, "sw-defaults")
	client := newMockHC()

	if _, err := New(Config{HC: client}); err == nil {
		t.Fatal("expected error when Store is nil")
	}
	if _, err := New(Config{Store: store}); err == nil {
		t.Fatal("expected error when HC is nil")
	}
	if _, err := New(Config{SwarmID: "other-swarm", Store: store, HC: client}); err == nil {
		t.Fatal("expected error when SwarmID mismatches Store.SwarmID()")
	}

	sup, err := New(Config{Store: store, HC: client})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if sup.cfg.SwarmID != "sw-defaults" {
		t.Fatalf("expected SwarmID sw-defaults, got %q", sup.cfg.SwarmID)
	}
	if sup.cfg.PollInterval != defaultPollInterval {
		t.Fatalf("expected default PollInterval %v, got %v", defaultPollInterval, sup.cfg.PollInterval)
	}
	if sup.cfg.IdleGrace != defaultIdleGrace {
		t.Fatalf("expected default IdleGrace %v, got %v", defaultIdleGrace, sup.cfg.IdleGrace)
	}
	if sup.cfg.StallThreshold != defaultStallThreshold {
		t.Fatalf("expected default StallThreshold %v, got %v", defaultStallThreshold, sup.cfg.StallThreshold)
	}
	if sup.cfg.MaxDeliveryAttempts != defaultMaxDeliveryAttempts {
		t.Fatalf("expected default MaxDeliveryAttempts %d, got %d", defaultMaxDeliveryAttempts, sup.cfg.MaxDeliveryAttempts)
	}
	if sup.cfg.Now == nil {
		t.Fatal("expected default Now function")
	}
}

func TestEventSyncOSC7501LifecycleAndMissedResync(t *testing.T) {
	store := initTestSwarm(t, "sw-events")
	if err := store.AddMember(board.Member{
		Name:     "w1",
		Role:     "engineer",
		Engine:   "codex",
		Terminal: "t1",
		State:    board.StateStarting,
	}); err != nil {
		t.Fatalf("AddMember w1: %v", err)
	}
	if err := store.AddMember(board.Member{
		Name:     "w2",
		Role:     "reviewer",
		Engine:   "claude",
		Terminal: "t2",
		State:    board.StateStarting,
	}); err != nil {
		t.Fatalf("AddMember w2: %v", err)
	}

	client := newMockHC()
	client.setTerminals(
		hc.Terminal{
			Address: "t-sup",
			State:   "running",
			Labels:  map[string]string{labelSwarm: "sw-events", labelSupervisor: "1"},
		},
		hc.Terminal{
			Address: "t1",
			State:   "running",
			Labels:  map[string]string{labelSwarm: "sw-events", labelMember: "w1"},
			Status:  &hc.Status{State: "working"},
		},
	)

	cancel, done := startSupervisor(t, Config{
		SwarmID:      "sw-events",
		Store:        store,
		HC:           client,
		PollInterval: 20 * time.Millisecond,
	})
	defer stopSupervisor(t, cancel, done)

	// Verify initial subscribe filter and initial resync moved w1 -> working (osc7501).
	waitFor(t, time.Second, "w1 working via initial resync", func() bool {
		r, err := store.GetRoster()
		return err == nil && r.Members["w1"].State == board.StateWorking && r.Members["w1"].StatusSource == statusSourceOSC7501
	})
	client.mu.Lock()
	subSwarm := client.lastSubParams.Labels[labelSwarm]
	listAll := client.lastList.All
	client.mu.Unlock()
	if subSwarm != "sw-events" {
		t.Fatalf("expected subscribe label %s=sw-events, got %q", labelSwarm, subSwarm)
	}
	if !listAll {
		t.Fatal("expected TerminalList All=true during resync")
	}

	// Send OSC 7501 blocked status with kind + msg.
	client.subCh <- hc.EventFrame{
		Kind:     "event",
		Type:     "status",
		Terminal: "t1",
		Data:     json.RawMessage(`{"status":{"state":"blocked","kind":"permission","msg":"Allow write?"}}`),
	}
	waitFor(t, time.Second, "w1 blocked with error", func() bool {
		r, err := store.GetRoster()
		return err == nil &&
			r.Members["w1"].State == board.StateBlocked &&
			r.Members["w1"].StatusSource == statusSourceOSC7501 &&
			strings.Contains(r.Members["w1"].LastError, "permission") &&
			strings.Contains(r.Members["w1"].LastError, "Allow write?")
	})

	// Send OSC 7501 idle -> waiting, clearing LastError.
	client.subCh <- hc.EventFrame{
		Kind:     "event",
		Type:     "status",
		Terminal: "t1",
		Data:     json.RawMessage(`{"status":{"state":"idle"}}`),
	}
	waitFor(t, time.Second, "w1 waiting cleared error", func() bool {
		r, err := store.GetRoster()
		return err == nil && r.Members["w1"].State == board.StateWaiting && r.Members["w1"].LastError == ""
	})

	// Send OSC 7501 done -> emits distinct semantic member_state event even while already waiting.
	beforeStateEvs := countEvents(t, store, board.EventMemberState)
	client.subCh <- hc.EventFrame{
		Kind:     "event",
		Type:     "status",
		Terminal: "t1",
		Data:     json.RawMessage(`{"status":{"state":"done","kind":"ok"}}`),
	}
	waitFor(t, time.Second, "done event recorded", func() bool {
		return countEvents(t, store, board.EventMemberState) > beforeStateEvs
	})

	// Send OSC 7501 error event with nested stale running terminal object.
	exitCode := 2
	client.subCh <- hc.EventFrame{
		Kind:     "event",
		Type:     "finished",
		Terminal: "t1",
		Data:     json.RawMessage(`{"exit_code":2,"terminal":{"address":"t1","state":"running","labels":{"caliper.swarm":"sw-events","caliper.member":"w1"}}}`),
	}
	waitFor(t, time.Second, "w1 killed on finished even with stale running terminalObj", func() bool {
		r, err := store.GetRoster()
		return err == nil &&
			r.Members["w1"].State == board.StateKilled &&
			strings.Contains(r.Members["w1"].LastError, "exit_code=2")
	})

	// Verify missed frame triggers immediate TerminalList resync updating w2.
	beforeList := client.getListCalls()
	client.setTerminals(
		hc.Terminal{
			Address: "t2",
			State:   "running",
			Labels:  map[string]string{labelSwarm: "sw-events", labelMember: "w2"},
			Status:  &hc.Status{State: "working"},
		},
	)
	client.subCh <- hc.EventFrame{Kind: "missed", Seq: 99}
	waitFor(t, time.Second, "missed triggered resync for w2", func() bool {
		r, err := store.GetRoster()
		return client.getListCalls() > beforeList && err == nil && r.Members["w2"].State == board.StateWorking
	})

	// Verify previously-seen terminal t2 vanishing on resync marks w2 lost/killed,
	// while unseen external coordinator t-coord stays alive!
	client.setTerminals()
	client.subCh <- hc.EventFrame{Kind: "missed", Seq: 100}
	waitFor(t, time.Second, "w2 marked lost after vanishing", func() bool {
		r, err := store.GetRoster()
		return err == nil &&
			r.Members["w2"].State == board.StateKilled &&
			r.Members["w2"].LastError == "terminal lost" &&
			r.Members["coordinator"].State == board.StateWaiting
	})

	// Check events.jsonl recorded member_state and member_killed with exit_code.
	evs, err := store.ReadEvents(0)
	if err != nil {
		t.Fatalf("ReadEvents: %v", err)
	}
	foundW1Killed := false
	foundDone := false
	for _, ev := range evs {
		if ev.Type == board.EventMemberKilled && ev.Member == "w1" {
			if code, ok := ev.Data["exit_code"].(float64); ok && int(code) == exitCode && ev.Data["reason"] == "finished" {
				foundW1Killed = true
			}
		}
		if ev.Type == board.EventMemberState && ev.Member == "w1" && ev.Data["osc_state"] == "done" {
			foundDone = true
		}
	}
	if !foundW1Killed {
		t.Fatalf("expected member_killed event with exit_code=2 and reason=finished for w1; events=%+v", evs)
	}
	if !foundDone {
		t.Fatalf("expected member_state event with osc_state=done for w1; events=%+v", evs)
	}

	// Verify snapshot.json reflects latest killed states.
	snap, err := store.GetSnapshot()
	if err != nil {
		t.Fatalf("GetSnapshot: %v", err)
	}
	for _, m := range snap.Members {
		if m.Name == "w1" && m.State != board.StateKilled {
			t.Fatalf("expected snapshot w1 killed, got %s", m.State)
		}
	}
}

func TestSubscribeFailureFallbackAndReconnect(t *testing.T) {
	store := initTestSwarm(t, "sw-sub-fallback")
	if err := store.AddMember(board.Member{
		Name:     "w1",
		Role:     "engineer",
		Engine:   "codex",
		Terminal: "t1",
		State:    board.StateStarting,
	}); err != nil {
		t.Fatalf("AddMember: %v", err)
	}

	clock := newFakeClock(time.Date(2026, 12, 22, 3, 0, 0, 0, time.UTC))
	client := newMockHC()
	reconnectedCh := make(chan hc.EventFrame, 8)
	client.subHook = func(call int, _ hc.SubscribeParams) (<-chan hc.EventFrame, error) {
		if call == 1 {
			return nil, errors.New("subscribe unavailable")
		}
		return reconnectedCh, nil
	}
	client.setTerminals(hc.Terminal{
		Address: "t1",
		State:   "running",
		Labels:  map[string]string{labelSwarm: "sw-sub-fallback", labelMember: "w1"},
		Status:  &hc.Status{State: "working"},
	})

	cancel, done := startSupervisor(t, Config{
		SwarmID:      "sw-sub-fallback",
		Store:        store,
		HC:           client,
		PollInterval: 15 * time.Millisecond,
		Now:          clock.Now,
	})
	defer stopSupervisor(t, cancel, done)

	// Even though initial subscribe failed, fallback TerminalList synced w1.
	waitFor(t, time.Second, "fallback resync updated w1", func() bool {
		r, err := store.GetRoster()
		return err == nil && r.Members["w1"].State == board.StateWorking
	})

	// Advance fake clock past initial backoff so retry succeeds.
	clock.Advance(time.Second)
	waitFor(t, time.Second, "subscribe reconnected", func() bool {
		return client.getSubCalls() >= 2
	})

	reconnectedCh <- hc.EventFrame{
		Kind:     "event",
		Type:     "status",
		Terminal: "t1",
		Data:     json.RawMessage(`{"state":"idle"}`),
	}
	waitFor(t, time.Second, "event delivered after reconnect", func() bool {
		r, err := store.GetRoster()
		return err == nil && r.Members["w1"].State == board.StateWaiting
	})
}

func TestNonOSC7501WorkerFallback(t *testing.T) {
	store := initTestSwarm(t, "sw-fallback")
	if err := store.AddMember(board.Member{
		Name:     "gem",
		Role:     "researcher",
		Engine:   "gemini",
		Terminal: "t-gem",
		State:    board.StateStarting,
	}); err != nil {
		t.Fatalf("AddMember gem: %v", err)
	}
	if err := store.AddMember(board.Member{
		Name:         "grok-mcp",
		Role:         "engineer",
		Engine:       "grok",
		Terminal:     "t-grok",
		State:        board.StateWorking,
		StatusSource: statusSourceMCPFallback,
	}); err != nil {
		t.Fatalf("AddMember grok-mcp: %v", err)
	}

	client := newMockHC()
	client.setTerminals(
		hc.Terminal{
			Address: "t-gem",
			State:   "running",
			Labels:  map[string]string{labelSwarm: "sw-fallback", labelMember: "gem"},
			Status:  nil,
		},
		hc.Terminal{
			Address: "t-grok",
			State:   "running",
			Labels:  map[string]string{labelSwarm: "sw-fallback", labelMember: "grok-mcp"},
			Status:  nil,
		},
	)

	cancel, done := startSupervisor(t, Config{
		SwarmID:      "sw-fallback",
		Store:        store,
		HC:           client,
		PollInterval: 15 * time.Millisecond,
	})
	defer stopSupervisor(t, cancel, done)

	waitFor(t, time.Second, "non-OSC workers updated", func() bool {
		r, err := store.GetRoster()
		if err != nil {
			return false
		}
		return r.Members["gem"].StatusSource == statusSourceProcessFallback &&
			r.Members["gem"].State == board.StateWaiting &&
			r.Members["grok-mcp"].StatusSource == statusSourceMCPFallback &&
			r.Members["grok-mcp"].State == board.StateWorking
	})

	// Post mentioning non-OSC alive worker gem should deliver without Force.
	if _, err := store.AppendPost(board.Post{
		From: "coordinator",
		Kind: board.KindBrief,
		Body: "@gem please research this",
	}); err != nil {
		t.Fatalf("AppendPost: %v", err)
	}

	waitFor(t, time.Second, "gem wakeup delivered", func() bool {
		pending, err := store.GetPendingDeliveries()
		return err == nil && len(pending) == 0 && len(client.getSends()) == 1
	})
	sends := client.getSends()
	if sends[0].Force {
		t.Fatal("expected Force=false for non-OSC fallback delivery")
	}
	if sends[0].If != "" {
		t.Fatalf("expected empty If for non-OSC fallback delivery, got %q", sends[0].If)
	}
	if sends[0].Terminal != "t-gem" {
		t.Fatalf("expected delivery to t-gem, got %q", sends[0].Terminal)
	}
}

func TestMentionDeliveryLifecycleAndNeverForce(t *testing.T) {
	t.Run("delivered_self_contained_without_force", func(t *testing.T) {
		store := initTestSwarm(t, "sw-deliver-ok")
		if err := store.AddMember(board.Member{
			Name:         "w1",
			Role:         "engineer",
			Engine:       "codex",
			Terminal:     "t1",
			State:        board.StateWaiting,
			StatusSource: statusSourceOSC7501,
			LastReadSeq:  1,
		}); err != nil {
			t.Fatalf("AddMember: %v", err)
		}
		postInit, err := store.AppendPost(board.Post{
			From: "coordinator",
			Kind: board.KindUpdate,
			Body: "initial context",
		})
		if err != nil {
			t.Fatalf("AppendPost init: %v", err)
		}
		if err := store.MarkRead("w1", postInit.Seq); err != nil {
			t.Fatalf("MarkRead: %v", err)
		}

		client := newMockHC()
		client.setTerminals(hc.Terminal{
			Address: "t1",
			State:   "running",
			Labels:  map[string]string{labelSwarm: "sw-deliver-ok", labelMember: "w1"},
			Status:  &hc.Status{State: "idle"},
		})

		post, err := store.AppendPost(board.Post{
			From: "coordinator",
			Kind: board.KindBrief,
			Body: "@w1 check this",
		})
		if err != nil {
			t.Fatalf("AppendPost: %v", err)
		}

		cancel, done := startSupervisor(t, Config{
			SwarmID:      "sw-deliver-ok",
			Store:        store,
			HC:           client,
			PollInterval: 15 * time.Millisecond,
		})
		defer stopSupervisor(t, cancel, done)

		waitFor(t, time.Second, "delivery_ok", func() bool {
			return countEvents(t, store, board.EventDeliveryOK) == 1
		})
		sends := client.getSends()
		if len(sends) != 1 {
			t.Fatalf("expected 1 send, got %d", len(sends))
		}
		got := sends[0]
		if got.Force {
			t.Fatal("Force must never be true")
		}
		if got.If != "idle" {
			t.Fatalf("expected If=idle for OSC 7501 idle target, got %q", got.If)
		}
		if strings.ContainsAny(got.Text, "\r\n") {
			t.Fatalf("expected single-line wakeup text, got %q", got.Text)
		}
		for _, want := range []string{"sw-deliver-ok", "to=w1", "#2", "from coordinator", "swarm_read(since=1)", "caliper swarm read --swarm sw-deliver-ok --since 1"} {
			if !strings.Contains(got.Text, want) {
				t.Fatalf("wakeup text %q missing %q (post seq=%d)", got.Text, want, post.Seq)
			}
		}
	})

	t.Run("blocked_target_defers_then_fails_with_stall_alert", func(t *testing.T) {
		store := initTestSwarm(t, "sw-blocked")
		if err := store.AddMember(board.Member{
			Name:         "w1",
			Role:         "engineer",
			Engine:       "codex",
			Terminal:     "t1",
			State:        board.StateBlocked,
			StatusSource: statusSourceOSC7501,
		}); err != nil {
			t.Fatalf("AddMember: %v", err)
		}
		if _, err := store.AppendPost(board.Post{
			From: "coordinator",
			Kind: board.KindBrief,
			Body: "@w1 blocked task",
		}); err != nil {
			t.Fatalf("AppendPost: %v", err)
		}

		clock := newFakeClock(time.Date(2026, 12, 22, 3, 10, 0, 0, time.UTC))
		client := newMockHC()
		client.setTerminals(hc.Terminal{
			Address: "t1",
			State:   "running",
			Labels:  map[string]string{labelSwarm: "sw-blocked", labelMember: "w1"},
			Status:  &hc.Status{State: "blocked", Kind: "permission", Msg: "pending approval"},
		})

		cancel, done := startSupervisor(t, Config{
			SwarmID:             "sw-blocked",
			Store:               store,
			HC:                  client,
			PollInterval:        15 * time.Millisecond,
			MaxDeliveryAttempts: 3,
			Now:                 clock.Now,
		})
		defer stopSupervisor(t, cancel, done)

		waitFor(t, time.Second, "first deferral", func() bool {
			p, err := store.GetPendingDeliveries()
			return err == nil && len(p) == 1 && p[0].Status == board.DeliveryDeferred && p[0].Attempts == 1
		})
		// Ensure backoff prevents immediate retry before clock advances.
		time.Sleep(50 * time.Millisecond)
		p, err := store.GetPendingDeliveries()
		if err != nil {
			t.Fatalf("GetPendingDeliveries: %v", err)
		}
		if len(p) != 1 || p[0].Attempts != 1 {
			t.Fatalf("expected attempt to stay at 1 during backoff, got %+v", p)
		}

		// Advance past attempt 2 backoff.
		clock.Advance(20 * time.Millisecond)
		waitFor(t, time.Second, "second deferral", func() bool {
			p, err := store.GetPendingDeliveries()
			return err == nil && len(p) == 1 && p[0].Attempts == 2
		})

		// Advance past attempt 3 backoff -> failed + stall_alert.
		clock.Advance(40 * time.Millisecond)
		waitFor(t, time.Second, "delivery_failed and stall_alert", func() bool {
			return countEvents(t, store, board.EventDeliveryFailed) == 1 &&
				countEvents(t, store, board.EventStallAlert) == 1
		})

		for _, s := range client.getSends() {
			if s.Force {
				t.Fatal("Force must never be true")
			}
			if s.Terminal == "t1" {
				t.Fatalf("must never send to blocked worker t1, got %+v", s)
			}
		}
	})

	t.Run("status_mismatch_defers_and_retries_after_idle", func(t *testing.T) {
		store := initTestSwarm(t, "sw-mismatch")
		if err := store.AddMember(board.Member{
			Name:         "w1",
			Role:         "engineer",
			Engine:       "claude",
			Terminal:     "t1",
			State:        board.StateWaiting,
			StatusSource: statusSourceOSC7501,
		}); err != nil {
			t.Fatalf("AddMember: %v", err)
		}
		if _, err := store.AppendPost(board.Post{
			From: "coordinator",
			Kind: board.KindBrief,
			Body: "@w1 retry me",
		}); err != nil {
			t.Fatalf("AppendPost: %v", err)
		}

		clock := newFakeClock(time.Date(2026, 12, 22, 3, 20, 0, 0, time.UTC))
		client := newMockHC()
		client.setTerminals(hc.Terminal{
			Address: "t1",
			State:   "running",
			Labels:  map[string]string{labelSwarm: "sw-mismatch", labelMember: "w1"},
			Status:  &hc.Status{State: "idle"},
		})
		client.sendHook = func(call int, params hc.SendParams) (hc.SendResult, error) {
			if params.Force {
				t.Errorf("send %d set Force=true", call)
			}
			if call == 1 {
				return hc.SendResult{}, &hc.RPCError{
					Code:    hc.ErrCodeServer,
					Message: "terminal not idle",
					Data:    &hc.RPCErrorData{Kind: "status_mismatch", Hint: "retry when idle"},
				}
			}
			return hc.SendResult{Sent: true, Started: true}, nil
		}

		cancel, done := startSupervisor(t, Config{
			SwarmID:             "sw-mismatch",
			Store:               store,
			HC:                  client,
			PollInterval:        15 * time.Millisecond,
			MaxDeliveryAttempts: 3,
			Now:                 clock.Now,
		})
		defer stopSupervisor(t, cancel, done)

		waitFor(t, time.Second, "deferred after status_mismatch", func() bool {
			p, err := store.GetPendingDeliveries()
			return err == nil && len(p) == 1 && p[0].Status == board.DeliveryDeferred && strings.Contains(p[0].LastError, "status_mismatch")
		})

		clock.Advance(25 * time.Millisecond)
		waitFor(t, time.Second, "delivered on retry", func() bool {
			return countEvents(t, store, board.EventDeliveryOK) == 1
		})
		if len(client.getSends()) != 2 {
			t.Fatalf("expected 2 send attempts, got %d", len(client.getSends()))
		}
	})

	t.Run("never_delivers_to_supervisor_or_killed", func(t *testing.T) {
		store := initTestSwarm(t, "sw-skip-targets")
		if err := store.AddMember(board.Member{
			Name:     "sup-member",
			Role:     "system",
			Engine:   "none",
			Terminal: "t-sup",
			State:    board.StateWaiting,
		}); err != nil {
			t.Fatalf("AddMember sup-member: %v", err)
		}
		if err := store.AddMember(board.Member{
			Name:     "dead-worker",
			Role:     "engineer",
			Engine:   "codex",
			Terminal: "t-dead",
			State:    board.StateWaiting,
		}); err != nil {
			t.Fatalf("AddMember dead-worker: %v", err)
		}
		if _, err := store.AppendPost(board.Post{
			From: "coordinator",
			Kind: board.KindBrief,
			Body: "@sup-member @dead-worker hello",
		}); err != nil {
			t.Fatalf("AppendPost: %v", err)
		}
		if err := store.RemoveMember("dead-worker"); err != nil {
			t.Fatalf("RemoveMember: %v", err)
		}

		client := newMockHC()
		cancel, done := startSupervisor(t, Config{
			SwarmID:      "sw-skip-targets",
			Store:        store,
			HC:           client,
			PollInterval: 15 * time.Millisecond,
		})
		defer stopSupervisor(t, cancel, done)

		waitFor(t, time.Second, "both deliveries failed without sending", func() bool {
			p, err := store.GetPendingDeliveries()
			return err == nil && len(p) == 0 && countEvents(t, store, board.EventDeliveryFailed) == 2
		})
		if len(client.getSends()) != 0 {
			t.Fatalf("expected 0 sends to supervisor/killed, got %+v", client.getSends())
		}
	})
}

func TestStallDetectorFiresOncePerEpisode(t *testing.T) {
	store := initTestSwarm(t, "sw-stall")
	if err := store.AddMember(board.Member{
		Name:         "w1",
		Role:         "engineer",
		Engine:       "codex",
		Terminal:     "t1",
		State:        board.StateBlocked,
		StatusSource: statusSourceOSC7501,
	}); err != nil {
		t.Fatalf("AddMember: %v", err)
	}
	if _, err := store.AppendPost(board.Post{
		From: "coordinator",
		Kind: board.KindBrief,
		Body: "@w1 stuck task",
	}); err != nil {
		t.Fatalf("AppendPost: %v", err)
	}

	clock := newFakeClock(time.Date(2026, 12, 22, 4, 0, 0, 0, time.UTC))
	client := newMockHC()
	client.setTerminals(hc.Terminal{
		Address: "t1",
		State:   "running",
		Labels:  map[string]string{labelSwarm: "sw-stall", labelMember: "w1"},
		Status:  &hc.Status{State: "blocked", Kind: "permission"},
	})

	cancel, done := startSupervisor(t, Config{
		SwarmID:             "sw-stall",
		Store:               store,
		HC:                  client,
		PollInterval:        15 * time.Millisecond,
		StallThreshold:      2 * time.Minute,
		MaxDeliveryAttempts: 100, // Keep delivery deferred so stall detector owns the alert.
		Now:                 clock.Now,
	})
	defer stopSupervisor(t, cancel, done)

	// Wait for first tick to complete both processDeliveries and checkStall, verify no premature alert.
	waitFor(t, time.Second, "delivery deferred", func() bool {
		return countEvents(t, store, board.EventDeliveryDeferred) >= 1
	})
	time.Sleep(45 * time.Millisecond)
	if got := countEvents(t, store, board.EventStallAlert); got != 0 {
		t.Fatalf("expected 0 stall alerts before threshold, got %d", got)
	}

	// Cross StallThreshold -> exactly 1 stall_alert and 1 coordinator nudge.
	clock.Advance(2*time.Minute + time.Second)
	waitFor(t, time.Second, "first stall alert", func() bool {
		return countEvents(t, store, board.EventStallAlert) == 1 && len(client.getSends()) == 1
	})

	// Wait across multiple ticks and confirm no duplicate spam in same episode.
	time.Sleep(80 * time.Millisecond)
	if got := countEvents(t, store, board.EventStallAlert); got != 1 {
		t.Fatalf("expected exactly 1 stall_alert in same episode, got %d", got)
	}
	sends := client.getSends()
	if len(sends) != 1 || sends[0].Terminal != "t-coord" || sends[0].Force {
		t.Fatalf("unexpected stall nudge sends: %+v", sends)
	}
	if !strings.Contains(sends[0].Text, "sw-stall") || !strings.Contains(sends[0].Text, "Stall alert") {
		t.Fatalf("unexpected stall nudge text: %q", sends[0].Text)
	}

	// Worker resumes working -> resets stall episode.
	client.subCh <- hc.EventFrame{
		Kind:     "event",
		Type:     "status",
		Terminal: "t1",
		Data:     json.RawMessage(`{"status":{"state":"working"}}`),
	}
	waitFor(t, time.Second, "w1 resumed working", func() bool {
		r, err := store.GetRoster()
		return err == nil && r.Members["w1"].State == board.StateWorking
	})
	time.Sleep(45 * time.Millisecond)

	// Worker blocks again -> second distinct stall episode fires after threshold.
	client.subCh <- hc.EventFrame{
		Kind:     "event",
		Type:     "status",
		Terminal: "t1",
		Data:     json.RawMessage(`{"status":{"state":"blocked","kind":"approval"}}`),
	}
	waitFor(t, time.Second, "w1 blocked again", func() bool {
		r, err := store.GetRoster()
		return err == nil && r.Members["w1"].State == board.StateBlocked
	})
	time.Sleep(45 * time.Millisecond)
	clock.Advance(2*time.Minute + time.Second)
	waitFor(t, time.Second, "second stall alert in new episode", func() bool {
		return countEvents(t, store, board.EventStallAlert) == 2 && len(client.getSends()) == 2
	})
}

func TestCleanAutoExitWhenClosed(t *testing.T) {
	store := initTestSwarm(t, "sw-closed")
	if err := store.CloseSwarm("user finished"); err != nil {
		t.Fatalf("CloseSwarm: %v", err)
	}

	client := newMockHC()
	_, done := startSupervisor(t, Config{
		SwarmID:      "sw-closed",
		Store:        store,
		HC:           client,
		PollInterval: 15 * time.Millisecond,
	})

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("expected nil exit error on closed swarm, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("supervisor did not exit cleanly when swarm is closed")
	}
}

func TestCleanAutoExitAfterIdleGraceAllExited(t *testing.T) {
	store := initTestSwarm(t, "sw-idle-exit")
	if err := store.AddMember(board.Member{
		Name:     "w1",
		Role:     "engineer",
		Engine:   "codex",
		Terminal: "t1",
		State:    board.StateWorking,
	}); err != nil {
		t.Fatalf("AddMember: %v", err)
	}
	if err := store.RemoveMember("w1"); err != nil {
		t.Fatalf("RemoveMember w1: %v", err)
	}
	if err := store.RemoveMember("coordinator"); err != nil {
		t.Fatalf("RemoveMember coordinator: %v", err)
	}

	clock := newFakeClock(time.Date(2026, 12, 22, 5, 0, 0, 0, time.UTC))
	client := newMockHC()
	_, done := startSupervisor(t, Config{
		SwarmID:      "sw-idle-exit",
		Store:        store,
		HC:           client,
		PollInterval: 15 * time.Millisecond,
		IdleGrace:    10 * time.Minute,
		Now:          clock.Now,
	})

	// Confirm it does not exit before IdleGrace.
	time.Sleep(60 * time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("exited prematurely before IdleGrace: %v", err)
	default:
	}

	clock.Advance(10*time.Minute + time.Second)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("expected nil exit error after IdleGrace, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("supervisor did not exit after IdleGrace expired")
	}

	meta, err := store.GetMeta()
	if err != nil {
		t.Fatalf("GetMeta: %v", err)
	}
	if meta.Status != board.StatusClosed {
		t.Fatalf("expected meta status closed, got %q", meta.Status)
	}
	if countEvents(t, store, board.EventSwarmClosed) != 1 {
		t.Fatalf("expected 1 swarm_closed event, got %d", countEvents(t, store, board.EventSwarmClosed))
	}
}

func TestDeliverySkipsAlreadyReadAndPausesStarting(t *testing.T) {
	t.Run("skips_send_when_last_read_seq_covers_post", func(t *testing.T) {
		store := initTestSwarm(t, "sw-already-read")
		if err := store.AddMember(board.Member{
			Name:         "w1",
			Role:         "engineer",
			Engine:       "codex",
			Terminal:     "t1",
			State:        board.StateWaiting,
			StatusSource: statusSourceOSC7501,
		}); err != nil {
			t.Fatalf("AddMember: %v", err)
		}
		post, err := store.AppendPost(board.Post{
			From: "coordinator",
			Kind: board.KindUpdate,
			Body: "@w1 already seen",
		})
		if err != nil {
			t.Fatalf("AppendPost: %v", err)
		}
		if err := store.MarkRead("w1", post.Seq); err != nil {
			t.Fatalf("MarkRead: %v", err)
		}

		client := newMockHC()
		sup, err := New(Config{SwarmID: "sw-already-read", Store: store, HC: client})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if err := sup.processDeliveries(context.Background()); err != nil {
			t.Fatalf("processDeliveries: %v", err)
		}
		if len(client.getSends()) != 0 {
			t.Fatalf("expected 0 sends when LastReadSeq >= item.Seq, got %+v", client.getSends())
		}
		pending, err := store.GetPendingDeliveries()
		if err != nil {
			t.Fatalf("GetPendingDeliveries: %v", err)
		}
		if len(pending) != 0 {
			t.Fatalf("expected no pending deliveries, got %+v", pending)
		}
		if got := countEvents(t, store, board.EventDeliveryOK); got != 1 {
			t.Fatalf("expected 1 delivery_ok event, got %d", got)
		}
	})

	t.Run("pauses_delivery_while_starting_regardless_of_status_source", func(t *testing.T) {
		store := initTestSwarm(t, "sw-starting-pause")
		if err := store.AddMember(board.Member{
			Name:         "w-empty",
			Role:         "researcher",
			Engine:       "gemini",
			Terminal:     "t-empty",
			State:        board.StateStarting,
			StatusSource: "",
		}); err != nil {
			t.Fatalf("AddMember w-empty: %v", err)
		}
		if err := store.AddMember(board.Member{
			Name:         "w-proc",
			Role:         "researcher",
			Engine:       "grok",
			Terminal:     "t-proc",
			State:        board.StateStarting,
			StatusSource: statusSourceProcessFallback,
		}); err != nil {
			t.Fatalf("AddMember w-proc: %v", err)
		}
		if _, err := store.AppendPost(board.Post{
			From: "coordinator",
			Kind: board.KindUpdate,
			Body: "@w-empty @w-proc wait until ready",
		}); err != nil {
			t.Fatalf("AppendPost: %v", err)
		}

		client := newMockHC()
		sup, err := New(Config{SwarmID: "sw-starting-pause", Store: store, HC: client})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if err := sup.processDeliveries(context.Background()); err != nil {
			t.Fatalf("processDeliveries: %v", err)
		}
		if len(client.getSends()) != 0 {
			t.Fatalf("expected 0 sends while members are StateStarting, got %+v", client.getSends())
		}
		pending, err := store.GetPendingDeliveries()
		if err != nil {
			t.Fatalf("GetPendingDeliveries: %v", err)
		}
		if len(pending) != 2 {
			t.Fatalf("expected 2 pending deliveries while starting, got %+v", pending)
		}
		for _, item := range pending {
			if item.Status != board.DeliveryPending || item.Attempts != 0 {
				t.Fatalf("expected starting delivery to stay pending with 0 attempts, got %+v", item)
			}
		}

		// Once w-proc finishes starting, it receives delivery while w-empty stays paused.
		if err := store.UpdateMember("w-proc", func(m *board.Member) {
			m.State = board.StateWaiting
		}); err != nil {
			t.Fatalf("UpdateMember w-proc: %v", err)
		}
		if err := sup.processDeliveries(context.Background()); err != nil {
			t.Fatalf("processDeliveries 2: %v", err)
		}
		sends := client.getSends()
		if len(sends) != 1 || sends[0].Terminal != "t-proc" {
			t.Fatalf("expected 1 send to t-proc, got %+v", sends)
		}
		pending, err = store.GetPendingDeliveries()
		if err != nil {
			t.Fatalf("GetPendingDeliveries 2: %v", err)
		}
		if len(pending) != 1 || pending[0].Target != "w-empty" {
			t.Fatalf("expected only w-empty to remain pending, got %+v", pending)
		}
	})
}
