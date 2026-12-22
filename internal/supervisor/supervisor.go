// Package supervisor implements the per-swarm micro-supervisor that watches
// herdr-core terminal events, keeps roster/snapshot state synchronized, routes
// @mention wakeup notifications without ever forcing input, detects stalls, and
// exits cleanly once a swarm is closed or all members have exited past grace.
package supervisor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/kovarit/caliper/internal/board"
	"github.com/kovarit/caliper/internal/hc"
)

const (
	defaultPollInterval        = 500 * time.Millisecond
	defaultIdleGrace           = 10 * time.Minute
	defaultStallThreshold      = 2 * time.Minute
	defaultMaxDeliveryAttempts = 5
	maxBackoffCap              = 30 * time.Second

	labelSwarm      = "caliper.swarm"
	labelMember     = "caliper.member"
	labelSupervisor = "caliper.supervisor"

	statusSourceOSC7501         = "osc7501"
	statusSourceProcessFallback = "process_fallback"
	statusSourceMCPFallback     = "mcp_fallback"
)

// Config configures a per-swarm Supervisor.
type Config struct {
	// SwarmID identifies the swarm managed by this supervisor.
	// Defaults to Store.SwarmID() when empty.
	SwarmID string

	// Store is the flat per-swarm state store (required).
	Store *board.Store

	// HC is the herdr-core OpenRPC client (required).
	HC hc.Client

	// PollInterval controls delivery/stall polling and fallback resync cadence.
	// Defaults to 500ms when <= 0.
	PollInterval time.Duration

	// IdleGrace is how long all members must remain exited before auto-closing
	// and exiting cleanly. Defaults to 10m when <= 0.
	IdleGrace time.Duration

	// StallThreshold is how long live workers may sit waiting/idle/blocked with
	// undelivered mentions before emitting a stall_alert. Defaults to 2m when <= 0.
	StallThreshold time.Duration

	// MaxDeliveryAttempts is the attempt limit before marking a delivery failed
	// and emitting a stall_alert. Defaults to 5 when <= 0.
	MaxDeliveryAttempts int

	// Now provides the current time. Defaults to time.Now when nil.
	Now func() time.Time
}

type oscDetail struct {
	state  string
	kind   string
	errMsg string
}

// Supervisor runs the autonomous control loop for a single swarm.
// It is not safe for concurrent calls to Run.
type Supervisor struct {
	cfg Config

	seenTerminals       map[string]bool
	supervisorTerminals map[string]bool
	lastOSCDetail       map[string]oscDetail

	sawWorker      bool
	allExitedSince time.Time

	stallSince   time.Time
	stallAlerted bool

	subBackoff     time.Duration
	nextSubRetryAt time.Time
}

// New validates cfg, applies defaults for zero-valued fields, and returns a Supervisor.
func New(cfg Config) (*Supervisor, error) {
	if cfg.Store == nil {
		return nil, errors.New("supervisor: Store is required")
	}
	if cfg.HC == nil {
		return nil, errors.New("supervisor: HC client is required")
	}
	storeSwarmID := strings.TrimSpace(cfg.Store.SwarmID())
	cfg.SwarmID = strings.TrimSpace(cfg.SwarmID)
	if cfg.SwarmID == "" {
		cfg.SwarmID = storeSwarmID
	}
	if cfg.SwarmID == "" {
		return nil, errors.New("supervisor: SwarmID is required")
	}
	if storeSwarmID != "" && cfg.SwarmID != storeSwarmID {
		return nil, fmt.Errorf("supervisor: SwarmID %q does not match store swarm %q", cfg.SwarmID, storeSwarmID)
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = defaultPollInterval
	}
	if cfg.IdleGrace <= 0 {
		cfg.IdleGrace = defaultIdleGrace
	}
	if cfg.StallThreshold <= 0 {
		cfg.StallThreshold = defaultStallThreshold
	}
	if cfg.MaxDeliveryAttempts <= 0 {
		cfg.MaxDeliveryAttempts = defaultMaxDeliveryAttempts
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}

	return &Supervisor{
		cfg:                 cfg,
		seenTerminals:       make(map[string]bool),
		supervisorTerminals: make(map[string]bool),
		lastOSCDetail:       make(map[string]oscDetail),
	}, nil
}

