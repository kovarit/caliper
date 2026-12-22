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

// Status summarizes the working tree state of a Git checkout or worktree.
// All paths in Tracked, Untracked, and Deleted are repo-relative with forward slashes.
type Status struct {
	Short     string
	Tracked   []string
	Untracked []string
	Deleted   []string
	Clean     bool
}

// CreateResult describes a newly created detached Git worktree.
type CreateResult struct {
	Path              string
	BaseRef           string
	BaseSHA           string
	MainCheckoutDirty bool
}

// LandResult describes the outcome of checking or applying worktree changes back to the main checkout.
// Paths in CopiedUntracked and Conflicts are repo-relative with forward slashes.
type LandResult struct {
	DryRun          bool
	PatchBytes      int
	AppliedTracked  bool
	CopiedUntracked []string
	Conflicts       []string
}

// RepoRoot returns the normalized top-level directory of the Git repository containing dir.
func RepoRoot(dir string) (string, error) {
	if dir == "" {
		dir = "."
	}
	out, err := runGit(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	root := strings.TrimRight(string(out), "\r\n")
	if root == "" {
		return "", fmt.Errorf("git rev-parse --show-toplevel returned empty path for %q", dir)
	}
	return filepath.Clean(filepath.FromSlash(root)), nil
}

// HeadSHA returns the full commit SHA of HEAD in dir.
func HeadSHA(dir string) (string, error) {
	if dir == "" {
		dir = "."
	}
	out, err := runGit(dir, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	sha := strings.TrimSpace(string(out))
	if sha == "" {
		return "", fmt.Errorf("git rev-parse HEAD returned empty SHA for %q", dir)
	}
	return sha, nil
}

// IsDirty reports whether dir has any tracked or untracked changes according to git status --porcelain.
func IsDirty(dir string) (bool, error) {
	if dir == "" {
		dir = "."
	}
	out, err := runGit(dir, "status", "--porcelain")
	if err != nil {
		return false, err
	}
	return len(strings.TrimRight(string(out), "\r\n")) > 0, nil
}

// Inspect returns a structured working tree status for wtPath.
// It uses NUL-delimited porcelain output (-z -uall) so paths with spaces, quotes,
// non-ASCII characters, renames, and nested untracked files are parsed safely.
func Inspect(wtPath string) (Status, error) {
	if wtPath == "" {
		wtPath = "."
	}
	shortOut, err := runGit(wtPath, "status", "--short")
	if err != nil {
		return Status{}, err
	}
	porcelainOut, err := runGit(wtPath, "status", "--porcelain=v1", "-z", "-uall")
	if err != nil {
		return Status{}, err
	}

	st := Status{
		Short: strings.TrimRight(string(shortOut), "\r\n"),
	}
	otherDirty := false

	tokens := bytes.Split(porcelainOut, []byte{0})
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if len(tok) == 0 {
			continue
		}
		if len(tok) < 4 || tok[2] != ' ' {
			otherDirty = true
			continue
		}
		x := tok[0]
		y := tok[1]
		p := string(tok[3:])

		switch {
		case x == '?' && y == '?':
			st.Untracked = append(st.Untracked, p)
		case x == '!' && y == '!':
			continue
		case x == 'R' || x == 'C' || y == 'R' || y == 'C':
			st.Tracked = append(st.Tracked, p)
			if i+1 < len(tokens) {
				orig := string(tokens[i+1])
				i++
				if (x == 'R' || y == 'R') && orig != "" {
					st.Deleted = append(st.Deleted, orig)
				}
			}
			if x == 'D' || y == 'D' {
				st.Deleted = append(st.Deleted, p)
			}
		default:
			st.Tracked = append(st.Tracked, p)
			if x == 'D' || y == 'D' {
				st.Deleted = append(st.Deleted, p)
			}
		}
	}

	st.Clean = !otherDirty && len(st.Tracked) == 0 && len(st.Untracked) == 0 && len(st.Deleted) == 0
	return st, nil
}

// Create creates a detached Git worktree at filepath.Join(baseDir, name) starting from baseRef.
// If baseRef is empty, it defaults to "HEAD". It records whether repoRoot had uncommitted edits
// so callers know HEAD omitted them.
func Create(repoRoot, baseDir, name, baseRef string) (CreateResult, error) {
	if strings.TrimSpace(repoRoot) == "" {
		return CreateResult{}, errors.New("repoRoot must not be empty")
	}
	if strings.TrimSpace(baseDir) == "" {
		return CreateResult{}, errors.New("baseDir must not be empty")
	}
	if err := validateWorktreeName(name); err != nil {
		return CreateResult{}, err
	}

	baseRef = strings.TrimSpace(baseRef)
	if baseRef == "" {
		baseRef = "HEAD"
	}
	if strings.HasPrefix(baseRef, "-") {
		return CreateResult{}, fmt.Errorf("invalid baseRef %q: must not start with '-'", baseRef)
	}

	absRepo, err := filepath.Abs(repoRoot)
	if err != nil {
		return CreateResult{}, fmt.Errorf("resolve repoRoot: %w", err)
	}
	absBaseDir, err := filepath.Abs(baseDir)
	if err != nil {
		return CreateResult{}, fmt.Errorf("resolve baseDir: %w", err)
	}
	wtPath := filepath.Join(absBaseDir, name)
	if filepath.Dir(wtPath) != absBaseDir {
		return CreateResult{}, fmt.Errorf("invalid worktree name %q: escapes baseDir", name)
	}

	dirty, err := IsDirty(absRepo)
	if err != nil {
		return CreateResult{}, fmt.Errorf("check main checkout status: %w", err)
	}

	shaOut, err := runGit(absRepo, "rev-parse", "--verify", baseRef+"^{commit}")
	if err != nil {
		return CreateResult{}, fmt.Errorf("resolve baseRef %q: %w", baseRef, err)
	}
	baseSHA := strings.TrimSpace(string(shaOut))

	if err := os.MkdirAll(absBaseDir, 0o755); err != nil {
		return CreateResult{}, fmt.Errorf("create worktree baseDir %q: %w", absBaseDir, err)
	}

	if _, err := runGit(absRepo, "worktree", "add", "--detach", wtPath, baseRef); err != nil {
		return CreateResult{}, fmt.Errorf("add worktree %q: %w", wtPath, err)
	}

	return CreateResult{
		Path:              wtPath,
		BaseRef:           baseRef,
		BaseSHA:           baseSHA,
		MainCheckoutDirty: dirty,
	}, nil
}

type plannedCopy struct {
	rel       string
	src       string
	dst       string
	isSymlink bool
	linkDest  string
	mode      os.FileMode
}

// Land verifies and optionally applies tracked diffs (including binary patches) and new untracked
// files from wtPath into repoRoot. It refuses symlink escapes and destination conflicts without
// performing partial overwrites.
func Land(repoRoot, wtPath string, dryRun bool) (LandResult, error) {
	if strings.TrimSpace(repoRoot) == "" {
		return LandResult{}, errors.New("repoRoot must not be empty")
	}
	if strings.TrimSpace(wtPath) == "" {
		return LandResult{}, errors.New("wtPath must not be empty")
	}

	absRepo, err := filepath.Abs(repoRoot)
	if err != nil {
		return LandResult{}, fmt.Errorf("resolve repoRoot: %w", err)
	}
	absWT, err := filepath.Abs(wtPath)
	if err != nil {
		return LandResult{}, fmt.Errorf("resolve wtPath: %w", err)
	}
	repoReal, err := filepath.EvalSymlinks(absRepo)
	if err != nil {
		return LandResult{}, fmt.Errorf("eval repoRoot symlinks: %w", err)
	}
	wtReal, err := filepath.EvalSymlinks(absWT)
	if err != nil {
		return LandResult{}, fmt.Errorf("eval wtPath symlinks: %w", err)
	}

	status, err := Inspect(absWT)
	if err != nil {
		return LandResult{}, fmt.Errorf("inspect worktree: %w", err)
	}

	patch, err := diffBinaryHEAD(absWT)
	if err != nil {
		return LandResult{}, fmt.Errorf("diff worktree HEAD: %w", err)
	}

	res := LandResult{
		DryRun:     dryRun,
		PatchBytes: len(patch),
	}

	var copies []plannedCopy
	for _, rel := range status.Untracked {
		if err := validateRelPath(rel); err != nil {
			return res, fmt.Errorf("invalid untracked path %q: %w", rel, err)
		}

		src := filepath.Join(absWT, filepath.FromSlash(rel))
		dst := filepath.Join(absRepo, filepath.FromSlash(rel))

		if err := ensureAncestorsWithin(wtReal, src); err != nil {
			return res, fmt.Errorf("untracked source %q rejected: %w", rel, err)
		}
		if err := ensureAncestorsWithin(repoReal, dst); err != nil {
			return res, fmt.Errorf("untracked destination %q rejected: %w", rel, err)
		}

		srcInfo, err := os.Lstat(src)
		if err != nil {
			return res, fmt.Errorf("stat untracked file %q: %w", rel, err)
		}

		var item plannedCopy
		item.rel = rel
		item.src = src
		item.dst = dst

		switch {
		case srcInfo.Mode()&os.ModeSymlink != 0:
			linkDest, err := validateContainedSymlink(wtReal, src)
			if err != nil {
				return res, fmt.Errorf("untracked symlink %q rejected: %w", rel, err)
			}
			item.isSymlink = true
			item.linkDest = linkDest
		case srcInfo.IsDir():
			return res, fmt.Errorf("untracked path %q is a directory (possible nested repository); refusing to copy", rel)
		case !srcInfo.Mode().IsRegular():
			return res, fmt.Errorf("untracked path %q is not a regular file (mode %s)", rel, srcInfo.Mode())
		default:
			if srcInfo.Mode().Perm()&0o111 != 0 {
				item.mode = 0o755
			} else {
				item.mode = 0o644
			}
		}

		dstInfo, err := os.Lstat(dst)
		if err == nil {
			same, cmpErr := sameTarget(item, dstInfo)
			if cmpErr != nil {
				return res, fmt.Errorf("compare destination %q: %w", rel, cmpErr)
			}
			if !same {
				res.Conflicts = append(res.Conflicts, rel)
			}
			// Identical destination already exists; no copy needed.
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return res, fmt.Errorf("stat destination %q: %w", rel, err)
		}

		copies = append(copies, item)
	}

	var patchPath string
	var applyCheckErr error
	if len(patch) > 0 {
		tmpPatch, err := os.CreateTemp("", "caliper-patch-*.patch")
		if err != nil {
			return res, fmt.Errorf("create temp patch file: %w", err)
		}
		patchPath = tmpPatch.Name()
		defer os.Remove(patchPath)

		if _, err := tmpPatch.Write(patch); err != nil {
			tmpPatch.Close()
			return res, fmt.Errorf("write temp patch file: %w", err)
		}
		if err := tmpPatch.Close(); err != nil {
			return res, fmt.Errorf("close temp patch file: %w", err)
		}

		if _, err := runGit(absRepo, "apply", "--check", patchPath); err != nil {
			applyCheckErr = err
		}
	}

	if len(res.Conflicts) > 0 && applyCheckErr != nil {
		return res, fmt.Errorf("land conflicts on untracked file(s) [%s] and git apply --check failed: %w", strings.Join(res.Conflicts, ", "), applyCheckErr)
	}
	if len(res.Conflicts) > 0 {
		return res, fmt.Errorf("land conflicts on untracked file(s): %s", strings.Join(res.Conflicts, ", "))
	}
	if applyCheckErr != nil {
		return res, fmt.Errorf("git apply --check failed: %w", applyCheckErr)
	}

	if dryRun {
		return res, nil
	}

	if len(patch) > 0 {
		if _, err := runGit(absRepo, "apply", patchPath); err != nil {
			return res, fmt.Errorf("git apply failed: %w", err)
		}
		res.AppliedTracked = true
	}

	for _, item := range copies {
		if err := os.MkdirAll(filepath.Dir(item.dst), 0o755); err != nil {
			return res, fmt.Errorf("create parent dir for %q: %w", item.rel, err)
		}
		if item.isSymlink {
			if err := os.Symlink(item.linkDest, item.dst); err != nil {
				return res, fmt.Errorf("create symlink %q: %w", item.rel, err)
			}
		} else {
			if err := copyFileAtomic(item.src, item.dst, item.mode); err != nil {
				return res, fmt.Errorf("copy untracked file %q: %w", item.rel, err)
			}
		}
		res.CopiedUntracked = append(res.CopiedUntracked, item.rel)
	}

	return res, nil
}

// Remove deletes a Git worktree at wtPath. When force is false, it refuses to remove a dirty worktree.
func Remove(repoRoot, wtPath string, force bool) error {
	if strings.TrimSpace(repoRoot) == "" {
		return errors.New("repoRoot must not be empty")
	}
	if strings.TrimSpace(wtPath) == "" {
		return errors.New("wtPath must not be empty")
	}

	absRepo, err := filepath.Abs(repoRoot)
	if err != nil {
		return fmt.Errorf("resolve repoRoot: %w", err)
	}
	absWT, err := filepath.Abs(wtPath)
	if err != nil {
		return fmt.Errorf("resolve wtPath: %w", err)
	}

	if !force {
		if _, statErr := os.Stat(absWT); statErr == nil {
			st, err := Inspect(absWT)
			if err != nil {
				return fmt.Errorf("inspect worktree before removal: %w", err)
			}
			if !st.Clean {
				return fmt.Errorf(
					"refusing to remove dirty worktree %q (%d tracked, %d untracked, %d deleted); pass force=true to override",
					absWT, len(st.Tracked), len(st.Untracked), len(st.Deleted),
				)
			}
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return fmt.Errorf("stat worktree %q: %w", absWT, statErr)
		}
	}

	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	args = append(args, absWT)

	if _, err := runGit(absRepo, args...); err != nil {
		return fmt.Errorf("remove worktree %q: %w", absWT, err)
	}
	return nil
}

func diffBinaryHEAD(dir string) ([]byte, error) {
	return runGit(dir, "diff", "--binary", "--no-ext-diff", "--no-color", "--src-prefix=a/", "--dst-prefix=b/", "HEAD")
}

func runGit(dir string, args ...string) ([]byte, error) {
	fullArgs := append([]string{"-C", dir}, args...)
	cmd := exec.Command("git", fullArgs...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return nil, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, msg)
		}
		return nil, fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return stdout.Bytes(), nil
}

