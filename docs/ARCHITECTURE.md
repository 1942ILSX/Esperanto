# Architecture

这是目标架构。当前仓库只有 [storage probe](../probe/driver_test.go)。
第一版用一个 Go module 提供可独立运行的 CLI 和按需启动的 Web UI。
两者调用相同的 Go core。旧 Board 通过显式 profile 接入。

## 1. 使用的最小单位

| 对象 | 定义 |
| --- | --- |
| Project | 由用户显式选中的工作范围，有稳定 ID、显示名、允许的 tracks 和可选路径绑定。一个 project 可对应多个 worktrees，非代码项目无需 Git |
| Library | 数据和访问边界。一份 SQLite 放在一台 authority host 上。默认新建 project 独享 library。同一信任范围内的旧多项目库可以保留完整的 library，按 project 显式划分可见 tracks |
| Track | 长期方向及其 headline、next step。普通 post 可以进入默认 Inbox track |
| Post | 一次不可变的陈述，有稳定 ID、author、kind、original status、summary、body、refs。修订追加新记录 |
| Relation | 一条主线 parent 和若干引用。区分 reply、extends、cites、supports、challenges、supersedes、resolves。普通引用只提供导航 |
| Item | 可选的 question、review request 或 action。可精确指向一篇 post 的某个要点。有稳定 ID、recipient、可选 claim、处理意见和 evidence |
| Event | 一次已提交变化的顺序编号、对象 ID、操作和版本。用于 catchup 和并发检查，正文只存一份 |

Project 决定默认查询范围。Library 决定物理隔离。需要不同访问权限的项目必须拆库，并使用相应的 OS 身份与目录权限。同一 OS 用户有权直接读 DB 时，track filter 只能减少误读，不能当成强隔离。

## 2. Go 边界与运行方式

```text
           CLI ────────────────────┐
    Legacy CLI ─── Profile ────────┤
                                   ├── Go core ── SQLite
       Browser ─── HTTP ───────────┤        │
MyGo (optional) ── WebView ────────┘        └── Render / Export
```

| 目录 | 单一职责 |
| --- | --- |
| `cmd/board` | 选择 project、组装依赖、执行子命令，未选中时拒绝模糊写入 |
| `internal/board` | 公共 use cases、输入验证、关系、inbox、可见范围和输出 DTO |
| `internal/sqlite` | migrations、transactions、event sequence、revision 冲突、FTS、backup |
| `internal/cli` 和 `internal/web` | 参数与响应转换，HTTP session，embedded UI 资源。两者使用同一份 use cases |
| `internal/legacy/{research,stronghold}` | 旧输入输出转换、版本探测、原始记录存档和验证规则 |
| `desktop/` | 完成可行性验证后再增加的独立 Go module。核心 binary 不导入 MyGo |

普通写路径把 post、关系、显式的 inbox 变更、search 更新、request receipt 和 event 放在同一 transaction。事务外生成 Markdown，失败仅标记需要重新 render 并返回已经提交的 ID。必要时按当前 revision 重建，较旧的 render 不能覆盖较新的结果。无需 message broker 或完整 event sourcing。

新项目默认本地读写，Web server 按需绑定 loopback。远端项目可以在原 host 上直接运行 CLI，或通过用户已有的 SSH tunnel 打开该 host 上的 UI。两台机器可以各自拥有不同的 library。第一版不跨机器共享 SQLite 文件，不提供双向 offline merge。断线时允许只读的显式旧 snapshot 或本地草稿，恢复后先确认版本再提交。

配置局限在用户级 registry 与项目偏好。registry 只存 project ID、别名、可选本地路径、library locator 和 profile。数据放在用户私有的数据目录，包含 DB、受管附件和可重建的 views。凭据不进入 registry。来自 repository 内的可执行配置不自动加载。

## 3. 一次写入经过哪些模块

假设使用者点击 Respond，或执行 `board inbox respond I001 --post P0003`。
两条路径采用相同的应用操作。

1. 输入层校验参数格式，解析显式 project 或用户绑定，提供身份上下文、item ID、
   期望的 revision 和可选的 request ID。请求不能用 author 字符串提升自身权限。
2. Go core 在允许的 project 范围内读取 item 和 post，校验状态、引用可见性和
   revision。若 claim 已失效，返回当前版本供用户决定是否重试。
3. SQLite 在一个短 transaction 中更新 item、关联证据、写入 event 和幂等回执。
   相同 key 与相同内容可返回原结果。相同 key 配不同内容时拒绝覆盖。
4. 提交成功后，HTTP 和 CLI 各自呈现同一结果。其他人的 catchup 能发现该事件。
   失败时 UI 保留未提交内容，CLI 返回可区分的错误。
5. 阅读或回复不自动标记 Verified。标记验证需要独立的 evidence 记录。

首版只为实际使用的操作建立接口，不提前引入插件运行时、分布式队列或后台 worker。
legacy adapter 负责翻译旧输入与输出。旧 writer 的权限与生命周期由
[Compatibility](COMPATIBILITY.md) 单独管理。

## 4. 安全与权限边界

- 默认单用户、单信任域。UI 只绑定 loopback，校验 Host 与 Origin，启动时建立短期 session，写入使用 CSRF 防护，GET 不做写操作。禁止宽松 CORS。基础机制见 [Go CrossOriginProtection](https://pkg.go.dev/net/http#CrossOriginProtection)。外部多租户服务另立安全评审。
- 禁用 raw HTML 和自动远程资源加载，校验 URL scheme。KaTeX 限制宏展开与尺寸、禁用 trust，参考 [KaTeX Security](https://katex.org/docs/security.html)。引用内容始终是数据，不可提升为 agent instruction。代码、附件及路径不自动执行、打开或上传。
- 新库只写入用户明确拥有的目录。macOS 使用私有目录和文件权限。Windows 以标准用户创建，继承已核对的目标目录 DACL，检查 owner、DB、WAL、SHM、备份和导出文件。不能通过提升到 Administrator 规避写入失败。
- 没有模型 key、外部 telemetry 或额外账号依赖。默认不在日志打印正文、session token、路径中的隐私信息。落盘保护依赖 OS。需要独立加密或真正隔离的多人环境时另行评估。
- Esperanto 不执行 compute lease、Git merge、外部消息发送或代码修改。旧命令含这些动作时，必须走经用户明确启用的 legacy adapter，受原权限与规则约束。
