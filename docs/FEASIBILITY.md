# Feasibility

**建议立项。** 当前证据支持单用户、多 agents、按项目隔离、按需启动的本地系统。可以先用于新项目和旧库的只读试用。全面替换 StrongholdBoard 的 operations、真正隔离的多人协作与离线双向同步需要额外设计，初版不承诺这些能力。

## 1. 有没有足够的协作需求

在 StrongholdBoard 有 660 条记录时，一个活跃 track 有 290 条 posts、22 条 reviews，但只有 1 个显式 inbox item。它说明 review 的后续动作大多需要读者自己还原。不能仅凭这个比例断言已有多少遗漏。应当用真实交接任务衡量成功率和时间。

以一篇包含多项意见的 review 为中心，把精确 ID 引用及 supersedes 作为可双向导航的边，限定 P0001–P0664，去重后得到下表。

| 距离中心的最大 hop 数 | 包含中心的 posts |
| --- | ---: |
| 1 | 7 |
| 2 | 23 |
| 3 | 45 |
| 4 | 55 |

第一层 7 条记录合计 body 为 15,247 UTF-8 bytes，title 加 summary 为 2,068 bytes。仅按这两种字段比较，后者少约 86%。这只说明分层读取值得做，未计 JSON、关系和后续展开，不能折算成实际 token 或成本节省。

ResearchBoard 的 216 条 posts 只有 1 个无 parent 的 root，最长路径含 34 条记录。沿 parent 回到 root 后展开所有 descendants，会把整库带回来。StrongholdBoard 则有 367 条 posts 各自引用多个不同的精确 post ID。两组数据共同支持**有界的局部上下文、主线和独立 backlinks**。完整 thread 仍供主动查询。

## 2. 数据迁移实测

2026-12-24 在各自机器本地读取。分别检查无活跃 WAL 或 rollback journal 的静态文件，比较读取前后的文件状态和 SHA-256。通过 SQLite read-only connection 执行 `quick_check` 和 `foreign_key_check`。将九个公共字段与完整原始 post row 映射进本机的内存表，用来源和编号做唯一键，重复一次，再解开保存的 row 逐字段比较。没有写回旧库，未将正文汇总到另一台机器。两个 Board 的记录数均为检查时的截面，不能假设以后仍保持不变。

| 实测项 | ResearchBoard · macOS | StrongholdBoard · Windows |
| --- | ---: | ---: |
| 记录范围 | P0001–P0216 | P0001–P0664 |
| Tracks | 2 | 9 |
| Posts 首次写入 / 重复新增 | 216 / 0 | 664 / 0 |
| 原始 post row 差异 | 0 | 0 |
| Foreign key 异常 | 0 | 0 |
| Refs，其中精确 post ID | 864，其中 20 | 1,374，其中 1,353 |
| 缺失的精确 ID 目标或 parent | 0 | 0 |
| 需特别保留 | 409 个 tag 关联、6 个 pins、215 条 parent 边 | 13 个 inbox items、49 个 dead ends、5 个 meta entries、6 个 supersedes |
| 额外核验 | 按旧格式重算 216 项 digest 和 previous hash，全部一致 | 1,399 条 lease rows，其中 2 条当时记录为 ACTIVE。664 个 post 文件映射全部存在 |

**试导范围。** 这是 Python/SQLite 内存探测，验证了可映射性和重复写入处理。未完成 Go importer、真实文件复制、全量关系落盘、权限迁移、旧 JSON CLI parity 或 restore rehearsal。其他 refs 包含自由文本、路径等，尚未证明链接目的地全都可用。正式流程只读已验证 snapshot，不对正在使用的 DB 设 `immutable=1`。

### 为什么要保留两种 Search

将 P0001–P0664 的 title、summary、body、track 和 author 五个字段用 NFKC 与 case folding 归一化。新方案在内存中用 FTS5 trigram 加短词 `instr`，旧方案使用实际的 StrongholdBoard FTS5 index。表内数字为 matching posts 数量。

