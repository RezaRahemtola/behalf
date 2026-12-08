#!/usr/bin/env bash
# Web app click-through with the real Adena extension (web/e2e), on a running
# seeded local stack (make e2e-up). Run through `make web-e2e`.
# usage: web-e2e.sh up|test|down
#   up    keys: alice (the owner, Adena's first account, funded from test1),
#         ext-agent and sub-agent (agents' own session keys); behalfd with the app and
#         the demo, alice as the demo owner, its bridge agent unbound
#   test  Playwright, headed (Adena popups never open headless); extra args go
#         to `playwright test`
#   down  stop behalfd
# Local throwaway keys only (.cache/dev-keys, empty passphrases).
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
BIN=$ROOT/.cache/bin
KB=$ROOT/.cache/dev-keys
RPC=${RPC:-127.0.0.1:26657}
GNOT=1000000

case "$RPC" in
127.0.0.1:* | localhost:*) ;;
*) echo "refusing non-local RPC $RPC" >&2 && exit 1 ;;
esac

addr() { "$BIN/gnokey" list -home "$KB" | grep "\. $1 (local)" | sed -E 's/.*addr: (g1[a-z0-9]+).*/\1/'; }

# addkey NAME MNEMONIC: gnokey reads the mnemonic and the passphrase
# with separate buffered readers, so the input arrives in two writes.
addkey() {
	"$BIN/gnokey" list -home "$KB" | grep "\. $1 (local)" >/dev/null && return
	(printf '%s\n' "$2"; sleep 0.3; printf '\n') |
		"$BIN/gnokey" add -home "$KB" -recover -insecure-password-stdin "$1" >/dev/null 2>&1
}

fund() {
	local b
	b=$("$BIN/gnokey" query -remote "$RPC" "bank/balances/$1" | sed -nE 's/.*"([0-9]+)ugnot".*/\1/p' | head -1)
	[ "${b:-0}" -ge $((100 * GNOT)) ] && return
	echo | "$BIN/gnokey" maketx send -send $((300 * GNOT))ugnot -to "$1" -gas-fee 1000000ugnot -gas-wanted 2000000 \
		-chainid dev -remote "$RPC" -home "$KB" -insecure-password-stdin test1 >/dev/null 2>&1
}

up() {
	[ -s "$KB/test1.mnemonic" ] || { echo "no dev-seed keys: make e2e-up first" >&2 && exit 1; }
	if [ ! -s "$KB/alice.mnemonic" ]; then
		(umask 077 && "$BIN/gnokey" generate -home "$KB" | tail -1 >"$KB/alice.mnemonic")
	fi
	for k in ext-agent sub-agent; do
		if [ ! -s "$KB/$k.mnemonic" ]; then
			(umask 077 && "$BIN/gnokey" generate -home "$KB" | tail -1 >"$KB/$k.mnemonic")
		fi
	done
	addkey alice "$(cat "$KB/alice.mnemonic")"
	addkey ext-agent "$(cat "$KB/ext-agent.mnemonic")"
	addkey sub-agent "$(cat "$KB/sub-agent.mnemonic")"
	fund "$(addr alice)"
	for k in alice ext-agent sub-agent; do printf '  %-9s %s\n' "$k" "$(addr $k)"; done
	# A key file from an earlier chain would show the agent bound to its owner.
	pid=$ROOT/.cache/demo/behalfd.pid
	if ! { [ -f "$pid" ] && kill -0 "$(cat "$pid")" 2>/dev/null; }; then
		rm -f "$ROOT/.cache/demo/sessions/app-agent.json"
	fi
	DEMO_OWNERS=$(addr alice) "$ROOT/scripts/demo.sh" up
}

case "${1:-}" in
up) up ;;
test)
	shift
	cd "$ROOT/web/e2e"
	[ -d node_modules ] || npm ci --no-audit --no-fund
	npx playwright install chromium
	HEADED=1 npx playwright test "$@"
	;;
down) "$ROOT/scripts/demo.sh" down ;;
*) echo "usage: $0 up|test|down" >&2 && exit 2 ;;
esac
