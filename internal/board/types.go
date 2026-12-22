package board

import "strings"

const (
	// SchemaVersion is the on-disk schema version for meta.json, snapshot.json, and index.json.
	SchemaVersion = 1

	// DefaultMaxWorkers is the default non-lead worker cap when Meta.MaxWorkers <= 0.
	DefaultMaxWorkers = 8

	// MaxRecentPosts is the maximum number of posts embedded in snapshot.json.
	MaxRecentPosts = 200
)

// Canonical filenames inside each flat swarm directory (<stateRoot>/<swarm-id>/).
const (
	FileMeta     = "meta.json"
	FileRoster   = "roster.json"
	FileBoard    = "board.jsonl"
	FileEvents   = "events.jsonl"
	FileSnapshot = "snapshot.json"
	FileLock     = "board.lock"

	// Index files live directly in <stateRoot>/ (siblings of swarm directories).
	FileIndex     = "index.json"
	FileIndexLock = "index.lock"
)

// Swarm lifecycle statuses.
const (
	StatusActive = "active"
	StatusClosed = "closed"
)

// Member states.
const (
	StateStarting = "starting"
	StateWorking  = "working"
	StateWaiting  = "waiting"
	StateBlocked  = "blocked"
	StateKilled   = "killed"
)

// Post kinds defined in RFC section 3.2.
const (
	KindBrief    = "brief"
	KindUpdate   = "update"
	KindQuestion = "question"
	KindBlocker  = "blocker"
	KindDone     = "done"
	KindVerdict  = "verdict"
	KindSystem   = "system"
)

// Event types defined in RFC section 3.2.
const (
	EventSwarmInit        = "swarm_init"
	EventMemberAdded      = "member_added"
	EventMemberState      = "member_state"
	EventMemberSwitched   = "member_switched"
	EventMemberKilled     = "member_killed"
	EventWorktreeLanded   = "worktree_landed"
	EventPostCreated      = "post_created"
	EventDeliveryPending  = "delivery_pending"
	EventDeliveryOK       = "delivery_ok"
	EventDeliveryDeferred = "delivery_deferred"
	EventDeliveryFailed   = "delivery_failed"
	EventStallAlert       = "stall_alert"
	EventSwarmClosed      = "swarm_closed"
)

// Delivery item statuses.
const (
	DeliveryPending   = "pending"
	DeliveryDeferred  = "deferred"
	DeliveryDelivered = "delivered"
	DeliveryFailed    = "failed"
)

// Meta stores static and low-frequency swarm metadata (meta.json).
type Meta struct {
	SchemaVersion      int    `json:"schema_version"`
	SwarmID            string `json:"swarm_id"`
	Title              string `json:"title"`
	RepoRoot           string `json:"repo_root"`
	BaseHead           string `json:"base_head"`
	HCSession          string `json:"hc_session"`
	SupervisorTerminal string `json:"supervisor_terminal"`
	CoordinatorMember  string `json:"coordinator_member"`
	Status             string `json:"status"`
	MaxWorkers         int    `json:"max_workers"`
	CreatedAt          string `json:"created_at"`
	ClosedAt           string `json:"closed_at,omitempty"`
}

// Member represents a registered swarm participant inside roster.json.
type Member struct {
	Name           string `json:"name"`
	Role           string `json:"role"`
	Engine         string `json:"engine"`
	Model          string `json:"model"`
	PermissionMode string `json:"permission_mode"`
	Terminal       string `json:"terminal"`
	WorkspaceMode  string `json:"workspace_mode"`
	WorktreePath   string `json:"worktree_path,omitempty"`
	State          string `json:"state"`
	StatusSource   string `json:"status_source,omitempty"`
	LastReadSeq    int    `json:"last_read_seq"`
	LastPostSeq    int    `json:"last_post_seq"`
	LastError      string `json:"last_error,omitempty"`
	CreatedAt      string `json:"created_at"`
}

// Roster maps member names to Member records (roster.json).
type Roster struct {
	Members map[string]*Member `json:"members"`
}

