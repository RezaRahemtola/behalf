#!/usr/bin/env bash
# Registers behalfd's realm agents on the ERC-8004 Identity Registry and
# records each returned agentId in the behalfd config (erc8004.agents).
# Prints the planned txs and sends nothing without --confirm.
#
# usage: erc8004-register.sh --config <behalfd.json> --keystore <file> [options]
#   --password-file <f>   keystore password file (default: cast prompts)
#   --rpc <url>           default https://sepolia.base.org
#   --registry <addr>     default Base Sepolia IdentityRegistry
#   --agents a,b          default: every realm agent without an id yet
#   --allow-http          accept a non-https agentURI origin (needs a non-default --rpc: local forks only)
#   --confirm             send the txs
set -euo pipefail

REGISTRY=0x8004A818BFB912233c491871b3d84c89A494BD9e
CHAIN_ID=84532
RPC=https://sepolia.base.org
CONFIG= KEYSTORE= PASSFILE= AGENTS= CONFIRM=0 ALLOW_HTTP=0 RPC_SET=0

die() { echo "error: $*" >&2; exit 1; }

# warn_perms FILE: secrets must not be readable by group or others.
warn_perms() {
	local m
	m=$(stat -c %a "$1" 2>/dev/null || stat -f %Lp "$1")
	[ $((8#$m & 8#077)) -eq 0 ] || echo "warning: $1 is mode $m; chmod 600 it" >&2
}

while [ $# -gt 0 ]; do
	case $1 in
	--config) CONFIG=${2:?}; shift 2 ;;
	--keystore) KEYSTORE=${2:?}; shift 2 ;;
	--password-file) PASSFILE=${2:?}; shift 2 ;;
	--rpc) RPC=${2:?}; RPC_SET=1; shift 2 ;;
	--registry) REGISTRY=${2:?}; shift 2 ;;
	--agents) AGENTS=${2:?}; shift 2 ;;
	--allow-http) ALLOW_HTTP=1; shift ;;
	--confirm) CONFIRM=1; shift ;;
	*) die "unknown flag $1" ;;
	esac
done
[ -n "$CONFIG" ] && [ -f "$CONFIG" ] || die "--config <behalfd.json> is required"
[ -n "$KEYSTORE" ] && [ -f "$KEYSTORE" ] || die "--keystore <file> is required (cast wallet new <dir> creates one)"
warn_perms "$KEYSTORE"
[ -z "$PASSFILE" ] || warn_perms "$PASSFILE"
for tool in cast jq; do command -v "$tool" >/dev/null || die "$tool not found"; done

BASE=$(jq -r '.baseURL // ("http://" + .listen)' "$CONFIG")
case $BASE in
https://*) ;;
*) [ "$ALLOW_HTTP" = 1 ] || die "baseURL $BASE is not https: 8004scan cannot crawl it (--allow-http for local forks)" ;;
esac
BASE=${BASE%/}
[ "$ALLOW_HTTP" = 0 ] || [ "$RPC_SET" = 1 ] || die "--allow-http needs an explicit --rpc"

[ "$(cast chain-id --rpc-url "$RPC")" = "$CHAIN_ID" ] || die "$RPC is not chain $CHAIN_ID (Base Sepolia)"
[ "$(cast code "$REGISTRY" --rpc-url "$RPC")" != 0x ] || die "no contract at $REGISTRY on $RPC"
VERSION=$(cast call "$REGISTRY" 'getVersion()(string)' --rpc-url "$RPC" | tr -d '"') || die "$REGISTRY is not an identity registry"
[ "$VERSION" = 2.0.0 ] || die "registry version $VERSION, this script targets 2.0.0"

PASS=()
[ -z "$PASSFILE" ] || PASS=(--password-file "$PASSFILE")
OWNER=$(cast wallet address --keystore "$KEYSTORE" ${PASS[@]+"${PASS[@]}"})
[[ $OWNER == 0x* ]] || die "cannot read the keystore address"
CAIP=eip155:$CHAIN_ID:$REGISTRY

if [ -n "$AGENTS" ]; then
	NAMES=${AGENTS//,/$'\n'}
else
	NAMES=$(jq -r '(.erc8004.agents // {}) as $done | .agents[] | select((.kind // "realm") == "realm") | select($done[.name] | not) | .name' "$CONFIG")
fi
[ -n "$NAMES" ] || { echo "nothing to register: every realm agent already has an id"; exit 0; }
while IFS= read -r n; do
	jq -e --arg n "$n" '.agents[] | select(.name == $n and (.kind // "realm") == "realm")' "$CONFIG" >/dev/null || die "$n is not a realm agent in $CONFIG"
done <<<"$NAMES"

echo "registry  $CAIP (version $VERSION)"
echo "rpc       $RPC"
echo "owner     $OWNER  balance $(cast balance "$OWNER" --rpc-url "$RPC" --ether) ETH"
while IFS= read -r n; do
	echo "plan      register(string) $BASE/agents/$n/registration.json"
done <<<"$NAMES"
if [ "$CONFIRM" != 1 ]; then
	echo "dry run: pass --confirm to send these txs"
	exit 0
fi

TOPIC=$(cast keccak 'Registered(uint256,string,address)')

while IFS= read -r n <&3; do
	uri=$BASE/agents/$n/registration.json
	receipt=$(cast send "$REGISTRY" 'register(string)' "$uri" --keystore "$KEYSTORE" ${PASS[@]+"${PASS[@]}"} --rpc-url "$RPC" --json)
	tx=$(jq -r '.transactionHash' <<<"$receipt")
	[ "$(jq -r '.status' <<<"$receipt")" = 0x1 ] || die "register tx for $n failed: $tx"
	topic1=$(jq -r --arg a "$REGISTRY" --arg t "$TOPIC" \
		'[.logs[] | select((.address | ascii_downcase) == ($a | ascii_downcase) and .topics[0] == $t)][0].topics[1] // empty' <<<"$receipt")
	[ -n "$topic1" ] || die "tx $tx mined but has no Registered event: find $n's agentId on the registry"
	id=$(cast to-dec "$topic1")
	# The tx is mined: record the id before any further check can die.
	tmp=$(mktemp)
	jq --arg n "$n" --argjson id "$id" --arg reg "$CAIP" \
		'.erc8004.registry = $reg | .erc8004.agents[$n] = $id' "$CONFIG" >"$tmp" && cat "$tmp" >"$CONFIG" && rm -f "$tmp" ||
		{ rm -f "$tmp"; die "tx $tx mined but the config was not updated: record $n agentId=$id under erc8004.agents manually"; }
	echo "registered $n agentId=$id tx=$tx"
	echo "           https://8004scan.io/agents/base-sepolia/$id"
	[ "$(cast call "$REGISTRY" 'tokenURI(uint256)(string)' "$id" --rpc-url "$RPC" | tr -d '"')" = "$uri" ] ||
		die "tokenURI($id) differs from $uri (agentId recorded)"
done 3<<<"$NAMES"
echo "restart behalfd so /agents/<name>/registration.json lists the new registrations"
