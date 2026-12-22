package worktree

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func initTempRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()

	runTestGit(t, repo, "init", "-b", "main")
	runTestGit(t, repo, "config", "core.autocrlf", "false")
	runTestGit(t, repo, "config", "user.name", "Caliper Test")
	runTestGit(t, repo, "config", "user.email", "test@example.com")

	writeTestFile(t, filepath.Join(repo, "hello.txt"), []byte("line 1\nline 2\nline 3\n"), 0o644)
	writeTestFile(t, filepath.Join(repo, "data.bin"), []byte{0x00, 0x01, 0x02, 0xff, 0x10, 0x00}, 0o644)
	writeTestFile(t, filepath.Join(repo, "dir with spaces", "note file.txt"), []byte("initial note\n"), 0o644)

	runTestGit(t, repo, "add", ".")
	runTestGit(t, repo, "commit", "-m", "initial commit")
	return repo
}

func runTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{"-C", dir}, args...)
	cmd := exec.Command("git", full...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s failed: %v\n%s", strings.Join(args, " "), err, string(out))
	}
	return string(out)
}

func writeTestFile(t *testing.T, path string, data []byte, perm os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, data, perm); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, perm); err != nil {
			t.Fatalf("chmod %s: %v", path, err)
		}
	}
}

func TestRepoRootHeadSHAAndCreate(t *testing.T) {
	repo := initTempRepo(t)
	sub := filepath.Join(repo, "dir with spaces")

	gotRoot, err := RepoRoot(sub)
	if err != nil {
		t.Fatalf("RepoRoot: %v", err)
	}
	wantReal, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatalf("EvalSymlinks(repo): %v", err)
	}
	gotReal, err := filepath.EvalSymlinks(gotRoot)
	if err != nil {
		t.Fatalf("EvalSymlinks(gotRoot): %v", err)
	}
	if gotReal != wantReal {
		t.Fatalf("RepoRoot = %q, want %q", gotReal, wantReal)
	}

	head, err := HeadSHA(repo)
	if err != nil {
		t.Fatalf("HeadSHA: %v", err)
	}
	if len(head) != 40 {
		t.Fatalf("HeadSHA length = %d (%q), want 40", len(head), head)
	}

	dirty, err := IsDirty(repo)
	if err != nil {
		t.Fatalf("IsDirty: %v", err)
	}
	if dirty {
		t.Fatal("expected clean repo initially")
	}

	// Dirty the main checkout without committing.
	writeTestFile(t, filepath.Join(repo, "hello.txt"), []byte("uncommitted main edit\n"), 0o644)

	wtBase := filepath.Join(t.TempDir(), "worktrees")
	res, err := Create(repo, wtBase, "worker-1", "")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() {
		_ = Remove(repo, res.Path, true)
	})

	if res.BaseRef != "HEAD" {
		t.Fatalf("BaseRef = %q, want HEAD", res.BaseRef)
	}
	if res.BaseSHA != head {
		t.Fatalf("BaseSHA = %q, want %q", res.BaseSHA, head)
	}
	if !res.MainCheckoutDirty {
		t.Fatal("expected MainCheckoutDirty = true")
	}
	wantPath := filepath.Join(wtBase, "worker-1")
	if res.Path != wantPath {
		t.Fatalf("Path = %q, want %q", res.Path, wantPath)
	}

	// Worktree starts from committed HEAD, not dirty main checkout.
	wtHello, err := os.ReadFile(filepath.Join(res.Path, "hello.txt"))
	if err != nil {
		t.Fatalf("read worktree hello.txt: %v", err)
	}
	if string(wtHello) != "line 1\nline 2\nline 3\n" {
		t.Fatalf("worktree hello.txt = %q, expected committed HEAD content", string(wtHello))
	}

	// Reject unsafe worktree names.
	for _, bad := range []string{"", " ", ".", "..", "a/b", `a\b`, "../escape", " lead", "trail ", "bad:name"} {
		if _, err := Create(repo, wtBase, bad, ""); err == nil {
			t.Errorf("Create accepted invalid name %q", bad)
		}
	}
	if _, err := Create(repo, wtBase, "bad-ref", "--detach"); err == nil {
		t.Error("Create accepted flag-like baseRef")
	}
}

