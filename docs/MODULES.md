# Replaceable modules

从 [main.go](../cmd/esperanto/main.go) 开始。它为 [esperanto.App](../esperanto.go) 选择三个相互独立的实现。
普通 CLI command 只打开本次需要的资源，操作完成后退出。

| 要换的部分 | 入口 | 默认实现 | 替换后保持的约定 |
| --- | --- | --- | --- |
| UI | `fs.FS` 或 `--ui-dir DIR` | [ui.Files](../ui/ui.go) | 同一个 origin 上的 HTTP API |
| Config | [config.Provider](../config/provider.go) | [fileconfig.Provider](../config/fileconfig/provider.go) | project 选择、principal、host state 目录、server aliases |
| Backend | [backend.Provider](../backend/provider.go) | [sqlite.New](../backend/sqlite/sqlite.go) | project identity、`core.Executor`、`Close` |

## Go integration

可以在独立的 Go module 中使用 `github.com/1942ILSX/Esperanto`。开发时让 `go.mod`
的 `replace` 指向包含这些 package 的 checkout。Config 和 Backend 在 build 时选定。
Web UI 也可在启动 host 时用 `--ui-dir` 覆盖。

```go
app := esperanto.App{
    Config:  fileconfig.Provider{},
    Backend: sqlite.New(),
    UI:      ui.Files(),
}
code := app.Run(ctx, []string{"-p", "atlas", "brief", "--json"})
```

上例使用 `config/fileconfig`、`backend/sqlite` 和 `ui`。只替换一个字段时，其他两个
保持原样。只 import 主 package 不会链接默认实现。[完整示例](../example_test.go) 自定义了
project 选择和 stdout。`App.Run` 接收不含 executable 名的 args，返回 exit code。
默认使用标准 streams。只有设置 `OpenBrowser` 后才会自动打开 browser。
由调用方 cancel context 来结束前台 `serve` 或 `ui`。

只连接远端时可用 `esperanto.App{Config: profile}`。`projects` 列出 aliases，
`-p lab/atlas` 仍通过配置的 host 读写。没有 Backend 时，即使本机正在运行同名 host，
`-p atlas` 也会失败。缺少 UI 不影响使用远端 host 的 UI。

### Native UI and Go agents

用 `App.Execute` 直接拿到 `core.Result`。调用方显式选择 project，可以使用
`app.Config.DefaultProject()`。空字符串会返回 `invalid`，避免在切换 project 时误写。

```go
result, err := app.Execute(ctx, "lab/atlas", core.Request{
    Op: core.OpBrief, Compact: true,
})
```

[完整示例](../example_test.go) 包含 local write。方法不解析 CLI flags，不读写 streams，
也不启动 listener。`atlas` 复用运行中的 local host，未运行时直接访问 Backend。
`lab/atlas` 始终通过已配置的 alias。每次调用返回前释放自己打开的 project。

对需要重试的 write，在第一次提交前生成一个 `RequestID`，重试时原样使用。
省略时每次调用都会生成新 ID。用 `errors.As(err, &opErr)` 读取 `var opErr *core.Error`
中的 Code、Message 和 RequestID。检查 `err` 后再读取 result。

### Portable reference

`core.Reference` 在 Web UI、CLI 和 native client 间传递同一条记录的地址。

```json
{"project":{"name":"atlas","id":"example-project-id"},"target":"P0001"}
```

Receiver 选择 `atlas` 或自己的 `lab/atlas`。CLI 用 `show - --compact` 从 stdin 接收，
Go 调用 `app.ReadReference(ctx, "lab/atlas", record)`。两者都在 `show` 前核对打开的
project，保留完整目标和关联记录的 preview。Reference 本身不选择 server 或授权访问。
它指向确切的 Post ID 或 Review ID，不冻结后续的 Review 状态变化。
`App.ReadReference` 需要支持 compact 的 host。对旧 host，可用新版 CLI 的 `show -` 省去 compact。

