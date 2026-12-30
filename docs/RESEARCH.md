# Research Enhancement

同一 Project 内，Reference Library 保存长期资料，Baseline 说明当前采用的对照，
Do-Not-Rerun Ledger 记录已经检查过的 Hypothesis 和值得重试的条件。
Track Profile 把研究目标、Protocol 和相关的 Card 放在一起。普通 Track 不依赖这些功能。

## 启用与停用

在 Web UI 打开 Project settings → Project plugins → Enable Research Enhancement。
也可以先发一条 Post，再从 CLI 启用。以下命令按顺序使用一个全新的 synthetic Project。

```sh
esperanto -p research-demo post --track window "Method A, v1, Panel X"
esperanto -p research-demo plugin list
esperanto -p research-demo plugin enable research
```

Web UI 的 **Research** 在启用后出现。CLI 改变设置后，在其他页面用 Refresh 更新。
设置对整个 Project 生效。停用时执行 `plugin disable research`，再启用会读到同一批记录。
远端用 `-p lab/research-demo`，由 Project Host 提供 Plugin 和数据。
旧 Host 不支持 Plugin 时，先升级 Host。不要改投同名的 local Project。

## Reference Library

在 **Research → Reference Library** 创建或修订 Card。**New card** 可导入 Markdown，
也可以分开填写 Sources、Summary、Conditions 和 Limitations。跨 Track 的 Post 共用同一张 Card。

```sh
esperanto -p research-demo ref add --title "Method A" --topic sampling --source paper.md --conditions "v1 on X" --body "Initial report"
esperanto -p research-demo ref list --topic sampling --query "Initial"
esperanto -p research-demo post --track window --card R0001 "Checked on Panel X"
esperanto -p research-demo post --track transfer --card R0001@v1 "Check applicability on Panel Y"
esperanto -p research-demo ref revise R0001 --expected-version 1 --title "Method A, corrected" --limitations "No evidence for Y"
esperanto -p research-demo ref show R0001@v1
esperanto -p research-demo ref history R0001
esperanto -p research-demo ref used --track window
```

- `ref list` 只返回当前 revision 的 index。`ref show R0001` 读取当前内容及所有引用。
  加 `@v1` 读取原文和只引用这一版的 Post。Backlink 保留原始 Post ID。
- **References & links → Reference cards** 和 `--card` 在写入时固定具体版本。
  `post`、`reply`、`revise` 可以重复传入 `--card`。每个 Post revision 记录自己的引用，
  新 revision 若要继续引用同一版，显式填写完整的 `R0001@v1`。旧 Post 提示新版可用。
  普通 `--ref` 仍按文件名或 URL 处理。
- `ref import FILE.md` 通过 Client 导入 UTF-8 Markdown（最多 256 KiB）。
  `ref import -` 从 stdin 读取。默认只用文件名填写 Title 和 Source。
  只登记外部文件时，用 `ref add --title Report --source report.md --external report.md`。
  文件名不含路径。`ref check R0002 ./report.md --expected-version 1` 显式检查当前
  Client 指定的文件，缺失时记录 `unavailable`。Web UI 的 **Report file availability**
  由人报告。状态只代表上次检查，附时间和 author。Host 不会按 Card 内容读取文件。

## Baseline

**Research → Baselines** 可以先用 **New baseline** 登记，再为指定范围选择一条记录。
每条记录保留原始 Evaluation Protocol、Dataset、Result、Artifact Digest 和来源 Post。
空缺字段保持未知。以下 Release A 在 X 上为 60%，Research Baseline B 在 Y 上为 65%。
两条记录各自保留适用条件。选择 B 不改变 Release，也不会自动得出提升 5 个百分点的结论。

```sh
esperanto -p research-demo baseline add --title A --revision v1 --protocol p1 --dataset X --result "60%" --post P0001
esperanto -p research-demo baseline add --title B --revision v2 --protocol p2 --dataset Y --result "65%" --post P0002
esperanto -p research-demo baseline show --track window --json
esperanto -p research-demo baseline select B0001 --release --reason "Published" --expected-version 1
esperanto -p research-demo baseline select B0001 --default --reason "Shared control" --expected-version 1
esperanto -p research-demo baseline show --track window
esperanto -p research-demo baseline select B0002 --track window --reason "Study v2 on Y" --expected-version 2
esperanto -p research-demo baseline history --track window
esperanto -p research-demo baseline show B0002
```

使用 `baseline show` 返回的 **selection version**。首次为空的 selection 从 v1 开始。
`release`、`default` 和 Track override 独立更新。Track 继承 default 时，default 的改变
也会推进有效 version。过期写入返回 `conflict` 和当前 version，CLI exit code 为 4。
先回读新值和原因，再决定是否继续。用 `baseline clear --track window --reason "Follow default" --expected-version 3`
恢复继承。Track history 记录该 Track 的显式操作，继承值的变更可查 `baseline history --default`。

## Ledger and Track Profile

从 Post 上的 **Add to ledger** 开始或在 **Research → Ledger** 新建。
`REFUTED` 表示 Evidence 反驳了给定条件下的 Hypothesis，`NULL` 表示未测到明确效果，
`CLOSED` 表示决定暂时结束。查询只用于查证和提醒，创建 Post 和申请 Review 仍可独立进行。

```sh
esperanto -p research-demo ledger add --from P0002 --topic sampling --hypothesis "A helps" --conditions "v1 on X" --verdict NULL --reason "No clear change" --retry-when "Rules change in v2"
esperanto -p research-demo ledger search "A helps" --track window --verdict NULL
esperanto -p research-demo ledger reopen L0001 --expected-version 1 --change-reason "v2 changes the rules"
esperanto -p research-demo ledger show L0001
esperanto -p research-demo ledger history L0001
esperanto -p research-demo profile set --track window --objective "Test A under v2" --protocol p2 --card R0001@v1
esperanto -p research-demo profile show --track window
esperanto -p research-demo brief --track window --json
```

`--from` 固定到具体 Post，未传 `--track` 时沿用来源 Track。也可用 `--track` 和 `--evidence`。
用 `ledger revise` 追加更正，必须提供 `--change-reason` 和 `--expected-version`。
`REOPENED` 保留上次的 Verdict 供查考，再次评估时需要明确给出新的 Verdict。
`ledger list --state RECORDED` 只查当前已评估的条目。`brief` 提供最近三条、
总数和完整查询入口。使用 `--limit` 和 `--offset` 翻页。

在 **Track profile** 设置 Objective、Hypothesis、Protocol 和 Reference Cards。
已有 Profile 修改时传入 `--expected-version`。`profile history --track window` 可以核对之前的内容。

## API and recovery

CLI 的 `--json` 与 Web UI 从 `extensions.research` 读取同一份结果。`brief` 提供
`baselines`、`ledger` 及指定 Track 的 `profile`。`show P0002` 的 `entries` 列出
`id`、`version` 和 `current_version`。客户端可用 [Plugin contract](MODULES.md#plugins)
查询 Manifest 并调用 action，例如通过 `execute` 读取指定版本。

```json
{"op":"plugin_read","plugin":{"name":"research","version":1,"action":"ref.show","input":{"id":"R0001@v1"}}}
```

写入中断后用相同 Request ID 和原内容重试。Card、Baseline、Profile 和 Ledger 的 revision
保留在各自的 history 中，独立于讨论的 `catchup` 和 ACK。
SQLite `backup` 和 `restore` 保留 Plugin 数据及引用关系，包括停用期间的记录。
阅读用的 `export` 只覆盖原有讨论内容。外部文件、Client 设置和 credentials 需要分别管理。
