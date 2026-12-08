#!/usr/bin/env bash
# Seeds a running local gnodev (make dev) with the Behalf demo (spec §5.6).
# Each run opens a new grant; payment and task ids are scoped by its id, so the
# script can be re-run on the same node or on a fresh one.
# Keys live in .cache/dev-keys with empty passphrases: local throwaway keys only.
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
GNOKEY=${GNOKEY:-$ROOT/.cache/bin/gnokey}
KB=${KB:-$ROOT/.cache/dev-keys}
RPC=${RPC:-127.0.0.1:26657}
CHAIN=${CHAIN:-dev}
WEB=${WEB:-http://127.0.0.1:8888}

case "$RPC" in
127.0.0.1:* | localhost:*) ;;
*) echo "refusing non-local RPC $RPC" >&2 && exit 1 ;;
esac

NS=g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5
BEHALF=gno.land/r/$NS/behalf/v0
AGENTS=gno.land/r/$NS/agents/v0
ECHO=gno.land/r/$NS/agents/echo/v0
NAMES=gno.land/r/$NS/agents/names/v0
INFER=gno.land/r/$NS/agents/inference/v0
GNOTIF=gno.land/r/nym-gfanton001/gnotif/v1
# gnodev's default deployer; its mnemonic is public in the gno repo.
TEST1_MNEMONIC="source bonus chronic canvas draft south burst lottery vacant surface solve popular case indicate oppose farm nothing bullet exhibit title speed wink action roast"
GNOT=1000000

mkdir -p "$KB"
OUT=$(mktemp)
trap 'rm -f "$OUT"' EXIT

log() { printf '\n== %s\n' "$*"; }

# gnokey reads the mnemonic and the passphrase with separate buffered readers:
# the input must arrive in two writes.
addkey() {
	local name=$1 mnemonic=${2:-}
	# behalfd refuses mnemonic files other users can read.
	if "$GNOKEY" list -home "$KB" | grep "\. $name (local)" >/dev/null; then
		chmod 600 "$KB/$name.mnemonic" 2>/dev/null || true
		return
	fi
	if [ -z "$mnemonic" ]; then
		mnemonic=$("$GNOKEY" generate -home "$KB" | tail -1)
	fi
	(umask 077 && printf '%s\n' "$mnemonic" >"$KB/$name.mnemonic")
	(printf '%s\n' "$mnemonic"; sleep 0.3; printf '\n') |
		"$GNOKEY" add -home "$KB" -recover -insecure-password-stdin -force "$name" >/dev/null 2>&1
}

info() { "$GNOKEY" list -home "$KB" | grep "\. $1 (local)"; }
addr() { info "$1" | sed -E 's/.*addr: (g1[a-z0-9]+).*/\1/'; }
pub() { info "$1" | sed -E 's/.*pub: (gpub1[a-z0-9]+).*/\1/'; }

balance() {
	"$GNOKEY" query -remote "$RPC" "bank/balances/$1" | sed -nE 's/.*"([0-9]+)ugnot".*/\1/p' | head -1
}

# tx SIGNER [-master M] ARGS... : signs ARGS with SIGNER; output in $OUT.
tx() {
	local signer=$1
	shift
	echo | "$GNOKEY" maketx "$@" -gas-fee 1000000ugnot -gas-wanted 80000000 \
		-chainid "$CHAIN" -remote "$RPC" -home "$KB" -insecure-password-stdin "$signer" >"$OUT" 2>&1
}

# call SIGNER PKG FUNC [ARG...] [-- EXTRA_FLAGS...]; prints the first return value.
call() {
	local signer=$1 pkg=$2 fn=$3
	shift 3
	local args=() extra=()
	while [ $# -gt 0 ]; do
		if [ "$1" = -- ]; then
			shift
			extra=("$@")
			break
		fi
		args+=(-args "$1")
		shift
	done
	if ! tx "$signer" call -pkgpath "$pkg" -func "$fn" "${args[@]}" ${extra[@]+"${extra[@]}"}; then
		echo "tx failed: $fn" >&2
		cat "$OUT" >&2
		return 1
	fi
	ret
}

ret() { grep -m1 '^(' "$OUT" | sed -E 's/^\((.*) [a-z0-9.]+\)$/\1/'; }
events() { grep -oE '"type":"[A-Za-z]+"' "$OUT" | cut -d'"' -f4 | paste -sd, - || true; }
show() { printf '  %-44s -> %s  [%s]\n' "$1" "$2" "$(events)"; }
expect() {
	case "$2" in
	$3) ;;
	*) echo "unexpected result for $1: $2 (want $3)" >&2 && exit 1 ;;
	esac
}

"$GNOKEY" query -remote "$RPC" auth/accounts/$NS >/dev/null || {
	echo "no node at $RPC: run make dev first" >&2
	exit 1
}

