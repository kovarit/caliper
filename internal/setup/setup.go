// Package setup manages idempotent installation, health checks (doctor), and
// clean uninstallation of Caliper v3 skills, MCP entries, and the Herdr App mod.
package setup

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/kovarit/caliper"
	"github.com/kovarit/caliper/internal/adapter"
	"github.com/kovarit/caliper/internal/hc"
)

const (
	// ModManifestFile records SHA-256 checksums of Caliper-managed mod files.
	ModManifestFile = ".caliper-mod.sha256"
	// SetupStateFile records Caliper setup state under ConfigDir.
	SetupStateFile = "setup-state.json"
	// SetupSchemaVersion is the schema version of setup-state.json.
	SetupSchemaVersion = 1
)

// SetupOptions configures RunSetup and RunDoctor.
type SetupOptions struct {
	HomeDir     string
	ConfigDir   string
	AppModDir   string
	BinaryPath  string
	Yes         bool
	Reconfigure bool
	Uninstall   bool
	DryRun      bool
	Registry    *adapter.Registry
	HCDialer    func(ctx context.Context, session string) (hc.Client, error)
	HCSession   string
	Out         io.Writer
}

// SetupState is persisted at <ConfigDir>/setup-state.json.
type SetupState struct {
	SchemaVersion      int               `json:"schema_version"`
	CaliperVersion     string            `json:"caliper_version"`
	BinaryPath         string            `json:"binary_path"`
	AppModDir          string            `json:"app_mod_dir"`
	ConfiguredAdapters []string          `json:"configured_adapters"`
	SkillDirs          []string          `json:"skill_dirs"`
	InitSkillHashes    map[string]string `json:"init_skill_hashes,omitempty"`
	SkillHashes        map[string]string `json:"skill_hashes,omitempty"`
	UpdatedAt          string            `json:"updated_at"`
}

// SetupResult summarizes actions taken by RunSetup.
type SetupResult struct {
	Action             string                 `json:"action"` // "install" | "uninstall"
	DryRun             bool                   `json:"dry_run,omitempty"`
	ConfigDir          string                 `json:"config_dir"`
	AppModDir          string                 `json:"app_mod_dir"`
	StatePath          string                 `json:"state_path"`
	HCAvailable        bool                   `json:"hc_available"`
	HCVersion          string                 `json:"hc_version,omitempty"`
	DetectedAdapters   []adapter.DetectResult `json:"detected_adapters,omitempty"`
	ConfiguredAdapters []string               `json:"configured_adapters,omitempty"`
	InstalledModFiles  []string               `json:"installed_mod_files,omitempty"`
	RemovedModFiles    []string               `json:"removed_mod_files,omitempty"`
	PreservedFiles     []string               `json:"preserved_files,omitempty"`
	Warnings           []string               `json:"warnings,omitempty"`
	Notes              []string               `json:"notes,omitempty"`
}

type resolvedPaths struct {
	home       string
	configDir  string
	appModDir  string
	binaryPath string
	statePath  string
	hcSession  string
}

func resolveSetupPaths(opts SetupOptions) (resolvedPaths, error) {
	home := strings.TrimSpace(opts.HomeDir)
	if home == "" {
		var err error
		home, err = os.UserHomeDir()
		if err != nil {
			return resolvedPaths{}, fmt.Errorf("resolve home directory: %w", err)
		}
	}
	home = filepath.Clean(home)

	configDir := strings.TrimSpace(opts.ConfigDir)
	if configDir == "" {
		if strings.TrimSpace(opts.HomeDir) == "" {
			if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
				configDir = filepath.Join(xdg, "caliper")
			}
		}
		if configDir == "" {
			configDir = filepath.Join(home, ".config", "caliper")
		}
	}
	configDir = filepath.Clean(configDir)

	appModDir := strings.TrimSpace(opts.AppModDir)
	if appModDir == "" {
		if strings.TrimSpace(opts.HomeDir) == "" {
			if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
				appModDir = filepath.Join(xdg, "herdr-app", "mods", "caliper-swarm")
			}
		}
		if appModDir == "" {
			appModDir = filepath.Join(home, ".config", "herdr-app", "mods", "caliper-swarm")
		}
	}
	appModDir = filepath.Clean(appModDir)

	binPath := strings.TrimSpace(opts.BinaryPath)
	if binPath == "" {
		if exe, err := os.Executable(); err == nil && exe != "" {
			binPath = exe
		} else {
			binPath = "caliper"
		}
	}

	sess := strings.TrimSpace(opts.HCSession)
	if sess == "" {
		sess = "default"
	}

	return resolvedPaths{
		home:       home,
		configDir:  configDir,
		appModDir:  appModDir,
		binaryPath: binPath,
		statePath:  filepath.Join(configDir, SetupStateFile),
		hcSession:  sess,
	}, nil
}

