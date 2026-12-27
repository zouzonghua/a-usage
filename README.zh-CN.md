# agent-usage

[English](README.md) | 简体中文

Agent Usage. 查看 Codex、Antigravity 的用量和额度，管理多个账号。

macOS 菜单栏应用 · macOS/Linux CLI · Go + Swift · 零第三方依赖。

## 安装

从 [Releases](https://github.com/zouzonghua/agent-usage/releases) 下载。

macOS 14+：将 DMG 内的应用拖入 Applications 后打开（如有提示，在「隐私与安全性」中允许）。可在菜单中选择「安装 CLI…」，将 `au` 链接到 `~/.local/bin`；无需额外程序或修改 Shell 配置。通过应用检查更新即可同时升级 CLI。

Linux x86_64：

```sh
sha256sum -c agent-usage-linux.sha256
mkdir -p ~/.local/bin
install -m 755 agent-usage-linux ~/.local/bin/au
```

确保 `~/.local/bin` 在 PATH 中。旧版 `cu` 可继续更新使用；账号数据保持原位。

## 使用

```sh
au status
au login
au accounts
au switch <id>
au update  # 仅 Linux
```

已保存的 UUID 自动识别供应商。更多命令见 `au --help` 或 `au <command> --help`。

Codex 需要 OAuth 文件凭据（`cli_auth_credentials_store = "file"`），Antigravity 需要 `agy`。Linux 切换 Codex 前停止对应 daemon（可能中断任务）；若仍有会话打开，请正常退出后重试。Antigravity 会关闭其进程。macOS 需手动重启会话。旧版不兼容账号仍可通过 macOS 应用管理。

## 开发

```sh
go test ./...
go build -o au ./cmd/au
swift run CodexUsage
```

macOS 使用原生 Swift 界面；CLI 与 macOS 应用共享 Go 核心。
