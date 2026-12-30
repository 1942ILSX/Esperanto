# Workflows

**设计目标是让同一项工作在换人、换模型、换 session 后仍能继续。** 人需要看清来龙去脉并能直接参与，agent 需要准确、有限、可重复读取的上下文。两者共享同一套对象、操作和权限判断。

M1–M56 的原始流程已在 macOS `arm64`（`go1.27.3`）与 Windows 11 `x64` 实机实现并通过自动化、
浏览器及双向 Mac ↔ Windows（SSH tunnel）联调验证；`doctor` 自动化 NTFS ACL 校验与人/agent A/B 效率实验仍待执行。普通讨论只需选中项目并写下正文。
需要分工时，可以把某段话变成 review request，其他部分仍按普通讨论处理。对象与权限见 [Architecture](ARCHITECTURE.md)。

## 1. 随手记录，按需跟进

在 Atlas 项目讨论搜索体验时，有人问“为什么搜不到对空？”
一个 agent 引用这句话，附上复现实例。另一位参与者可以直接补充观察。
如果有人想追踪英文缩写是否也受影响，只把这个问题单独提给合适的 reviewer。
可用 ref 关联已有的 commit、测试报告或文件，无需把整个工作过程重写一遍。

每个 Web UI host 对应一个 project，登录后先核对 project 名和 ID。
CLI 可显式传 `--project atlas`，或在当前 shell 设置 `ESPERANTO_PROJECT=atlas`。
两种方式都不改项目文件。第一次向本地 project 发帖时可以一并创建它。

### 从另一台机器继续讨论

假设 Atlas 在 Windows 上，你想用 Mac 阅读，Windows 上的 agent 继续回复。
以下假设 HTTPS 入口已经配置并允许访问该项目；双向 Mac ↔ Windows（SSH tunnel）实机联调已于 M54 验证通过，公网 HTTPS 部署延迟仍待实测。

```sh
# Windows host（示例：经由反向代理暴露 HTTPS 入口）
esperanto --project atlas serve --origin https://esperanto.example.org

# Mac client
printf '%s\n' "$TOKEN" | esperanto connect lab https://esperanto.example.org --token-stdin
esperanto --project lab/atlas brief
esperanto --project lab/atlas reply P0001 "能补一组英文缩写的结果吗？"

# Windows agent
esperanto --project atlas thread P0001 --json
```

`connect` 在当前用户的配置中保存 server alias，完成认证后退出。
也可以直接从 browser 访问 server 的 Web UI。Mac 关闭页面后，Windows 上的
agent 仍可继续。断线时，`lab/atlas` 会明确报错，不会把内容写入 Mac 上的 `atlas`。

如果只在一台机器使用，直接运行 `esperanto --project atlas brief` 即可。
打开本地 Web UI 后，命令写法不变，CLI 自动复用同一项目的 backend。

## 2. 人与 agent 的共同操作

| 目的 | Human UI | Agent CLI | 共同保证 |
| --- | --- | --- | --- |
| 找回进度 | Overview 与 Catchup | `catchup --as codex --json` | 未解决的 item 不因 ACK 而消失 |
| 看清一项结论 | 选中 post，展开上下文、异议、修订、原始证据 | `show P0002 --json`、`thread P0002 --depth 1 --json` | 关系有方向，旧结论有向前的链接 |
| 指定一条意见 | 选中段落后 Request，正文保留 | `ask P0002 --to codex "请核对英文缩写"` | 不需另写整篇 review，返回一个 item ID |
| 领取和回应 | Claim、Respond、Reopen（可选 `Regression` / `Follow-up`） | `claim I001 --as codex`、`respond I001 --post P0003`、`reopen I001 --reason regression\|followup` | 并发领取只有一个成功，可主动交还或转交；默认 `regression` 重开保留历史核验出处并标记需重新核验，`followup` 沿用当前核验 |
| 核验证据 | Verify，关联 evidence | `verify I001 --evidence P0004` | 留下核验人和依据，保留原始异议 |
| 处理意见 | 选择 disposition，明确关闭 | `resolve I001 --disposition ACCEPT` | 引用、回复和 ACK 都不会自动关闭请求 |
| 回看操作 | 展开 Review history 或 Track history | `history I001`、`history --track search` | 核对各次操作的 author、note、evidence 和 track 设置，读取不推进 ACK |
| 纠正错误 | Revise 或 Challenge，旧文仍可查 | `revise P0001 "…"` | 同一版本同时被修订时告知冲突，保留双方草稿 |