// Run executes the supervisor event, resync, delivery, stall, and auto-exit loop.
// It returns nil on clean swarm exit and ctx.Err() if canceled via ctx.
func (s *Supervisor) Run(ctx context.Context) error {
	subCtx, subCancel := context.WithCancel(ctx)
	defer subCancel()

	eventsCh := s.trySubscribe(subCtx)
	// Always perform an initial resync so state existing before or during
	// subscription establishment is captured without gaps.
	_ = s.resync(ctx)

	if err := s.runTick(ctx); err != nil {
		return err
	}
	if done, err := s.checkAutoExit(); err != nil {
		return err
	} else if done {
		return nil
	}

	ticker := time.NewTicker(s.cfg.PollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()

		case frame, ok := <-eventsCh:
			if !ok {
				eventsCh = nil
				s.scheduleSubscribeRetry()
				_ = s.resync(ctx)
				if err := s.runTick(ctx); err != nil {
					return err
				}
				if done, err := s.checkAutoExit(); err != nil {
					return err
				} else if done {
					return nil
				}
				continue
			}

			stateChanged, needResync := s.handleEventFrame(ctx, frame)
			if needResync {
				_ = s.resync(ctx)
				stateChanged = true
			}
			if stateChanged {
				if err := s.runTick(ctx); err != nil {
					return err
				}
				if done, err := s.checkAutoExit(); err != nil {
					return err
				} else if done {
					return nil
				}
			}

		case <-ticker.C:
			if eventsCh == nil {
				now := s.cfg.Now().UTC()
				if !now.Before(s.nextSubRetryAt) {
					eventsCh = s.trySubscribe(subCtx)
				}
				_ = s.resync(ctx)
			}
			if err := s.runTick(ctx); err != nil {
				return err
			}
			if done, err := s.checkAutoExit(); err != nil {
				return err
			} else if done {
				return nil
			}
		}
	}
}

func (s *Supervisor) trySubscribe(ctx context.Context) <-chan hc.EventFrame {
	if ctx.Err() != nil {
		return nil
	}
	ch, err := s.cfg.HC.SubscribeEvents(ctx, hc.SubscribeParams{
		Labels: map[string]string{labelSwarm: s.cfg.SwarmID},
	})
	if err != nil {
		s.scheduleSubscribeRetry()
		return nil
	}
	s.subBackoff = 0
	s.nextSubRetryAt = time.Time{}
	return ch
}

func (s *Supervisor) scheduleSubscribeRetry() {
	if s.subBackoff <= 0 {
		s.subBackoff = s.cfg.PollInterval
	} else {
		s.subBackoff *= 2
	}
	capDur := maxBackoffCap
	if s.cfg.PollInterval > capDur {
		capDur = s.cfg.PollInterval
	}
	if s.subBackoff > capDur {
		s.subBackoff = capDur
	}
	s.nextSubRetryAt = s.cfg.Now().UTC().Add(s.subBackoff)
}

func (s *Supervisor) runTick(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.processDeliveries(ctx); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}
	_ = s.checkStall(ctx)
	return nil
}

func (s *Supervisor) resync(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	res, err := s.cfg.HC.TerminalList(ctx, hc.ListParams{
		All:    true,
		Labels: map[string]string{labelSwarm: s.cfg.SwarmID},
	})
	if err != nil {
		return err
	}

	meta, err := s.cfg.Store.GetMeta()
	if err != nil {
		return err
	}
	roster, err := s.cfg.Store.GetRoster()
	if err != nil {
		return err
	}

	present := make(map[string]bool, len(res.Terminals))
	for _, term := range res.Terminals {
		if term.Address != "" {
			present[term.Address] = true
		}
		s.applyTerminal(meta, roster, term)
	}

	// Mark terminals that were previously observed in this swarm and vanished
	// from a successful full listing as lost. Never kill external terminals
	// (such as a coordinator session lacking the swarm label) that were never seen.
	for name, member := range roster.Members {
		if member.State == board.StateKilled || member.Terminal == "" {
			continue
		}
		if s.isSupervisorTerminal(meta, member.Terminal, nil) {
			continue
		}
		if s.seenTerminals[member.Terminal] && !present[member.Terminal] {
			_ = s.markMemberExited(name, member, "lost", nil)
		}
	}
	return nil
}

type eventPayload struct {
	terminalObj *hc.Terminal
	address     string
	labels      map[string]string
	state       string
	status      *hc.Status
	kind        string
	msg         string
	errStr      string
	reason      string
	exitCode    *int
}

