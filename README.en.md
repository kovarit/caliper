<div align="center">

<a href="#on-the-back-of-the-caliper"><img src="docs/assets/wordmark.svg" width="224" height="60" alt="Caliper"></a>

**Collaborate when needed. Ship with evidence.**

Caliper is a lightweight toolkit for collaborative software development in Herdr.<br>
**You can start with Codex alone.** Choose `gpt-only` to run Codex in both the coordinator and worker panes.

[![CI](https://github.com/kovarit/caliper/actions/workflows/sanitize-gate.yml/badge.svg)](https://github.com/kovarit/caliper/actions/workflows/sanitize-gate.yml) [![Release](https://img.shields.io/github/v/release/kovarit/caliper?label=release&color=168673)](https://github.com/kovarit/caliper/releases) [![MIT](https://img.shields.io/badge/license-MIT-486575)](LICENSE)

[简体中文](README.md) · **English**

[Quick start](#quick-start) · [Features](#features) · [Roles](#how-it-works) · [FAQ](#faq) · [Handbook in Chinese](docs/USAGE.md)

</div>

![Three independent examples. The coordinator gets caller information before requesting a design, can run review and verification in parallel after implementation, and requests a fix and a retest when a check fails.](docs/assets/workflow.en.svg)

**The animation cycles through three independent examples.** The coordinator can complete and verify a task alone or bring in other roles as needed. It resolves dependencies first. Independent work can run in parallel when project rules allow. Each role returns evidence to the coordinator for the final check.

## Features

Herdr uses `hc` to launch terminals and exchange messages and files. Caliper supplies [coordinator instructions](skills/caliper/SKILL.md), the [project init skill (`/caliper-init`)](skills/caliper-init/SKILL.md), [role descriptions](roles/) and [launch templates](herdr-templates/).

| Task | Coordinator alone | With other panes |
|---|---|---|
| Change a shared API | Check the signature and known callers | A researcher traces other callers while a reviewer checks compatibility independently. |
| Edit two modules | Edit and test each in turn | Split files between workers and isolate writes with `git worktree` if needed. |
| Investigate an intermittent bug | Build a minimal reproduction | A reviewer traces the trigger while a verifier reproduces the bug and returns logs. |

## Quick start

Install **Herdr Core, `hc` and Codex CLI**. On Windows, Git for Windows provides the required `sh.exe`. [Prerequisites](docs/USAGE.md#1-环境准备)

### 1. Install

Run the command for your platform and choose **`gpt-only`**.

**Windows · PowerShell**

```powershell
irm https://raw.githubusercontent.com/kovarit/caliper/main/install.ps1 | iex
```

**macOS / Linux · Bash**

```bash
curl -fsSL https://raw.githubusercontent.com/kovarit/caliper/main/install.sh | bash
```

These commands download and run the installer from `main`. To use a local checkout, run [`.\install.ps1`](install.ps1) or [`./install.sh`](install.sh) from the repository root.

### 2. Start the coordinator

Open a fresh Herdr terminal in your project. Run `hc templates`, look for `codex-search`, then start the coordinator.

```bash
codex --no-daemon
```

With `--no-daemon`, Codex inherits the terminal ID that Herdr sets in `HC_TERMINAL_ID`. You can leave it untouched.

### 3. Try a read-only task

Send this to the coordinator.

```text
Use codex-search to inspect this repository read-only. Which checks must I run
before committing? Cite each command and its source file. Flag any missing
instructions. Leave files untouched and do not run tests.
```

A research pane opens. The coordinator returns commands and source locations or reports that it found no explicit rules. [Full installation checks](docs/USAGE.md#3-验证安装与首次协作)

### 4. Initialize project `AGENTS.md` (optional)

In a new repository—or when auditing an existing `AGENTS.md`—send:

```text
/caliper-init
```

In Codex you can also invoke `$caliper-init`. The coordinator inspects build/test entry points, high-risk paths, and `AGENTS.override.md` conflicts read-only, drafts lean, cross-agent rules with clear approval boundaries (or a minimal audit diff), and **shows a preview for your approval before writing**.

## Why test B?

A and B share a send function. **Only A should retry once after a timeout.** Force the first request from each module to time out and count all send attempts.

![Expected send counts. A shared retry gives A 2 and B 2. Retrying only in A gives A 2 and B 1.](docs/assets/retry.en.svg)

**These are predictions, not measurements.** With a retry in the shared function, both modules send twice. With the retry at A’s call site, A sends twice and B sends once. Testing A alone would pass either way.

## How it works

**When can work run in parallel?** If retry placement depends on who calls the send function, identify the callers first. If the interface constraints are already clear, the architect can compare options while the researcher traces callers.

Once the change is ready, review and verification can run in parallel on **the same revision** if project rules allow it and neither check interferes with the other. The reviewer traces paths that could make B retry. The verifier counts actual sends.

| Role | Question | Deliverable |
|---|---|---|
| [Researcher](roles/researcher.md) | Who calls the send function? | Call sites and affected modules |
| [Architect](roles/architect.md) | Where should retries live? | Design options and compatibility constraints |
| [Engineer](roles/engineer.md) | How can we limit retries to A? | Patch and focused tests |
| [Reviewer](roles/reviewer.md) | Could any other path cause B to retry? | Trigger conditions and code references |
| [Verifier](roles/verifier.md) | How many requests did each module send? | Reproduction steps, observed counts and coverage gaps |

**What if B sends twice?** The coordinator confirms the trigger and arranges a fix. The team then reviews the affected paths and tests both A and B again on the corrected version. The coordinator reports the [evidence for acceptance](skills/caliper/references/verification.md) and explains what remains unverified and why.

## Engineering evidence

Run these offline checks from the repository root to verify template integrity, role permissions, installer rollback and read-only Git restrictions.

```bash
python scripts/check_kit_integrity.py
python tests/roles.py
python tests/install-rollback.py
python tests/git-permissions.py
```

Try [12 engineering scenarios](benchmarks/cases.md) across [three comparison groups](benchmarks/README.md). Compare elapsed time, human interventions, missed defects and false positives.

## FAQ

<details>
<summary>Can I add other models later?</summary>

Yes. Run the installer again and choose a [profile](docs/USAGE.md#22-选择能力) that supports Gemini through Antigravity, Claude Code or Grok.

</details>

<details>
<summary>Can the verifier write files?</summary>

`codex-verify` can write authorized build artifacts and temporary files. For read-only code inspection, use `codex-search`.

</details>

<details>
<summary>What should I check before switching coordinators?</summary>

Use `git status --short` and `hc ls --json` to check pending edits and pane ownership. When the old coordinator exits, child panes launched without `--outlive-parent` exit too. [Handoff instructions](docs/USAGE.md#原生派工回执与文件传递)

</details>

## Caliper v3 (Preview · In Development)

Caliper v3 introduces a vendor-agnostic Swarm orchestration control plane built on `herdr-core` (OpenRPC `1.3.2`) as a single Go binary, paired with a thin read-only Herdr App GPUI Mod. See [RFC: Caliper v3 Swarm Architecture](docs/RFC-v3-swarm.md) for details. **`v2.1.2` remains the released installer baseline** until v3 live verification completes.

```bash
go build -o caliper ./cmd/caliper
./caliper doctor
./caliper setup
./caliper start
./caliper ui
```

- **Multi-CLI adapters**: **Wave 1** (`codex`, `claude`, `agy`, `opencode`) and **Wave 2** (`gemini`, `grok`).
- **Herdr App visualization**: [`herdr-mod/caliper-swarm/`](herdr-mod/caliper-swarm/) provides read-only, click-to-jump `Board` / `Members` / `Graph` (`Hive` + `Mentions`) views.

## Documentation and resources

| Goal | Start here |
|---|---|
| Manage your installation | [Configuration and version pinning](docs/USAGE.md#2-安装切换与升级) · [Upgrades and removal](docs/USAGE.md#23-原地升级与卸载) |
| Try it on a project | [AGENTS.md starter templates](skills/caliper/references/agents-templates.md) · [Firmware example](examples/AGENTS.embedded.example.md) · [Web example](examples/AGENTS.webapp.example.md) · [Sample tasks](docs/USAGE.md#7-直接给主控的任务示例) |
| Explore coordinator instructions | [Delegation & remote](skills/caliper/references/delegation.md) · [Native coordination](skills/caliper/references/collaboration.md) · [Briefs](skills/caliper/references/briefs.md) · [Methods](skills/caliper/references/methods.md) · [Verification](skills/caliper/references/verification.md) |
| Contribute | [Guide](CONTRIBUTING.md) · [Repository rules](AGENTS.md) · [Tests](tests/) · [Changelog](CHANGELOG.md) · [MIT license](LICENSE) |

## On the back of the caliper

<img src="docs/assets/caliper.svg" alt="A terminal prompt between the jaws" width="64" align="left">

**Range**　From one typo to a bug hunt across several models.<br>
**Resolution**　One test case that changes the answer.<br>
**Calibration**　Replace “should be fixed” with “here’s how to reproduce it.”
