# Changelog / 变更记录

All notable changes to `caliper` (formerly `herdr-multi-model-kit`) are documented in this file (bilingual: 中文 / English).
本项目的所有重要变更均记录于此文件（中英双语）。

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added / 新增

#### 中文说明 (Chinese)
- **`docs/RFC-v3-swarm.md`**：新增 Caliper v3 厂商中立 Swarm 架构 RFC，明确基于 `herdr-core`（OpenRPC `1.3.2`）的 Go 单二进制控制面与 Herdr App 极薄 GPUI Mod 可视化方案。
- **Go 单二进制 v3 预览**（`cmd/caliper`、`internal/{hc,board,supervisor,worktree,adapter,mcp,orchestrator,setup}`、`embed.go`）：
  - `herdr-core` OpenRPC `1.3.2` 客户端（Unix Socket / Windows Named Pipe / `hc connect` 回退与原生 `argv` 启动）；
  - 扁平 `#seq` 共享留言板与只追加 `events.jsonl`（为 v3.1 时间轴回放预留）；
  - 每场 Swarm 自治的微型监督进程（`caliper supervise`）、Git worktree 隔离与含未跟踪/二进制文件的评审 diff 打包；
  - 6 家 CLI 声明式适配器（Wave 1：`codex` / `claude` / `agy` / `opencode`；Wave 2：`gemini` / `grok`）；
  - stdio MCP Server（`caliper`，`[a-z0-9_]+` 工具名、注解与基于角色的访问控制 RBAC），以及 `setup` / `doctor --json`。
- **`herdr-mod/caliper-swarm/`**：新增只读观测 + 一键跳转的 Herdr App v2 GPUI Mod，提供 `Board`、`Members` 与实时 `Graph`（`Hive` + `Mentions`）视图。
- **跨平台 Go CI 门禁**（`.github/workflows/sanitize-gate.yml`）：新增 `go-v3-engine` 矩阵任务（`ubuntu-latest` / `macos-latest` / `windows-latest`），覆盖 `go vet ./...`、测试（Unix `-race`）与 `go build ./cmd/caliper` 编译校验。

#### English
- **`docs/RFC-v3-swarm.md`**: Added the Caliper v3 vendor-agnostic Swarm architecture RFC covering the `herdr-core` (OpenRPC `1.3.2`) Go single-binary control plane and thin Herdr App GPUI Mod.
- **Go single-binary v3 preview** (`cmd/caliper`, `internal/{hc,board,supervisor,worktree,adapter,mcp,orchestrator,setup}`, `embed.go`):
  - `herdr-core` OpenRPC `1.3.2` client (Unix socket / Windows named pipe / `hc connect` fallback and direct `argv` launch);
  - flat `#seq` shared board and append-only `events.jsonl` (v3.1 timeline replay-ready);
  - per-Swarm micro-supervisor (`caliper supervise`), Git worktree isolation, and review diff bundling;
  - 6-CLI declarative adapters (Wave 1: `codex`/`claude`/`agy`/`opencode`; Wave 2: `gemini`/`grok`);
  - stdio MCP server (`caliper`, `[a-z0-9_]+` tool names, annotations, and RBAC), plus `setup`/`doctor --json`.
- **`herdr-mod/caliper-swarm/`**: Added the read-only, click-to-jump Herdr App v2 GPUI Mod with `Board`, `Members`, and live `Graph` (`Hive` + `Mentions`) views.
- **Cross-OS Go CI job** (`.github/workflows/sanitize-gate.yml`): Added the `go-v3-engine` matrix job (`ubuntu-latest`, `macos-latest`, `windows-latest`) running `go vet ./...`, tests (`-race` on Unix), and `go build ./cmd/caliper`.

## [2.1.2] - 2026-12-19

### 中文说明 (Chinese)
- **对齐 GPT-6.3 Astra / Codex `AGENTS.md` 官方指导**：更新 `skills/caliper-init/SKILL.md`、`skills/caliper/references/agents-templates.md`、`examples/AGENTS.webapp.example.md`、`examples/AGENTS.embedded.example.md` 与仓库 `AGENTS.md`：
  - 将笼统的“改前先问”禁令拆分为“已授权开发/修复任务端到端执行验证”与“只读请求及不可逆/外部副作用动作（提交/推送、生产迁移、刷写实机、扩大范围等）显式硬停顿”，避免触发审批停顿循环；
  - 验收门禁改为按改动范围匹配运行、交付前跑全部适用门禁，减少微小改动引发的过度测试；
  - 去除项目 `AGENTS.md` 中对编排器角色（`Coordinator`/`主控窗`/`caliper`）及特定模板名（`codex-impl-high`）的硬耦合，保持跨 Agent 通用；
  - 在 `/caliper-init` 中新增 `AGENTS.override.md` 覆盖检测与提醒（优先 `$CODEX_HOME`，未设时回退 `~/.codex/`），并在体检模式中补充对冗余散文风格规则、泛化审批禁令与无条件全量测试指令的精简指引，同步 `README.md`、`README.en.md` 与 `docs/USAGE.md`。

