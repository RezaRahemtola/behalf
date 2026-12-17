#!/usr/bin/env bash
# Deploys the Behalf packages under the deployer's address namespace on onyx,
# mainnet or a local node, then runs the post-deploy steps. Every tx is
# simulated first; its gas wanted and fee come from the simulation, and it is
# broadcast only after a "yes" (or --yes). Steps already done are skipped, so a
# rerun resumes where the last run stopped.
#
#   scripts/deploy.sh --network onyx|mainnet|local [--yes] [--dry-run]
#                     [--only STEP] [--from STEP] [--list]
#
# --dry-run simulates every tx and broadcasts none. Steps that need a package
# live (calls, checks) are skipped in a dry run where it is not live yet; with
# no deployer account on the chain, simulations are skipped too (a chain only
# simulates for an existing account).
#
# Mainnet has no gnotif: its build omits NOTIFY_FILES and call:notifications.
#
# Env: KEY (deployer), KB (keybase home), PASSFILE (the key's password file),
# GNOKEY, RPC and CHAIN (local only), NOTIFY (local only: 0 deploys the
# mainnet file set, default 1), REPO_SHA (commit the agents' repoAtSha pins
# instead of the one in the sources), OPERATOR (inference operator to hand the
# role to; unset keeps the deployer), LIVE_TIMEOUT (seconds to wait for a
# parked package to be enabled, default 7200), VERSION (path version of every
# package, default v0; the sources' own and cross-package paths are rewritten),
# NOWAIT (1: a pkg step returns once its package is submitted instead of
# waiting for it to be enabled).
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
GNOKEY=${GNOKEY:-$ROOT/.cache/bin/gnokey}
KEY=${KEY:-deployer}
KB=${KB:-$HOME/.config/behalf/gnokey}
PASSFILE=${PASSFILE:-$HOME/.config/behalf/deployer.password}
LIVE_TIMEOUT=${LIVE_TIMEOUT:-7200}
NOWAIT=${NOWAIT:-0}
VERSION=${VERSION:-v0}
# The namespace the sources are written against (gnodev's test1).
SRC_NS=g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5
GNOTIF=gno.land/r/nym-gfanton001/gnotif/v1
# The only files importing gnotif; Makefile test-mainnet tests without them.
NOTIFY_FILES=(r/behalf/notify.gno)
REPO=github.com/RezaRahemtola/behalf

NETWORK= YES=0 DRY=0 ONLY= FROM= LIST=0
while [ $# -gt 0 ]; do
	case "$1" in
	--network) NETWORK=$2 && shift ;;
	--yes) YES=1 ;;
	--dry-run) DRY=1 ;;
	--only) ONLY=$2 && shift ;;
	--from) FROM=$2 && shift ;;
	--list) LIST=1 ;;
	*) sed -n '2,24p' "$0" >&2 && exit 2 ;;
	esac
	shift
done

case "$NETWORK" in
onyx) RPC=https://rpc.onyx.testnets.gno.land:443 CHAIN=onyx-1 WEB=https://onyx.testnets.gno.land
	GPAS=https://gpas.onyx.testnets.gno.land NOTIFY=1 ;;
mainnet) RPC=https://rpc.gno.land:443 CHAIN=gnoland-1 WEB=https://gno.land GPAS=https://gpas.gno.land NOTIFY=0 ;;
local)
	RPC=${RPC:-127.0.0.1:36657} CHAIN=${CHAIN:-onyx-1-dryrun} WEB=${WEB:-http://127.0.0.1:38888} GPAS=
	NOTIFY=${NOTIFY:-1}
	case "$RPC" in 127.0.0.1:* | localhost:*) ;; *) echo "local: refusing non-local RPC $RPC" >&2 && exit 1 ;; esac
	# A local chain must not share a real chain's id: the signatures would be valid there.
	case "$CHAIN" in onyx-1 | gnoland-1) echo "local: refusing chain id $CHAIN" >&2 && exit 1 ;; esac ;;
*) echo "--network onyx|mainnet|local is required" >&2 && exit 2 ;;
esac
case "$NOTIFY" in 0 | 1) ;; *) echo "NOTIFY must be 0 or 1" >&2 && exit 2 ;; esac
[[ $VERSION =~ ^v[0-9]+$ ]] || { echo "VERSION must look like v1" >&2 && exit 2; }
if [ -n "${REPO_SHA-}" ]; then
	[[ $REPO_SHA =~ ^[0-9a-f]{40}$ ]] || { echo "REPO_SHA must be a full 40-hex sha" >&2 && exit 2; }
	git -C "$ROOT" cat-file -e "$REPO_SHA^{commit}" 2>/dev/null || { echo "REPO_SHA $REPO_SHA is not a local commit" >&2 && exit 2; }