log "keys ($KB)"
addkey test1 "$TEST1_MNEMONIC"
for k in agent child payee approver mallory; do addkey "$k"; done
OWNER=$(addr test1)
AGENT=$(addr agent)
CHILD=$(addr child)
PAYEE=$(addr payee)
APPROVER=$(addr approver)
MALLORY=$(addr mallory)
for k in test1 agent child payee approver mallory; do printf '  %-9s %s\n' "$k" "$(addr $k)"; done
[ "$OWNER" = "$NS" ] || { echo "test1 key mismatch" >&2 && exit 1; }

log "funding from test1"
# agent is a session key: it must never get an account of its own.
for k in child payee approver; do
	a=$(addr $k)
	b=$(balance "$a")
	if [ "${b:-0}" -lt $((20 * GNOT)) ]; then
		tx test1 send -send $((50 * GNOT))ugnot -to "$a" || { cat "$OUT" >&2 && exit 1; }
	fi
	printf '  %-9s %s ugnot\n' "$k" "$(balance "$a")"
done

log "gnotif triggers"
# Idempotent: a repeat keeps the ids and declares nothing.
r=$(call test1 $BEHALF EnableNotifications)
show "deployer EnableNotifications" "$r"
expect EnableNotifications "$r" '"v1-*,v1-*"'
"$GNOKEY" query -remote "$RPC" vm/qrender --data "$GNOTIF:target/$BEHALF" | grep -E '^- ' | sed -E 's/^- \[\*\*(v1-[0-9]+)\*\*\]\([^)]*\) [^ ]+ · /  \1  /; s/\\//g'

log "grant"
NOW=$(date +%s)
EXPIRES=$((NOW + 4 * 86400))
DL=$((NOW + 3600))
RULES="budget=$((10 * GNOT));period=day;period_budget=$((6 * GNOT));max=$((5 * GNOT));approve_above=$((2 * GNOT));sub_max=$((1 * GNOT));payees=$PAYEE,$INFER;charge=$INFER"
echo "  rules: $RULES"
G=$(call test1 $BEHALF OpenGrant "$AGENT" session "$RULES" "$APPROVER" "$EXPIRES" -- -send $((10 * GNOT))ugnot)
G=${G%% *}
show "OpenGrant (deposit 10 GNOT, approver=approver)" "$G"
expect OpenGrant "$G" '[0-9]*'

log "agent session key"
if "$GNOKEY" query -remote "$RPC" "auth/accounts/$OWNER/session/$AGENT" >/dev/null 2>&1; then
	echo "  session exists"
else
	tx test1 session create -pubkey "$(pub agent)" -allow-paths "vm/exec:gno.land/r/$NS" \
		-expires-at 7d -spend-limit $((40 * GNOT))ugnot || { cat "$OUT" >&2 && exit 1; }
	echo "  session created (AllowPaths vm/exec:gno.land/r/$NS, SpendLimit 40 GNOT, 7d)"
fi
AS=(-- -master test1)

log "payments"
r=$(call agent $BEHALF Authorize "$G" "$PAYEE" $((15 * GNOT / 10)) pay-1 "$DL" "" "${AS[@]}")
show "Authorize 1.5 GNOT -> payee (pay-1)" "$r"
expect Authorize "$r" "\"ok:$G/pay-1\""
r=$(call payee $BEHALF Capture "$G/pay-1")
show "payee Capture $G/pay-1" "$r"
expect Capture "$r" '"ok"'

r=$(call agent $BEHALF Authorize "$G" "$PAYEE" $((25 * GNOT / 10)) pay-big "$DL" "" "${AS[@]}")
show "Authorize 2.5 GNOT (over approve_above)" "$r"
expect Authorize "$r" '"needs_approval:*'
TASK=$(echo "$r" | sed -E 's/"needs_approval:(.*)"/\1/')

r=$(call agent $BEHALF Authorize "$G" "$PAYEE" $((22 * GNOT / 10)) pay-rej "$DL" "" "${AS[@]}")
show "Authorize 2.2 GNOT (over approve_above)" "$r"
TASK_REJ=$(echo "$r" | sed -E 's/"needs_approval:(.*)"/\1/')
r=$(call approver $BEHALF Reject "$TASK_REJ")
show "approver Reject $TASK_REJ" "$r"
expect Reject "$r" '"ok"'

log "refusals"
r=$(call agent $BEHALF Authorize "$G" "$MALLORY" $((1 * GNOT)) inj-1 "$DL" "" "${AS[@]}")
show "Authorize 1 GNOT -> injected payee" "$r"
expect Authorize "$r" '"payee_not_allowed"'
r=$(call agent $BEHALF Authorize "$G" "$PAYEE" $((6 * GNOT)) big-1 "$DL" "" "${AS[@]}")
show "Authorize 6 GNOT (over max 5)" "$r"
expect Authorize "$r" '"amount_out_of_range"'
r=$(call agent $BEHALF Authorize "$G" "$PAYEE" $((15 * GNOT / 10)) pay-1 "$DL" "" "${AS[@]}")
show "Authorize pay-1 again (replay)" "$r"
expect Authorize "$r" '"already_settled"'