### English
- **Aligned `AGENTS.md` guidance with GPT-6.3 Astra / Codex official recommendations**: Updated `skills/caliper-init/SKILL.md`, `skills/caliper/references/agents-templates.md`, `examples/AGENTS.webapp.example.md`, `examples/AGENTS.embedded.example.md`, and the repo `AGENTS.md`:
  - Split blanket "ask before editing any code" prohibitions into end-to-end execution/verification for explicit implementation or fix requests versus explicit hard stops for read-only requests and irreversible or external-effect actions (commits/pushes, production migrations, hardware flashing, scope expansion) to avoid approval-pause loops;
  - Scoped verification gates to match touched paths (with all applicable gates before delivery) to curb over-testing on small edits;
  - Removed orchestrator-role (`Coordinator`/`caliper`) and template-name (`codex-impl-high`) coupling from project `AGENTS.md` rules for cross-agent portability;
  - Added `AGENTS.override.md` precedence detection/warnings (preferring `$CODEX_HOME`, falling back to `~/.codex/`) and audit guidance for trimming prose style rules, blanket edit-approval rules, and unconditional full-suite test instructions to `/caliper-init`, synced with `README.md`, `README.en.md`, and `docs/USAGE.md`.

## [2.1.1] - 2026-12-19

### 中文说明 (Chinese)
- **可选 Antigravity 审查模板升级至 Gemini Helium**：将 `herdr-templates/agy-hydrogen-review.md` 的默认模型由 `gemini-4-hydrogen-high` 切换为 `gemini-helium-high`（保留模板名与 `-InstallHydrogenReview` / `--install-hydrogen-review` 开关以向后兼容，速度更快、思考 token 开销更低且审查覆盖更深）。

### English
- **Upgraded optional Antigravity review template to Gemini Helium**: Switched the default model in `herdr-templates/agy-hydrogen-review.md` from `gemini-4-hydrogen-high` to `gemini-helium-high` (retaining the template name and `-InstallHydrogenReview` / `--install-hydrogen-review` flags for backward compatibility, improving latency, thinking-token efficiency, and review depth).

## [2.1.0] - 2026-12-18

### 中文说明 (Chinese)
- **新增 `/caliper-init` 项目初始化与体检 Skill**：新增轻量伴随 Skill（`skills/caliper-init/SKILL.md`，随安装器同步安装/卸载/回滚至 `~/.agents/skills/caliper-init/`），支持在 Antigravity（`/caliper-init`）与 Codex（`$caliper-init` / `/caliper-init`）中一键只读扫描当前仓库，按 `AGENTS.md` 开放规范起草精简规则（目标 40–100 行、硬上限 `<= 150` 行且 `<= 12 KB`、硬红线 `<= 15` 条、零编造命令、零绝对本机路径、禁止混入本机全局个人偏好、先确认再写入），对已有 `AGENTS.md` 自动进入最小增量体检模式。
- **安装 / 卸载安全增强**：`install.ps1` / `install.sh` 通过 `.kit-config` 中的 `INIT_SKILL_SHA256` 校验 `caliper-init/SKILL.md` 归属以保护用户自定义或未托管文件，并为卸载路径补齐全祖先符号链接 / Junction / 硬链接防护与回归测试。

### English
- **Added `/caliper-init` project onboarding & audit skill**: Shipped a lightweight companion skill (`skills/caliper-init/SKILL.md`, installed/uninstalled/rolled back alongside `caliper` at `~/.agents/skills/caliper-init/`) invocable via `/caliper-init` in Antigravity and `$caliper-init` / `/caliper-init` in Codex. It inspects a repository read-only and drafts or minimally audits a standards-compliant `AGENTS.md` (target 40-100 lines, hard cap `<= 150` lines and `<= 12 KB`, `<= 15` invariants, verified commands only, zero local user paths or global personal preference leaks, preview before write).
- **Hardened install/uninstall safety**: `install.ps1` and `install.sh` verify `caliper-init/SKILL.md` ownership via `INIT_SKILL_SHA256` in `.kit-config` to preserve modified or unmanaged files, enforce full ancestor symlink/junction and hard-link checks during uninstall, and normalize installed skill line endings to LF.

## [2.0.1] - 2026-12-18

### 中文说明 (Chinese)
- **后台命令证据保护**：在 `SKILL.md`、`collaboration.md`、`docs/USAGE.md` 与双语 README 中明确区分两类后台任务——需要读取日志/告警数/测试细节时不加 `--rm`（`hc wait <name>` → `hc read <name>` → `hc rm <name>`），仅需退出码或已有日志落盘时再使用 `--rm`。
- **`git worktree` 回写与换窗交接规范补强**：明确 `git worktree add --detach ... HEAD` 不继承主目录未提交改动，改用 `git diff --binary HEAD` 写入临时补丁文件并兼顾未跟踪文件与空补丁保护；交接改用 `hc ls --json` 核对 `parent`/`cwd` 归属、明确 `die_with_parent`/`--outlive-parent` 生命周期约束与 `UNVERIFIED` 标记，并补齐 Codex 主控（`codex --no-daemon`）开窗示例。
- **回报兜底、补回车约束与自定义脚本保护**：补齐 `notes = false` 兜底说明及 Windows 单次补回车前的草稿/弹窗核验与事后状态确认；`install.ps1` / `install.sh` 升级时改为仅按已知 8 个退役脚本名精准清理，保留用户在 `~/.agents/skills/caliper/scripts/` 放入的自定义文件（目录清空后自动删除空目录）。