func resolveRegistry(opts SetupOptions, paths resolvedPaths) *adapter.Registry {
	if opts.Registry != nil {
		return opts.Registry
	}
	ov, _ := adapter.LoadOverrides(filepath.Join(paths.configDir, "adapters.toml"))
	return adapter.NewRegistry(ov)
}

// RunSetup installs (or cleanly uninstalls) the Herdr App mod, Caliper skills,
// and MCP entries for installed CLIs while preserving user-modified files.
func RunSetup(ctx context.Context, opts SetupOptions) (SetupResult, error) {
	paths, err := resolveSetupPaths(opts)
	if err != nil {
		return SetupResult{}, err
	}
	reg := resolveRegistry(opts, paths)

	if opts.Uninstall {
		return runUninstall(opts, paths, reg)
	}
	return runInstall(ctx, opts, paths, reg)
}

func runInstall(ctx context.Context, opts SetupOptions, paths resolvedPaths, reg *adapter.Registry) (SetupResult, error) {
	res := SetupResult{
		Action:    "install",
		DryRun:    opts.DryRun,
		ConfigDir: paths.configDir,
		AppModDir: paths.appModDir,
		StatePath: paths.statePath,
	}

	prevState, _ := loadSetupState(paths.statePath)
	v2InitHash := readV2InitSkillHash(paths.home)
	if hasV2Artifacts(paths.home) {
		res.Notes = append(res.Notes, "Detected v2 caliper assets; preserving custom templates and caliper-init/SKILL.md.")
	}

	hcStatus := probeHC(ctx, opts, paths.hcSession)
	res.HCAvailable = hcStatus.Installed
	res.HCVersion = hcStatus.Version
	if !hcStatus.Installed {
		res.Warnings = append(res.Warnings, "hc binary not found in PATH; install herdr-core to launch swarm panes.")
	}

	detected := reg.DetectAll(ctx)
	res.DetectedAdapters = detected

	installedMod, preservedMod, modWarnings, err := installHerdrMod(paths.appModDir, opts.DryRun)
	if err != nil {
		return res, err
	}
	res.InstalledModFiles = installedMod
	res.PreservedFiles = append(res.PreservedFiles, preservedMod...)
	res.Warnings = append(res.Warnings, modWarnings...)

	initSkillBytes, err := caliper.CaliperInitSkillMD()
	if err != nil {
		return res, err
	}
	initSkillStr := normalizeLF(string(initSkillBytes))
	initSkillHash := sha256Hex([]byte(initSkillStr))

	state := SetupState{
		SchemaVersion:   SetupSchemaVersion,
		CaliperVersion:  caliper.Version(),
		BinaryPath:      paths.binaryPath,
		AppModDir:       paths.appModDir,
		InitSkillHashes: cloneStringMap(prevState.InitSkillHashes),
		SkillHashes:     cloneStringMap(prevState.SkillHashes),
		UpdatedAt:       time.Now().UTC().Format(time.RFC3339Nano),
	}
	if state.InitSkillHashes == nil {
		state.InitSkillHashes = make(map[string]string)
	}
	if state.SkillHashes == nil {
		state.SkillHashes = make(map[string]string)
	}

	configuredSet := make(map[string]bool)
	skillDirSet := make(map[string]bool)
	installedSkillRoots := make(map[string]bool)

	for _, det := range detected {
		if !det.Installed {
			continue
		}
		adp, ok := reg.Get(det.ID)
		if !ok {
			continue
		}
		skillsRoot := adapterSkillsDir(paths.home, det.ID)
		caliperMD, reviewMD := skillTemplatesForDir(skillsRoot)

		// Preserve user-customized caliper-init/SKILL.md unless it matches a known managed hash.
		effectiveInit := initSkillStr
		initPath := filepath.Join(skillsRoot, "caliper-init", "SKILL.md")
		if existingBytes, readErr := os.ReadFile(initPath); readErr == nil {
			known := knownInitHashes(state.InitSkillHashes[skillsRoot], v2InitHash, initSkillHash)
			if !matchesAnyHash(existingBytes, known) {
				effectiveInit = ""
				if !containsString(res.PreservedFiles, initPath) {
					res.PreservedFiles = append(res.PreservedFiles, initPath)
					res.Warnings = append(res.Warnings, fmt.Sprintf("Preserved custom %s (does not match Caliper-managed hash).", initPath))
				}
			}
		}

		setupOpts := adapter.SetupOpts{
			HomeDir:       paths.home,
			BinaryPath:    paths.binaryPath,
			SkillMD:       caliperMD,
			ReviewSkillMD: reviewMD,
			InitSkillMD:   effectiveInit,
			DryRun:        opts.DryRun,
		}
		if err := adp.SetupMCP(ctx, setupOpts); err != nil {
			return res, fmt.Errorf("setup MCP for %s: %w", det.ID, err)
		}

		if !installedSkillRoots[skillsRoot] {
			installedSkillRoots[skillsRoot] = true
			if err := adp.SetupSkill(ctx, setupOpts); err != nil {
				return res, fmt.Errorf("setup skills for %s: %w", det.ID, err)
			}
			state.SkillHashes[filepath.Join(skillsRoot, "caliper", "SKILL.md")] = sha256Hex([]byte(caliperMD))
			state.SkillHashes[filepath.Join(skillsRoot, "caliper-review", "SKILL.md")] = sha256Hex([]byte(reviewMD))
			if effectiveInit != "" {
				state.InitSkillHashes[skillsRoot] = initSkillHash
				state.SkillHashes[initPath] = initSkillHash
			}
		}

		configuredSet[det.ID] = true
		skillDirSet[skillsRoot] = true
	}

	res.ConfiguredAdapters = sortedBoolKeys(configuredSet)
	state.ConfiguredAdapters = res.ConfiguredAdapters
	state.SkillDirs = sortedBoolKeys(skillDirSet)

	if len(res.ConfiguredAdapters) == 0 {
		res.Warnings = append(res.Warnings, "No supported CLI adapters detected in PATH; installed Herdr App mod only.")
	}

	if !opts.DryRun {
		data, err := json.MarshalIndent(state, "", "  ")
		if err != nil {
			return res, err
		}
		data = append(data, '\n')
		if err := adapter.AtomicWriteFile(paths.statePath, data, 0o600); err != nil {
			return res, fmt.Errorf("write setup state: %w", err)
		}
	}

	return res, nil
}

