# RFC: Caliper v3 — 基于 `herdr-core` 的跨 CLI Swarm 编排控制面与 Herdr App 可视化

- **状态**：Draft（待评审）
- **基线版本**：`caliper v2.1.2`（`herdr-core v0.1.23` / OpenRPC `1.3.2` / `herdr-app v0.1.21+`）
- **目标范围**：架构、协议、状态模型、6 家 CLI 适配器、Herdr App Mod 可视化与分阶段实施计划

---

## 1. 背景、目标与已锁定架构决策（D1–D7）

### 1.1 背景与目标

Caliper v2.1.2 已验证了“复用原生 `hc` + 精简角色契约 + `AGENTS.md` 边界”的工程有效性，但仍存在三项结构性限制：

1. **引擎绑定过紧**：6 个基础模板全部绑定 `codex-*`，缺少 Codex 的用户无法起步。
2. **协作靠 LLM 临场拼命令**：`hc run` 回执校验、`first_message` 判定、`git worktree` 补丁同步、无 Shell 只读评审的 Diff 投递都依赖模型手动执行易错命令序列。
3. **运行态缺乏可视化**：后台子窗（`hc run --bg`）对新手而言存在明显“黑盒感”；同时 v1.4 曾尝试 1,958 行 `caliper-deck/main.js` 重型布局并在 22 小时内退役，证明必须严控 UI 边界。

**Caliper v3 目标**：将 `agy /swarm` 式的“协调者 + 共享留言板 + `@mention` 精准唤醒 + 隔离工作区 + 实时蜂巢/连线图”推广到**厂商中立的跨 CLI 层级**——依托 `herdr-core`（`hc`）作为终端与跨机底座，以 **Go 单二进制**承担编排内核与 MCP 控制面，以**极薄 Herdr App 原生 GPUI Mod**承担实时可视化。

### 1.2 明确非目标（Non-Goals）

- **不代理大模型推理 API**：所有 Agent 推理都在 `hc` 窗格里的各家官方 CLI 中执行，零 Token 加价、零私钥托管。
- **不劫持 Herdr App 默认布局**：不覆写或强制替换 `layouts/main.json`。
- **不在 Mod JS 内执行写操作 / Git 合并**：UI 严格保持纯观测 + 一键跳转，防止重演 v1.4 失控。
- **不运行全局常驻 Daemon**：每场 Swarm 自治启停，零空闲资源占用、零端口冲突。
- **不引入 WebView / HTML / Node 运行时依赖**：直接基于 `herdr-app` 内置 QuickJS + GPUI。

### 1.3 已锁定决策（D1–D7）

| 编号 | 维度 | 已锁定方案 |
|---|---|---|
| **D1** | Herdr App 挂载方式 | 独立 Mod 窗格挂载（`pane.split` 右侧分屏 / 标签页 / 浮动窗口），不修改默认 `layouts/main.json`，兼容所有布局且不随 Herdr 更新失效。 |
| **D2** | 可视化视图范围 | MVP 交付完整 3 个 Tab：**`Board`** + **`Members`** + 实时 **`Graph`**（`Hive` 蜂巢视图 + `Mentions` 连线视图）；时间轴历史回放条放 **v3.1**（Day 1 即落盘全量事件流与时间戳，零数据迁移）。 |
| **D3** | 面板交互边界 | **纯观测 + 一键跳转**（点击成员或六边形直接 `peek`/`focus` 对应终端处理审批、按成员过滤留言、查看只读 diff）；创建/合并/杀进程统一走左侧主控或 CLI。 |
| **D4** | 运行态与同步架构 | **零全局常驻**：每场 Swarm 独立扁平状态目录（`board.jsonl` + `events.jsonl` + `snapshot.json`），在 `herdr-core` 内运行一个随 Swarm 启停的微型监督进程（`caliper supervise`），订阅 `hc events` 更新快照并处理 `@mention` 重试；Mod 通过 `watchFolder` 秒级刷新（配定时兜底）。 |
| **D5** | 单二进制实现语言 | **Go**（`go:embed` 内嵌 `roles/`、Skill 与 `herdr-mod/caliper-swarm/`），三平台（Linux/macOS/Windows）秒级交叉编译。 |
| **D6** | 6 家 CLI 与 MCP 策略 | 统一 6 家声明式适配器接口，分两波交付：**Wave 1**（`codex`、`claude`、`agy`、`opencode`，均原生支持 OSC 7501）与 **Wave 2**（`gemini`、`grok`，含非 OSC 7501 状态兜底）；MCP 由 `caliper setup` 幂等托管注册（先备份 `.bak`）+ `claude` 单次 `--mcp-config` 增强 + 纯 CLI 兜底。 |
| **D7** | 仓库演进与落地节奏 | 在当前 `kovarit/caliper` 仓库演进（复用现有 `roles/` 与 `skills/caliper-init/`，兼容 v2 迁移）；先完成本 RFC 评审，再启动 Go 代码与 Herdr Mod 编码。 |

---

## 2. 系统架构与仓库目录规划

### 2.1 总体架构

