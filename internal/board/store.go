package board

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	// ErrNotFound is returned when a requested swarm or delivery item does not exist.
	ErrNotFound = errors.New("not found")
	// ErrMemberNotFound is returned when a member name is not present in roster.json.
	ErrMemberNotFound = errors.New("member not found")
	// ErrDuplicateMember is returned when adding a member name that already exists in roster.json.
	ErrDuplicateMember = errors.New("member already exists")
	// ErrSwarmClosed is returned when attempting mutations disallowed on a closed swarm.
	ErrSwarmClosed = errors.New("swarm is closed")
	// ErrMaxWorkers is returned when adding a non-lead member would exceed Meta.MaxWorkers.
	ErrMaxWorkers = errors.New("max workers reached")
)

var validPostKinds = map[string]bool{
	KindBrief:    true,
	KindUpdate:   true,
	KindQuestion: true,
	KindBlocker:  true,
	KindDone:     true,
	KindVerdict:  true,
	KindSystem:   true,
}

var validDeliveryStatuses = map[string]bool{
	DeliveryPending:   true,
	DeliveryDeferred:  true,
	DeliveryDelivered: true,
	DeliveryFailed:    true,
}

// Store manages one flat per-swarm state directory (<stateRoot>/<swarm-id>/).
// All mutating and reading operations serialize through an in-process mutex
// and a cross-process exclusive lock on board.lock.
type Store struct {
	dir       string
	stateRoot string
	swarmID   string
	mu        sync.Mutex
}

// DefaultStateRoot resolves the swarms root directory:
// CALIPER_STATE_DIR -> Windows %LOCALAPPDATA%\caliper\swarms ->
// Unix $XDG_STATE_HOME/caliper/swarms or ~/.local/state/caliper/swarms.
func DefaultStateRoot() (string, error) {
	if override := strings.TrimSpace(os.Getenv("CALIPER_STATE_DIR")); override != "" {
		return filepath.Clean(override), nil
	}
	if runtime.GOOS == "windows" {
		if localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localAppData != "" {
			return filepath.Join(localAppData, "caliper", "swarms"), nil
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve user home dir: %w", err)
		}
		return filepath.Join(home, "AppData", "Local", "caliper", "swarms"), nil
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); xdg != "" {
		return filepath.Join(xdg, "caliper", "swarms"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home dir: %w", err)
	}
	return filepath.Join(home, ".local", "state", "caliper", "swarms"), nil
}

// IsValidSwarmID reports whether id is a safe flat directory name
// (lowercase ASCII, digits, '-', '_', starting with letter/digit, 1..64 chars).
func IsValidSwarmID(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	if !isHandleStart(id[0]) {
		return false
	}
	for i := 1; i < len(id); i++ {
		if !isHandleChar(id[i]) {
			return false
		}
	}
	return true
}

// IsValidMemberName reports whether name is a valid swarm member handle
// (lowercase ASCII, digits, '-', '_', starting with letter/digit, 1..32 chars, not "all").
func IsValidMemberName(name string) bool {
	if name == "all" || len(name) == 0 || len(name) > 32 {
		return false
	}
	if !isHandleStart(name[0]) {
		return false
	}
	for i := 1; i < len(name); i++ {
		if !isHandleChar(name[i]) {
			return false
		}
	}
	return true
}

func generateSwarmID(now time.Time) (string, error) {
	var b [2]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return fmt.Sprintf("sw-%s-%s", now.UTC().Format("20060102-150405"), hex.EncodeToString(b[:])), nil
}

func nowRFC3339() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}

