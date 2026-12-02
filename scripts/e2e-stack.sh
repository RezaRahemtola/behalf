#!/usr/bin/env bash
# Local e2e stack: gnodev (the `make dev` flags, from GNODEV_FLAGS) + tx-indexer
# on it + the x402 facilitator (auth-capture into r/behalf) + scripts/dev-seed.sh.
# usage: e2e-stack.sh up|down|status   (run through `make e2e-up` / `make e2e-down`)
# The chain is in-memory: every `up` starts a fresh chain and indexer db.
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
STATE=${STATE:-$ROOT/.cache/e2e}
BIN=$ROOT/.cache/bin
RPC=${RPC:-127.0.0.1:26657}
WEB=${WEB:-127.0.0.1:8888}
INDEXER=${INDEXER:-127.0.0.1:8546}
FACILITATOR=${FACILITATOR:-127.0.0.1:8402}
APPROVAL_ORIGIN=${APPROVAL_ORIGIN:-http://127.0.0.1:8090}
SEED=${SEED:-1}
NS=g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5
BEHALF=gno.land/r/$NS/behalf/v0

log() { printf '== %s\n' "$*"; }

# alive NAME: the recorded pid runs NAME's binary (a reused pid does not count).
alive() {
	local pid bin
	[ -f "$STATE/$1.pid" ] || return 1
	pid=$(cat "$STATE/$1.pid")
	case $1 in
	indexer) bin=tx-indexer ;;
	facilitator) bin=gnofacilitator ;;
	*) bin=$1 ;;
	esac
	[ "$(basename "$(ps -p "$pid" -o comm= 2>/dev/null)")" = "$bin" ]
}

# wait_for NAME SECONDS CMD...: polls CMD every 0.5s.
wait_for() {
	local name=$1 secs=$2 i
	shift 2
	for ((i = 0; i < secs * 2; i++)); do
		if "$@" >/dev/null 2>&1; then
			return 0
		fi
		if ! alive "$name"; then
			echo "$name exited; log: $STATE/$name.log" >&2
			tail -20 "$STATE/$name.log" >&2
			return 1
		fi
		sleep 0.5
	done
	echo "$name not ready after ${secs}s; log: $STATE/$name.log" >&2
	tail -20 "$STATE/$name.log" >&2
	return 1
}

node_ready() {
	curl -fsS "http://$RPC/status" | grep -qE '"latest_block_height": *"[1-9]' &&
		"$BIN/gnokey" query -remote "$RPC" vm/qrender --data "$BEHALF:" >/dev/null
}

indexer_ready() {
	local node idx
	node=$(curl -fsS "http://$RPC/status" | sed -nE 's/.*"latest_block_height": *"([0-9]+)".*/\1/p')
	idx=$(curl -fsS -H 'Content-Type: application/json' -d '{"query":"{ latestBlockHeight }"}' \
		"http://$INDEXER/graphql/query" | sed -nE 's/.*"latestBlockHeight":([0-9]+).*/\1/p')
	[ -n "$idx" ] && [ -n "$node" ] && [ "$idx" -ge $((node - 1)) ]
}

facilitator_ready() { curl -fsS "http://$FACILITATOR/supported" | grep -q "$BEHALF"; }

# port_free HOST:PORT: nothing accepts TCP there. gnodev's p2p listeners use
# ephemeral ports, so RPC, web and indexer are the only fixed ones.
port_free() { ! (exec 3<>"/dev/tcp/${1%:*}/${1##*:}") 2>/dev/null; }

start() {
	local name=$1
	shift
	nohup "$@" >"$STATE/$name.log" 2>&1 </dev/null &
	echo $! >"$STATE/$name.pid"
}

stop() {
	local name=$1 pid i
	alive "$name" || {
		rm -f "$STATE/$name.pid"
		return 0
	}
	pid=$(cat "$STATE/$name.pid")
	kill "$pid" 2>/dev/null || true
	for ((i = 0; i < 20; i++)); do
		kill -0 "$pid" 2>/dev/null || break
		sleep 0.5
	done
	kill -9 "$pid" 2>/dev/null || true
	rm -f "$STATE/$name.pid"
	log "stopped $name"
}

up() {
	: "${GNODEV_FLAGS:?GNODEV_FLAGS unset: run make e2e-up}"
	mkdir -p "$STATE"
	if alive gnodev || alive indexer || alive facilitator; then
		echo "stack already up (make e2e-down first)" >&2
		exit 1
	fi
	for a in "$RPC" "$WEB" "$INDEXER" "$FACILITATOR"; do
		port_free "$a" || {
			echo "$a is in use (make dev running?)" >&2
			exit 1
		}
	done
	trap 'down' ERR
	trap 'down; exit 130' INT TERM

	log "gnodev on $RPC"
	# shellcheck disable=SC2086 # GNODEV_FLAGS is a flag list
	(cd "$ROOT/gno" && export GNOROOT="$ROOT/.cache/gno" && start gnodev "$BIN/gnodev" $GNODEV_FLAGS)
	wait_for gnodev 180 node_ready

	log "tx-indexer on $INDEXER"
	rm -rf "$STATE/indexer-db"
	start indexer "$BIN/tx-indexer" start -remote "http://$RPC" -db-path "$STATE/indexer-db" \
		-listen-address "$INDEXER" -log-level warn
	wait_for indexer 60 indexer_ready

	log "x402 facilitator on $FACILITATOR"
	start facilitator "$BIN/gnofacilitator" -listen "$FACILITATOR" -rpc "http://$RPC" -chain-id dev \
		-escrow-realm "$BEHALF" -approval-url "$APPROVAL_ORIGIN"
	wait_for facilitator 30 facilitator_ready

	if [ "$SEED" = 1 ]; then
		log "seeding (log: $STATE/seed.log)"
		RPC=$RPC "$ROOT/scripts/dev-seed.sh" >"$STATE/seed.log" 2>&1 || {
			tail -20 "$STATE/seed.log" >&2
			false
		}
	fi
	trap - ERR INT TERM
	log "up: rpc http://$RPC, indexer ws://$INDEXER/graphql/query, facilitator http://$FACILITATOR"
}

down() {
	stop facilitator
	stop indexer
	stop gnodev
}

status() {
	for n in gnodev indexer facilitator; do
		if alive "$n"; then echo "$n up (pid $(cat "$STATE/$n.pid"))"; else echo "$n down"; fi
	done
}

case "${1:-}" in
up) up ;;
down) down ;;
status) status ;;
*) echo "usage: $0 up|down|status" >&2 && exit 2 ;;
esac