log "delegation"
C=$(call agent $BEHALF DelegateGrant "$G" "$CHILD" account "budget=$((1 * GNOT));max=$((5 * GNOT / 10));payees=$PAYEE" "${AS[@]}")
C=${C%% *}
show "agent DelegateGrant -> child" "$C"
expect DelegateGrant "$C" '[0-9]*'
r=$(call child $BEHALF Authorize "$C" "$PAYEE" $((3 * GNOT / 10)) c-1 "$DL" "")
show "child Authorize 0.3 GNOT (c-1)" "$r"
expect Authorize "$r" "\"ok:$G/c-1\""
r=$(call child $BEHALF Authorize "$C" "$PAYEE" $((8 * GNOT / 10)) c-2 "$DL" "")
show "child Authorize 0.8 GNOT (over child max)" "$r"

log "inference agent (paid A2A task)"
IT=infer-$G
r=$(call agent $INFER SubmitTask "$IT" infer ctx-$G "summarize the grant" "${AS[@]}")
show "agent SubmitTask $IT" "$(echo "$r" | grep -oE 'TASK_STATE_[A-Z_]+' | head -1)"
# The hold's ref is the task input's sha256: the realm refuses any other.
r=$(call agent $BEHALF Authorize "$G" "$INFER" 100000 "$IT" "$DL" "$(printf %s "summarize the grant" | shasum -a 256 | cut -d' ' -f1)" "${AS[@]}")
show "Authorize 0.1 GNOT -> inference" "$r"
expect Authorize "$r" "\"ok:$G/$IT\""
r=$(call test1 $INFER MarkPaid "$IT" "$G/$IT")
show "operator MarkPaid" "$(echo "$r" | grep -oE 'TASK_STATE_[A-Z_]+' | head -1)"
expect MarkPaid "$r" '*TASK_STATE_WORKING*'
r=$(call test1 $INFER Complete "$IT" sha256-demo https://example.com/result/$G)
show "operator Complete" "$(echo "$r" | grep -oE 'TASK_STATE_[A-Z_]+' | head -1)"

log "echo + names agents"
r=$(call test1 $ECHO SubmitTask echo-$G echo ctx-$G "hello behalf")
show "echo SubmitTask echo-$G" "$(echo "$r" | grep -oE 'TASK_STATE_[A-Z_]+' | head -1)"
r=$(call test1 $ECHO SubmitTask echo-in-$G echo ctx-$G input-please)
show "echo SubmitTask echo-in-$G" "$(echo "$r" | grep -oE 'TASK_STATE_[A-Z_]+' | head -1)"
r=$(call payee $NAMES SubmitTask names-$G lookup ctx-$G "$OWNER")
show "names lookup test1" "$(echo "$r" | grep -oE 'TASK_STATE_[A-Z_]+' | head -1) $(echo "$r" | grep -oE '[a-z0-9_]+ -> g1[a-z0-9]+' | head -1)"
NYM=$(printf 'nym-behalf%03d' "$G")
r=$(call payee $NAMES SubmitTask names-av-$G available ctx-$G "$NYM")
show "names available $NYM" "$(echo "$r" | grep -oE 'TASK_STATE_[A-Z_]+' | head -1) $(echo "$r" | grep -oE 'data:text/plain,[a-z]+' | head -1)"

R=/r/${BEHALF#gno.land/r/}
cat <<EOF

== done: grant $G (child $C), pending approval $TASK
  approver mnemonic (for Adena): $KB/approver.mnemonic  addr $APPROVER
  approve by CLI: $GNOKEY maketx call -pkgpath $BEHALF -func Approve -args $TASK -gas-fee 1000000ugnot -gas-wanted 80000000 -chainid $CHAIN -remote $RPC -home $KB approver

  $WEB$R
  $WEB$R:grant/$G
  $WEB$R:grant/$G/approvals
  $WEB$R:grant/$C
  $WEB$R:hold/$G/pay-1/receipt
  $WEB$R:hold/$G/pay-1/receipt.json
  $WEB$R:task/$TASK/view
  $WEB$R:task/$TASK
  $WEB$R\$help
  $WEB/r/${AGENTS#gno.land/r/}
  $WEB/r/${AGENTS#gno.land/r/}:$AGENT
  $WEB/r/${AGENTS#gno.land/r/}:$INFER
  $WEB/r/${AGENTS#gno.land/r/}:$INFER/registration.json
  $WEB/r/${INFER#gno.land/r/}
  $WEB/r/${ECHO#gno.land/r/}
  $WEB/r/${NAMES#gno.land/r/}
  $WEB/r/${GNOTIF#gno.land/r/}:target/$BEHALF
EOF