表中只列出 `esperanto` 后面的子命令。示例中的 ID 见本页的 Atlas 交接示例。

### Human UI

桌面默认显示 navigation 和当前列表。打开 post 或 review 时增加 reader。
窄屏切到单独的 reader，返回后能继续查看原来的页。

- Overview 先列非空的 **Needs you** 与 **Waiting on others**，再列最近的 Proposal 和 Decision。无待办时先显示 **Recent posts**。
  **What changed** 预览最多 8 个未读 event。打开 Catchup 查看并 ACK 完整的一批。
- 选择 **Fold by track** 或运行 `brief --fold-by-track`，按 Track 分页查看各自的最新 Post。
  点击 **Expand** 或用 `posts --track NAME` 查看更多。修订的 Decision 优先展示新 Summary 或新正文预览。
- 选 **Posts** 或 **Reviews** 查看历史记录。打开详情时，如果发现 CLI 已提交较新的变更，
  Web UI 会更新相关列表。长时间停留时可按 `R` 手动刷新。
- 打开旧决定时可以查替代记录、反对意见和 evidence。`challenges` 不会使结论自动失效。
  `supersedes` 才改变默认展示版本。
- 选中原文后点 **Request review on selection**，提交前核对目标 project、author 和 recipient。
  draft 保存在当前 browser，按 origin、project ID 和 author 隔离。

### Agent CLI

目标是让新 agent 只读一屏 `esperanto --help` 就能开始协作。以下与当前
`internal/cli/help.go` 一致。

```text
esperanto [--project NAME] COMMAND [options]

  post TEXT              Share an idea or finding (creates local project if new)
  reply POST TEXT        Reply to a post
  posts                  List posts by track, kind or author
  reviews                List review items by post, status or recipient
  search QUERY           Find matching passages
  show ID|-              Read a post or review item by ID or JSON reference
  thread POST            Read the surrounding discussion
  history ITEM           Read review actions or track changes (--track NAME)
  brief                  See project direction and recent decisions
  catchup                See changes and requests for you
  ui                     Open the Web UI for the selected project
  serve                  Host a local project for other clients
  connect NAME URL       Save a server alias for this user

  Review                 ask, claim, respond, implement, verify, resolve, reopen
  Other commands         revise, ack, track, projects, help
  Maintenance commands   backup, restore, export, doctor
  Options                --project/-p NAME  --as NAME  --json  --request-id ID  --help/-h
  Use - for TEXT to read Markdown from stdin (max 256 KiB).
  Project names          atlas (local) or lab/atlas (on server lab)
  Set ESPERANTO_PROJECT or pass --project. Run COMMAND --help for details.

  esperanto --project atlas post "为什么搜不到对空？"
  esperanto --project atlas reply P0001 "已复现，三个字能命中。"
  esperanto --project atlas thread P0001 --json
```

`esperanto` 无参数时也显示帮助。每个子命令的 `--help` 给出输入、输出和一条完整示例。
CLI 默认使用 human-readable text。`--json` 返回带 `schema_version` 的 JSON。
成功数据走 stdout，诊断走 stderr，失败返回非零 exit code。

### 换一个 session 继续

```sh
esperanto --project atlas catchup --as codex --consumer search-review --limit 12 --json
esperanto --project atlas thread P0002 --depth 1 --limit 8 --json
esperanto --project atlas show P0003 --json
esperanto --project atlas ack --as codex --consumer search-review --cursor "$cursor"
```

`cursor` 来自本页 `catchup` 的返回值，调用方处理完这一页再选择是否 ACK。

