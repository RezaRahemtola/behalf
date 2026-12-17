#!/bin/sh
# Writes behalfd's config and key files from the environment, then runs
# `behalfd serve` (or `behalfd <args>` when given args). Key files go to
# $RUN (a tmpfs in docker-compose.yml); state that must survive a restart
# (managed session keys, push subscriptions) goes to $DATA. Variables:
# bridge/README.md "Hosting".
set -eu
umask 077

RUN=${BEHALF_RUN_DIR:-/run/behalf}
DATA=${BEHALF_DATA_DIR:-/data}
CFG=$RUN/behalfd.json
mkdir -p "$RUN" "$DATA/sessions"
chmod 700 "$RUN" "$DATA" "$DATA/sessions"

die() { echo "entrypoint: $*" >&2 && exit 1; }
# secret NAME FILE: writes $NAME to FILE (0600); fails when unset.
secret() {
	eval "v=\${$1:-}"
	[ -n "$v" ] || die "$1 is required"
	rm -f "$2" && printf '%s\n' "$v" >"$2"
}

NS=${BEHALF_NAMESPACE:-g1z3es82a9ww66ahklr04gsam8x6j9stp0pzrxf4}
BASE_URL=${BEHALF_BASE_URL:-https://behalf.reza.dev}
RPC=${BEHALF_RPC:-https://rpc.onyx.testnets.gno.land:443}

secret BEHALF_OPERATOR_MNEMONIC "$RUN/operator.mnemonic"
secret BEHALF_RECEIPT_KEY "$RUN/receipt.key"

push=null
if [ -n "${BEHALF_VAPID_PUBLIC_KEY:-}${BEHALF_VAPID_PRIVATE_KEY:-}" ]; then
	[ -n "${BEHALF_VAPID_PUBLIC_KEY:-}" ] && [ -n "${BEHALF_VAPID_PRIVATE_KEY:-}" ] ||
		die "set both BEHALF_VAPID_PUBLIC_KEY and BEHALF_VAPID_PRIVATE_KEY, or neither"
	rm -f "$RUN/vapid.json"
	jq -n --arg pub "$BEHALF_VAPID_PUBLIC_KEY" --arg priv "$BEHALF_VAPID_PRIVATE_KEY" \
		'{publicKey: $pub, privateKey: $priv}' >"$RUN/vapid.json"
	push=$(jq -n --arg subject "${BEHALF_PUSH_SUBJECT:-$BASE_URL}" --arg store "$DATA/push-subscriptions.json" \
		--arg vapid "$RUN/vapid.json" '{vapidFile: $vapid, subject: $subject, storeFile: $store}')
fi

secretFile=
if [ -n "${BEHALF_OFFER_SECRET:-}" ]; then
	secret BEHALF_OFFER_SECRET "$RUN/offer.secret"
	secretFile=$RUN/offer.secret
fi

# Without an LLM the paid agent answers from the fake-llm service.
llmBase=${BEHALF_LLM_BASE_URL:-http://fake-llm:8091/v1}
llmModel=${BEHALF_LLM_MODEL:-fake}
apiKeyFile=
if [ -n "${BEHALF_LLM_API_KEY:-}" ]; then
	secret BEHALF_LLM_API_KEY "$RUN/llm.key"
	apiKeyFile=$RUN/llm.key
fi

# The managed app-agent is driven by the app, not by an outside caller: a
# per-start token is enough unless one is given.
if [ -z "${BEHALF_TOKEN_APP_AGENT:-}" ]; then
	BEHALF_TOKEN_APP_AGENT=$(head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n')
	export BEHALF_TOKEN_APP_AGENT
fi

owners=$(jq -n --arg s "${DEMO_OWNERS:-}" '$s | split(",") | map(gsub("\\s"; "")) | map(select(. != ""))')

rm -f "$CFG"
jq -n \
	--arg listen "${BEHALF_LISTEN:-0.0.0.0:8090}" --arg base "$BASE_URL" --arg rpc "$RPC" \
	--arg rpcPublic "${BEHALF_RPC_PUBLIC:-$RPC}" --arg chain "${BEHALF_CHAIN_ID:-onyx-1}" \
	--arg indexer "${BEHALF_INDEXER_WS:-wss://indexer.onyx.testnets.gno.land/graphql/query}" \
	--arg ns "$NS" --arg gnoweb "${BEHALF_GNOWEB:-https://onyx.testnets.gno.land}" \
	--arg gnotif "${BEHALF_GNOTIF_SERVER-https://gnotif.xyz/onyx}" --arg gnotifNet "${BEHALF_GNOTIF_NETWORK:-onyx}" \
	--argjson trustXFF "${BEHALF_TRUST_FORWARDED_FOR:-true}" --argjson push "$push" \
	--arg run "$RUN" --arg data "$DATA" \
	--arg facilitator "${BEHALF_FACILITATOR_URL:-http://facilitator:8402}" --arg secretFile "$secretFile" \
	--arg llmBase "$llmBase" --arg llmModel "$llmModel" --arg apiKeyFile "$apiKeyFile" \
	--argjson maxTokens "${BEHALF_LLM_MAX_TOKENS:-256}" \
	--argjson demo "${DEMO_ENABLED:-true}" --argjson owners "$owners" --arg payee "${DEMO_PAYEE:-}" \
	--argjson perHour "${DEMO_PER_HOUR:-4}" --arg keyTTL "${DEMO_KEY_TTL:-}" --argjson openBinding "${DEMO_OPEN_BINDING:-false}" \
	--argjson rpcRate "${BEHALF_RPC_RATE:-5}" --arg feedPoll "${BEHALF_FEED_POLL_INTERVAL:-5s}" \
	--arg gasFee "${BEHALF_GAS_FEE:-100000ugnot}" --argjson gasWanted "${BEHALF_GAS_WANTED:-50000000}" \
	--arg reclaimEvery "${BEHALF_RECLAIM_INTERVAL:-}" \
	'{
	listen: $listen, baseURL: $base, rpc: $rpc, chainId: $chain, indexerWS: $indexer,
	namespace: $ns, escrow: "gno.land/r/{ns}/behalf/v1", default: "names",
	gas: {fee: $gasFee, wanted: $gasWanted},
	pollInterval: "2s", rateLimit: {perSecond: 5, burst: 20}, maxOpenTasks: 32,
	rpcRateLimit: {perSecond: $rpcRate}, feed: {pollInterval: $feedPoll},
	cache: {taskTTL: "1h", maxTasks: 10000}, approvalsLookback: 50000,
	signers: {
		operator: {mnemonicFile: "\($run)/operator.mnemonic"},
		"app-agent": {sessionFile: "\($data)/sessions/app-agent.json", managed: true}
	},
	clients: [{name: "app-agent", label: "Behalf demo agent", tokenEnv: "BEHALF_TOKEN_APP_AGENT", signer: "app-agent"}],
	agents: [
		{name: "echo", realm: "gno.land/r/{ns}/agents/echo/v1", kind: "realm"},
		{name: "names", realm: "gno.land/r/{ns}/agents/names/v1", kind: "realm"},
		{name: "inference", realm: "gno.land/r/{ns}/agents/inference/v1", kind: "realm", paid: true},
		{name: "approvals", realm: "gno.land/r/{ns}/behalf/v1", kind: "approvals"}
	],
	sessions: {dir: "\($data)/sessions"},
	reclaim: ({signer: "operator"} + (if $reclaimEvery == "" then {} else {interval: $reclaimEvery} end)),
	web: ({
		gnoweb: $gnoweb,
		app: {enabled: true, rpcPublic: $rpcPublic},
		gnotif: {server: $gnotif, network: $gnotifNet},
		rateLimit: {perSecond: 2, burst: 10},
		trustForwardedFor: $trustXFF
	} + (if $push == null then {} else {push: $push} end)),
	demo: ({enabled: $demo, client: "app-agent", owners: $owners, perHour: $perHour, openBinding: $openBinding}
		+ (if $payee == "" then {} else {payee: $payee} end)
		+ (if $keyTTL == "" then {} else {keyTTL: $keyTTL} end)),
	inference: ({
		operator: "operator", facilitator: $facilitator, receiptKeyFile: "\($run)/receipt.key",
		llm: ({baseURL: $llmBase, model: $llmModel, maxTokens: $maxTokens}
			+ (if $apiKeyFile == "" then {} else {apiKeyFile: $apiKeyFile} end))
	} + (if $secretFile == "" then {} else {secretFile: $secretFile} end))
	}' >"$CFG"

unset BEHALF_OPERATOR_MNEMONIC BEHALF_RECEIPT_KEY BEHALF_VAPID_PRIVATE_KEY BEHALF_OFFER_SECRET BEHALF_LLM_API_KEY

[ $# -gt 0 ] || set -- serve -config "$CFG"
exec behalfd "$@"
