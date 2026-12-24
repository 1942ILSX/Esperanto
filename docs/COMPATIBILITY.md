# Compatibility & Migration

**目标是旧数据可查、旧语法可用、停用新工具也有退路。** 第一版承诺的方向是新工具理解两个旧来源。不会让旧 Python 直接打开新 schema。新数据若必须回到旧工具，先检查可表达范围并提供 loss report。

## 1. 一种日常语法，两个 legacy profiles

原生入口采用 `board [global flags] <verb> [subcommand] [flags]`。保留 kebab-case、`P0001`、`I001`、`--body-stdin`、可重复 `--ref` 和 `--json`。默认 project 仅来自用户绑定。明确的 `--project` 优先。若与 legacy 路径冲突则拒绝写入。

```sh
board --project atlas brief --track design
board --project atlas post --track design --type idea --author human --body-stdin
board --project atlas show P0001 --json
board --project atlas log --track design -n 10 --json
board --project atlas search "对空"
```

新安装不改旧 `board.py`。用户可显式运行 `board --profile research …` 或 `board --profile stronghold …`。确有自动化依赖时才另装 opt-in shim，它固定 profile、转交原 argv 和 stdin。原 CLI 路径保持可恢复。未经同意不替换文件、PATH 或 symlink。旧路径只能解析到已登记的数据源。不在旧库目录自动创建新表。

| 表面相似的命令 | ResearchBoard | StrongholdBoard v2.1 | 迁移决策 |
| --- | --- | --- | --- |
| 启动与定位 | `--home`，无参数时启动 reader | `--board-dir`、`STRONGHOLD_BOARD_DIR`，subcommand 必填。支持 `--argv-b64` | 在各自 profile 解出原意。新 CLI 无参数显示 help，不启动后台任务 |
| `post` | 默认 `idea`，支持 tags、pin、parent、relation、`--supersedes`。title 可推导 | 默认 `handoff`，需要 track、status、author、title、summary。tier、host、base、多个 refs | 先套用各自 defaults 和 validation，再映射。原生简单发帖默认 `note`，不把普通观察提升为已验证结论 |
| `post` 的同时操作 | revision 继承 pin，resolve 追加 decision | `--ask`、`--question`、多次 `--resolve`、`--set-*` 同时更新 | 明确支持后在同一 transaction 提交。任何不支持的 flag 在写前报错，不能只保存正文 |
| `inbox` | 当前 OPEN questions 的 view | 有 sender、recipient、state 和关联 post 的 queue | 各自 profile 保留原 view。原生 `inbox` 合并显示并标出来源，question 不自动指派 |
| `resolve` | `resolve Pxxxx --note … --by …` 追加回答 | `resolve Ixxx --by …` 是 `inbox resolve` 的 alias | 按 profile、typed ID 判别。原生接口歧义时要求明确目标，不能猜裸数字 |
| `dead-end` | REFUTED 和 NULL results 的 view | `list/add` 管理显式 ledger，含 CLOSED | 分开保存 research verdict 和 operational restriction。一个 NULL 不会自动禁止重试 |
| `log` 与 `search` | `--view`、`--tag`、`--offset`，默认 log 排除旧 revision，search 包含 history | `log --fold` 先筛选再按 track 聚合，search 使用 FTS5 语法和排序 | 旧接口按原 filter、排序、limit 语义输出。新接口显式支持 literal、FTS 和 history |
| `track set` | `--state`、`--next` | `--status`、`--next-gate`、branch、head、worktree | 保留原字段和值，不把实验阶段等同于 post verdict |
| 特有功能 | `thread`、`pin/unpin`、`export`、`backup`、`serve` | `lease`、`baseline`、`migrate-legacy`、Windows DACL 与 sealed seed guard | 前者进入通用功能。后者由原工具或专用 adapter 负责，禁用时返回明确 unsupported |
| `brief/render/doctor` | 生成 Markdown，检查 hash 与 index | 生成 PINNED、tracks、BRIEF，检查 line budget 和 DACL | 默认只在新目录生成。只有真正执行了对应检查才能报告通过 |

