package worktree

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// DefaultMaxReviewDiffBytes is the default byte budget for BuildReviewDiff,
// chosen safely below the 8 MiB hc put limit.
const DefaultMaxReviewDiffBytes = 512 * 1024

// ReviewBundle contains a bounded read-only diff bundle suitable for cross-model review.
type ReviewBundle struct {
	Content        []byte
	Truncated      bool
	TrackedFiles   []string
	UntrackedFiles []string
}

// BuildReviewDiff builds a bounded review bundle containing the git status --short manifest,
// git diff --binary HEAD (staged + unstaged), and untracked text file contents (skipping binary
// untracked files with a size note). If maxBytes <= 0, DefaultMaxReviewDiffBytes is used.
func BuildReviewDiff(repoRoot string, maxBytes int) (ReviewBundle, error) {
	if strings.TrimSpace(repoRoot) == "" {
		repoRoot = "."
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxReviewDiffBytes
	}

	absRepo, err := filepath.Abs(repoRoot)
	if err != nil {
		return ReviewBundle{}, fmt.Errorf("resolve repoRoot: %w", err)
	}
	repoReal, err := filepath.EvalSymlinks(absRepo)
	if err != nil {
		return ReviewBundle{}, fmt.Errorf("eval repoRoot symlinks: %w", err)
	}

	status, err := Inspect(absRepo)
	if err != nil {
		return ReviewBundle{}, fmt.Errorf("inspect repo: %w", err)
	}

	bundle := ReviewBundle{
		TrackedFiles:   append([]string(nil), status.Tracked...),
		UntrackedFiles: append([]string(nil), status.Untracked...),
	}

	notice := []byte(fmt.Sprintf("\n\n... [TRUNCATED: review bundle exceeded %d bytes] ...\n", maxBytes))
	bw := &boundedWriter{
		max:    maxBytes,
		notice: notice,
	}

	bw.writeString("=== STATUS (git status --short) ===\n")
	if status.Short == "" {
		bw.writeString("(clean)\n")
	} else {
		bw.writeString(status.Short)
		if !strings.HasSuffix(status.Short, "\n") {
			bw.writeString("\n")
		}
	}

	bw.writeString("\n=== TRACKED DIFF (git diff --binary HEAD) ===\n")
	if !bw.truncated {
		hasDiffBytes, err := streamDiffBinaryHEAD(absRepo, bw)
		if err != nil {
			return ReviewBundle{}, fmt.Errorf("diff HEAD: %w", err)
		}
		if !hasDiffBytes {
			bw.writeString("(none)\n")
		} else if !bw.truncated && !bw.endsWithNewline() {
			bw.writeString("\n")
		}
	}

	if !bw.truncated {
		bw.writeString("\n=== UNTRACKED FILES ===\n")
		if len(status.Untracked) == 0 {
			bw.writeString("(none)\n")
		} else {
			for _, rel := range status.Untracked {
				if bw.truncated {
					break
				}
				writeUntrackedEntry(absRepo, repoReal, rel, bw)
			}
		}
	}

	bundle.Content = bw.bytes()
	bundle.Truncated = bw.truncated
	return bundle, nil
}

func streamDiffBinaryHEAD(dir string, bw *boundedWriter) (bool, error) {
	before := bw.totalWritten
	cmd := exec.Command(
		"git", "-C", dir, "diff",
		"--binary", "--no-ext-diff", "--no-color",
		"--src-prefix=a/", "--dst-prefix=b/",
		"HEAD",
	)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	cmd.Stdout = bw
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return false, fmt.Errorf("git diff --binary HEAD: %w: %s", err, msg)
		}
		return false, fmt.Errorf("git diff --binary HEAD: %w", err)
	}
	return bw.totalWritten > before, nil
}