func parseEventPayload(data json.RawMessage) eventPayload {
	var p eventPayload
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return p
	}
	var raw struct {
		Terminal json.RawMessage   `json:"terminal,omitempty"`
		Address  string            `json:"address,omitempty"`
		Labels   map[string]string `json:"labels,omitempty"`
		State    string            `json:"state,omitempty"`
		Status   *hc.Status        `json:"status,omitempty"`
		App      string            `json:"app,omitempty"`
		Kind     string            `json:"kind,omitempty"`
		Progress *int              `json:"progress,omitempty"`
		Title    string            `json:"title,omitempty"`
		Msg      string            `json:"msg,omitempty"`
		Error    string            `json:"error,omitempty"`
		Reason   string            `json:"reason,omitempty"`
		ExitCode *int              `json:"exit_code,omitempty"`
	}
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return p
	}

	if len(raw.Terminal) > 0 && !bytes.Equal(bytes.TrimSpace(raw.Terminal), []byte("null")) {
		tTrim := bytes.TrimSpace(raw.Terminal)
		if tTrim[0] == '"' {
			_ = json.Unmarshal(tTrim, &p.address)
		} else if tTrim[0] == '{' {
			var term hc.Terminal
			if err := json.Unmarshal(tTrim, &term); err == nil {
				p.terminalObj = &term
			}
		}
	}
	if p.address == "" {
		p.address = strings.TrimSpace(raw.Address)
	}
	p.labels = raw.Labels
	p.state = strings.TrimSpace(raw.State)
	p.status = raw.Status
	p.kind = strings.TrimSpace(raw.Kind)
	p.msg = strings.TrimSpace(raw.Msg)
	p.errStr = strings.TrimSpace(raw.Error)
	p.reason = strings.TrimSpace(raw.Reason)
	p.exitCode = raw.ExitCode

	// Handle flat OSC 7501 status payloads where state/kind/msg live directly in data.
	if p.status == nil && isOSCStatusState(p.state) {
		p.status = &hc.Status{
			App:      raw.App,
			State:    p.state,
			Kind:     p.kind,
			Progress: raw.Progress,
			Title:    raw.Title,
			Msg:      p.msg,
		}
	}
	return p
}

func (s *Supervisor) handleEventFrame(ctx context.Context, frame hc.EventFrame) (stateChanged bool, needResync bool) {
	if ctx.Err() != nil {
		return false, false
	}
	switch frame.Kind {
	case "heartbeat":
		return false, false
	case "missed":
		return false, true
	case "event", "":
		// Continue processing event frames (treat empty kind with Type set as event).
		if frame.Kind == "" && frame.Type == "" {
			return false, false
		}
	default:
		return false, false
	}

	meta, err := s.cfg.Store.GetMeta()
	if err != nil {
		return false, false
	}
	roster, err := s.cfg.Store.GetRoster()
	if err != nil {
		return false, false
	}

	payload := parseEventPayload(frame.Data)
	termAddr := strings.TrimSpace(frame.Terminal)
	if termAddr == "" {
		termAddr = payload.address
	}
	if termAddr == "" && payload.terminalObj != nil {
		termAddr = strings.TrimSpace(payload.terminalObj.Address)
	}
	labels := payload.labels
	if len(labels) == 0 && payload.terminalObj != nil {
		labels = payload.terminalObj.Labels
	}
	if labels != nil {
		if sw := strings.TrimSpace(labels[labelSwarm]); sw != "" && sw != s.cfg.SwarmID {
			return false, false
		}
	}
	if s.isSupervisorTerminal(meta, termAddr, labels) {
		if termAddr != "" {
			s.supervisorTerminals[termAddr] = true
		}
		return false, false
	}
	if termAddr != "" {
		s.seenTerminals[termAddr] = true
	}

	evType := strings.ToLower(strings.TrimSpace(frame.Type))
	switch evType {
	case "finished", "terminal.finished", "exit", "exited", "terminal.exited":
		name, member := s.matchMember(roster, termAddr, labels)
		if member == nil || member.State == board.StateKilled {
			return false, false
		}
		return s.markMemberExited(name, member, "finished", payload.exitCode), false
	case "removed", "terminal.removed", "rm", "terminal.rm":
		name, member := s.matchMember(roster, termAddr, labels)
		if member == nil || member.State == board.StateKilled {
			return false, false
		}
		return s.markMemberExited(name, member, "removed", payload.exitCode), false
	case "lost", "terminal.lost":
		name, member := s.matchMember(roster, termAddr, labels)
		if member == nil || member.State == board.StateKilled {
			return false, false
		}
		return s.markMemberExited(name, member, "lost", payload.exitCode), false
	}

	if lifecycle := lifecycleReason(payload.state); lifecycle != "" {
		name, member := s.matchMember(roster, termAddr, labels)
		if member == nil || member.State == board.StateKilled {
			return false, false
		}
		return s.markMemberExited(name, member, lifecycle, payload.exitCode), false
	}

	if payload.terminalObj != nil {
		t := *payload.terminalObj
		if t.Address == "" {
			t.Address = termAddr
		}
		if len(t.Labels) == 0 {
			t.Labels = labels
		}
		if t.Status == nil && payload.status != nil {
			t.Status = payload.status
		}
		if t.Status == nil && isStatusEventType(evType) && payload.errStr != "" {
			t.Status = &hc.Status{State: "error", Kind: payload.kind, Msg: payload.errStr}
		}
		if t.ExitCode == nil && payload.exitCode != nil {
			t.ExitCode = payload.exitCode
		}
		if s.applyTerminalWithError(meta, roster, t, payload.errStr) {
			return true, false
		}
	}

	name, member := s.matchMember(roster, termAddr, labels)
	if member == nil {
		return false, false
	}
	if member.State == board.StateKilled {
		return false, false
	}

	if payload.status != nil {
		return s.applyOSCStatus(name, member, termAddr, payload.status, payload.errStr), false
	}

	if isStatusEventType(evType) && payload.errStr != "" {
		st := &hc.Status{State: "error", Kind: payload.kind, Msg: payload.errStr}
		return s.applyOSCStatus(name, member, termAddr, st, payload.errStr), false
	}

	if isAliveEventType(evType) || isAliveTerminalState(payload.state) {
		return s.applyFallbackAlive(name, member, termAddr), false
	}

	return false, false
}