fi

# Package dirs under gno/, in dependency order, with the storage deposit each
# may lock: the deposit measured on a local node x1.5, rounded up.
PKGS=(
	"p/a2a      a2a/$VERSION             4700000"
	"p/policy   policy/$VERSION          3100000"
	"r/agents   agents/$VERSION          8000000"
	"r/behalf   behalf/$VERSION          20500000"
	"r/agents/echo      agents/echo/$VERSION      4400000"
	"r/agents/names     agents/names/$VERSION     3800000"
	"r/agents/inference agents/inference/$VERSION 4700000"
)
STEPS=(pkg:p/a2a pkg:p/policy pkg:r/agents pkg:r/behalf pkg:r/agents/echo pkg:r/agents/names pkg:r/agents/inference
	check:registered call:notifications call:operator check:render)
[ "$NOTIFY" = 1 ] || STEPS=("${STEPS[@]/call:notifications/}")

if [ "$LIST" = 1 ]; then
	for s in "${STEPS[@]}"; do [ -z "$s" ] || echo "$s"; done
	exit 0
fi
[ -x "$GNOKEY" ] || { echo "no gnokey at $GNOKEY: make tools" >&2 && exit 1; }
[ -r "$PASSFILE" ] || { echo "cannot read PASSFILE $PASSFILE" >&2 && exit 1; }