func runUninstall(opts SetupOptions, paths resolvedPaths, reg *adapter.Registry) (SetupResult, error) {
	res := SetupResult{
		Action:    "uninstall",
		DryRun:    opts.DryRun,
		ConfigDir: paths.configDir,
		AppModDir: paths.appModDir,
		StatePath: paths.statePath,
	}

	state, _ := loadSetupState(paths.statePath)
	v2InitHash := readV2InitSkillHash(paths.home)

	modDir := paths.appModDir
	if strings.TrimSpace(opts.AppModDir) == "" && strings.TrimSpace(state.AppModDir) != "" {
		modDir = state.AppModDir
	}
	res.AppModDir = modDir

	removedMod, preservedMod, modWarnings, err := uninstallHerdrMod(modDir, opts.DryRun)
	if err != nil {
		return res, err
	}
	res.RemovedModFiles = removedMod
	res.PreservedFiles = append(res.PreservedFiles, preservedMod...)
	res.Warnings = append(res.Warnings, modWarnings...)

	// Remove Caliper-managed MCP entries for all known adapters (without touching user servers).
	targetAdapters := make(map[string]bool)
	for _, a := range reg.All() {
		targetAdapters[a.ID()] = true
	}
	for _, id := range state.ConfiguredAdapters {
		targetAdapters[id] = true
	}
	for _, id := range sortedBoolKeys(targetAdapters) {
		if err := removeAdapterMCP(paths.home, id, opts.DryRun); err != nil {
			return res, fmt.Errorf("uninstall MCP for %s: %w", id, err)
		}
	}

	// Build candidate skill directories without creating directories that do not exist.
	skillDirs := make(map[string]bool)
	for _, d := range state.SkillDirs {
		if d != "" {
			skillDirs[filepath.Clean(d)] = true
		}
	}
	for _, a := range reg.All() {
		skillDirs[adapterSkillsDir(paths.home, a.ID())] = true
	}

	initSkillHash := ""
	if b, readErr := caliper.CaliperInitSkillMD(); readErr == nil {
		initSkillHash = sha256Hex([]byte(normalizeLF(string(b))))
	}
	codexCaliper, codexReview := skillTemplatesForDir(filepath.Join(paths.home, ".agents", "skills"))
	slashCaliper, slashReview := skillTemplatesForDir(filepath.Join(paths.home, ".claude", "skills"))

	for _, skillsRoot := range sortedBoolKeys(skillDirs) {
		info, statErr := os.Stat(skillsRoot)
		if statErr != nil || !info.IsDir() {
			continue
		}
		entries := []struct {
			name   string
			hashes map[string]bool
		}{
			{
				name: "caliper",
				hashes: knownHashSet(
					state.SkillHashes[filepath.Join(skillsRoot, "caliper", "SKILL.md")],
					sha256Hex([]byte(codexCaliper)),
					sha256Hex([]byte(slashCaliper)),
				),
			},
			{
				name: "caliper-review",
				hashes: knownHashSet(
					state.SkillHashes[filepath.Join(skillsRoot, "caliper-review", "SKILL.md")],
					sha256Hex([]byte(codexReview)),
					sha256Hex([]byte(slashReview)),
				),
			},
			{
				name: "caliper-init",
				hashes: knownHashSet(
					state.SkillHashes[filepath.Join(skillsRoot, "caliper-init", "SKILL.md")],
					state.InitSkillHashes[skillsRoot],
					v2InitHash,
					initSkillHash,
				),
			},
		}
		for _, entry := range entries {
			dir := filepath.Join(skillsRoot, entry.name)
			target := filepath.Join(dir, "SKILL.md")
			data, readErr := os.ReadFile(target)
			if readErr != nil {
				continue
			}
			if !matchesAnyHash(data, entry.hashes) {
				res.PreservedFiles = append(res.PreservedFiles, target)
				res.Warnings = append(res.Warnings, fmt.Sprintf("Preserved custom %s during uninstall.", target))
				continue
			}
			if opts.DryRun {
				continue
			}
			if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
				return res, fmt.Errorf("remove %s: %w", target, err)
			}
			_ = os.Remove(dir) // Only removes if empty.
		}
	}

	if !opts.DryRun {
		if err := os.Remove(paths.statePath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return res, fmt.Errorf("remove setup state: %w", err)
		}
		_ = os.Remove(paths.configDir) // Only removes if empty.
	}

	return res, nil
}