// InitSwarm creates a new flat swarm directory under stateRoot, writes initial
// metadata, roster, swarm_init/member_added events, snapshot.json, and updates index.json.
func InitSwarm(stateRoot string, meta Meta, lead Member) (*Store, error) {
	if strings.TrimSpace(stateRoot) == "" {
		var err error
		stateRoot, err = DefaultStateRoot()
		if err != nil {
			return nil, err
		}
	}
	stateRoot, err := filepath.Abs(stateRoot)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339Nano)

	meta.SchemaVersion = SchemaVersion
	meta.Title = strings.TrimSpace(meta.Title)
	if meta.Title == "" {
		return nil, errors.New("swarm title is required")
	}
	if strings.TrimSpace(meta.SwarmID) == "" {
		meta.SwarmID, err = generateSwarmID(now)
		if err != nil {
			return nil, fmt.Errorf("generate swarm id: %w", err)
		}
	}
	if !IsValidSwarmID(meta.SwarmID) {
		return nil, fmt.Errorf("invalid swarm_id %q", meta.SwarmID)
	}
	if strings.TrimSpace(meta.RepoRoot) != "" {
		meta.RepoRoot = cleanAbsPath(meta.RepoRoot)
	}
	if strings.TrimSpace(meta.HCSession) == "" {
		meta.HCSession = "default"
	}
	if meta.MaxWorkers <= 0 {
		meta.MaxWorkers = DefaultMaxWorkers
	}
	meta.Status = StatusActive
	if strings.TrimSpace(meta.CreatedAt) == "" {
		meta.CreatedAt = nowStr
	}
	meta.ClosedAt = ""

	if strings.TrimSpace(lead.Name) == "" {
		if strings.TrimSpace(meta.CoordinatorMember) != "" {
			lead.Name = strings.TrimSpace(meta.CoordinatorMember)
		} else {
			lead.Name = "coordinator"
		}
	}
	if !IsValidMemberName(lead.Name) {
		return nil, fmt.Errorf("invalid lead member name %q", lead.Name)
	}
	meta.CoordinatorMember = lead.Name
	if strings.TrimSpace(lead.Role) == "" {
		lead.Role = "lead"
	}
	if strings.TrimSpace(lead.WorkspaceMode) == "" {
		lead.WorkspaceMode = "inherit"
	}
	if strings.TrimSpace(lead.State) == "" {
		lead.State = StateWorking
	}
	if strings.TrimSpace(lead.CreatedAt) == "" {
		lead.CreatedAt = meta.CreatedAt
	}

	if err := os.MkdirAll(stateRoot, 0o700); err != nil {
		return nil, fmt.Errorf("create state root: %w", err)
	}
	dir := filepath.Join(stateRoot, meta.SwarmID)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create swarm dir: %w", err)
	}

	s := &Store{
		dir:       dir,
		stateRoot: stateRoot,
		swarmID:   meta.SwarmID,
	}

	initErr := s.withLock(func() error {
		if err := writeJSONAtomic(filepath.Join(s.dir, FileMeta), meta); err != nil {
			return err
		}
		roster := Roster{
			Members: map[string]*Member{
				lead.Name: &lead,
			},
		}
		if err := writeJSONAtomic(filepath.Join(s.dir, FileRoster), roster); err != nil {
			return err
		}
		boardFile, err := os.OpenFile(filepath.Join(s.dir, FileBoard), os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		if err := boardFile.Close(); err != nil {
			return err
		}
		if _, err := s.appendEventLocked(TimelineEvent{
			TS:     meta.CreatedAt,
			Type:   EventSwarmInit,
			Member: lead.Name,
			Data: map[string]any{
				"swarm_id":   meta.SwarmID,
				"title":      meta.Title,
				"repo_root":  meta.RepoRoot,
				"hc_session": meta.HCSession,
			},
		}); err != nil {
			return err
		}
		if _, err := s.appendEventLocked(TimelineEvent{
			TS:     lead.CreatedAt,
			Type:   EventMemberAdded,
			Member: lead.Name,
			Data: map[string]any{
				"role":   lead.Role,
				"engine": lead.Engine,
			},
		}); err != nil {
			return err
		}
		_, err = s.rebuildSnapshotLocked()
		return err
	})
	if initErr != nil {
		_ = os.RemoveAll(dir)
		return nil, initErr
	}

	entry := IndexEntry{
		SwarmID:   meta.SwarmID,
		Title:     meta.Title,
		RepoRoot:  meta.RepoRoot,
		HCSession: meta.HCSession,
		Status:    meta.Status,
		Dir:       dir,
		CreatedAt: meta.CreatedAt,
		UpdatedAt: meta.CreatedAt,
	}
	if err := upsertIndexEntry(stateRoot, entry); err != nil {
		return nil, err
	}
	return s, nil
}

// OpenSwarm opens an existing swarm directory identified by stateRoot and swarmID.
func OpenSwarm(stateRoot, swarmID string) (*Store, error) {
	if strings.TrimSpace(stateRoot) == "" {
		var err error
		stateRoot, err = DefaultStateRoot()
		if err != nil {
			return nil, err
		}
	}
	if !IsValidSwarmID(swarmID) {
		return nil, fmt.Errorf("invalid swarm_id %q", swarmID)
	}
	return OpenDir(filepath.Join(stateRoot, swarmID))
}

// OpenDir opens an existing flat swarm state directory after validating meta.json.
func OpenDir(dir string) (*Store, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	meta, err := readMeta(filepath.Join(absDir, FileMeta))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if !IsValidSwarmID(meta.SwarmID) {
		return nil, fmt.Errorf("invalid swarm_id in meta.json: %q", meta.SwarmID)
	}
	return &Store{
		dir:       absDir,
		stateRoot: filepath.Dir(absDir),
		swarmID:   meta.SwarmID,
	}, nil
}

// ListSwarms returns index entries under stateRoot sorted newest first.
func ListSwarms(stateRoot string) ([]IndexEntry, error) {
	if strings.TrimSpace(stateRoot) == "" {
		var err error
		stateRoot, err = DefaultStateRoot()
		if err != nil {
			return nil, err
		}
	}
	idx, err := readIndex(filepath.Join(stateRoot, FileIndex))
	if err != nil {
		return nil, err
	}
	out := make([]IndexEntry, len(idx.Swarms))
	copy(out, idx.Swarms)
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].SwarmID > out[j].SwarmID
	})
	return out, nil
}

// FindActiveForRepo locates and opens the newest active swarm matching repoRoot.
func FindActiveForRepo(stateRoot, repoRoot string) (*Store, error) {
	if strings.TrimSpace(stateRoot) == "" {
		var err error
		stateRoot, err = DefaultStateRoot()
		if err != nil {
			return nil, err
		}
	}
	target := canonicalPath(repoRoot)
	entries, err := ListSwarms(stateRoot)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if entry.Status != StatusActive {
			continue
		}
		if !samePath(canonicalPath(entry.RepoRoot), target) {
			continue
		}
		dir := entry.Dir
		if dir == "" {
			dir = filepath.Join(stateRoot, entry.SwarmID)
		}
		s, err := OpenDir(dir)
		if err != nil {
			continue
		}
		meta, err := s.GetMeta()
		if err != nil || meta.Status != StatusActive {
			continue
		}
		return s, nil
	}
	return nil, ErrNotFound
}

// Dir returns the absolute path to the swarm state directory.
func (s *Store) Dir() string { return s.dir }

// SwarmID returns the swarm identifier.
func (s *Store) SwarmID() string { return s.swarmID }

// StateRoot returns the parent directory containing swarm folders and index.json.
func (s *Store) StateRoot() string { return s.stateRoot }

