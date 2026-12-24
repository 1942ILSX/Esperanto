# Roadmap

**第一项交付是一个可用的交接流程。** 在一个没有安装过 Board 的项目下，人能提出问题、agent 能找到它并回应、人能查看证据并决定是否关闭。全部操作都能在 Web UI 或 CLI 中完成。此时旧项目仍可照旧运行。

## 1. 推荐顺序

以下是单名熟悉 Go 与 Web 的开发者的工作量预估，单位为 person-days。数字用于排优先级，未把 AI 加速算成确定收益。不同阶段可独立停下，不需要为下一阶段先建整套基础设施。

| Phase | 工作 | 交付与进入下一步的依据 | 估算 |
| --- | --- | --- | ---: |
| 0 · Contract | 冻结旧 CLI fixtures、建立 synthetic libraries，补做 Windows 实机和停用检查 | 旧库零改动，最小 Go probe 在两端通过。列出尚不支持的行为 | 2–4 |
| 1 · First usable project | Go 核心、project binding、post、reply、brief、show、inbox、最小 Web UI、CLI JSON、备份与导出 | 新项目独立完成一次双向交接。关掉 server 后 CLI 照用，卸载不影响原工作 | 6–9 |
| 2 · Read-only migration | 两个 importer、单机 staging、manifest、Search、局部 thread、revision、backlinks、历史阅读与两种查询 profile | 对新 snapshot 逐项核验。可随时切回旧入口。ResearchBoard 公式和 StrongholdBoard 历史均可读 | 6–10 |
| 3 · Collaboration | catchup、ACK、item、claim、逐条 disposition、证据回执、并发保护、Web UI 完整交互、legacy 写语法 fixtures | 用真实交接任务验证人和 AI 的操作收益。没有收益则缩减交互和默认返回量 | 7–12 |
| 4 · Pilot & hardening | 备份恢复、冲突与故障注入、ACL、可选 shim、只读并行试用、自愿切换一个低风险项目 | 按库作决定。只要存在未迁移 writer 或原安全要求未满足，继续 shadow | 5–9 |

从立项起累计，预计第一个可用版本约 **8–13 person-days**，完成双源只读试用约 **14–23 person-days**，到首个受控切换约 **26–44 person-days**。不包含重写 Stronghold 资源管理、跨账号权限服务、多主复制、正式 desktop 签名与商店分发。Phase 0 后以实测重新估算。

### 现在从哪里开始

1. 根 Go module 和 [SQLite probe](../probe/driver_test.go) 已经就绪。下一步构造两套无私人正文的 fixtures，覆盖同号 P0001、深层 parent、多 ref、中文短词、旧 hash、两种 resolve 和 active lease。
2. 定义一个输入和一个预期结果。人发出带请求的 post，agent 查到同一个 item，回复后用户看到 evidence 并关闭。对换角色再运行一次。先写 CLI 与 HTTP 共享的 contract tests。
3. 完成 project 选择、SQLite transaction 和一页可读可写的 Web UI。测试另一窗口同时回复、断线重试和拒绝越界。再开始 importer。
4. 选择一个空项目做真实试用。记录使用时间、碰到的阻碍和是否愿意继续开启。试用期间不要求旧项目改 AGENTS.md，也不把新工具嵌入生产入口。

## 2. 预先约定的产品验收

以下均为建议阈值，尚未测得。先冻结题目、答案、时点和预算，再跑对照。第一轮只用于决定设计取舍。