func installHerdrMod(appModDir string, dryRun bool) (installed, preserved, warnings []string, err error) {
	modFS, err := caliper.HerdrModFS()
	if err != nil {
		return nil, nil, nil, err
	}
	prevManifest, _ := readManifest(filepath.Join(appModDir, ModManifestFile))
	newManifest := make(map[string]string)

	err = fs.WalkDir(modFS, ".", func(rel string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		data, readErr := fs.ReadFile(modFS, rel)
		if readErr != nil {
			return readErr
		}
		data = stripBOM(data)
		newHash := sha256Hex(data)
		dst := filepath.Join(appModDir, filepath.FromSlash(rel))

		if existing, statErr := os.ReadFile(dst); statErr == nil {
			existingHash := sha256Hex(existing)
			if existingHash == newHash {
				newManifest[rel] = newHash
				return nil
			}
			prevHash := prevManifest[rel]
			if prevHash == "" || existingHash != prevHash {
				preserved = append(preserved, dst)
				warnings = append(warnings, fmt.Sprintf("Preserved user-modified mod file %s.", dst))
				return nil
			}
		}

		if !dryRun {
			if err := adapter.AtomicWriteFile(dst, data, 0o644); err != nil {
				return fmt.Errorf("write mod file %s: %w", dst, err)
			}
		}
		newManifest[rel] = newHash
		installed = append(installed, rel)
		return nil
	})
	if err != nil {
		return installed, preserved, warnings, err
	}

	if !dryRun {
		manifestBytes := formatManifest(newManifest)
		manifestPath := filepath.Join(appModDir, ModManifestFile)
		if err := adapter.AtomicWriteFile(manifestPath, manifestBytes, 0o644); err != nil {
			return installed, preserved, warnings, fmt.Errorf("write mod manifest: %w", err)
		}
	}
	sort.Strings(installed)
	sort.Strings(preserved)
	return installed, preserved, warnings, nil
}

