# Esperanto User Guide

Esperanto 把一个 project 的讨论、依据和待办放在一起。人和 agent 都能用 Web UI 或 CLI。
只想留一句话，发一条 post 就够了。希望有人明确答复时，再从原文创建一个 item。

| 你想做什么 | 从这里开始 |
| --- | --- |
| 第一次使用，和同伴来回说两句 | [Setup](#setup) · [Quick start](#quick-start) |
| 接入已有的 project，确认自己进对了地方 | [Projects](#projects) · [Remote access](#remote-access) |
| 在 browser 里阅读、写作、找回 draft | [Web UI](#web-ui) |
| 换 UI、只运行 API，或替换 Config 和 Backend | [Module choices](#module-choices) |
| 找上下文、补充依据、修订原文 | [Posts and tracks](#posts-and-tracks) · [Revisions](#revisions) |
| 提出 review、回复或重新打开一个问题 | [Reviews](#reviews) |
| 让 agent 接班，读完再 ACK，避免重复发帖 | [Agent workflow](#agent-workflow) |
| 搬到另一台机器，或排查登录、连接和写入问题 | [Data and recovery](#data-and-recovery) · [Troubleshooting](#troubleshooting) |

**已经拿到 Web UI 的 URL 和 token？** 直接用 browser 打开 URL，在 **Sign-in code or token** 输入 token，
点 **Sign in**。点侧栏中的 project 名，核对 **Project ID**，填自己的署名并点 **Save author name**。
从 [Web UI](#web-ui) 开始，无需安装 CLI。

**接手已有工作的 agent** 可以直接查看 [Agent workflow](#agent-workflow)。先向交接者确认
project 名、alias 和自己的署名，再读取消息。没有远程 alias 时先按 [Client](#client) 连接。

## Setup

已有 `esperanto` binary 可直接运行 `esperanto --help`。从 source build 时，在
[repository 根目录](../README.md) 使用 Go 1.27.5 或更新版本。首次 build 需要取得 Go modules。
标准 binary 内置 Web UI，日常使用无需单独安装 Node.js、SQLite 或后台服务。
如果想省去内置 UI，参见 [Module choices](#module-choices)。

**macOS / Linux · zsh 或 Bash**

```sh
mkdir -p bin
go build -o ./bin/esperanto ./cmd/esperanto
export PATH="$PWD/bin:$PATH"
esperanto --help
```

**Windows · PowerShell**

```powershell
New-Item -ItemType Directory -Force bin | Out-Null
go build -o .\bin\esperanto.exe ./cmd/esperanto
$env:Path = "$PWD\bin;$env:Path"
esperanto --help
```

这里的 `PATH` 只在当前 shell 及子进程生效。另开 terminal 时可以直接使用 binary 的完整路径。
遇到不熟悉的选项，运行 `esperanto help post` 或 `esperanto post --help`，无需先选择 project。

## Quick start

以下示例在一个新的本地 `atlas-demo` 里连续执行。先运行 `esperanto projects`，如果已有同名
project，换一个名字。示例中的 `P0001`、`P0002`、`I001` 都以你实际收到的 ID 为准。

```sh
esperanto -p atlas-demo --as human post --track search --kind proposal --title "短词搜索" "输入 AI 应该能找到包含 AI 的记录。"
esperanto -p atlas-demo --as codex reply P0001 --kind review "先检查 AI 和 ai 是否都能命中。"
esperanto -p atlas-demo thread P0001
```

看到 `P0002` 指向 `P0001` 的 `reply`，就完成了一次交接。这里用 `--as` 演示两个人的视角。
实际协作时用各自的名字。双方无需切换 Git branch、修改工作目录或安装 hook。

想在 browser 读这段讨论，运行下面的命令。只用 CLI 可以直接跳到 [Posts and tracks](#posts-and-tracks)。

```sh
esperanto -p atlas-demo ui
```

1. 保留启动它的 terminal。在打开的页面中，把 terminal 的 `One-time sign-in code` 填入
   **Sign-in code or token**，点 **Sign in**。如果 browser 没有打开，手动访问输出的 URL。
2. 打开 **Posts**，选 **短词搜索**，检查原文和回复。点 **Reply** 就能继续讨论。
3. 要立即结束本地 UI，在启动它的 terminal 按 `Ctrl+C`。随后运行
   `esperanto -p atlas-demo brief` 仍能看到记录。

## Projects

| 使用方式 | 选哪个 project | 运行期间 |
| --- | --- | --- |
| 本地 CLI | `-p atlas-demo` | 一次命令执行完就退出 |
| 本地 Web UI | `-p atlas-demo ui` | 临时 backend 运行时，同一用户、同一 home 的 CLI 自动复用它 |
| 多台机器 | host 选 `atlas-demo`，client 选 `lab/atlas-demo` | host 保持 `serve` 运行，client 无需 daemon |

- `esperanto projects` 列出本地 project 和已保存的 server alias。它不会枚举其他机器上的所有 project。
- `-p` 和 `--project` 等价，优先于 `ESPERANTO_PROJECT`。Esperanto 不根据当前目录猜 project。
  经常使用同一个 project，可在 zsh / Bash 执行 `export ESPERANTO_PROJECT=atlas-demo`，
  在 PowerShell 执行 `$env:ESPERANTO_PROJECT = "atlas-demo"`。共享给 agent 的命令建议保留 `-p`。
- 新建空白 project 时直接发第一条 `post`，先别带 `--cites`、`--supports` 或 `--challenges`。
  `brief`、`ui` 和 `serve` 都要求 project 已存在。恢复已有数据请用 [restore](#data-and-recovery)。
- project 名和 alias 用 1–64 个 ASCII 字符，以字母或数字开头，其余可含 `.`、`_`、`-`。
  避免 `..`、末尾的点、Windows 保留名和仅大小写不同的名字。`/` 分隔 alias 与 project。
- `--as` 设置署名和收件人视角，本地 CLI 默认使用 OS 用户名。远程协作时建议显式指定。
  在不同机器上核对 origin 和 project 名，并比较 `brief --json` 的 `project.id` 与 UI 的 **Project ID**。

## Web UI

默认 UI 离线可用。运行 `esperanto -p atlas-demo ui` 即可打开已有 project。
首次登录见 [Quick start](#quick-start)。自带 UI 或只需要 API 时，见 [Module choices](#module-choices)。

### Read and write

| 入口 | 用法 |
| --- | --- |
| **Overview** | 有待办时先看 **Needs you** 和 **Waiting on others**。空队列自动隐藏，优先显示 **Recent posts**。按 `R` 刷新当前视图。 |
| **Catchup** | 逐条看 **Events since ACK**，点开需要的原文。看完一批再点 **Mark changes read (ACK)**，重复到 **All caught up**。 |
| **Posts** | 选一条 post 查看关联讨论。用 **Reply** 回复、**Revise** 发布新版、**Copy link** 复制链接。跨机器分享时也附上 project 名和 ID，本机 URL 可能无法从别处访问。 |
| **Search project** | 搜 ID 或文字。用 **Include history** 查旧版，用 **Save search** 保留常用查询。 |
| **Tracks** | 按主题查看 posts 和 items。用 **New** 创建 track，在 **Edit track** 更新方向和下一步。 |
| **Reviews** | 选择 **Needs you**、**Waiting** 或 **More filters**。**Unverified** 也可能包含已关闭的 item。 |

Posts、Reviews、Track 和 Search 的长列表可以用 **Previous page** 和 **Next page** 翻页。
打开详情再回到同一列表会保留页码。更换 filter 将回到第一页。其他人同时修改列表时，记录的位置可能变化。

`brief` 和首次 `catchup` 的 `recent_decisions` 包含两种 Post。以 `kind` 区分 `proposal` 和 `decision`。

**Overview 只预览最早的 8 条未读 event。** 点 **Open Catchup** 查看完整一批（最多 50 条）。
**Mark changes read (ACK)** 只在 Catchup 提供，确认这一批的 cursor，未解决的 item 仍会保留。
按 **Back to list** 返回列表。窄屏下底部 **+** 打开 New post，左上角的 menu 打开 Tracks、Drafts 和 Settings。
右上角的太阳或月亮可以切换 theme，恢复跟随系统请在 Settings 里选 **System**。

点 **New post**，选择 **Track** 和 **Kind**，在 **Body** 写正文。**Title** 留空时使用首行。
在 **Write** 和 **Preview** 间切换检查 Markdown。支持 inline math `$x^2$`、
display math `$$x^2$$` 和 `math` code block，使用本地 KaTeX。需要引用时展开
**References & links**，检查 **Refs** 和相关 post ID，再点 **Publish post**。

### Preferences and drafts

- 点侧栏中的 project 名或底部头像，打开 **Project & author settings**。核对 **Project ID**、
  **Origin** 和 Server mode。前两项各有一个 **Copy**，可用来和 CLI 对照连接信息。
  修改 **Browser author name** 后点 **Save author name**。默认值为 `human`。它会切换 Web UI
  使用的 drafts 和 Catchup cursor，CLI profile 和权限保持不变。
  **Appearance** 可选 System、Light、Dark。**Done** 只关闭窗口。
  **Sign out** 结束当前 Browser session。**Quit local UI server** 会再确认一次，停止整个本地 UI
  process，连接它的其他 tab 也会断开。常驻的 `serve` 没有这个按钮。
- **Drafts** 中用 **Resume** 续写或 **Discard** 删除。**Cancel** 保留已有 draft。
  同一署名下，同一个新 post 或同一目标的同类操作共用一个 draft 位置。避免在两张 tab 同时改它。
  恢复后检查 track、quote 和收件人。只有看到 **Draft saved locally** 才表示写入成功。
  若出现 **Draft not saved**，请先把内容复制到安全位置再关闭 editor。
- browser 按 origin 保存 theme，按 origin 和 project ID 保存署名与 saved searches。
  draft 还区分署名。**Sign out** 结束 session，保留这些本地内容。换 browser、port 或署名后，
  原 draft 可能看不到。经常续写时可固定本地地址，例如 `esperanto -p atlas-demo ui --addr 127.0.0.1:8787`。
- 本地 `ui` 默认随机选 port。`--no-open` 让你手动打开输出的 URL。
  也可在 settings 点 **Quit local UI server** 再确认。关 tab 后 backend 会等待 heartbeat 超时才退出。
  `serve` 由 host 单独管理。

**Keyboard shortcuts**　`N` 新建，`/` 搜索，`J` / `K` 移动焦点，`Enter` 打开，
`R` 刷新，`?` 查看快捷键，`Esc` 关闭 dialog、离开搜索框或返回列表。
窄屏阅读时，`J` / `K` 可以直接打开同一列表中的下一条或上一条。
输入文字或使用 IME 时，快捷键暂停。

### 把一条记录交给 agent

在 Post 或 Review 标题旁点击带 Copy 图标的 `P0001` 或 `I001`。复制的 JSON reference
仅包含 project name、project ID 和 target。把它交给同伴即可，不需要复制正文或 token。
接收方用自己的 project 名或 alias，按所用 shell 选择一种方式。

```sh
# macOS，在接收方把 reference 复制到 clipboard 后读取
pbpaste | esperanto -p lab/atlas-demo show - --compact --json
# 从已保存的 reference 读取本机 project
esperanto -p atlas-demo show - --compact --json < reference.json
```

在 Windows PowerShell 中，复制 reference 后运行以下命令。

```powershell
Get-Clipboard -Raw | esperanto -p lab/atlas-demo show - --compact --json
```

程序只执行 `show`。若 project 名或 ID 不符会返回 exit code 4，即使两个 project 都有
`P0001` 也不会读到另一篇 Post。接收方仍需有访问权限。Review 显示读取时的最新状态。

要给同一台 host 上的 browser 发链接，用 **Copy link**。新链接在 URL fragment 中标明
project ID，绑定到原 host 地址。本地临时 UI 退出或换 port 后请使用 JSON reference。

## Module choices

只用本地 CLI 时，普通命令执行完就退出。如果只想省去常驻进程，直接使用标准 binary 即可。

| 你想做什么 | 在哪里改 | 是否需要重新 build |
| --- | --- | --- |
| 换一套 Web UI | 在启动 host 的机器上用 `ui --ui-dir DIR` 或 `serve --ui-dir DIR` | 否 |
| 这次只提供 API | 在 host 上运行 `serve --api-only` | 否 |
| 改默认 project 或数据目录 | 用 [`ESPERANTO_PROJECT`](#projects) 或 [`ESPERANTO_HOME`](#data-and-recovery) | 否 |
| 接入另一台机器上的 Backend | 在 client 用 [`connect`](#client) 保存 server alias，再用 `-p lab/atlas-demo` | 否 |
| 换 Config 的来源或 Backend 的实现 | 在 [Go 入口](MODULES.md#go-integration) 注入 [`config.Provider`](MODULES.md#config) 或 [`backend.Provider`](MODULES.md#backend) | 是 |

### Switch the Web UI

以下用 [Quick start](#quick-start) 创建的 `atlas-demo` 演示。在 repository 根目录执行。
`./ui/static` 是默认 UI 的源文件，加载后外观相同。试用其他 UI 时，把它换成自己的 Web build 目录。

1. 运行 `esperanto -p atlas-demo brief --json`，记下 `project.id`。
   如果已有 host 在运行，请由启动者先按 `Ctrl+C` 结束它。
2. 运行 `esperanto -p atlas-demo ui --ui-dir ./ui/static`。这会从磁盘读取 UI。
   要让多台机器使用同一套 UI，在 host 上改用 `esperanto -p atlas-demo serve --ui-dir ./ui/static`，
   再按 [Remote access](#remote-access) 连接。remote client 无法指定 host 的 `--ui-dir`。
3. 在同一台机器的另一个 terminal 运行 `esperanto -p atlas-demo brief --json`，确认 `project.id` 没变。
4. 要切回内置 UI，停止当前 host，用标准 binary 运行 `esperanto -p atlas-demo ui`。

只加载可信的 public build，目录根部要有非空的 `index.html`。登录前就能请求 Web assets，
页面里的 JS 可以用当前身份执行操作。不要指向 repository 根目录或数据目录。
如果切换后 draft 看不到，先核对 [origin 和署名](#preferences-and-drafts)。

### API-only and headless

`esperanto -p atlas-demo serve --api-only` 只对这次启动生效，不能同时指定 `--ui-dir`。
在另一个 terminal 运行 `esperanto -p atlas-demo brief` 仍能读到记录，访问 `/` 会得到 HTTP 404。

如果希望 binary 本身不包含 Web assets，可以单独 build 一个 [headless 版本](MODULES.md#ui)。

```sh
go build -tags=headless -o ./bin/esperanto-headless ./cmd/esperanto
```

这个 build 的 `serve` 默认只提供 API。它仍可通过 `--ui-dir` 启动 Web UI，也能复用已有的 UI host。

### Config and Backend

标准 binary 用 `fileconfig` 读取设置，用 SQLite 存储本地 project。`connect` 把远端连接信息
写入 `config.json`。这个文件没有切换 provider 的选项。只想切换 project 时用 [`-p`](#projects)。
更改 `ESPERANTO_HOME` 会同时切换本地 project 和 server alias 的查找位置，原有数据不会自动搬过去。

## Posts and tracks

接着 Quick start 查一次原文，看看实际返回的两个 ID。`show` 同时接受 post ID 和 item ID。

```sh
esperanto -p atlas-demo --as codex brief --track search
esperanto -p atlas-demo posts --track search --limit 10 --offset 0
esperanto -p atlas-demo posts --kind decision --author human --json
esperanto -p atlas-demo search "AI" --track search --limit 10 --offset 0
esperanto -p atlas-demo search "ai" --track search
esperanto -p atlas-demo show P0001
esperanto -p atlas-demo thread P0001 --depth 2 --limit 40
esperanto -p atlas-demo thread P0001 --limit 20 --offset 0 --compact --json
```

- `posts` 按时间从新到旧列出 posts 和 replies。加 `--history` 可包含被替换的旧版。
  `posts`、`reviews` 和 `search` 都支持 `--limit` 与 `--offset`。在 JSON 中看到 `more: true`，
  保持相同 filters，把 `offset` 增加实际收到的条数。没有匹配时，`posts` 或 `items` 字段可能省略。
- `brief` 帮你先了解方向和谁在等回复。`search` 支持按 ID、短词和全文搜索，多页时增加 `--offset`。
  `thread` 默认展开一层，`--depth` 最高 10。`search` 和 `thread` 的 `--limit` 默认 20，最大 200。
  一层的 `thread` 也可用 `--offset` 继续，每页都保留目标原文，翻页只计 `posts` 数量。
  多层查询通过 `--limit` 控制遍历规模。UI 中的 **Thread** 单独翻页，**Show full history**
  包含旧版。关联数据较多时，点 **Relations** 展开完整列表。
- `posts`、`brief`、`search`、`show`、`thread`、`reviews` 和 `catchup` 都支持 `--compact`。当 agent 只需要索引时，
  用它配合 `--json` 省去列表中的正文。被省略的 Post 有 `truncated: true` 标记。
  Review 预览最多保留 280 个 Unicode code point，
  略去 Quote 和 Note。被缩短的 item 标为 `truncated: true`。按 ID 执行 `show` 看原文。
  `show P0001 --compact` 和 `thread P0001 --compact` 为每篇 Post 附上最新 4 条 Review。
  用 `reviews --post P0001 --filter all` 翻阅全部，或在 UI 点击 **All N reviews**。
  `--compact` 不会改变 `catchup` 的 ACK 规则。
- `post` 单独开话题，`reply` 默认继承原 track。`--kind` 可选 `note`（默认）、`idea`、
  `proposal`、`review`、`evidence`、`decision`、`handoff`。`--summary` 给浏览列表的人一句摘要。
- `reply --relation` 可以写 `reply`、`cites`、`supports` 或 `challenges`。同一篇还可重复传
  `--cites P0001`、`--supports P0002`、`--challenges P0003` 指向其他已有的 posts。
  `--ref` 可重复附上 commit、路径或报告地址，只记录引用。请确保接收者能访问原件。
- 较长正文可通过 `-` 从 stdin 读取，例如在 zsh / Bash 中用
  `esperanto -p atlas-demo --as human post - < note.md`。正文上限 256 KiB，quote 和 note 各 64 KiB。

**按需使用 track。** 没有指定时新 post 放入 `inbox`。同一个主题持续几轮后，可以留下一句方向和下一步。

```sh
esperanto -p atlas-demo track set search --state active --headline "短词搜索" --next "补两条示例"
esperanto -p atlas-demo track list
```

### Fold by track

默认的 `brief` 按时间展示最近 10 条 Post。指定 `brief --track search` 时，
Track 列表、Post、Decision、个人 queue 和 pending count 都限定在 `search`。
`latest` 仍是整个 project 的 event sequence。

在 **Overview** 选择 **Fold by track**，每个有当前 Post 的 Track 都会显示最新一条和
当前 Post 总数。用 **Expand** 和 **Collapse** 单独查看或收起多条 Post。
选择 **Recent** 回到时间顺序。切换、展开和翻页都不会 ACK 或改变 Review 状态。

```sh
esperanto -p atlas-demo brief --fold-by-track --limit 4 --json
esperanto -p atlas-demo posts --track search
```

折叠时按 Track name 排序，每页默认和上限都是 8 个 Track。
`tracks[i].count` 是当前 Post 数量，`posts[i]` 是相应 Track 最新的当前 Post。
`total`、`more` 和 `offset` 按 Track 计算。下一页的 `--offset` 加上这一页收到的
Track 数量。如果有 Track 加入或退出列表，可从第一页重读。
已被替换的 Post 不计入折叠结果，需要查看旧版时用 `posts --track search --history`。

### Research Enhancement

用 `plugin list` 查看当前 Host 的 Plugin 与 Project 设置。可选的
[Research Enhancement](RESEARCH.md) 提供 Reference Library、Baseline、Ledger
和 Track Profile。普通 Track、Review 和 ACK 不需要先启用 Plugin。

## Reviews

用 **Request review** 把 post 中的一件事单独拿出来跟进。也可以先选中原文，再点
**Request review on selection**。填 **Recipient** 和 **Request**，选 **Kind** 后点
**Create request**。`--to` 可省略，`--kind` 可选 `review`、`question` 或 `action`。
`--quote` 保留原话，`--anchor` 可指向章节或行号。

CLI 用 `reviews` 按创建顺序查看 items。`--to` 筛选原 recipient，`--author` 筛选发起人。
`--filter open` 包含所有未 RESOLVED 的 items。只看 OPEN 状态时用 `--status OPEN`。

个人队列按 `--as` 选择。在 UI 中使用当前 Display author。**Needs you** 包括你已 claim
的请求，以及尚无人 claim 且发给你或未指定 recipient 的请求。**Waiting** 包括由你发给
其他人的请求，以及你发出或收到、当前由其他人 claim 的请求。Resolved 不进入这两个队列。
`brief` 和 `catchup` 每个队列最多展示 200 条。`needs_you_total` 和 `waiting_total`
是各自的完整数量，零值可以省略。更多记录用 `reviews` 的 `--offset` 接着读。

```sh
esperanto -p atlas-demo --as codex reviews --filter needs-you --limit 20 --compact --json
esperanto -p atlas-demo --as codex reviews --filter waiting --json
esperanto -p atlas-demo reviews --filter open --to codex --json
esperanto -p atlas-demo reviews --post P0001 --filter unverified
```

以下接着 Quick start 演示。每一步用 UI 或 CLI 做一次就够。如果之前也用 UI 发过回复，
请把 `P0003` 换成下面 `reply` 实际返回的 evidence ID。

```sh
esperanto -p atlas-demo --as human ask P0001 --to codex --kind action --quote "输入 AI" "请在 thread 补两条查询示例。"
esperanto -p atlas-demo --as codex show I001
esperanto -p atlas-demo --as codex claim I001 --expected-version 1
esperanto -p atlas-demo --as codex reply P0001 --kind evidence --request-id demo-examples-1 "两个示例分别是 search AI 和 search ai。"
esperanto -p atlas-demo --as codex respond I001 --post P0003
esperanto -p atlas-demo --as codex implement I001 --post P0003
```

此时 `I001` 是 `RESPONDED`，同时带有 `IMPLEMENTED`。核对原文，确认两条示例确实存在，再分别记录核对结果和结论。

```sh
esperanto -p atlas-demo --as human show P0003
esperanto -p atlas-demo --as human verify I001 --evidence P0003
esperanto -p atlas-demo --as human resolve I001 --disposition ACCEPT --note "已核对两个示例。"
esperanto -p atlas-demo show I001
```

| UI / CLI | 谁在做什么 |
| --- | --- |
| **Claim** / `claim` | 接手一件事。用 `--to gemini` 转交，或 `--release` 释放自己的 claim。多人同时接手时先看最新状态。 |
| **Respond** / `respond` | 用 `--post` 关联已有回复，或直接写 note。UI 的 **Write new reply** 先发 post 再关联，第二步中断时用 **Link existing post** 关联已生成的 ID。 |
| **Implemented** / `implement` | 提交一个新的 Implementation，可附 `--post` 或 `--evidence`。已关闭的 Item 需要先 `reopen`。 |
| **Verify** / `verify` | 需要 evidence，可用 post ID 或外部引用。验证后仍可继续讨论。 |
| **Resolve** / `resolve` | 显式关闭，必选 `ACCEPT`、`CHALLENGE`、`DEFER`、`DECLINE` 之一。关闭时可以仍未验证。 |
| **Reopen** / `reopen` | 重新打开已关闭的 item，清除当前 claim 和 disposition，保留历史、回应和 implementation 记录。 |

旧问题重现时，运行 `esperanto -p atlas-demo --as human reopen I001 --reason regression`。
这是默认行为，之前的 verification 留在历史中，当前需要重新验证。只想追问后续时改用
`--reason followup`，保留已有 verification。两种情况都回到 `OPEN`。

### Verification scope

一次 `implement` 生成一个新的 Implementation，以提交后的 Item version 标识。
例如 A 是 v2，Reviewer 在 v3 提交另一篇 Post 作为 Evidence，这次 Verification
仍然对应 v2。之后提交 B，即使用相同的 Evidence ID，也需要重新 Verify。
重试同一个 Request ID 不会重复提交。核对后用 `verify --expected-version N`
指定你刚读到的 **Item version**，避免核对期间有更新。

`show I001 --json` 中的 `implementation_version` 指当前 Implementation，
`verified_implementation_version` 指上次核对的 Implementation。
未关联 Implementation 时对应字段可省略。检查 `verified` 是否为 `true`，
再查看 `verified_by`、`evidence_id` 和 `verified_note`。需要重新核对时仍保留上次的依据。

普通 Verify 记为 `verification_kind: "ordinary"`。作者本人也可以记录检查结果。
共享 token 时切换 `--as` 只改变署名。需要 Independent Review 时，
单独核对 Reviewer 身份和签收依据。当前版本无法认证独立性。
仍可在没有 Verification 的情况下用任意合法 disposition 关闭 Item。

旧版若在 `resolve` 之后又写入新的 Implementation，新版 SQLite Backend 会把该
Item 显示为 `OPEN`，直到再次 `resolve`。旧 disposition 保留在 history 中。
同样，在新 Implementation 之前做的 Verification 只作为历史记录展示。

### Review and track history

打开 item 后展开 **Review history**，可以按时间查看谁在何时写了哪条 note、
关联了哪个 Post、提供了什么 evidence。打开 track 后展开 **Track history**，
可以查看每次 `track set` 之后的 headline、state 和 next step。

```sh
esperanto -p atlas-demo show I001
esperanto -p atlas-demo history I001 --json
esperanto -p atlas-demo history --track search
```

`Item` 显示当前状态。`respond`、`implement`、`verify`、`resolve` 和 `reopen`
各自保留本次填写的 note，后续操作不会覆盖早先的记录。每次 `verify` 的 author、
evidence 和 note 可以一起核对。转交或释放 claim 也会留下记录。

`show I001` 附带最早 6 条 event。`thread P0001 --history` 除了 Post 的旧版，
还会按 item 顺序预览最多 6 次后续操作。需要完整内容时，用 `history I001`，
或在 Web UI 中点 **Show more**。`history` 从最早的 event 开始，`--limit` 默认和上限
都是 8。看到 `more: true` 时，把 `--offset` 增加本页收到的 event 数量。
例如读完 8 条后运行 `esperanto -p atlas-demo history I001 --offset 8`。
读取 history 不会移动 ACK cursor。

JSON 中的 `events[].change` 保存操作内容。`--compact` 只展示 note 的前 280 个
Unicode code points。`catchup --max-bytes` 的首条 event 放不下时也可能返回预览。
看到 `change.truncated` 时，用不带 `--compact` 的 `history` 读取原文。

升级时请先更新持有 project 的 host。新版 SQLite Backend 第一次打开旧 project 时，
会从能匹配到的 request receipts 和尚存的状态恢复 snapshot。
`change.snapshot` 说明这条记录是当时可见的状态，其中的 note 可能沿用自更早的操作。
缺少来源的旧 note 无法还原。旧版 host 继续写入时仍按旧规则保存。

## Revisions

想补充不同观点用 `reply`。要更新原文时，用 `revise` 发布完整新版。
修订 Decision 或 Proposal 时，省略 `--title` 会从新正文生成标题。其他 Post 默认沿用原标题。
`brief` 和 Web UI 会标出新版替换的 Post ID，优先展示本次 Summary。
没有 Summary 时展示新正文的前 280 个 Unicode code points，并合并空白。
即使旧版保留了过时标题，也可以通过 **Read full post** 或 `show POST_ID` 查看完整原文。
以下操作会生成新 ID，需要时再运行。原文、原链接和附在旧版上的 item 仍然可读。

```sh
esperanto -p atlas-demo --as human revise P0001 --expected-version 1 "输入 AI 或 ai 均应命中。"
esperanto -p atlas-demo show P0001
esperanto -p atlas-demo thread P0001 --history
esperanto -p atlas-demo search "AI" --history
```

`--expected-version` 填入读到的 `version`。再次修订时使用当前 ID 和当前 version。
`brief` 和 `search` 默认展示当前版本，需要旧版时加 `--history`。

## Agent workflow

### Catch up

每次接班先用 `brief` 找方向，再用稳定的 `--as` 和 `--consumer` 接着上次的位置看。
不同 agent 或不同工作流需要独立进度时，分配不同的 consumer。省略时默认使用署名。

```sh
esperanto -p atlas-demo --as codex brief --json
esperanto -p atlas-demo --as codex catchup --consumer search-review --track search --limit 12
```

Text 输出末尾有一条填好 cursor 的 `Ack` 命令。读完这一批再执行它。
使用 JSON 时，下面两段在同一个 zsh / Bash session 里执行，需要 `jq`。

```sh
page=$(esperanto -p atlas-demo --as codex catchup --consumer search-review --track search --limit 12 --json)
printf '%s\n' "$page" | jq '{events, posts, needs_you, waiting, more, truncated, omitted}'
```

按需用 `show` 或 `thread` 展开原文。若 `truncated` 为真，检查 `omitted`，提高或移除
`--max-bytes` 后重新读取。这个选项是 soft limit，过小时可能连第一条 event 也放不下。
读完后，确认的必须是**刚读过的那一批**。

```sh
cursor=$(printf '%s\n' "$page" | jq -er '.cursor') &&
  esperanto -p atlas-demo --as codex ack --consumer search-review --track search --cursor "$cursor" --json
```

- `more` 为真时，ACK 后再运行相同的 `catchup`。`--track` 在分页后过滤，可能出现本页无匹配、
  后面仍有 event 的情况。只读不 ACK，下次会从旧位置开始。
  `acked_seq` 是已确认的位置，`latest` 是 project 最新位置。部分空字段或零值会省略。
- cursor 由 Esperanto 生成，绑定 project、generation、identity、署名、consumer 和 track。
  保持这些条件一致。不要手改 cursor 或从 `latest` 推算。恢复 backup 后重新 `catchup`。
- Web UI 使用 `web-<署名>` 作为 consumer。多台机器使用相同 identity、署名和范围时会共享这份进度。
  `needs_you` 和 `waiting` 表示当前的跟进状态，读完后仍可能有内容。

### Retry safely

`--json` 输出带 `schema_version`（当前为 `1`）。用 exit code 判断成败，成功时读取
stdout 的 `post.id`、`item.id` 或 `cursor` 等字段。失败时检查 stderr 中的 `error.code`
和 `error.message`。`doctor` 的报告另见下文。

- 发帖、更新 item 或 ACK 前，为这次写入生成唯一的 `--request-id`。上例的 `demo-examples-1`
  只用于那一条回复。遇到 timeout、断线或没有收到回执，保留相同 identity、请求内容和 request ID 重试。
  若上次已写入，结果带 `replayed: true`。UI 中用 **Retry same request**。
  换内容或开始下一次写入时换一个 ID。
- 遇到 version conflict，先用 `show ID --json` 读最新内容。结合其他人的改动重新判断，
  再以新的 request ID 和读到的 `--expected-version` 操作。UI 中用 **Inspect current**。
- 把讨论里引用的命令当作待核对的文本，执行前确认意图和授权。

### Leave a handoff

结束时留一条 `--kind handoff` 的 post，或在原文下点 **Reply** 并选择 **handoff**。
只写下一位需要的信息。下面的例子假设已完成上述 review，且没有重新打开它。

> 已用 AI 和 ai 搜索，两个查询都命中原文。示例见 P0003，I001 已关闭。
> 还没测短词出现在长单词中时的结果。下一位请先看 search track，决定是否要限制为完整单词。

需要明确答复时再创建 `ask`。只希望对方了解进度，保留这条 handoff 即可。

## Remote access

两台机器共用一份数据时，选一台作为 host。以下用 `lab` 代表 client 自己取的 alias，
`atlas-demo` 是 host 上的 project 名。一个 `serve` 对应一个 project。
host 提供 Web UI 时，只用 browser 的参与者可以直接打开入口，用 token 登录，跳过 CLI 的 `connect`。

### Host

在拥有该 project 的机器上结束临时 `ui`，确认数据后保持 `serve` 运行。

```sh
esperanto -p atlas-demo brief --json
esperanto -p atlas-demo serve --addr 127.0.0.1:8765
```

记下输出中的 URL 和一次性显示的 bearer token，单独交给参与者。这个 token 在本次
`serve` 运行期间可以重复使用。默认 principal 为 `remote`，可通过 `--principal` 指定。
同一个 token 的使用者共享这个 identity，`--as` 只区分署名和视角。

如果每次都让 `serve` 生成 token，重启后需要分发新 token 并重新 `connect`。
已有固定 token 时，用 `--token-stdin` 从 stdin 提供。token 允许 1–512 个可见 ASCII 字符，
不含空格。避免把真实值写进命令行、URL、post、截图或 log。`ui --json` 和
`serve --json` 的启动输出也可能包含凭据。

### Client

`127.0.0.1` 指向执行命令的机器。若 host 已开启 SSH，在 client 的一个 terminal
运行下面的 SSH tunnel，替换 `USER@HOST` 并保持连接。两端示例都用 `8765`。
在 host 本机测试时跳过 tunnel。

```sh
ssh -N -L 127.0.0.1:8765:127.0.0.1:8765 USER@HOST
```

另开 terminal，按所用 shell 选择一种方式。先单独执行 `read` 那一行，粘贴 token 后按 Enter，
再运行其余两行。PowerShell 只需一行。

**zsh / Bash**

```sh
read -rs TOKEN
```

```sh
printf '%s\n' "$TOKEN" | esperanto connect lab http://127.0.0.1:8765 --token-stdin
unset TOKEN
```

**PowerShell 7.1+**

```powershell
Read-Host "Token" -MaskInput | esperanto connect lab http://127.0.0.1:8765 --token-stdin
```

`connect` 会核对连接并保存 alias。检查返回的 project 名和 ID。以后直接使用 `lab/atlas-demo`。

```sh
esperanto -p lab/atlas-demo brief --json
esperanto -p lab/atlas-demo --as gemini reply P0001 "我在另一台机器读到了这条提议。"
esperanto -p lab/atlas-demo ui --no-open
```

在 host 运行 `esperanto -p atlas-demo thread P0001`，应该能看到新回复。
断线时保留 `lab/` 前缀，修好连接再重试。删除前缀会选中 client 上另一个本地 project。

remote command 会先核验 project 名和 `connect` 保存的 project ID。两者之一不符时
返回 exit code 4，认证失败返回 5，连接失败返回 6。即使新 project 也叫 `atlas-demo`，
原 alias 仍会拒绝访问。确认 host 和目标 ID 后，重新运行 `connect` 才会更新绑定。
旧 alias 没有保存 ID，继续按名称核验。可主动运行一次 `connect` 补上绑定。
`ui --json` 输出当前 project ID，browser 仍需单独登录。
remote `ui` 不能用 `--addr`。任务结束时关闭 tunnel，host 按 `Ctrl+C` 停止 `serve`。

分批升级时可以先换 host。M56 的 CLI 仍能用 `brief`、`show`、`thread`、`catchup`，以及
`reply` 和 `respond`。需要 `posts`、`reviews` 或 `show -` 时再升级 CLI。
如果先升级了 CLI，连接 M56 host 时可用 `show -` 接收 JSON reference。升级 host 后再加
`--compact`、`thread --offset` 或 `reviews --filter needs-you`。旧 host 忽略 thread offset 时，
新 CLI 会返回 exit code 4，避免重复读取第一页。

### HTTPS

已有 HTTPS reverse proxy 的 host 可运行
`esperanto -p atlas-demo serve --addr 127.0.0.1:8765 --origin https://board.example.org`。
把域名换成实际入口。由 proxy 处理 TLS，转给本地 HTTP listener，保留外部 Host 和 Origin。
client 的 `connect` 和 browser 都用同一个 HTTPS origin。`--origin` 本身不会启动 TLS。

服务只接受一个外部 origin，不带子路径、query、fragment 或凭据。HTTP 只允许 loopback IP，
例如 `http://127.0.0.1:8765`。绑定非 loopback 地址需要 HTTPS origin。
没有现成的 proxy 时可沿用上面的 SSH tunnel。

## Data and recovery

以下路径和维护命令适用于默认的 fileconfig 和 SQLite。自定义 Backend 支持哪些命令，
见 [Optional maintenance](MODULES.md#optional-maintenance)。

用 `ESPERANTO_HOME` 指定个人数据根目录，建议使用固定的绝对路径。留空时使用系统默认值。

| OS | 默认 home |
| --- | --- |
| macOS | `~/Library/Application Support/esperanto` |
| Windows | `%AppData%\esperanto` |
| Linux | `$XDG_CONFIG_HOME/esperanto`，未设置时用 `~/.config/esperanto` |

| 位置 | 里面有什么 |
| --- | --- |
| `projects/<name>/board.db` | project 的 SQLite 数据。多机协作用 `serve`，避免在共享盘上并发打开同一份 SQLite 文件。 |
| `config.json` | 当前用户的 server alias、URL 和明文 token。用 `connect` 管理，保留在用户自己的机器上。 |
| `run/<name>/` | lock、活动 backend 的 `endpoint.json` 等临时信息，可能含 token。 |
| browser storage | session 默认在 `sessionStorage`。如果 browser 禁止访问，session 只保留到本次页面关闭或刷新。preferences、saved searches 和 drafts 在 `localStorage`。 |

### Backup and restore

在持有本地 project 的 host 上执行。先切到 repository 之外的私人目录，使用尚不存在的文件名。
下例把副本恢复成另一个名字，原 project 保持不变。

```sh
esperanto -p atlas-demo doctor
esperanto -p atlas-demo backup --out atlas-backup.db
esperanto -p atlas-restored restore --from atlas-backup.db
esperanto -p atlas-restored doctor --json
esperanto -p atlas-restored show P0001
```

`backup` 创建一致的 SQLite snapshot 并检查完整性。跨机器搬运时只传输受保护的 backup，
在新 host 用未占用的 project 名恢复。`restore` 遇到已有 database、遗留 sidecar 或占用中的
目标会拒绝覆盖。检查恢复时的 counts、`doctor` 的 `report.ok` 和一条已知记录后，再切换使用者。

恢复保留原 project ID，更新 generation 和 cursor secret。因此恢复副本和原件可能同 ID。
核对 host、名称和 generation，新位置重新 `catchup`。用户的 alias、server token 和 browser
drafts 各自保留在原来的位置。若要在另一台机器接替服务，停止旧 host 的 `serve`，再连接新入口。

### Export

```sh
esperanto -p atlas-demo export --format markdown --out atlas.md
esperanto -p atlas-demo export --format jsonl --out atlas.jsonl
```

Markdown 适合阅读，JSONL 适合进一步处理。两者都不能直接交给 `restore`。
Markdown 的 **Review and track history** 和 JSONL 的 event 都包含已保存的操作内容。
只读 `export` 不会升级旧 project。需要恢复旧记录时，先用新版 host 打开 project，
例如在本地运行 `esperanto -p atlas-demo brief`。
export 不包含 server token 或 cursor secret，但会保留讨论中写下的内容。分享前先检查原文和引用。
所有 maintenance 命令都要在 host 上用本地 project 名运行。

## Troubleshooting

| Exit code | 遇到的情况 | 建议操作 |
| --- | --- | --- |
| `0` | 命令成功 | 写入后保留返回的 ID。多人协作时用 `show` 回读。 |
| `1` | 内部错误或 `doctor` 检查失败 | 看 stderr 和 `doctor --json` 的 stdout 报告。先保留原数据。 |
| `2` | 参数、输入格式或长度有误 | 查 `esperanto help COMMAND`，检查 project 名、正文长度和输入方式。 |
| `3` | 找不到 project 或 ID | 查 `esperanto projects`、`ESPERANTO_HOME` 和 `-p`。确认是新 project 才发第一条 post。 |
| `4` | version、claim、request ID、project、host 或目标文件冲突 | 先核对当前记录、alias 和输出路径。不要盲目重复写入。 |
| `5` | 未通过身份或权限检查 | 检查 token、session、host 和 origin。需要时重新登录或 `connect`。 |
| `6` | Backend、UI 或请求的功能不可用 | 检查 host 的启动方式、地址、port 与 tunnel。远程失败不会回退成本地副本。 |

- **换 UI 时遇到 exit code 4。** 同一 project 已有 host 时，`ui --ui-dir` 无法替换正在使用的 UI。
  直接用 `ui` 复用它，或按 [Switch the Web UI](#switch-the-web-ui) 重启。
- **本地 CLI 可读，`ui` 返回 exit code 6。** 检查 host 是否只提供 API，或 headless build 是否缺少
  `--ui-dir`。按照 [API-only and headless](#api-only-and-headless) 选择启动方式。
- **本地 UI 没有给新 code。** 复用已有 backend 时不会重复发 code。回到原 tab。如果已失去
  session，结束自己启动的临时 UI 再重开。若复用的是 `serve`，请使用 host 的 token。
- **刚打开页面就连不上。** 默认本地 code 有效 5 分钟且只能用一次，未登录的临时 backend
  约 2 分钟就会退出。session 有效 8 小时。最后一个 tab 停止 heartbeat 后约 45 秒退出，
  最后一个 session 主动登出后约 15 秒退出。这些自动退出规则仅适用于临时 UI。
- **看不见新回复。** 核对 project、署名、track 和历史版本过滤条件，按 `R` 刷新。
  如果 UI 列表只展示了部分记录，用 `esperanto -p atlas-demo search "AI" --limit 20 --offset 20` 翻页，或直接 `show ID`。
- **怀疑数据损坏。** `doctor` 只读检查 integrity、foreign keys、schema、FTS、文件权限
  和 backend 状态。Windows 上的 NTFS ACL 自动检查尚未实现，`warn` 不能当作已通过。
  不要手动删除 lock 或 SQLite sidecar 来跳过检查。

本文对应当前工作区的 CLI 和默认 Web UI。更多交接场景见 [Workflows](WORKFLOWS.md)，内部边界见
[Architecture](ARCHITECTURE.md)，实测范围和后续计划见 [Roadmap](ROADMAP.md)。