func (s *Supervisor) applyTerminal(meta board.Meta, roster board.Roster, term hc.Terminal) bool {
	return s.applyTerminalWithError(meta, roster, term, "")
}

func (s *Supervisor) applyTerminalWithError(meta board.Meta, roster board.Roster, term hc.Terminal, errStr string) bool {
	if term.Labels != nil {
		if sw := strings.TrimSpace(term.Labels[labelSwarm]); sw != "" && sw != s.cfg.SwarmID {
			return false
		}
	}
	if s.isSupervisorTerminal(meta, term.Address, term.Labels) {
		if term.Address != "" {
			s.supervisorTerminals[term.Address] = true
		}
		return false
	}
	if term.Address != "" {
		s.seenTerminals[term.Address] = true
	}

	name, member := s.matchMember(roster, term.Address, term.Labels)
	if member == nil || member.State == board.StateKilled {
		return false
	}

	if reason := lifecycleReason(term.State); reason != "" {
		return s.markMemberExited(name, member, reason, term.ExitCode)
	}
	if term.Status != nil {
		return s.applyOSCStatus(name, member, term.Address, term.Status, errStr)
	}
	return s.applyFallbackAlive(name, member, term.Address)
}

func (s *Supervisor) applyOSCStatus(name string, member *board.Member, termAddr string, st *hc.Status, extraErr string) bool {
	oscState := strings.ToLower(strings.TrimSpace(st.State))
	kind := strings.ToLower(strings.TrimSpace(st.Kind))
	msg := strings.TrimSpace(st.Msg)
	extraErr = strings.TrimSpace(extraErr)

	targetState, errMsg, ok := mapOSCStatus(oscState, kind, msg, extraErr)
	if !ok {
		return false
	}

	newTerm := member.Terminal
	if newTerm == "" && termAddr != "" {
		newTerm = termAddr
	}
	detail := oscDetail{
		state:  oscState,
		kind:   kind,
		errMsg: errMsg,
	}
	prevDetail, hadPrevDetail := s.lastOSCDetail[name]
	s.lastOSCDetail[name] = detail

	changed := member.State != targetState ||
		member.StatusSource != statusSourceOSC7501 ||
		member.LastError != errMsg ||
		member.Terminal != newTerm

	prevState := member.State
	if changed {
		if err := s.cfg.Store.UpdateMember(name, func(m *board.Member) {
			m.State = targetState
			m.StatusSource = statusSourceOSC7501
			m.LastError = errMsg
			if m.Terminal == "" && newTerm != "" {
				m.Terminal = newTerm
			}
		}); err != nil {
			return false
		}
		member.State = targetState
		member.StatusSource = statusSourceOSC7501
		member.LastError = errMsg
		member.Terminal = newTerm
	}

	// Preserve distinct OSC semantic transitions (e.g. idle -> done) even when both
	// map to board.StateWaiting, without duplicating UpdateMember's member_state event.
	if prevState == targetState && (!hadPrevDetail || prevDetail != detail) && (oscState == "done" || kind == "error" || errMsg != "") {
		data := map[string]any{
			"from":      prevState,
			"to":        targetState,
			"source":    statusSourceOSC7501,
			"osc_state": oscState,
		}
		if kind != "" {
			data["kind"] = kind
		}
		if errMsg != "" {
			data["error"] = errMsg
		}
		_, _ = s.cfg.Store.AppendEvent(board.TimelineEvent{
			Type:   board.EventMemberState,
			Member: name,
			Data:   data,
		})
		return true
	}

	return changed
}