func TestInspectSpacesRenamesAndDeletes(t *testing.T) {
	repo := initTempRepo(t)
	runTestGit(t, repo, "mv", "dir with spaces/note file.txt", "dir with spaces/renamed file.txt")
	writeTestFile(t, filepath.Join(repo, "hello.txt"), []byte("modified\n"), 0o644)
	writeTestFile(t, filepath.Join(repo, "new dir", "new file.txt"), []byte("untracked\n"), 0o644)

	st, err := Inspect(repo)
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if st.Clean {
		t.Fatal("expected dirty status")
	}
	if !strings.HasPrefix(st.Short, " M hello.txt") && !strings.Contains(st.Short, "\n M hello.txt") {
		t.Fatalf("Short should preserve leading space on modified file, got:\n%q", st.Short)
	}
	if !slices.Contains(st.Tracked, "hello.txt") {
		t.Fatalf("Tracked missing hello.txt: %v", st.Tracked)
	}
	if !slices.Contains(st.Tracked, "dir with spaces/renamed file.txt") {
		t.Fatalf("Tracked missing renamed file: %v", st.Tracked)
	}
	if !slices.Contains(st.Deleted, "dir with spaces/note file.txt") {
		t.Fatalf("Deleted missing rename origin: %v", st.Deleted)
	}
	if !slices.Contains(st.Untracked, "new dir/new file.txt") {
		t.Fatalf("Untracked missing nested file: %v", st.Untracked)
	}
}

func TestLandDryRunAndApplyTrackedBinaryAndUntracked(t *testing.T) {
	repo := initTempRepo(t)
	wtBase := filepath.Join(t.TempDir(), "worktrees")
	wt, err := Create(repo, wtBase, "worker-land", "")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() {
		_ = Remove(repo, wt.Path, true)
	})

	newText := []byte("line 1\nline 2 edited\nline 3\n")
	newBin := []byte{0x00, 0xde, 0xad, 0xbe, 0xef, 0x00, 0x42}
	newSpaceText := []byte("updated spaced note\n")
	scriptData := []byte("#!/bin/sh\necho ok\n")
	plainUntracked := []byte("new untracked doc\n")

	writeTestFile(t, filepath.Join(wt.Path, "hello.txt"), newText, 0o644)
	writeTestFile(t, filepath.Join(wt.Path, "data.bin"), newBin, 0o644)
	writeTestFile(t, filepath.Join(wt.Path, "dir with spaces", "note file.txt"), newSpaceText, 0o644)
	writeTestFile(t, filepath.Join(wt.Path, "bin", "run tool.sh"), scriptData, 0o755)
	writeTestFile(t, filepath.Join(wt.Path, "docs", "notes.txt"), plainUntracked, 0o644)

	// Dry run verifies patch + untracked files without modifying main checkout.
	dry, err := Land(repo, wt.Path, true)
	if err != nil {
		t.Fatalf("Land dryRun: %v", err)
	}
	if !dry.DryRun {
		t.Fatal("expected DryRun = true")
	}
	if dry.PatchBytes == 0 {
		t.Fatal("expected PatchBytes > 0")
	}
	if dry.AppliedTracked {
		t.Fatal("expected AppliedTracked = false during dry run")
	}
	if len(dry.CopiedUntracked) != 0 {
		t.Fatalf("expected no copied untracked files during dry run, got %v", dry.CopiedUntracked)
	}
	dirty, err := IsDirty(repo)
	if err != nil {
		t.Fatalf("IsDirty: %v", err)
	}
	if dirty {
		t.Fatal("main checkout must remain clean after dry run")
	}

	// Real land applies tracked text/binary edits and copies untracked files preserving mode.
	applied, err := Land(repo, wt.Path, false)
	if err != nil {
		t.Fatalf("Land apply: %v", err)
	}
	if applied.DryRun {
		t.Fatal("expected DryRun = false")
	}
	if !applied.AppliedTracked {
		t.Fatal("expected AppliedTracked = true")
	}
	if !slices.Contains(applied.CopiedUntracked, "bin/run tool.sh") || !slices.Contains(applied.CopiedUntracked, "docs/notes.txt") {
		t.Fatalf("unexpected CopiedUntracked: %v", applied.CopiedUntracked)
	}

	gotText, err := os.ReadFile(filepath.Join(repo, "hello.txt"))
	if err != nil || !bytes.Equal(gotText, newText) {
		t.Fatalf("hello.txt = %q (err=%v), want %q", gotText, err, newText)
	}
	gotBin, err := os.ReadFile(filepath.Join(repo, "data.bin"))
	if err != nil || !bytes.Equal(gotBin, newBin) {
		t.Fatalf("data.bin = %x (err=%v), want %x", gotBin, err, newBin)
	}
	gotSpace, err := os.ReadFile(filepath.Join(repo, "dir with spaces", "note file.txt"))
	if err != nil || !bytes.Equal(gotSpace, newSpaceText) {
		t.Fatalf("spaced note = %q (err=%v), want %q", gotSpace, err, newSpaceText)
	}
	gotScript, err := os.ReadFile(filepath.Join(repo, "bin", "run tool.sh"))
	if err != nil || !bytes.Equal(gotScript, scriptData) {
		t.Fatalf("script = %q (err=%v), want %q", gotScript, err, scriptData)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(repo, "bin", "run tool.sh"))
		if err != nil {
			t.Fatalf("stat script: %v", err)
		}
		if info.Mode().Perm() != 0o755 {
			t.Fatalf("script mode = %o, want 0755", info.Mode().Perm())
		}
		docInfo, err := os.Stat(filepath.Join(repo, "docs", "notes.txt"))
		if err != nil {
			t.Fatalf("stat doc: %v", err)
		}
		if docInfo.Mode().Perm() != 0o644 {
			t.Fatalf("doc mode = %o, want 0644", docInfo.Mode().Perm())
		}
	}
}

