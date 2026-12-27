# a-usage

English | [简体中文](README.zh-CN.md)

Agent Usage. View Codex and Antigravity usage and quotas, and manage multiple accounts.

macOS menu bar · Linux CLI · Go + Swift · No third-party dependencies.

## Install

Download from [Releases](https://github.com/zouzonghua/a-usage/releases).

macOS 14+: Open the DMG and drag the app into Applications. On first launch, you may need to allow it in Privacy & Security.

Linux x86_64:

```sh
sha256sum -c a-usage-linux.sha256
mkdir -p ~/.local/bin
install -m 755 a-usage-linux ~/.local/bin/au
```

Ensure `~/.local/bin` is in your PATH. The previous `cu` command remains compatible, and account data stays in place.

## Usage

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

Codex requires OAuth file credentials (`cli_auth_credentials_store = "file"`); Antigravity requires `agy`. Switching accounts closes the corresponding running sessions.

## Development

```sh
go test ./...
go build -o au ./cmd/au
swift run CodexUsage
```

The native Swift macOS interface shares its Go core with the Linux CLI.