```mermaid
flowchart TB
    subgraph APP["Herdr App UI 层（复用原生 + 极薄可视化）"]
        L0["Layer 0 · 原生 Herdr App\n侧栏 Agent 树 · OSC 7501 · peek/keep/park · Files/Changes · 通知"]
        MOD["Layer 1 · mods/caliper-swarm/\n纯观测 GPUI Mod（Board / Members / Graph）\nwatchFolder + agents() 融合 · 点击跳转"]
    end

    subgraph STATE["扁平状态目录（每场 Swarm 独立，无子目录）"]
        FILES["meta.json · roster.json · board.jsonl\nevents.jsonl（v3.1 回放源）· snapshot.json（原子替换）"]
    end

    subgraph BIN["caliper Go 单二进制（go:embed 打包 roles/skills/mod）"]
        CLI["CLI 入口\nsetup / doctor / start / swarm / ui"]
        MCP["内置 caliper mcp（stdio）\n仅控制面 · 严格命名与注解 · RBAC"]
        SUP["caliper supervise（per-Swarm 微型监督进程）\n订阅 hc events · @mention 路由与重试 · 停滞检测"]
        WT["Worktree 管理器\nadd --detach / diff --binary / land / safe kill"]
        ADP["声明式适配器注册表\nWave 1: codex/claude/agy/opencode\nWave 2: gemini/grok"]
    end

    subgraph HC["执行底座：herdr-core（hc v0.1.23）"]
        RPC["OpenRPC 1.3.2\nUnix Socket / Windows Named Pipe / hc connect\nterminal.run(argv) · send · wait · put · events.subscribe · doc.*"]
    end

    subgraph PANES["受控 CLI 终端窗格（各家官方订阅）"]
        LEAD["Coordinator（任意已安装 CLI）"]
        W1["Worker 1（如 codex · edit · wt）"]
        W2["Worker 2（如 claude · review · ro）"]
        W3["Worker 3（如 agy/opencode · verify）"]
    end

    MOD -->|"只读读取"| FILES
    MOD -->|"agent.focus / terminal.peek"| L0
    CLI --> WT
    CLI --> ADP
    MCP --> FILES
    MCP --> RPC
    SUP --> FILES
    SUP --> RPC
    ADP --> RPC
    RPC --> PANES
    LEAD -->|"MCP 或 CLI"| MCP
    W1 -->|"MCP 或 CLI"| MCP
    W2 -->|"MCP 或 CLI"| MCP
    W3 -->|"MCP 或 CLI"| MCP
```

### 2.2 仓库目录规划（演进 `kovarit/caliper`）

保留现有 `roles/`、`skills/caliper-init/`、`scripts/` 与门禁体系，新增 Go 工程与 Herdr App Mod 目录：

```text
caliper/
├── cmd/caliper/                 # Go 单二进制入口（main.go + 子命令路由）
├── internal/
│   ├── hc/                      # herdr-core OpenRPC 1.3.2 客户端（Unix socket / Win named pipe / hc connect）
│   ├── board/                   # Swarm 状态目录、文件锁追加 board.jsonl/events.jsonl、原子写入 snapshot.json
│   ├── supervisor/              # per-Swarm 微型监督进程（events 监听、@mention 重试、OSC7501/兜底状态、停滞告警）
│   ├── worktree/                # Git worktree 隔离、含 untracked/binary 的 diff 打包与安全 land
│   ├── adapter/                 # 6 家 CLI 声明式适配器（Wave 1 + Wave 2）+ 用户覆盖加载
│   ├── mcp/                     # stdio MCP Server（server="caliper"，[a-z0-9_]+ 工具名 + 注解 + RBAC）
│   └── setup/                   # 幂等 setup / doctor --json / uninstall / v2 迁移与回滚事务
├── herdr-mod/caliper-swarm/     # Herdr App QuickJS + GPUI 薄 Mod（随二进制 go:embed 分发）
│   ├── mod.json
│   ├── main.js
│   ├── board.js
│   ├── members.js
│   ├── graph.js
│   └── assets/                  # 蜂巢/角色/引擎 SVG 与像素图标
├── roles/                       # 复用：5 类通用角色契约（go:embed，新增角色无需改核心代码）
├── skills/
│   ├── caliper/                 # 主协调精简 Skill（<=120 行，兼容 CLI 兜底）
│   └── caliper-init/            # 复用：项目 AGENTS.md 只读体检与初始化 Skill
├── scripts/                     # 复用：check_kit_integrity.py / check_sanitize.py / check_release_version.py
├── tests/                       # 保留现有离线脚本测试；Go 单测与假 OpenRPC 端到端测试随包放置 (*_test.go)
└── docs/
    └── RFC-v3-swarm.md          # 本文档
```

**打包优势**：通过 `go:embed` 将 `roles/`、`skills/`、`herdr-mod/caliper-swarm/` 编入单个 `caliper` 可执行文件，发布物从千行双端脚本收敛为三平台单二进制（保留现有 `install.sh` / `install.ps1` 仅作可选下载器与 v2 平滑过渡）。

---

## 3. 状态存储、共享留言板与事件协议

### 3.1 扁平状态目录（避免污染 Git 与触发 `watchFolder` 上限）