func mapOSCStatus(oscState, kind, msg, extraErr string) (boardState string, errMsg string, ok bool) {
	hasError := kind == "error" || oscState == "error" || extraErr != ""
	buildErr := func() string {
		if extraErr != "" {
			return extraErr
		}
		if msg != "" {
			if kind != "" && !strings.HasPrefix(strings.ToLower(msg), kind) {
				return kind + ": " + msg
			}
			return msg
		}
		if kind != "" {
			return kind
		}
		if oscState == "error" {
			return "error"
		}
		return ""
	}

	switch oscState {
	case "idle":
		if hasError {
			return board.StateWaiting, buildErr(), true
		}
		return board.StateWaiting, "", true
	case "done":
		if hasError {
			return board.StateWaiting, buildErr(), true
		}
		return board.StateWaiting, "", true
	case "working":
		if extraErr != "" || kind == "error" {
			return board.StateWorking, buildErr(), true
		}
		return board.StateWorking, "", true
	case "blocked":
		return board.StateBlocked, buildErr(), true
	case "error":
		return board.StateBlocked, buildErr(), true
	default:
		return "", "", false
	}
}

func (s *Supervisor) applyFallbackAlive(name string, member *board.Member, termAddr string) bool {
	// Never downgrade a member that already has OSC 7501 or MCP fallback status.
	source := member.StatusSource
	targetState := member.State
	switch source {
	case statusSourceOSC7501:
		return false
	case statusSourceMCPFallback:
		// Preserve mcp_fallback source and its MCP-reported state.
		if targetState == "" {
			targetState = board.StateWaiting
		}
	default:
		source = statusSourceProcessFallback
		if targetState == "" || targetState == board.StateStarting {
			targetState = board.StateWaiting
		}
	}

	newTerm := member.Terminal
	if newTerm == "" && termAddr != "" {
		newTerm = termAddr
	}
	if member.State == targetState && member.StatusSource == source && member.Terminal == newTerm {
		return false
	}
	if err := s.cfg.Store.UpdateMember(name, func(m *board.Member) {
		m.State = targetState
		m.StatusSource = source
		if m.Terminal == "" && newTerm != "" {
			m.Terminal = newTerm
		}
	}); err != nil {
		return false
	}
	member.State = targetState
	member.StatusSource = source
	member.Terminal = newTerm
	return true
}

func (s *Supervisor) markMemberExited(name string, member *board.Member, reason string, exitCode *int) bool {
	if member.State == board.StateKilled {
		return false
	}
	lastErr := ""
	switch reason {
	case "finished":
		if exitCode != nil && *exitCode != 0 {
			lastErr = fmt.Sprintf("terminal finished (exit_code=%d)", *exitCode)
		}
	case "removed":
		lastErr = "terminal removed"
	case "lost":
		lastErr = "terminal lost"
	default:
		lastErr = "terminal " + reason
	}

	if err := s.cfg.Store.UpdateMember(name, func(m *board.Member) {
		m.State = board.StateKilled
		if lastErr != "" {
			m.LastError = lastErr
		}
	}); err != nil {
		return false
	}
	member.State = board.StateKilled
	if lastErr != "" {
		member.LastError = lastErr
	}

	data := map[string]any{
		"reason": reason,
	}
	if exitCode != nil {
		data["exit_code"] = *exitCode
	}
	if member.StatusSource != "" {
		data["source"] = member.StatusSource
	}
	_, _ = s.cfg.Store.AppendEvent(board.TimelineEvent{
		Type:   board.EventMemberKilled,
		Member: name,
		Data:   data,
	})
	return true
}

