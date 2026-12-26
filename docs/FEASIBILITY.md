# Feasibility

人在 Web UI 和 agent 在 CLI 里可以围绕同一条 Post 提问、回应并核验 evidence。
交接流程已用 synthetic fixtures 跑通。效率改善仍需用[实际任务](ROADMAP.md)衡量。

## Modular build

2026-12-26 至 27 日使用 Go 1.27.5 和 synthetic fixtures 验证。以下为当前 build 的结果，
M1–M56 的历史数据另列在下文。

- 一个外部 Go module 同时换掉三个默认实现。在移除默认 UI、fileconfig 和 SQLite 实现的
  checkout 上，local direct、host reuse 和 remote client 仍能读写。维护操作按 Backend 的能力开放。
  [Modules](MODULES.md) 列出接口和可复跑的 contract tests。
- macOS arm64 的 standard、headless 和 `-race` 三轮各通过 1,715 个 test 和 subtest。
  184 项 JavaScript tests 通过。9 个 Go fuzz targets 各跑 10 秒，共 4,635,128 次执行，未发生 crash。
- Chrome 在 1440 px 和 375 px 下分别用默认 binary 和 `headless` + `--ui-dir`
  跑通 [Web UI ↔ CLI 双向交接](../ui/browser_test/handoff.mjs)，包括 draft 恢复和独立 ACK。
- Windows 11 x64 运行了 13 套自包含测试，共 1,661 项通过。11 项 skip 涉及 POSIX、symlink
  和独立 benchmark。需要 Go toolchain 的 dependency test 和 CLI build tests 在 macOS 上执行。
  Linux amd64 的两种 build 仅做 cross-build 和 `go vet`。
- macOS 和 Windows 经 SSH tunnel 轮流担任 host。重复提交同一个 request ID 只生成一条回复，
  断线后未创建本地副本。强制结束 Windows host 后，直接读取的内容一致，`doctor` 通过。
  Windows 的 NTFS ACL 自动检查仍为 `warn`。
