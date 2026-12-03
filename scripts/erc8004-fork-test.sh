#!/usr/bin/env bash
# Runs scripts/erc8004-register.sh against a local anvil fork of Base Sepolia.
# The public RPC is only read from (fork state); every tx goes to the fork.
# usage: erc8004-fork-test.sh   (BASE_SEPOLIA_RPC overrides the fork source)
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
FORK_SRC=${BASE_SEPOLIA_RPC:-https://sepolia.base.org}
PORT=${ANVIL_PORT:-18545}
RPC=http://127.0.0.1:$PORT
REGISTRY=0x8004A818BFB912233c491871b3d84c89A494BD9e
# anvil's well-known first dev account; funded on the fork only.
DEV_KEY=0xac0974bec39a17e36ba4a6b4d238ff944bacb478cbed5efcae784d7bf4f2ff80

for tool in anvil cast jq; do command -v "$tool" >/dev/null || { echo "$tool not found (install foundry)" >&2; exit 1; }; done
fail() { echo "FAIL: $*" >&2; exit 1; }

WORK=$(mktemp -d)
anvil --fork-url "$FORK_SRC" --port "$PORT" --silent >"$WORK/anvil.log" 2>&1 &
ANVIL=$!
trap 'kill $ANVIL 2>/dev/null || true; rm -rf "$WORK"' EXIT
for _ in $(seq 60); do
	cast chain-id --rpc-url "$RPC" >/dev/null 2>&1 && break
	kill -0 $ANVIL 2>/dev/null || { cat "$WORK/anvil.log" >&2; fail "anvil exited"; }
	sleep 0.5
done
cast chain-id --rpc-url "$RPC" >/dev/null || fail "anvil not ready"

echo pw >"$WORK/pass"
chmod 600 "$WORK/pass"
cast wallet import fork --keystore-dir "$WORK/ks" --private-key "$DEV_KEY" --unsafe-password pw >/dev/null
KS=$WORK/ks/fork
chmod 600 "$KS"

jq '.baseURL = "http://127.0.0.1:8090" | del(.erc8004)' "$ROOT/bridge/behalfd.local.example.json" >"$WORK/behalfd.json"
REGISTER=("$ROOT/scripts/erc8004-register.sh" --config "$WORK/behalfd.json" --keystore "$KS" --password-file "$WORK/pass" --rpc "$RPC" --allow-http)

before=$(cast call "$REGISTRY" 'balanceOf(address)(uint256)' 0xf39Fd6e51aad88F6F4ce6aB8827279cffFb92266 --rpc-url "$RPC" | awk '{print $1}')

echo "== dry run sends nothing"
"${REGISTER[@]}" | tee "$WORK/dry.out"
grep -q "dry run" "$WORK/dry.out" || fail "no dry-run notice"
jq -e '.erc8004 == null' "$WORK/behalfd.json" >/dev/null || fail "dry run wrote the config"
[ "$(cast call "$REGISTRY" 'balanceOf(address)(uint256)' 0xf39Fd6e51aad88F6F4ce6aB8827279cffFb92266 --rpc-url "$RPC" | awk '{print $1}')" = "$before" ] || fail "dry run sent a tx"

echo "== http origin needs --allow-http"
if "$ROOT/scripts/erc8004-register.sh" --config "$WORK/behalfd.json" --keystore "$KS" --password-file "$WORK/pass" --rpc "$RPC" >/dev/null 2>&1; then
	fail "http baseURL accepted without --allow-http"
fi

echo "== --allow-http needs an explicit --rpc"
jq '.baseURL = "https://b.example"' "$WORK/behalfd.json" >"$WORK/https.json"
if "$ROOT/scripts/erc8004-register.sh" --config "$WORK/https.json" --keystore "$KS" --password-file "$WORK/pass" --allow-http 2>"$WORK/err"; then
	fail "--allow-http accepted with the default rpc"
fi
grep -q "needs an explicit --rpc" "$WORK/err" || fail "wrong refusal: $(cat "$WORK/err")"

echo "== register"
"${REGISTER[@]}" --confirm | tee "$WORK/reg.out"
for n in echo names inference; do
	id=$(jq -r --arg n "$n" '.erc8004.agents[$n] // empty' "$WORK/behalfd.json")
	[ -n "$id" ] || fail "no agentId recorded for $n"
	[ "$(cast call "$REGISTRY" 'tokenURI(uint256)(string)' "$id" --rpc-url "$RPC" | tr -d '"')" = "http://127.0.0.1:8090/agents/$n/registration.json" ] || fail "tokenURI of $n"
	[ "$(cast call "$REGISTRY" 'ownerOf(uint256)(address)' "$id" --rpc-url "$RPC")" = 0xf39Fd6e51aad88F6F4ce6aB8827279cffFb92266 ] || fail "owner of $n"
done
jq -e '.erc8004.registry == "eip155:84532:'"$REGISTRY"'"' "$WORK/behalfd.json" >/dev/null || fail "registry not recorded"
[ "$(jq '.erc8004.agents | length' "$WORK/behalfd.json")" = 3 ] || fail "want 3 agents recorded"

echo "== rerun is a no-op"
"${REGISTER[@]}" --confirm | grep -q "nothing to register" || fail "rerun registered again"

echo "erc8004 fork test OK"