### English
- **Preserve background command output**: Clarified in `SKILL.md`, `collaboration.md`, `docs/USAGE.md`, and both READMEs to omit `--rm` whenever logs, warning counts, or test output must be read (`hc wait <name>` -> `hc read <name>` -> `hc rm <name>`), reserving `--rm` for exit-code-only checks or externally logged builds.
- **Hardened `git worktree` and handoff guidance**: Documented that `HEAD` excludes uncommitted edits in the main checkout, switched patch capture to `git diff --binary HEAD` into a temporary file with empty-patch and untracked-file checks, tightened handoff ownership via `hc ls --json` (`parent`/`cwd`), `die_with_parent`/`--outlive-parent` lifetime rules, and `UNVERIFIED` marking, and added a `codex --no-daemon` tab example.
- **Fallback reporting, Windows Enter safety & custom script protection**: Added `notes = false` fallback and stricter Windows single-Enter verification (draft/dialog check + post-Enter state check); updated `install.ps1` and `install.sh` to prune only the 8 known retired wrapper filenames, preserving any custom user files in `~/.agents/skills/caliper/scripts/` and removing the directory only when empty.

## [2.0.0] - 2026-12-18

### 中文说明 (Chinese)
- **破坏性精简**：退役重复包装原生 `hc` 与 Git 的辅助脚本（`hc-spawn.{ps1,sh}`、`hc-send.{ps1,sh}`、`hc-handoff.{ps1,sh}`、`hc-scope.py`）以及内置 `herdr-ui/` 只读面板、`scripts/hc-report.py` 与 UI 安装选项（`-InstallHerdrUI` / `-NoHerdrUI`、`--install-herdr-ui` / `--no-herdr-ui`），全面回归 Herdr 原生 `hc run/send/put/wait`、`herdr-app do tab.new` 与 Git 原生 `git worktree`。
- **原生协作与角色增强**：全部 5 份共享角色说明（`roles/*.md`）补齐原生 `<hc ... reach="...">` 主动回报指引；将 `skills/caliper/references/` 从 18 份碎片文档收敛为 6 份高密度手册，补全慢命令后台卸载（`hc run --bg --rm`）、`hc put` 传简报、Windows ConPTY/Codex 停框单次回车恢复、`--on <machine>` 跨机协作与返工复盘沉淀。
- **安装器升级**：`install.ps1` / `install.sh` 支持 `-CodexMainModel default` / `--codex-main-model default`（及调研模型 `default`）省略 `-m` 以继承本机 `~/.codex/config.toml`；升级时自动清理旧版 `scripts/` 与旧版包装脚本放行规则，并将 `put`、`keep` 加入受管 `hc` 协作白名单。

### English
- **Breaking simplification**: Retired redundant `hc` and Git wrapper scripts (`hc-spawn.{ps1,sh}`, `hc-send.{ps1,sh}`, `hc-handoff.{ps1,sh}`, `hc-scope.py`) alongside the bundled `herdr-ui/` read-only summary mods, `scripts/hc-report.py`, and installer UI flags (`-InstallHerdrUI` / `-NoHerdrUI`, `--install-herdr-ui` / `--no-herdr-ui`), standardizing directly on native `hc run/send/put/wait`, `herdr-app do tab.new`, and `git worktree`.
- **Native coordination & role upgrades**: Updated all 5 shared roles (`roles/*.md`) to report results/blockers via native `<hc ... reach="...">` tags; consolidated `skills/caliper/references/` from 18 fragmented files into 6 high-density guides covering slow-command offload (`hc run --bg --rm`), `hc put` briefs, Windows ConPTY/Codex unsubmitted-paste recovery, remote `--on <machine>` workflows, and rework lessons.
- **Installer upgrades**: Added `default` model support to `install.ps1` / `install.sh` to omit `-m` and inherit `~/.codex/config.toml`; upgrades prune retired `scripts/` and legacy wrapper allowlist rules while adding `put` and `keep` to managed `hc` rules.

## [1.4.0] - 2026-12-18