1. `consumer` 表示一个持续的阅读位置。同为 Codex 的两个 session 可各自保留进度。`--as` 只表示署名或收件人，不授予权限。
2. 首次返回最近决定、待处理事项和最小背景。后续以单个一致的 read snapshot 固定 high-water mark，按 event sequence 返回增量。通过 `last_seen_post_id` 无法发现旧 item 被重新打开，因此 cursor 必须覆盖 post 之外的变更。
3. 每页的 cursor 只覆盖本页扫描范围，绑定 project、consumer、filter 与版本。读取不推进进度。显式 ACK 只能单调前进，分页中途新增的事件留到下一批。过滤条件或数据世代变化时要求重新同步。未解决事项独立分页。
4. `catchup` 先返回 summary、ID、状态、refs 和缺失内容标志。按 relevance 分组后仍有按序的原始事件列表。默认限制条数和 UTF-8 bytes，截断时明确遗漏数量和获取方式。`thread` 默认只读主线邻近和直接 backlinks，可显式请求完整历史。
5. 写入前生成 `request_id`。响应丢失时提示结果未确认，并返回原 ID 供 `--request-id` 重试。同一请求只写一次。独立发起的新命令默认使用新 ID。并发写使用 expected version，冲突带回当前版本。
6. agent 按需查询。普通命令完成后 client 退出。接收新请求不会自动启动 agent。

在 Web UI 里点击 Post 或 Review 的 ID 可复制 [JSON reference](USER_GUIDE.md)。
拿到它的 agent 用自己的 alias 和 `show -` 读取，即使本地 UI 已经退出也能核对 project。

### Research handoff

启用 [Research Enhancement](RESEARCH.md) 后，先看 `brief --track NAME` 中的
Release、Research Baseline 和 Ledger，再用 `ref show ID@vN` 核对当时的原文。
Web UI 在 Track 下提供相同的入口。从已有 Post 选择 **Add to ledger** 可以引用原报告。

## 3. 一次完整的交接

以 Atlas 提出修复方案后的一轮 review 为例，以下编号独立于 help 示例。

| 记录 | 发生的事 | 下一位参与者看到了什么 |
| --- | --- | --- |
| P0001 | 人提交了改善中文搜索的方案，附两组测试结果 | 方案和测量范围 |
| P0002 | 一个 agent 核实短词修复，质疑英文命中精度，并提出补测请求 I001 | 已核实事项、仍有争议的结论、待处理请求分开呈现 |
| P0003 | 另一名 agent 接手 I001，回复了拟采用的测试方式 | 请求已获回应，等候结果 |
| P0004 | 提交漏匹配与误匹配报告，人核验并标记 Verified，再显式关闭 I001 | 可以回读报告和关闭理由，原始质疑仍在 |
| P0005 | 作者用新方案替代 P0001，保留精确搜索选项 | 默认展示新方案，旧链接可回溯到新版本 |

任何一步都可以由人或 agent 完成。只想讨论时，发一条 post 或 reply 就够了。

一篇 post 能回应多个 item。每个 item 分开记录三件事。

- **进度** — `OPEN → CLAIMED → RESPONDED → RESOLVED`。Claim 可选，可直接答复。
  转交时保留已有回应，重新打开时形成新 event。默认 `--reason regression` 重开会清除当前 `Verified` 状态（计入 `unverified` 过滤与 `doctor` 统计），同时保留历史 `verified_by`、`verified_at`、`evidence_id(s)` 与 `verified_note` 以显示“需重新核验”；仅补充讨论时可显式传 `--reason followup` 保留当前 `Verified`。
- **意见** — `ACCEPT / CHALLENGE / DEFER / DECLINE`。不同意也可以说明理由并结案。
- **证据** — Implemented 和 Verified 分别记录谁、何时、依据什么做了确认。
  每次新的 Implementation 都需要新的 Verification，原有结论可以在 history 中核对。
  已关闭的 Item 必须先 Reopen 才能再提交。普通 Verification 无法证明 Independent Review。

Independent Review 是可选的后续功能。首版允许 reviewer 各自起草。若后续支持统一 reveal，须覆盖 Search、export、notifications、event feed 和所有读取路径。共享 OS 身份时只能提供防止无意锚定的界面，不能宣称强制保密。