func uninstallHerdrMod(appModDir string, dryRun bool) (removed, preserved, warnings []string, err error) {
	manifestPath := filepath.Join(appModDir, ModManifestFile)
	manifest, err := readManifest(manifestPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, nil, nil
		}
		return nil, nil, nil, err
	}

	dirsToPrune := make(map[string]bool)
	for _, rel := range sortedKeys(manifest) {
		expectedHash := manifest[rel]
		if !isSafeRelSlashPath(rel) {
			warnings = append(warnings, fmt.Sprintf("Skipped unsafe manifest path %q.", rel))
			continue
		}
		dst := filepath.Join(appModDir, filepath.FromSlash(rel))
		existing, readErr := os.ReadFile(dst)
		if readErr != nil {
			if errors.Is(readErr, os.ErrNotExist) {
				continue
			}
			return removed, preserved, warnings, fmt.Errorf("read mod file %s: %w", dst, readErr)
		}
		if sha256Hex(existing) != expectedHash {
			preserved = append(preserved, dst)
			warnings = append(warnings, fmt.Sprintf("Preserved modified mod file %s during uninstall.", dst))
			continue
		}
		if !dryRun {
			if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
				return removed, preserved, warnings, fmt.Errorf("remove mod file %s: %w", dst, err)
			}
		}
		removed = append(removed, rel)
		parent := filepath.Dir(dst)
		for parent != appModDir && strings.HasPrefix(parent, appModDir+string(filepath.Separator)) {
			dirsToPrune[parent] = true
			parent = filepath.Dir(parent)
		}
	}

	if !dryRun {
		_ = os.Remove(manifestPath)
		dirs := sortedBoolKeys(dirsToPrune)
		sort.Slice(dirs, func(i, j int) bool {
			return len(dirs[i]) > len(dirs[j])
		})
		for _, d := range dirs {
			_ = os.Remove(d)
		}
		_ = os.Remove(appModDir)
	}
	sort.Strings(removed)
	sort.Strings(preserved)
	return removed, preserved, warnings, nil
}

func removeAdapterMCP(home, id string, dryRun bool) error {
	if dryRun {
		return nil
	}
	switch id {
	case "codex":
		return adapter.RemoveMarkedBlock(filepath.Join(home, ".codex", "config.toml"), adapter.MarkerStart, adapter.MarkerEnd)
	case "claude":
		return adapter.RemoveJSONServer(filepath.Join(home, ".claude.json"), []string{"mcpServers"}, "caliper", 0o600)
	case "agy":
		return adapter.RemoveJSONServer(filepath.Join(home, ".gemini", "config", "mcp_config.json"), []string{"mcpServers"}, "caliper", 0o600)
	case "opencode":
		return adapter.RemoveJSONServer(filepath.Join(home, ".config", "opencode", "opencode.json"), []string{"mcp", "servers"}, "caliper", 0o600)
	case "gemini":
		return adapter.RemoveJSONServer(filepath.Join(home, ".gemini", "settings.json"), []string{"mcpServers"}, "caliper", 0o600)
	case "grok":
		return adapter.RemoveMarkedBlock(filepath.Join(home, ".grok", "config.toml"), adapter.MarkerStart, adapter.MarkerEnd)
	default:
		return nil
	}
}