- Unix：`~/.local/state/caliper/swarms/<swarm-id>/`（尊重 `$XDG_STATE_HOME`）
- Windows：`%LOCALAPPDATA%\caliper\swarms\<swarm-id>\`
- 索引文件：同级 `index.json`（记录活跃 Swarm 列表及所属 `repo_root`、`hc_session`、创建时间，供 Mod 与 `caliper ui` 发现当前项目 Swarm）。
- **扁平化设计**：每个 `<swarm-id>/` 目录内**不建子目录**，仅放 5 个文件，彻底规避 Linux `watchFolder` 对 `> 4,096` 非忽略子目录的拒绝对话与 Git 脏文件污染。

### 3.2 核心文件与 Schema

1. **`meta.json`**：静态/低频元数据

```json
{
  "schema_version": 1,
  "swarm_id": "sw-20261222-order-idem",
  "title": "订单接口幂等键改造",
  "repo_root": "<repo>",
  "base_head": "a1b2c3d",
  "hc_session": "default",
  "supervisor_terminal": "t42",
  "coordinator_member": "coordinator",
  "status": "active",
  "max_workers": 8,
  "created_at": "2026-12-22T02:00:00Z",
  "closed_at": null
}
```

2. **`roster.json`**：成员登记表（单写者：监督进程 / 持锁 CLI）

```json
{
  "members": {
    "coordinator": {
      "role": "lead",
      "engine": "claude",
      "model": "default",
      "permission_mode": "edit",
      "terminal": "t40",
      "workspace_mode": "inherit",
      "worktree_path": null,
      "state": "working",
      "status_source": "osc7501",
      "last_read_seq": 4,
      "last_post_seq": 1,
      "last_error": null,
      "created_at": "2026-12-22T02:00:00Z"
    },
    "api-impl": {
      "role": "engineer",
      "engine": "codex",
      "model": "default",
      "permission_mode": "edit",
      "terminal": "t43",
      "workspace_mode": "worktree",
      "worktree_path": "<worktree-path>",
      "state": "waiting",
      "status_source": "osc7501",
      "last_read_seq": 3,
      "last_post_seq": 2,
      "last_error": null,
      "created_at": "2026-12-22T02:00:05Z"
    }
  }
}
```

3. **`board.jsonl`**：跨进程文件锁追加的共享留言板（`#seq` 严格从 1 单调递增）

```json
{"seq":2,"ts":"2026-12-22T02:04:12Z","from":"api-impl","mentions":["sec-review"],"kind":"done","body":"已完成幂等键中间件与单测，请只读审查。","refs":[1],"evidence":[{"cmd":"go test ./internal/order","target":"worktree:api-impl","exit_code":0,"summary":"12 passed","ts":"2026-12-22T02:04:08Z"}]}
```

- `kind`：`brief` | `update` | `question` | `blocker` | `done` | `verdict` | `system`
- **硬约束**：`evidence[]` 必须携带真实命令、目标、原始 `exit_code` 与时间戳；空值或缺失时 UI 明确显示 `UNVERIFIED`，绝不从终端 `idle` 推算验收通过。

4. **`events.jsonl`**：为 v3.1 时间轴回放预留的只追加事件日志（Day 1 落盘，零迁移）

```json
{"eid":1,"ts":"2026-12-22T02:00:05Z","type":"member_added","member":"api-impl","data":{"role":"engineer","engine":"codex"}}
{"eid":2,"ts":"2026-12-22T02:00:07Z","type":"member_state","member":"api-impl","data":{"from":"starting","to":"working","source":"osc7501"}}
{"eid":3,"ts":"2026-12-22T02:04:12Z","type":"post_created","member":"api-impl","data":{"seq":2,"mentions":["sec-review"],"kind":"done"}}
{"eid":4,"ts":"2026-12-22T02:04:13Z","type":"delivery_ok","member":"sec-review","data":{"seq":2,"terminal":"t44"}}
```

- `type` 枚举：`swarm_init`、`member_added`、`member_state`、`member_switched`、`member_killed`、`worktree_landed`、`post_created`、`delivery_ok`、`delivery_deferred`、`delivery_failed`、`stall_alert`、`swarm_closed`。

5. **`snapshot.json`**：Herdr App Mod 的**单一只读消费目标**（监督进程每次状态变化后通过 `temp + rename` 原子替换）

- 包含：摘要统计、`meta`、聚合 `members[]`、`recent_posts[]`（最近 200 条，完整历史按需读 `board.jsonl`）、`mention_edges[]`（`{from, to, count, last_seq}` 供 `Graph -> Mentions` 直接绘制）、`delivery_queue[]`（挂起/阻塞待投递项）、`evidence_summary`、`event_count`、`updated_at`。
- 并发安全：跨进程写 `board.jsonl`/`events.jsonl` 统一走 `flock`（Unix）/ `LockFileEx`（Windows）短临界区锁；`snapshot.json` 只由监督进程重写（无监督进程时由写方持锁重建）。

---

## 4. `herdr-core` OpenRPC 对接与微型监督进程（`caliper supervise`）

### 4.1 OpenRPC `1.3.2` 客户端（`internal/hc`）

- **连接优先级**：
  1. 本机端点：Unix Socket（`$XDG_RUNTIME_DIR/herdr-core/<session>.sock`，依次回退 `/run/user/<uid>/herdr-core/`、`~/.local/state/herdr-core/<session>/`，兼容 `HC_SOCKET`）；Windows Named Pipe（`\\.\pipe\herdr-core-<alnum USERNAME>-<session>.sock`，通过 `go-winio` 连接）。
  2. 远程或受限回退：`hc connect [--session <S>]` stdin/stdout 桥接。