**兼容验收** 以冻结 CLI fixtures 为准。输入包含 argv、stdin、工作目录与 profile。逐项比对 exit code、stdout、stderr、JSON keys、types、null、排序、换行、状态变化、失败后的 DB。旧输出中有程序解析的字符串也要保留。新的 metadata 使用原生 schema version，不注入旧 JSON。默认不承诺旧工具能写新数据库，也不无条件承诺所有脚本逐字兼容。

## 2. 数据模型与身份

旧库注册时分配持久的 `source_id`。它代表逻辑来源，移动目录或从 backup 恢复不能自动被当作新项目。重新导入使用 `(source_id, entity_type, source_key)`。每次记录 source format、schema fingerprint、snapshot identity、mapping version 和内容校验值。

每份旧库先进入独立 library，保留本地可见编号。两个来源都存在 P0001 至 P0216。`atlas/P0001` 和 `research/P0001` 可以共存。裸 ID 只在已选 library、project 中解析。不会批量改写旧正文中的编号和相对路径，跨库链接需显式允许。删库、克隆和恢复由用户区分，绝不靠文件名或单次 hash 猜测同一来源。

| 来源 | 保留和映射 | 边界 |
| --- | --- | --- |
| 两套 posts | 原 ID、原始时间及 offset、author、title、summary、body、type、status、refs 的内容与顺序。另存完整原始行用于比对 | UTC 只作排序衍生值。原始大小写、文本和 source metadata 保持不变。不能以新库规则重判旧结论 |
| ResearchBoard | tracks、tags、pins、parent、relation、request_id、previous_hash、digest。按源规则推导 current | 完整库先验证，再按 project 暴露。只迁出部分 track 时标明 partial provenance，不展示其他项目的记录或宣称局部 hash 连续 |
| StrongholdBoard | tracks 的分支和 worktree、latest post、tier、host、base_commit、file_relpath、supersedes_id、refs_json | `--ref` 中精确的本库 ID 生成 backlinks，其他值按原字符串保存。多条引用不能猜成单一 parent 或因果判断 |
| StrongholdBoard inbox、dead_ends、meta | 原 ID、发送者、目标、状态、时间、resolution、source/answer post、ledger、baseline 和规则快照 | 保留 CANCELED。禁止把 metadata 或 post 里的指令直接当权限、最新 baseline 或自动化任务 |
| leases 及运行配置 | 历史字段和 snapshot 时的状态，关联原 host、PID、TTL。记录原配置位置与检查结果 | 只作历史，不能把 ACTIVE 快照重新激活。day-budget、硬规则、PID 检查与真实 lease authority 仍由旧 host 管理 |
| Markdown、archive、references | 以 DB 行为主，按相对路径做 inventory，保存允许范围内的原文、内容校验值和引用关系 | 生成视图可重建，原始附件单独核对。额外 archive 不自动变成 posts。外部链接只保留文字，绝不自动下载或执行 |

### 两个容易漏掉的细节

**ResearchBoard hash。** 原始 `store.py` 的 digest 输入是下列字段的 Python canonical JSON，按 key 排序、紧凑分隔、UTF-8、`ensure_ascii=False`。`tags` 与 `refs` 是原始 JSON 字符串。`id`、`request_id` 和 pin 不在 digest 输入里。首项 previous_hash 为 64 个零。新 Go 实现必须用含 CJK、换行、HTML 字符、U+2028 和 U+2029 的 fixtures 验证 escaping。保留原 digest 与原始序列化输入。不得重新签一条链冒充原链。它不能证明作者身份或独立时间戳。

```text
created track kind status author title summary body tags refs parent relation previous_hash
```

**StrongholdBoard history。** `application_id` 和 `user_version` 在已检库中均为 0，应同时检查表、列与约束，未知版本仅生成 inspect report。P0001 至 P0664 的 664 个文件映射中，478 个位于 `posts/`，186 个位于 `archive/`。仅扫描 `posts/` 会丢失近 28% 的记录。反过来全扫 archive 也会混入重复内容和历史脚本。

## 3. 迁移步骤

以下是拟定的命令。用户按库独立启用，也可长期停留在只读阶段。`plan` 只输出差异报告，`stage` 仅向空白或已匹配来源的 staging 目录写入。