### 中文说明 (Chinese)
- 修复新建和续发误报成功。交接摘要只显示前 15 条 Git 状态记录并注明省略数量。没有主控 ID 时排除工作目录未知的子窗。
- 主控可直接完成任务，按依赖和风险引入调研、架构、实现、审查或验证。支持按需查阅工程方法、复用项目 Skill、调整进行中的分工及核对不同结论。新增 12 个协作对照场景。
- 安装时将共享角色说明合入各自的 Herdr 模板，保留原模板名和四种档位。新增 `codex-verify` 用于授权范围内的执行验证。
- 默认在原目录工作。`--whitelist` 可选，仅配合 `--isolate` 才创建副本。`hc run` 一并传入标签，`hc-send --guide` 补充当前任务，`--wait` 使用原生等待。启动未确认时检查 `hc read`，不再自动补按回车或轮询。
- 收紧可选 Git 自动放行规则，移除旧版套件的宽泛 Git 授权。安装或升级出错时尝试恢复修改前的文件。
- 新增可选的 Herdr 只读协作摘要。状态栏和单页侧栏按主控会话展示分工、阻塞与文件范围，保留窗口导航和文本预览。移除试验版的固定流水线、任务控制、Git 写入、验收执行和交接操作。
- 摘要按任务、协作窗口和最近报告分组。状态栏用圆点和文字区分状态，上报时间显示本地时分，悬停可查完整时间。只读预览优先显示文件名与行号。
- 新装默认关闭 UI，升级继承偏好。主控可用 `hc-report.py` 按工作树和会话发布带时间的审查与验收记录。面板不再从窗口空闲或部分退出码推断整体验收结果。
- `hc-spawn` 通过 `hc run --label` 在启动时传入 `caliper.role` 和 `caliper.tier`。指定文件清单时附加 `caliper.whitelist`，生成简报文件时附加 `caliper.brief`。
- 更新中英文首页、安装说明和可复跑的交接案例。macOS 安装回归使用临时目录的物理路径；Windows PowerShell 脚本显式加载内置模块并禁用全量模块自动发现以消除派工与安装卡顿，回滚测试忽略 PowerShell 启动缓存。

### English
- New and follow-up dispatches reject unconfirmed starts. Handoff snapshots show the first 15 Git status entries and count any omissions. Without a lead ID, panes with an unknown working directory are excluded.
- Leads can work directly and bring in help as dependencies and risk warrant. Added on-demand methods, project skill reuse, live coordination, evidence-based synthesis and 12 comparison scenarios.
- Installers compose shared role instructions into standalone Herdr templates for all four profiles. Existing names remain available. `codex-verify` runs authorized acceptance checks.
- Workers edit in place by default. `--whitelist` is optional. Use `--isolate` with a file list for a separate copy. `hc run` sets labels at launch. `hc-send --guide` steers an active turn and `--wait` uses native waiting. Inspect an unconfirmed launch with `hc read`. Removed polling and automatic Enter retries.
- Restricted optional Git permissions, migrated earlier Caliper rules and added rollback on installation or upgrade errors.
- Added an optional read-only Herdr summary with a status bar, a single panel scoped to the coordinator, terminal navigation and text previews. Removed the experimental pipeline, terminal controls, Git writes, check runner and handoff actions from the UI.
- The drawer groups the task, terminals and latest report. Status dots have text labels. Report times use local hours and minutes with the full timestamp on hover. Read-only previews put the file name and line number first.
- New installations leave the UI off and upgrades preserve the saved choice. `hc-report.py` publishes timestamped review and verification snapshots per worktree and session. The panel no longer infers acceptance from idle terminals or a subset of checks.
- `hc-spawn` passes `caliper.role` and `caliper.tier` at launch with `hc run --label`. It adds `caliper.whitelist` when given a file list and `caliper.brief` when it writes a brief file.
- Updated both READMEs, installation instructions and the reproducible handoff example. The macOS installer test uses the physical temporary directory. Windows PowerShell scripts explicitly import inbox modules with module auto-loading disabled to prevent discovery stalls, and rollback tests ignore PowerShell's startup cache.

## [1.3.0] - 2026-12-17

### 中文说明 (Chinese)

#### 新增与增强 (Added & Changed)
- **老用户零交互静默升级**（`install.ps1`、`install.sh`）：首次安装自动将档位、模型与集成选项保存至 `~/.agents/skills/caliper/.kit-config`；后续重跑安装器自动复用上次配置跳过全部交互问答直接原地升级（传入 `-Reconfigure` / `--reconfigure` 可随时重新走向导）。
- **Codex CLI `>= 0.176.0` 自动触发补齐**（`install.ps1`、`install.sh`、`references/*-agents-template.md`）：针对 Codex `>= 0.176.0` 默认隐藏 skill `description` 的特性，在 `gpt-only`（或 `-SetupCodexAgents` / `--setup-codex-agents`）提供可选、幂等、可卸载的 `~/.codex/AGENTS.md` 3 行受管触发块（`<!-- caliper:start/end -->`），并同步强化项目 `AGENTS.md` 起步模板中的显式路径触发语句。
- **宿主原生 Subagent vs `hc` 子窗边界与 `hc` 原生原语**（`skills/caliper/SKILL.md`、`references/brief-reviewer.md`、`scripts/hc-handoff.{ps1,sh}`）：明确同厂轻量只读优先走宿主原生 Subagent、跨厂商异构/独立写沙箱/分屏盯屏走 `hc` 子窗；引入 `hc wait --children all` 零轮询并行收口与 `hc label` 角色标记（交接快照自动展示 labels）；要求净室审查前显式纳入新建未跟踪文件（`git add -N` 或清单）防止 `git diff` 漏审。
- **简报与交接文件工作区内聚 + 精准回车补发**（`scripts/hc-spawn.{ps1,sh}`、`hc-send.{ps1,sh}`、`hc-handoff.{ps1,sh}`）：在 Git 仓库内优先落盘到 `<repo>/.git/caliper-briefs/` 与 `caliper-handoffs/`（工作区内且天然不污染 Git，消除只读/工作区沙箱跨目录读取风险）；将自动补发 `hc keys enter` 严格限定为 `codex-*` 模板/会话，避免误触 `agy` / `claude` / `grok` 弹窗。

