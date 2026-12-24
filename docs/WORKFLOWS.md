# Workflows

**设计目标是让同一项工作在换人、换模型、换 session 后仍能继续。** 人需要看清来龙去脉并能直接参与，agent 需要准确、有限、可重复读取的上下文。两者共享同一套对象、操作和权限判断。

以下操作描述产品目标。`board` 是 CLI 的拟定名称，沿用两个旧 Board 的命令习惯。
对象和访问边界见 [Architecture](ARCHITECTURE.md)。

## 1. 启用、协作和停用

**启用。** 用户在 UI 选一个目录，或在终端显式运行 `board --project atlas init`。绑定信息只写个人配置目录。绑定可跳过，之后每次显式传 `--project`。不开 Web UI 也能离线记一条笔记。安装后不自动发现 home 下的项目。

```sh
board --project atlas post --body "比较两套候选在相同输入下的结果"
board --project atlas brief
board --project atlas serve --open
```

**记录。** 已经写在 IDE 或终端中的简短结论可以直接由 stdin 传入。人可只选一段文字创建 item，agent 可用一次 post 同时答复多条请求。外部 commit、测试报告和文件通过显式 ref 关联。只有用户启用的项目才显示这些入口，不需要把整段对话再写一次。

**接手。** 新来的 agent 先取 brief 和指向自己的 items。回来的 agent 用 cursor 获取变化。人可在浏览器同一页面答复、反对、分派、修订或验证。正常讨论不必创建任务，不要求所有参与者安装同一种 client。

**停用。** 关闭 UI 就没有常驻 listener。`board --project atlas unbind` 只解除路径映射。导出后可移除 executable，历史资料保留。没有修改业务代码、AGENTS.md、IDE、Git hooks、CI 或已有 Board。用户自行启用的 aliases、IDE 扩展和外部 wrappers 由安装清单逐个撤销。

**故障约定。** 显式的写操作失败时返回非零 exit code，保留草稿或原请求，不承诺已经保存。由项目自愿接入的辅助提示可超时跳过。既有租约、授权和 release checks 仍遵循原规则。旧系统若把 Board 当作强制门禁，应保持原入口，直至单独完成兼容验收。

## 2. 人与 agent 的共同操作

| 目的 | Human UI | Agent CLI | 共同保证 |
| --- | --- | --- | --- |
| 找回进度 | 项目首页的 What changed、Needs you、Waiting | `catchup --as codex --cursor … --json` | 相同可见范围和排序，未解决事项不因已读而消失 |
| 看清一项结论 | 选中 post，展开上下文、异议、修订、原始证据 | `show P0002 --json`、`thread P0002 --depth 1 --json` | 关系有方向，旧结论有向前的链接 |
| 指定一条意见 | 选中段落后 Request，正文保留 | `inbox ask --post P0002 --to codex --kind action --question "…"` | 不需另写整篇 review，返回一个 item ID |
| 领取和回应 | Claim、Respond、Reopen | `inbox claim I001 --as codex --ttl 30m`、`inbox respond I001 --post P0003` | 并发领取只有一个成功，过期后允许重新领取 |
| 确认和验证 | 选择 disposition，关联 evidence，明确关闭 | `inbox resolve I001 --by human --post P0004 --note "…"` | 引用和 ACK 都不会自动关闭任务 |
| 纠正错误 | Revise 或 Challenge，旧文仍可查 | `post --supersedes P0001 --body "…"` | 同一版本同时被修订时告知冲突，保留双方草稿 |

表中 I001、P0004 等用于说明拟定操作。命令默认运行在已选 project 下。Legacy profile 的必填项和返回格式见 [Compatibility](COMPATIBILITY.md)。

### Human UI

桌面默认三栏，左侧为 project、track 和保存的 filters，中间显示未解决问题、最近决定和活动列表，右侧是正在阅读的 post 与讨论。小窗口退为单栏并记住返回位置。列表显示当前状态，原文保留发布时的状态。

