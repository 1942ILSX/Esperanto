# Contributing to Esperanto

## 开始工作

用 GoLand 打开包含 [go.mod](go.mod) 的 repository 根目录。
当前 Go module 为 `github.com/1942ILSX/Esperanto`，最低版本为 Go 1.27。
可执行的测试在 [probe](probe/driver_test.go)。项目目前没有需要启动的 server。

1. 先读 [README](README.md) 和 [Roadmap](docs/ROADMAP.md)，确认当前交付范围。
2. 修改代码或文档时按 [Google Style Guide skill](.agents/skills/google-styleguide/SKILL.md)
   找到相应语言的官方指南。Go 文件使用 `gofmt`。
3. 英文保留 API、flag、enum、状态、类型和协议术语。示例清楚区分拟定行为与可运行命令。

## 本地验证

在 repository 根目录运行以下命令。`gofmt -l` 列出的文件需要检查。

```sh
gofmt -l .
go mod verify
go test -count=1 ./...
go vet ./...
git diff --check
```

需要复现 SQLite probe 的并发检查时，使用下列命令。

```sh
go test -count=10 -run '^TestLocalBoard$' -v ./probe
```

在 macOS 或 Linux 上可交叉编译 Windows 测试。输出位于本地忽略目录。

```sh
mkdir -p bin
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go test -c -o bin/probe.test.exe ./probe
```

Windows 上的 ACL、文件锁、路径和进程中断仍需在 Windows 实机验证。
记录结果时注明运行平台、Go 版本及测试范围。

## 变更与数据边界

- 修改 CLI 时，先说明受影响的 profile。新增 fixtures 应覆盖正常响应、错误、
  stdout、stderr 和 exit code。UI 与 CLI 使用相同的业务操作。
- 为 migration 使用临时目录和 synthetic fixtures。测试失败后原始输入仍应可读。
  旧库的 live writer、lease 和账号权限不属于默认测试环境。
- 保持数据库、私人对话、附件、密钥、个人目录、真实导出和 IDE 配置留在 Git 之外。
  提交前检查 `git diff --cached`，尤其注意 SQLite sidecars 和示例路径。
- 文档按职责维护。流程改动更新 [Workflows](docs/WORKFLOWS.md)，模块边界更新
  [Architecture](docs/ARCHITECTURE.md)，兼容行为更新
  [Compatibility](docs/COMPATIBILITY.md)。实验结果注明证据和适用条件。
