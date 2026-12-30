# Architecture

CLI、Web UI 和 native client 共享 Go core。每个 project 只有一份可写数据。
[App](../esperanto.go) 组合 [Config、Backend 与可选 UI](MODULES.md)，默认打包为单一 Go executable。
访问方式由 project 和当前 host 状态决定。需要查找各个 package 时，从 [Go packages](#3-go-packages) 开始。

## 1. Hybrid 如何选择访问路径

先确定 project 由哪台 host 保存，再决定这次命令怎么访问它。
`--project` 优先于 `ESPERANTO_PROJECT`。下例中 `atlas` 在本地，
`lab/atlas` 位于用户配置的 server `lab`。两者即使同名也不会自动合并。

```text
Local CLI    → Go core                         → local SQLite
Local CLI    → UI backend    → Go core         → same local SQLite
Remote CLI   → server API    → Go core on host → SQLite on host
Browser      → UI backend or server API        → same use cases
```

### 本地独立使用

普通命令只在执行期间运行。没有活跃的本地 backend 时，CLI 打开本地项目，
调用 Go core，完成读写并关闭连接。成功和失败都会退出。空闲时没有 Esperanto
进程、listener、定时任务或轮询。`--help` 无需项目、不访问网络、不创建文件。

### 本地 Web UI

`esperanto --project atlas ui` 按需启动临时 backend，绑定 loopback。
同一 OS 用户下，CLI 从用户私有目录查找该项目的活跃 endpoint，核对身份、
project ID 和 API version 后复用 backend。每个项目只允许一个本地 backend，
用 OS file lock 判断实例是否仍在运行。进程异常退出后，下一次命令可忽略失效的
endpoint 并直接访问原文件。仍在运行但超时或身份不符时返回错误。

显式退出 UI 或结束前台命令时，临时 backend 完成在途请求后退出。
最后一个 browser session 消失时，留出短暂的重连窗口再自动退出，避免刷新页面
就中断操作。CLI 调用不延长 UI 的生命周期。已有 `serve` 在运行时，`ui` 只打开
现有页面，关闭页面不影响独立运行的 server。

### 多台机器共享一个项目

`esperanto --project atlas serve` 在保存该项目的 host 上持续提供 Web UI 和
API，无需打开 browser。由用户显式运行，可交给 host 的 service manager 托管。
其他机器使用 browser 或按次运行的 CLI，无需本地代理进程。访问远端项目时，
`ui` 和 CLI 校验 server 返回的 project 名。新建的 alias 还会核对 `connect` 时记录的
project ID。旧 alias 可重新 `connect` 来保存 ID。`serve --api-only` 只提供 API。`serve` 为宿主本地 CLI 生成独立的
`localToken` 写入 `endpoint.json` 并绑定宿主 OS 身份，与远端 Bearer token 绑定的
`opts.Principal`（默认 `"remote"`）相互隔离，保证同机在 direct/`ui`/`serve`-reuse
之间切换时 `acked_seq` 与幂等回执连续。

本地首次显式发帖可以新建项目。远端 alias 缺失、网络中断、认证失败或 project ID
不符时，返回错误，绝不创建同名本地项目。对已发送但结果未知的写入，保留
request ID 和原始内容，向同一项目核对或重试。禁止自动改投其他项目。

## 2. 核心对象

| 对象 | 定义 |
| --- | --- |
| Project | 讨论和查询的范围，有稳定 ID 和显示名。可以对应多个 worktrees，也可完全不使用 Git |
| Track | 可选的长期方向，有 headline 和 next step。普通 post 默认进入 Inbox |
| Post | 原文、稳定 ID、author 和可选 summary 与 refs。修订时追加新记录，原文仍然可以引用 |
| Relation | 一条 parent 主线和若干引用。reply、cites、supports、challenges、supersedes 等关系保留方向。普通引用只提供导航 |
| Item | 从某段话提取的可选 question、review request 或 action。有独立 ID、处理意见和 evidence。claim 表示有人愿意接手，不锁定机器或代码；`reopen` 默认 `regression`（清除当前 `Verified` 并保留历史核验出处，标记需重新核验），`followup` 保留当前 `Verified`（无 schema 变更） |
| Event | 保存 seq、target、actor、timestamp、op 和 version。可选的 `change` 保存本次 review 操作或更新后的 track 设置，供 history、catchup 和 export 使用 |

同一 project 的直接调用和 API 请求都读写所属 host 上的同一份 SQLite 文件。
project ID、revision、event sequence 和 request receipt 随数据保存，切换访问路径
不会重置阅读进度。track filter 只用于缩小阅读范围。

## 3. Go packages

[Replaceable modules](MODULES.md) 介绍如何在 `main.go` 选择 UI、Config 和 Backend。
下表列出默认组合。同一条操作只有一份业务实现。CLI 可以直接调用 Go core，也可以通过 HTTP client
把同一份请求交给 backend。Web UI 使用相同的 API。当前仓库包含以下 packages：

| 目录 | 职责 |
| --- | --- |
| [esperanto.App](../esperanto.go) | [公开的 Go 入口](MODULES.md)，`Run` 接收 CLI args，`Execute` 直接接受 `core.Request` |
| `cmd/esperanto` | 默认实现组装、Unix/Windows 信号处理与二进制/chaos 集成测试（`chaos_test.go`、`main_test.go`） |
| `config` 与 `config/fileconfig` | project reference 与 profile contract，默认 provider 管理 environment、identity、config.json 与并发更新 |
| `backend` 与 `backend/sqlite` | local project 的 List、Check、Open 和 executor 生命周期 |
| `internal/access` | CLI 和 native client 共用的单次操作，管理 request ID、首次创建检查和 session 释放 |
| `internal/cli` | 解析 project 与 flags，处理 help、JSON、`stdin`（上限 256 KiB）与 exit code |
| `internal/runtime` | 托管 `ui`/`serve`/`connect`、Hybrid routing、watchdog、CLI handlers 和 maintenance 的 host checks。OS file lock 由 `internal/filelock` 提供 |
| `internal/web` | HTTP client 与 handler（`/api/v1/{project,session,heartbeat,quit,execute}`）、API version、Host/Origin 校验、per-IP 登录限流（`429` + `Retry-After`）、CSP 和可选的 `fs.FS` 静态内容服务 |
| `ui` | 默认 Web UI，包含本地 KaTeX 0.19.1、`static/lib/markdown.js` 与 JS tests |
| [plugins/research](../plugins/research/research.go) | Reference Card、Baseline selection、Ledger 与 Track Profile 的规则。仅通过当前 transaction 读写 Project 数据。 |
| `core` | project 范围、权限、全字段 UTF-8 校验、讨论关系、review 状态机、HMAC-SHA256 签名 cursor；主逻辑按职责拆分为 `service.go`、`write_ops.go`、`read_ops.go` |
| `backend/sqlite` 与 `internal/sqlite` | schema v2（含 v1→v2 `cursor_secret` 迁移）、覆盖索引、transactions、event sequence、revision 冲突、FTS5 + 短词混合检索、`backup`/`restore`/`export`/`doctor`（含 `ErrInvalidBackup` 哨兵、`(*Store).RebuildFTS`、旧版空格分隔 `posts_fts.refs` `warn` 与 `Restore` 安全升级、以及 `(*Store).Doctor` 独立只读句柄） |
| `backend/contract` | 共享契约测试套件（`suite.go`、`phase23.go`），在 local direct、UI HTTP 与 remote `serve` 三条路径执行相同断言 |

普通写入把正文、关系、明确请求的 item 变更、搜索索引、request receipt 和 event
放在一个短 transaction 中。同机并发采用有限 busy timeout，冲突显式返回。
SQLite 在 schema v2 中增加 `event_changes`，以 `events.seq` 为 primary key 和 foreign key。
首次创建时，按 project、seq、timestamp 和 item version 或 track name 核对旧
request receipts，只提取公开字段并注明 snapshot。也会保留尚存的 item 和 track 状态。
升级保留原有 event、receipt、generation 和 cursor。读取 history 不依赖 consumer。
SQLite 使用 `events.seq` 和 `target_version` 关联 Implementation 与 Verification。
旧版在 Verification 或 Resolution 之后提交的 Implementation 会使之前的相应结论失效。
列表、queue、只读 export 和 doctor 使用同一套读取规则，原始 event 和 receipt 保留。
多台机器通过 server 提交操作。live SQLite 文件只放在所属 host 的本地磁盘上。
Windows 下的 `LockFileEx`、大小写碰撞、崩溃恢复与长路径已于 M54 实机验证；`doctor` 自动化 NTFS ACL 校验仍待实现。

## 4. 一次回应经过哪些模块

假设使用者在 Web UI 点击 Respond，或执行
`esperanto --project atlas respond I001 --post P0003`。

1. CLI 与 native client 通过 `internal/access` 调用 runtime 提供的 connector 打开 project。
   Web UI 通过同源 API 连接当前 host。直接调用使用本地身份，HTTP handler 从已认证的请求取得身份。
   每次写入在提交前生成或沿用 request ID。`--as` 只表示署名，不提升权限。
2. Go core 核对 project 与访问权限。在同一 transaction 内先按 project ID、
   身份和 request ID 查回执。相同内容返回原结果，内容不同则返回冲突。
3. 新请求继续校验 item、post、状态和 revision。通过后，关联回应、更新 item、
   写入 event 与 request receipt，一并提交。发生冲突时返回可核对的当前版本。
4. 提交成功后，两种入口显示相同的 Responded 状态，其他人通过 catchup 发现变化。
   失败时 UI 保留草稿，CLI 返回可区分的错误。
5. 此时请求已有答复。显示 Verified 还需明确的核验操作和相应 evidence。

## 5. 安全与权限边界

- 本地 `ui` 只绑定 loopback。`serve` 默认也绑定 loopback。需要从其他机器访问时，
  通过 SSH tunnel 或显式配置的 HTTPS 入口连接。server 验证 client 身份与 project
  权限。凭据不写入项目、URL 或日志。首版面向受信任的项目成员。
- Browser 请求校验 Host、Origin 与 `Sec-Fetch-Site`，使用短期 `X-Session-Token`
  与 CSRF 防护，并附严格 CSP（`default-src 'none'`、`script-src 'self'`、
  `font-src 'self'` 等）。GET 不做写操作。禁止宽松 CORS。参见
  [Go CrossOriginProtection](https://pkg.go.dev/net/http#CrossOriginProtection)。
  登录接口实施 per-client-IP 限流（返回 `429` 与动态 `Retry-After`）。限流键取自
  `RemoteAddr`（刻意忽略可伪造的 `X-Forwarded-For`），因此在单一反向代理后部署时
  所有客户端共享同一个限流桶（60s 内最多 15 次失败尝试）。淘汰策略仅驱逐未触发限流的
  记录；当全部 256 个槽位均处于限流状态时，新来源直接返回 `429` 而不会绕过现有封禁。
  `NewHandler` 仅保留 Bearer token 的 SHA-256 摘要并立即清空内存中的明文 `cfg.Token`。
  `requireHostHandler` 在拒绝未知 `Host`（`403`）时同样附加全套安全响应头（及 `/api/`
  下的 `X-Esperanto-Version`）。
- CLI 使用 `Authorization: Bearer` 访问 API，写入前核对 `X-Project-ID` 与
  `X-Esperanto-Version: 1`，并拒绝重复或通过 URL query 传递 token。请求体 `maxRequest`
  上限为 1 MiB（`maxResponse` 为 16 MiB，正文 `maxBodyBytes` 为 256 KiB）；`http.Server`
  配置 `ReadHeaderTimeout=10s`、`ReadTimeout=30s`、`WriteTimeout=60s`、`IdleTimeout=60s`。
  如果 JSON encoding 后超出 response limit，host 返回 `413 too_large`。Web UI 仅对 list 和 search 自动减小 page size 再试。
  CLI 传入 `--token` 时会向 stderr 输出暴露风险告警（建议使用 `--token-stdin`）。
- 禁用 raw HTML 和自动远程资源加载，校验 URL scheme（`sanitizeHref` 拒绝危险
  scheme 与带 userinfo 的 `http`/`https` 链接）。KaTeX 0.19.1 资产全部本地内嵌于
  `ui/static/lib/`（20 个 woff2 字体，0 外部请求；许可说明见
  [THIRD_PARTY_NOTICES.md](../ui/THIRD_PARTY_NOTICES.md)），限制宏展开与
  尺寸、禁用 trust，参考 [KaTeX Security](https://katex.org/docs/security.html)。
  引用内容始终是数据，不可提升为 agent instruction。代码、附件及路径不自动执行、
  打开或上传。
- 新库只写入用户明确拥有的目录。macOS 使用私有目录和文件权限。Windows 设计上以标准用户创建并继承目标目录 DACL，`doctor` 的自动化 NTFS ACL 检查尚未接入（Windows 下 `file_permissions` 会上报 `warn`："NTFS ACL verification is not yet implemented on Windows"，不将 `report.OK` 置为 `false`；M54 已实机验证 `LockFileEx`、大小写碰撞、崩溃恢复与 `\\?\` 长路径）；锁前 `sqlite.CheckName` 与 `sqlite.Open`（含 `EvalSymlinks`）会拒绝仅大小写不同的项目名碰撞；冷创建（`sqlite.Open`）、`backup`、`restore` 与流式 `export`（`Export`/`ExportFromPath` 在只读事务中经 `bufio.Writer` 逐行写入私有 `.esperanto-export-*` 暂存文件，`markdown` 只查询带有 `event_changes` 的 event）均依赖 `os.Link` 实现原子无覆盖发布，Windows 目标目录需支持硬链接（如 NTFS）。Unix 上 `TryAcquire`/`IsLocked`、`ReadEndpoint`（≤64 KiB）、`LoadConfig`（≤1 MiB）与 `copyFileToPathWithLimit`（≤4 GiB）使用 `syscall.O_NOFOLLOW`（只读打开并附加 `syscall.O_NONBLOCK` 防止 FIFO 阻塞，校验 `IsRegular()` 后恢复阻塞标志），防止 symlink 跟随、FIFO 挂起与无界读取；`chmodSidecars` 刻意保持 `os.Lstat` + `os.Chmod` 而不对活跃 SQLite 文件/sidecar 打开额外 fd（避免 POSIX `close(2)` 释放同进程全部 `fcntl` 字节锁）。不能通过提升到 Administrator 规避写入失败。
- 本地使用无需模型 key 或外部账号。默认不在日志打印正文、session token、路径中的隐私信息。落盘保护依赖 OS。需要独立加密或真正隔离的多人环境时另行评估。
- Go core 只记录讨论、决定、工作状态与证据。不代为执行 Git merge、修改代码或发送外部消息。

## 6. 可选 Plugin

Host 在 [Go 入口](../cmd/esperanto/main.go) 注册受信任的 Built-in Plugin。
Project 按需 enable 或 disable，所有 Client 使用同一份设置。用 `plugin list` 查看
Manifest、Protocol 和可用状态。见 [Plugin contract](MODULES.md#plugins)。

以下 External Plugin 仍为提案。需要扩展时，建议由用户显式配置并按次调用，
例如 `esperanto plugin lease status`。标准接口使用带版本的 JSON。
stdin 传入 `version`、`action` 和用户授权的 `input`，stdout 返回 `version` 和
`result` 或 `error`。诊断走 stderr，失败返回非零 exit code。

plugin 只接收该次请求所需的数据。主程序不自动传递项目全文或数据库路径。
compute lease 的申请、续期和资源冲突处理都属于该 plugin。未安装或调用失败时，
普通讨论、查询和 review 仍可继续。