- **双通道设计**：
  - 控制连接：Plain 行分隔 JSON-RPC 2.0（调用 `terminal.{run,list,get,kill,rm,keep,label,send,wait,put}`、`templates.list`、`file.{read,edit}`、`machine.exec`、`doc.{get,set}`）。
  - 订阅连接：独立连接调用 `events.subscribe`，专用于接收 `event`、`heartbeat`（15 s）与 `missed` 通知；收到 `missed` 或重连后立即调用 `terminal.list` 全量校对。
  - 大文件跨机传输（可选）：需要 `put_chunk` 分块流式传输时启用 Framed 模式（`hello {framed: true}`，9 字节头，单文件上限 8 MiB）。
- **关键工程红利（摆脱 Windows `sh.exe` 强依赖）**：
  - `herdr-core` 模板路径在 `src/api/run.rs` 硬编码 `["sh", "-c", t.command]`，导致 Windows 必须装 Git for Windows 的 `sh.exe`。
  - Caliper v3 **直接通过 OpenRPC `terminal.run` 传入原生 `argv` 数组**，不再依赖 `hc` 模板和 `sh.exe`；同时显式传递 `cwd`（规避 API 默认用 core 进程 cwd 的已知陷阱）。
  - 对仍走 `.cmd`/`.bat` shim 的 CLI（主要是 Windows 下的 `gemini`），适配器强制禁止在 `argv` 中带 `\r`/`\n`/`\0`，长简报一律先经 `terminal.put` 落盘再发单行引导。

### 4.2 终端标签与生命周期

所有由 Caliper 启动的终端统一打上标签，供 `herdr-core` 筛选与 Herdr App 展示：

- `caliper.swarm=<swarm-id>`
- `caliper.member=<member-name>`
- `caliper.role=<lead|researcher|architect|engineer|reviewer|verifier>`
- `caliper.engine=<codex|claude|agy|opencode|gemini|grok>`
- `caliper.supervisor=1`（仅监督进程自身）

生命周期规则：
- 带活跃 `worktree` 的 Worker 与监督进程默认携带 `--outlive-parent`（避免切换主控时子窗被级联误杀）；仅在 `swarm kill` / `swarm close` 时显式清理。
- **零全局常驻退出条件**：当 `meta.json` 状态变为 `closed` 且无活跃待投递消息，或所有登记成员均已退出且超过空闲宽限期（如 10 分钟），`caliper supervise` 自动写入终态事件并优雅退出。

### 4.3 `caliper supervise` 核心职责

1. **状态聚合（OSC 7501 + 兜底）**：
   - 对原生支持 OSC 7501 的 Wave 1 四家（`codex`/`claude`/`agy`/`opencode`），直接以 `status` 事件（`idle`/`working`/`done`/`blocked` + `kind`）驱动 `roster.json` 与 `events.jsonl`（`status_source: "osc7501"`）。
   - 对无 OSC 7501 的 Wave 2 两家（`gemini`/`grok`），结合 `mcp_tool_call` 心跳、`post_created` 与 `hc` 进程存活/输出安静窗口推断状态，显式标记 `status_source: "mcp_fallback"` 或 `"process_fallback"`，不伪造精确语义。
2. **`@mention` 路由与可靠投递**：
   - 监听 `post_created` 事件，解析 `@name`、`@all`（禁止无接收方的占位 `@mention`）。
   - 若目标成员处于 `waiting`/`idle`，通过 `terminal.send` 投递紧凑唤醒指令：`New swarm post #<seq> from <from>. Call swarm_read(since=<last_read_seq>) to process.`（纯 CLI 兜底模式给出等价 `caliper swarm read --since ...`）。
   - 若目标处于 `blocked`（等待权限/确认弹窗）或 `draft_wait` 退避，消息记入 `delivery_queue` 并写 `delivery_deferred` 事件，**严禁盲发 Enter 或 `--force`**；待状态解除或退避窗口到达后再重试（上限与错误明确落盘并触发 `stall_alert`）。
   - 处理 `notes = false` 全局配置差异：不假设 `<hc from=...>` 标签一定存在，唤醒指令本身始终自包含 Swarm ID 与成员名。
3. **停滞检测（替代额外 `@monitor` LLM 窗格）**：
   - 使用确定性 Go 定时器而非消耗 Token 的 LLM 监控员：若所有非 `killed` 成员均处于 `waiting`/`idle` 且仍有未读 `@mention` 或未关闭阻断超过阈值，写入 `stall_alert` 并在 `snapshot.json` 置顶提示，唤醒 Coordinator 一次。

---

## 5. 统一动词：CLI 命令族、内置 `caliper mcp` 与斜杠入口

### 5.1 CLI 命令面