func validateWorktreeName(name string) error {
	if name == "" || strings.TrimSpace(name) == "" {
		return errors.New("worktree name must not be empty")
	}
	if name == "." || name == ".." {
		return fmt.Errorf("invalid worktree name %q", name)
	}
	if strings.TrimSpace(name) != name {
		return fmt.Errorf("invalid worktree name %q: must not have leading or trailing whitespace", name)
	}
	for _, r := range name {
		if r == '/' || r == '\\' || r == ':' || r == 0 || r < 0x20 || r == 0x7f {
			return fmt.Errorf("invalid worktree name %q: contains forbidden character", name)
		}
	}
	return nil
}

func validateRelPath(rel string) error {
	if rel == "" || rel == "." || rel == ".." {
		return errors.New("path must be a non-empty relative path")
	}
	if strings.HasPrefix(rel, "/") || strings.ContainsAny(rel, "\\\x00") {
		return errors.New("path must use relative forward slashes without backslashes or NUL")
	}
	if len(rel) >= 2 && rel[1] == ':' && ((rel[0] >= 'a' && rel[0] <= 'z') || (rel[0] >= 'A' && rel[0] <= 'Z')) {
		return errors.New("path must not contain a drive prefix")
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("path contains invalid segment %q", seg)
		}
	}
	return nil
}

