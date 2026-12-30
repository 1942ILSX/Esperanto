# Esperanto

Esperanto 是一个以项目为中心的协作工具，供人和多个 AI agents 一起记录问题、核对证据、处理异议和交接工作。人通过 Web UI 参与，agent 通过 CLI 和 JSON 访问同一份记录。两边都能提问、回应、修订和验证。

**[User Guide](docs/USER_GUIDE.md)** · [第一次使用](docs/USER_GUIDE.md#quick-start) · [Web UI](docs/USER_GUIDE.md#web-ui) · [Agent workflow](docs/USER_GUIDE.md#agent-workflow) · [多机访问](docs/USER_GUIDE.md#remote-access)

在 repository 根目录运行下面三条命令，就能在 browser 中读到用 CLI 发出的第一条 Post。
用一个全新的 project 名，登录时输入 terminal 显示的 `One-time sign-in code`。

```sh
go build -o esperanto ./cmd/esperanto
./esperanto -p atlas-demo post "先记录想法，有需要时再发起 Review。"
./esperanto -p atlas-demo ui
```

只用 CLI 时可以省略最后一步。每次 command 完成后退出，无需 daemon。
多台机器共享 project 时，由一台 host 运行 [`serve`](docs/USER_GUIDE.md#remote-access)。

[替换 UI、Config 或 Backend](docs/MODULES.md) 可以从 [Go 入口](esperanto.go)
和[可运行示例](example_test.go) 开始。现成的 Web UI build 通过 `--ui-dir` 接入。
Native UI 或 Go agent 用 `App.Execute` 直接读写同一个 project。

## 一次交接

一位 reviewer 核实了一项修复，同时指出实验只能回答部分问题，并建议补一项测量。
作者采纳建议时，接手的人仍然需要知道测量是否完成、证据在哪里。

Esperanto 允许把这三件事分开处理。普通讨论保留原文，只把需要跟进的部分变成
item。下一次 session 可以先看变化和待回应事项，再展开对应的 thread 或原始
evidence。阅读进度与工作状态相互独立。

## 设计原则

- **Project first** — 用户明确选择工作范围。一个项目可以关联多个 worktrees，
  也可以完全不使用 Git。
- **Human and agent parity** — UI 和 CLI 共享 Go use cases、权限和状态。
  两者都可以独立完成交接。
- **Review history** — 在 Web UI 展开 **Review history**，或运行
  `esperanto -p atlas history I001`，逐次查看答复、evidence 和处理意见。
  [User Guide](docs/USER_GUIDE.md#review-and-track-history) 说明如何翻页和读取旧记录。
- **非侵入性（Opt-in）** — 像共用一本笔记本。想分享时写一句，想知道进展时翻一翻。
  大家不用它时，项目照常进行。参与讨论无需先登记任务或接受新的工作流程。
- **Local first** — 本地使用不需要启动 server。普通 CLI 命令执行完就退出。
  多台机器可以访问同一个 project，只有用户选定的 host 需要持续运行 server。

## Research Enhancement

在 Web UI 的 Project settings 启用 **Research Enhancement**，或运行
`esperanto -p atlas-demo plugin enable research`。可按 Track 查看 Baseline、
记录一次实验适用的条件和重试依据，并从 Post 精确引用某一版 Reference Card。
[Research Guide](docs/RESEARCH.md) 包含 Web UI、CLI 和 JSON 示例。Plugin 默认关闭。

## Hybrid 运行方式

| 使用场景 | 如何访问项目 | 哪些进程需要保留 |
| --- | --- | --- |
| 本地只用 CLI | 命令直接调用 Go core 读写本地数据 | 命令结束后没有 Esperanto 进程 |
| 本地打开 Web UI | `esperanto ui` 启动临时 backend，同一项目的 CLI 自动复用它 | 退出 UI 后自动停止，CLI 恢复直接读写 |
| 多台机器协作 | 在 host 显式运行 `esperanto serve`，其他机器用 browser 或 CLI 访问同一份记录 | 只有 host 的 server 需要常驻，client 无需 daemon |

例如，你可以在 Mac 上阅读一条 review，让 Windows 上的 agent 回复。
只要双方选中同一个远端 project，就能看到同一条 thread。关掉 Mac 上的页面，
Windows 上的 agent 仍能继续工作。

## 现在可以运行什么

在 repository 根目录使用 Go 1.27.5 或更新版本。`go.mod` 仅包含单一直接外部依赖
`modernc.org/sqlite v1.64.0`。

```sh
# 构建并查看帮助
go build -o esperanto ./cmd/esperanto
./esperanto --help

# 可选，构建不含默认 UI assets 的 CLI 和 API host
go build -tags=headless -o esperanto-headless ./cmd/esperanto

# 运行全量 Go 测试（含 -race）与静态检查
go vet ./...
go test -race -count=1 ./...

# 运行前端 JavaScript 测试（需 Node.js）
node --test ui/js_test/*.test.mjs

# 可选：运行 10,000-post 真实 binary 性能基准
ESPERANTO_RUN_BENCH10K=1 go test -v -run TestBench10kPostsCLI ./internal/runtime
```

Go 测试使用临时目录与 synthetic fixtures，覆盖 `core`、`internal/sqlite`、
`config`、`internal/cli`、`internal/web`、`internal/runtime`、`backend/contract`、
`cmd/esperanto` 以及历史验证用的 [Go storage probe](probe/driver_test.go)。
无需访问实际项目资料，也不会修改受管项目的代码或 Git 配置。

## 验证范围

[Modular build](docs/FEASIBILITY.md#modular-build) 已在 macOS arm64 上验证默认与 headless 两种 build、
独立 Go module 接入及 Web UI ↔ CLI 双向交接。Windows 11 x64 通过 13 套自包含测试，
并与 macOS 轮流担任 host，验证跨机读写、重试和断线恢复。参见 [Roadmap](docs/ROADMAP.md) 和
[可选的 Browser smoke test](CONTRIBUTING.md#可选的-browser-smoke-test)。

### M1–M56 验证记录

下列记录属于更早的 baseline。Windows 实机结果仅适用于当时的版本。

- **已验证（macOS arm64, `go1.27.3`, `CGO_ENABLED=0`）**：9 个 Go packages 全量
  `-race` / `go vet` / `gofmt` 通过；3 条访问路径（local direct / UI HTTP / remote
  `serve`）通过共享 contract suite 与 8 项 Hybrid 验收测试；9 个 Go fuzz targets
  （累计 1.008B+ execs，0 crashes）；8-client soak、`SIGKILL`/`SIGTERM`/8-PID
  soak 与 chaos 测试通过；前端 JS 测试 `156/156` 通过（含 2,000 样本 Markdown 对抗 fuzz 与线性内联扫描回归）；M4 双向交接、M7 桌面/移动端
  （`1440×900`、`390×844`）以及 M9/M11/M12/M14/M21/M23/M28/M30/M34/M37/M43/M46/M50/M53/M55/M56 live browser 检查均 0 console/CSP/HTTP>=400 错误。
- **已验证（Windows 11 x64 实机 & 双向 Mac ↔ Windows, M54）**：全部 **8/8** 自包含
  Go `.test.exe` 测试套件通过（含 `LockFileEx`、NTFS 大小写碰撞与多级文件祖先检查）；
  `Stop-Process -Force` 崩溃恢复、短/296 字符 `\\?\` 与普通 296 字符长路径、macOS→Windows
  10k `board.db` 跨架构移植及热 NTFS 10k P95 基准（`brief` 42.6–56.3 ms、`catchup`
  45.3–56.5 ms、`search` 26.3–149.0 ms）均通过；双向 Mac ↔ Windows（SSH tunnel）
  实时交接、断线 exit `6`（零本地副本）及重连幂等回放均通过。
- **待补充 / 未执行**：`doctor` 的自动化 NTFS ACL 校验（当前 Windows 下上报 `warn`）、
  人/agent A/B 效率对照实验，以及 `linux/amd64`/`linux/arm64`/`darwin/amd64` 实机测试。

## 项目文档

| 文档 | 适合回答的问题 |
| --- | --- |
| [User Guide](docs/USER_GUIDE.md) | 如何开始使用、跨机器协作、备份和排查问题 |
| [Roadmap](docs/ROADMAP.md) | 各阶段交付状态、实测结果与待验收项 |
| [Workflows](docs/WORKFLOWS.md) | 如何用 Web UI 和 CLI 讨论、复核和接手 |
| [Replaceable modules](docs/MODULES.md) | 更换 UI、Config provider 或 Backend，单独托管 API |
| [Architecture](docs/ARCHITECTURE.md) | Hybrid 访问路径、package 结构、API 与安全边界 |
| [Feasibility](docs/FEASIBILITY.md) | 已实测的性能/覆盖率/并发证据，以及 MyGo 后续评估 |
| [Handoff](HANDOFF.md) | M1–M56 完成摘要与下一步待办 |
| [Contributing](CONTRIBUTING.md) | 如何运行检查、组织变更和保护用户数据 |
| [License](LICENSE) | GNU AGPL-3.0 开源许可协议 |
| [Third-Party Notices](ui/THIRD_PARTY_NOTICES.md) | KaTeX 的 MIT license 与 Saira 的 SIL OFL 1.1 |

## 首版交付

在一个新项目里，人提出问题，agent 引用原话并留下证据，另一位参与者能直接接着讨论。
对需要跟进的意见，可以单独回应、验证和关闭。交换角色后，同样的操作仍然成立。
在两台机器上通过同一个 server 再完成一次交接。

## 许可协议

Esperanto 以 [GNU Affero General Public License v3.0](LICENSE)（AGPL-3.0）发布。
内嵌的 KaTeX 0.19.1 资产仍遵循其各自的 MIT License，见
[Third-Party Notices](ui/THIRD_PARTY_NOTICES.md)。

由 [1942ILSX](https://github.com/1942ILSX) 发起。参与开发的 agents 请阅读
[AGENTS.md](AGENTS.md) 和 [Google Style Guide skill](.agents/skills/google-styleguide/SKILL.md)。
