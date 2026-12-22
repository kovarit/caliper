package adapter

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestRegistryOrderAndWaves(t *testing.T) {
	reg := NewRegistry(nil)
	all := reg.All()
	wantIDs := []string{"codex", "claude", "agy", "opencode", "gemini", "grok"}
	gotIDs := make([]string, len(all))
	for i, a := range all {
		gotIDs[i] = a.ID()
	}
	if !reflect.DeepEqual(gotIDs, wantIDs) {
		t.Fatalf("All() IDs = %v, want %v", gotIDs, wantIDs)
	}

	w1 := reg.Wave(1)
	if len(w1) != 4 || w1[0].ID() != "codex" || w1[3].ID() != "opencode" {
		t.Fatalf("unexpected Wave 1 adapters: %d", len(w1))
	}
	w2 := reg.Wave(2)
	if len(w2) != 2 || w2[0].ID() != "gemini" || w2[1].ID() != "grok" {
		t.Fatalf("unexpected Wave 2 adapters: %d", len(w2))
	}

	if _, ok := reg.Get("CLAUDE"); !ok {
		t.Fatalf("expected case-insensitive lookup for CLAUDE")
	}
	if _, ok := reg.Get("missing"); ok {
		t.Fatalf("unexpected match for unknown adapter")
	}
}