// GetMeta returns the current meta.json contents.
func (s *Store) GetMeta() (Meta, error) {
	var meta Meta
	err := s.withLock(func() error {
		var readErr error
		meta, readErr = readMeta(filepath.Join(s.dir, FileMeta))
		return readErr
	})
	return meta, err
}

// SetSupervisorTerminal updates meta.supervisor_terminal and rebuilds snapshot.json.
func (s *Store) SetSupervisorTerminal(terminal string) error {
	return s.withLock(func() error {
		meta, err := readMeta(filepath.Join(s.dir, FileMeta))
		if err != nil {
			return err
		}
		meta.SupervisorTerminal = strings.TrimSpace(terminal)
		if err := writeJSONAtomic(filepath.Join(s.dir, FileMeta), meta); err != nil {
			return err
		}
		_, err = s.rebuildSnapshotLocked()
		return err
	})
}

// GetRoster returns a deep copy of roster.json.
func (s *Store) GetRoster() (Roster, error) {
	var roster Roster
	err := s.withLock(func() error {
		var readErr error
		roster, readErr = readRoster(filepath.Join(s.dir, FileRoster))
		return readErr
	})
	return roster, err
}

// AddMember registers a new member in roster.json, appends member_added, and rebuilds snapshot.json.
func (s *Store) AddMember(m Member) error {
	if !IsValidMemberName(m.Name) {
		return fmt.Errorf("invalid member name %q", m.Name)
	}
	return s.withLock(func() error {
		meta, err := readMeta(filepath.Join(s.dir, FileMeta))
		if err != nil {
			return err
		}
		if meta.Status == StatusClosed {
			return ErrSwarmClosed
		}
		roster, err := readRoster(filepath.Join(s.dir, FileRoster))
		if err != nil {
			return err
		}
		if _, exists := roster.Members[m.Name]; exists {
			return fmt.Errorf("%w: %s", ErrDuplicateMember, m.Name)
		}

		isLead := m.Name == meta.CoordinatorMember || m.Role == "lead"
		if !isLead && meta.MaxWorkers > 0 {
			activeWorkers := 0
			for name, existing := range roster.Members {
				if existing.State == StateKilled {
					continue
				}
				if name == meta.CoordinatorMember || existing.Role == "lead" {
					continue
				}
				activeWorkers++
			}
			if activeWorkers >= meta.MaxWorkers {
				return fmt.Errorf("%w (%d)", ErrMaxWorkers, meta.MaxWorkers)
			}
		}

		if strings.TrimSpace(m.State) == "" {
			m.State = StateStarting
		}
		if strings.TrimSpace(m.WorkspaceMode) == "" {
			m.WorkspaceMode = "inherit"
		}
		if strings.TrimSpace(m.CreatedAt) == "" {
			m.CreatedAt = nowRFC3339()
		}
		copyMember := m
		roster.Members[m.Name] = &copyMember
		if err := writeJSONAtomic(filepath.Join(s.dir, FileRoster), roster); err != nil {
			return err
		}
		if _, err := s.appendEventLocked(TimelineEvent{
			TS:     m.CreatedAt,
			Type:   EventMemberAdded,
			Member: m.Name,
			Data: map[string]any{
				"role":   m.Role,
				"engine": m.Engine,
			},
		}); err != nil {
			return err
		}
		_, err = s.rebuildSnapshotLocked()
		return err
	})
}

// UpdateMember mutates an existing member under lock, saves roster.json, emits
// member_state automatically when State changes, and rebuilds snapshot.json.
func (s *Store) UpdateMember(name string, fn func(*Member)) error {
	return s.withLock(func() error {
		roster, err := readRoster(filepath.Join(s.dir, FileRoster))
		if err != nil {
			return err
		}
		existing, ok := roster.Members[name]
		if !ok {
			return fmt.Errorf("%w: %s", ErrMemberNotFound, name)
		}
		prevState := existing.State
		updated := *existing
		if fn != nil {
			fn(&updated)
		}
		updated.Name = name
		roster.Members[name] = &updated

		if err := writeJSONAtomic(filepath.Join(s.dir, FileRoster), roster); err != nil {
			return err
		}
		if updated.State != prevState {
			data := map[string]any{
				"from": prevState,
				"to":   updated.State,
			}
			if updated.StatusSource != "" {
				data["source"] = updated.StatusSource
			}
			if _, err := s.appendEventLocked(TimelineEvent{
				Type:   EventMemberState,
				Member: name,
				Data:   data,
			}); err != nil {
				return err
			}
		}
		_, err = s.rebuildSnapshotLocked()
		return err
	})
}

// RemoveMember marks a member as killed (preserving history attribution),
// appends member_killed, and rebuilds snapshot.json.
func (s *Store) RemoveMember(name string) error {
	return s.withLock(func() error {
		roster, err := readRoster(filepath.Join(s.dir, FileRoster))
		if err != nil {
			return err
		}
		existing, ok := roster.Members[name]
		if !ok {
			return fmt.Errorf("%w: %s", ErrMemberNotFound, name)
		}
		if existing.State == StateKilled {
			return nil
		}
		existing.State = StateKilled
		if err := writeJSONAtomic(filepath.Join(s.dir, FileRoster), roster); err != nil {
			return err
		}
		if _, err := s.appendEventLocked(TimelineEvent{
			Type:   EventMemberKilled,
			Member: name,
		}); err != nil {
			return err
		}
		_, err = s.rebuildSnapshotLocked()
		return err
	})
}