func adapterSkillsDir(home, id string) string {
	switch id {
	case "claude":
		return filepath.Join(home, ".claude", "skills")
	case "agy":
		return filepath.Join(home, ".gemini", "config", "skills")
	default:
		return filepath.Join(home, ".agents", "skills")
	}
}

func skillTemplatesForDir(skillsRoot string) (caliperMD, reviewMD string) {
	base := filepath.ToSlash(skillsRoot)
	if strings.HasSuffix(base, "/.agents/skills") {
		return codexCaliperSkillMD, codexReviewSkillMD
	}
	return slashCaliperSkillMD, slashReviewSkillMD
}

const slashCaliperSkillMD = `---
name: caliper
description: Coordinate a multi-CLI Caliper v3 swarm in Herdr (/caliper). Use for parallel implementation, architecture review, or independent verification across installed CLIs.
---

# Caliper Swarm Coordinator

You are the lead coordinator for a Caliper v3 swarm. Keep changes minimal, grounded in the repository's AGENTS.md, and verified with real command output.

## Workflow
1. Ensure a swarm is active via MCP ` + "`swarm_status`" + ` (or ` + "`caliper swarm status --json`" + `). Initialize with ` + "`caliper swarm init \"<title>\"`" + ` when needed.
2. Add workers only when parallel work or an independent perspective justifies coordination cost using ` + "`swarm_add`" + ` (or ` + "`caliper swarm add <name> --role <role> --engine <engine> --workspace <inherit|worktree> --brief <text>`" + `).
3. Track messages via ` + "`swarm_read`" + ` / ` + "`swarm_wait`" + ` and send concise ` + "`@member`" + ` updates with ` + "`swarm_post`" + ` (attaching real ` + "`evidence`" + ` exit codes for completions).
4. Review and land worktrees via ` + "`swarm_land`" + ` (` + "`dry_run`" + ` first when risky), then remove finished workers with ` + "`swarm_kill`" + ` (never force-discard unlanded work without approval).
5. Close cleanly with ` + "`caliper swarm close`" + ` once work is verified and landed.
`

const slashReviewSkillMD = `---
name: caliper-review
description: Run an independent read-only cross-vendor code review via Caliper v3 (/caliper-review). Use before landing or merging significant changes.
---

# Caliper Independent Review

1. Identify the current lead engine and pick a different installed CLI vendor for the reviewer when available.
2. Spawn a read-only reviewer via ` + "`swarm_add`" + ` (or ` + "`caliper swarm add sec-review --role reviewer --engine <engine> --brief <text>`" + `). For no-shell readonly adapters such as ` + "`agy`" + `, Caliper bundles the diff automatically via ` + "`hc put`" + `.
3. Wait for the reviewer's ` + "`verdict`" + ` post via ` + "`swarm_wait`" + ` / ` + "`swarm_read`" + `. Treat only confirmed P0/P1 findings with file:line evidence as blocking.
4. Fix confirmed defects, request re-review if needed, and close out the reviewer with ` + "`swarm_kill`" + `.
`

const codexCaliperSkillMD = `---
name: caliper
description: Coordinate a multi-CLI Caliper v3 swarm in Herdr ($caliper). Use for parallel implementation, architecture review, or independent verification across installed CLIs.
---

# Caliper Swarm Coordinator

You are the lead coordinator for a Caliper v3 swarm. Keep changes minimal, grounded in the repository's AGENTS.md, and verified with real command output.

## Workflow
1. Ensure a swarm is active via MCP ` + "`swarm_status`" + ` (or ` + "`caliper swarm status --json`" + `). Initialize with ` + "`caliper swarm init \"<title>\"`" + ` when needed.
2. Add workers only when parallel work or an independent perspective justifies coordination cost using ` + "`swarm_add`" + ` (or ` + "`caliper swarm add <name> --role <role> --engine <engine> --workspace <inherit|worktree> --brief <text>`" + `).
3. Track messages via ` + "`swarm_read`" + ` / ` + "`swarm_wait`" + ` and send concise ` + "`@member`" + ` updates with ` + "`swarm_post`" + ` (attaching real ` + "`evidence`" + ` exit codes for completions).
4. Review and land worktrees via ` + "`swarm_land`" + ` (` + "`dry_run`" + ` first when risky), then remove finished workers with ` + "`swarm_kill`" + ` (never force-discard unlanded work without approval).
5. Close cleanly with ` + "`caliper swarm close`" + ` once work is verified and landed.
`