---

### English

#### Added & Changed
- **Zero-Prompt Upgrades for Returning Users** (`install.ps1`, `install.sh`): persists selected profile, models, and integration preferences in `~/.agents/skills/caliper/.kit-config` so subsequent upgrades automatically reuse saved settings with zero interactive prompts (pass `-Reconfigure` / `--reconfigure` to re-run the wizard).
- **Codex CLI `>= 0.176.0` Auto-Trigger Support** (`install.ps1`, `install.sh`, `references/*-agents-template.md`): since Codex `>= 0.176.0` omits skill descriptions from the initial list, added an opt-in, idempotent, cleanly uninstallable 3-line managed block (`<!-- caliper:start/end -->`) for `~/.codex/AGENTS.md` in `gpt-only` (or via `-SetupCodexAgents` / `--setup-codex-agents`), and sharpened project `AGENTS.md` starter templates with explicit path triggers.
- **Native Subagent vs. `hc` Pane Boundaries & Native `hc` Primitives** (`skills/caliper/SKILL.md`, `references/brief-reviewer.md`, `scripts/hc-handoff.{ps1,sh}`): clarified when to use host-native read-only subagents vs. Herdr `hc` panes; adopted `hc wait --children all` and `hc label` (surfaced in `hc-handoff`); required including newly created untracked files (`git add -N` or explicit list) before clean-room `git diff` reviews.
- **Workspace-Scoped Brief Spill & Codex-Only Enter Nudge** (`scripts/hc-spawn.{ps1,sh}`, `hc-send.{ps1,sh}`, `hc-handoff.{ps1,sh}`): prefers `<repo>/.git/caliper-briefs/` and `caliper-handoffs/` inside Git repos (avoiding cross-workspace sandbox/permission prompts) and restricts automatic `hc keys enter` retries to `codex-*` panes so other CLIs' trust/permission dialogs are never accidentally confirmed.

## [1.2.2] - 2026-12-17

### 中文说明 (Chinese)
- **更新仓库迁移地址**（`install.ps1`、`install.sh`、`README.md`、`README.en.md`、`docs/USAGE.md`、`CONTRIBUTING.md`）：将远程安装源、徽章与克隆地址统一由 `THonour99/caliper` 更新为 `kovarit/caliper`。

---

### English
- **Updated Repository Slug After Transfer** (`install.ps1`, `install.sh`, `README.md`, `README.en.md`, `docs/USAGE.md`, `CONTRIBUTING.md`): updated remote installer URLs, badges, and clone links from `THonour99/caliper` to `kovarit/caliper`.

## [1.2.1] - 2026-12-17

### 中文说明 (Chinese)
- **Skill 自动触发优化**（`skills/caliper/SKILL.md`）：将 frontmatter `description` 改为按任务类型自动触发（在 Herdr 中进行多文件开发、重构、疑难 Bug 排错、性能优化、架构设计或代码审查时默认自动启用，无需用户显式点名 `caliper`；极小 1~2 行修复、普通构建与只读问答仍自动跳过）。

---

### English
- **Task-Driven Skill Auto-Trigger** (`skills/caliper/SKILL.md`): updated frontmatter `description` so agents automatically activate `caliper` in Herdr for multi-file features, refactors, tricky bug investigations, performance optimizations, architecture design, or code reviews without requiring the user to name `caliper` explicitly (trivial 1-2 line edits, routine builds, and read-only Q&A remain skipped).

## [1.2.0] - 2026-12-16

### 中文说明 (Chinese)

#### 新增与增强 (Added & Changed)
- **任务类型 Playbook 路由与可点名工程原则**（`skills/caliper/references/playbooks.md`、`skills/caliper/SKILL.md`）：新增按需加载的 5 类任务工序路由（Bug 修复 / 重构清理 / 性能体积优化 / 0→1 新功能 / 高不确定性 Arena 对比），并沉淀 4 条可随时点名纠偏的工程原则：`Attack the Premise`（先审前提）、`Subtract Before You Add`（先减后加）、`Prove It Works`（端到端实证）、`Single-Variable Hillclimb`（单变量爬山，未提升即回滚）。
- **净室审查 Deslop 去噪清单与双窗 Arena 盲测 PK**（`skills/caliper/references/brief-reviewer.md`、`brief-implementer.md`）：在净室审查简报中落地 4 项具体 AI slop `P1` 拦截项（静默吞异常 `try/catch`、复述/叙事型废话注释、单次冗余封装或无关格式化、mock 掉被测主体的凑数测试），并新增只读双窗 `Arena Brief` 用于高不确定性设计对比。
- **消灭重复 `UNVERIFIED` 的验证升维触发**（`skills/caliper/SKILL.md`）：在有界自纠正中新增第 4 类触发条件——同类 `UNVERIFIED` 连续出现 `>= 2` 次时，主动提议将人工验证步骤固化为项目内可复跑脚本或 `AGENTS.md` 门禁。