// AppendPost assigns the next monotonic seq, merges explicit and parsed mentions,
// appends board.jsonl, records post_created (and any immediate killed-target
// delivery_failed events) in events.jsonl, updates roster last_post_seq, and
// atomically rebuilds snapshot.json.
func (s *Store) AppendPost(p Post) (Post, error) {
	var saved Post
	err := s.withLock(func() error {
		meta, err := readMeta(filepath.Join(s.dir, FileMeta))
		if err != nil {
			return err
		}
		if meta.Status == StatusClosed {
			return ErrSwarmClosed
		}

		p.From = strings.TrimSpace(p.From)
		if p.From == "" {
			return errors.New("post from is required")
		}
		p.Kind = strings.TrimSpace(p.Kind)
		if p.Kind == "" {
			p.Kind = KindUpdate
		}
		if !validPostKinds[p.Kind] {
			return fmt.Errorf("invalid post kind %q", p.Kind)
		}
		if strings.TrimSpace(p.TS) == "" {
			p.TS = nowRFC3339()
		}

		merged, err := mergeMentions(p.Mentions, p.Body)
		if err != nil {
			return err
		}
		p.Mentions = merged

		posts, err := readJSONL[Post](filepath.Join(s.dir, FileBoard))
		if err != nil {
			return err
		}
		maxSeq := 0
		for _, existing := range posts {
			if existing.Seq > maxSeq {
				maxSeq = existing.Seq
			}
		}
		p.Seq = maxSeq + 1

		roster, err := readRoster(filepath.Join(s.dir, FileRoster))
		if err != nil {
			return err
		}

		targets, targetTerminals, killedTargets := resolveDeliveryTargets(p.From, p.Mentions, roster)

		if err := appendJSONL(filepath.Join(s.dir, FileBoard), p); err != nil {
			return err
		}

		if author, ok := roster.Members[p.From]; ok {
			if p.Seq > author.LastPostSeq {
				author.LastPostSeq = p.Seq
				if err := writeJSONAtomic(filepath.Join(s.dir, FileRoster), roster); err != nil {
					return err
				}
			}
		}

		eventData := map[string]any{
			"seq":      p.Seq,
			"mentions": p.Mentions,
			"kind":     p.Kind,
		}
		if len(targets) > 0 {
			eventData["delivery_targets"] = targets
		}
		if len(targetTerminals) > 0 {
			eventData["target_terminals"] = targetTerminals
		}
		if _, err := s.appendEventLocked(TimelineEvent{
			TS:     p.TS,
			Type:   EventPostCreated,
			Member: p.From,
			Data:   eventData,
		}); err != nil {
			return err
		}

		for _, kt := range killedTargets {
			if _, err := s.appendEventLocked(TimelineEvent{
				TS:     p.TS,
				Type:   EventDeliveryFailed,
				Member: kt,
				Data: map[string]any{
					"seq":        p.Seq,
					"target":     kt,
					"from":       p.From,
					"terminal":   targetTerminals[kt],
					"status":     DeliveryFailed,
					"attempts":   0,
					"last_error": "member is killed",
				},
			}); err != nil {
				return err
			}
		}

		if _, err := s.rebuildSnapshotLocked(); err != nil {
			return err
		}
		saved = p
		return nil
	})
	return saved, err
}

