#!/usr/bin/env bash
# Demo §5.6 steps 3-5 through stock A2A clients (clients/adk, clients/a2a-cli),
# the gnolang/x402 fork's TypeScript auth-capture client (clients/x402-pay) and
# behalfd, on a running seeded local stack (make e2e-up).
# usage: demo.sh up|down|adk|approval|x402-approval|e2e
#   up        start behalfd (names, inference, approvals agents; /a/ pages; the
#             paid inference service at /pay/inference, answering with a local
#             fake LLM unless BEHALF_LLM_BASE_URL is set; the web app at
#             /app/) for demo-agent, signing with dev-seed's agent session
#             key, and app-agent, a bridge agent an owner binds in the app;
#             app-agent is the app's demo agent (/app/demo)
#   adk       verify-card, then the ADK agent: names lookup, inference hire,
#             paid over x402 by an x402-payer session key (behalfd session
#             create) from its own grant: hold, answer, receipt, capture
#   approval  the agent session asks for an over-threshold payment; a2a-cli
#             lists, gets and follows the approval task while the approver
#             approves (scripted; APPROVER=human waits for you to approve via
#             the printed /a/ link), then the agent retries and gets its hold
#   x402-approval  an inference task paid from a grant approving above 0.05
#             GNOT: the x402 answer carries the approval link, the approver
#             approves (scripted, or APPROVER=human), the client pays the same
#             offer again and is served
#   e2e       up, adk, approval, x402-approval, down; exit 0 iff every step did
#             what it should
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
FACILITATOR=${FACILITATOR:-127.0.0.1:8402}
FAKE_LLM=${FAKE_LLM:-127.0.0.1:8091}
# One x402 Authorize: r/behalf uses ~15-17.5M gas; the TypeScript client
# offers twice the gas price (1ugnot/1000gas) for gasWanted.
X402_GAS_WANTED=30000000
X402_FEE=60000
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

# token [NAME]: the bearer token of a client (one file per name).
token() {
	local f="$DIR/${1:-token}"
	mkdir -p "$DIR"
	[ -s "$f" ] || (umask 077 && printf 'demo-%s' "$(openssl rand -hex 16)" >"$f")
	cat "$f"
}

# running [NAME [BIN]]: the recorded pid runs BIN (a reused pid does not count).
running() {
	local name=${1:-behalfd} bin=${2:-behalfd}
	[ -f "$DIR/$name.pid" ] || return 1
	case "$(ps -p "$(cat "$DIR/$name.pid")" -o command= 2>/dev/null)" in
	*"$bin"*) return 0 ;;
	esac
	return 1
}

# llm prints the inference.llm config: BEHALF_LLM_BASE_URL/MODEL (key in
# $BEHALF_LLM_API_KEY), or scripts/fake-llm.py, started here.
llm() {
	if [ -n "${BEHALF_LLM_BASE_URL:-}" ]; then
		printf '{"baseURL": "%s", "model": "%s"%s}' "$BEHALF_LLM_BASE_URL" "${BEHALF_LLM_MODEL:?set BEHALF_LLM_MODEL}" \
			"${BEHALF_LLM_API_KEY:+, \"apiKeyEnv\": \"BEHALF_LLM_API_KEY\"}"
		return
	fi
	if ! running fake-llm fake-llm.py; then
		nohup python3 "$ROOT/scripts/fake-llm.py" "$FAKE_LLM" >"$DIR/fake-llm.log" 2>&1 </dev/null &
		echo $! >"$DIR/fake-llm.pid"
	fi
	printf '{"baseURL": "http://%s/v1", "model": "fake"}' "$FAKE_LLM"
}

# owners: the demo agent's owners as JSON strings: $DEMO_OWNERS (g1
# addresses, space-separated), default test1.
owners() {
	local o out=
	for o in ${DEMO_OWNERS:-$NS}; do out="${out:+$out, }\"$o\""; done
	printf '%s' "$out"
}

