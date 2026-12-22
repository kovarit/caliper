package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kovarit/caliper"
	"github.com/kovarit/caliper/internal/orchestrator"
	"github.com/kovarit/caliper/internal/setup"
)

func initTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	run("init")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "-m", "init")
	return dir
}

func TestCLIVersionAndDoctorJSON(t *testing.T) {
	var out, errBuf bytes.Buffer
	code := run([]string{"version"}, strings.NewReader(""), &out, &errBuf)
	if code != 0 {
		t.Fatalf("version exit=%d stderr=%s", code, errBuf.String())
	}
	if strings.TrimSpace(out.String()) != caliper.Version() {
		t.Fatalf("expected version %q, got %q", caliper.Version(), out.String())
	}

	home := t.TempDir()
	emptyBin := t.TempDir()
	t.Setenv("PATH", emptyBin)
	out.Reset()
	errBuf.Reset()
	code = run([]string{"doctor", "--json", "--home", home}, strings.NewReader(""), &out, &errBuf)
	// Without hc running, doctor returns 1 but still emits valid structured JSON.
	if code != 1 {
		t.Fatalf("expected doctor exit=1 when hc missing, got %d (stderr=%s)", code, errBuf.String())
	}
	var report setup.DoctorReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("doctor --json output invalid: %v\n%s", err, out.String())
	}
	if len(report.Adapters) != 6 {
		t.Fatalf("expected 6 adapters in doctor JSON, got %d", len(report.Adapters))
	}
}

func TestCLISwarmInitStatusPostReadAndErrors(t *testing.T) {
	repo := initTestRepo(t)
	stateDir := filepath.Join(t.TempDir(), "state")
	t.Setenv("CALIPER_STATE_DIR", stateDir)

	var out, errBuf bytes.Buffer

	// Status on a repo with no swarm exits 0 with empty swarms array.
	code := run([]string{"swarm", "status", "--json", "--cwd", repo}, strings.NewReader(""), &out, &errBuf)
	if code != 0 {
		t.Fatalf("empty status exit=%d stderr=%s", code, errBuf.String())
	}
	var emptyStatus orchestrator.StatusResult
	if err := json.Unmarshal(out.Bytes(), &emptyStatus); err != nil {
		t.Fatalf("invalid empty status JSON: %v\n%s", err, out.String())
	}
	if len(emptyStatus.Swarms) != 0 || emptyStatus.Snapshot != nil {
		t.Fatalf("expected empty status, got %+v", emptyStatus)
	}

	// Init swarm (flags after positional title verifies parseReordered).
	out.Reset()
	errBuf.Reset()
	code = run([]string{"swarm", "init", "CLI Test", "--cwd", repo, "--no-supervisor", "--json"}, strings.NewReader(""), &out, &errBuf)
	if code != 0 {
		t.Fatalf("swarm init exit=%d stderr=%s", code, errBuf.String())
	}
	var initRes orchestrator.InitResult
	if err := json.Unmarshal(out.Bytes(), &initRes); err != nil {
		t.Fatalf("invalid init JSON: %v\n%s", err, out.String())
	}
	if initRes.SwarmID == "" || initRes.SwarmDir == "" {
		t.Fatalf("unexpected init result: %+v", initRes)
	}

	// Status JSON matches keys consumed by herdr-mod/caliper-swarm/main.js.
	out.Reset()
	errBuf.Reset()
	code = run([]string{"swarm", "status", "--json", "--cwd", repo}, strings.NewReader(""), &out, &errBuf)
	if code != 0 {
		t.Fatalf("status exit=%d stderr=%s", code, errBuf.String())
	}
	var statusRaw map[string]any
	if err := json.Unmarshal(out.Bytes(), &statusRaw); err != nil {
		t.Fatalf("invalid status JSON: %v\n%s", err, out.String())
	}
	if statusRaw["swarm_dir"] != initRes.SwarmDir {
		t.Fatalf("expected swarm_dir=%q, got %v", initRes.SwarmDir, statusRaw["swarm_dir"])
	}
	if _, ok := statusRaw["swarms"].([]any); !ok {
		t.Fatalf("expected swarms array in status JSON: %v", statusRaw)
	}
	if _, ok := statusRaw["snapshot"].(map[string]any); !ok {
		t.Fatalf("expected snapshot object in status JSON: %v", statusRaw)
	}

	// Post and read back.
	out.Reset()
	errBuf.Reset()
	code = run([]string{"swarm", "post", "--swarm", initRes.SwarmID, "--kind", "update", "hello board"}, strings.NewReader(""), &out, &errBuf)
	if code != 0 {
		t.Fatalf("swarm post exit=%d stderr=%s", code, errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	code = run([]string{"swarm", "read", "--swarm", initRes.SwarmID, "--since", "0", "--json"}, strings.NewReader(""), &out, &errBuf)
	if code != 0 {
		t.Fatalf("swarm read exit=%d stderr=%s", code, errBuf.String())
	}
	var readRes orchestrator.ReadResult
	if err := json.Unmarshal(out.Bytes(), &readRes); err != nil {
		t.Fatalf("invalid read JSON: %v\n%s", err, out.String())
	}
	if len(readRes.Posts) != 1 || readRes.Posts[0].Body != "hello board" {
		t.Fatalf("unexpected read posts: %+v", readRes.Posts)
	}

	// Flag parsing error paths.
	cases := [][]string{
		{},
		{"unknown-cmd"},
		{"swarm", "init"},
		{"swarm", "read", "--seqs", "notanumber"},
		{"swarm", "status", "--bogus-flag"},
		{"supervise"},
	}
	for _, argv := range cases {
		out.Reset()
		errBuf.Reset()
		if got := run(argv, strings.NewReader(""), &out, &errBuf); got != 2 {
			t.Fatalf("expected exit 2 for %v, got %d (stdout=%q stderr=%q)", argv, got, out.String(), errBuf.String())
		}
	}
}