func ensureAncestorsWithin(rootReal, targetPath string) error {
	dir := filepath.Dir(targetPath)
	for {
		if _, err := os.Lstat(dir); err == nil {
			resolved, err := filepath.EvalSymlinks(dir)
			if err != nil {
				return fmt.Errorf("resolve ancestor %q: %w", dir, err)
			}
			if !isWithinDir(rootReal, resolved) {
				return fmt.Errorf("ancestor %q resolves outside root %q", dir, rootReal)
			}
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("stat ancestor %q: %w", dir, err)
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			return fmt.Errorf("no existing ancestor found for %q", targetPath)
		}
		dir = parent
	}
}

func validateContainedSymlink(wtReal, src string) (string, error) {
	target, err := os.Readlink(src)
	if err != nil {
		return "", fmt.Errorf("readlink: %w", err)
	}
	if filepath.IsAbs(target) {
		return "", fmt.Errorf("absolute symlink target %q is not allowed", target)
	}

	resolved, evalErr := filepath.EvalSymlinks(src)
	if evalErr == nil {
		if !isStrictlyWithinDir(wtReal, resolved) {
			return "", fmt.Errorf("symlink target %q escapes worktree %q", target, wtReal)
		}
		return target, nil
	}

	if !errors.Is(evalErr, os.ErrNotExist) {
		return "", fmt.Errorf("resolve symlink: %w", evalErr)
	}

	// Dangling relative symlink: ensure lexical target still stays inside wtReal.
	parentReal, err := filepath.EvalSymlinks(filepath.Dir(src))
	if err != nil {
		return "", fmt.Errorf("resolve symlink parent: %w", err)
	}
	candidate := filepath.Clean(filepath.Join(parentReal, target))
	if !isStrictlyWithinDir(wtReal, candidate) {
		return "", fmt.Errorf("dangling symlink target %q escapes worktree %q", target, wtReal)
	}
	return target, nil
}