NS=$("$GNOKEY" list -home "$KB" | grep "\. $KEY (local)" | sed -E 's/.*addr: (g1[a-z0-9]+).*/\1/')
[ -n "$NS" ] || { echo "no key $KEY in $KB" >&2 && exit 1; }
path_of() { # DIR -> deployed pkg path
	local t=${1%%/*} rest
	for e in "${PKGS[@]}"; do
		read -r d rest _ <<<"$e"
		[ "$d" = "$1" ] && echo "gno.land/$t/$NS/$rest" && return
	done
	return 1
}
deposit_of() {
	for e in "${PKGS[@]}"; do
		read -r d _ dep <<<"$e"
		[ "$d" = "$1" ] && echo "$dep" && return
	done
	return 1
}
BEHALF=$(path_of r/behalf)
AGENTS=$(path_of r/agents)
INFER=$(path_of r/agents/inference)
AGENT_REALMS=("$(path_of r/agents/echo)" "$(path_of r/agents/names)" "$INFER")

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT
OUT=$TMP/out

log() { printf '\n== %s\n' "$*"; }
die() { echo "error: $*" >&2 && exit 1; }

# The RPC drops requests now and then (502, hangs): every query is retried.
TO=()
command -v timeout >/dev/null && TO=(timeout 30)
query() { # PATH [DATA]
	local i
	for i in 1 2 3 4 5 6; do
		if ${TO[@]+"${TO[@]}"} "$GNOKEY" query -remote "$RPC" "$1" ${2+-data "$2"} >"$TMP/q" 2>&1; then
			awk 'f { print; next } /^data: / { f = 1; sub(/^data: /, ""); print }' "$TMP/q"
			return 0
		fi
		if ! grep -q 'invalid status code\|unable to send\|deadline exceeded\|EOF\|connection' "$TMP/q"; then
			grep -q 'Data:\|ERR' "$TMP/q" && { cat "$TMP/q" >&2; return 1; }
		fi
		sleep $((i * 2))
	done
	cat "$TMP/q" >&2
	return 1
}
pkg_status() { query vm/qpkgmeta_json "$1" | sed -nE 's/.*"status": *"([a-z]+)".*/\1/p'; }
seq_of() { query "auth/accounts/$NS" | tr -d ' \n' | sed -nE 's/.*"sequence":"([0-9]+)".*/\1/p'; }
balance() {
	local b
	b=$(query "bank/balances/$NS") || return 1
	b=$(echo "$b" | sed -nE 's/.*"([0-9]+)ugnot".*/\1/p')
	echo "${b:-0}"
}
policy() { query params/vm:p:code_submission_policy | tr -d '"'; }
# gasprice -> "GAS PRICE" (PRICE ugnot per GAS gas)
gas_price() {
	query auth/gasprice | tr -d ' \n' | sed -nE 's/.*"gas":"([0-9]+)","price":"([0-9]+)ugnot".*/\1 \2/p'
}

# The password file goes to gnokey's stdin: never on a command line or in logs.
gk() { "$GNOKEY" maketx "$@" -chainid "$CHAIN" -remote "$RPC" -home "$KB" -insecure-password-stdin "$KEY" <"$PASSFILE" >"$OUT" 2>&1; }

field() { sed -nE "s/^$1: *(-?[0-9]+).*/\1/p" "$OUT" | head -1; }

# tx LABEL MAXDEPOSIT MAKETX_ARGS...: simulates, prints the plan, asks, then
# broadcasts with retries. Sets TX_GAS, TX_FEE, TX_DEPOSIT, TX_DELTA.
tx() {
	local label=$1 maxdep=$2
	shift 2
	local depflag=()
	[ "$maxdep" = 0 ] || depflag=(-max-deposit "${maxdep}ugnot")
	if [ "$HAS_ACCOUNT" = 0 ]; then
		printf '  %-34s not simulated: %s has no account on %s' "$label" "$NS" "$CHAIN"
		[ "$maxdep" = 0 ] || printf ' (max-deposit %sugnot)' "$maxdep"
		echo
		return 0
	fi
	local sim_ok=0 i
	for i in 1 2 3 4; do
		if gk "$@" "${depflag[@]+"${depflag[@]}"}" -gas-fee 500000ugnot -gas-wanted 500000000 -simulate only; then
			sim_ok=1 && break
		fi
		grep -q '^GAS USED' "$OUT" && break
		sleep $((i * 3))
	done
	local used
	used=$(field 'GAS USED')
	if [ "$sim_ok" != 1 ] || [ -z "$used" ]; then
		cat "$OUT" >&2
		die "$label: simulation failed"
	fi
	read -r pg pp <<<"$(gas_price)"
	[ -n "${pg:-}" ] || die "cannot read the gas price"
	# 25% gas margin; fee at 1.2x the current price (it moves with load), +1 ugnot.
	TX_GAS=$((used * 125 / 100))
	TX_FEE=$((TX_GAS * pp * 12 / (pg * 10) + 1))
	TX_DELTA=$(field 'STORAGE DELTA' || true)
	TX_DEPOSIT=$(sed -nE 's/^STORAGE FEE: *([0-9]+)ugnot.*/\1/p' "$OUT" | head -1)
	printf '  %-34s simulated gas=%s -> gas-wanted=%s fee=%sugnot' "$label" "$used" "$TX_GAS" "$TX_FEE"
	[ "$maxdep" = 0 ] || printf ' max-deposit=%sugnot' "$maxdep"
	[ -z "$TX_DEPOSIT" ] || printf ' (simulated storage %s bytes, deposit %sugnot)' "${TX_DELTA:--}" "$TX_DEPOSIT"
	echo
	if [ -n "$TX_DEPOSIT" ] && [ "$maxdep" != 0 ] && [ "$TX_DEPOSIT" -gt "$maxdep" ]; then
		die "$label: simulated deposit $TX_DEPOSIT > max-deposit $maxdep"
	fi
	[ "$DRY" = 1 ] && return 0
	echo "  planned: gnokey maketx $* ${depflag[*]-} -gas-fee ${TX_FEE}ugnot -gas-wanted $TX_GAS -chainid $CHAIN -remote $RPC $KEY"
	if [ "$YES" != 1 ]; then
		local a
		read -r -p "  broadcast to $CHAIN? type yes: " a </dev/tty
		[ "$a" = yes ] || die "$label: not confirmed"
	fi
	local before
	before=$(seq_of)
	for i in 1 2 3 4 5; do
		if gk "$@" "${depflag[@]+"${depflag[@]}"}" -gas-fee "${TX_FEE}ugnot" -gas-wanted "$TX_GAS" -simulate skip -broadcast; then
			break
		fi
		# Delivered with an error: the fee is spent, retrying would not help.
		if grep -q '^GAS USED' "$OUT"; then
			cat "$OUT" >&2
			die "$label: tx failed on chain"
		fi
		# Not delivered as far as we know: a moved sequence means it landed.
		sleep $((i * 5))
		if [ "$(seq_of)" != "$before" ]; then
			echo "  $label: broadcast reported an error but the sequence moved; treating it as landed"
			return 0
		fi
		echo "  $label: broadcast failed (attempt $i), retrying"
	done
	grep -q '^GAS USED' "$OUT" || { cat "$OUT" >&2 && die "$label: broadcast failed"; }
	echo "  landed: height $(field HEIGHT) gas used $(field 'GAS USED') hash $(sed -nE 's/^TX HASH: *//p' "$OUT")"
	local d f
	d=$(field 'STORAGE DELTA' || true)
	f=$(sed -nE 's/^STORAGE FEE: *([0-9]+)ugnot.*/\1/p' "$OUT" | head -1)
	[ -z "$f" ] || echo "  storage: $d bytes, deposit ${f}ugnot"
}

# Copies DIR's production files to $TMP/stage/DIR with the namespace rewritten.
stage() {
	local src=$ROOT/gno/$1 dst=$TMP/stage/$1
	rm -rf "$dst" && mkdir -p "$dst"
	local f
	for f in "$src"/*.gno "$src"/gnomod.toml; do
		case "$f" in *_test.gno | *_filetest.gno) continue ;; esac
		[ "$NOTIFY" = 1 ] || ! omitted "$1/${f##*/}" || continue
		sed -e "s#$SRC_NS#$NS#g" ${REPO_SHA:+-e "s#$REPO@[0-9a-f]\{40\}#$REPO@$REPO_SHA#g"} "$f" |
			sed -E "s#/(a2a|policy|agents|behalf)(/(echo|names|inference))?/v0\"#/\1\2/$VERSION\"#g" >"$dst/${f##*/}"
	done
	grep -rq "$SRC_NS" "$dst" && die "stage $1: namespace left unrewritten"
	[ "$VERSION" = v0 ] || ! grep -rqE "/(a2a|policy|agents|behalf)(/[a-z]+)?/v0([^0-9]|$)" "$dst" ||
		die "stage $1: a /v0 package path left unrewritten"
	[ "$NOTIFY" = 1 ] || ! grep -rq gnotif "$dst"/*.gno || die "stage $1: gnotif left in the build"
	echo "$dst"
}

omitted() {
	local f
	for f in "${NOTIFY_FILES[@]}"; do [ "$f" = "$1" ] && return 0; done
	return 1
}

wait_live() { # PKGPATH
	local s t0=$SECONDS
	while :; do
		s=$(pkg_status "$1" || true)
		[ "$s" = live ] && return 0
		[ $((SECONDS - t0)) -lt "$LIVE_TIMEOUT" ] || die "$1 still ${s:-unknown} after ${LIVE_TIMEOUT}s${GPAS:+: see $GPAS/?path=$1}; rerun later"
		printf '  %s is %s, waiting for approval%s\n' "$1" "${s:-unknown}" "${GPAS:+ ($GPAS/?path=$1)}"
		sleep 60
	done
}

step_pkg() { # DIR
	local p dir maxdep s
	p=$(path_of "$1")
	s=$(pkg_status "$p")
	case "$s" in
	live) echo "  $p is live, skipping" && return 0 ;;
	inert | pending)
		echo "  $p is submitted ($s)"
		[ "$DRY" = 1 ] || [ "$NOWAIT" = 1 ] || wait_live "$p"
		return 0
		;;
	absent | "") ;;
	*) die "$p: unexpected status $s" ;;
	esac
	dir=$(stage "$1")
	echo "  files: $(cd "$dir" && echo *.gno)"
	{ grep -rhoE "$REPO@[0-9a-f]{40}" "$dir" || true; } | sort -u | sed 's/^/  repoAtSha: /'
	# A package whose import is not live stays parked, and gpao may refuse
	# that content for good: every import must be live before submitting.
	local imp
	for imp in $(sed -nE 's/^(import)?[[:space:]]*([A-Za-z_][A-Za-z0-9_]*[[:space:]]+)?"(gno\.land\/[pr]\/[^"]+)"[[:space:]]*$/\3/p' "$dir"/*.gno | sort -u); do
		case "$imp" in gno.land/?/"$NS"/*) [ "$DRY" = 1 ] && continue ;; esac
		[ "$(pkg_status "$imp")" = live ] || die "$1 imports $imp, which is not live on $CHAIN"
	done
	maxdep=$(deposit_of "$1")
	tx "addpkg $1" "$maxdep" addpkg -pkgpath "$p" -pkgdir "$dir"
	[ "$DRY" = 1 ] && return 0
	[ "$NOWAIT" = 1 ] && return 0
	if [ "$(policy)" = inert ]; then
		wait_live "$p"
	fi
	[ "$(pkg_status "$p")" = live ] || die "$p is not live after deploy"
}

# Fails, or in a dry run returns 1, when a package is not live.
need_live() {
	local p
	for p in "$@"; do
		[ "$(pkg_status "$p")" = live ] && continue
		[ "$DRY" = 1 ] || die "$p is not live: deploy it first"
		echo "  dry run: skipped, $p is not live"
		return 1
	done
}

step_registered() {
	need_live "$AGENTS" "${AGENT_REALMS[@]}" || return 0
	local r out
	for r in "${AGENT_REALMS[@]}"; do
		out=$(query vm/qeval "$AGENTS.IsRegistered(\"$r\")")
		echo "  IsRegistered($r) = $out"
		case "$out" in *true*) ;; *) die "$r did not register in its init" ;; esac
	done
}

step_notifications() {
	need_live "$BEHALF" "$GNOTIF" || return 0
	# Idempotent: a repeat keeps the handle and the trigger ids.
	tx "behalf.EnableNotifications" 2600000 call -pkgpath "$BEHALF" -func EnableNotifications
	[ "$DRY" = 1 ] || grep -m1 '^(' "$OUT" | sed 's/^/  returned /'
}

step_operator() {
	[ -n "${OPERATOR:-}" ] || { echo "  OPERATOR unset: the deployer stays inference operator" && return 0; }
	need_live "$INFER" || return 0
	tx "inference.SetOperator $OPERATOR" 0 call -pkgpath "$INFER" -func SetOperator -args "$OPERATOR"
	[ "$DRY" = 1 ] || grep -m1 '^(' "$OUT" | grep -q '"ok"' || { cat "$OUT" >&2 && die "SetOperator refused"; }
}

step_render() {
	local p out
	for e in "${PKGS[@]}"; do
		read -r d _ <<<"$e"
		p=$(path_of "$d")
		need_live "$p" || return 0
		case "$d" in p/*) echo "  $p live" && continue ;; esac
		out=$(query vm/qrender "$p:" | head -c 4000)
		[ -n "$out" ] || die "$p: empty Render"
		printf '  %-70s Render ok (%s)\n' "$p" "$(echo "$out" | grep -m1 -v '^$' | cut -c1-50)"
	done
	echo "  behalf.AgentCard: $(query vm/qeval "$BEHALF.AgentCard()" | cut -c1-120)"
	echo "  $WEB/r/${BEHALF#gno.land/r/}"
	echo "  $WEB/r/${AGENTS#gno.land/r/}"
}

log "network $NETWORK ($CHAIN at $RPC)"
echo "  deployer $KEY $NS, balance $(balance || echo '?')ugnot, policy $(policy || echo '?')"
HAS_ACCOUNT=1
if [ "$(query "auth/accounts/$NS" | tr -d ' \n')" = null ]; then
	[ "$DRY" = 1 ] || die "$NS has no account on $CHAIN: fund it first"
	HAS_ACCOUNT=0
	echo "  $NS has no account on $CHAIN: txs are not simulated"
fi
[ "$NOTIFY" = 1 ] || echo "  without gnotif: omits ${NOTIFY_FILES[*]} and call:notifications"
read -r pg pp <<<"$(gas_price)"
echo "  gas price ${pp}ugnot per ${pg} gas"
[ "$DRY" = 1 ] && echo "  dry run: nothing is broadcast"

if [ "$NOTIFY" = 1 ]; then
	st=$(pkg_status "$GNOTIF" || true)
	[ "$st" = live ] || echo "  WARNING: $GNOTIF is ${st:-unknown} here: r/behalf and r/agents/inference cannot be deployed"
fi

started=0
[ -z "$FROM" ] && started=1
for s in "${STEPS[@]}"; do
	[ -n "$s" ] || continue
	[ "$s" = "$FROM" ] && started=1
	[ "$started" = 1 ] || continue
	[ -z "$ONLY" ] || [ "$s" = "$ONLY" ] || continue
	log "$s"
	case "$s" in
	pkg:*) step_pkg "${s#pkg:}" ;;
	check:registered) step_registered ;;
	call:notifications) step_notifications ;;
	call:operator) step_operator ;;
	check:render) step_render ;;
	esac
done
log "done; balance now $(balance || echo '?')ugnot"