// ReadPosts reads board.jsonl tolerating a truncated trailing line.
// When seqs is non-empty, returns matching posts ordered by seq ascending
// (ignoring since). Otherwise returns posts with seq > since, oldest first,
// capped at limit when limit > 0.
func (s *Store) ReadPosts(since int, seqs []int, limit int) ([]Post, error) {
	out := []Post{}
	err := s.withLock(func() error {
		posts, err := readJSONL[Post](filepath.Join(s.dir, FileBoard))
		if err != nil {
			return err
		}
		if len(seqs) > 0 {
			want := make(map[int]bool, len(seqs))
			for _, id := range seqs {
				want[id] = true
			}
			for _, p := range posts {
				if want[p.Seq] {
					out = append(out, p)
				}
			}
			if limit > 0 && len(out) > limit {
				out = out[:limit]
			}
			return nil
		}
		for _, p := range posts {
			if p.Seq <= since {
				continue
			}
			out = append(out, p)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
		return nil
	})
	return out, err
}

// ReadEvents reads events.jsonl with eid > sinceEID, oldest first, tolerating
// a truncated trailing line.
func (s *Store) ReadEvents(sinceEID int) ([]TimelineEvent, error) {
	out := []TimelineEvent{}
	err := s.withLock(func() error {
		events, err := readJSONL[TimelineEvent](filepath.Join(s.dir, FileEvents))
		if err != nil {
			return err
		}
		for _, ev := range events {
			if ev.EID > sinceEID {
				out = append(out, ev)
			}
		}
		return nil
	})
	return out, err
}

// MarkRead advances a member's last_read_seq monotonically and rebuilds snapshot.json.
func (s *Store) MarkRead(member string, seq int) error {
	return s.withLock(func() error {
		roster, err := readRoster(filepath.Join(s.dir, FileRoster))
		if err != nil {
			return err
		}
		m, ok := roster.Members[member]
		if !ok {
			return fmt.Errorf("%w: %s", ErrMemberNotFound, member)
		}
		if seq <= m.LastReadSeq {
			return nil
		}
		m.LastReadSeq = seq
		if err := writeJSONAtomic(filepath.Join(s.dir, FileRoster), roster); err != nil {
			return err
		}
		_, err = s.rebuildSnapshotLocked()
		return err
	})
}

// AppendEvent appends a timeline event with a monotonic eid and rebuilds snapshot.json.
func (s *Store) AppendEvent(ev TimelineEvent) (TimelineEvent, error) {
	var saved TimelineEvent
	err := s.withLock(func() error {
		var appendErr error
		saved, appendErr = s.appendEventLocked(ev)
		if appendErr != nil {
			return appendErr
		}
		_, appendErr = s.rebuildSnapshotLocked()
		return appendErr
	})
	return saved, err
}

// UpdateDelivery updates the delivery item identified by (seq, target) by
// appending a corresponding delivery_* event to events.jsonl and rebuilding snapshot.json.
func (s *Store) UpdateDelivery(seq int, target string, fn func(*DeliveryItem)) error {
	return s.withLock(func() error {
		events, err := readJSONL[TimelineEvent](filepath.Join(s.dir, FileEvents))
		if err != nil {
			return err
		}
		roster, err := readRoster(filepath.Join(s.dir, FileRoster))
		if err != nil {
			return err
		}
		deliveries := reconstructDeliveries(events, roster)
		key := deliveryKey{seq: seq, target: target}
		item, ok := deliveries[key]
		if !ok {
			return fmt.Errorf("%w: delivery seq=%d target=%s", ErrNotFound, seq, target)
		}
		if fn != nil {
			fn(&item)
		}
		item.Seq = seq
		item.Target = target
		if !validDeliveryStatuses[item.Status] {
			return fmt.Errorf("invalid delivery status %q", item.Status)
		}
		item.UpdatedAt = nowRFC3339()

		evType := deliveryEventType(item.Status)
		data := map[string]any{
			"seq":      item.Seq,
			"target":   item.Target,
			"from":     item.From,
			"status":   item.Status,
			"attempts": item.Attempts,
		}
		if item.Terminal != "" {
			data["terminal"] = item.Terminal
		}
		if item.NextRetryAt != "" {
			data["next_retry_at"] = item.NextRetryAt
		}
		if item.LastError != "" {
			data["last_error"] = item.LastError
		}
		if _, err := s.appendEventLocked(TimelineEvent{
			TS:     item.UpdatedAt,
			Type:   evType,
			Member: item.Target,
			Data:   data,
		}); err != nil {
			return err
		}
		_, err = s.rebuildSnapshotLocked()
		return err
	})
}

// GetPendingDeliveries returns all pending or deferred delivery items sorted by (seq, target).
func (s *Store) GetPendingDeliveries() ([]DeliveryItem, error) {
	out := []DeliveryItem{}
	err := s.withLock(func() error {
		events, err := readJSONL[TimelineEvent](filepath.Join(s.dir, FileEvents))
		if err != nil {
			return err
		}
		roster, err := readRoster(filepath.Join(s.dir, FileRoster))
		if err != nil {
			return err
		}
		deliveries := reconstructDeliveries(events, roster)
		for _, item := range deliveries {
			if item.Status == DeliveryPending || item.Status == DeliveryDeferred {
				out = append(out, item)
			}
		}
		sortDeliveries(out)
		return nil
	})
	return out, err
}

// RebuildSnapshot recomputes and atomically writes snapshot.json from current state files.
func (s *Store) RebuildSnapshot() (Snapshot, error) {
	var snap Snapshot
	err := s.withLock(func() error {
		var buildErr error
		snap, buildErr = s.rebuildSnapshotLocked()
		return buildErr
	})
	return snap, err
}

// GetSnapshot reads and parses the current snapshot.json.
func (s *Store) GetSnapshot() (Snapshot, error) {
	var snap Snapshot
	err := s.withLock(func() error {
		data, err := os.ReadFile(filepath.Join(s.dir, FileSnapshot))
		if err != nil {
			return err
		}
		return json.Unmarshal(data, &snap)
	})
	return snap, err
}

// CloseSwarm marks the swarm closed, records swarm_closed, rebuilds snapshot.json,
// and updates <stateRoot>/index.json if an index exists.
func (s *Store) CloseSwarm(reason string) error {
	var entry *IndexEntry
	err := s.withLock(func() error {
		meta, err := readMeta(filepath.Join(s.dir, FileMeta))
		if err != nil {
			return err
		}
		if meta.Status == StatusClosed {
			return nil
		}
		closedAt := nowRFC3339()
		meta.Status = StatusClosed
		meta.ClosedAt = closedAt
		if err := writeJSONAtomic(filepath.Join(s.dir, FileMeta), meta); err != nil {
			return err
		}
		data := map[string]any{}
		if strings.TrimSpace(reason) != "" {
			data["reason"] = reason
		}
		if _, err := s.appendEventLocked(TimelineEvent{
			TS:   closedAt,
			Type: EventSwarmClosed,
			Data: data,
		}); err != nil {
			return err
		}
		if _, err := s.rebuildSnapshotLocked(); err != nil {
			return err
		}
		e := IndexEntry{
			SwarmID:   meta.SwarmID,
			Title:     meta.Title,
			RepoRoot:  meta.RepoRoot,
			HCSession: meta.HCSession,
			Status:    meta.Status,
			Dir:       s.dir,
			CreatedAt: meta.CreatedAt,
			UpdatedAt: closedAt,
		}
		entry = &e
		return nil
	})
	if err != nil || entry == nil {
		return err
	}
	if s.stateRoot != "" {
		if _, statErr := os.Stat(filepath.Join(s.stateRoot, FileIndex)); statErr == nil {
			return upsertIndexEntry(s.stateRoot, *entry)
		}
	}
	return nil
}

func (s *Store) withLock(fn func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return withFileLock(filepath.Join(s.dir, FileLock), fn)
}

func withFileLock(lockPath string, fn func() error) error {
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if err := lockFile(f); err != nil {
		return fmt.Errorf("lock %s: %w", lockPath, err)
	}
	defer func() { _ = unlockFile(f) }()
	return fn()
}

func (s *Store) appendEventLocked(ev TimelineEvent) (TimelineEvent, error) {
	ev.Type = strings.TrimSpace(ev.Type)
	if ev.Type == "" {
		return TimelineEvent{}, errors.New("event type is required")
	}
	if strings.TrimSpace(ev.TS) == "" {
		ev.TS = nowRFC3339()
	}
	path := filepath.Join(s.dir, FileEvents)
	events, err := readJSONL[TimelineEvent](path)
	if err != nil {
		return TimelineEvent{}, err
	}
	maxEID := 0
	for _, existing := range events {
		if existing.EID > maxEID {
			maxEID = existing.EID
		}
	}
	ev.EID = maxEID + 1
	if err := appendJSONL(path, ev); err != nil {
		return TimelineEvent{}, err
	}
	return ev, nil
}

func (s *Store) rebuildSnapshotLocked() (Snapshot, error) {
	meta, err := readMeta(filepath.Join(s.dir, FileMeta))
	if err != nil {
		return Snapshot{}, err
	}
	roster, err := readRoster(filepath.Join(s.dir, FileRoster))
	if err != nil {
		return Snapshot{}, err
	}
	posts, err := readJSONL[Post](filepath.Join(s.dir, FileBoard))
	if err != nil {
		return Snapshot{}, err
	}
	events, err := readJSONL[TimelineEvent](filepath.Join(s.dir, FileEvents))
	if err != nil {
		return Snapshot{}, err
	}

	members := make([]Member, 0, len(roster.Members))
	for _, m := range roster.Members {
		members = append(members, *m)
	}
	sort.Slice(members, func(i, j int) bool {
		return members[i].Name < members[j].Name
	})

	recent := []Post{}
	if len(posts) > 0 {
		start := 0
		if len(posts) > MaxRecentPosts {
			start = len(posts) - MaxRecentPosts
		}
		recent = make([]Post, len(posts)-start)
		copy(recent, posts[start:])
		for i := range recent {
			if recent[i].Mentions == nil {
				recent[i].Mentions = []string{}
			}
		}
	}

	targetsBySeq := make(map[int][]string, len(posts))
	for _, ev := range events {
		if ev.Type != EventPostCreated {
			continue
		}
		seq, ok := asInt(ev.Data["seq"])
		if !ok {
			continue
		}
		if targets := asStringSlice(ev.Data["delivery_targets"]); len(targets) > 0 {
			targetsBySeq[seq] = targets
		}
	}

	edges := buildMentionEdges(posts, targetsBySeq)

	deliveries := reconstructDeliveries(events, roster)
	queue := []DeliveryItem{}
	for _, item := range deliveries {
		if item.Status == DeliveryDelivered {
			continue
		}
		queue = append(queue, item)
	}
	sortDeliveries(queue)

	snap := Snapshot{
		SchemaVersion:   SchemaVersion,
		Meta:            meta,
		Members:         members,
		RecentPosts:     recent,
		MentionEdges:    edges,
		DeliveryQueue:   queue,
		EvidenceSummary: computeEvidenceSummary(posts),
		EventCount:      len(events),
		PostCount:       len(posts),
		UpdatedAt:       nowRFC3339(),
	}
	if err := writeJSONAtomic(filepath.Join(s.dir, FileSnapshot), snap); err != nil {
		return Snapshot{}, err
	}
	return snap, nil
}

func mergeMentions(explicit []string, body string) ([]string, error) {
	out := []string{}
	seen := make(map[string]struct{})
	add := func(raw string) error {
		name := strings.TrimPrefix(strings.TrimSpace(raw), "@")
		if name == "" {
			return nil
		}
		if name != "all" && !IsValidMemberName(name) {
			return fmt.Errorf("invalid mention target %q", raw)
		}
		if _, ok := seen[name]; !ok {
			seen[name] = struct{}{}
			out = append(out, name)
		}
		return nil
	}
	for _, m := range explicit {
		if err := add(m); err != nil {
			return nil, err
		}
	}
	for _, m := range ParseMentions(body) {
		if err := add(m); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func resolveDeliveryTargets(from string, mentions []string, roster Roster) (targets []string, terminals map[string]string, killed []string) {
	seen := make(map[string]struct{})
	terminals = make(map[string]string)

	addTarget := func(name string, fromBroadcast bool) {
		if name == from {
			return
		}
		if _, ok := seen[name]; ok {
			return
		}
		m, exists := roster.Members[name]
		if fromBroadcast && exists && m.State == StateKilled {
			return
		}
		seen[name] = struct{}{}
		targets = append(targets, name)
		if exists {
			if m.Terminal != "" {
				terminals[name] = m.Terminal
			}
			if m.State == StateKilled {
				killed = append(killed, name)
			}
		}
	}

	activeNames := make([]string, 0, len(roster.Members))
	for name := range roster.Members {
		activeNames = append(activeNames, name)
	}
	sort.Strings(activeNames)

	for _, mention := range mentions {
		if mention == "all" {
			for _, name := range activeNames {
				addTarget(name, true)
			}
			continue
		}
		addTarget(mention, false)
	}
	return targets, terminals, killed
}

type edgeKey struct {
	from string
	to   string
}

func buildMentionEdges(posts []Post, targetsBySeq map[int][]string) []MentionEdge {
	acc := make(map[edgeKey]*MentionEdge)
	for _, p := range posts {
		targets, ok := targetsBySeq[p.Seq]
		if !ok {
			for _, m := range p.Mentions {
				if m != "all" && m != p.From {
					targets = append(targets, m)
				}
			}
		}
		seen := make(map[string]struct{}, len(targets))
		for _, to := range targets {
			if to == p.From || to == "all" {
				continue
			}
			if _, dup := seen[to]; dup {
				continue
			}
			seen[to] = struct{}{}
			k := edgeKey{from: p.From, to: to}
			edge, exists := acc[k]
			if !exists {
				edge = &MentionEdge{From: p.From, To: to}
				acc[k] = edge
			}
			edge.Count++
			if p.Seq > edge.LastSeq {
				edge.LastSeq = p.Seq
			}
		}
	}
	out := make([]MentionEdge, 0, len(acc))
	for _, e := range acc {
		out = append(out, *e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].From != out[j].From {
			return out[i].From < out[j].From
		}
		return out[i].To < out[j].To
	})
	return out
}

func computeEvidenceSummary(posts []Post) EvidenceSummary {
	var summary EvidenceSummary
	var latestTime time.Time
	hasLatest := false

	for _, p := range posts {
		verified := false
		for _, ev := range p.Evidence {
			if !ev.IsCompletePassing() {
				continue
			}
			verified = true
			if parsed, err := time.Parse(time.RFC3339Nano, ev.TS); err == nil {
				if !hasLatest || parsed.After(latestTime) {
					latestTime = parsed
					summary.LastVerifiedAt = ev.TS
					hasLatest = true
				}
			} else if !hasLatest && ev.TS > summary.LastVerifiedAt {
				summary.LastVerifiedAt = ev.TS
			}
		}
		if verified {
			summary.VerifiedPosts++
		} else if p.Kind == KindDone {
			summary.UnverifiedDone++
		}
	}
	return summary
}

type deliveryKey struct {
	seq    int
	target string
}

func reconstructDeliveries(events []TimelineEvent, roster Roster) map[deliveryKey]DeliveryItem {
	items := make(map[deliveryKey]DeliveryItem)
	for _, ev := range events {
		switch ev.Type {
		case EventPostCreated:
			seq, ok := asInt(ev.Data["seq"])
			if !ok {
				continue
			}
			terminals := asStringMap(ev.Data["target_terminals"])
			targets := asStringSlice(ev.Data["delivery_targets"])
			if len(targets) == 0 {
				for _, m := range asStringSlice(ev.Data["mentions"]) {
					if m != "all" && m != ev.Member {
						targets = append(targets, m)
					}
				}
			}
			for _, target := range targets {
				if target == ev.Member {
					continue
				}
				term := terminals[target]
				if term == "" {
					if m, exists := roster.Members[target]; exists {
						term = m.Terminal
					}
				}
				items[deliveryKey{seq: seq, target: target}] = DeliveryItem{
					Seq:       seq,
					Target:    target,
					From:      ev.Member,
					Terminal:  term,
					Status:    DeliveryPending,
					UpdatedAt: ev.TS,
				}
			}

		case EventDeliveryPending, EventDeliveryOK, EventDeliveryDeferred, EventDeliveryFailed:
			seq, ok := asInt(ev.Data["seq"])
			if !ok {
				continue
			}
			target := asString(ev.Data["target"])
			if target == "" {
				target = ev.Member
			}
			if target == "" {
				continue
			}
			key := deliveryKey{seq: seq, target: target}
			item := items[key]
			item.Seq = seq
			item.Target = target
			if from := asString(ev.Data["from"]); from != "" {
				item.From = from
			}
			if term := asString(ev.Data["terminal"]); term != "" {
				item.Terminal = term
			}
			if status := asString(ev.Data["status"]); validDeliveryStatuses[status] {
				item.Status = status
			} else {
				item.Status = eventTypeToDeliveryStatus(ev.Type)
			}
			if attempts, ok := asInt(ev.Data["attempts"]); ok {
				item.Attempts = attempts
			}
			item.NextRetryAt = asString(ev.Data["next_retry_at"])
			item.LastError = asString(ev.Data["last_error"])
			item.UpdatedAt = ev.TS
			items[key] = item
		}
	}
	return items
}

func deliveryEventType(status string) string {
	switch status {
	case DeliveryDelivered:
		return EventDeliveryOK
	case DeliveryDeferred:
		return EventDeliveryDeferred
	case DeliveryFailed:
		return EventDeliveryFailed
	default:
		return EventDeliveryPending
	}
}

func eventTypeToDeliveryStatus(evType string) string {
	switch evType {
	case EventDeliveryOK:
		return DeliveryDelivered
	case EventDeliveryDeferred:
		return DeliveryDeferred
	case EventDeliveryFailed:
		return DeliveryFailed
	default:
		return DeliveryPending
	}
}

func sortDeliveries(items []DeliveryItem) {
	sort.Slice(items, func(i, j int) bool {
		if items[i].Seq != items[j].Seq {
			return items[i].Seq < items[j].Seq
		}
		return items[i].Target < items[j].Target
	})
}

func readMeta(path string) (Meta, error) {
	var meta Meta
	data, err := os.ReadFile(path)
	if err != nil {
		return meta, err
	}
	if err := json.Unmarshal(data, &meta); err != nil {
		return meta, fmt.Errorf("parse %s: %w", path, err)
	}
	return meta, nil
}

func readRoster(path string) (Roster, error) {
	var roster Roster
	data, err := os.ReadFile(path)
	if err != nil {
		return roster, err
	}
	if err := json.Unmarshal(data, &roster); err != nil {
		return roster, fmt.Errorf("parse %s: %w", path, err)
	}
	if roster.Members == nil {
		roster.Members = make(map[string]*Member)
	}
	for name, m := range roster.Members {
		if m == nil {
			delete(roster.Members, name)
			continue
		}
		if m.Name == "" {
			m.Name = name
		}
	}
	return roster, nil
}

func readIndex(path string) (Index, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Index{SchemaVersion: SchemaVersion, Swarms: []IndexEntry{}}, nil
		}
		return Index{}, err
	}
	var idx Index
	if err := json.Unmarshal(data, &idx); err != nil {
		return Index{}, fmt.Errorf("parse %s: %w", path, err)
	}
	if idx.Swarms == nil {
		idx.Swarms = []IndexEntry{}
	}
	return idx, nil
}

