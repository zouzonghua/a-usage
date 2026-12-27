#!/usr/bin/env bash
set -euo pipefail
helper="${1:?Pass the absolute CLI path}"
# Linux switch closes matching processes. Never exercise it outside a private
# PID namespace; every credential used in these tests is synthetic.
if [[ "$(uname -s)" == Linux && "$$" != 1 ]]; then
    echo 'Run this test inside a private PID namespace' >&2
    exit 1
fi

fixture="$(mktemp -d)"
trap 'rm -rf "$fixture"' EXIT
export HOME="$fixture"
export XDG_DATA_HOME="$fixture/data"
export CODEX_HOME="$fixture/codex"
export ANTIGRAVITY_HOME="$fixture/agy"
export CFFIXED_USER_HOME="$fixture"
root="$XDG_DATA_HOME/CodexUsage"
if [[ "$(uname -s)" == Darwin ]]; then
    root="$HOME/Library/Application Support/CodexUsage"
fi
codex_id=aabbccdd-0001-4000-8000-000000000001
agy_id=aabbccdd-0002-4000-8000-000000000002
collision=aabbccdd-0003-4000-8000-000000000003
missing=aabbccdd-0004-4000-8000-000000000004
token=antigravity-oauth-token-unified
mkdir -p "$fixture/bin" "$CODEX_HOME" "$ANTIGRAVITY_HOME" \
    "$root/accounts/$codex_id" "$root/antigravity-accounts/$agy_id" \
    "$root/accounts/$collision" "$root/antigravity-accounts/$collision"
ln -s "$helper" "$fixture/bin/au"
ln -s "$helper" "$fixture/bin/cu"
au="$fixture/bin/au"
cu="$fixture/bin/cu"

# Main help is a concise command list with details in each command's help.
"$au" --help > "$fixture/help"
for command in status accounts login import switch remove update; do
    grep -q "^  $command" "$fixture/help"
done
grep -q -- '--provider <name>' "$fixture/help"
if grep -Eq 'SIGTERM|SIGKILL|macOS|Linux|device authorization|--browser|automation|--beta' "$fixture/help"; then
    echo 'Detailed help unexpectedly returned to the main command list' >&2
    exit 1
fi
"$cu" switch --help > "$fixture/switch-help"
grep -q 'Automatically find the provider' "$fixture/switch-help"
grep -q 'both providers' "$fixture/switch-help"
grep -q 'SIGTERM' "$fixture/switch-help"
grep -q 'macOS' "$fixture/switch-help"
"$au" login --help > "$fixture/login-help"
grep -q -- '--browser' "$fixture/login-help"
grep -q 'device authorization' "$fixture/login-help"
"$au" update --help | grep -q 'Linux only'
"$au" status --help | grep -q 'automation'
"$au" help accounts | grep -q 'UUID'

make_codex() {
    local name="$1" claims
    claims="$(printf '{"email":"%s@example.test"}' "$name" | base64 | tr -d '=\n')"
    printf '{"tokens":{"access_token":"fake.%s.fake","account_id":"%s"}}\n' "$claims" "$name"
}
make_codex alpha > "$CODEX_HOME/auth.json"
make_codex beta > "$root/accounts/$codex_id/auth.json"
make_codex collision > "$root/accounts/$collision/auth.json"
printf '{"email":"alpha-agy@example.test"}\n' > "$ANTIGRAVITY_HOME/$token"
printf '{"email":"beta-agy@example.test"}\n' > "$root/antigravity-accounts/$agy_id/$token"
printf '{"email":"collision-agy@example.test"}\n' > "$root/antigravity-accounts/$collision/$token"

# Both commands, including legacy cu, route UUIDs automatically.
cp "$CODEX_HOME/auth.json" "$fixture/codex-before"
"$au" switch "$agy_id"
cmp "$CODEX_HOME/auth.json" "$fixture/codex-before"
cmp "$ANTIGRAVITY_HOME/$token" "$root/antigravity-accounts/$agy_id/$token"
cp "$ANTIGRAVITY_HOME/$token" "$fixture/agy-before"
"$cu" switch "$(printf '%s' "$codex_id" | tr 'a-z' 'A-Z')"
cmp "$ANTIGRAVITY_HOME/$token" "$fixture/agy-before"
cmp "$CODEX_HOME/auth.json" "$root/accounts/$codex_id/auth.json"

# The UUID belongs to both providers, even when one cannot switch.
printf '{"OPENAI_API_KEY":"synthetic"}\n' > "$CODEX_HOME/auth.json"
cp "$CODEX_HOME/auth.json" "$fixture/codex-before"
if "$au" switch "$collision" >"$fixture/out" 2>"$fixture/error"; then
    echo 'Ambiguous ID unexpectedly switched' >&2
    exit 1
fi
grep -q 'multiple providers' "$fixture/error"
cmp "$CODEX_HOME/auth.json" "$fixture/codex-before"
cmp "$ANTIGRAVITY_HOME/$token" "$fixture/agy-before"
if "$cu" remove "$collision" >"$fixture/out" 2>"$fixture/error"; then
    echo 'Ambiguous ID unexpectedly removed' >&2
    exit 1
fi
grep -q 'multiple providers' "$fixture/error"
test -f "$root/accounts/$collision/auth.json"
test -f "$root/antigravity-accounts/$collision/$token"

# Explicit choice disambiguates; an unrelated incompatible Codex login does
# not block the later unambiguous Antigravity UUID, on either platform.
"$au" switch -p antigravity "$collision"
cmp "$CODEX_HOME/auth.json" "$fixture/codex-before"
cmp "$ANTIGRAVITY_HOME/$token" "$root/antigravity-accounts/$collision/$token"
"$au" switch "$(printf '%s' "$agy_id" | tr 'a-z' 'A-Z')"
cmp "$CODEX_HOME/auth.json" "$fixture/codex-before"
cmp "$ANTIGRAVITY_HOME/$token" "$fixture/agy-before"

if "$au" switch "$missing" >"$fixture/out" 2>"$fixture/error"; then
    echo 'Missing ID unexpectedly switched' >&2
    exit 1
fi
grep -q 'unknown account ID' "$fixture/error"
if "$au" switch "$codex_id" >"$fixture/out" 2>"$fixture/error"; then
    echo 'Incompatible Codex login unexpectedly switched' >&2
    exit 1
fi
if grep -q 'unknown account ID' "$fixture/error"; then
    echo 'Known Codex ID was misreported as unknown' >&2
    exit 1
fi
cmp "$CODEX_HOME/auth.json" "$fixture/codex-before"
cmp "$ANTIGRAVITY_HOME/$token" "$fixture/agy-before"
echo 'UUID routing and help checks passed'