- 在 macOS 上用 M56 和新版互换 host 和 client，共有的 CLI 命令能读写同一个 project。
  新版可继续写入旧 project，保留已核验的 Review。旧 host 忽略 thread offset 时，
  新 client 返回 exit code 4。升级顺序见 [User Guide](USER_GUIDE.md#client)。

[CLI benchmark](../internal/runtime/bench10k_test.go) 写入 10,000 条 Post 和 200 个 Review item。
每个 command 先执行一次，再执行 15 次取 warm p95，单位为 ms。每次都启动和退出独立 CLI process。
`search` 一栏列出四组搜索各自的 p95 范围。

| Path | 首次 `brief` | `brief` p95 | `catchup` p95 | `search` p95 |
| --- | ---: | ---: | ---: | ---: |
| local direct | 275.1 | 14.3 | 13.0 | 14.9–24.2 |
| local UI reuse | 13.9 | 14.1 | 15.1 | 14.3–22.6 |
| remote serve | 14.1 | 14.3 | 14.3 | 14.0–22.6 |

三个 path 在同一台 macOS arm64 机器上顺序运行，共用一次 build。首次 `brief` 包含第一次执行该 binary 的开销。
没有清空 OS cache。两个 HTTP path 都使用 loopback，跨机器的 network latency 需要另测。

```sh
ESPERANTO_RUN_BENCH10K=1 go test -v -count=1 -run '^TestBench10kPostsCLI$' ./internal/runtime
```

## 1. 为什么要保留原文并限制默认展开范围

在一份包含 664 条 post 的项目样本中，以一篇复合 review 为中心，
把精确 ID 引用和 supersedes 作为双向导航的边。从 1 hop 逐次扩大到 4 hops，
去重后包含中心的记录数依次为 7、23、45、55。

第一层的 7 篇正文共 15,247 UTF-8 bytes，title 加 summary 为 2,068 bytes。
这支持先给出摘要、关系和原文入口，保留按需展开的完整 thread。
测量未计入 JSON 和后续展开，不能换算为实际 token 节省。
有争议的结论、待回应的请求和证据状态需要单独可见，避免被摘要省略。

中文短词也值得单测。同一批记录中，“对空”和“漏怪”通过 literal 查询各找到一条记录。
[FTS5 trigram](https://www.sqlite.org/fts5.html#the_trigram_tokenizer) 对不足三个
Unicode 字符的查询有限制。建议短词使用 `instr`，较长文本使用匹配索引，
精确 ID 与 track 单独查找。验收同时检查漏匹配与误匹配。

## 2. Hybrid 需要额外的常驻进程吗

设计上，agent 每次执行 Go binary，取回结果后就退出。本地项目可以直接使用
Go core，也可以复用 Web UI 已经启动的 backend。远端项目通过同一套 HTTP API
访问指定的 server。只有需要持续接受访问的 host 才运行 `serve`。
[Go embed](https://pkg.go.dev/embed) 可随 binary 打包 UI assets。
当前 [Go probe](../probe/driver_test.go) 使用 `database/sql` 和
[modernc.org/sqlite](https://pkg.go.dev/modernc.org/sqlite)。

下面的 package 路径、coverage 和性能数据来自 M1–M56。当前版本见 [Modular build](#modular-build)。

| 证据 | 结果 |
| --- | --- |
| 本机实际环境 | macOS arm64，Go 1.27.3，`CGO_ENABLED=0`，无新增外部依赖（仅 `modernc.org/sqlite v1.64.0`） |
| 独立 Go probe | `modernc.org/sqlite v1.64.0` 报告 SQLite 3.54.1。WAL、JSON、三字中文 trigram、两字中文 literal 和英文匹配均通过；双连接 100 次尝试写入得 51 个唯一 key（连续 10 次通过）；`VACUUM INTO` snapshot `integrity_check` 通过 |
| Hybrid 与多进程并发（M1–M53） | `internal/contract` 在 local direct、UI HTTP、remote `serve` 三路径通过共享 contract suite（含 `phase23.go`、`Phase3HybridAndRefBoundarySearch` 与 M39 `testPhase3InputBoundsAndLargeBodyParity`）；8 项 Hybrid 验收测试通过；8-client 本地/远端 soak、8 协程/8 进程冷创建与混合竞态（M30/M31）、原子暂存 `Restore` 与 `ErrInvalidBackup`/旧版 `posts_fts.refs` 诊断升级及真实二进制 E2E（M32/M33/M37/M38/M43，全仓零对已发布 `board.db` 的 `os.Remove`）、`StartServe` 宿主身份连续性 E2E 与大小写/symlink 防撞（M36/M37/M38）、低多样性 FTS5 前缀优化（M40）及真实 OS 进程 `SIGKILL`/`SIGTERM`/8-PID chaos 测试通过（M43 复跑各 3× `-race` + 10× probe 全过） |
| 单元测试覆盖率（`go test -race -cover -count=1 ./...`） | `internal/cli` 95.2%、`internal/config` 92.1%、`internal/web` 95.1%、`internal/core` 93.0%、`internal/runtime` 87.9%、`internal/sqlite` 84.7%、`internal/contract` 75.2%（`cmd/esperanto` 为子进程 binary 测试故 0.0%；`probe` 无语句） |
| Fuzzing 与前端渲染 | 9 个 Go fuzz targets 累计运行 1.008B+ execs（M51 对 M33–M49 账本精确对账为 `514,372,330`，加 M51 `90s × 9` 波次 `263,089,994` = `777,462,324`，再加 M53 `80s × 9` 波次 `230,684,967` = **`1,008,147,291`**，不含未计入的 M48 复现 `793,051`），0 crashes（M26 组合 FTS5 与 `decodeCursor` 快拒使 `FuzzSearchPosts` 尾吞吐 5.5×、`FuzzDecodeCursor` 总量 2.02×；M29/M33/M38/M42/M47/M48/M49/M51/M53 隔离临时 `GOCACHE` 新种子波次各增跑 26.9M+ / 25.5M+ / 76.77M / 56.0M / 110.25M / 58.84M+1.74M / 86.70M / 263.09M / 230.68M execs；M48 定性 M47 `0/sec` 为 Go 默认 `-fuzzminimizetime=60s` 最小化开销，`-fuzzminimizetime=0` 在 M48 60s、M51 90s 与 M53 80s 全 9 target 上均零停顿）；M47 5× 与 M50/M53 3× 全仓 `-race`（含 `TestChaos` 15/15+9/9+9/9、`TestSoak`/`BackupRestore` 15/15+9/9+9/9、`probe` 15/15+10/10+10/10）零抖动全过。JS 测试 156/156 通过（M47 5× **775/775**、M50/M53 3× **465/465**；含双向 CSS 类/变量/安全性/对比度静态审计、线性内联与未闭合 `$$` 守卫、KaTeX `htmlAndMathml` + `errorColor: 'var(--danger)'` 及 2,000 样本 Markdown 对抗 fuzz）；KaTeX 0.19.1 本地内嵌（20 个 woff2 字体，0 外部加载） |
| Live browser 验证 | M4 完整双向 Human↔Agent 交接与 2-step Quit 通过；M7 桌面 `1440×900` 与移动 `390×844` 零溢出通过；M9 边缘场景回归（Selection-to-Ask、Overview ACK、WAI-ARIA Tabs + KaTeX 预览、Draft 刷新/恢复/丢弃、409 Conflict 保留草稿、2-step Quit）均通过；M11 验证键盘导航与 modal 草稿即时同步；M12 新增 `System/Light/Dark` 主题切换并实机目视验收浅色纸感主题（`#post/P0001`/`#post/P0003`，0 console/CSP/4xx/5xx）；M14/M21/M23/M28/M30/M34/M37/M43/M46/M50/M53 live browser 检查通过（含 `I001` 全生命周期、Drafts **Resume** 恢复 Respond 草稿、移动 `390×844` 浅/深色与桌面 `1440×900` 深色目视验收、组合搜索、`Copy` 双击、未闭合 `$$100`、真实拖拽粘性 Selection-to-Ask、`openAskModal` 丢弃草稿、16.5 KB 对抗 Markdown 流畅渲染、多代码块/多表格 `role="group"` A11y、KaTeX `htmlAndMathml` + 深色 `\unknownmacro`/`\frac{1}` `var(--danger)`、移动抽屉缩放恢复、持久化 `serve` 登出/重登状态隔离、M45 清理死 CSS 后全视图与弹窗回归、M50/M53 实时回复与 2-step Quit，0 console/CSP/HTTP>=400/外部请求） |
| Windows | **Windows 11 `x64`（`NT 10.0.26300.0`）实机已验证（M54）**：全部 **8/8** 自包含 Go `.test.exe` 测试套件通过（修复了 NTFS `EvalSymlinks` 大小写绕过与 `ERROR_PATH_NOT_FOUND` 多级文件祖先缺陷）；`doctor` `file_permissions: warn`、大小写碰撞 exit `4`、`Stop-Process -Force` 崩溃恢复与 `LockFileEx` 释放、短/296 字符 `\\?\` 与普通 296 字符长路径均 exit `0`；macOS `arm64` → Windows `x64` 10k `board.db` 跨架构直读并通过 `doctor`；热 NTFS 10k 基准全达标（`brief` P95 **42.6–56.3 ms**、`catchup` **45.3–56.5 ms**、`search "对空"` **75.7–149.0 ms**、`"第七回"` **67.6–83.1 ms**、`"Fill"` **71.6–83.5 ms**、组合 **26.3–29.9 ms**）。单文件体积默认 **18.99 MiB** / `-ldflags="-s -w"` **13.05 MiB**。**自动化 NTFS ACL 校验仍待实现**（当前上报 `warn`） |
| 真实双机协作 | **双向 Mac ↔ Windows（SSH tunnel）实机已验证（M54）**：Windows `serve` + Mac Web UI（`Persistent server` 无 Quit 按钮）+ Windows/Mac CLI 完成 `post`/`ask`/`respond`/`verify`/`resolve`/`ack`/`reopen` 全链路（现场复现 `reopen` 后 `Open`+`Verified` 语义问题）、`401`/`403` 拒绝、断线 exit `6` 零本地副本与重连幂等回放；角色互换 Mac `serve` + Windows CLI `connect`/`brief`/`post` 幂等回放/`ack`/断线 exit `6` 零本地副本均通过。公网延迟与人/agent A/B 效率对照实验仍待执行 |

### 10,000-post 真实 binary CLI 性能基准（macOS arm64, `go1.27.3`）

使用 `ESPERANTO_RUN_BENCH10K=1 go test -v -run TestBench10kPostsCLI ./internal/runtime`
（10,000 synthetic posts、200 items、M39 seed 耗时 `830 ms`、每路径 15 次 warm runs，
含进程启动与退出）。下表对比 M6 基线与 M39 实测 P95（含 M7 覆盖索引 + M15 单遍
`COUNT(*) OVER()` + `u_lower` + M16 短词逐列匹配 + M26 组合 FTS5 `AND` + M35 `\n` ref 边界）：

| 命令 | M6 `local-direct` | M6 `local-ui-reuse` | M6 `remote-serve` | M39 `local-direct` | M39 `local-ui-reuse` | M39 `remote-serve` | 目标 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | --- |
| `brief --json` | 74.7 ms | 73.1 ms | 67.7 ms | 61.9 ms | 50.7 ms | 52.3 ms | ≤250 ms |
| `catchup --limit 12 --json` | 70.3 ms | 66.2 ms | 63.7 ms | 53.0 ms | 53.2 ms | 52.9 ms | ≤250 ms |
| `search "对空" --json` | 32.5 ms | 30.1 ms | 29.3 ms | 22.8 ms | 22.6 ms | 22.6 ms | ≤500 ms |
| `search "第七回" --json` | 23.5 ms | 21.9 ms | 20.7 ms | 16.2 ms | 16.1 ms | 16.3 ms | ≤500 ms |
| `search "Fill" --json` | 24.6 ms | 22.0 ms | 21.9 ms | 16.4 ms | 15.8 ms | 16.1 ms | ≤500 ms |
| `search "第七回 Fill 对空" --json` | — | — | — | 16.6 ms | 16.2 ms | 15.7 ms | ≤500 ms |

注：M35 曾测得 `brief` P95 53.4–53.9 ms、`catchup` 54.9–59.9 ms、组合搜索 17.3–17.6 ms；M39 17/18 项优于 M35（仅 `local-direct | brief` P95 61.9 ms，P50 为 51.7 ms，仍远低于 250 ms 目标）；M39 首条 `brief` cold run 为 576.0 ms，其余 17 条 cold runs 均 ≤58.5 ms。M40 低多样性 FTS5 优化后复测（M41）仍为 **18/18 PASS**（seed `829 ms`，`brief` **50.3–53.6 ms**、`catchup` **53.6–55.7 ms**、`search` **15.7–24.1 ms**）。M49 加入 `benchIsolatedEnv` 后复测仍为 **18/18 PASS**（seed `835 ms`，`brief` P95 **50.7–51.3 ms**、`catchup` **53.3–55.6 ms**、`search` **15.7–23.2 ms**，零回归）。M52 安全/FIFO/流式导出加固后复测仍为 **18/18 PASS**（seed `792 ms`，`brief` P95 **51.3–52.0 ms**、`catchup` **53.0–58.7 ms**、`search` **15.5–23.9 ms**，零回归）。上述耗时仅代表本机文件缓存已热的 macOS `arm64` 测量结果，不能外推为 Windows
文件系统或跨公网延迟表现。

[SQLite WAL](https://www.sqlite.org/wal.html) 要求访问同一份文件的进程位于
同一台 host，同一时刻只有一个 writer。让每个 project 的 SQLite 文件留在所属
host，其他机器通过 API 提交操作。首版无需跨机器同步 SQLite 文件。

仍待实测验证的关键项包括：`doctor` 自动化 NTFS ACL 校验、跨公网延迟、以及人与 agent 的 A/B 效率对照实验。

## 3. Web UI 和 MyGo 如何选择

建议先做 Web UI，保持一套编辑和阅读界面。后续用相同的交接任务实测
[MyGo](https://github.com/egoist/mygo) 的 WebView 与 native UI。
下表是设计比较，尚未测量本项目的启动速度和内存。

| 判断标准 | Web UI + Go | MyGo WebView + Go | MyGo native UI + Go |
| --- | --- | --- | --- |
| 阅读与引用 | browser 原生选择、复制、查找和链接导航 | 复用同一套页面，需测平台差异 | 官方提供 Markdown、表格、跨段选择、Copy as Markdown、streaming 等 |
| 公式 | 本地 KaTeX 渲染 | 复用本地 KaTeX 和样式 | 默认显示 TeX 源文，display 与 inline 需接渲染器，另测 fenced math |
| 中文和无障碍 | 验证现有 browser 的 IME、focus 与 keyboard | 验证 WKWebView、WebView2 的 clipboard、缩放和 IME | 官方有 input、accessibility 和 editor 支持，需验证实际 CJK 字体、候选框和长文选区 |
| Desktop 特性 | 快捷入口依赖 browser 与 OS | 可加 tray、快捷键、native notifications | 可以用 Go 控制窗口和长列表 |
| 构建与维护 | 轻量 HTML/CSS、少量 JS 和 Go embed 即可起步 | MyGo 工具链与分发签名另测，不增加第二个业务模型 | 可纯 Go 开发，另维护长文、富文本和跨平台交互验证 |

[MyGo Markdown](https://mygo.run/docs/ui/markdown) 支持针对选区的 context menu，
适合“将这一段提为 review request”。数学公式需要验证 `Options.Math` 与
`InlineMath`。WebView 先验证能否通过
[protocol.Handle](https://mygo.run/docs/architecture) 复用同一组 Go handlers。

选择依据是能否更顺畅地完成打开项目、阅读长文、引用段落和回复。
同时检查中文 IME、键盘操作、公式、cold start 和 idle memory。
如果收益主要来自窗口管理，可保留轻量 WebView。如果两者均无明确收益，继续使用 Web UI。