| 目标 | 条件 | 未达到时 |
| --- | --- | --- |
| 非侵入 | 对未启用、启用、服务断开、卸载后四种状态，原项目 build、test、CI 的预期结果一致。未授权写入 repository 为 0 | 暂停集成，移除耦合入口 |
| 人类可用 | 核心协作任务全程无需终端。与旧 Board 相比，在正确完成的前提下 median time 至少减少 25%，记录点击和回读次数 | 优先修首页、导航和默认展开 |
| AI 可用 | 相同模型与工具预算下，正确率不下降，median input tokens 至少减少 30%。同时记录 tool calls 和总耗时 | 检查无关展开、漏掉的上下文和重复读取 |
| 交接安全 | 对测试集不能漏掉明确 blocker、误把旧 revision 当现行决定、误报 Verified 或越权接触其他项目 | 任何一次都阻断 pilot，先修语义 |
| 数据 | 已支持的 source rows、原文、精确关系、状态、pins 和时间逐项一致。重复导入新增 0，未知值全部列出 | 仅允许只读 inspect，不切换 |
| 并发 | 8 个本地 client 同时读取、发帖、认领与重试。无丢失写入、重复逻辑动作或 double claim，失败可重试 | 先缩短 transaction、定位冲突与锁，再决定是否单独设 writer |
| 体验 | 在记录机器配置的前提下，用 10,000 条 synthetic posts 测 warm p95。brief 与 catchup 目标 250 ms 以内，普通搜索 500 ms 以内，另报 cold start | 做 profiling。不能通过漏结果或缩小内容范围通过 |
| 可退出 | 一次从 backup 恢复到干净目录，一次导出并重读，一次写入后回退演练。分别核对 DB、attachments 和 delta | 保留旧库权威，修复前不开放 cutover |

### 一组可以直接执行的对照题

冻结同一份历史截面，保留原词和日期。每类至少准备两个难度匹配的独立案例。人交替先用原工具和新工具，尽量避免看过同一答案带来的练习效应。agent 使用新 session，固定模型、预算和指令。报告原始次数、错误、用时和 token 计数。不能取得 token 计数时只报 UTF-8 bytes。单人试用记录个人收益，不推断所有人都能获得相同比例。

| 任务 | 正确答案或必须观察的行为 |
| --- | --- |
| 从旧提案读到当前结论 | 从 P0001 沿链接找到 P0005。旧记录保留原作者和原文，当前展示指向新方案 |
| 处理复合 review | 按 [Atlas 示例](WORKFLOWS.md) 从 P0002 找到 P0003、P0004。能区分已经回应和已经验证 |
| 查中文原话 | 让含“对空”和“漏怪”的合成 post 同时命中这两个短词。`Fill` 可切换 token / literal，精确 track 不受全文分词影响 |
| 长 thread 接手 | 在与旧库同规模的合成 216 节点树上查某条分支，只按需展开。原文仍完整可达 |
| 并发与隔离 | 两个同名 Codex session 分开读。用相同请求重试。任一回复不让另一方未读进度跳过新的 blocker。不能串读两个库的 P0001 |
| 处理相同命令 | 在两种 profile 中验证 `resolve P…` 与 `resolve I…`、`dead-end`、`log --fold` 和旧 JSON 差异 |
| 卸载与重接 | 关掉 UI，模拟离线和 journal 中断，确认原项目继续工作，重新连接后草稿和请求可核对 |

## 3. MyGo 的单独决策

在 Phase 2 得到可用的 reader 后，单列 **2–4 person-days** 做限时 spike。两端各用同一组 synthetic documents，覆盖长中文输入、段落选取、公式、表格、代码块、快速回复和 1,000 行列表。记录 cold start、idle memory、首屏和任务用时，也记录构建、签名与升级摩擦。

- **WebView** 验证复用既有 Go handler 和 assets，比较一次“从通知打开、引用、回复、返回 IDE”的任务。禁止新增第二份业务规则。如有明确常用 desktop 能力、任务更快且无信任边界退化，再安排发布。
- **Native UI** 只做同一段文档的 reader 与引用操作。测试 `Options.Math`、`InlineMath`、中文 IME、跨段复制、键盘和远端访问。若还需要维护第二套完整 UI 才能满足现有需求，暂停扩展。
- **保留 Web UI** 作为不安装 desktop 的入口。两种 spike 若都没有可量化收益，直接结束，不影响现有版本。

## 4. 何时扩展

仅当新 case 证明有收益时再考虑 MCP、通知订阅、强隔离 Independent Review 或多人服务。每个 adapter 复用现有权限和 use cases。跨主机双向同步、自动安排 agent 工作、托管模型调用和重写 compute scheduler 各自需要独立需求和评估。