func (s *Supervisor) processDeliveries(ctx context.Context) error {
	meta, err := s.cfg.Store.GetMeta()
	if err != nil {
		return err
	}
	roster, err := s.cfg.Store.GetRoster()
	if err != nil {
		return err
	}
	pending, err := s.cfg.Store.GetPendingDeliveries()
	if err != nil {
		return err
	}
	now := s.cfg.Now().UTC()

	for _, item := range pending {
		if err := ctx.Err(); err != nil {
			return err
		}
		if item.NextRetryAt != "" {
			if retryAt, parseErr := parseTimestamp(item.NextRetryAt); parseErr == nil && now.Before(retryAt) {
				continue
			}
		}

		member, exists := roster.Members[item.Target]
		if !exists {
			_ = s.deferDelivery(ctx, meta, roster, item, item.Terminal, "target member not found", now)
			continue
		}
		if member.State == board.StateKilled {
			_ = s.failDelivery(item, member.Terminal, "member is killed", item.Attempts)
			continue
		}

		termAddr := strings.TrimSpace(member.Terminal)
		if termAddr == "" {
			termAddr = strings.TrimSpace(item.Terminal)
		}
		if termAddr != "" && s.isSupervisorTerminal(meta, termAddr, nil) {
			_ = s.failDelivery(item, termAddr, "refusing to deliver to supervisor terminal", item.Attempts)
			continue
		}

		if member.LastReadSeq >= item.Seq {
			_ = s.cfg.Store.UpdateDelivery(item.Seq, item.Target, func(d *board.DeliveryItem) {
				d.Status = board.DeliveryDelivered
				if termAddr != "" {
					d.Terminal = termAddr
				}
				d.NextRetryAt = ""
				d.LastError = ""
			})
			continue
		}

		switch member.State {
		case board.StateBlocked:
			_ = s.deferDelivery(ctx, meta, roster, item, termAddr, "target member is blocked", now)
			continue
		case board.StateWorking:
			// Target is actively processing a turn; wait without consuming retry attempts.
			continue
		case board.StateStarting:
			// Wait for the newly spawned member to finish startup regardless of status source.
			continue
		}

		if termAddr == "" {
			_ = s.deferDelivery(ctx, meta, roster, item, "", "target terminal address is empty", now)
			continue
		}

		params := hc.SendParams{
			Terminal: termAddr,
			Text:     formatWakeupMessage(s.cfg.SwarmID, item.Target, item, member.LastReadSeq),
			Force:    false, // Never blind-force input or send blind Enter.
		}
		if member.StatusSource == statusSourceOSC7501 && s.lastOSCDetail[item.Target].state == "idle" {
			params.If = "idle"
		}

		res, sendErr := s.cfg.HC.TerminalSend(ctx, params)
		if sendErr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			_ = s.deferDelivery(ctx, meta, roster, item, termAddr, classifySendError(sendErr), now)
			continue
		}
		if res.Status != nil && member.State != board.StateKilled {
			s.applyOSCStatus(item.Target, member, termAddr, res.Status, "")
		}
		if !res.Sent {
			reason := strings.TrimSpace(res.Reason)
			if reason == "" {
				reason = "send not accepted"
			}
			_ = s.deferDelivery(ctx, meta, roster, item, termAddr, reason, now)
			continue
		}

		attempts := item.Attempts + 1
		_ = s.cfg.Store.UpdateDelivery(item.Seq, item.Target, func(d *board.DeliveryItem) {
			d.Status = board.DeliveryDelivered
			d.Terminal = termAddr
			d.Attempts = attempts
			d.NextRetryAt = ""
			d.LastError = ""
		})
	}
	return nil
}

func (s *Supervisor) deferDelivery(ctx context.Context, meta board.Meta, roster board.Roster, item board.DeliveryItem, termAddr, reason string, now time.Time) error {
	attempts := item.Attempts + 1
	if attempts >= s.cfg.MaxDeliveryAttempts {
		if err := s.failDelivery(item, termAddr, reason, attempts); err != nil {
			return err
		}
		detail := fmt.Sprintf("delivery_failed seq=%d target=%s attempts=%d: %s", item.Seq, item.Target, attempts, reason)
		return s.emitStallAlert(ctx, meta, roster, "delivery_failed", detail, 1, item.Seq)
	}

	backoff := s.deliveryBackoff(attempts)
	nextRetry := now.Add(backoff).UTC().Format(time.RFC3339Nano)
	return s.cfg.Store.UpdateDelivery(item.Seq, item.Target, func(d *board.DeliveryItem) {
		d.Status = board.DeliveryDeferred
		if termAddr != "" {
			d.Terminal = termAddr
		}
		d.Attempts = attempts
		d.NextRetryAt = nextRetry
		d.LastError = reason
	})
}