| 命令 | 职责 |
|---|---|
| `caliper setup [--yes] [--reconfigure] [--uninstall]` | 自动探测 `hc` 与 6 家 CLI，幂等写入各家托管 MCP 配置（先备份 `.bak`）、Skill/斜杠入口与最小权限规则；卸载仅清理 Caliper 托管项。 |
| `caliper doctor [--json]` | 无 Token 消耗环境体检：`hc` 存活、OpenRPC 连通性、Herdr App Mod 状态、各 CLI 二进制与登录/配置状态、已知风险提示及单行修复命令。 |
| `caliper start [--lead <engine>] [--no-ui] [task]` | 在当前仓库启动主控（自动补齐 `codex --no-daemon`、`opencode --standalone` 等参数），初始化 Swarm 并默认通过 `herdr-app do pane.split --direction right` 打开 `caliper-swarm` Mod。 |
| `caliper ui [--swarm <id>] [--pane]` | 打开或切换 Herdr App 的 `caliper-swarm` Mod 面板（无 Herdr App 时打印终端摘要 fallback，不强制做双套 UI）。 |
| `caliper swarm init <title>` | 创建状态目录、启动随场 `caliper supervise` 并登记当前终端为 Coordinator。 |
| `caliper swarm status [--swarm <id>] [--json]` | 输出当前 Swarm 快照（成员、状态、worktree、待投递队列、证据摘要）。 |
| `caliper swarm add <name> --role <r> --engine <e> [--model <m>] [--workspace inherit\|worktree] --brief <text\|@file>` | 校验角色/上限、可选创建 `git worktree`、通过适配器调 `terminal.run` 启动子窗、对禁 Shell 审查员自动打包 diff 并 `hc put` 投递。 |
| `caliper swarm post [--kind <k>] [--mention <m>...] <text>` | 持锁写入 `board.jsonl` + `events.jsonl`，触发监督进程精准唤醒。 |
| `caliper swarm read [--since <N>] [--seqs <a,b>] [--json]` | 增量或定点读取留言板，自动推进当前成员 `last_read_seq`。 |
| `caliper swarm wait [--since <N>] [--timeout <sec>]` | 阻塞等待点名消息或成员终态（单次调用返回，不鼓励 LLM 写死循环）。 |
| `caliper swarm switch <name> --engine <e> [--model <m>]` | 配额耗尽或卡住时热切换引擎，保留该成员历史 `#seq` 游标与任务上下文（旧终端安全停机）。 |
| `caliper swarm land <name> [--dry-run]` | 审查 `git status --short`、生成 `git diff --binary HEAD` 补丁、核对 untracked 文件，执行 `git apply --check && git apply` 合回主工作区并记 `worktree_landed`。 |
| `caliper swarm kill <name> [--force]` | 若成员存在未 `land` 的脏 worktree，默认拒绝销毁（除非显式 `--force`）；清理托管终端与临时 worktree。 |
| `caliper swarm close [--force]` | 确认无未合并脏 worktree 后关闭 Swarm、清理托管子窗并通知监督进程优雅退出。 |
| `caliper mcp` | 内置 stdio MCP Server（仅代理控制面，绝不调大模型 API）。 |
| `caliper supervise --swarm <id>` | 内部命令，由 `swarm init` 通过 `hc` 启动，随 Swarm 生命周期自动退出。 |

### 5.2 内置 `caliper mcp` 规范

- **Server 键名**：严格固定为 **`caliper`**（满足 `grok` 禁止数字开头及特殊字符校验）。
- **工具命名**：严格匹配 **`^[a-z0-9_]+$`**（禁止 `.`、`:`、尾 `_`，保证 6 家全部兼容）。
- **工具注解**：所有读工具显式标注 `readOnlyHint: true, destructiveHint: false, openWorldHint: false`；所有写工具显式标注 `destructiveHint` 与 `openWorldHint`（保证 `codex exec` 与 `gemini plan` 不会静默拒调）。
- **成员身份绑定**：启动时通过环境变量 `CALIPER_SWARM_ID`、`CALIPER_MEMBER`、`CALIPER_ROLE` 绑定调用者身份，在 MCP 服务端校验 RBAC，不信任参数自报。

| MCP 工具名 | 注解（RO / Destr） | 允许角色 | 核心参数 | 说明 |
|---|---|---|---|---|
| `swarm_status` | `true` / `false` | 全部成员 | `swarm_id?` | 读取当前 Roster、工作区与待处理投递摘要。 |
| `swarm_read` | `true` / `false` | 全部成员 | `since?`, `seqs?`, `limit?` | 读取留言板并推进本人已读游标。 |
| `swarm_wait` | `true` / `false` | 全部成员 | `since`, `mentions_only?`, `timeout_sec?` | 等待被 `@` 或事件唤醒（超时不报错，返回等待状态）。 |
| `swarm_post` | `false` / `false` | 全部成员 | `kind`, `body`, `mentions?`, `refs?`, `evidence?` | 追加留言板并触发 `@mention` 路由。 |
| `swarm_add` | `false` / `false` | 仅 `lead` | `name`, `role`, `engine`, `model?`, `workspace?`, `brief` | 启动新 Worker（校验 `max_workers` 与职责隔离）。 |
| `swarm_switch` | `false` / `false` | 仅 `lead` | `name`, `engine`, `model?`, `reason` | 保留游标切换 Worker 引擎/模型。 |
| `swarm_land` | `false` / `true` | 仅 `lead` | `name`, `dry_run?` | 校验并把 Worker 的 worktree 改动合回主工作区。 |
| `swarm_kill` | `false` / `true` | 仅 `lead` | `name`, `force?` | 回收终端与已合回的 worktree（脏副本默认拦截）。 |