## UI

默认 build 通过 [ui.go](../cmd/esperanto/ui.go) 打包 UI。
只部署 CLI 或 API 时，可以用 [headless.go](../cmd/esperanto/headless.go) 省去整个
`ui` dependency 和其中的 assets。

```sh
go build -tags=headless -o esperanto ./cmd/esperanto
```

在这个 build 中，`serve` 默认只提供 API。`ui` 仍会复用已有的 UI host，
也能打开远端 UI。启动新的本地 UI 需要 `--ui-dir DIR`，否则以 exit code 6 退出。
常规 build 的 `serve --api-only` 只影响当前 host，binary 仍然包含默认 UI。

`ui --ui-dir DIR` 和 `serve --ui-dir DIR` 直接读取可信的 public build。
`DIR/index.html` 为入口。只放可以公开的文件，因为登录前就能请求这些 assets。
使用独立的 JS、CSS 和本地 fonts。CSP 限制 inline script、远端资源与跨站请求。
每个 asset 上限 16 MiB。隐藏路径、未知扩展名和指向目录外的 symlink 不会被公开。
更换 UI 需要新开 host。`serve --api-only` 或 `App.UI = nil` 可单独托管 API。

实现另一个 client 时可以只参考 [api.js](../ui/static/api.js) 和
[Request、Result、Error](../core/api.go)。无需导入默认 UI 的 DOM 或 CSS。

1. 所有 API 请求带 `X-Esperanto-Version: 1`。从同一 origin 发出
   `POST /api/v1/session`，用 JSON `{"token":"…"}` 提交一次性 code 或 host 的
   browser credential。不要在 URL、log、draft 或 preference 中放 credential。
2. 登录返回 `project`、`session_token`、`ephemeral` 及 `capabilities`。
   后续请求带 `X-Session-Token`。新 tab 可以重新登录。`GET /api/v1/session`
   检查 session，`DELETE /api/v1/session` 注销。
3. `POST /api/v1/execute` 额外带 `X-Project-ID`，发送 JSON，例如 `{"op":"brief","actor":"human"}`。
   写入前生成 `request_id`。只在原请求内容不变时用同一个 ID 重试。
   收到成功响应时核对 `schema_version`、`project.id`、`project.name` 和 `request_id`。
   如果响应错配，不要直接以新 ID 重发。先核对目标和原操作的结果。
   HTTP error 的 JSON 包含 `error.code` 和 `error.message`。遇到 conflict 先取回当前记录。
4. `capabilities.heartbeat_ms` 大于零时，按该间隔 `POST /api/v1/heartbeat`。
   `can_quit` 为真时才显示 `POST /api/v1/quit`。两者都用 session token。
   对没有 capabilities 的旧 host，默认 UI 仍能读 `ephemeral`。
5. 对 `execute` 设置 `X-Esperanto-Page-Info: 1` 接收非零的 `item_total`、
   `needs_you_total`、`waiting_total` 和 `offset`。选择 compact 也会开启这些字段。
   旧 client 会拒绝未知字段，默认响应继续使用初版 API v1 的字段集合。
6. `compact_reads` 为真时，`show`、`thread`、`brief`、`list_posts` 和 `search` 支持
   `"compact":true`。保留目标 `post`，`posts`、`recent_decisions` 和 `backlinks` 中
   被省略正文的记录以 `truncated: true` 标注。`thread_pages` 为真时，`depth: 1` 的
   `thread` 支持 `offset`，`total` 指邻居总数，`omitted` 指当前页之后的数量。
   非零 `offset` 必须原样返回。旧 host 可能忽略它，不能把重复的第一页当成后续页。
