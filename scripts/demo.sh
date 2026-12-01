#!/usr/bin/env bash
# Demo §5.6 steps 3 and 5 through stock A2A clients (clients/adk, clients/a2a-cli)
# and behalfd, on a running seeded local stack (make e2e-up).
# usage: demo.sh up|down|adk|approval|e2e
#   up        start behalfd (names, inference, approvals agents; /a/ pages) for
#             one client, signing with dev-seed's agent session key
#   adk       verify-card, then the ADK agent: names lookup, inference hire
#             stopping at payment required
#   approval  the agent session asks for an over-threshold payment; a2a-cli
#             lists, gets and follows the approval task while the approver
#             approves (scripted; APPROVER=human waits for you to approve via
#             the printed /a/ link), then the agent retries and gets its hold
#   e2e       up, adk, approval, down; exit 0 iff every step did what it should
# Each `approval` run spends 2.5 GNOT of the seeded grant's 6 GNOT daily budget
# (1.9 already used by dev-seed): run it once per fresh stack, or lower AMOUNT.
# Local throwaway keys only (.cache/dev-keys, empty passphrases).
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
DIR=$ROOT/.cache/demo
BIN=$ROOT/.cache/bin
KB=$ROOT/.cache/dev-keys
RPC=${RPC:-127.0.0.1:26657}
WEB=${WEB:-127.0.0.1:8888}
INDEXER=${INDEXER:-127.0.0.1:8546}
LISTEN=${LISTEN:-127.0.0.1:8090}
BRIDGE=http://$LISTEN
AMOUNT=${AMOUNT:-2500000}
APPROVER=${APPROVER:-script}
NS=g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5
BEHALF=gno.land/r/$NS/behalf/v0
NAMES=gno.land/r/$NS/agents/names/v0
INFER=gno.land/r/$NS/agents/inference/v0

case "$RPC" in
127.0.0.1:* | localhost:*) ;;
*) echo "refusing non-local RPC $RPC" >&2 && exit 1 ;;
esac

log() { printf '\n== %s\n' "$*"; }

# The background a2a-cli watch dies with the script, however it exits.
WATCH=
DOWN_ON_EXIT=
kill_tree() {
	local c
	for c in $(pgrep -P "$1" 2>/dev/null); do kill_tree "$c"; done
	kill "$1" 2>/dev/null || true
}
on_exit() {
	[ -z "$WATCH" ] || kill_tree "$WATCH"
	[ -z "$DOWN_ON_EXIT" ] || down
}
trap on_exit EXIT
trap 'exit 130' INT TERM
addr() { "$BIN/gnokey" list -home "$KB" | grep "\. $1 (local)" | sed -E 's/.*addr: (g1[a-z0-9]+).*/\1/'; }

token() {
	mkdir -p "$DIR"
	[ -s "$DIR/token" ] || (umask 077 && printf 'demo-%s' "$(openssl rand -hex 16)" >"$DIR/token")
	cat "$DIR/token"
}

# running: the recorded pid runs behalfd (a reused pid does not count).
running() {
	[ -f "$DIR/behalfd.pid" ] || return 1
	[ "$(basename "$(ps -p "$(cat "$DIR/behalfd.pid")" -o comm= 2>/dev/null)")" = behalfd ]
}

up() {
	running && return 0
	[ -s "$KB/agent.mnemonic" ] || { echo "no dev-seed keys: make e2e-up first" >&2 && exit 1; }
	mkdir -p "$DIR"
	cat >"$DIR/behalfd.json" <<EOF
{
  "listen": "$LISTEN",
  "rpc": "http://$RPC",
  "chainId": "dev",
  "indexerWS": "ws://$INDEXER/graphql/query",
  "escrow": "$BEHALF",
  "default": "names",
  "pollInterval": "1s",
  "signers": {"agent": {"mnemonicFile": "$KB/agent.mnemonic", "master": "$NS"}},
  "clients": [{"name": "demo-agent", "tokenEnv": "BEHALF_TOKEN", "signer": "agent"}],
  "agents": [
    {"name": "names", "realm": "$NAMES", "kind": "realm"},
    {"name": "inference", "realm": "$INFER", "kind": "realm", "paid": true},
    {"name": "approvals", "realm": "$BEHALF", "kind": "approvals"}
  ],
  "web": {"gnoweb": "http://$WEB"}
}
EOF
	log "behalfd on $BRIDGE (log: $DIR/behalfd.log)"
	BEHALF_TOKEN=$(token) nohup "$BIN/behalfd" serve -config "$DIR/behalfd.json" >"$DIR/behalfd.log" 2>&1 </dev/null &
	echo $! >"$DIR/behalfd.pid"
	for _ in $(seq 1 40); do
		curl -sf "$BRIDGE/agents/names/.well-known/agent-card.json" >/dev/null && return 0
		running || break
		sleep 0.25
	done
	tail -20 "$DIR/behalfd.log" >&2
	exit 1
}

