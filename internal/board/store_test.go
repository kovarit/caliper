package board

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func intPtr(v int) *int { return &v }

func mustInitTestSwarm(t *testing.T, stateRoot, swarmID, repoRoot string) *Store {
	t.Helper()
	s, err := InitSwarm(stateRoot, Meta{
		SwarmID:  swarmID,
		Title:    "Test Swarm " + swarmID,
		RepoRoot: repoRoot,
	}, Member{
		Name:     "coordinator",
		Engine:   "claude",
		Terminal: "t1",
	})
	if err != nil {
		t.Fatalf("InitSwarm failed: %v", err)
	}
	return s
}

func assertFlatSwarmDir(t *testing.T, dir string) {
	t.Helper()
	allowed := map[string]bool{
		FileMeta:     true,
		FileRoster:   true,
		FileBoard:    true,
		FileEvents:   true,
		FileSnapshot: true,
		FileLock:     true,
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", dir, err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			t.Fatalf("unexpected subdirectory %q inside flat swarm dir %s", entry.Name(), dir)
		}
		if !allowed[entry.Name()] {
			t.Fatalf("unexpected file %q inside flat swarm dir %s", entry.Name(), dir)
		}
	}
}

func TestParseMentions(t *testing.T) {
	tests := []struct {
		name string
		text string
		want []string
	}{
		{
			name: "basic and dedup order",
			text: "hi @api-impl and @sec_review, ping @api-impl and @worker2 again",
			want: []string{"api-impl", "sec_review", "worker2"},
		},
		{
			name: "all broadcast and punctuation",
			text: "(@all), please pause. Also check @worker-1: ready? @worker-2.",
			want: []string{"all", "worker-1", "worker-2"},
		},
		{
			name: "cjk adjacency",
			text: "请@api-impl审查，再@all同步。",
			want: []string{"api-impl", "all"},
		},
		{
			name: "ignore emails",
			text: "contact alice@example.com or a.b+tag@sub.example.com and @real-user",
			want: []string{"real-user"},
		},
		{
			name: "ignore inline code spans",
			text: "skip `@fake1` and ``code `@fake2` `` and ```@fake3``` but hit @real",
			want: []string{"real"},
		},
		{
			name: "unclosed single backtick stays literal",
			text: "oops `unclosed @still-real",
			want: []string{"still-real"},
		},
		{
			name: "ignore triple and quadruple backtick fenced blocks",
			text: strings.Join([]string{
				"before @one",
				"```go",
				"// @inside-three",
				"```",
				"````md",
				"```",
				"@inside-four",
				"```",
				"````",
				"after @two",
			}, "\r\n"),
			want: []string{"one", "two"},
		},
		{
			name: "unclosed fenced block ignores remainder",
			text: "start @first\n```\n@ignored\n@also-ignored",
			want: []string{"first"},
		},
		{
			name: "reject invalid handle forms",
			text: "@Alice @-bad @_bad @@double @fooBar @a@b @ok-1",
			want: []string{"a", "ok-1"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseMentions(tc.text)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ParseMentions(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}
}

func TestValidationHelpers(t *testing.T) {
	validIDs := []string{"sw-20261222-order-idem", "a", "0_test-1"}
	for _, id := range validIDs {
		if !IsValidSwarmID(id) {
			t.Errorf("expected IsValidSwarmID(%q) = true", id)
		}
	}
	invalidIDs := []string{"", "../bad", "a/b", `a\b`, "Upper", "-lead", "_lead", strings.Repeat("a", 65)}
	for _, id := range invalidIDs {
		if IsValidSwarmID(id) {
			t.Errorf("expected IsValidSwarmID(%q) = false", id)
		}
	}

	validNames := []string{"coordinator", "api-impl", "worker_1", "w2"}
	for _, name := range validNames {
		if !IsValidMemberName(name) {
			t.Errorf("expected IsValidMemberName(%q) = true", name)
		}
	}
	invalidNames := []string{"", "all", "Api", "-a", "_a", "a.b", "a/b", strings.Repeat("x", 33)}
	for _, name := range invalidNames {
		if IsValidMemberName(name) {
			t.Errorf("expected IsValidMemberName(%q) = false", name)
		}
	}
}

func TestDefaultStateRoot(t *testing.T) {
	override := filepath.Join(t.TempDir(), "custom-swarms")
	t.Setenv("CALIPER_STATE_DIR", override)
	got, err := DefaultStateRoot()
	if err != nil {
		t.Fatalf("DefaultStateRoot with override: %v", err)
	}
	if got != override {
		t.Fatalf("got %q, want %q", got, override)
	}

	if runtime.GOOS != "windows" {
		t.Setenv("CALIPER_STATE_DIR", "")
		xdg := filepath.Join(t.TempDir(), "xdg-state")
		t.Setenv("XDG_STATE_HOME", xdg)
		got, err = DefaultStateRoot()
		if err != nil {
			t.Fatalf("DefaultStateRoot with XDG_STATE_HOME: %v", err)
		}
		want := filepath.Join(xdg, "caliper", "swarms")
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
}

func TestConcurrentAppendPosts(t *testing.T) {
	stateRoot := t.TempDir()
	repo := filepath.Join(t.TempDir(), "repo")
	s := mustInitTestSwarm(t, stateRoot, "sw-concurrent", repo)

	if err := s.AddMember(Member{Name: "worker-a", Role: "engineer", Engine: "codex", Terminal: "t2"}); err != nil {
		t.Fatalf("AddMember: %v", err)
	}

	const n = 20
	var wg sync.WaitGroup
	errs := make(chan error, n)
	seqs := make(chan int, n)

	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			// Half use the shared store; half open separate handles to exercise flock too.
			targetStore := s
			if idx%2 == 1 {
				opened, err := OpenDir(s.Dir())
				if err != nil {
					errs <- err
					return
				}
				targetStore = opened
			}
			post, err := targetStore.AppendPost(Post{
				From: "worker-a",
				Kind: KindUpdate,
				Body: fmt.Sprintf("@coordinator update %d", idx),
			})
			if err != nil {
				errs <- err
				return
			}
			seqs <- post.Seq
		}(i)
	}
	wg.Wait()
	close(errs)
	close(seqs)

	for err := range errs {
		t.Fatalf("concurrent AppendPost error: %v", err)
	}

	seen := make(map[int]bool, n)
	for seq := range seqs {
		if seen[seq] {
			t.Fatalf("duplicate seq %d", seq)
		}
		seen[seq] = true
	}
	for want := 1; want <= n; want++ {
		if !seen[want] {
			t.Fatalf("missing seq %d", want)
		}
	}

	posts, err := s.ReadPosts(0, nil, 0)
	if err != nil {
		t.Fatalf("ReadPosts: %v", err)
	}
	if len(posts) != n {
		t.Fatalf("len(posts) = %d, want %d", len(posts), n)
	}
	for i, p := range posts {
		if p.Seq != i+1 {
			t.Fatalf("posts[%d].Seq = %d, want %d", i, p.Seq, i+1)
		}
	}

	snapBytes, err := os.ReadFile(filepath.Join(s.Dir(), FileSnapshot))
	if err != nil {
		t.Fatalf("read snapshot.json: %v", err)
	}
	var snap Snapshot
	if err := json.Unmarshal(snapBytes, &snap); err != nil {
		t.Fatalf("invalid snapshot.json: %v", err)
	}
	if snap.PostCount != n || len(snap.RecentPosts) != n {
		t.Fatalf("snapshot post counts got post_count=%d recent=%d, want %d", snap.PostCount, len(snap.RecentPosts), n)
	}
	if len(snap.MentionEdges) != 1 || snap.MentionEdges[0].From != "worker-a" || snap.MentionEdges[0].To != "coordinator" || snap.MentionEdges[0].Count != n || snap.MentionEdges[0].LastSeq != n {
		t.Fatalf("unexpected mention_edges: %+v", snap.MentionEdges)
	}

	assertFlatSwarmDir(t, s.Dir())
}

func TestTruncatedTrailingJSONLRecovery(t *testing.T) {
	stateRoot := t.TempDir()
	s := mustInitTestSwarm(t, stateRoot, "sw-truncate", filepath.Join(t.TempDir(), "repo"))

	p1, err := s.AppendPost(Post{From: "coordinator", Kind: KindBrief, Body: "first post"})
	if err != nil {
		t.Fatalf("AppendPost 1: %v", err)
	}
	if p1.Seq != 1 {
		t.Fatalf("p1.Seq = %d, want 1", p1.Seq)
	}

	// Simulate torn trailing writes (no trailing newline on board.jsonl, trailing newline on events.jsonl).
	boardPath := filepath.Join(s.Dir(), FileBoard)
	eventsPath := filepath.Join(s.Dir(), FileEvents)

	bf, err := os.OpenFile(boardPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatalf("open board.jsonl: %v", err)
	}
	if _, err := bf.WriteString(`{"seq":2,"ts":"2026-12-22T00:00:00Z","bo`); err != nil {
		t.Fatalf("write torn board tail: %v", err)
	}
	_ = bf.Close()

	ef, err := os.OpenFile(eventsPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatalf("open events.jsonl: %v", err)
	}
	if _, err := ef.WriteString("{\"eid\":99,\"type\":\"brok\n"); err != nil {
		t.Fatalf("write torn event tail: %v", err)
	}
	_ = ef.Close()

	posts, err := s.ReadPosts(0, nil, 0)
	if err != nil {
		t.Fatalf("ReadPosts with torn tail failed: %v", err)
	}
	if len(posts) != 1 || posts[0].Seq != 1 {
		t.Fatalf("unexpected posts after torn tail read: %+v", posts)
	}

	eventsBefore, err := s.ReadEvents(0)
	if err != nil {
		t.Fatalf("ReadEvents with torn tail failed: %v", err)
	}
	if len(eventsBefore) != 3 { // swarm_init, member_added, post_created
		t.Fatalf("len(eventsBefore) = %d, want 3", len(eventsBefore))
	}

	// Next append must repair both torn tails and continue cleanly with seq=2 and eid=4.
	p2, err := s.AppendPost(Post{From: "coordinator", Kind: KindUpdate, Body: "second post"})
	if err != nil {
		t.Fatalf("AppendPost after torn tail failed: %v", err)
	}
	if p2.Seq != 2 {
		t.Fatalf("p2.Seq = %d, want 2", p2.Seq)
	}
	eventsAfter, err := s.ReadEvents(0)
	if err != nil {
		t.Fatalf("ReadEvents after recovery failed: %v", err)
	}
	if eventsAfter[len(eventsAfter)-1].EID != 4 {
		t.Fatalf("last EID = %d, want 4", eventsAfter[len(eventsAfter)-1].EID)
	}

	// Interior corruption must still surface an error rather than disappearing silently.
	corrupt := `{"seq":1,"from":"a","kind":"update","body":"ok","mentions":[]}` + "\n" +
		`{"seq":2,"BROKEN` + "\n" +
		`{"seq":3,"from":"a","kind":"update","body":"ok","mentions":[]}` + "\n"
	if err := os.WriteFile(boardPath, []byte(corrupt), 0o600); err != nil {
		t.Fatalf("write interior corruption: %v", err)
	}
	if _, err := s.ReadPosts(0, nil, 0); err == nil {
		t.Fatal("expected error for interior JSONL corruption, got nil")
	}
}

func TestLongPostLineAndSnapshotCap(t *testing.T) {
	stateRoot := t.TempDir()
	s := mustInitTestSwarm(t, stateRoot, "sw-cap", filepath.Join(t.TempDir(), "repo"))

	// Exceed bufio.Scanner's 64 KiB default token limit.
	longBody := strings.Repeat("x", 128*1024)
	if _, err := s.AppendPost(Post{From: "coordinator", Kind: KindUpdate, Body: longBody}); err != nil {
		t.Fatalf("AppendPost long body: %v", err)
	}
	got, err := s.ReadPosts(0, []int{1}, 0)
	if err != nil {
		t.Fatalf("ReadPosts long body: %v", err)
	}
	if len(got) != 1 || len(got[0].Body) != len(longBody) {
		t.Fatalf("long body roundtrip mismatch: got %d posts", len(got))
	}

	for i := 2; i <= MaxRecentPosts+15; i++ {
		if _, err := s.AppendPost(Post{From: "coordinator", Kind: KindUpdate, Body: fmt.Sprintf("msg %d", i)}); err != nil {
			t.Fatalf("AppendPost %d: %v", i, err)
		}
	}
	snap, err := s.GetSnapshot()
	if err != nil {
		t.Fatalf("GetSnapshot: %v", err)
	}
	wantTotal := MaxRecentPosts + 15
	if snap.PostCount != wantTotal {
		t.Fatalf("snap.PostCount = %d, want %d", snap.PostCount, wantTotal)
	}
	if len(snap.RecentPosts) != MaxRecentPosts {
		t.Fatalf("len(snap.RecentPosts) = %d, want %d", len(snap.RecentPosts), MaxRecentPosts)
	}
	if snap.RecentPosts[0].Seq != 16 || snap.RecentPosts[len(snap.RecentPosts)-1].Seq != wantTotal {
		t.Fatalf("recent window = [%d..%d], want [16..%d]",
			snap.RecentPosts[0].Seq, snap.RecentPosts[len(snap.RecentPosts)-1].Seq, wantTotal)
	}

	// Verify ReadPosts limit/since/seqs semantics.
	page, err := s.ReadPosts(10, nil, 5)
	if err != nil {
		t.Fatalf("ReadPosts page: %v", err)
	}
	if len(page) != 5 || page[0].Seq != 11 || page[4].Seq != 15 {
		t.Fatalf("unexpected page: %+v", page)
	}
	picked, err := s.ReadPosts(100, []int{2, 200}, 0)
	if err != nil {
		t.Fatalf("ReadPosts seqs: %v", err)
	}
	if len(picked) != 2 || picked[0].Seq != 2 || picked[1].Seq != 200 {
		t.Fatalf("unexpected picked posts: %+v", picked)
	}
}

func TestDeliveryLifecycleAndBroadcast(t *testing.T) {
	stateRoot := t.TempDir()
	s := mustInitTestSwarm(t, stateRoot, "sw-delivery", filepath.Join(t.TempDir(), "repo"))

	if err := s.AddMember(Member{Name: "api-impl", Role: "engineer", Engine: "codex", Terminal: "t2"}); err != nil {
		t.Fatalf("AddMember api-impl: %v", err)
	}
	if err := s.AddMember(Member{Name: "sec-review", Role: "reviewer", Engine: "claude", Terminal: "t3"}); err != nil {
		t.Fatalf("AddMember sec-review: %v", err)
	}
	if err := s.AddMember(Member{Name: "old-worker", Role: "engineer", Engine: "agy", Terminal: "t4"}); err != nil {
		t.Fatalf("AddMember old-worker: %v", err)
	}
	if err := s.RemoveMember("old-worker"); err != nil {
		t.Fatalf("RemoveMember old-worker: %v", err)
	}

	// Broadcast skips self (coordinator) and killed member (old-worker).
	p1, err := s.AppendPost(Post{
		From:     "coordinator",
		Mentions: []string{"@all"},
		Kind:     KindBrief,
		Body:     "kickoff @api-impl",
	})
	if err != nil {
		t.Fatalf("AppendPost broadcast: %v", err)
	}
	if !reflect.DeepEqual(p1.Mentions, []string{"all", "api-impl"}) {
		t.Fatalf("merged mentions = %v, want [all api-impl]", p1.Mentions)
	}

	pending, err := s.GetPendingDeliveries()
	if err != nil {
		t.Fatalf("GetPendingDeliveries: %v", err)
	}
	if len(pending) != 2 || pending[0].Target != "api-impl" || pending[1].Target != "sec-review" {
		t.Fatalf("unexpected pending deliveries: %+v", pending)
	}
	if pending[0].Terminal != "t2" || pending[1].Terminal != "t3" {
		t.Fatalf("unexpected terminals: %+v", pending)
	}

	// Defer api-impl, then deliver it.
	retryAt := time.Now().UTC().Add(30 * time.Second).Format(time.RFC3339)
	if err := s.UpdateDelivery(p1.Seq, "api-impl", func(d *DeliveryItem) {
		d.Status = DeliveryDeferred
		d.Attempts = 1
		d.NextRetryAt = retryAt
		d.LastError = "blocked on prompt"
	}); err != nil {
		t.Fatalf("UpdateDelivery defer: %v", err)
	}

	// Reopen from disk to prove state is projected from events.jsonl with no extra files.
	reopened, err := OpenSwarm(stateRoot, "sw-delivery")
	if err != nil {
		t.Fatalf("OpenSwarm: %v", err)
	}
	pending, err = reopened.GetPendingDeliveries()
	if err != nil {
		t.Fatalf("GetPendingDeliveries after reopen: %v", err)
	}
	if len(pending) != 2 || pending[0].Status != DeliveryDeferred || pending[0].Attempts != 1 || pending[0].NextRetryAt != retryAt {
		t.Fatalf("unexpected deferred state after reopen: %+v", pending)
	}

	if err := reopened.UpdateDelivery(p1.Seq, "api-impl", func(d *DeliveryItem) {
		d.Status = DeliveryDelivered
		d.Attempts = 2
	}); err != nil {
		t.Fatalf("UpdateDelivery deliver: %v", err)
	}
	if err := reopened.UpdateDelivery(p1.Seq, "sec-review", func(d *DeliveryItem) {
		d.Status = DeliveryFailed
		d.Attempts = 3
		d.LastError = "terminal missing"
	}); err != nil {
		t.Fatalf("UpdateDelivery fail: %v", err)
	}

	pending, err = reopened.GetPendingDeliveries()
	if err != nil {
		t.Fatalf("GetPendingDeliveries final: %v", err)
	}
	if len(pending) != 0 {
		t.Fatalf("expected 0 pending deliveries, got %+v", pending)
	}
	snap, err := reopened.GetSnapshot()
	if err != nil {
		t.Fatalf("GetSnapshot: %v", err)
	}
	if len(snap.DeliveryQueue) != 1 || snap.DeliveryQueue[0].Target != "sec-review" || snap.DeliveryQueue[0].Status != DeliveryFailed {
		t.Fatalf("snapshot delivery_queue = %+v, want only failed sec-review", snap.DeliveryQueue)
	}

	// Explicitly mentioning a killed member records immediate failed delivery.
	p2, err := reopened.AppendPost(Post{From: "coordinator", Kind: KindUpdate, Body: "ping @old-worker"})
	if err != nil {
		t.Fatalf("AppendPost killed mention: %v", err)
	}
	snap, err = reopened.GetSnapshot()
	if err != nil {
		t.Fatalf("GetSnapshot 2: %v", err)
	}
	foundKilledFail := false
	for _, item := range snap.DeliveryQueue {
		if item.Seq == p2.Seq && item.Target == "old-worker" && item.Status == DeliveryFailed {
			foundKilledFail = true
		}
	}
	if !foundKilledFail {
		t.Fatalf("expected immediate failed delivery for killed member, queue=%+v", snap.DeliveryQueue)
	}
}

func TestEvidenceSummary(t *testing.T) {
	stateRoot := t.TempDir()
	s := mustInitTestSwarm(t, stateRoot, "sw-evidence", filepath.Join(t.TempDir(), "repo"))

	t1 := "2026-12-22T02:00:00Z"
	t2 := "2026-12-22T02:05:00Z"

	cases := []Post{
		// Done with no evidence -> unverified_done
		{From: "coordinator", Kind: KindDone, Body: "no proof"},
		// Done with nil exit_code -> unverified_done
		{From: "coordinator", Kind: KindDone, Body: "nil exit", Evidence: []Evidence{{Cmd: "go test ./...", Target: "repo", ExitCode: nil, TS: t1}}},
		// Done with missing target -> unverified_done
		{From: "coordinator", Kind: KindDone, Body: "missing target", Evidence: []Evidence{{Cmd: "go test ./...", ExitCode: intPtr(0), TS: t1}}},
		// Done with missing ts -> unverified_done
		{From: "coordinator", Kind: KindDone, Body: "missing ts", Evidence: []Evidence{{Cmd: "go test ./...", Target: "repo", ExitCode: intPtr(0)}}},
		// Done with failing exit_code -> unverified_done
		{From: "coordinator", Kind: KindDone, Body: "failing test", Evidence: []Evidence{{Cmd: "go test ./...", Target: "repo", ExitCode: intPtr(1), TS: t1}}},
		// Done with complete passing evidence -> verified_posts (earlier ts)
		{From: "coordinator", Kind: KindDone, Body: "verified done", Evidence: []Evidence{{Cmd: "go test ./internal/board", Target: "worktree:a", ExitCode: intPtr(0), Summary: "ok", TS: t1}}},
		// Verdict with complete passing evidence -> verified_posts (later ts)
		{From: "coordinator", Kind: KindVerdict, Body: "verified verdict", Evidence: []Evidence{{Cmd: "go vet ./...", Target: "repo", ExitCode: intPtr(0), TS: t2}}},
	}

	for _, p := range cases {
		if _, err := s.AppendPost(p); err != nil {
			t.Fatalf("AppendPost(%q): %v", p.Body, err)
		}
	}

	snap, err := s.GetSnapshot()
	if err != nil {
		t.Fatalf("GetSnapshot: %v", err)
	}
	if snap.EvidenceSummary.UnverifiedDone != 5 {
		t.Fatalf("UnverifiedDone = %d, want 5", snap.EvidenceSummary.UnverifiedDone)
	}
	if snap.EvidenceSummary.VerifiedPosts != 2 {
		t.Fatalf("VerifiedPosts = %d, want 2", snap.EvidenceSummary.VerifiedPosts)
	}
	if snap.EvidenceSummary.LastVerifiedAt != t2 {
		t.Fatalf("LastVerifiedAt = %q, want %q", snap.EvidenceSummary.LastVerifiedAt, t2)
	}
}

func TestRosterCloseAndFindActiveForRepo(t *testing.T) {
	stateRoot := t.TempDir()
	repoA := filepath.Join(t.TempDir(), "repo-a")
	repoB := filepath.Join(t.TempDir(), "repo-b")
	if err := os.MkdirAll(repoA, 0o700); err != nil {
		t.Fatalf("MkdirAll repoA: %v", err)
	}
	if err := os.MkdirAll(repoB, 0o700); err != nil {
		t.Fatalf("MkdirAll repoB: %v", err)
	}

	sA, err := InitSwarm(stateRoot, Meta{
		SwarmID:    "sw-repo-a",
		Title:      "Repo A Swarm",
		RepoRoot:   repoA,
		MaxWorkers: 1,
	}, Member{Name: "coordinator", Role: "lead", Engine: "claude", Terminal: "t1"})
	if err != nil {
		t.Fatalf("InitSwarm A: %v", err)
	}
	_ = mustInitTestSwarm(t, stateRoot, "sw-repo-b", repoB)

	if err := sA.SetSupervisorTerminal("t99"); err != nil {
		t.Fatalf("SetSupervisorTerminal: %v", err)
	}
	meta, err := sA.GetMeta()
	if err != nil || meta.SupervisorTerminal != "t99" {
		t.Fatalf("GetMeta supervisor = %q, err=%v", meta.SupervisorTerminal, err)
	}

	if err := sA.AddMember(Member{Name: "w1", Role: "engineer", Engine: "codex", Terminal: "t2"}); err != nil {
		t.Fatalf("AddMember w1: %v", err)
	}
	if err := sA.AddMember(Member{Name: "w1", Role: "engineer", Engine: "codex"}); !errors.Is(err, ErrDuplicateMember) {
		t.Fatalf("expected ErrDuplicateMember, got %v", err)
	}
	if err := sA.AddMember(Member{Name: "w2", Role: "engineer", Engine: "codex"}); !errors.Is(err, ErrMaxWorkers) {
		t.Fatalf("expected ErrMaxWorkers, got %v", err)
	}

	if err := sA.UpdateMember("w1", func(m *Member) {
		m.State = StateWorking
		m.StatusSource = "osc7501"
	}); err != nil {
		t.Fatalf("UpdateMember: %v", err)
	}
	if err := sA.MarkRead("w1", 5); err != nil {
		t.Fatalf("MarkRead 5: %v", err)
	}
	if err := sA.MarkRead("w1", 2); err != nil {
		t.Fatalf("MarkRead 2 (should not regress): %v", err)
	}
	roster, err := sA.GetRoster()
	if err != nil {
		t.Fatalf("GetRoster: %v", err)
	}
	if roster.Members["w1"].LastReadSeq != 5 || roster.Members["w1"].State != StateWorking {
		t.Fatalf("unexpected w1 state: %+v", roster.Members["w1"])
	}

	events, err := sA.ReadEvents(0)
	if err != nil {
		t.Fatalf("ReadEvents: %v", err)
	}
	hasStateEvent := false
	for _, ev := range events {
		if ev.Type == EventMemberState && ev.Member == "w1" {
			hasStateEvent = true
		}
	}
	if !hasStateEvent {
		t.Fatalf("expected member_state event for w1, events=%+v", events)
	}

	found, err := FindActiveForRepo(stateRoot, repoA)
	if err != nil {
		t.Fatalf("FindActiveForRepo repoA: %v", err)
	}
	if found.SwarmID() != "sw-repo-a" {
		t.Fatalf("found %q, want sw-repo-a", found.SwarmID())
	}

	if err := sA.CloseSwarm("all done"); err != nil {
		t.Fatalf("CloseSwarm: %v", err)
	}
	// Idempotent second close.
	if err := sA.CloseSwarm("again"); err != nil {
		t.Fatalf("CloseSwarm second call: %v", err)
	}
	if _, err := sA.AppendPost(Post{From: "coordinator", Body: "too late"}); !errors.Is(err, ErrSwarmClosed) {
		t.Fatalf("expected ErrSwarmClosed on AppendPost, got %v", err)
	}
	if err := sA.AddMember(Member{Name: "w3", Role: "engineer"}); !errors.Is(err, ErrSwarmClosed) {
		t.Fatalf("expected ErrSwarmClosed on AddMember, got %v", err)
	}

	if _, err := FindActiveForRepo(stateRoot, repoA); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after close, got %v", err)
	}

	list, err := ListSwarms(stateRoot)
	if err != nil {
		t.Fatalf("ListSwarms: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("len(ListSwarms) = %d, want 2", len(list))
	}
	for _, entry := range list {
		if entry.SwarmID == "sw-repo-a" && entry.Status != StatusClosed {
			t.Fatalf("expected sw-repo-a closed in index, got %s", entry.Status)
		}
	}
	assertFlatSwarmDir(t, sA.Dir())
}