func TestLandConflictsAndNoPartialOverwrite(t *testing.T) {
	t.Run("untracked conflict", func(t *testing.T) {
		repo := initTempRepo(t)
		wtBase := filepath.Join(t.TempDir(), "worktrees")
		wt, err := Create(repo, wtBase, "worker-uconflict", "")
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		t.Cleanup(func() { _ = Remove(repo, wt.Path, true) })

		writeTestFile(t, filepath.Join(wt.Path, "hello.txt"), []byte("line 1\nfrom wt\nline 3\n"), 0o644)
		writeTestFile(t, filepath.Join(wt.Path, "new-a.txt"), []byte("safe new file\n"), 0o644)
		writeTestFile(t, filepath.Join(wt.Path, "conflict.txt"), []byte("wt content\n"), 0o644)
		writeTestFile(t, filepath.Join(repo, "conflict.txt"), []byte("main content\n"), 0o644)

		res, err := Land(repo, wt.Path, false)
		if err == nil {
			t.Fatal("expected error for conflicting untracked file")
		}
		if !slices.Contains(res.Conflicts, "conflict.txt") {
			t.Fatalf("Conflicts = %v, want conflict.txt", res.Conflicts)
		}
		if res.AppliedTracked {
			t.Fatal("must not apply tracked patch on untracked conflict")
		}

		// Verify no partial writes occurred.
		mainConflict, _ := os.ReadFile(filepath.Join(repo, "conflict.txt"))
		if string(mainConflict) != "main content\n" {
			t.Fatalf("conflict.txt was overwritten: %q", string(mainConflict))
		}
		if _, statErr := os.Stat(filepath.Join(repo, "new-a.txt")); !os.IsNotExist(statErr) {
			t.Fatalf("new-a.txt should not have been copied on conflict, statErr=%v", statErr)
		}
		mainHello, _ := os.ReadFile(filepath.Join(repo, "hello.txt"))
		if string(mainHello) != "line 1\nline 2\nline 3\n" {
			t.Fatalf("hello.txt should remain unchanged: %q", string(mainHello))
		}
	})

	t.Run("identical untracked file is not a conflict", func(t *testing.T) {
		repo := initTempRepo(t)
		wtBase := filepath.Join(t.TempDir(), "worktrees")
		wt, err := Create(repo, wtBase, "worker-identical", "")
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		t.Cleanup(func() { _ = Remove(repo, wt.Path, true) })

		same := []byte("exact same\n")
		writeTestFile(t, filepath.Join(repo, "same.txt"), same, 0o644)
		writeTestFile(t, filepath.Join(wt.Path, "same.txt"), same, 0o644)

		res, err := Land(repo, wt.Path, false)
		if err != nil {
			t.Fatalf("expected no error for identical untracked file, got: %v", err)
		}
		if len(res.Conflicts) != 0 {
			t.Fatalf("unexpected conflicts: %v", res.Conflicts)
		}
		if len(res.CopiedUntracked) != 0 {
			t.Fatalf("expected identical file not to be overwritten, got CopiedUntracked=%v", res.CopiedUntracked)
		}
	})

	t.Run("tracked conflict", func(t *testing.T) {
		repo := initTempRepo(t)
		wtBase := filepath.Join(t.TempDir(), "worktrees")
		wt, err := Create(repo, wtBase, "worker-tconflict", "")
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		t.Cleanup(func() { _ = Remove(repo, wt.Path, true) })

		writeTestFile(t, filepath.Join(repo, "hello.txt"), []byte("line 1\nline 2 main changed\nline 3\n"), 0o644)
		writeTestFile(t, filepath.Join(wt.Path, "hello.txt"), []byte("line 1\nline 2 wt changed\nline 3\n"), 0o644)
		writeTestFile(t, filepath.Join(wt.Path, "extra.txt"), []byte("must not land\n"), 0o644)

		res, err := Land(repo, wt.Path, false)
		if err == nil {
			t.Fatal("expected error for conflicting tracked edit")
		}
		if !strings.Contains(err.Error(), "patch failed") && !strings.Contains(err.Error(), "does not apply") {
			t.Fatalf("expected git stderr in error, got: %v", err)
		}
		if res.AppliedTracked {
			t.Fatal("AppliedTracked must be false when apply --check fails")
		}
		if _, statErr := os.Stat(filepath.Join(repo, "extra.txt")); !os.IsNotExist(statErr) {
			t.Fatalf("extra.txt must not be copied when tracked patch fails, statErr=%v", statErr)
		}
	})

	t.Run("symlink escape rejected", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlink creation requires elevated privileges on Windows")
		}
		repo := initTempRepo(t)
		wtBase := filepath.Join(t.TempDir(), "worktrees")
		wt, err := Create(repo, wtBase, "worker-symlink", "")
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		t.Cleanup(func() { _ = Remove(repo, wt.Path, true) })

		outside := filepath.Join(t.TempDir(), "secret.txt")
		writeTestFile(t, outside, []byte("outside secret\n"), 0o644)
		relEscape, err := filepath.Rel(wt.Path, outside)
		if err != nil {
			t.Fatalf("filepath.Rel: %v", err)
		}
		if err := os.Symlink(relEscape, filepath.Join(wt.Path, "escape.txt")); err != nil {
			t.Fatalf("symlink: %v", err)
		}

		if _, err := Land(repo, wt.Path, true); err == nil {
			t.Fatal("expected symlink escape to be rejected")
		}
		if _, err := Land(repo, wt.Path, false); err == nil {
			t.Fatal("expected symlink escape to be rejected on apply")
		}
	})
}