### 5.3 双入口用户体验与斜杠指令

为避免与 `agy` 内置的 `/swarm` 冲突，并兼容 `codex` 的 `$` 技能前缀，统一采用命名空间 `caliper`：

- **对话内斜杠指令**（由 `caliper setup` 自动写入本机已安装的 CLI 技能目录）：
  - `/caliper`（Codex：`$caliper`）：在当前会话直接担任 Coordinator，按需编排多 CLI Swarm。
  - `/caliper-review`（Codex：`$caliper-review`）：一键打包当前变更（staged + unstaged + untracked），派给**不同于当前主控厂商**的只读审查员并返回 P0/P1。
  - `/caliper-init`（Codex：`$caliper-init`）：复用现有项目 `AGENTS.md` 只读勘察与初始化/体检技能。
- **自动 Diff 投递**：若目标审查员适配器标记 `no_shell_in_readonly: true`（如 `agy --mode plan` 禁 Shell 审查预设），`swarm add` 自动生成 `.diff`（含 untracked 文件清册与受限体积截断提示），通过 `terminal.put` 投递至目标窗格专属目录并在 brief 中写入准确路径。

---

## 6. 六家 CLI 声明式适配器规范

### 6.1 Go `Adapter` 接口

```go
type Mode string // "readonly" | "plan" | "edit" | "verify"

type Capabilities struct {
    NativeOSC7501       bool
    EphemeralMCPFlag    bool
    MCPInReadonly       string // "yes" | "readonly_only" | "allowlist_required" | "risky" | "unverified"
    NoShellInReadonly   bool
    ReadsAgentsMD       bool
    IsCmdShimOnWindows  bool
    SupportsDisableSub  bool
}

type LaunchSpec struct {
    Argv []string
    Env  map[string]string
    Cwd  string
}

type Adapter interface {
    ID() string // "codex" | "claude" | "agy" | "opencode" | "gemini" | "grok"
    Wave() int  // 1 or 2
    Capabilities() Capabilities
    Detect(ctx context.Context) DetectResult           // 二进制路径、版本、无 Token 登录探测
    BuildLaunch(req LaunchRequest) (LaunchSpec, error) // 按 Mode/Model/Effort/MCP 构造原生 argv
    SetupMCP(ctx context.Context, opts SetupOpts) error
    SetupSkill(ctx context.Context, opts SetupOpts) error
    Uninstall(ctx context.Context, opts SetupOpts) error
}
```

支持可选用户覆写文件 `~/.config/caliper/adapters.toml`（仅允许覆盖默认模型、推理档位与额外只读安全参数，避免硬编码追不上 CLI 升级）。

### 6.2 分波兼容性矩阵（基于 `2026-12-22` 官方源码/文档核验）

| 波次 | 引擎 | `readonly` / `plan` 关键参数 | `edit` / `verify` 关键参数 | 防嵌套/隔离参数 | MCP 配置与注入方式 | OSC 7501 | `doctor` 无 Token 探针 | 关键注意事项 |
|---|---|---|---|---|---|---|---|---|
| **Wave 1** | **`codex`** | `--no-daemon --sandbox read-only` | `--no-daemon --sandbox workspace-write` | `--ask-for-approval on-request`, `--strict-config` | `~/.codex/config.toml`（`caliper setup` 托管；`-c mcp_servers` 无 `--ignore-user-config` 行为待实测） | 是 | `codex login status` + `codex doctor --json` | Skill 用 `$caliper`；读工具须标 `readOnlyHint: true`；`--no-daemon` 与 `--remote` 互斥。 |
| **Wave 1** | **`claude`** | `--permission-mode plan --disallowedTools Agent,Edit,Write,NotebookEdit` | `--permission-mode acceptEdits`（或 `default`） | `--disallowedTools Agent` | **原生支持临时注入**：`--mcp-config` + `--strict-mcp-config`；也支持 `~/.claude.json` 托管 | 是 | `claude auth status` + `claude doctor` | v2.1.299 已修 plan 态 MCP 写绕过；无 hook 默认策略待实测；Windows 注意 PS 转义（`#21576`）。 |
| **Wave 1** | **`agy`** | `--mode plan`（可选禁 Shell 评审角色约束） | `--mode accept-edits`（避免商业版缺失 `auto`） | 角色契约 + 权限规则 | `~/.gemini/config/mcp_config.json`（`0600`，`caliper setup` 托管）；`--settings` 注入待实测 | 是 | `agy login --status` + `agy usage --json` | `~/.gemini/config/skills/` 优先级高于 `~/.agents/skills/`；`--mode plan` 下 MCP 放行规则需实测（参考 `shepherdr #1832`）。 |
| **Wave 1** | **`opencode`** | `--standalone` + plan agent 配置 | `--standalone` + build agent 配置 | `--standalone`（防挂载共享服务） | `opencode.json(c)`（`mcp.servers.caliper`，托管写入） | 是 | `opencode auth`（状态码待实测） | V2 Rust `cli-rs` 权限键为 `permissions`/`shell`/`subagent`；`plan` 默认不拦 Shell；`--agent`/`--model` 待实测。 |
| **Wave 2** | **`gemini`** | `--approval-mode plan --skip-trust` | `--approval-mode default`（或 `auto_edit`） | `--allowed-mcp-server-names caliper` | `~/.gemini/settings.json`（托管写入；需 `trust` 或 `--skip-trust`） | **否**（兜底） | 检查二进制 + `GEMINI_API_KEY`/凭据（专有探测待实测） | 消费端免费/Pro/Ultra 已于 `2026-06-18` 结束；Windows npm `.cmd` 禁参数换行，须用 `hc put`。 |
| **Wave 2** | **`grok`** | `--permission-mode plan --sandbox read-only --no-subagents --no-memory` | `--permission-mode default --sandbox workspace --no-subagents` | **`--no-subagents` 必开**（防子 Agent 绕过只读改文件） | `~/.grok/config.toml`（托管写入；`GROK_CONFIG` 过滤 `mcp_servers`） | **否**（兜底） | `grok doctor --json` + `grok mcp doctor --json`（登录态待实测） | 仅针对官方 `xai-org/grok-build`；`--tools`/`--disallowed-tools` 在 TUI 被忽略；工具名禁 `.`/`:`。 |