7. `review_queues` 为真时，`list_items` 支持 `filter: "needs-you"` 和 `filter: "waiting"`。
   `actor` 选择个人队列，`author` 只筛选发起人。先按 claim 和 recipient 筛选，再用
   `offset` 和 `limit` 翻页。`list_items` 和 `catchup` 也可以指定 `compact: true`。
   列表中 `item.truncated` 表示正文预览或省略了 Quote、Note。用 `show` 读取完整 item。
   在 compact 模式下，`show` 和 `thread` 为每篇 Post 附上最新 4 条 Review。
   `item_total` 累计当前结果内各 Post 的 Review 总数，按 Post 查询 `list_items`
   并传入 `post_id` 和 `filter: "all"` 可翻阅该 Post 的全部 Review。
8. `capabilities.history` 为真时，可以发送 `{"op":"history","target":"I001"}`
   或 `{"op":"history","track":"search"}`。按 `seq` 递增返回 `events`，用
   `limit` 和 `offset` 翻页。在 `execute` 上设置 `X-Esperanto-History: 1`，
   让 `show`、`thread` 和 `catchup` 也返回 `event.change`。这个 header 独立于
   `X-Esperanto-Page-Info` 和 `compact`，保证旧 API v1 client 仍然能解析结果。
   `show` 的 item 带前 6 条 event。`thread` 在 `include_history` 时最多附上 6 次
   review 操作，`truncated` 表示尚有未列出的操作，Post 分页仍用 `more` 和 `offset`。

9. `capabilities.fold_by_track` 为真时，可以发送
   `{"op":"brief","fold_by_track":true,"limit":4,"offset":0}`。
   按 name 对有当前 Post 的 Track 分页。`tracks[i]` 和 `posts[i]` 一一对应。
   展开时用 `list_posts` 并指定 `track`。`fold_by_track` 与 `include_history` 互斥。
10. 使用 `X-Esperanto-Review-Context: 1` 接收 Item 的 `implementation_version`、
    `verified_implementation_version` 和 `verification_kind`。compact 结果中，
    没有 Summary 的修订版 Decision 和 Proposal 会返回 `post.preview`。
    这些字段独立于 history header。旧 host 缺少相应字段时，读取新 Post 的原文再判断。

## Config

Config provider 按需返回 `Paths`、`Identity`、`DefaultProject`。显式 `--project` 优先。
`Servers` 只返回用于展示的 alias 和 URL。`LookupServer` 读取单个 alias 的 credential。
`PutServer` 在认证成功后合并一条记录，保留并发写入的其他 alias。
新建的 alias 带有 `ServerConfig.ProjectID`，存取时保留它。旧 alias 的 ID 为空，
在下次显式 `connect` 时绑定。remote-only client 的 `connect`、`projects` 和
remote 操作都只依赖 profile，不要求能读写 local project 的目录。
默认 provider 只在合并和原子替换期间持有 `config.lock`。

Browser 无权读取 host profile。Display author 不改变 principal。
[Browser preferences](../ui/static/preferences.js) 和 [drafts](../ui/static/drafts.js)
各自处理数据格式，通过 [storage.js](../ui/static/storage.js) 读写非敏感的 UI 状态。
Session token 只由 [api.js](../ui/static/api.js) 管理。
不同 origin 不共享 draft。远端 alias 不可用时保留错误，不创建同名 local project。

## Backend

Backend 可以把 `home` 当作 storage namespace，也可以忽略它。只有
[SQLite adapter](../internal/sqlite/paths.go) 需要知道 `projects/<name>/board.db`。
[File profile](../config/fileconfig/paths.go) 独立决定如何定位 `config.json` 和解析 OS identity。

`List` 枚举 project。`Check` 在新 host 获取 lock 前检查目标，两者都不应创建状态。
`Open` 只在 `create` 为真时允许新建，返回稳定的 project identity 和并发安全的 executor。
相同 project 通过 direct、UI reuse 和 remote 三条路径应遵循同一套
[contract tests](../backend/contract/suite.go)。只换 storage 时可复用 `core.NewService` 和
[core.Store](../core/store.go)。自行实现 executor 时，使用 `core.IdentityFromContext(ctx)`
读取 principal，保持 `core.SchemaVersion`、project 和 request ID 一致。用
`contract.RunSuite` 检查行为。