func TestCapabilitiesMatrix(t *testing.T) {
	reg := NewRegistry(nil)

	cases := []struct {
		id   string
		wave int
		want Capabilities
	}{
		{
			id:   "codex",
			wave: 1,
			want: Capabilities{
				NativeOSC7501: true, EphemeralMCPFlag: false, MCPInReadonly: MCPReadonlyYes,
				NoShellInReadonly: false, ReadsAgentsMD: true, IsCmdShimOnWindows: false, SupportsDisableSub: false,
			},
		},
		{
			id:   "claude",
			wave: 1,
			want: Capabilities{
				NativeOSC7501: true, EphemeralMCPFlag: true, MCPInReadonly: MCPReadonlyYes,
				NoShellInReadonly: false, ReadsAgentsMD: true, IsCmdShimOnWindows: false, SupportsDisableSub: true,
			},
		},
		{
			id:   "agy",
			wave: 1,
			want: Capabilities{
				NativeOSC7501: true, EphemeralMCPFlag: false, MCPInReadonly: MCPReadonlyAllowlistRequired,
				NoShellInReadonly: true, ReadsAgentsMD: true, IsCmdShimOnWindows: false, SupportsDisableSub: false,
			},
		},
		{
			id:   "opencode",
			wave: 1,
			want: Capabilities{
				NativeOSC7501: true, EphemeralMCPFlag: false, MCPInReadonly: MCPReadonlyYes,
				NoShellInReadonly: false, ReadsAgentsMD: true, IsCmdShimOnWindows: false, SupportsDisableSub: false,
			},
		},
		{
			id:   "gemini",
			wave: 2,
			want: Capabilities{
				NativeOSC7501: false, EphemeralMCPFlag: false, MCPInReadonly: MCPReadonlyReadonlyOnly,
				NoShellInReadonly: false, ReadsAgentsMD: false, IsCmdShimOnWindows: true, SupportsDisableSub: false,
			},
		},
		{
			id:   "grok",
			wave: 2,
			want: Capabilities{
				NativeOSC7501: false, EphemeralMCPFlag: false, MCPInReadonly: MCPReadonlyRisky,
				NoShellInReadonly: false, ReadsAgentsMD: true, IsCmdShimOnWindows: false, SupportsDisableSub: true,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			a, ok := reg.Get(tc.id)
			if !ok {
				t.Fatalf("missing adapter %s", tc.id)
			}
			if a.Wave() != tc.wave {
				t.Fatalf("Wave() = %d, want %d", a.Wave(), tc.wave)
			}
			if got := a.Capabilities(); got != tc.want {
				t.Fatalf("Capabilities() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestBuildLaunchAllAdapters(t *testing.T) {
	reg := NewRegistry(nil)

	t.Run("invalid mode rejected", func(t *testing.T) {
		for _, a := range reg.All() {
			if _, err := a.BuildLaunch(LaunchRequest{Mode: Mode("bogus")}); err == nil {
				t.Fatalf("%s: expected error for invalid mode", a.ID())
			}
		}
	})

	t.Run("codex", func(t *testing.T) {
		a, _ := reg.Get("codex")
		ro, err := a.BuildLaunch(LaunchRequest{Mode: ModeReadonly, Model: "gpt-5", Brief: "inspect", Cwd: "repo"})
		if err != nil {
			t.Fatalf("readonly error: %v", err)
		}
		wantRO := []string{"codex", "--no-daemon", "--sandbox", "read-only", "--ask-for-approval", "on-request", "-m", "gpt-5", "inspect"}
		if !reflect.DeepEqual(ro.Argv, wantRO) {
			t.Fatalf("codex readonly argv = %v, want %v", ro.Argv, wantRO)
		}
		if ro.Cwd != "repo" {
			t.Fatalf("cwd = %q, want repo", ro.Cwd)
		}
		if slices.Contains(ro.Argv, "model_reasoning_effort=xhigh") {
			t.Fatalf("codex must never default to xhigh: %v", ro.Argv)
		}

		// Explicit effort override (including xhigh) is allowed.
		edit, err := a.BuildLaunch(LaunchRequest{Mode: ModeEdit, Effort: "xhigh"})
		if err != nil {
			t.Fatalf("edit error: %v", err)
		}
		wantEdit := []string{"codex", "--no-daemon", "--sandbox", "workspace-write", "-c", "model_reasoning_effort=xhigh"}
		if !reflect.DeepEqual(edit.Argv, wantEdit) {
			t.Fatalf("codex edit argv = %v, want %v", edit.Argv, wantEdit)
		}

		if _, err := a.BuildLaunch(LaunchRequest{Mode: ModePlan, ExtraArgs: []string{"--remote", "example"}}); err == nil {
			t.Fatalf("expected codex to reject --remote alongside --no-daemon")
		}
	})

	t.Run("claude", func(t *testing.T) {
		a, _ := reg.Get("claude")
		mcpPath := filepath.Join(t.TempDir(), "mcp.json")
		ro, err := a.BuildLaunch(LaunchRequest{
			Mode:          ModePlan,
			Model:         "opus",
			Effort:        "high",
			MCPConfigPath: mcpPath,
			Brief:         "review diff",
		})
		if err != nil {
			t.Fatalf("plan error: %v", err)
		}
		wantRO := []string{
			"claude",
			"--permission-mode", "plan",
			"--disallowedTools", "Agent,Edit,Write,NotebookEdit",
			"--mcp-config", mcpPath,
			"--strict-mcp-config",
			"--model", "opus",
			"--effort", "high",
			"review diff",
		}
		if !reflect.DeepEqual(ro.Argv, wantRO) {
			t.Fatalf("claude plan argv = %v, want %v", ro.Argv, wantRO)
		}

		verify, err := a.BuildLaunch(LaunchRequest{Mode: ModeVerify})
		if err != nil {
			t.Fatalf("verify error: %v", err)
		}
		wantVerify := []string{"claude", "--permission-mode", "acceptEdits", "--disallowedTools", "Agent"}
		if !reflect.DeepEqual(verify.Argv, wantVerify) {
			t.Fatalf("claude verify argv = %v, want %v", verify.Argv, wantVerify)
		}
	})

	t.Run("agy", func(t *testing.T) {
		a, _ := reg.Get("agy")
		ro, err := a.BuildLaunch(LaunchRequest{Mode: ModeReadonly, Model: "gemini-pro", Effort: "medium", Brief: "audit"})
		if err != nil {
			t.Fatalf("readonly error: %v", err)
		}
		wantRO := []string{"agy", "--mode", "plan", "--model", "gemini-pro", "--effort", "medium", "-i", "audit"}
		if !reflect.DeepEqual(ro.Argv, wantRO) {
			t.Fatalf("agy readonly argv = %v, want %v", ro.Argv, wantRO)
		}

		edit, err := a.BuildLaunch(LaunchRequest{Mode: ModeEdit})
		if err != nil {
			t.Fatalf("edit error: %v", err)
		}
		wantEdit := []string{"agy", "--mode", "accept-edits"}
		if !reflect.DeepEqual(edit.Argv, wantEdit) {
			t.Fatalf("agy edit argv = %v, want %v", edit.Argv, wantEdit)
		}
	})

	t.Run("opencode", func(t *testing.T) {
		a, _ := reg.Get("opencode")
		for _, mode := range []Mode{ModeReadonly, ModePlan, ModeEdit, ModeVerify} {
			spec, err := a.BuildLaunch(LaunchRequest{Mode: mode, Model: "m1"})
			if err != nil {
				t.Fatalf("mode %s error: %v", mode, err)
			}
			if !slices.Contains(spec.Argv, "--standalone") {
				t.Fatalf("opencode mode %s missing --standalone: %v", mode, spec.Argv)
			}
			wantAgent := "build"
			if mode.IsReadonly() {
				wantAgent = "plan"
			}
			if !slices.Contains(spec.Argv, wantAgent) {
				t.Fatalf("opencode mode %s missing agent %s: %v", mode, wantAgent, spec.Argv)
			}
		}

		custom, err := a.BuildLaunch(LaunchRequest{
			Mode:     ModeReadonly,
			Override: &Override{ExtraArgs: []string{"--agent", "custom-ro"}},
		})
		if err != nil {
			t.Fatalf("custom agent error: %v", err)
		}
		agentCount := 0
		for _, arg := range custom.Argv {
			if arg == "--agent" {
				agentCount++
			}
		}
		if agentCount != 1 {
			t.Fatalf("expected single --agent flag when overridden, got %v", custom.Argv)
		}
	})

	t.Run("gemini", func(t *testing.T) {
		a, _ := reg.Get("gemini")
		ro, err := a.BuildLaunch(LaunchRequest{Mode: ModeReadonly, Model: "gemini-2.5", Brief: "single line"})
		if err != nil {
			t.Fatalf("readonly error: %v", err)
		}
		wantRO := []string{"gemini", "--approval-mode", "plan", "--skip-trust", "--allowed-mcp-server-names", "caliper", "-m", "gemini-2.5", "-i", "single line"}
		if !reflect.DeepEqual(ro.Argv, wantRO) {
			t.Fatalf("gemini readonly argv = %v, want %v", ro.Argv, wantRO)
		}

		edit, err := a.BuildLaunch(LaunchRequest{Mode: ModeEdit})
		if err != nil {
			t.Fatalf("edit error: %v", err)
		}
		wantEdit := []string{"gemini", "--approval-mode", "default", "--skip-trust", "--allowed-mcp-server-names", "caliper"}
		if !reflect.DeepEqual(edit.Argv, wantEdit) {
			t.Fatalf("gemini edit argv = %v, want %v", edit.Argv, wantEdit)
		}

		// Reject CR/LF/NUL on .cmd shim even when running tests on Linux.
		for _, bad := range []string{"line1\nline2", "line1\rline2", "bad\x00byte"} {
			_, err := a.BuildLaunch(LaunchRequest{
				Mode:     ModePlan,
				Brief:    bad,
				Override: &Override{Binary: "gemini.cmd"},
			})
			if err == nil || !strings.Contains(err.Error(), "hc put") {
				t.Fatalf("expected hc put rejection for %q on .cmd shim, got %v", bad, err)
			}
		}
		if _, err := a.BuildLaunch(LaunchRequest{
			Mode:      ModePlan,
			ExtraArgs: []string{"--prompt-extra", "a\nb"},
			Override:  &Override{Binary: "GEMINI.BAT"},
		}); err == nil {
			t.Fatalf("expected rejection for newline in extra_args on .bat shim")
		}

		// Also reject when targetOS is explicitly windows.
		winGemini := &geminiAdapter{targetOS: "windows"}
		if _, err := winGemini.BuildLaunch(LaunchRequest{Mode: ModePlan, Brief: "a\nb"}); err == nil || !strings.Contains(err.Error(), "hc put") {
			t.Fatalf("expected hc put rejection on windows target, got %v", err)
		}

		// Non-shim POSIX target still rejects NUL byte.
		linuxGemini := &geminiAdapter{targetOS: "linux"}
		if _, err := linuxGemini.BuildLaunch(LaunchRequest{Mode: ModePlan, Brief: "a\x00b"}); err == nil {
			t.Fatalf("expected NUL byte rejection on linux target")
		}
	})

	t.Run("grok", func(t *testing.T) {
		a, _ := reg.Get("grok")
		for _, mode := range []Mode{ModeReadonly, ModePlan, ModeEdit, ModeVerify} {
			spec, err := a.BuildLaunch(LaunchRequest{Mode: mode, Model: "grok-code", Effort: "high"})
			if err != nil {
				t.Fatalf("grok mode %s error: %v", mode, err)
			}
			if !slices.Contains(spec.Argv, "--no-subagents") {
				t.Fatalf("grok mode %s MUST include --no-subagents: %v", mode, spec.Argv)
			}
			if mode.IsReadonly() && !slices.Contains(spec.Argv, "--no-memory") {
				t.Fatalf("grok readonly mode %s missing --no-memory: %v", mode, spec.Argv)
			}
			if !mode.IsReadonly() && slices.Contains(spec.Argv, "--no-memory") {
				t.Fatalf("grok edit mode %s unexpectedly included --no-memory: %v", mode, spec.Argv)
			}
		}
		ro, _ := a.BuildLaunch(LaunchRequest{Mode: ModeReadonly, Model: "grok-code", Effort: "high", Brief: "check"})
		wantRO := []string{"grok", "--permission-mode", "plan", "--sandbox", "read-only", "--no-subagents", "--no-memory", "-m", "grok-code", "--reasoning-effort", "high", "check"}
		if !reflect.DeepEqual(ro.Argv, wantRO) {
			t.Fatalf("grok readonly argv = %v, want %v", ro.Argv, wantRO)
		}
	})
}

func TestSetupMCPAndUninstallRoundtripJSON(t *testing.T) {
	ctx := context.Background()
	reg := NewRegistry(nil)

	cases := []struct {
		id         string
		relCfg     string
		keyPath    []string
		initial    string
		expectPerm os.FileMode
		relSkills  string
	}{
		{
			id:         "claude",
			relCfg:     ".claude.json",
			keyPath:    []string{"mcpServers"},
			initial:    `{"theme":"dark","port":65535,"mcpServers":{"user-tool":{"command":"my-mcp","args":[]}}}` + "\n",
			expectPerm: 0o600,
			relSkills:  filepath.Join(".claude", "skills"),
		},
		{
			id:         "agy",
			relCfg:     filepath.Join(".gemini", "config", "mcp_config.json"),
			keyPath:    []string{"mcpServers"},
			initial:    `{"mcpServers":{"existing":{"command":"keep-me","args":["--ok"]}}}` + "\n",
			expectPerm: 0o600,
			relSkills:  filepath.Join(".gemini", "config", "skills"),
		},
		{
			id:         "opencode",
			relCfg:     filepath.Join(".config", "opencode", "opencode.json"),
			keyPath:    []string{"mcp", "servers"},
			initial:    `{"theme":"mono","mcp":{"servers":{"other":{"type":"local","command":["other"]}}}}` + "\n",
			expectPerm: 0o600,
			relSkills:  filepath.Join(".agents", "skills"),
		},
		{
			id:         "gemini",
			relCfg:     filepath.Join(".gemini", "settings.json"),
			keyPath:    []string{"mcpServers"},
			initial:    `{"selectedAuthType":"api-key","mcpServers":{"keep":{"command":"keep"}}}` + "\n",
			expectPerm: 0o600,
			relSkills:  filepath.Join(".agents", "skills"),
		},
	}

	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			home := t.TempDir()
			cfgPath := filepath.Join(home, tc.relCfg)
			if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(cfgPath, []byte(tc.initial), tc.expectPerm); err != nil {
				t.Fatal(err)
			}

			a, _ := reg.Get(tc.id)
			opts := SetupOpts{
				HomeDir:       home,
				BinaryPath:    "/usr/local/bin/caliper",
				SkillMD:       "\xef\xbb\xbf# caliper\n",
				ReviewSkillMD: "# review\n",
				InitSkillMD:   "# init\n",
			}

			// Dry-run must not create .bak or modify file.
			dryOpts := opts
			dryOpts.DryRun = true
			if err := a.SetupMCP(ctx, dryOpts); err != nil {
				t.Fatalf("dry-run SetupMCP failed: %v", err)
			}
			if _, err := os.Stat(cfgPath + ".bak"); !os.IsNotExist(err) {
				t.Fatalf("dry-run should not create .bak")
			}

			if err := a.SetupMCP(ctx, opts); err != nil {
				t.Fatalf("SetupMCP failed: %v", err)
			}
			if err := a.SetupSkill(ctx, opts); err != nil {
				t.Fatalf("SetupSkill failed: %v", err)
			}

			bakBytes, err := os.ReadFile(cfgPath + ".bak")
			if err != nil {
				t.Fatalf("expected .bak backup: %v", err)
			}
			if string(bakBytes) != tc.initial {
				t.Fatalf(".bak content mismatch: got %q, want %q", string(bakBytes), tc.initial)
			}

			if runtime.GOOS != "windows" {
				info, err := os.Stat(cfgPath)
				if err != nil {
					t.Fatal(err)
				}
				if info.Mode().Perm() != tc.expectPerm {
					t.Fatalf("%s perm = %o, want %o", cfgPath, info.Mode().Perm(), tc.expectPerm)
				}
			}

			// Verify BOM stripped from SKILL.md and preserve a sibling user file across uninstall.
			skillPath := filepath.Join(home, tc.relSkills, "caliper", "SKILL.md")
			skillBytes, err := os.ReadFile(skillPath)
			if err != nil {
				t.Fatalf("missing skill file %s: %v", skillPath, err)
			}
			if strings.HasPrefix(string(skillBytes), "\xef\xbb\xbf") {
				t.Fatalf("skill file must not contain UTF-8 BOM")
			}
			sibling := filepath.Join(home, tc.relSkills, "caliper", "notes.txt")
			if err := os.WriteFile(sibling, []byte("keep"), 0o644); err != nil {
				t.Fatal(err)
			}

			// Verify idempotent re-run leaves .bak unchanged.
			if err := os.WriteFile(cfgPath+".bak", []byte("original-bak"), tc.expectPerm); err != nil {
				t.Fatal(err)
			}
			if err := a.SetupMCP(ctx, opts); err != nil {
				t.Fatalf("idempotent SetupMCP failed: %v", err)
			}
			bakAfter, _ := os.ReadFile(cfgPath + ".bak")
			if string(bakAfter) != "original-bak" {
				t.Fatalf("idempotent SetupMCP should not overwrite .bak, got %q", string(bakAfter))
			}

			// Verify caliper entry present and user entry preserved.
			obj, _, _, err := readJSONObject(cfgPath)
			if err != nil {
				t.Fatal(err)
			}
			servers, found, err := lookupJSONObjectPath(obj, tc.keyPath)
			if err != nil || !found {
				t.Fatalf("keyPath %v missing after SetupMCP: found=%v err=%v", tc.keyPath, found, err)
			}
			if _, ok := servers["caliper"]; !ok {
				t.Fatalf("missing caliper server entry in %v", servers)
			}
			if len(servers) < 2 {
				t.Fatalf("user server entry lost: %v", servers)
			}

			if err := a.Uninstall(ctx, opts); err != nil {
				t.Fatalf("Uninstall failed: %v", err)
			}
			objAfter, _, _, err := readJSONObject(cfgPath)
			if err != nil {
				t.Fatal(err)
			}
			serversAfter, _, err := lookupJSONObjectPath(objAfter, tc.keyPath)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := serversAfter["caliper"]; ok {
				t.Fatalf("caliper entry still present after Uninstall")
			}
			if len(serversAfter) != 1 {
				t.Fatalf("expected user server preserved after Uninstall, got %v", serversAfter)
			}
			if _, err := os.Stat(skillPath); !os.IsNotExist(err) {
				t.Fatalf("expected skill file removed after Uninstall")
			}
			if _, err := os.Stat(sibling); err != nil {
				t.Fatalf("expected sibling user file preserved after Uninstall: %v", err)
			}
		})
	}
}

func TestSetupMCPAndUninstallRoundtripTOML(t *testing.T) {
	ctx := context.Background()
	reg := NewRegistry(nil)

	for _, tc := range []struct {
		id     string
		relCfg string
	}{
		{id: "codex", relCfg: filepath.Join(".codex", "config.toml")},
		{id: "grok", relCfg: filepath.Join(".grok", "config.toml")},
	} {
		t.Run(tc.id, func(t *testing.T) {
			home := t.TempDir()
			cfgPath := filepath.Join(home, tc.relCfg)
			initial := "model = \"user-default\"\n\n[mcp_servers.user_srv]\ncommand = \"my-srv\"\n"
			if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(cfgPath, []byte(initial), 0o600); err != nil {
				t.Fatal(err)
			}

			a, _ := reg.Get(tc.id)
			opts := SetupOpts{
				HomeDir:    home,
				BinaryPath: "/usr/local/bin/caliper",
				SkillMD:    "# skill\n",
			}

			if err := a.SetupMCP(ctx, opts); err != nil {
				t.Fatalf("SetupMCP failed: %v", err)
			}
			bak, err := os.ReadFile(cfgPath + ".bak")
			if err != nil || string(bak) != initial {
				t.Fatalf("backup mismatch: err=%v got=%q", err, string(bak))
			}

			content, err := os.ReadFile(cfgPath)
			if err != nil {
				t.Fatal(err)
			}
			text := string(content)
			if !strings.Contains(text, MarkerStart) || !strings.Contains(text, "[mcp_servers.caliper]") || !strings.Contains(text, "[mcp_servers.user_srv]") {
				t.Fatalf("unexpected TOML after SetupMCP:\n%s", text)
			}

			// Re-run idempotently without changing .bak.
			if err := os.WriteFile(cfgPath+".bak", []byte("sentinel"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := a.SetupMCP(ctx, opts); err != nil {
				t.Fatalf("second SetupMCP failed: %v", err)
			}
			bak2, _ := os.ReadFile(cfgPath + ".bak")
			if string(bak2) != "sentinel" {
				t.Fatalf("expected idempotent SetupMCP not to rewrite .bak, got %q", string(bak2))
			}

			// Uninstall removes managed block while preserving user TOML entries.
			if err := a.Uninstall(ctx, opts); err != nil {
				t.Fatalf("Uninstall failed: %v", err)
			}
			afterBytes, err := os.ReadFile(cfgPath)
			if err != nil {
				t.Fatal(err)
			}
			after := string(afterBytes)
			if strings.Contains(after, MarkerStart) || strings.Contains(after, "[mcp_servers.caliper]") {
				t.Fatalf("managed block should be removed:\n%s", after)
			}
			if !strings.Contains(after, `model = "user-default"`) || !strings.Contains(after, "[mcp_servers.user_srv]") {
				t.Fatalf("user TOML lost:\n%s", after)
			}
		})
	}
}

func TestMarkedBlockRejectsUnpairedAndPreservesCRLF(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		body string
	}{
		{name: "start only", body: MarkerStart + "\n[x]\n"},
		{name: "end only", body: "[x]\n" + MarkerEnd + "\n"},
		{name: "reversed", body: MarkerEnd + "\n[x]\n" + MarkerStart + "\n"},
		{name: "duplicate", body: MarkerStart + "\n" + MarkerEnd + "\n" + MarkerStart + "\n" + MarkerEnd + "\n"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "_")+".toml")
			if err := os.WriteFile(p, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := UpsertMarkedBlock(p, MarkerStart, MarkerEnd, "[mcp_servers.caliper]"); err == nil {
				t.Fatalf("expected UpsertMarkedBlock error for %s", tc.name)
			}
			if err := RemoveMarkedBlock(p, MarkerStart, MarkerEnd); err == nil {
				t.Fatalf("expected RemoveMarkedBlock error for %s", tc.name)
			}
			// Original file untouched.
			got, _ := os.ReadFile(p)
			if string(got) != tc.body {
				t.Fatalf("file was mutated on error: got %q, want %q", string(got), tc.body)
			}
		})
	}

	crlfPath := filepath.Join(dir, "crlf.toml")
	if err := os.WriteFile(crlfPath, []byte("a = 1\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := UpsertMarkedBlock(crlfPath, MarkerStart, MarkerEnd, "[mcp_servers.caliper]\ncommand = \"caliper\""); err != nil {
		t.Fatal(err)
	}
	out, _ := os.ReadFile(crlfPath)
	if !strings.Contains(string(out), "\r\n"+MarkerStart+"\r\n") {
		t.Fatalf("expected CRLF preserved, got %q", string(out))
	}
}

func TestLoadOverrides(t *testing.T) {
	dir := t.TempDir()
	missing, err := LoadOverrides(filepath.Join(dir, "nope.toml"))
	if err != nil || len(missing) != 0 {
		t.Fatalf("expected empty map for missing file, got %v err=%v", missing, err)
	}

	cfg := filepath.Join(dir, "adapters.toml")
	content := `# user overrides
[codex]
default_model = "gpt-5-codex" # inline comment
default_effort = 'high'
binary = "/opt/bin/codex"
extra_args = ["--no-alt-screen", "--strict-config"]

[opencode]
extra_args = [
  "--agent", # multi-line array comment
  "reviewer",
]
`
	if err := os.WriteFile(cfg, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := LoadOverrides(cfg)
	if err != nil {
		t.Fatalf("LoadOverrides failed: %v", err)
	}
	wantCodex := Override{
		DefaultModel:  "gpt-5-codex",
		DefaultEffort: "high",
		Binary:        "/opt/bin/codex",
		ExtraArgs:     []string{"--no-alt-screen", "--strict-config"},
	}
	if !reflect.DeepEqual(got["codex"], wantCodex) {
		t.Fatalf("codex override = %+v, want %+v", got["codex"], wantCodex)
	}
	wantOC := Override{ExtraArgs: []string{"--agent", "reviewer"}}
	if !reflect.DeepEqual(got["opencode"], wantOC) {
		t.Fatalf("opencode override = %+v, want %+v", got["opencode"], wantOC)
	}

	for _, bad := range []string{
		"default_model = \"orphan\"\n",
		"[codex]\nunknown_key = \"x\"\n",
		"[bad\n",
		"[codex]\nextra_args = [\"unterminated\"\n",
	} {
		badPath := filepath.Join(dir, "bad.toml")
		if err := os.WriteFile(badPath, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadOverrides(badPath); err == nil {
			t.Fatalf("expected error for invalid TOML:\n%s", bad)
		}
	}
}

func TestDetectWithFakeBinaries(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell stub scripts")
	}

	binDir := t.TempDir()
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("XAI_API_KEY", "")

	writeStub := func(name, body string) string {
		p := filepath.Join(binDir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}

	secretSample := "sk-" + strings.Repeat("a", 24)
	codexBin := writeStub("codex", `
if [ "$1" = "--version" ]; then echo "codex-cli 0.179.0"; exit 0; fi
if [ "$1" = "login" ] && [ "$2" = "status" ]; then echo "Logged in token=`+secretSample+`"; exit 0; fi
if [ "$1" = "doctor" ]; then echo '{"ok":true}'; exit 0; fi
exit 0`)

	claudeBin := writeStub("claude", `
if [ "$1" = "--version" ]; then echo "2.1.354"; exit 0; fi
if [ "$1" = "auth" ] && [ "$2" = "status" ]; then echo '{"loggedIn":false}'; exit 1; fi
exit 0`)

	agyBin := writeStub("agy", `
if [ "$1" = "--version" ]; then echo "agy 1.6.1"; exit 0; fi
if [ "$1" = "login" ] && [ "$2" = "--status" ]; then echo "authenticated"; exit 0; fi
exit 0`)

	sentinel := filepath.Join(binDir, "opencode-auth-called")
	opencodeBin := writeStub("opencode", `
if [ "$1" = "--version" ]; then echo "opencode 2.6.6"; exit 0; fi
if [ "$1" = "auth" ]; then touch "`+sentinel+`"; exit 0; fi
exit 0`)

	geminiBin := writeStub("gemini", `
if [ "$1" = "--version" ]; then echo "gemini 0.74.1"; exit 0; fi
exit 0`)

	grokBin := writeStub("grok", `
if [ "$1" = "--version" ]; then echo "grok 1.0.0"; exit 0; fi
if [ "$1" = "doctor" ]; then echo '{"status":"healthy"}'; exit 0; fi
exit 0`)

	// Create non-empty ~/.grok/auth.json without reading secrets.
	grokDir := filepath.Join(fakeHome, ".grok")
	if err := os.MkdirAll(grokDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(grokDir, "auth.json"), []byte(`{"present":true}`), 0o600); err != nil {
		t.Fatal(err)
	}

	reg := NewRegistry(map[string]Override{
		"codex":    {Binary: codexBin},
		"claude":   {Binary: claudeBin},
		"agy":      {Binary: agyBin},
		"opencode": {Binary: opencodeBin},
		"gemini":   {Binary: geminiBin},
		"grok":     {Binary: grokBin},
	})

	results := reg.DetectAll(context.Background())
	if len(results) != 6 {
		t.Fatalf("expected 6 detect results, got %d", len(results))
	}

	byID := map[string]DetectResult{}
	for _, r := range results {
		byID[r.ID] = r
	}

	// Verify ordering matches Wave 1 then Wave 2.
	if results[0].ID != "codex" || results[5].ID != "grok" {
		t.Fatalf("unexpected DetectAll ordering: %+v", results)
	}

	if got := byID["codex"]; !got.Installed || got.AuthStatus != AuthOK || !strings.Contains(got.AuthDetail, "doctor ok=true") {
		t.Fatalf("unexpected codex detect: %+v", got)
	}
	if strings.Contains(byID["codex"].AuthDetail, secretSample) || !strings.Contains(byID["codex"].AuthDetail, "[REDACTED]") {
		t.Fatalf("expected codex detail to redact token, got %q", byID["codex"].AuthDetail)
	}

	if got := byID["claude"]; !got.Installed || got.AuthStatus != AuthUnauthenticated {
		t.Fatalf("unexpected claude detect: %+v", got)
	}

	if got := byID["agy"]; !got.Installed || got.AuthStatus != AuthOK || got.Version != "agy 1.6.1" {
		t.Fatalf("unexpected agy detect: %+v", got)
	}

	if got := byID["opencode"]; !got.Installed || got.AuthStatus != AuthUnknown {
		t.Fatalf("unexpected opencode detect: %+v", got)
	}
	if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
		t.Fatalf("opencode Detect must not execute interactive 'opencode auth'")
	}

	if got := byID["gemini"]; !got.Installed || got.AuthStatus != AuthUnknown {
		t.Fatalf("unexpected gemini detect without key: %+v", got)
	}
	t.Setenv("GEMINI_API_KEY", "test-value-not-printed")
	gemAdp, _ := reg.Get("gemini")
	gemRes := gemAdp.Detect(context.Background())
	if gemRes.AuthStatus != AuthOK || strings.Contains(gemRes.AuthDetail, "test-value-not-printed") {
		t.Fatalf("unexpected gemini detect with key: %+v", gemRes)
	}

	if got := byID["grok"]; !got.Installed || got.AuthStatus != AuthOK || !strings.Contains(got.AuthDetail, "doctor status=healthy") {
		t.Fatalf("unexpected grok detect: %+v", got)
	}

	missingAdp := newCodexAdapter(Override{Binary: filepath.Join(binDir, "does-not-exist")})
	missingRes := missingAdp.Detect(context.Background())
	if missingRes.Installed || missingRes.AuthStatus != AuthUnknown {
		t.Fatalf("unexpected missing binary detect: %+v", missingRes)
	}
}
