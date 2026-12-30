# Contributing to Esperanto

## 开始工作

用 GoLand 打开包含 [go.mod](go.mod) 的 repository 根目录。
当前 Go module 为 `github.com/1942ILSX/Esperanto`，最低版本为 Go 1.27.5，
唯一直接外部依赖为 `modernc.org/sqlite v1.64.0`。
从[公开 Go 入口](esperanto.go)选择 UI、Config 和 Backend。修改 provider 时先看[替换说明](docs/MODULES.md)。
可执行应用程序入口位于 [`cmd/esperanto`](cmd/esperanto)，历史存储验证保留在
[probe](probe/driver_test.go)。

1. 先读 [README](README.md) 和 [Roadmap](docs/ROADMAP.md)，确认当前交付与验证边界。
2. 修改代码或文档时按 [Google Style Guide skill](.agents/skills/google-styleguide/SKILL.md)
   找到相应语言的官方指南。Go 文件使用 `gofmt`。
3. 英文保留 API、flag、enum、状态、类型和协议术语。清楚区分已实测结果、
   交叉编译与待实机验证项目。

## 本地验证

在 repository 根目录运行以下命令。`gofmt -l` 列出的文件需要检查。

```sh
gofmt -l .
go mod verify
go vet ./...
go test -race -count=1 ./...
node --test ui/js_test/*.test.mjs
git diff --check
```

在未启用 CGO 或未安装 GCC 的 Windows 环境中，请用 `go test -count=1 ./...` 替代 `-race`。

按需运行的专项测试：

```sh
# 10,000-post 真实 binary 性能基准（local-direct / local-ui-reuse / remote-serve）
ESPERANTO_RUN_BENCH10K=1 go test -v -run TestBench10kPostsCLI ./internal/runtime

# Fuzzing 示例（仓库含 9 个 Fuzz targets）
go test -fuzz='^FuzzParseArgs$' -fuzztime=10s ./internal/cli

# 复现 SQLite probe 并发检查
go test -count=10 -run '^TestLocalBoard$' -v ./probe
```

在 macOS 或 Linux 上可交叉编译 Windows binary 与测试。输出位于本地忽略目录。

```sh
mkdir -p bin
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o bin/esperanto.exe ./cmd/esperanto
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go test -c -o bin/probe.test.exe ./probe
```

Windows 上的 ACL、`LockFileEx` 文件锁、路径规则和进程中断仍需在 Windows 实机验证。
记录结果时注明运行平台、Go 版本及测试范围。

## 可选的 Browser smoke test

[Handoff](ui/browser_test/handoff.mjs) 用临时 `ESPERANTO_HOME`、loopback server 和
独立 browser profile，在 1440 px 和 375 px 下验证 Web UI 发出 Review、CLI
读取 reference 并回复、Web UI 核验 evidence、CLI 回读状态的完整过程。
交换角色后，CLI 提出 Review，Web UI 在刷新后恢复 draft 并提交回复。CLI 核验后，
Web UI 再执行 ACK，并确认另一位 consumer 的进度保持独立。
测试使用 synthetic data，拦截页面的外部请求，不读写系统 clipboard。

[Research workflow](ui/browser_test/research.mjs) 在同样两种宽度下启用 Plugin，
导入并修订 Card、建立引用、重开 Ledger、选择 Baseline 和设置 Profile，
再由 CLI 回读。它还模拟了 Plugin discovery 慢于 Track 的情况。

本项单独需要 Node.js、Playwright 和 Chromium。可以用已有的 Playwright 环境，
或在 repository 外安装它并用 `NODE_PATH` 指向对应的 `node_modules`。
默认启动 Playwright 的 Chromium。也可设置 `ESPERANTO_TEST_BROWSER` 指向本地 Chrome executable。
常规 `go test` 和 `node --test ui/js_test/*.test.mjs` 均不需要 Playwright。

```sh
go build -o esperanto ./cmd/esperanto
node --test ui/browser_test/handoff.mjs ui/browser_test/research.mjs

# 用独立的 UI directory 和 headless binary 重跑同一条路径
go build -tags=headless -o esperanto-headless ./cmd/esperanto
ESPERANTO_TEST_BIN=./esperanto-headless ESPERANTO_TEST_UI_DIR=./ui/static \
  node --test ui/browser_test/handoff.mjs ui/browser_test/research.mjs
```

## 变更与验证

- 修改 CLI 时一并更新 `--help` 和示例。用 synthetic fixtures 检查 stdout、stderr、
  exit code，以及成功或出错后是否退出。无需先启动 GUI。
- 用同一组 contract tests 检查本地直接调用、复用 Web UI backend、远端 API
  三条路径的结果、权限与错误。检查本地 UI 退出后的进程和 listener。
  模拟远端断线和回执丢失，确认没有误写本地或重复发帖。
- 普通讨论无需填写 review request，也无需修改参与项目的 Git hooks 或 CI。
- 真实项目数据、私人对话、附件、密钥、个人目录和 IDE 配置留在 Git 之外。
  提交前检查 `git diff --cached`，尤其注意 SQLite sidecars 和示例路径。
- 更新交互时同步 [Workflows](docs/WORKFLOWS.md)，调整 Go package 职责时同步
  [Architecture](docs/ARCHITECTURE.md)。实验结果注明证据和适用条件。
