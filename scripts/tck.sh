#!/usr/bin/env bash
# Runs the A2A TCK (MUST level, JSON-RPC + HTTP+JSON, push webhook on
# 127.0.0.1) against behalfd's echo agent on a running local stack
# (make e2e-up). Run through `make tck`. Reports land in .cache/tck/reports.
# The TCK cannot send credentials: it talks to tckproxy, which adds the test
# client's bearer token; behalfd advertises the proxy's URL in its card.
# The client signs with gnodev's test1 key, whose mnemonic is public: local only.
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
TCK_REV=${TCK_REV:?TCK_REV unset}
RPC=${RPC:-127.0.0.1:26657}
INDEXER=${INDEXER:-127.0.0.1:8546}
LISTEN=${LISTEN:-127.0.0.1:8095}
PROXY=${PROXY:-127.0.0.1:8096}
DIR=$ROOT/.cache/tck
SRC=$ROOT/.cache/a2a-tck
NS=g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5

case "$RPC" in
127.0.0.1:* | localhost:*) ;;
*) echo "refusing non-local RPC $RPC" >&2 && exit 1 ;;
esac

test -d "$SRC" || git clone -q https://github.com/a2aproject/a2a-tck "$SRC"
if [ "$(git -C "$SRC" rev-parse HEAD)" != "$TCK_REV" ]; then
	git -C "$SRC" fetch -q origin
	git -C "$SRC" checkout -q "$TCK_REV"
fi
# pyproject.toml pins requires-python >=3.15; uv fetches it if missing.
(cd "$SRC" && uv sync -q)

mkdir -p "$DIR"
TOKEN=tck-local-token-$(date +%s)
TOKEN_SHA=$(printf %s "$TOKEN" | shasum -a 256 | cut -d' ' -f1)
rm -f "$DIR/test1.mnemonic"
(umask 077 && echo "source bonus chronic canvas draft south burst lottery vacant surface solve popular case indicate oppose farm nothing bullet exhibit title speed wink action roast" >"$DIR/test1.mnemonic")
cat >"$DIR/behalfd.json" <<EOF
{
  "listen": "$LISTEN",
  "baseURL": "http://$PROXY",
  "rpc": "http://$RPC",
  "chainId": "dev",
  "indexerWS": "ws://$INDEXER/graphql/query",
  "escrow": "gno.land/r/$NS/behalf/v0",
  "default": "echo",
  "pollInterval": "1s",
  "allowPrivatePush": true,
  "rateLimit": {"perSecond": 1000, "burst": 1000},
  "maxOpenTasks": 1000,
  "signers": {"test1": {"mnemonicFile": "test1.mnemonic"}},
  "clients": [{"name": "tck", "tokenSHA256": "$TOKEN_SHA", "signer": "test1"}],
  "agents": [{"name": "echo", "realm": "gno.land/r/$NS/agents/echo/v0", "kind": "realm", "tck": true}]
}
EOF

"$ROOT/.cache/bin/behalfd" serve -config "$DIR/behalfd.json" >"$DIR/behalfd.log" 2>&1 &
PID=$!
(cd "$ROOT/bridge" && GOTOOLCHAIN=auto go build -o "$DIR/tckproxy" ./e2e/tckproxy)
TCK_TOKEN=$TOKEN "$DIR/tckproxy" "$PROXY" "http://$LISTEN" >"$DIR/tckproxy.log" 2>&1 &
PPID2=$!
trap 'kill $PID $PPID2 2>/dev/null; wait $PID $PPID2 2>/dev/null || true' EXIT
for _ in $(seq 1 40); do
	curl -sf "http://$PROXY/agents/echo/.well-known/agent-card.json" >/dev/null && break
	kill -0 $PID 2>/dev/null || { cat "$DIR/behalfd.log" >&2; exit 1; }
	sleep 0.25
done
# Without the proxy's token, the agent refuses.
test "$(curl -s -o /dev/null -w '%{http_code}' -X POST "http://$LISTEN/agents/echo" -H 'Content-Type: application/json' -d '{}')" = 401

rm -rf "$SRC/reports"
set +e
(cd "$SRC" && uv run --no-sync ./run_tck.py --sut-host "http://$PROXY/agents/echo" \
	--transport jsonrpc,http_json --level must -- --webhook-host 127.0.0.1) | tee "$DIR/tck.txt"
status=${PIPESTATUS[0]}
set -e
rm -rf "$DIR/reports" && cp -R "$SRC/reports" "$DIR/reports"
echo "a2a-tck@$TCK_REV exit $status; reports in $DIR/reports"
exit "$status"