---

### English

#### Added & Changed
- **Task-Type Playbook Router & Named Engineering Principles** (`skills/caliper/references/playbooks.md`, `skills/caliper/SKILL.md`): added an on-demand router covering 5 fixed workflows (Bug Fix, Refactor/Cleanup, Perf/Size Optimization, 0->1 Feature, High-Uncertainty Arena) and 4 mid-task callable principles (`Attack the Premise`, `Subtract Before You Add`, `Prove It Works`, `Single-Variable Hillclimb`).
- **Deslop Review Checklist & Dual-Pane Arena Brief** (`skills/caliper/references/brief-reviewer.md`, `brief-implementer.md`): codified 4 concrete AI-slop `P1` checks in clean-room diff reviews (silent-fallback `try/catch`, obvious/fix-narration comments, single-use wrappers/unrelated formatting churn, mock-away tests) and added a read-only `Dual-Option Arena Brief` for objective side-by-side design comparison.
- **Verification Promotion Trigger for Recurring `UNVERIFIED`** (`skills/caliper/SKILL.md`): extended bounded self-correction so that when the same `UNVERIFIED` gap recurs `>= 2` times, the coordinator proposes promoting the manual check into a repeatable project verification script or `AGENTS.md` gate.

## [1.1.0] - 2026-12-16

### 中文说明 (Chinese)

#### 品牌与架构升级 (Changed & Added)
- **正式更名为 `caliper`**（仓库 `THonour99/caliper`，全局 Skill `skills/caliper` -> `~/.agents/skills/caliper`，Codex 放行规则 `~/.codex/rules/caliper.rules`），脱离上游 `herdr` 名称，建立独立工程套件品牌。
- **平滑向下兼容与自动迁移**（`install.ps1`、`install.sh`）：
  - 新增 `CALIPER_*` 环境变量（`CALIPER_PROFILE`、`CALIPER_REF`、`CALIPER_FAST` 等），同时继续兼容旧 `HERDR_KIT_*` 环境变量；
  - 老用户重装升级时，自动检测并清理旧版 `~/.agents/skills/hc-multi-model-dev` 目录与 `~/.codex/rules/herdr-multi-model-kit.rules`，做到零残留无缝迁移；
  - 三平台 CI（Ubuntu / macOS / Windows）同步加入旧名到 `caliper` 的完整迁移回归测试。

---

### English

#### Changed & Added
- **Renamed to `caliper`** (repository `THonour99/caliper`, global Skill `skills/caliper` -> `~/.agents/skills/caliper`, Codex execpolicy rule `~/.codex/rules/caliper.rules`), establishing a standalone engineering brand independent of `herdr`.
- **Backward-Compatible Auto-Migration** (`install.ps1`, `install.sh`):
  - Introduced `CALIPER_*` environment variables (`CALIPER_PROFILE`, `CALIPER_REF`, `CALIPER_FAST`, etc.) while preserving fallback compatibility for legacy `HERDR_KIT_*` variables;
  - Automatically migrates and removes legacy `~/.agents/skills/hc-multi-model-dev` and `~/.codex/rules/herdr-multi-model-kit.rules` on upgrade and uninstall;
  - Added 3-OS CI migration regression coverage (Ubuntu, macOS, Windows).

## [1.0.2] - 2026-12-16

### 中文说明 (Chinese)

#### 问题修复 (Fixed)
- **老用户重装升级零残留加固**（`install.ps1`、`install.sh`）：
  - 安装前先净空 Kit 托管的 `references/` 与 `scripts/` 子目录并写入 `.kit-version` 标记，防止旧版本改名或删除的文件残留并污染模型上下文；
  - 升级时自动识别并清理历史旧版 Kit 写入的 Antigravity 宽正则白名单，同时 100% 保留用户自定义规则，并将 `install.sh` 白名单统一升级为锚定安全正则；
  - 修复已手动启用 `agy-hydrogen-review.md` 的用户在非 `gpt-only` 档位重装升级时被误删的问题（切至 `gpt-only` 或卸载时仍正常清理）；
  - 检测到升级安装时，末尾明确提示重启已打开的 `agy`/`codex` 会话并检查旧仓库 `AGENTS.md`。
- **临时简报自动滚动清理**（`hc-spawn.{ps1,sh}`、`hc-send.{ps1,sh}`）：每次落盘自动清理 7 天前的历史 `brief-*.md` / `msg-*.md` 临时文件。

