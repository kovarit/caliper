<div align="center">

<a href="#卡尺的背面"><img src="docs/assets/wordmark.svg" width="224" height="60" alt="Caliper"></a>

**按需协作，凭证据交付。**

Caliper 是为 Herdr 打造的轻量级软件开发协作工具包。<br>
**在 Herdr 里，只用 Codex 就能开始。** 选择 `gpt-only`，主控和子窗都用 Codex。

[![CI](https://github.com/kovarit/caliper/actions/workflows/sanitize-gate.yml/badge.svg)](https://github.com/kovarit/caliper/actions/workflows/sanitize-gate.yml) [![Release](https://img.shields.io/github/v/release/kovarit/caliper?label=release&color=168673)](https://github.com/kovarit/caliper/releases) [![MIT](https://img.shields.io/badge/license-MIT-486575)](LICENSE)

**简体中文** · [English](README.en.md)

[快速开始](#快速开始) · [核心能力](#核心能力) · [角色分工](#工作原理与角色分工) · [常见问题](#常见问题) · [使用手册](docs/USAGE.md)

</div>

![三个独立示例。方案调研时，主控先查清调用方，再请架构评估方案。功能开发后，审查和验证可并行回报。发现缺陷时，主控安排修复并复验。](docs/assets/workflow.svg)

**图中轮播三个独立的协作示例。** 主控可以直接完成并验证任务，也可以按需派工。工作有依赖时先确认前提，互不干扰时可按项目规则并行推进。各角色向主控回传证据，由主控核对最终结果。

## 核心能力

Herdr 通过 `hc` 启动终端、传递消息和文件。Caliper 提供[主控指引](skills/caliper/SKILL.md)、[项目初始化 Skill（`/caliper-init`）](skills/caliper-init/SKILL.md)、[角色说明](roles/)和[启动模板](herdr-templates/)。

| 任务 | 主控直接处理 | 需要协作时 |
|---|---|---|
| 修改公共接口 | 核对签名和已知调用方 | 调研窗口追踪其他调用方，审查窗口独立检查兼容性 |
| 同时修改两个模块 | 依次修改并测试 | 按文件分工，必要时用 `git worktree` 隔离写入 |
| 排查偶发故障 | 构造最小复现用例 | 审查窗口追踪触发条件，验证窗口独立复现并回传日志 |

## 快速开始

准备好 **Herdr Core、`hc` 和 Codex CLI**。Windows 还需 `sh.exe`，可随 Git for Windows 安装。[环境要求](docs/USAGE.md#1-环境准备)

### 1. 安装

按系统运行一条命令，选择 **`gpt-only`**。

**Windows · PowerShell**

```powershell
irm https://raw.githubusercontent.com/kovarit/caliper/main/install.ps1 | iex
```

**macOS / Linux · Bash**

```bash
curl -fsSL https://raw.githubusercontent.com/kovarit/caliper/main/install.sh | bash
```

命令会下载并执行 `main` 分支的安装脚本。使用本地版本时，在仓库根目录运行 [`.\install.ps1`](install.ps1) 或 [`./install.sh`](install.sh)。

### 2. 启动主控

在 Herdr 新终端中进入目标项目。运行 `hc templates`，确认有 `codex-search`，再启动主控。

```bash
codex --no-daemon
```

`--no-daemon` 让 Codex 继承 Herdr 设置的窗口 ID（`HC_TERMINAL_ID`），无需手动记录或填写。

### 3. 试一次只读调研

把这段话发给主控。

```text
请用 codex-search 只读检查这个仓库。提交前必须跑哪些检查？
列出命令和依据的文件位置。没有明确规定的请标明，先别改文件或运行测试。
```

调研子窗启动后，主控会汇总命令和出处，或说明未找到明确规定。[完整安装检查](docs/USAGE.md#3-验证安装与首次协作)

### 4. 初始化项目 `AGENTS.md`（可选）

进入新仓库或需要整理现有项目规则时，直接发送：

```text
/caliper-init
```

在 Codex 中也可用 `$caliper-init`。主控会先只读扫描构建、测试入口、高风险路径与 `AGENTS.override.md` 覆盖冲突，按 `AGENTS.md` 规范起草精简、跨 Agent 通用且授权边界清晰的规则（或对已有 `AGENTS.md` 做最小增量体检），**展示草案并经你确认后再写入**。

## 示例：为什么要测 B？

A 和 B 共用发送函数，需求是**只有 A 超时后重试一次**。让两个模块的首次请求分别超时，统计各自的总发送次数。

![预期发送次数。共用层重试时 A 发 2 次、B 发 2 次。仅 A 重试时 A 发 2 次、B 发 1 次。](docs/assets/retry.svg)

**预期值，非实测。** 在共用层重试，A 和 B 都会发 2 次。把重试放在 A 的调用处，A 发 2 次，B 只发 1 次。只测 A，两种实现都会通过。

## 工作原理与角色分工

**什么时候能并行？** 在上面的例子里，如果架构决策取决于谁在调用发送函数，就先查清调用方，再决定在哪里重试。如果接口约束已知，架构可以在调研期间比较方案。

改动完成后，项目规则允许且两项工作互不干扰时，审查和验证可以针对**同一版代码**并行开展。审查追踪可能让 B 重发的路径，验证则实际统计发送次数。

| 角色 | 需要回答的问题 | 交付物 |
|---|---|---|
| [调研](roles/researcher.md) | 谁在调用发送函数？ | 调用位置和影响范围 |
| [架构](roles/architect.md) | 重试逻辑放在哪一层？ | 方案与兼容性约束 |
| [开发](roles/engineer.md) | 如何只让 A 重试？ | 代码改动和针对性测试 |
| [审查](roles/reviewer.md) | B 还有其他路径会触发重试吗？ | 触发条件与代码依据 |
| [验证](roles/verifier.md) | 首次超时后，两个模块各发了几次？ | 复现命令、实测次数和未覆盖场景 |

**如果 B 也发了两次呢？** 主控核对触发条件，安排修复，再针对修复后的版本复查受影响的路径、重测 A 和 B。交付时，主控列出[验收证据](skills/caliper/references/verification.md)，并说明哪些项目未能验证及其原因。

## 工程实践与验证

在仓库根目录运行以下离线检查，覆盖模板完整性、角色权限、安装回滚和只读 Git 限制。

```bash
python scripts/check_kit_integrity.py
python tests/roles.py
python tests/install-rollback.py
python tests/git-permissions.py
```

用 [12 道工程题](benchmarks/cases.md)做[三组对照](benchmarks/README.md)，比较耗时、人工干预次数、漏报和误报。

## 常见问题

<details>
<summary>以后能接入其他模型吗？</summary>

可以。重新运行安装脚本，按[安装档位](docs/USAGE.md#22-选择能力)接入 Gemini（Antigravity）、Claude Code 或 Grok。

</details>

<details>
<summary>验证窗口会写文件吗？</summary>

`codex-verify` 可以写入获准的构建产物和临时文件。只想查代码时可用只读模板 `codex-search`。

</details>

<details>
<summary>换主控前要注意什么？</summary>

先用 `git status --short` 和 `hc ls --json` 核对改动及子窗归属。旧主控退出时，未带 `--outlive-parent` 启动的子窗也会退出。[交接步骤](docs/USAGE.md#原生派工回执与文件传递)

</details>

## Caliper v3（Preview · 开发中）

Caliper v3 正在推进基于 `herdr-core`（OpenRPC `1.3.2`）的厂商中立 Swarm 编排控制面（Go 单二进制）与只读 Herdr App GPUI Mod，详见 [RFC: Caliper v3 Swarm 架构](docs/RFC-v3-swarm.md)。在 v3 完成端到端实机验证并正式发版前，**`v2.1.2` 仍为已发布的安装器基线**。

```bash
go build -o caliper ./cmd/caliper
./caliper doctor
./caliper setup
./caliper start
./caliper ui
```

- **多 CLI 适配器**：**Wave 1**（`codex`、`claude`、`agy`、`opencode`）与 **Wave 2**（`gemini`、`grok`）。
- **Herdr App 可视化**：[`herdr-mod/caliper-swarm/`](herdr-mod/caliper-swarm/) 提供只读观测 + 一键跳转的 `Board` / `Members` / `Graph`（`Hive` + `Mentions`）视图。

## 文档与资源

| 你想做什么 | 从这里开始 |
|---|---|
| 管理安装 | [配置与固定版本](docs/USAGE.md#2-安装切换与升级) · [升级与卸载](docs/USAGE.md#23-原地升级与卸载) |
| 在自己的项目里试用 | [项目规则起步模板](skills/caliper/references/agents-templates.md) · [嵌入式示例](examples/AGENTS.embedded.example.md) · [Web 示例](examples/AGENTS.webapp.example.md) · [任务示例](docs/USAGE.md#7-直接给主控的任务示例) |
| 了解主控如何工作 | [分工与跨机](skills/caliper/references/delegation.md) · [原生协作](skills/caliper/references/collaboration.md) · [简报格式](skills/caliper/references/briefs.md) · [工程方法](skills/caliper/references/methods.md) · [验收与复盘](skills/caliper/references/verification.md) |
| 参与开发 | [贡献指南](CONTRIBUTING.md) · [仓库规则](AGENTS.md) · [回归测试](tests/) · [变更记录](CHANGELOG.md) · [MIT 许可证](LICENSE) |

## 卡尺的背面

<img src="docs/assets/caliper.svg" alt="两只量爪之间藏着终端提示符" width="64" align="left">

**量程**　从改一个拼写，到几个模型一起查一个 Bug。<br>
**最小分度**　一个能让结论改变的测试用例。<br>
**校准方法**　把「应该修好了」换成「你可以这样复现」。
