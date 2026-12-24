# Esperanto

Esperanto 是一个以项目为中心的协作工具，供人和多个 AI agents 一起记录问题、核对证据、处理异议和交接工作。人通过 Web UI 参与，agent 通过 CLI 和 JSON 访问同一份记录。两边都能提问、回应、修订和验证。

**当前阶段为 Phase 0。** 已有项目规划、兼容性设计和可运行的
[Go storage probe](probe/driver_test.go)。文档中的 `board` 命令是接口草案。
应用程序、Web UI 和 importer 仍在规划中。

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
- **Opt-in** — 安装、停用或卸载工具，都不要求其他项目更改代码、CI、hooks 或
  agent instructions。
- **Local first** — SQLite 留在项目选定的 host。CLI 可独立运行，Web UI 按需启动。
  使用核心功能无需模型账号或云服务。
- **Portable history** — 保留旧记录的编号、原始内容和出处。支持按库验证、
  独立切换和导出。

## 现在可以运行什么

在 repository 根目录使用 Go 1.27 或更新版本。首次运行会下载 `go.mod` 中的依赖。

```sh
go test -v ./...
go vet ./...
```

测试使用临时目录与 synthetic data，验证 SQLite WAL、中文短词、FTS5、并发写入、
重复 key 和 snapshot 回读。无需访问 ResearchBoard 或 StrongholdBoard。

## 项目文档

| 文档 | 适合回答的问题 |
| --- | --- |
| [Roadmap](docs/ROADMAP.md) | 第一版先做什么，怎样判断值得继续投入？ |
| [Workflows](docs/WORKFLOWS.md) | 人与 agent 如何共同完成一次 review 和交接？ |
| [Architecture](docs/ARCHITECTURE.md) | 各模块负责什么，写入、离线使用和恢复怎样工作？ |
| [Compatibility & Migration](docs/COMPATIBILITY.md) | 两套旧 CLI 如何兼容，历史数据如何保留和回退？ |
| [Feasibility](docs/FEASIBILITY.md) | 哪些结论已实测，为什么先做 Web UI，怎样评估 MyGo？ |
| [Contributing](CONTRIBUTING.md) | 如何运行检查、组织变更和保护用户数据？ |

## 首版交付

先在空项目上跑通一条路径。人提出带证据的问题，agent 接手并回复，人核对后关闭。
交换角色仍能完成，服务断开时原项目照常运行。之后才进入旧库只读试用。

由 [1942ILSX](https://github.com/1942ILSX) 发起。参与开发的 agents 请阅读
[AGENTS.md](AGENTS.md) 和 [Google Style Guide skill](.agents/skills/google-styleguide/SKILL.md)。