func writeUntrackedEntry(absRepo, repoReal, rel string, bw *boundedWriter) {
	if err := validateRelPath(rel); err != nil {
		bw.writeString(fmt.Sprintf("--- untracked/%s (invalid path, skipped: %v) ---\n", rel, err))
		return
	}

	fullPath := filepath.Join(absRepo, filepath.FromSlash(rel))
	if err := ensureAncestorsWithin(repoReal, fullPath); err != nil {
		bw.writeString(fmt.Sprintf("--- untracked/%s (outside repo root, skipped) ---\n", rel))
		return
	}

	info, err := os.Lstat(fullPath)
	if err != nil {
		bw.writeString(fmt.Sprintf("--- untracked/%s (unreadable, skipped: %v) ---\n", rel, err))
		return
	}

	switch {
	case info.Mode()&os.ModeSymlink != 0:
		target, readErr := os.Readlink(fullPath)
		if readErr != nil {
			bw.writeString(fmt.Sprintf("--- untracked/%s (symlink, skipped) ---\n", rel))
			return
		}
		bw.writeString(fmt.Sprintf("--- untracked/%s (symlink -> %s, skipped) ---\n", rel, target))
	case info.IsDir():
		bw.writeString(fmt.Sprintf("--- untracked/%s (directory, skipped) ---\n", rel))
	case !info.Mode().IsRegular():
		bw.writeString(fmt.Sprintf("--- untracked/%s (non-regular file, skipped) ---\n", rel))
	default:
		f, err := os.Open(fullPath)
		if err != nil {
			bw.writeString(fmt.Sprintf("--- untracked/%s (open error, skipped: %v) ---\n", rel, err))
			return
		}
		defer f.Close()

		const sniffSize = 8000
		sniff := make([]byte, sniffSize)
		n, readErr := io.ReadFull(f, sniff)
		if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
			bw.writeString(fmt.Sprintf("--- untracked/%s (read error, skipped: %v) ---\n", rel, readErr))
			return
		}
		sample := sniff[:n]
		if bytes.IndexByte(sample, 0) >= 0 {
			bw.writeString(fmt.Sprintf("--- untracked/%s (binary file, %d bytes, skipped) ---\n", rel, info.Size()))
			return
		}

		bw.writeString(fmt.Sprintf("--- untracked/%s (%d bytes) ---\n", rel, info.Size()))
		if len(sample) > 0 {
			_, _ = bw.Write(sample)
		}
		if !bw.truncated && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
			_, _ = io.Copy(bw, f)
		}
		if !bw.truncated && !bw.endsWithNewline() {
			bw.writeString("\n")
		}
	}
}

type boundedWriter struct {
	buf          []byte
	max          int
	notice       []byte
	truncated    bool
	totalWritten int64
}

// Write retains up to max bytes and silently discards excess while marking truncated=true,
// allowing upstream commands like git diff to exit cleanly without SIGPIPE or excessive buffering.
func (w *boundedWriter) Write(p []byte) (int, error) {
	w.totalWritten += int64(len(p))
	if len(p) == 0 {
		return 0, nil
	}
	if w.truncated {
		return len(p), nil
	}
	remaining := w.max - len(w.buf)
	if len(p) <= remaining {
		w.buf = append(w.buf, p...)
		return len(p), nil
	}
	if remaining > 0 {
		w.buf = append(w.buf, p[:remaining]...)
	}
	w.truncated = true
	return len(p), nil
}

func (w *boundedWriter) writeString(s string) {
	_, _ = w.Write([]byte(s))
}

func (w *boundedWriter) endsWithNewline() bool {
	return len(w.buf) == 0 || w.buf[len(w.buf)-1] == '\n'
}

func (w *boundedWriter) bytes() []byte {
	if !w.truncated {
		out := make([]byte, len(w.buf))
		copy(out, w.buf)
		return out
	}
	if w.max <= len(w.notice) {
		out := make([]byte, w.max)
		copy(out, w.notice[:w.max])
		return out
	}
	keep := w.max - len(w.notice)
	if keep > len(w.buf) {
		keep = len(w.buf)
	}
	out := make([]byte, keep+len(w.notice))
	copy(out, w.buf[:keep])
	copy(out[keep:], w.notice)
	return out
}