func upsertIndexEntry(stateRoot string, entry IndexEntry) error {
	if err := os.MkdirAll(stateRoot, 0o700); err != nil {
		return err
	}
	return withFileLock(filepath.Join(stateRoot, FileIndexLock), func() error {
		idxPath := filepath.Join(stateRoot, FileIndex)
		idx, err := readIndex(idxPath)
		if err != nil {
			return err
		}
		idx.SchemaVersion = SchemaVersion
		updated := false
		for i := range idx.Swarms {
			if idx.Swarms[i].SwarmID == entry.SwarmID {
				idx.Swarms[i] = entry
				updated = true
				break
			}
		}
		if !updated {
			idx.Swarms = append(idx.Swarms, entry)
		}
		idx.UpdatedAt = nowRFC3339()
		return writeJSONAtomic(idxPath, idx)
	})
}

func writeJSONAtomic(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeAtomic(path, data)
}

func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func readJSONL[T any](path string) ([]T, error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []T{}, nil
		}
		return nil, err
	}
	defer func() { _ = f.Close() }()

	r := bufio.NewReader(f)
	out := []T{}
	lineNo := 1
	var pendingBad error

	for {
		line, readErr := r.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			if pendingBad != nil {
				return nil, pendingBad
			}
			var item T
			if err := json.Unmarshal(trimmed, &item); err != nil {
				pendingBad = fmt.Errorf("parse %s line %d: %w", path, lineNo, err)
			} else {
				out = append(out, item)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return nil, readErr
		}
		lineNo++
	}
	// If pendingBad != nil here, it was the trailing non-empty line; skip cleanly.
	return out, nil
}