// Evidence records raw command verification attached to a Post.
// Per RFC section 3.2, evidence is only considered complete when Cmd, Target,
// ExitCode, and TS are all present; ExitCode == 0 marks passing verification.
type Evidence struct {
	Cmd      string `json:"cmd"`
	Target   string `json:"target,omitempty"`
	ExitCode *int   `json:"exit_code"`
	Summary  string `json:"summary,omitempty"`
	TS       string `json:"ts,omitempty"`
}

// IsCompletePassing reports whether e carries real command, target, timestamp,
// and an explicit exit_code of 0.
func (e Evidence) IsCompletePassing() bool {
	return strings.TrimSpace(e.Cmd) != "" &&
		strings.TrimSpace(e.Target) != "" &&
		e.ExitCode != nil &&
		*e.ExitCode == 0 &&
		strings.TrimSpace(e.TS) != ""
}

// Post is one append-only board entry in board.jsonl.
type Post struct {
	Seq      int        `json:"seq"`
	TS       string     `json:"ts"`
	From     string     `json:"from"`
	Mentions []string   `json:"mentions"`
	Kind     string     `json:"kind"`
	Body     string     `json:"body"`
	Refs     []int      `json:"refs,omitempty"`
	Evidence []Evidence `json:"evidence,omitempty"`
}

// TimelineEvent is one append-only event entry in events.jsonl.
type TimelineEvent struct {
	EID    int            `json:"eid"`
	TS     string         `json:"ts"`
	Type   string         `json:"type"`
	Member string         `json:"member,omitempty"`
	Data   map[string]any `json:"data,omitempty"`
}

// DeliveryItem tracks delivery state for a single (seq, target) mention notification.
type DeliveryItem struct {
	Seq         int    `json:"seq"`
	Target      string `json:"target"`
	From        string `json:"from"`
	Terminal    string `json:"terminal,omitempty"`
	Status      string `json:"status"`
	Attempts    int    `json:"attempts"`
	NextRetryAt string `json:"next_retry_at,omitempty"`
	LastError   string `json:"last_error,omitempty"`
	UpdatedAt   string `json:"updated_at"`
}

// MentionEdge aggregates mention frequency between two members for graph rendering.
type MentionEdge struct {
	From    string `json:"from"`
	To      string `json:"to"`
	Count   int    `json:"count"`
	LastSeq int    `json:"last_seq"`
}

// EvidenceSummary summarizes verified vs unverified completion claims.
type EvidenceSummary struct {
	VerifiedPosts  int    `json:"verified_posts"`
	UnverifiedDone int    `json:"unverified_done"`
	LastVerifiedAt string `json:"last_verified_at,omitempty"`
}

// Snapshot is the single read-only view consumed by UI mods (snapshot.json).
type Snapshot struct {
	SchemaVersion   int             `json:"schema_version"`
	Meta            Meta            `json:"meta"`
	Members         []Member        `json:"members"`
	RecentPosts     []Post          `json:"recent_posts"`
	MentionEdges    []MentionEdge   `json:"mention_edges"`
	DeliveryQueue   []DeliveryItem  `json:"delivery_queue"`
	EvidenceSummary EvidenceSummary `json:"evidence_summary"`
	EventCount      int             `json:"event_count"`
	PostCount       int             `json:"post_count"`
	UpdatedAt       string          `json:"updated_at"`
}

// IndexEntry describes one swarm in <stateRoot>/index.json.
type IndexEntry struct {
	SwarmID   string `json:"swarm_id"`
	Title     string `json:"title"`
	RepoRoot  string `json:"repo_root"`
	HCSession string `json:"hc_session"`
	Status    string `json:"status"`
	Dir       string `json:"dir"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// Index lists known swarms under a state root (<stateRoot>/index.json).
type Index struct {
	SchemaVersion int          `json:"schema_version"`
	Swarms        []IndexEntry `json:"swarms"`
	UpdatedAt     string       `json:"updated_at"`
}