#### 文档与测试 (Docs & CI)
- **三平台 CI 新增脏环境升级回归测试**：Ubuntu / macOS / Windows 均验证旧孤儿文件清除、旧规则迁移、自定义规则零丢失及 `agy-hydrogen-review.md` 保留/切换行为。
- **双语 README 改版**：重构 `README.md` 与 `README.en.md` 排版，新增原生 Mermaid 协作流程图、真实会话示范与「安装完立刻做这 3 步」上手引导。

---

### English

#### Fixed
- **Clean-Slate Upgrade Hardening** (`install.ps1`, `install.sh`):
  - Wipes kit-managed `references/` and `scripts/` subdirectories before copying fresh files and records `.kit-version`, ensuring renamed or deleted files from earlier versions never linger;
  - Automatically prunes legacy superseded kit-managed Antigravity allowlist rules while preserving 100% of user custom rules, and upgrades `install.sh` to the anchored v2 regex patterns matching `install.ps1`;
  - Preserves and refreshes opt-in `agy-hydrogen-review.md` during non-`gpt-only` upgrades (still removed cleanly on `gpt-only` switch or uninstall);
  - Prints an explicit upgrade reminder to restart open `agy`/`codex` sessions and review older repository `AGENTS.md` files.
- **Rolling 7-Day Temp Brief Cleanup** (`hc-spawn.{ps1,sh}`, `hc-send.{ps1,sh}`): automatically prunes temp brief files older than 7 days on spill.

#### Docs & CI
- **3-OS Dirty-Upgrade Regression Tests**: Ubuntu, macOS, and Windows CI now verify orphan-file cleanup, legacy allowlist migration, custom rule preservation, and `agy-hydrogen-review.md` lifecycle.
- **README Overhaul**: redesigned bilingual `README.md` & `README.en.md` with native Mermaid workflow diagrams, real session preview, and a 3-step post-install quickstart.

## [1.0.1] - 2026-12-16

### 中文说明 (Chinese)

#### 问题修复 (Fixed)
- **安装器支持按 Release Tag 锁定版本**（`install.ps1`、`install.sh`）：修复远程下载归档写死 `/archive/refs/heads/$Ref` 导致 `HERDR_KIT_REF=vX.Y.Z` / `--ref vX.Y.Z` 404 的问题，现已同时支持分支、`vX.Y.Z` 标签与 Commit SHA。

#### 文档与治理增强 (Docs & Automation)
- **自动发版工作流**：新增 `.github/workflows/release.yml` 与 `scripts/check_release_version.py --extract-notes`，推送 `vX.Y.Z` 标签后自动校验 `VERSION` 并提取中英双语变更说明发布 GitHub Release。
- **双语文档与社区模板**：新增完整英文版 `README.en.md`、精简 `CONTRIBUTING.md`、结构化 GitHub Issue 表单（Bug/功能建议）与 PR 自查清单，并在 `README.md` 补充 Release 徽章与锁版本安装示例。

---

### English

#### Fixed
- **Release Tag Pinning in Installers** (`install.ps1`, `install.sh`): fixed remote archive URLs hardcoded to `/archive/refs/heads/$Ref` (which returned 404 when setting `HERDR_KIT_REF=vX.Y.Z` or `--ref vX.Y.Z`). Installers now cleanly resolve branches, `vX.Y.Z` tags, and commit SHAs.

#### Docs & Automation
- **Automated GitHub Releases**: added `.github/workflows/release.yml` and `scripts/check_release_version.py --extract-notes` to validate `VERSION` and automatically publish bilingual GitHub Releases whenever a `vX.Y.Z` tag is pushed.
- **Bilingual Docs & Community Templates**: added full English `README.en.md`, concise `CONTRIBUTING.md`, structured GitHub Issue forms (Bug Report / Feature Request), PR verification checklist, Release badges, and tag-pinned install examples.

## [1.0.0] - 2026-12-16

### 中文说明 (Chinese)

#### 新增功能 (Added)
- **跨平台交互式安装器**（`install.ps1`、`install.sh`）：支持 Windows PowerShell 5.1/7、macOS 与 Linux 一行远程安装或本地安装；自动探测本机 CLI 并推荐协作方案（`gemini-gpt`、`claude`、`gpt-only`、`grok`）；切换方案时自动清理过期模板；支持 Fast/Standard 档位切换、Windows `Git\usr\bin\sh.exe` 探测与干净卸载（`-Uninstall` / `--uninstall`）。
- **主控端可选一键集成**：
  - **Antigravity CLI 增强**：支持安装 Herdr 侧边栏动态会话标题同步（`agy-title.js` / `agy-title.py`），以及 `hc` 协作指令与只读 `git` 最小放行白名单（修改前自动备份 `settings.json.bak`，`gpt-only` 方案自动跳过不创建 `.gemini`）。
  - **Codex 主控 (`gpt-only`) 增强**：支持写入最小 `hc` 协作放行规则（`~/.codex/rules/herdr-multi-model-kit.rules`，显式排除 `server`/`exec`/`file`），并在卸载时自动清理。