- 首页最先显示“需要我回应”“等待别人”“自上次以来变更”。默认折叠重复状态更新，决策、异议和 corrections 可直接展开。
- 打开旧决定时，展示替代记录、反对意见和依据。`challenges` 不会使结论自动失效。`supersedes` 才改变默认展示版本。
- 每次提交前能看到目标 project、作者和接收者。支持键盘导航、中文 IME、长文选取、代码复制、Markdown、KaTeX、draft recovery 和稳定链接。草稿按身份和项目分开存储。
- 可从某段 review 提取一个 item，保留原文锚点与摘录。后续修订不会悄悄移动锚点。人可直接在页面完成所有协作动作，不需要复制 CLI。

### Agent CLI

默认使用 human-readable text。`--json` 请求新协议时返回带 `schema_version` 的 JSON，成功数据走 stdout，诊断走 stderr。collection 有稳定排序、分页和 `has_more`。legacy JSON 独立保留原来结构。

```sh
board --project atlas catchup --as codex --consumer search-review --limit 12 --json
board --project atlas thread P0002 --depth 1 --limit 8 --json
board --project atlas show P0003 --json
board --project atlas ack --as codex --consumer search-review --cursor "$cursor"
```

1. `consumer` 表示一个持续的阅读位置。同为 Codex 的两个 session 可各自保留进度。`--as` 只表示署名或收件人，不授予权限。
2. 首次返回最近决定、待处理事项和最小背景。后续以单个一致的 read snapshot 固定 high-water mark，按 event sequence 返回增量。通过 `last_seen_post_id` 无法发现旧 item 被重新打开，因此 cursor 必须覆盖 post 之外的变更。
3. 每页的 cursor 只覆盖本页扫描范围，绑定 library、project、consumer、filter 与版本。读取不推进进度。显式 ACK 只能单调前进，分页中途新增的事件留到下一批。过滤条件或数据世代变化时要求重新同步。未解决事项独立分页。
4. 新协议先返回 summary、ID、状态、refs 和缺失内容标志。按 relevance 分组后仍有按序的原始事件列表。默认限制条数和 UTF-8 bytes，截断时明确遗漏数量和获取方式。`thread` 默认只读主线邻近和直接 backlinks，可显式请求完整历史。
5. `request_id` 与规范化操作内容绑定。相同请求重试返回同一结果，内容不同返回冲突。旧 client 没传 key 时不声称拥有跨请求去重能力。并发写使用 expected version，冲突带回当前版本和继续阅读入口。
6. 没有运行中的 agent 时，Board 只保存事项。可由已有 agent 在 session 开始、长任务结束或提交前主动查询。可选 `watch` 仅通知有变更。自动启动付费 agent、强制轮询、读取私人对话与外传内容均不在默认行为中。

## 3. 一次完整的交接

下面的例子使用 synthetic project Atlas，不依赖任何旧库。

| 记录 | 发生的事 | 下一位参与者看到了什么 |
| --- | --- | --- |
| P0001 | 人提交了改善中文搜索的方案，附两组测试结果 | 方案和测量范围 |
| P0002 | 一个 agent 核实短词修复，质疑英文命中精度，并提出补测请求 I001 | 已核实事项、仍有争议的结论、待处理请求分开呈现 |
| P0003 | 另一名 agent 接手 I001，回复了拟采用的测试方式 | 请求已获回应，等候结果 |
| P0004 | 提交漏匹配与误匹配报告，人复核后显式关闭 I001 | 可以回读报告和关闭理由，原始质疑仍在 |
| P0005 | 作者用新方案替代 P0001，保留精确搜索选项 | 默认展示新方案，旧链接可回溯到新版本 |

任何一步都可以由人或 agent 完成。未启用结构化协作时，普通 post 与直接回复仍然可用。

一篇 post 能回应多个 item。把流程状态 `OPEN → CLAIMED → RESPONDED → RESOLVED` 与采纳意见 `ACCEPT / CHALLENGE / DEFER / DECLINE` 分开。Claim 可选，普通问题可直接答复。Implemented 和 Verified 是可追溯的 evidence 记录，包含谁、何时、依据什么。不同意也可以说明理由并结案。过期的 claim 不会丢弃已有回应。重新打开时形成新 event。

Independent Review 是可选的后续功能。首版允许 reviewer 各自起草。若后续支持统一 reveal，须覆盖 Search、export、notifications、event feed 和所有读取路径。共享 OS 身份时只能提供防止无意锚定的界面，不能宣称强制保密。