### 6.3 编码前必做的 5 项真机冒烟核验（消除剩余 `UNVERIFIED`）

1. `codex`（不带 `--ignore-user-config`）下 `-c mcp_servers.caliper=...` 是否稳定生效。
2. `claude --permission-mode plan` 下无 hook 的 `caliper` MCP 读/写工具默认放行与阻断行为。
3. `agy --mode plan` 下 `mcp(caliper/*)` 授权配置及 `--settings` 是否支持 `mcpServers`。
4. `opencode` V2（`cli-rs`）准确的 `--agent` / `--model` / `OPENCODE_CONFIG` / `auth` 非交互检查输出。
5. `grok` 在 Windows 下的 `--sandbox` 实际表现、`grok doctor --json` 是否包含登录状态字段。

---

## 7. Herdr App 可视化 Mod 设计（`herdr-mod/caliper-swarm/`）

严格遵循 D1 / D2 / D3：**独立窗格挂载、MVP 三 Tab（`Board`/`Members`/`Graph`）、纯观测 + 一键跳转、不改 `layouts/main.json`**。

### 7.1 文件与约束

- `mod.json`：`"place": "none"`（不强占默认布局），注册命令面板条目 `Caliper: Open Swarm Board`，可选轻量正则 `link_handlers` 识别 `#<seq>` 与 `sw-...`。
- JS 总量控制在 `< 600` 行，按职责拆分：`main.js`（外壳、Tab 切换、状态加载、定时兜底）、`board.js`（消息流）、`members.js`（成员列表）、`graph.js`（`Hive` + `Mentions` 矢量绘制）。
- 不引入任何跨 Mod `import`、Node API、HTML/CSS、`setTimeout` 或写文件/Git 操作。

### 7.2 数据加载与实时刷新

1. 调用 `exec("caliper", ["swarm", "status", "--json", "--cwd", spaceFolder])` 定位当前项目活跃 `swarm_dir`（同时支持 `props().swarmDir` 直接指定）。
2. 读取 `<swarm_dir>/snapshot.json`，并与 Herdr App 原生 `agents()` / `terminals()` 合并（实时补充 OSC 7501 `since` 耗时、是否 `focused`、是否有待审批弹窗）。
3. 启动 `watchFolder(swarmDir)` 监听变更（保存句柄并在关闭/切换 Swarm 时调用 `watch.cancel()`，避免占满 64 个挂起上限）；同时配轻量的 3 秒焦点刷新兜底（兼容 Linux `watchFolder` 异常及远端空间）。

### 7.3 三个 Tab 与 `gpui-kit` 原生组件映射

| Tab / 区域 | 核心视觉与交互 | `gpui-kit.d.ts` / `herdr.d.ts` 原生 API |
|---|---|---|
| **顶栏 Header** | Swarm 标题、`Live` 呼吸绿点、Tab 计数（`Board N` / `Members N` / `Graph`）、切换 Swarm 下拉 | `div().flex()`、`svg()` / `image()`、原生 `.loop()`/`.spin()` |
| **Tab 1: `Board`** | 按 `#seq` 倒序或正序滚动留言、按成员筛选 chip、`Follow` 自动贴底开关、证据徽章（命令 + `exit_code` / `UNVERIFIED`） | `uniform_list`（虚拟滚动）、`TextView.markdown(.raw_html(false))` |
| **Tab 2: `Members`** | 按 `Working` / `Blocked` / `Waiting` / `Retired` 分组，显示名称、角色、**引擎 + 模型**、worktree 分支、最新 `#seq` 与证据状态；点击跳转终端或弹 peek | `uniform_list` / flex 卡片、`run("agent.focus", {terminal})` 或 `run("terminal.peek", {terminal})` |
| **Tab 3: `Graph`（`Hive`）** | 蜂巢六边形拓扑：顶部状态聚簇六边形（`Working` / `Blocked` / `Done` 计数与引擎像素徽章、溢出 `+N`）+ 下方 `Coordinator` 主六边形与进度（如 `4 of 5 done`）；底部图例（Tasks done / Message just sent / Waiting on） | `PathBuilder.fill()` / `stroke()` + `add_polygon()` + `cx.paint_path()` 绘制六边形与连线；`absolute()` 叠加 `image()`/`svg()` 节点与文本 |
| **Tab 3: `Graph`（`Mentions`）** | 环形/分层节点连线图：按 `mention_edges[]` 的 `count` 决定线宽，虚线箭头表示待投递/等待（`delivery_queue[]`）；点击节点过滤 `Board` 或跳转终端 | `PathBuilder.curve_to()` / `dash_array()` + `cx.paint_path()` + `absolute()` 可点击热点 |