const codexReviewSkillMD = `---
name: caliper-review
description: Run an independent read-only cross-vendor code review via Caliper v3 ($caliper-review). Use before landing or merging significant changes.
---

# Caliper Independent Review

1. Identify the current lead engine and pick a different installed CLI vendor for the reviewer when available.
2. Spawn a read-only reviewer via ` + "`swarm_add`" + ` (or ` + "`caliper swarm add sec-review --role reviewer --engine <engine> --brief <text>`" + `). For no-shell readonly adapters such as ` + "`agy`" + `, Caliper bundles the diff automatically via ` + "`hc put`" + `.
3. Wait for the reviewer's ` + "`verdict`" + ` post via ` + "`swarm_wait`" + ` / ` + "`swarm_read`" + `. Treat only confirmed P0/P1 findings with file:line evidence as blocking.
4. Fix confirmed defects, request re-review if needed, and close out the reviewer with ` + "`swarm_kill`" + `.
`

func readManifest(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string)
	scanner := bufio.NewScanner(bytes.NewReader(stripBOM(data)))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "  ", 2)
		if len(parts) != 2 {
			continue
		}
		hash := strings.ToLower(strings.TrimSpace(parts[0]))
		rel := strings.TrimSpace(parts[1])
		if hash != "" && rel != "" {
			out[rel] = hash
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func formatManifest(entries map[string]string) []byte {
	var b strings.Builder
	for _, rel := range sortedKeys(entries) {
		fmt.Fprintf(&b, "%s  %s\n", entries[rel], rel)
	}
	return []byte(b.String())
}

func loadSetupState(path string) (SetupState, error) {
	var state SetupState
	data, err := os.ReadFile(path)
	if err != nil {
		return state, err
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return SetupState{}, err
	}
	return state, nil
}

func readV2InitSkillHash(home string) string {
	cfgPath := filepath.Join(home, ".agents", "skills", "caliper", ".kit-config")
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		return ""
	}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "INIT_SKILL_SHA256=") {
			return strings.ToLower(strings.TrimSpace(strings.TrimPrefix(line, "INIT_SKILL_SHA256=")))
		}
	}
	return ""
}

func hasV2Artifacts(home string) bool {
	candidates := []string{
		filepath.Join(home, ".agents", "skills", "caliper", ".kit-config"),
		filepath.Join(home, ".config", "herdr-core", "templates", ".caliper-templates.sha256"),
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

func knownInitHashes(stateHash, v2Hash, currentHash string) map[string]bool {
	return knownHashSet(stateHash, v2Hash, currentHash)
}

func knownHashSet(hashes ...string) map[string]bool {
	set := make(map[string]bool)
	for _, h := range hashes {
		norm := strings.ToLower(strings.TrimSpace(h))
		if norm != "" {
			set[norm] = true
		}
	}
	return set
}

func matchesAnyHash(data []byte, known map[string]bool) bool {
	if len(known) == 0 {
		return false
	}
	if known[sha256Hex(data)] {
		return true
	}
	lf := []byte(normalizeLF(string(stripBOM(data))))
	return known[sha256Hex(lf)]
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func stripBOM(b []byte) []byte {
	if len(b) >= 3 && b[0] == 0xef && b[1] == 0xbb && b[2] == 0xbf {
		return b[3:]
	}
	return b
}

func normalizeLF(s string) string {
	s = strings.TrimPrefix(s, "\xef\xbb\xbf")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return s
}

func isSafeRelSlashPath(rel string) bool {
	if rel == "" || rel == "." || rel == ".." {
		return false
	}
	if strings.HasPrefix(rel, "/") || strings.ContainsAny(rel, "\\\x00") {
		return false
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

func sortedKeys(m map[string]string) []string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedBoolKeys(m map[string]bool) []string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func cloneStringMap(src map[string]string) map[string]string {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]string, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func containsString(slice []string, target string) bool {
	for _, s := range slice {
		if s == target {
			return true
		}
	}
	return false
}
