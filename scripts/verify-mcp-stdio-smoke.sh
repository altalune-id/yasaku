#!/usr/bin/env bash
# Runs `yasaku mcp` over stdio on ephemeral SQLite and asserts stdout carries only JSON-RPC.
set -uo pipefail

cd "$(dirname -- "$0")/.."

for tool in go jq; do
    if ! command -v "$tool" >/dev/null 2>&1; then
        echo "verify-mcp-stdio-smoke: ${tool} is required but not on PATH" >&2
        exit 1
    fi
done

tmpdir=$(mktemp -d -t yasaku-mcp-stdio-smoke.XXXXXX)

BIN="${tmpdir}/yasaku"
if ! go build -o "$BIN" ./cmd/yasaku; then
    echo "go build ./cmd/yasaku failed" >&2
    exit 1
fi

cleanup() {
    exec 3>&- 2>/dev/null || true
    if [ -n "${MCP_PID:-}" ] && kill -0 "$MCP_PID" 2>/dev/null; then
        kill -TERM "$MCP_PID" 2>/dev/null || true
        wait "$MCP_PID" 2>/dev/null || true
    fi
    rm -rf "$tmpdir"
}
trap cleanup EXIT

stdout="${tmpdir}/stdout"
stderr="${tmpdir}/stderr"

fail() {
    for f in "$stdout" "$stderr"; do
        if [ -s "$f" ]; then
            echo "--- ${f##*/} ---" >&2
            cat "$f" >&2
        fi
    done
    echo "verify-mcp-stdio-smoke: $*" >&2
    exit 1
}

export YASAKU_MODE=selfhosted
export YASAKU_DB_DRIVER=sqlite
export YASAKU_DB_DSN="${tmpdir}/yasaku.db"
export YASAKU_DB_AUTO_MIGRATE=true
export YASAKU_SESSION_PATH="${tmpdir}/session.json"
export YASAKU_MAIL_DRIVER=console
export YASAKU_SECURITY_ENCRYPTION_KEY="0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
export YASAKU_MCP_ENABLED=false

if ! "$BIN" init --email admin@yasaku.local --org-slug smoke-org --project-slug smoke >"${tmpdir}/init.log" 2>&1; then
    cat "${tmpdir}/init.log" >&2
    fail "yasaku init failed"
fi
grep -q "project=smoke" "${tmpdir}/init.log" || fail "init did not report project=smoke"

mkfifo "${tmpdir}/stdin"
"$BIN" mcp <"${tmpdir}/stdin" >"$stdout" 2>"$stderr" &
MCP_PID=$!
exec 3>"${tmpdir}/stdin"

await() {
    local id=$1
    for _ in $(seq 1 120); do
        if jq -e --argjson id "$id" 'select(.id == $id)' "$stdout" >/dev/null 2>&1; then
            jq -c --argjson id "$id" 'select(.id == $id)' "$stdout"
            return 0
        fi
        kill -0 "$MCP_PID" 2>/dev/null || fail "yasaku mcp exited before answering id ${id}"
        sleep 0.25
    done
    fail "no answer for id ${id}"
}

send() { printf '%s\n' "$1" >&3; }

send '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"stdio-smoke","version":"0"}}}'
await 1 >/dev/null
send '{"jsonrpc":"2.0","method":"notifications/initialized"}'

send '{"jsonrpc":"2.0","id":2,"method":"tools/list"}'
tools=$(await 2 | jq -c '[.result.tools[].name] | sort')
want='["archive_wallet","cashflow_report","create_category","create_wallet","current_period","get_wallet","list_categories","list_periods","list_projects","list_recent_tx","list_wallets","now","period_report","preview_close","search_tx","seed_default_categories","update_wallet","wallet_totals"]'
[ "$tools" = "$want" ] || fail "tools/list = ${tools}, want ${want}"

send '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_wallets","arguments":{}}}'
await 3 | jq -e '.result.isError != true' >/dev/null || fail "list_wallets failed"

send '{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"seed_default_categories","arguments":{}}}'
await 4 | jq -e '.result.isError != true' >/dev/null || fail "seed_default_categories preview failed"

send '{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"seed_default_categories","arguments":{"confirm":true}}}'
await 5 | jq -e '.result.isError != true' >/dev/null || fail "seed_default_categories confirm failed"

send '{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"list_categories","arguments":{}}}'
await 6 | jq -e '(.result.structuredContent.categories | length) > 0' >/dev/null || fail "the confirmed seed left no categories"

exec 3>&-
exited=0
for _ in $(seq 1 40); do
    if ! kill -0 "$MCP_PID" 2>/dev/null; then
        exited=1
        break
    fi
    sleep 0.25
done
[ "$exited" -eq 1 ] || fail "yasaku mcp did not exit within 10s of stdin EOF"
wait "$MCP_PID"
status=$?
MCP_PID=
[ "$status" -eq 0 ] || fail "yasaku mcp exited ${status} on stdin EOF"

while IFS= read -r line; do
    printf '%s' "$line" | jq -e '.jsonrpc == "2.0"' >/dev/null 2>&1 || fail "stdout carried a non-JSON-RPC line: ${line}"
done <"$stdout"

grep -q "mcp: stdio serving as system" "$stderr" || fail "no start line on stderr"

echo "verify-mcp-stdio-smoke: ok"