func TestRemoveDirtyAndForce(t *testing.T) {
	repo := initTempRepo(t)
	wtBase := filepath.Join(t.TempDir(), "worktrees")

	// Dirty tracked worktree.
	wt1, err := Create(repo, wtBase, "worker-dirty-tracked", "")
	if err != nil {
		t.Fatalf("Create wt1: %v", err)
	}
	writeTestFile(t, filepath.Join(wt1.Path, "hello.txt"), []byte("dirty\n"), 0o644)

	if err := Remove(repo, wt1.Path, false); err == nil {
		t.Fatal("expected Remove(force=false) to refuse dirty tracked worktree")
	}
	if _, err := os.Stat(wt1.Path); err != nil {
		t.Fatalf("worktree should still exist after refused Remove: %v", err)
	}
	if err := Remove(repo, wt1.Path, true); err != nil {
		t.Fatalf("expected Remove(force=true) to succeed on dirty tracked worktree: %v", err)
	}
	if _, err := os.Stat(wt1.Path); !os.IsNotExist(err) {
		t.Fatalf("expected wt1 removed, stat err=%v", err)
	}

	// Dirty untracked worktree.
	wt2, err := Create(repo, wtBase, "worker-dirty-untracked", "")
	if err != nil {
		t.Fatalf("Create wt2: %v", err)
	}
	writeTestFile(t, filepath.Join(wt2.Path, "scratch.txt"), []byte("untracked\n"), 0o644)
	if err := Remove(repo, wt2.Path, false); err == nil {
		t.Fatal("expected Remove(force=false) to refuse worktree with untracked file")
	}
	if err := Remove(repo, wt2.Path, true); err != nil {
		t.Fatalf("expected Remove(force=true) to succeed on untracked worktree: %v", err)
	}

	// Clean worktree removes cleanly with force=false.
	wt3, err := Create(repo, wtBase, "worker-clean", "")
	if err != nil {
		t.Fatalf("Create wt3: %v", err)
	}
	if err := Remove(repo, wt3.Path, false); err != nil {
		t.Fatalf("expected Remove(force=false) to succeed on clean worktree: %v", err)
	}
	if _, err := os.Stat(wt3.Path); !os.IsNotExist(err) {
		t.Fatalf("expected wt3 removed, stat err=%v", err)
	}
}