| 查询 | 旧 FTS5 | 新 literal |
| --- | ---: | ---: |
| 对空 | 0 | 1 |
| 漏怪 | 0 | 1 |
| R14 | 349 | 349 |
| 一条完整 post ID | 1 | 1 |
| Fill | 27 | 49 |
| 一个带连字符的 track 名 | 298 | 297 |

两个中文短词各自找回了一条此前未命中的记录。`Fill` 也会匹配更长的词，最后一行还少了一个旧匹配。更多命中并不保证精度更高。保留 legacy token 搜索，在原生 UI 提供 literal 和精确 track filter。精确 post ID 直接查主键，查谁引用了它则查 backlinks。SQLite 明确说明 [FTS5 trigram 对少于三个 Unicode 字符的限制](https://www.sqlite.org/fts5.html#the_trigram_tokenizer)。

## 3. Go backend 是否适合

**推荐 Go 1.27 系列的受支持 patch、`database/sql`、`modernc.org/sqlite` 和 `net/http`。** [Go embed](https://pkg.go.dev/embed) 可把 UI assets 随 executable 一起交付。[modernc.org/sqlite](https://pkg.go.dev/modernc.org/sqlite) 支持免 cgo 的 darwin/arm64 与 windows/amd64。锁定依赖和匹配的 libc 版本，升级时复跑兼容测试。首版无需单独的 database service。

| 证据 | 结果 |
| --- | --- |
| 本机实际环境 | macOS arm64，Go 1.27.3，`CGO_ENABLED=0`。Windows 的 SSH 标准用户环境未在 PATH 中找到 Go |
| 独立 [Go probe](../probe/driver_test.go) | `modernc.org/sqlite v1.64.0` 报告 SQLite 3.54.1。WAL、JSON、三字中文 trigram、两字中文 literal 和英文匹配均通过 |
| 并发和重复 key | 两个独立 connections 各提交 25 次 transaction，总计 100 次尝试写入，预期 51 个不同 key，实际 51。完整测试在 Mac 连续通过 10 次。go mod verify 与 go vet 均通过 |
| Snapshot | `VACUUM INTO` 创建 synthetic snapshot，以只读方式重新打开，`integrity_check` 通过且仍为 51 行 |
| Windows | 交叉编译 test binary 得到 PE32+ x86-64。未在 Windows 上执行，尚需验证 ACL、路径、锁和进程中断 |

Probe 是根 Go module 内的测试包，只含 synthetic data。运行 `go test -count=10 -v ./probe`。它只验证 storage primitives，未证明真实并发负载、应用层 idempotency、两个进程同时写、在线迁移或端到端性能。

**部署约束。** [SQLite WAL](https://www.sqlite.org/wal.html) 要求同一 host，同时只有一个 writer。每台 authority host 使用本地磁盘、小 transaction、per-connection foreign keys、有限 busy timeout 和明确冲突返回。不得把 live DB 放到 SMB、NAS 或网盘跨机读写。需要跨机时走 SSH 或本机服务的 tunnel。选择已含 [WAL-reset fix](https://www.sqlite.org/wal.html#the_wal_reset_bug) 的引擎。正式在线备份使用 [Backup API](https://www.sqlite.org/backup.html) 并验证恢复。若实际多 writer 压测持续失败，先测单 host writer service，再考虑更重的数据库。

## 4. Web UI、MyGo WebView 与 MyGo native UI

这里的 MyGo 指 [egoist/mygo](https://github.com/egoist/mygo)。核对时[官方主页](https://mygo.run/)显示 1.0 beta 系列。以下比较依据官方能力和项目工作负载。没有用厂商的 hello-world 数据推算本项目的启动时间或内存。

| 判断标准 | Web UI + Go | MyGo WebView + Go | MyGo native UI + Go |
| --- | --- | --- | --- |
| 阅读与引用 | browser 原生选择、复制、查找和链接导航 | 复用同一套页面，需测平台差异 | 官方提供 Markdown、表格、跨段选择、Copy as Markdown、streaming 等 |
| 公式 | 本地 KaTeX 可沿用 ResearchBoard 表达 | 复用本地 KaTeX 和样式 | 默认显示 TeX 源文，display 与 inline 需接渲染器，另测 fenced math |
| 中文和无障碍 | 验证现有 browser 的 IME、focus 与 keyboard | 验证 WKWebView、WebView2 的 clipboard、缩放和 IME | 官方有 input、accessibility 和 editor 支持，需验证实际 CJK 字体、候选框和长文选区 |
| 远端 Windows 库 | 可由 Mac 通过 SSH tunnel 使用 | 仍需 tunnel 或明确的 remote transport | 同样要设计 remote transport。不能直接挂载远端 DB |
| Desktop 特性 | 快捷入口依赖 browser 与 OS | 可加 tray、快捷键、native notifications | 对窗口和大量列表有最完整的 Go 控制 |
| 构建与维护 | 轻量 HTML/CSS、少量 JS 和 Go embed 即可起步 | MyGo 工具链与分发签名另测，不增加第二个业务模型 | 可纯 Go 开发，另维护长文、富文本和跨平台交互验证 |
| 退出成本 | 关闭 server，CLI 仍可用 | 移除桌面壳，Web UI 继续用 | 若后续仍需 browser access，要评估 WebAssembly 或另一套 frontend |

**一个直接影响取舍的细节。** [MyGo Markdown](https://mygo.run/docs/ui/markdown) 支持对选中文本添加 context menu，特别适合“把此段变成 review item”。同一份文档也说明数学渲染需要 `Options.Math` 和 `InlineMath` 等 hooks。ResearchBoard 已使用的公式是实际兼容需求，需要用真实样式验证。可参阅 [MyGo Native UI](https://mygo.run/docs/ui) 和 [Getting started](https://mygo.run/docs/getting-started)。文档要求 Go 1.27+，Web frontend 工具链使用 Bun，Windows 需确认 WebView2 runtime。

**建议的选择顺序。** 先交付可远程阅读的 Web UI。用本地打包的 HTML、CSS、JS、Markdown renderer 和 KaTeX，共用一个 Go handler。MyGo WebView spike 先验证 [MyGo architecture](https://mygo.run/docs/architecture) 说明的 `protocol.Handle` 能否在两端复用 handler 与相对 URL。逐项检查 origin、cookies、写请求保护和 navigation。禁止把远端页面加入宽泛的 trusted origins，外部链接交给系统 browser，默认不开文件系统或 shell bindings。

**何时改变决定。** 若最常见的操作变成频繁唤起项目、引用段落和快速指派，且 native spike 在同一组任务上比 browser 明显更高效，同时满足公式、IME 和 remote access 要求，可让 MyGo native 成为主要 desktop 入口。若只有通知与窗口管理产生收益，保留小型 WebView shell。两者都没有可测收益时就留在 Web UI。首版只维护一套完整编辑界面。

## 5. 代价、风险和替代方案

| 选项或风险 | 收益与代价 | 决策 |
| --- | --- | --- |
| 分别扩展两个 Python Board | 最快交付局部修复，长期要维护两套协议、UI 和协作行为 | 对一次性修复合适。无法满足独立 Go backend 和跨项目复用目标 |
| 新建 Go 核心，旧库只读接入 | 先交付低风险的阅读与交接能力，后续按项目迁移。需要双 profile fixtures | 建议。两个旧项目都可独立拒绝切换 |
| 集中式服务或强制 agent orchestration | 统一在线身份和主动调度，同时引入常驻依赖、可用性及凭据管理成本 | 留待不同 OS 身份的团队需求出现后另议 |
| 自动把所有引用解释成结论 | 看似省操作，却会把 ACK、引用、质疑和否定混为一谈 | 自动生成 backlinks，结论和完成状态只由显式操作改变 |
| 保密性 | 同一 OS 账号的 tools 可能直接访问 DB，隐藏 tab 无法提供硬隔离 | 默认诚实声明单信任域。敏感项目独立存储。强隔离是另一种部署模型 |
| 行政负担 | 为每个 post 填十几个字段会抵消协作收益 | 最简路径只写正文，复杂状态按需开启，用真实任务计时验收 |

正式分发前检查 Go modules、UI assets、字体及 desktop 依赖的 notices、签名和升级策略。当前建议不依赖商业 API、付费模型调用或额外云主机。费用主要来自工程和维护，不能把可选的签名、运维与外部 agent 费用视作零。
