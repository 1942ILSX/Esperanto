# Roadmap

**首版要在一台机器和两台机器上都能完成双向交接。** 人在 Web UI 里提出问题，
agent 从 CLI 找到原话、回应并附上 evidence，人核对后确认结论。交换角色再做一遍。
只想分享想法时，写完一条 post 即可离开，其他人以后可以直接接着讨论。

## Modular build

[UI、Config 和 Backend](MODULES.md) 已有公开的 Go interfaces 和独立的替换示例。
本轮在 macOS 上跑通默认和外置 Web UI 的双向交接，并在 Windows 11 与 macOS 之间互换 host。
[验证范围与 CLI benchmark](FEASIBILITY.md#modular-build) 单独记录。下表保留 M1–M56 的验收历史。
下一步用相同的真实任务比较人和 agent 查找原文、附上 evidence 和确认结果所需的操作。

## Research Enhancement

首个 Built-in Plugin 按 Project 启用，包含 [Reference Library、Baseline、Ledger 和 Track Profile](RESEARCH.md)。
CLI、Web UI 和 JSON 复用同一 Go 实现。验收覆盖固定引用版本、跨 Track 查询、并发切换、断线重试和
Backup/Restore。跨平台 build 与使用真实机器的验收分开记录。

## 1. 按协作需求安排交付

下表区分**已验证（macOS `arm64`, `go1.27.3`）**与**待实机验证**项：

| Phase | 状态 | 交付 | 实测 / 待验证说明 |
| --- | --- | --- | --- |
| 0 · 存储探针 | 已完成（macOS） | [Go storage probe](../probe/driver_test.go) 与 [交互设计](WORKFLOWS.md) | SQLite 3.54.1 WAL、FTS5 trigram + 短词 literal、双连接并发与 snapshot 通过 |
| 1a · 本地讨论与交接 | 已完成（macOS, M1–M4） | `core`/`sqlite`/`cli`/`web`、本地 Web UI（Markdown + KaTeX 0.19.1）、`--help`/`--json`/stdin | Local/UI HTTP contract tests、CLI E2E、M4 浏览器双向交接与 2-step Quit 通过（0 console/CSP/4xx/5xx） |
| 1b · 多机交接 | macOS + 双向 Mac ↔ Windows 已验证（M3, M54） | 复用本地 UI backend、`serve`/`connect`、Bearer + session 认证、幂等重试 | 3-path contract tests、8 项 Hybrid 验收测试及双向 Mac ↔ Windows（SSH tunnel）实机联调、断线 exit `6` 零本地副本与重连幂等回放均已通过 |
| 2 · 找回上下文 | 已完成（macOS, M5） | `search`、作用域 `thread`、backlinks、`revise`、异议与逐项处理、`EnsureTrack` | `backend/contract/phase23.go` 在三条路径验证通过 |
| 3 · 跨 session 接手 | 已完成（macOS, M5） | schema v2 `cursor_secret`、HMAC-SHA256 签名 cursor、字节预算 `catchup`、显式 `ack`、可选 `claim`、`UnverifiedOnly` | 3-path contract 与 8-client soak 测试通过；分页/并发冲突提示覆盖单元与集成测试 |
| 4 · 工程准备与实际试用 | 工程准备已完成（M6–M56）；Windows 实机已验证，效率实验待执行 | `backup`/`restore`/`export`/`doctor`、soak/chaos/fuzz/10k bench、M7–M53 加固、M54 Windows 11 `x64` 实机/双机联调与 M55–M56 `reopen` 核验语义及 AGPL-3.0 开源发布 | macOS 下 8-PID/SIGKILL/SIGTERM chaos（含 M52 10× `-race`）、5×/3× 全仓 `-race`、9 个 fuzz targets（1.008B+ execs，0 crashes）、31/31 文档 CLI 演练、M52 10k bench、M4–M56 live browser 检查均通过；Windows 11 `x64` 实机 **8/8** 测试套件（M55/M56 后复测）通过、崩溃恢复、长路径与双向 Mac ↔ Windows 联调通过；**`doctor` NTFS ACL 自动化校验与人/agent A/B 效率实验待执行** |

旧项目如有值得保留的内容，由人或 agent 把结论、分歧和来源整理为普通 post 即可。
首版无需整库迁移，无需沿用旧 CLI。

## 2. 首版验收

1. **一次讨论。** 选中 Atlas 项目，写一句话，另一位参与者能引用原文继续。
   没有必填的 track、recipient 或任务状态。参与者不必更改原项目的代码或工作方式。
2. **一次需要核对的 review。** 从同一段讨论中只选一条质疑请求复核。
   收到答复时标为 Responded，补入报告并明确核验后才能显示 Verified。
   另一条尚有争议的意见依然可见。详见 [Atlas 示例](WORKFLOWS.md)。

先用两个 project 中同号的 P0001 验证范围，再让 CLI 和 Web UI 分别发起上述操作。

### Hybrid 验收

- **本地 CLI** — 无需启动 UI 或 server。`--help`、正常读写和错误退出均不留下
  Esperanto 进程或 listener。只用 CLI 能完成交接。
- **本地 Web UI** — 先由 CLI 发帖，再打开 `ui`，确认下一条命令复用了 backend。
  退出 UI 后原命令仍可读写同一项目。关闭最后一个页面，核对重连窗口过后进程已退出。
- **远端 server** — 一台 host 运行 `serve`，在另一台机器上由 browser 和 CLI 交替回复。
  关闭页面不影响 server。拒绝未授权请求，普通 client 不留下常驻进程。
- **断线和重试** — 使远端在提交后、返回回执前断开。用相同 request ID 重试只产生
  一条 post。alias 缺失、认证失败或超时时均不得写入同名本地项目。

## 3. 怎样判断协作有改善

下表区分**已在 macOS `arm64` 实测的工程指标**与**仍待执行的人/agent 对照实验**。
产品效率实验以参与者平时的做法为 baseline，每类准备难度相近的独立题目，预先写好答案，
交换工具使用顺序。agent 使用新 session，固定 model、任务和预算。只有正确完成任务才比较效率。

| 关注点 | 检查方法 | 当前状态 |
| --- | --- | --- |
| 人 | 从旧提案找到当前结论、分歧及证据。无需 terminal，median time 目标减少 25%，同时记录点击与回读次数 | **待实测**（A/B 效率对照实验未执行） |
| Agent | 找出待回应事项并给出带原文依据的回答。正确率不降，median input tokens 目标减少 30%，另报 tool calls。只能测 UTF-8 bytes 时单独报告 | **待实测**（A/B 效率对照实验未执行） |
| 交接 | 不遗漏明确 blocker，不把旧 revision 当成当前决定，不把 ACK 或回应显示为 Verified。不同 project 的数据互不混入 | **macOS 自动化与浏览器已验证**（3-path `contract`、M4/M7/M9/M11/M12/M14/M21/M23/M28/M30/M34/M37/M43/M46/M50/M53 live browser 检查均通过） |
| 并发与恢复 | 同机和跨机各用 8 个 clients 并发读写、领取与重试，无丢失写入或重复执行。恢复后逐项核对正文、关系和待处理事项 | **macOS 与 Windows 11 `x64` 实机已验证**（8-client soak、`SIGKILL`/`SIGTERM`/8-PID chaos、Windows `Stop-Process -Force` + `LockFileEx` 崩溃恢复、双向 Mac ↔ Windows SSH tunnel 联调/断线重连幂等回放） |
| CLI 开销 | 在 10,000 条 synthetic posts 下记录平台、cold start 和整条命令的 p95。本地文件缓存已热时 brief 与 catchup 目标 250 ms 以内，普通搜索 500 ms 以内，均包含进程启动与退出。复用 UI 和远端访问各自报告 | **macOS `arm64` 与 Windows 11 `x64` 均已达标**：macOS M52 `brief` P95 51.3–52.0 ms、`catchup` 53.0–58.7 ms、`search` 15.5–23.9 ms；Windows 11 NTFS M54 `brief` P95 42.6–56.3 ms、`catchup` 45.3–56.5 ms、`search "对空"` 75.7–149.0 ms、`"第七回"` 67.6–83.1 ms、`"Fill"` 71.6–83.5 ms、组合 26.3–29.9 ms。详见 [Feasibility](FEASIBILITY.md)。公网延迟待测 |

## 4. 后续选择（Deferred）

- **MyGo** — Web UI 可用后，用相同的长文、中文 IME、公式、引用和回复任务对比
  browser、WebView 与 native UI。只有常用任务确实更顺手才增加 desktop 入口。
- **Independent Review** — 需要减少 reviewer 之间的相互暗示时，再验证独立起草与统一揭示。
- **External Plugin** — 内置 Plugin 已有 [Go interface](MODULES.md#plugins)。外部调用见 [Proposal](ARCHITECTURE.md)。
  compute lease 可由独立 plugin 管理。多机访问不依赖该 plugin。
- **离线同步** — 首版共享一台 host 的数据。多份离线副本之间的双向同步后置。