up() {
	running && return 0
	[ -s "$KB/agent.mnemonic" ] || { echo "no dev-seed keys: make e2e-up first" >&2 && exit 1; }
	mkdir -p "$DIR"
	[ -s "$DIR/receipt.key" ] || "$BIN/behalfd" receipt-keygen -out "$DIR/receipt.key"
	cat >"$DIR/behalfd.json" <<EOF
{
  "listen": "$LISTEN",
  "rpc": "http://$RPC",
  "chainId": "dev",
  "indexerWS": "ws://$INDEXER/graphql/query",
  "escrow": "$BEHALF",
  "default": "names",
  "pollInterval": "1s",
  "signers": {
    "agent": {"mnemonicFile": "$KB/agent.mnemonic", "master": "$NS"},
    "operator": {"mnemonicFile": "$KB/test1.mnemonic"},
    "app-agent": {"sessionFile": "sessions/app-agent.json", "managed": true}
  },
  "sessions": {"master": "operator"},
  "clients": [
    {"name": "demo-agent", "tokenEnv": "BEHALF_TOKEN", "signer": "agent"},
    {"name": "app-agent", "label": "Behalf demo agent", "tokenEnv": "BEHALF_APP_AGENT_TOKEN", "signer": "app-agent"}
  ],
  "agents": [
    {"name": "names", "realm": "$NAMES", "kind": "realm"},
    {"name": "inference", "realm": "$INFER", "kind": "realm", "paid": true},
    {"name": "approvals", "realm": "$BEHALF", "kind": "approvals"}
  ],
  "web": {"gnoweb": "http://$WEB", "app": {"enabled": true, "rpcPublic": "http://$RPC"}},
  "demo": {"enabled": true, "client": "app-agent", "payee": "$(addr payee)", "owners": [$(owners)]},
  "inference": {
    "operator": "operator",
    "facilitator": "http://$FACILITATOR",
    "receiptKeyFile": "receipt.key",
    "llm": $(llm)
  }
}
EOF
	log "behalfd on $BRIDGE (log: $DIR/behalfd.log)"
	BEHALF_TOKEN=$(token) BEHALF_APP_AGENT_TOKEN=$(token app-agent.token) nohup "$BIN/behalfd" serve -config "$DIR/behalfd.json" >"$DIR/behalfd.log" 2>&1 </dev/null &
	echo $! >"$DIR/behalfd.pid"
	for _ in $(seq 1 120); do
		curl -sf "$BRIDGE/agents/names/.well-known/agent-card.json" >/dev/null && return 0
		# kill -0, not running: the child may not have exec'd behalfd yet.
		kill -0 "$(cat "$DIR/behalfd.pid")" 2>/dev/null || break
		sleep 0.25
	done
	tail -20 "$DIR/behalfd.log" >&2
	exit 1
}

down() {
	running && kill "$(cat "$DIR/behalfd.pid")" && echo "stopped behalfd"
	running fake-llm fake-llm.py && kill "$(cat "$DIR/fake-llm.pid")" && echo "stopped fake-llm"
	rm -f "$DIR/behalfd.pid" "$DIR/fake-llm.pid"
}

# payer: the x402 payer's session key (behalfd session create, sized for x402
# Authorize fees) and its grants: $DIR/x402-grants holds "<plain> <approving>".
payer() {
	local kf=$DIR/sessions/x402-payer.json addr r g
	if [ ! -s "$kf" ]; then
		log "x402 payer session (behalfd session create)"
		"$BIN/behalfd" session create -config "$DIR/behalfd.json" -name x402-payer -ttl 24h \
			-authorize-gas-fee $X402_FEE -authorizes 10 -approvals 2 -calls 0
		rm -f "$DIR/x402-grants"
	fi
	if [ ! -s "$DIR/x402-grants" ]; then
		addr=$(sed -nE 's/.*"address": "(g1[a-z0-9]+)".*/\1/p' "$kf")
		for rules in "budget=1000000;max=500000;payees=$INFER" "budget=1000000;max=500000;approve_above=50000;payees=$INFER"; do
			r=$(echo | "$BIN/gnokey" maketx call -pkgpath "$BEHALF" -func OpenGrant -args "$addr" -args session \
				-args "$rules" -args "$(addr approver)" -args "$(($(date +%s) + 86400))" -send 1000000ugnot \
				-gas-fee 1000000ugnot -gas-wanted 80000000 -chainid dev -remote "$RPC" -home "$KB" \
				-insecure-password-stdin test1 2>&1) || { echo "$r" >&2 && exit 1; }
			g="${g:+$g }$(ret "$r" | sed -E 's/^([0-9]+).*/\1/')"
		done
		echo "$g" >"$DIR/x402-grants"
		echo "  payer $addr: grant $(cut -d' ' -f1 "$DIR/x402-grants"), approving grant $(cut -d' ' -f2 "$DIR/x402-grants")"
	fi
	export BEHALF_PAYER_KEYFILE=$kf BEHALF_ESCROW=$BEHALF BEHALF_GNO_RPC=http://$RPC \
		BEHALF_APPROVER_ORIGIN=$BRIDGE X402_GAS_WANTED
}