```sh
board import inspect --from research --source "$SOURCE"
board import plan --from research --source "$SOURCE" --target "$STAGING"
board import stage --from research --source "$SOURCE" --target "$STAGING"
board import verify --target "$STAGING"
```

| 阶段 | 操作 | 放行条件 |
| --- | --- | --- |
| Inspect | 识别 profile、schema、存储权限、引用文件、数据规模、当前 writer 和 active leases | 打印支持范围和未识别项。未知 schema 不写入。旧库依然正常运行 |
| Snapshot | 在原 host 上用 [SQLite Online Backup API](https://www.sqlite.org/backup.html) 建立一致 snapshot，另存 manifest 与允许的附件 | 记录 source 与时间。不得只复制运行中的 `board.db`。附件在复制前后核对，发生变化的文件重试 |
| Dry run | 只读打开 snapshot，枚举冲突、丢失路径、unsupported commands、异常 refs、孤立关系和超限记录 | 明确会导入、原样归档、跳过、需人工决定的数量。没有静默丢弃 |
| Stage | 仅向新目录写入。依次导入 tracks、posts、relations、pins、inbox、ledger、metadata、历史 leases。重建 search 和 views | 同一来源同 key 同内容可重试。旧的不可变记录发生变化即隔离报告。可变 metadata 要逐项同步版本和删除标记 |
| Verify | 对比每表数量、原始字段与 digest、所有父子边及 backlinks、孤立记录、pins、附件和 CLI fixtures | 已支持数据零丢失。未解决冲突、遗漏正文或越权显示均否决切换。试导两次不产生新重复行 |
| Shadow | 保持旧库唯一写入，周期性从一致 snapshot 刷新只读副本。UI 明示 as-of、lag 与原始来源 | 对相同用户任务比较旧 CLI 与新系统。原 Board 无需升级即可继续工作 |
| Opt-in cutover | 按 project 确认 writer 清单。需要切换时短暂停止相关知识写入，重取最终 snapshot 并核对增量，再切换已登记入口 | 仍有旧 writer、依赖旧 post 的 lease 操作或无法复现的 guard 时，继续 shadow。新旧库不接受同一业务流的双写 |
| Rollback | 切回旧绑定。如新库已写入，先停止该库写入并导出自切换以来的 delta，保留新库和 snapshots | 未写入可立即回切。已有写入须核对 delta、处理编号冲突，保存无法降级表达的事项并明确告知，不声称原子双向回滚 |

**Stronghold 特别限制。** 先保留整个旧 host 的写入权。即使新库能显示旧的 ACTIVE lease，也不能据此续租、释放或授予新的 compute。若旧 `lease` 路径隐式依赖旧 tracks、BRIEF 或尚未迁移的 post，保持该 project 只读镜像。必须先完成独立 adapter 测试，或由用户确认把 operational authority 与新知识工作分开。切换不要求暂停无关项目。

## 4. 迁出、备份与长期兼容

- `backup` 生成完整可恢复的 SQLite snapshot，配对附件和 manifest。必须在干净目录做一次 restore rehearsal。旧格式备份独立保留。
- `export` 提供 versioned JSONL、可阅读 Markdown 和可选 attachments manifest。JSONL 覆盖原始 post、relations、pins、items、decisions 与项目元数据。历史 lease 信息只供审计。导出按 project 隔离，不包括 session credentials。跨项目引用默认只显示不泄露内容的占位。
- 对旧工具的 reverse export 只承诺可表达子集。新增的多条 review dispositions、consumer cursors 和分步 verification 需要保留在新格式中。明确导出差异，不改写原库。
- 版本提升前先备份。旧 binary 遇到更新的 schema 时拒绝写入，能识别的情况提供 read-only 模式。不做降级 DDL。未知 JSON fields 在原始记录中保留。
- 必测失败路径包括重复导入、导入中断、忙锁、磁盘写满、路径穿越、symlink 越界、两库同号、权限变化、错误 profile、并发 revision 与跨项目引用。每个失败都应能定位来源、对象 ID 和恢复方法，不把正文写进错误日志。