func appendJSONL(path string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	data = append(data, '\n')

	if err := repairTruncatedTail(path); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// repairTruncatedTail ensures a torn trailing line never corrupts the next appended JSONL record.
func repairTruncatedTail(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return err
	}
	size := info.Size()
	if size == 0 {
		return nil
	}

	// Read backwards with growing window until we locate the start of the last non-empty line.
	const initialChunk int64 = 4096
	window := initialChunk
	var buf []byte
	var offset int64
	var lineStart, lineEnd int64
	endsWithNL := false

	for {
		if window > size {
			window = size
		}
		offset = size - window
		buf = make([]byte, window)
		if _, err := f.ReadAt(buf, offset); err != nil && err != io.EOF {
			return err
		}
		if offset == 0 || window == size {
			endsWithNL = buf[len(buf)-1] == '\n'
			endIdx := len(buf)
			for endIdx > 0 && isWS(buf[endIdx-1]) {
				endIdx--
			}
			if endIdx == 0 {
				return f.Truncate(0)
			}
			nl := bytes.LastIndexByte(buf[:endIdx], '\n')
			lineStart = offset + int64(nl+1)
			lineEnd = offset + int64(endIdx)
			break
		}
		endsWithNL = buf[len(buf)-1] == '\n'
		endIdx := len(buf)
		for endIdx > 0 && isWS(buf[endIdx-1]) {
			endIdx--
		}
		if endIdx == 0 {
			window *= 2
			continue
		}
		nl := bytes.LastIndexByte(buf[:endIdx], '\n')
		if nl >= 0 {
			lineStart = offset + int64(nl+1)
			lineEnd = offset + int64(endIdx)
			break
		}
		window *= 2
	}

	relStart := lineStart - offset
	relEnd := lineEnd - offset
	tail := bytes.TrimSpace(buf[relStart:relEnd])
	if json.Valid(tail) {
		if !endsWithNL {
			if _, err := f.WriteAt([]byte{'\n'}, size); err != nil {
				return err
			}
			return f.Sync()
		}
		return nil
	}
	if err := f.Truncate(lineStart); err != nil {
		return err
	}
	return f.Sync()
}

func isWS(b byte) bool {
	return b == '\n' || b == '\r' || b == ' ' || b == '\t'
}

func cleanAbsPath(p string) string {
	if p == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	return filepath.Clean(abs)
}

func canonicalPath(p string) string {
	abs := cleanAbsPath(p)
	if abs == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved)
	}
	return abs
}

func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func asInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	default:
		return 0, false
	}
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

func asStringSlice(v any) []string {
	switch s := v.(type) {
	case []string:
		out := make([]string, len(s))
		copy(out, s)
		return out
	case []any:
		out := make([]string, 0, len(s))
		for _, item := range s {
			if str, ok := item.(string); ok {
				out = append(out, str)
			}
		}
		return out
	default:
		return nil
	}
}

func asStringMap(v any) map[string]string {
	switch m := v.(type) {
	case map[string]string:
		out := make(map[string]string, len(m))
		for k, val := range m {
			out[k] = val
		}
		return out
	case map[string]any:
		out := make(map[string]string, len(m))
		for k, val := range m {
			if str, ok := val.(string); ok {
				out[k] = str
			}
		}
		return out
	default:
		return nil
	}
}