- **9 套标准化 Herdr 模板**（`herdr-templates/`）：统一显式绑定模型、思考档位（全线禁用 `xhigh`）、Fast 优先级、Windows `--no-daemon` 与沙箱/只读权限（`codex-impl`、`codex-impl-high`、`codex-review`、`codex-review-high`、`codex-arch`、`codex-search`、`claude-review`、`agy-hydrogen-review`、`grok-review`）。
- **Herdr 协作辅助脚本**（`scripts/`）：
  - `hc-spawn.ps1` / `hc-spawn.sh`：超长/多行提示词（>300 字符或含换行）自动落盘为临时简报文件，避免 ConPTY 吞回车；内置 3 步 `hc keys enter` 兜底重试，卡死时返回明确退出码 `10`（`[STUCK]`）。
  - `hc-send.ps1` / `hc-send.sh`：支持多轮追问（Turn 2+）的自动落盘、回车自愈与 `--wait`/`-Wait` 等待。
  - `hc-handoff.ps1` / `hc-handoff.sh`：实时采集 Git 状态与活跃 `hc` 子窗生成 ≤15 行跨会话交接快照，支持 `-OpenTab` / `--open-tab` 一键拉起新主控标签页。
- **全局 Skill 与项目规范模板**（`skills/hc-multi-model-dev/`）：精简可控的全局 `SKILL.md`（≤120 行硬上限）、实施/净室审查/根因诊断/爆炸半径预检/交接简报模板、通用与嵌入式 `AGENTS.md` 起手模板，以及完整使用手册（`docs/USAGE.md`）。
- **自动化治理与三平台 CI**：内置 `check_sanitize.py` 脱敏门禁、`check_kit_integrity.py` 完整性防回归检查（零 BOM、`.ps1` 纯 ASCII、`.sh` `100755` 可执行位、模板与 SemVer/Changelog 一致性）、`check_release_version.py` 版本与变更自动判定引擎、`.githooks` 本地钩子，以及覆盖 `ubuntu-latest` / `macos-latest` / `windows-latest` 的 GitHub Actions 矩阵验证。

---

### English

#### Added
- **Cross-Platform Guided Installers** (`install.ps1`, `install.sh`): one-line remote or local installation across Windows (PowerShell 5.1/7), macOS, and Linux; CLI auto-detection and profile selection (`gemini-gpt`, `claude`, `gpt-only`, `grok`); stale-template cleanup on profile switch; Fast/Standard tier toggle; Windows `Git\usr\bin\sh.exe` detection; and clean `--uninstall` / `-Uninstall`.
- **Optional Coordinator Integrations**:
  - **Antigravity CLI**: Herdr sidebar dynamic session title sync (`agy-title.js` / `agy-title.py`) and minimal `hc` + read-only `git` permission allowlist (backs up `settings.json.bak` before editing; auto-skipped for `gpt-only`).
  - **Codex (`gpt-only`)**: minimal `hc` collaboration execpolicy rule (`~/.codex/rules/herdr-multi-model-kit.rules`, explicitly excluding `server`/`exec`/`file`) with clean removal on uninstall.
- **9 Standardized Herdr Templates** (`herdr-templates/`): explicit model, reasoning effort (no `xhigh`), Fast priority tier, `--no-daemon`, and read-only/workspace-write sandbox bindings (`codex-impl`, `codex-impl-high`, `codex-review`, `codex-review-high`, `codex-arch`, `codex-search`, `claude-review`, `agy-hydrogen-review`, `grok-review`).
- **Herdr Orchestration Helper Scripts** (`scripts/`):
  - `hc-spawn.ps1` / `hc-spawn.sh`: auto-spill long/multi-line prompts (>300 chars or multiline) to temp brief files + 3-step `hc keys enter` recovery with explicit `[STUCK]` exit code `10`.
  - `hc-send.ps1` / `hc-send.sh`: turn-aware follow-up message delivery with auto-spill, Enter recovery, and optional `--wait`/`-Wait`.
  - `hc-handoff.ps1` / `hc-handoff.sh`: live Git + active `hc` pane collection into a ≤15-line handoff snapshot with optional `-OpenTab` / `--open-tab` coordinator launch.
- **Global Skill & Reference Templates** (`skills/hc-multi-model-dev/`): bounded `SKILL.md` (≤120 lines), implementer/reviewer/diagnostics/blast-radius/handoff briefs, universal & embedded `AGENTS.md` starter templates, and full guide (`docs/USAGE.md`).
- **Automated Governance & 3-OS CI**: `check_sanitize.py`, `check_kit_integrity.py` (no BOM, pure ASCII `.ps1`, `100755` `.sh` mode, template & SemVer/Changelog validation), `check_release_version.py` (automatic SemVer bump & Changelog decision engine), `.githooks`, and GitHub Actions matrix (`ubuntu-latest`, `macos-latest`, `windows-latest`).