# x402 client (clients/x402-pay): installed from its lock, with the fork's
# client built by its prepare script.
x402_client() {
	[ -d "$ROOT/clients/x402-pay/node_modules/@gnolang/x402/client/dist" ] && return
	log "x402 TypeScript client (npm ci)"
	(cd "$ROOT/clients/x402-pay" && npm ci --no-audit --no-fund)
}

adk() {
	up
	log "verify-card: realm vs served card"
	for a in names:$NAMES inference:$INFER; do
		"$BIN/behalfd" verify-card -rpc "http://$RPC" -card "$BRIDGE/agents/${a%%:*}/.well-known/agent-card.json" "${a#*:}"
	done
	x402_client
	payer
	log "stock ADK agent (clients/adk), paying with the x402 client"
	(cd "$ROOT/clients/adk" && BEHALF_GRANT=$(cut -d' ' -f1 "$DIR/x402-grants") BEHALF_BRIDGE=$BRIDGE \
		BEHALF_TOKEN=$(token) uv run -q demo.py --pay)
}

infer_cli() { (cd "$ROOT/clients/a2a-cli" && BEHALF_TOKEN=$(token) uv run -q cli.py --agent "$BRIDGE/agents/inference" "$@"); }

x402_approval() {
	up
	x402_client
	payer
	local grant task out pid r approval
	grant=$(cut -d' ' -f2 "$DIR/x402-grants")
	log "a2a-cli asks the inference agent; the payer's grant $grant approves above 0.05 GNOT"
	task=$(infer_cli send "summarize the approvals" | tail -1 | cut -d' ' -f1)
	echo "  task $task"
	out=$DIR/x402-approval.out
	(cd "$ROOT/clients/x402-pay" && BEHALF_GRANT=$grant node pay.mjs "$BRIDGE/pay/inference/$task") >"$out" &
	pid=$!
	for _ in $(seq 1 60); do
		grep -q approval-required "$out" 2>/dev/null && break
		kill -0 "$pid" 2>/dev/null || break
		sleep 0.5
	done
	approval=$(sed -nE 's/.*"event":"approval-required","task":"([^"]+)".*/\1/p' "$out")
	[ -n "$approval" ] || { cat "$out" >&2; echo "no approval asked" >&2 && exit 1; }
	echo "  approval link: $(sed -nE 's/.*"url":"([^"]+)".*/\1/p' "$out" | head -1)"
	if [ "$APPROVER" = human ]; then
		echo "  waiting for the approver to approve"
	else
		r=$(echo | "$BIN/gnokey" maketx call -pkgpath "$BEHALF" -func Approve -args "$approval" \
			-gas-fee 1000000ugnot -gas-wanted 80000000 -chainid dev -remote "$RPC" -home "$KB" \
			-insecure-password-stdin approver 2>&1) || { echo "$r" >&2 && exit 1; }
		echo "  approver Approve -> $(ret "$r")"
	fi
	wait "$pid" || { cat "$out" >&2; echo "payment not served" >&2 && exit 1; }
	echo "  paid: $(tail -1 "$out" | cut -c1-160)…"
	infer_cli get "$task" | grep -q TASK_STATE_COMPLETED || { infer_cli get "$task" >&2; exit 1; }
	echo "  $(infer_cli get "$task" | cut -c1-160)"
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
	x402_approval
	log "demo e2e ok"
}

case "${1:-}" in
up) up ;;
down) down ;;
adk) adk ;;
approval) approval ;;
x402-approval) x402_approval ;;
e2e) e2e ;;
*) echo "usage: $0 up|down|adk|approval|x402-approval|e2e" >&2 && exit 2 ;;
esac
