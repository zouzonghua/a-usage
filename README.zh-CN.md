# a-usage

[English](README.md) | 简体中文

Agent Usage. 查看 Codex、Antigravity 的用量和额度，管理多个账号。

macOS 菜单栏应用 · Linux CLI · Go + Swift · 零第三方依赖。

## 安装

从 [Releases](https://github.com/zouzonghua/a-usage/releases) 下载。

macOS 14+：打开 DMG，将应用拖入 Applications。首次打开可能需在系统的「隐私与安全性」中允许。

Linux x86_64：

```sh
sha256sum -c a-usage-linux.sha256
mkdir -p ~/.local/bin
install -m 755 a-usage-linux ~/.local/bin/au
```

确保 `~/.local/bin` 在 PATH 中。旧版 `cu` 可继续更新使用；账号数据保持原位。

## 使用

```sh
au status
au status -p codex
au status -p antigravity
au status --json

au login
au accounts
au switch <id>
au remove <id>

au update
au update --beta
```

Codex 需要 OAuth 文件凭据（`cli_auth_credentials_store = "file"`），Antigravity 需要 `agy`。切换账号会关闭对应的当前运行会话。

## 开发

```sh
go test ./...
go build -o au ./cmd/au
swift run CodexUsage
```

macOS 使用原生 Swift 界面；Linux CLI 与 macOS 共享 Go 核心。
