#!/usr/bin/env bash
set -euo pipefail

# Run only as PID 1 in an isolated PID namespace with its own /proc.
[[ $$ == 1 ]] || { echo "Expected an isolated PID namespace" >&2; exit 1; }
cli="${1:?Pass the path to codex-usage}"
fixture="$(mktemp -d)"
trap 'rm -rf "$fixture"' EXIT
chmod 755 "$fixture"
export CODEX_HOME="$fixture/active" ANTIGRAVITY_HOME="$fixture/agy-active" XDG_DATA_HOME="$fixture/store"
mkdir -p "$CODEX_HOME" "$ANTIGRAVITY_HOME" "$fixture/other" "$fixture/agy-other"

make_login() {
    local name="$1" home="$2" claims
    claims="$(printf '{"email":"%s@example.test"}' "$name" | base64 -w0 | tr -d '=')"
    printf '{"tokens":{"access_token":"fake.%s.fake","account_id":"%s"}}\n' "$claims" "$name" > "$home/auth.json"
}
make_login alpha "$CODEX_HOME"
make_login beta "$fixture/other"
cp "$CODEX_HOME/auth.json" "$fixture/alpha.json"
"$cli" import "$fixture/other"
beta="$("$cli" accounts | awk '$2 == "beta@example.test" {print $1}')"
test -n "$beta"

install -m 755 "$(command -v sleep)" "$fixture/codex"
"$fixture/codex" 60 &
own=$!
# Foreign UID is available in CI's root PID namespace; local rootless
# verification cannot map it, so keep the unrelated CODEX_HOME fixture instead.
foreign=""
if setpriv --reuid 65534 --regid 65534 --clear-groups true 2>/dev/null; then
    setpriv --reuid 65534 --regid 65534 --clear-groups "$fixture/codex" 60 &
    foreign=$!
fi
CODEX_HOME="$fixture/other" "$fixture/codex" 60 &
other_home=$!
sleep 60 &
unrelated=$!
await_comm() {
    local pid="$1" expected="$2"
    for attempt in {1..50}; do
        if [[ "$(cat "/proc/$pid/comm")" == "$expected" ]]; then return; fi
        sleep 0.02
    done
    return 1
}
await_comm "$own" codex
[[ -z "$foreign" ]] || await_comm "$foreign" codex
await_comm "$other_home" codex

# Missing account ID must fail without killing running codex processes.
if "$cli" switch missing; then exit 1; fi
kill -0 "$own"

# Existing unmanaged TUI, even stopped, must never receive a signal.
if "$cli" switch "$beta"; then exit 1; fi
cmp "$CODEX_HOME/auth.json" "$fixture/alpha.json"
kill -0 "$own"
kill -STOP "$own"
if "$cli" switch "$beta"; then exit 1; fi
cmp "$CODEX_HOME/auth.json" "$fixture/alpha.json"
kill -0 "$own"
kill -CONT "$own"

# A known daemon invokes only the official stop command. If TUI remains,
# a successful stop response is insufficient to replace credentials.
mkdir -p "$CODEX_HOME/app-server-daemon" "$fixture/bin"
printf '{"pid":999999}' > "$CODEX_HOME/app-server-daemon/daemon.pid"
export PATH="$fixture/bin:$PATH" FIXTURE="$fixture"
cat > "$fixture/bin/codex" <<'MOCK'
#!/bin/sh
set -eu
test "$*" = 'app-server daemon stop'
test "$CODEX_HOME" = "$FIXTURE/active"
printf 'called\n' >> "$FIXTURE/daemon-calls"
case "${DAEMON_RESPONSE:-success}" in
  fail) exit 1 ;;
  unknown) printf '{"status":"unknown","socketPath":"%s/app-server-control/app-server-control.sock"}' "$CODEX_HOME"; exit ;;
esac
if [ "${REFRESH:-0}" = 1 ]; then
    cp "$FIXTURE/refreshed.json" "$CODEX_HOME/auth.json"
fi
printf '{"status":"stopped","socketPath":"%s/app-server-control/app-server-control.sock"}' "$CODEX_HOME"
MOCK
chmod +x "$fixture/bin/codex"
if "$cli" switch "$beta"; then exit 1; fi
test -s "$fixture/daemon-calls"
cmp "$CODEX_HOME/auth.json" "$fixture/alpha.json"
kill -0 "$own"
# End only the disposable fixture process; production CLI must not signal it.
kill -TERM "$own"
wait "$own" || true
for response in fail unknown; do
    if DAEMON_RESPONSE="$response" "$cli" switch "$beta"; then exit 1; fi
    cmp "$CODEX_HOME/auth.json" "$fixture/alpha.json"
done

# The outgoing login may be refreshed by the daemon while it stops.
sed 's/\.fake"/.latest"/' "$fixture/alpha.json" > "$fixture/refreshed.json"
REFRESH=1 "$cli" switch "$beta"
cmp "$CODEX_HOME/auth.json" "$fixture/other/auth.json"
alpha="$("$cli" accounts | awk '$2 == "alpha@example.test" {print $1}')"
test -n "$alpha"
cmp "$XDG_DATA_HOME/CodexUsage/accounts/$alpha/auth.json" "$fixture/refreshed.json"
# No-op never stops a daemon or touches another account.
calls="$(wc -l < "$fixture/daemon-calls")"
"$cli" switch "$beta"
test "$calls" = "$(wc -l < "$fixture/daemon-calls")"
rm "$CODEX_HOME/app-server-daemon/daemon.pid"
"$cli" switch "$alpha"
cmp "$CODEX_HOME/auth.json" "$fixture/refreshed.json"
kill -0 "$other_home" "$unrelated" ${foreign:+"$foreign"}

# Antigravity switch closes own agy processes by default.
printf '{"id_token_email":"agy1@example.test","token":"t1"}\n' > "$ANTIGRAVITY_HOME/antigravity-oauth-token-unified"
printf '{"id_token_email":"agy2@example.test","token":"t2"}\n' > "$fixture/agy-other/antigravity-oauth-token-unified"
"$cli" import -p antigravity "$fixture/agy-other"
agy2="$("$cli" accounts -p antigravity | awk '$2 == "agy2@example.test" {print $1}')"
test -n "$agy2"

install -m 755 "$(command -v sleep)" "$fixture/agy"
"$fixture/agy" 60 &
own_agy=$!
await_comm "$own_agy" agy
if "$cli" switch -p antigravity missing; then exit 1; fi
kill -0 "$own_agy"
"$cli" switch -p antigravity "$agy2"
agy_status=0
wait "$own_agy" || agy_status=$?
test "$agy_status" = 143
kill -0 "$other_home" "$unrelated" ${foreign:+"$foreign"}

kill -TERM "$other_home" "$unrelated" ${foreign:+"$foreign"}
wait "$other_home" "$unrelated" ${foreign:+"$foreign"} || true