down() {
	running && kill "$(cat "$DIR/behalfd.pid")" && echo "stopped behalfd"
	rm -f "$DIR/behalfd.pid"
}

adk() {
	up
	log "verify-card: realm vs served card"
	for a in names:$NAMES inference:$INFER; do
		"$BIN/behalfd" verify-card -rpc "http://$RPC" -card "$BRIDGE/agents/${a%%:*}/.well-known/agent-card.json" "${a#*:}"
	done
	log "stock ADK agent (clients/adk)"
	(cd "$ROOT/clients/adk" && BEHALF_BRIDGE=$BRIDGE BEHALF_TOKEN=$(token) uv run -q demo.py)
}

cli() { (cd "$ROOT/clients/a2a-cli" && BEHALF_TOKEN=$(token) uv run -q cli.py --agent "$BRIDGE/agents/approvals" "$@"); }

# authorize PAYMENT_ID: the agent session's Authorize on the seeded grant; prints the result.
authorize() {
	local out
	out=$(echo | "$BIN/gnokey" maketx call -pkgpath "$BEHALF" -func Authorize -args "$GRANT" -args "$(addr payee)" \
		-args "$AMOUNT" -args "$1" -args "$(($(date +%s) + 3600))" -args "" -master test1 \
		-gas-fee 1000000ugnot -gas-wanted 80000000 -chainid dev -remote "$RPC" -home "$KB" \
		-insecure-password-stdin agent 2>&1) || { echo "$out" >&2 && return 1; }
	ret "$out"
}

# ret GNOKEY_OUTPUT: the call's first return value, unquoted.
ret() { sed -nE '/^\(/{s/^\("?([^"]*)"? [a-z0-9.]+\)$/\1/p;q;}' <<<"$1"; }

approval() {
	up
	GRANT=${GRANT:-$(sed -nE 's/^== done: grant ([0-9]+).*/\1/p' "$ROOT/.cache/e2e/seed.log" 2>/dev/null | tail -1)}
	[ -n "$GRANT" ] || { echo "set GRANT (no seed log)" >&2 && exit 1; }
	local pid r task
	pid=demo-$(date +%s)
	log "agent asks for $AMOUNT ugnot on grant $GRANT (paymentId $pid)"
	r=$(authorize "$pid")
	echo "  Authorize -> $r"
	task=${r#needs_approval:}
	[ "$task" != "$r" ] || { echo "expected needs_approval, got $r" >&2 && exit 1; }
	echo "  approval link: $BRIDGE/a/$GRANT/$task"
	curl -sf "$BRIDGE/a/$GRANT/$task" | grep -q 'func=Approve' || { echo "approval page has no Approve link" >&2 && exit 1; }

	log "a2a-cli (clients/a2a-cli) on the approvals agent"
	cli list --wait "$task"
	cli get "$task"
	cli watch "$task" --until TASK_STATE_COMPLETED --timeout 300 &
	WATCH=$!
	sleep 2
	if [ "$APPROVER" = human ]; then
		echo "  waiting for the approver: open $BRIDGE/a/$GRANT/$task"
	else
		log "approver approves (scripted)"
		r=$(echo | "$BIN/gnokey" maketx call -pkgpath "$BEHALF" -func Approve -args "$task" \
			-gas-fee 1000000ugnot -gas-wanted 80000000 -chainid dev -remote "$RPC" -home "$KB" \
			-insecure-password-stdin approver 2>&1) || { echo "$r" >&2 && exit 1; }
		echo "  Approve -> $(ret "$r")"
	fi
	wait "$WATCH"
	WATCH=

	log "agent retries the same payment"
	r=$(authorize "$pid")
	echo "  Authorize -> $r"
	[ "$r" = "ok:$GRANT/$pid" ] || { echo "expected ok:$GRANT/$pid" >&2 && exit 1; }
}

e2e() {
	running && { echo "behalfd already running (demo.sh down first)" >&2 && exit 1; }
	DOWN_ON_EXIT=1
	adk
	approval
	log "demo e2e ok"
}

case "${1:-}" in
up) up ;;
down) down ;;
adk) adk ;;
approval) approval ;;
e2e) e2e ;;
*) echo "usage: $0 up|down|adk|approval|e2e" >&2 && exit 2 ;;
esac