func (s *Supervisor) failDelivery(item board.DeliveryItem, termAddr, reason string, attempts int) error {
	return s.cfg.Store.UpdateDelivery(item.Seq, item.Target, func(d *board.DeliveryItem) {
		d.Status = board.DeliveryFailed
		if termAddr != "" {
			d.Terminal = termAddr
		}
		d.Attempts = attempts
		d.NextRetryAt = ""
		d.LastError = reason
	})
}

func (s *Supervisor) deliveryBackoff(attempts int) time.Duration {
	if attempts <= 1 {
		return s.cfg.PollInterval
	}
	capDur := maxBackoffCap
	if s.cfg.PollInterval > capDur {
		capDur = s.cfg.PollInterval
	}
	d := s.cfg.PollInterval
	for i := 1; i < attempts; i++ {
		if d >= capDur/2 {
			return capDur
		}
		d *= 2
	}
	return d
}

func (s *Supervisor) checkStall(ctx context.Context) error {
	meta, err := s.cfg.Store.GetMeta()
	if err != nil {
		return err
	}
	if meta.Status == board.StatusClosed {
		s.resetStall()
		return nil
	}
	roster, err := s.cfg.Store.GetRoster()
	if err != nil {
		return err
	}
	pending, err := s.cfg.Store.GetPendingDeliveries()
	if err != nil {
		return err
	}
	if len(pending) == 0 {
		s.resetStall()
		return nil
	}

	liveWorkers := 0
	allIdleOrBlocked := true
	for name, m := range roster.Members {
		if m.State == board.StateKilled {
			continue
		}
		if isCoordinator(meta, name, m) {
			continue
		}
		liveWorkers++
		if m.State != board.StateWaiting && m.State != board.StateBlocked && m.State != "idle" {
			allIdleOrBlocked = false
			break
		}
	}

	if liveWorkers == 0 || !allIdleOrBlocked {
		s.resetStall()
		return nil
	}

	now := s.cfg.Now().UTC()
	if s.stallSince.IsZero() {
		s.stallSince = now
	}
	if now.Sub(s.stallSince) < s.cfg.StallThreshold {
		return nil
	}
	if s.stallAlerted {
		return nil
	}
	s.stallAlerted = true

	oldestSeq := pending[0].Seq
	targets := make([]string, 0, len(pending))
	seen := make(map[string]bool, len(pending))
	for _, p := range pending {
		if p.Seq < oldestSeq {
			oldestSeq = p.Seq
		}
		if !seen[p.Target] {
			seen[p.Target] = true
			targets = append(targets, p.Target)
		}
	}
	sort.Strings(targets)
	detail := fmt.Sprintf("workers idle/blocked with pending targets [%s]", strings.Join(targets, ","))
	return s.emitStallAlert(ctx, meta, roster, "stall", detail, len(pending), oldestSeq)
}

func (s *Supervisor) resetStall() {
	s.stallSince = time.Time{}
	s.stallAlerted = false
}