### 7.4 为 v3.1 时间轴回放预留的零成本接口

`graph.js` 和 `board.js` 内部渲染函数统一接收 `(viewState)`，而不直接假设永远是“最新快照”。v3.0 传入 `snapshot.json`；v3.1 只需：
- 在顶栏启用 `Slider` / `SliderState` 播放条（`|<`、`<`、`Play/Pause`、`>`、`Live`、倍速）；
- 增加一个纯函数 `reduceStateAt(events, cursorEid)` 回放 `events.jsonl`（Day 1 已完整落盘，无需修改状态格式）。

**Mod 质量门禁**：每次修改后必须通过 `herdr-app check herdr-mod/caliper-swarm`，并用 `herdr-app shot` 输出实际 PNG 检查布局、配色与浅/深色主题兼容性。

---

## 8. v2.1.2 迁移、工程门禁与分阶段实施计划

### 8.1 从 v2.1.2 平滑迁移

- `caliper setup` 自动识别 `~/.agents/skills/caliper/.kit-config` 与 `herdr-core/templates/.caliper-templates.sha256`：
  - **保留**用户自定义模板、个人 `AGENTS.md` 与 `skills/caliper-init/` 资产（按现有 `INIT_SKILL_SHA256` 校验）；
  - **保留** `settings.json.bak` 备份与原子回滚语义；
  - 提示用户将旧 `codex-*` 静态模板过渡为 `caliper` 适配器，并提供 `caliper setup --uninstall` 精确清理所有 v3 托管项（不触碰用户自有 MCP server）。

### 8.2 测试与 CI 门禁

- **Go 单元与集成测试**（`go test ./...`）：
  - `internal/hc`：内存态 Fake OpenRPC Server，测试重连、`missed`、`terminal.run` 直接 `argv`、Windows Named Pipe 路径拼装。
  - `internal/board`：多协程并发追加 `#seq` 单调性、原子快照、崩溃残行容错与 `events.jsonl` 完整性。
  - `internal/supervisor`：`@mention` 路由、`blocked`/`draft_wait` 退避绝不发 `--force`、非 OSC 7501 状态兜底与停滞告警。
  - `internal/worktree`：临时 Git 仓库端到端测 `add --detach`、binary diff + untracked 文件合回、冲突拦截、`kill` 保护脏 worktree。
  - `internal/mcp`：校验所有工具名匹配 `^[a-z0-9_]+$`、读工具均标 `readOnlyHint: true`、非 `lead` 调管理类工具被拒绝。
- **跨平台 CI**：在 `.github/workflows/sanitize-gate.yml` 中增加 `ubuntu-latest` / `macos-latest` / `windows-latest` 三平台 `go test` 与 `go build` 验证；保留现有 `scripts/check_kit_integrity.py`、`scripts/check_sanitize.py --all --check-git-author`、`scripts/check_release_version.py`；若 CI 具备 `herdr-app` 则附带 `herdr-app check`。

### 8.3 分阶段实施路线

| 阶段 | 交付内容 | 完成标准 |
|---|---|---|
| **Phase 0 · 冒烟核验与骨架** | 完成 §6.3 的 5 项真机冒烟核验；初始化 `go.mod` 与 `cmd/caliper`、`internal/*` 骨架；更新适配器细节表 | 消除全部阻碍 Wave 1 的 `UNVERIFIED` 项；三平台 `go build` 绿灯 |
| **Phase 1 · Go 核心与 Wave 1 闭环** | 实现 `internal/{hc,board,supervisor,worktree,adapter,mcp,setup}`，打通 `codex`/`claude`/`agy`/`opencode` 4 家；上线 `setup` / `doctor --json` / `start` / `swarm *` / `mcp` 与 `/caliper`、`/caliper-review` | 任意两家 Wave 1 CLI 可通过 MCP/CLI 完成 `init → add(worktree) → post(@mention) → review(ro) → land → close` |
| **Phase 2 · Herdr App Mod MVP** | 实现 `herdr-mod/caliper-swarm/`（`Board` / `Members` / `Graph` 的 `Hive` + `Mentions`，`< 600` 行），通过 `go:embed` 分发并接入 `caliper ui` | `herdr-app check` 通过，`herdr-app shot` 浅/深色主题视觉达标，点击节点可准确 `peek`/`focus` |
| **Phase 3 · Wave 2、回放与评测** | 接入 `gemini` + `grok`（含状态兜底与 `.cmd`/子 Agent 防护）；上线 v3.1 时间轴 `Slider` 回放条；将 `benchmarks/` 更新至 v3 并跑出真实基线对比 | 6 家全部通过适配器单测与实机冒烟；有可复现的 v3 耗时/缺陷/成本基准数据 |
