# agent-usage

English | [简体中文](README.zh-CN.md)

Agent Usage. View Codex and Antigravity usage and quotas, and manage multiple accounts.

macOS menu bar · macOS/Linux CLI · Go + Swift · No third-party dependencies.

## Install

Download from [Releases](https://github.com/zouzonghua/agent-usage/releases).

macOS 14+: Drag the app from the DMG into Applications and open it (allow in Privacy & Security if prompted). Choose **Install CLI…** in the menu to link `au` to `~/.local/bin` (optional). No extra binary or shell configuration changes. Use the app’s Check for Updates to update both.

Linux x86_64:

```sh
sha256sum -c agent-usage-linux.sha256
mkdir -p ~/.local/bin
install -m 755 agent-usage-linux ~/.local/bin/au
```

Ensure `~/.local/bin` is in your PATH. The previous `cu` command remains compatible, and account data stays in place.

## Usage

```sh
au status
au login
au accounts
au switch <id>
au update  # Linux only
```

Saved UUIDs select the provider automatically. See `au --help` or `au <command> --help`.

Codex requires OAuth file credentials (`cli_auth_credentials_store = "file"`); Antigravity requires `agy`. On Linux, Codex switch stops its managed daemon before replacing credentials (may interrupt work); if sessions remain open, exit normally and retry. Antigravity closes its processes. On macOS, restart sessions manually. Unsupported legacy accounts remain available in the macOS app.

## Development

```sh
go test ./...
go build -o au ./cmd/au
swift run CodexUsage
```

The native Swift macOS interface shares its Go core with the CLI.
