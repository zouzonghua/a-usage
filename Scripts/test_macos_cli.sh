#!/usr/bin/env bash
set -euo pipefail

helper="${1:?Pass the absolute path to the bundled Go helper}"
version="${2:?Pass the expected version}"
[[ "$(uname -s)" == Darwin ]]
fixture="$(mktemp -d)"
trap 'rm -rf "$fixture"' EXIT
export HOME="$fixture"
export CODEX_HOME="$fixture/current"
export ANTIGRAVITY_HOME="$fixture/.gemini/antigravity-cli"
export CFFIXED_USER_HOME="$fixture"
root="$HOME/Library/Application Support/CodexUsage"
mkdir -p "$HOME/.local/bin" "$CODEX_HOME" "$ANTIGRAVITY_HOME" "$fixture/other" "$fixture/other-agy"
ln -s "$helper" "$HOME/.local/bin/au"
au="$HOME/.local/bin/au"
test "$("$au" --version)" = "$version"
[[ "$("$au" status --help)" == 'Usage: au status [--json]'* ]]
test -z "$("$au" accounts)"
if "$au" update 2>"$fixture/update-error"; then
    echo 'Expected macOS CLI to direct users to the app updater' >&2
    exit 1
fi
grep -q 'update the macOS app' "$fixture/update-error"

make_login() {
    local name="$1" directory="$2" claims
    claims="$(printf '{"email":"%s@example.test"}' "$name" | base64 | tr -d '=\n')"
    printf '{"tokens":{"access_token":"fake.%s.fake","account_id":"%s"}}\n' "$claims" "$name" > "$directory/auth.json"
}
make_login alpha "$CODEX_HOME"
make_login beta "$fixture/other"
cp "$CODEX_HOME/auth.json" "$fixture/alpha.json"
"$au" import -p codex "$fixture/other"
beta_id="$("$au" accounts -p codex | awk '$2 == "beta@example.test" {print $1}')"
test -n "$beta_id"
"$au" switch -p codex "$beta_id" | grep -q 'Restart any existing Codex sessions manually'
cmp "$CODEX_HOME/auth.json" "$fixture/other/auth.json"
alpha_id="$("$au" accounts -p codex | awk '$2 == "alpha@example.test" {print $1}')"
test -n "$alpha_id"
"$au" switch "$alpha_id"
cmp "$CODEX_HOME/auth.json" "$fixture/alpha.json"
printf '[{"id":"%s","homePath":"%s/accounts/%s","email":"beta@example.test"}]' "$beta_id" "$root" "$beta_id" > "$root/accounts.json"
"$au" remove -p codex "$beta_id"
test "$(cat "$root/accounts.json")" = '[]'
test ! -e "$root/accounts/$beta_id"
cmp "$CODEX_HOME/auth.json" "$fixture/alpha.json"

printf '{"email":"agy1@example.test"}\n' > "$ANTIGRAVITY_HOME/antigravity-oauth-token-unified"
printf '{"email":"agy2@example.test"}\n' > "$fixture/other-agy/antigravity-oauth-token-unified"
"$au" import -p antigravity "$fixture/other-agy"
agy2="$("$au" accounts -p antigravity | awk '$2 == "agy2@example.test" {print $1}')"
test -n "$agy2"
"$au" switch -p antigravity "$agy2" | grep -q 'Restart any existing agy sessions manually'
cmp "$ANTIGRAVITY_HOME/antigravity-oauth-token-unified" "$fixture/other-agy/antigravity-oauth-token-unified"
agy1="$("$au" accounts -p antigravity | awk '$2 == "agy1@example.test" {print $1}')"
test -n "$agy1"
"$au" switch -p antigravity "$agy1"
printf '[{"id":"%s","homePath":"%s/antigravity-accounts/%s","email":"agy2@example.test"}]' "$agy2" "$root" "$agy2" > "$root/antigravity-accounts.json"
"$au" remove -p antigravity "$agy2"
test "$(cat "$root/antigravity-accounts.json")" = '[]'

# Synthetic quota response: no remote service or real credential reads.
cat > "$fixture/agy" <<'MOCK'
#!/bin/sh
set -eu
test "$*" = 'usage --json'
printf '%s\n' '{"status":"SUCCESS","command":{"data":{"groups":[{"name":"Models","buckets":[{"window":"weekly","remaining_fraction":0.75}]}]}}}'
MOCK
chmod 700 "$fixture/agy"
export ANTIGRAVITY_CLI_PATH="$fixture/agy"
"$au" status -p antigravity --json | grep -q '"remainingPercent":75'

# Unsupported credentials cannot silently disappear from default views.
printf '{"OPENAI_API_KEY":"synthetic"}\n' > "$CODEX_HOME/auth.json"
cp "$CODEX_HOME/auth.json" "$fixture/legacy.json"
if "$au" accounts 2>"$fixture/layout-error"; then
    echo 'Expected incompatible macOS layout to be rejected' >&2
    exit 1
fi
grep -q 'macOS app' "$fixture/layout-error"
if "$au" import -p codex "$fixture/other"; then
    echo 'Expected incompatible macOS layout to be unchanged' >&2
    exit 1
fi
cmp "$CODEX_HOME/auth.json" "$fixture/legacy.json"
"$au" accounts -p antigravity | grep -q 'agy1@example.test'