func isWithinDir(baseReal, target string) bool {
	rel, err := filepath.Rel(baseReal, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func isStrictlyWithinDir(baseReal, target string) bool {
	rel, err := filepath.Rel(baseReal, target)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func sameTarget(item plannedCopy, dstInfo os.FileInfo) (bool, error) {
	if item.isSymlink {
		if dstInfo.Mode()&os.ModeSymlink == 0 {
			return false, nil
		}
		dstLink, err := os.Readlink(item.dst)
		if err != nil {
			return false, err
		}
		return dstLink == item.linkDest, nil
	}

	if !dstInfo.Mode().IsRegular() {
		return false, nil
	}
	srcInfo, err := os.Stat(item.src)
	if err != nil {
		return false, err
	}
	if srcInfo.Size() != dstInfo.Size() {
		return false, nil
	}
	return filesEqual(item.src, item.dst)
}

func filesEqual(a, b string) (bool, error) {
	fa, err := os.Open(a)
	if err != nil {
		return false, err
	}
	defer fa.Close()

	fb, err := os.Open(b)
	if err != nil {
		return false, err
	}
	defer fb.Close()

	const chunkSize = 32 * 1024
	bufA := make([]byte, chunkSize)
	bufB := make([]byte, chunkSize)
	for {
		na, errA := io.ReadFull(fa, bufA)
		nb, errB := io.ReadFull(fb, bufB)
		if errA != nil && !errors.Is(errA, io.EOF) && !errors.Is(errA, io.ErrUnexpectedEOF) {
			return false, errA
		}
		if errB != nil && !errors.Is(errB, io.EOF) && !errors.Is(errB, io.ErrUnexpectedEOF) {
			return false, errB
		}
		if na != nb || !bytes.Equal(bufA[:na], bufB[:nb]) {
			return false, nil
		}
		if (errors.Is(errA, io.EOF) || errors.Is(errA, io.ErrUnexpectedEOF)) &&
			(errors.Is(errB, io.EOF) || errors.Is(errB, io.ErrUnexpectedEOF)) {
			return true, nil
		}
	}
}

func copyFileAtomic(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp, err := os.CreateTemp(filepath.Dir(dst), ".caliper-copy-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			os.Remove(tmpPath)
		}
	}()

	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}