`WriteTx.AppendEvent` 需要一起保存 `Event.Change`，并由 `ListEventsSince` 原样返回。
对较大的 project，可在 `ReadTx` 实现 [core.HistoryReader](../core/history.go)
加速按 item 或 track 的查询。没有这个 interface 时，core 会分页读取 event。
保存 Item 时保留 Implementation 和 Verification 对应的 version，
也可像 [SQLite Backend](../internal/sqlite/review_versions.go) 一样按 event 顺序推导。

### Optional maintenance

[四个 interface](../backend/maintenance.go) 可以独立实现。只提供 `DoctorProvider` 的 Backend
能执行 `doctor`，其余三个命令返回 exit code 6。默认 SQLite Backend 全部实现。
[Runtime](../internal/runtime/maintenance.go) 负责 local project 选择、host lock、输出和
exit code。Backend 只接收 context、home、project 名和操作参数，返回 typed report 或 error。

- `BackupProvider` 和 `ExportProvider` 读取一致的 snapshot，写入新文件。
- `RestoreProvider.CheckRestore` 在加锁前只读检查。`Restore` 在锁内再次确认目标可用，只能创建新 project。
- `DoctorProvider` 返回只读检查结果。Runtime 另外检查当前 host 的 lock 和 endpoint。
  已损坏的存储可以返回 `OK=false` 和诊断详情。Report 不应包含 credential。

## Plugins

用 `sqlite.WithPlugins(plugins...)` 或 `core.NewServiceWithPlugins(store, plugins...)`
安装受信任的 [Plugin](../core/plugin.go)。内置 Plugin 按 Project 启用。不同 Backend 可选择
在 transaction 上实现 [PluginStorage 和 PluginStorageWriter](../core/plugin_store.go)。
存储独立的 data version，不兼容的版本保持不可用。禁用 Plugin 保留所有 revision。
SQLite 首次启用时才创建两张表。Backup 和 Restore 包含这两张表。

- `{"op":"plugins"}` 读取已安装的 Manifest 和 Project 设置。`plugin_set` 带
  `"plugin":{"name":"NAME","version":1,"action":"enable"}` 或 `disable`。
- `plugin_read` 和 `plugin_write` 通过同一 envelope 调用 Manifest 中的 action。
  `plugin.input` 传入该 action 接受的 JSON，输出保存在 `extensions[NAME]`。
  同一个 Request ID 重试时保持原始 action 和 input 一致。
- `post`、`reply` 和 `revise` 可以附带一个声明过的 attachment action。Post、attachment、
  Event 和 Request receipt 共用一次 transaction。普通 read 的 Plugin preview 失败只产生
  `plugin_warnings`。Plugin 内部 revision 不推进讨论的 ACK 或改变 Review 状态。
- API v1 Client 在 `execute` 上设置 `X-Esperanto-Plugins: 1` 接收普通操作的扩展字段。
  Browser 先检查 `capabilities.plugins`。旧 Client 的普通操作沿用原有字段。
  Web UI 只从已打包的 components 选择界面，Manifest 不能指定脚本、命令或远端地址。

## Verify

[替换示例](../internal/runtime/substitution_test.go) 用 in-memory profile、最小 executor
和独立 HTML 验证整个调用路径。[CLI tests](../cmd/esperanto/ui_test.go) 启动真实 binary。
[Dependency test](../internal/runtime/dependencies_test.go) 检查 production imports。

```sh
go test . -run ExampleApp
go test ./internal/runtime -run 'TestReplaceableModules|TestOptionalMaintenance|TestModuleDependencies'
go test ./cmd/esperanto -run 'TestBrowserAssetSelection|TestHeadlessBuild'
go test ./...
```