func (s *Supervisor) emitStallAlert(ctx context.Context, meta board.Meta, roster board.Roster, kind, detail string, count, oldestSeq int) error {
	coordName := strings.TrimSpace(meta.CoordinatorMember)
	_, err := s.cfg.Store.AppendEvent(board.TimelineEvent{
		Type:   board.EventStallAlert,
		Member: coordName,
		Data: map[string]any{
			"kind":          kind,
			"detail":        detail,
			"pending_count": count,
			"oldest_seq":    oldestSeq,
		},
	})
	if err != nil {
		return err
	}
	if coordName == "" {
		return nil
	}
	coord, ok := roster.Members[coordName]
	if !ok || coord.State == board.StateKilled || coord.State == board.StateBlocked {
		return nil
	}
	termAddr := strings.TrimSpace(coord.Terminal)
	if termAddr == "" || s.isSupervisorTerminal(meta, termAddr, nil) {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	_, _ = s.cfg.HC.TerminalSend(ctx, hc.SendParams{
		Terminal: termAddr,
		Text:     formatStallNudge(s.cfg.SwarmID, coordName, count, oldestSeq, detail),
		Force:    false,
	})
	return nil
}

func (s *Supervisor) checkAutoExit() (bool, error) {
	meta, err := s.cfg.Store.GetMeta()
	if err != nil {
		return false, err
	}
	pending, err := s.cfg.Store.GetPendingDeliveries()
	if err != nil {
		return false, err
	}
	if meta.Status == board.StatusClosed {
		return len(pending) == 0, nil
	}

	roster, err := s.cfg.Store.GetRoster()
	if err != nil {
		return false, err
	}
	if len(roster.Members) == 0 {
		s.allExitedSince = time.Time{}
		return false, nil
	}

	allExited := true
	for name, m := range roster.Members {
		if !isCoordinator(meta, name, m) {
			s.sawWorker = true
		}
		if m.State != board.StateKilled {
			allExited = false
		}
	}

	// Only auto-close after IdleGrace when all registered members have exited
	// so an active coordinator awaiting its first worker (or next worker) is
	// never corrupted.
	if !allExited {
		s.allExitedSince = time.Time{}
		return false, nil
	}

	now := s.cfg.Now().UTC()
	if s.allExitedSince.IsZero() {
		s.allExitedSince = now
		return false, nil
	}
	if now.Sub(s.allExitedSince) < s.cfg.IdleGrace {
		return false, nil
	}
	reason := "idle grace expired: all members exited"
	if s.sawWorker {
		reason = "idle grace expired: all workers and coordinator exited"
	}
	if err := s.cfg.Store.CloseSwarm(reason); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Supervisor) matchMember(roster board.Roster, termAddr string, labels map[string]string) (string, *board.Member) {
	if termAddr != "" {
		for name, m := range roster.Members {
			if m.Terminal == termAddr {
				return name, m
			}
		}
	}
	if labels != nil {
		if lblName := strings.TrimSpace(labels[labelMember]); lblName != "" {
			if m, ok := roster.Members[lblName]; ok && (m.Terminal == "" || m.Terminal == termAddr) {
				return lblName, m
			}
		}
	}
	return "", nil
}

func (s *Supervisor) isSupervisorTerminal(meta board.Meta, termAddr string, labels map[string]string) bool {
	if termAddr != "" {
		if meta.SupervisorTerminal != "" && termAddr == meta.SupervisorTerminal {
			return true
		}
		if s.supervisorTerminals[termAddr] {
			return true
		}
	}
	if labels != nil {
		v := strings.ToLower(strings.TrimSpace(labels[labelSupervisor]))
		if v == "1" || v == "true" {
			return true
		}
	}
	return false
}

func isCoordinator(meta board.Meta, name string, m *board.Member) bool {
	return (meta.CoordinatorMember != "" && name == meta.CoordinatorMember) || (m != nil && m.Role == "lead")
}

func isOSCStatusState(state string) bool {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "idle", "working", "done", "blocked", "error":
		return true
	default:
		return false
	}
}

func isStatusEventType(evType string) bool {
	switch evType {
	case "status", "terminal.status", "status_changed", "terminal.status_changed":
		return true
	default:
		return false
	}
}

func isAliveEventType(evType string) bool {
	switch evType {
	case "started", "terminal.started", "created", "terminal.created", "running", "terminal.running", "label", "terminal.label", "terminal.updated":
		return true
	default:
		return false
	}
}

func isAliveTerminalState(state string) bool {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "running", "alive", "starting", "idle", "open":
		return true
	default:
		return false
	}
}

func lifecycleReason(state string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "finished", "exited", "exit", "dead":
		return "finished"
	case "removed", "rm":
		return "removed"
	case "lost":
		return "lost"
	default:
		return ""
	}
}

func classifySendError(err error) string {
	for _, kind := range []string{"blocked", "status_mismatch", "draft_wait"} {
		if hc.IsErrorKind(err, kind) {
			return kind + ": " + err.Error()
		}
	}
	return err.Error()
}

func parseTimestamp(raw string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339, raw)
}

func formatWakeupMessage(swarmID, target string, item board.DeliveryItem, lastReadSeq int) string {
	return fmt.Sprintf(
		"[caliper swarm=%s to=%s] New swarm post #%d from %s. Call swarm_read(since=%d) (or `caliper swarm read --swarm %s --since %d`) to process.",
		swarmID, target, item.Seq, item.From, lastReadSeq, swarmID, lastReadSeq,
	)
}

func formatStallNudge(swarmID, coordinator string, pendingCount, oldestSeq int, detail string) string {
	return fmt.Sprintf(
		"[caliper swarm=%s to=%s] Stall alert: %d undelivered mention(s) (oldest #%d; %s) while workers are idle/blocked. Call swarm_status or `caliper swarm status --swarm %s` to inspect.",
		swarmID, coordinator, pendingCount, oldestSeq, detail, swarmID,
	)
}