func TestBuildReviewDiffAndTruncation(t *testing.T) {
	repo := initTempRepo(t)

	// Staged tracked change.
	writeTestFile(t, filepath.Join(repo, "hello.txt"), []byte("line 1\nline 2 staged\nline 3\n"), 0o644)
	runTestGit(t, repo, "add", "hello.txt")

	// Unstaged tracked change.
	writeTestFile(t, filepath.Join(repo, "dir with spaces", "note file.txt"), []byte("unstaged note change\n"), 0o644)

	// Untracked text and binary files.
	writeTestFile(t, filepath.Join(repo, "added.txt"), []byte("hello from untracked text\n"), 0o644)
	binData := []byte{0x89, 0x50, 0x4e, 0x47, 0x00, 0x0d, 0x0a, 0x1a, 0x0a}
	writeTestFile(t, filepath.Join(repo, "image.bin"), binData, 0o644)

	bundle, err := BuildReviewDiff(repo, 0)
	if err != nil {
		t.Fatalf("BuildReviewDiff: %v", err)
	}
	if bundle.Truncated {
		t.Fatal("expected Truncated = false for small diff with default limit")
	}
	text := string(bundle.Content)
	for _, want := range []string{
		"=== STATUS (git status --short) ===",
		"M  hello.txt",
		" M \"dir with spaces/note file.txt\"",
		"line 2 staged",
		"unstaged note change",
		"--- untracked/added.txt",
		"hello from untracked text",
		"--- untracked/image.bin (binary file, 9 bytes, skipped) ---",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("review bundle missing %q\nfull output:\n%s", want, text)
		}
	}
	if bytes.Contains(bundle.Content, binData) {
		t.Error("binary untracked file raw bytes must not be embedded")
	}
	if !slices.Contains(bundle.TrackedFiles, "hello.txt") || !slices.Contains(bundle.TrackedFiles, "dir with spaces/note file.txt") {
		t.Errorf("unexpected TrackedFiles: %v", bundle.TrackedFiles)
	}
	if !slices.Contains(bundle.UntrackedFiles, "added.txt") || !slices.Contains(bundle.UntrackedFiles, "image.bin") {
		t.Errorf("unexpected UntrackedFiles: %v", bundle.UntrackedFiles)
	}

	// Verify truncation when maxBytes is exceeded.
	writeTestFile(t, filepath.Join(repo, "big.txt"), bytes.Repeat([]byte("0123456789abcdef\n"), 200), 0o644)
	const limit = 256
	trunc, err := BuildReviewDiff(repo, limit)
	if err != nil {
		t.Fatalf("BuildReviewDiff(truncated): %v", err)
	}
	if !trunc.Truncated {
		t.Fatal("expected Truncated = true when exceeding maxBytes")
	}
	if len(trunc.Content) > limit {
		t.Fatalf("truncated content length = %d, exceeds maxBytes %d", len(trunc.Content), limit)
	}
	if !strings.Contains(string(trunc.Content), "TRUNCATED") {
		t.Fatalf("expected explicit truncation notice in content, got:\n%s", string(trunc.Content))
	}

	// Verify symlink untracked file is skipped without leaking outside content.
	if runtime.GOOS != "windows" {
		outside := filepath.Join(t.TempDir(), "outside.txt")
		writeTestFile(t, outside, []byte("TOP SECRET OUTSIDE\n"), 0o644)
		if err := os.Symlink(outside, filepath.Join(repo, "link.txt")); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		symBundle, err := BuildReviewDiff(repo, 0)
		if err != nil {
			t.Fatalf("BuildReviewDiff(symlink): %v", err)
		}
		if strings.Contains(string(symBundle.Content), "TOP SECRET OUTSIDE") {
			t.Fatal("review bundle leaked target of untracked symlink")
		}
		if !strings.Contains(string(symBundle.Content), "symlink ->") {
			t.Fatalf("expected symlink skip note, got:\n%s", string(symBundle.Content))
		}
	}
}
