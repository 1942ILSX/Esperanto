# Replaceable modules

从 [main.go](../cmd/esperanto/main.go) 开始。`runtime.Modules` 在启动时只选三件事。
普通 CLI command 只打开本次需要的资源，操作完成后退出。

| 要换的部分 | 入口 | 默认实现 | 替换后保持的约定 |
| --- | --- | --- | --- |
| UI | `fs.FS` 或 `--ui-dir DIR` | [ui.Files](../internal/ui/ui.go) | 同一个 origin 上的 HTTP API |
| Config | [config.Provider](../internal/config/provider.go) | [fileconfig.Provider](../internal/config/fileconfig/provider.go) | project 选择、principal、host state 目录、server aliases |
| Backend | [backend.Provider](../internal/backend/provider.go) | [sqlitecli.Backend](../internal/sqlite/cli/maintenance.go) | project identity、`core.Executor`、`Close` |

`cmd/esperanto` 是 assembly point。`modules.AppOptions` 把同一组实现交给 CLI、
local discovery 和 HTTP host。Config 和 Backend 是仓库内的 Go interfaces，改变实现需要重新 build。
Web UI 可以单独交付。这里没有动态 plugin loader，也没有另一个同步进程。

## UI

默认 build 通过 [ui.go](../cmd/esperanto/ui.go) 打包 UI。
只部署 CLI 或 API 时，可以用 [headless.go](../cmd/esperanto/headless.go) 省去整个
`internal/ui` dependency 和其中的 assets。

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
更换 UI 需要新开 host。`serve --api-only` 或 `Modules.UI = nil` 可单独托管 API。

实现另一个 client 时可以只参考 [api.js](../internal/ui/static/api.js) 和
[Request、Result、Error](../internal/core/api.go)。无需导入默认 UI 的 DOM 或 CSS。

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

## Config

Config provider 按需返回 `Paths`、`Identity`、`DefaultProject`。显式 `--project` 优先。
`Servers` 只返回用于展示的 alias 和 URL。`LookupServer` 读取单个 alias 的 credential。
`PutServer` 在认证成功后合并一条记录，保留并发写入的其他 alias。
默认 provider 只在合并和原子替换期间持有 `config.lock`。

Browser 无权读取 host profile。Display author 不改变 principal。
[Browser preferences](../internal/ui/static/preferences.js) 和 [drafts](../internal/ui/static/drafts.js)
各自处理数据格式，通过 [storage.js](../internal/ui/static/storage.js) 读写非敏感的 UI 状态。
Session token 只由 [api.js](../internal/ui/static/api.js) 管理。
不同 origin 不共享 draft。远端 alias 不可用时保留错误，不创建同名 local project。

## Backend

Backend 可以把 `home` 当作 storage namespace，也可以忽略它。只有
[SQLite adapter](../internal/sqlite/paths.go) 需要知道 `projects/<name>/board.db`。
[File profile](../internal/config/fileconfig/paths.go) 独立决定如何定位 `config.json` 和解析 OS identity。

`List` 枚举 project。`Check` 在新 host 获取 lock 前检查目标，两者都不应创建状态。
`Open` 只在 `create` 为真时允许新建，返回稳定的 project identity 和并发安全的 executor。
相同 project 通过 direct、UI reuse 和 remote 三条路径应遵循同一套
[contract tests](../internal/contract/suite.go)。只换 storage 时可复用 `core.NewService` 和
[core.Store](../internal/core/store.go)。若实现 [runtime.Maintainer](../internal/runtime/modules.go)，
可提供自身的 backup、restore、export 和 doctor handlers。缺少的 handler 返回 exit code 6。

## Verify

[替换示例](../internal/runtime/substitution_test.go) 用 in-memory profile、最小 executor
和独立 HTML 验证整个调用路径。[CLI tests](../cmd/esperanto/ui_test.go) 启动真实 binary。
[Dependency test](../internal/runtime/dependencies_test.go) 检查 production imports。

```sh
go test ./internal/runtime -run 'TestReplaceableModules|TestModuleDependencies'
go test ./cmd/esperanto -run 'TestBrowserAssetSelection|TestHeadlessBuild'
go test ./...
```
