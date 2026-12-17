# behalfd

`behalfd` connects A2A agents and clients to the Behalf realms:

- `serve`: A2A JSON-RPC + HTTP+JSON for each realm agent (`/agents/<name>`) and
  for Behalf approval tasks, the approval page `/a/<grant>/<task>`, the notify
  page and the backup Web Push channel.
- `session create|list|revoke|size`: the session keys external agents sign with.
- `reclaim`: returns expired held payments to their grant vaults.
- the paid inference service at `/pay/<agent>/<task>` (x402 `auth-capture`)
  and `/mpp/<agent>/<task>` (MPP `gno` charge).
- `mpp-pay`: pays an MPP `gno` charge with a session key.
- `ap2-authorize`: sends `AuthorizeAP2` with a session key and a verifier
  attestation ([AP2 service](../clients/ap2/README.md)).
- `verify-card`, `vapid-keygen`, `receipt-keygen`.

Everything reads one JSON config file. Two examples (no secrets) load in the
unit tests: [`behalfd.local.example.json`](behalfd.local.example.json) for the
local stack and [`behalfd.example.json`](behalfd.example.json) for onyx.

## Config

Relative paths are resolved against the config file's directory. Unknown
fields are errors. `"{ns}"` in `escrow` and agent `realm` is replaced by
`namespace`.

| Field | Meaning |
|---|---|
| `listen`, `baseURL` | listen address; public URL (default `http://<listen>`), used in cards and approval links |
| `rpc`, `chainId` | node RPC and the chain id txs are signed for |
| `indexerWS` | tx-indexer GraphQL WebSocket (`…/graphql/query`). History queries go to the same path over HTTP(S). Empty: poll blocks over RPC |
| `namespace` | the deployer's `g1…` address the realms live under; defaults to the `<ns>` of `escrow` when that is a `g1…` address. `session create` needs it (it scopes AllowPaths) |
| `escrow` | r/behalf package path |
| `default` | agent also served at `/.well-known/agent-card.json` |
| `gas` | `{"fee": "100000ugnot", "wanted": 50000000}`: fee and gas of every bridge tx |
| `pollInterval`, `rateLimit`, `maxOpenTasks` | realm task polling (2s); per-client rate limit (5/s, burst 20); open tasks per client and agent (32) |
| `rpcRateLimit` | `{"perSecond": 5, "burst": 20}`: every node RPC request of the process goes through this token bucket; an HTTP 429 pauses them all for its `Retry-After` (else 2s, doubling up to `feed.maxBackoff`) |
| `feed` | the one chain event feed all subscriptions share: `pollInterval` (5s) paces polling while the indexer WebSocket is down (indexer GraphQL first, node blocks over RPC only when the indexer cannot be queried); `maxBackoff` (60s) caps the delay after failures and 429s |
| `cache` | `taskTTL` (1h): terminal tasks forgotten after this long unchanged; `maxTasks` (10000) per agent, least recently updated first (terminal ones first). A forgotten task is re-read from the chain when asked for; it just drops out of ListTasks. Its push configs go with it |
| `approvalsLookback` | blocks searched at start for approval tasks still pending (50000), so a restart does not lose them |
| `signers` | named keys: `{"sessionFile": …}` (written by `session create`), `{"mnemonicFile": …}` or `{"keybase": {"home", "name", "passwordFile"}}`; a mnemonic or keybase key with `"master": "g1…"` signs as that account's session; `{"sessionFile": …, "managed": true}` is a bridge agent's key that an owner gives through the web app (see [Bridge agents](#bridge-agents)) |
| `clients` | the only callers: `{"name", "signer", "tokenSHA256" or "tokenEnv", "label"}` (`label` names a managed client in the app). Each client's txs are signed by its signer; tasks belong to the client whose key is their on-chain client |
| `agents` | `{"name", "realm", "kind": "realm" or "approvals", "paid"}` |
| `sessions` | `session` CLI defaults: `master` (signer of the account sessions are created on), `dir` (key files, default `sessions`) |
| `reclaim` | `reclaim` CLI defaults: `signer` (pays the txs), `lookback` (100000 blocks), `max` (20 per run); `interval` (e.g. `"30m"`, at least `1m`, default off) has `behalfd serve` reclaim expired holds that often: the first run searches `lookback`, later ones only the new blocks plus holds still open; a failed run doubles the wait, up to 8 intervals |
| `erc8004` | ERC-8004 registration files: `registry` (CAIP-10 identity registry), `agents` (`{name: agentId}`, written by `scripts/erc8004-register.sh`), optional `agentsRealm` (default `<namespace>/agents/<v>`, `<v>` the escrow's path version) and `image` (registration-v1 image URL; 8004scan shows it, so set it to a public PNG/SVG). Only Base Sepolia (`eip155:84532`) is accepted. Files are cached for 60s. See [ERC-8004 registration](#erc-8004-registration) |
| `web` | approval/notify pages: `gnoweb` (base URL for Approve/Reject links), `gnotif` (`server`, `network`), `push` (backup Web Push: `vapidFile` from `vapid-keygen`, `subject`, `storeFile`, limits), `rateLimit`, `trustForwardedFor`, `app` (`enabled` serves the web app at `/app/` and `GET /api/config`; `rpcPublic` defaults to `rpc` and is handed to the visitor's wallet, so it must be reachable from browsers (behalfd warns at start if it is loopback/private while `baseURL` is public), `lookback` 100000, `maxStreams` 256, `maxStreamsPerIP` 4, which cap the `GET /api/events?address=` activity streams: server-sent events of that address's grants, ids `<height>:<txIndex>:<index>`, resumable with `Last-Event-ID`; `GET /api/approvals?approver=` lists the requests still pending for an approver). Build the app with `make web`; without it `/app/` says so |

Secrets never go in the config: bearer tokens are given as a sha256 digest or
read from an environment variable; keys live in files (mode 0600 for session
key files, which are refused otherwise).

## Bridge agents

A client whose signer is `{"sessionFile": "sessions/<client>.json", "managed": true}`
is a bridge agent: behalfd runs it, but an owner gives it its session key from
the web app, so the agent spends that owner's grants and the owner's fee
allowance. Until then its A2A calls answer "agent has no session yet: give it
one in the Behalf app".

1. `POST /api/sessions/prepare {agent, master, expiresAt | ttlSeconds}` draws a
   fresh key, writes it to `sessions/<client>.pending/<address>.json` (0600)
   and answers its address and public key (`any`), `allowPaths`
   (`vm/exec:gno.land/r/<namespace>`), `spendLimit` (10 holds, 2 approval
   requests and 20 other calls at `gas.fee`, +20 %, per started 24 hours of
   the key's life) and `expiresAt` (at most 24 hours: bridge agents are
   short-lived, so no owner holds one for long; the demo's `owners` may bind
   its client up to `demo.keyTTL`).
   The mnemonic never leaves the file. An optional `replaces: <address>`
   drops a key the same IP drew for the same master that is still unsigned
   (the app's redraw of a stale key), so redraws never fill the per-IP cap.
2. The owner signs `MsgCreateSession` for exactly those terms, in the same tx
   as `OpenGrant`.
3. `POST /api/sessions/commit {agent, address}` binds the agent once the
   chain shows that session of the master, unexpired, with those terms (409
   `not_on_chain` before). The key file becomes `sessions/<client>.json`,
   which binds the agent again after a restart.

An agent is bound to one owner at a time: while that owner's session for it
is live, prepare and commit answer 409 `bound` for everyone, the owner
included. Once the owner revokes the session (or it expires), anyone may
bind it.

Prepare proves nothing about `master` and keeps no per-master state: the
proof is master's own create_session tx, checked on chain at commit. Both
POSTs are same-origin JSON only and rate limited per IP; prepare has its own
stricter bucket. Waiting keys are capped at 16 per agent and 4 per IP per
agent; over a cap, prepare answers 429 `busy`. A waiting key is never dropped
to make room:

- A key whose session is live on chain is bound at the next prepare, oldest
  first, even if the app never committed it. That includes a leftover from
  a race: an owner who signed while someone else's binding was live gets the
  agent once that binding ends.
- Once a key binds, the same master's other signed waiting keys for that
  agent are dropped, so nobody queues spare signed keys.
- An unsigned key is dropped after 30 minutes.

Many IPs can still fill an agent's 16 slots for a while, which delays new
bindings but cannot take or rebind an agent.

The operator frees an agent with `behalfd session unbind -config <file>
-name <client> -yes` (without `-yes` it lists what it would delete), then
restarts behalfd. The owner's session stays on chain until they revoke it.

Deploy checklist: behind a reverse proxy set `web.trustForwardedFor` so the
per-IP limits see client IPs (and only then: the header is trusted as is),
and keep `sessions/` on persistent storage with mode 0700.

### Demo agent

`"demo": {"enabled": true, "client": "<managed client>", "owners": ["g1…"],
"payee": "<g1… or realm>", "injectionPayee": "g1…", "perHour": 8, "keyTTL": "336h", "openBinding": false}` (off by
default; needs `inference` and `web.app`) lets the app's Demo page drive that
bridge agent:

- `POST /api/demo/hire {grant, prompt}`: the agent submits the prompt to the
  paid inference agent, `Authorize(grant, inference realm, price, task,
  now + holdWindow, sha256(prompt))`, and the inference service serves the
  task against that hold: answer, signed receipt, capture. An Authorize that
  places no hold answers its reason and cancels the task; a price above the
  grant's approval threshold (`needs_approval`) is withdrawn
  (`CancelTask`) rather than left pending.
- `POST /api/demo/pay {grant, payee, amount, paymentId?}`: a bare `Authorize`
  answering `ok:<hold>`, `needs_approval:<task>` or the refusal; retrying an
  approved payment takes the same `paymentId`. The payee must be `payee` (the
  dataset seller) or `injectionPayee` (the prompt injection's target,
  default `g1u7y667z64x2h7vc6fmpcprgey4ck233jaww9zq`): the endpoint cannot be
  used to pay anyone else.
- `GET /api/demo?owner=g1…`: the agent's client name, its key from that
  owner, the `owners`' keys (`hosted`), `open`, payee and injection payee
  (also in `/api/config.demo`, which takes the same `owner`).

The demo client holds one key per owner at once
(`sessions/<client>.owners/<owner>.json`; a single `sessions/<client>.json`
moves there at start). Only `owners` may give it a key unless `openBinding`
is set, which lets any owner bind it with a normal 24h key and their own fees
and run the demo on their own grant; `keyTTL` stays the `owners`'. The app's
Demo page runs on the connected owner's grant to the agent when there is one,
else on an `owners` grant (the hosted demo, no wallet needed).

Both example configs carry the bridge agent `app-agent` (a managed signer
and client) and a `demo` section that is off. To turn it on, set `enabled`,
list the grant owners it may act for in `owners`, and replace `payee`'s
placeholder with the dataset seller's address: on the local stack, dev-seed's
`payee` (`gnokey list -home .cache/dev-keys`; `scripts/demo.sh up` fills it
in). On a public bridge keep `perHour` small: anyone who reaches the app can
spend those actions.

The agent acts only on grants whose owner is in `owners` (empty: none; with
`openBinding` any owner it holds a key from) and whose agent is its key from
that owner, and spends only by its own
`Authorize`, so the grant's on-chain rules (payees, limits, approval
threshold) bound every spend. Anyone who reaches the app can trigger it on
such a grant, which is the demo's point; the agent takes `perHour` actions
an hour per owner over all their grants (default 8), one at a time per grant, and each IP
has its own bucket. Every action spends its session key's fees and storage,
so behalfd refuses a `perHour` above what a managed session's spend limit
pays for (10 actions a day of the key's life); that limit stays the hard
stop, a lifetime cap on chain. Holds placed by `pay`
to a payee nobody captures go back to the grant at their deadline
(`behalfd reclaim`, or `reclaim.interval`). The hold window is the inference service's
(`inference.holdWindow`, default 1h). `keyTTL` (default 24h) lets `owners`
bind the agent for longer, so a hosted demo outlives a day without a rebind;
the app then offers them an end date for its grant.

The app's GET `/api` reads have their own per-IP bucket, `web.app.readLimit`
(default 20/s, burst 60), apart from `web.rateLimit`, which keeps guarding the
approval pages and every POST.

`GET /api/agents` is the app's directory: each realm agent's card (name,
description, skills), price (the realm's `price`), pay URLs, ERC-8004
registration path, gnoweb links and r/agents `Stats`, cached 3 s.

## Session keys

One session key per external agent: a fresh secp256k1 key, registered on the
master account with `AllowPaths = ["vm/exec:gno.land/r/<ns>"]` (one entry covers
every Behalf realm), an expiry and a lifetime `SpendLimit`.

```sh
behalfd session size -authorizes 20 -approvals 5 -calls 20     # just the number
behalfd session create -config behalfd.json -name demo-agent -authorizes 20 -approvals 5 -ttl 168h
behalfd session create -config behalfd.json -name x402-payer -authorize-gas-fee 60000 -authorizes 10 -approvals 2 -calls 0
behalfd session list   -config behalfd.json
behalfd session revoke -config behalfd.json -name demo-agent   # or -address g1…
```

- `create` writes the key to `<sessions.dir>/<name>.pending/<address>.json`
  (0600) before sending the tx, renames it to `<sessions.dir>/<name>.json`
  (never overwritten) once the session is on chain with the expected terms, prints the address, limit, expiry and the `signers` entry to
  add, and never prints the key.
- **SpendLimit sizing.** Storage deposits count against SpendUsed and are never
  re-credited, so the limit is
  `(authorizes × (0.14 GNOT + auth fee) + ap2-authorizes × (0.15 GNOT + auth fee) + approvals × (0.15 GNOT + auth fee) + calls × (call-bytes × 100 ugnot + fee)) × (1 + margin)`,
  with the fee from `gas.fee` (spec §5.4, §6c). The storage figures are
  measured on the local stack, rounded up (an Authorize with a 64-character ref locked ~81k ugnot on
  a fresh grant, ~34k once its activity log is full; an approval request ~92k; a 256-byte payee adds
  ~42k). The auth fee is `gas.fee`, or
  `-authorize-gas-fee` when another client signs the Authorize: for an x402
  payer that is the TypeScript client's fee, `2 × gasWanted × gas price`
  (`60000` for `gasWanted` 30M at 1ugnot/1000gas, gnodev and onyx-1).
  Defaults: 2000 bytes per other call, 20 % margin. `-spend-limit <ugnot>`
  overrides it. Each approval request is followed by an Authorize once
  approved, so count it in `-authorizes` too. The fee follows the chain's gas
  price: if the price may rise over the session's life, raise
  `-authorize-gas-fee` (or the margin) to match.
- **At most 16 sessions per account, expired ones included.** `create` reads the
  account's sessions on chain first and refuses the 17th with the list of
  `behalfd session revoke -address …` commands to run, expired sessions first.
  A race with another creator gets the same message from the chain's refusal.
- Revoke a client's session when its grant closes.

## Reclaim

`Reclaim(holdID)` is open to anyone once a hold's deadline has passed; the
amount goes back to the grant (no longer held, spendable again). The sweeper is
optional: holds stay reclaimable until someone does it.

```sh
behalfd reclaim -config behalfd.json -dry-run          # what would be reclaimed
behalfd reclaim -config behalfd.json [-max 20] [-lookback 100000 | -from <height>]
```

It reads `HoldAuthorized`/`HoldCaptured`/`HoldVoided`/`HoldReclaimed` events of
the lookback window from the indexer, keeps holds with no closing event,
checks each with `HoldInfo` (state `held`, deadline at or before the latest
block time) and sends at most `-max` `Reclaim` txs. Exit status 1 if any
failed. Run it from cron if you want a sweeper; holds older than the lookback
are not seen.

## Paid inference service

With an `inference` section, `serve` also runs the paid inference service for
one paid realm agent (spec §5.3.6): an HTTP endpoint behind x402
`auth-capture` (the gnolang/x402 fork, `server/authcapture`), settling through
the fork's facilitator with r/behalf as the escrow realm.

```json
"inference": {
  "agent": "inference",
  "operator": "operator",
  "facilitator": "http://127.0.0.1:8402",
  "receiptKeyFile": "keys/receipt.key",
  "secretFile": "secrets/x402-offer.secret",
  "holdWindow": "1h",
  "llm": {"baseURL": "https://api.openai.com/v1", "model": "gpt-4o-mini",
          "apiKeyEnv": "OPENAI_API_KEY", "maxTokens": 256, "timeout": "2m"}
}
```

| Field | |
|---|---|
| `agent` | a configured `paid` realm agent (default `inference`) |
| `operator` | signer of the realm's operator (the deployer, or the key `SetOperator` named): it signs `MarkPaid`, `Complete`, `Fail` |
| `facilitator` | the fork's `gnofacilitator`, started with `-escrow-realm <escrow> -approval-url <origin of baseURL>` (scheme, host and port only) |
| `receiptKeyFile` | ed25519 key signing every answer: `behalfd receipt-keygen -out keys/receipt.key` (0600, prints the public key). The public key is published on the agent's card, in the x402 extension's `params` (`receiptKey`, `receiptAlg`, `receiptDomain`) |
| `secretFile` | optional offer HMAC key (≥ 32 bytes, 0600), also keying MPP challenge ids; unset, offers and challenges do not survive a restart |
| `holdWindow` | capture deadline after the offer (default 1h); at least 2 × (60 s `MarkPaid` margin + `llm.timeout`) |
| `llm` | any OpenAI-compatible `/chat/completions`; the key from `apiKeyEnv` or `apiKeyFile` (0600), never in the config |

The paid agent's INPUT_REQUIRED status carries a2a-x402 `payment-required`
metadata whose `resource` is `<baseURL>/pay/<agent>/<task>`. Paying a task:

1. `POST /pay/<agent>/<task>` answers 402 with the offer: the realm's price to
   the realm, `paymentId` = the task id, a capture deadline bound to it by the
   seller's MAC (`extra.offerMac`), `ref` = sha256 hex of the task's input. A task not waiting for payment, or whose
   input this bridge does not hold (submitted elsewhere, or before a restart),
   is refused before any payment (409).
2. The client signs r/behalf `Authorize` for the offer (the fork's TypeScript
   client `@gnolang/x402/auth-capture/client`, secp256k1 session key, escrow
   allowlist = r/behalf) and posts it again. The facilitator places the hold.
3. The operator links it (`MarkPaid(task, hold)`), the LLM answers the task's
   A2A input, the answer is signed (ed25519 over the domain, chain id,
   realm, task, hold and sha256 of the answer) and `Complete(task, receipt, uri)` stores the receipt
   as the artifact's hash, captures the hold and forwards it to the operator.
   The answer is the artifact (`data:text/plain;charset=utf-8,<percent-encoded>`, or
   `GET /pay/<agent>/<task>/result` when over the realm's 512 bytes). The 200
   body is `{task, output, receipt, hold, payer, authorizeTx, captureTx}`; the A2A task
   completes through the usual events, with `metadata.gno.receipt` on its
   artifact.
4. An LLM failure calls `Fail`: the realm voids the hold and the grant has its
   budget back (502). A payment above the grant's `approve_above` is refused
   with `invalid_auth_capture_gno_approval_required` and
   `extra.approvalUrl` = `<baseURL>/a/<grant>/<task>`; once approved, the same
   offer paid again is served.

### MPP `gno` charge

The same task can be paid through MPP (Machine Payments Protocol, mpp-go
v0.11.0) at `<baseURL>/mpp/<agent>/<task>`; the payment-required metadata
names it as `mpp.payment.required` beside the x402 offer. The agent card
advertises it as an extension (`…/specs/mpp/draft-gno-charge-00.md`, params
`method`, `intent`, `spec`, `endpoint`) and the ERC-8004 file as an `MPP`
service; `x402Support` there is true only for agents the bridge takes x402
payments for. Method spec:
[`specs/mpp/draft-gno-charge-00.md`](../specs/mpp/draft-gno-charge-00.md). The challenge
(`WWW-Authenticate: Payment method="gno" intent="charge"`) carries the same
terms as the x402 offer (`amount` ugnot, `currency` `ugnot`, `recipient` the
realm, `methodDetails` = chain, escrow, `paymentId` = task, `captureDeadline`,
`ref` = input hash); the credential is the signed, unbroadcast `Authorize`. The
service settles it through the same facilitator (same checks: realm, function,
every argument, empty `Send`, `MaxDeposit` cap, one signature, simulation),
then runs the same `MarkPaid` → LLM → `Complete`/`Fail` path. The 200 carries
`Payment-Receipt` (`reference` = hold id, `authorizeTx`, `captureTx`).
Approval-required answers `payment-action-required` with `details.approvalUrl`;
a replayed credential is refused (409 once served; `invalid-challenge` from the
facilitator otherwise).

```sh
behalfd mpp-pay -key sessions/demo-agent.json -grant 7 -escrow gno.land/r/<ns>/behalf/v0 \
  -max-amount 100000 -payee gno.land/r/<ns>/agents/inference/v0 http://127.0.0.1:8090/mpp/inference/<task>
```

It refuses a challenge for another chain or escrow, above `-max-amount`
(required) or, with `-payee`, to another recipient; it signs once and never
re-signs a refused challenge. Charge only: no MPP
session intent (future work: a voucher realm). Limits are listed in the
draft's §11.

### Holds placed outside x402

A client that placed the hold with its own `Authorize` (a gnomcp session, no
x402) asks for it with `POST /pay/<agent>/<task>?hold=<root>/<task>`, body
`{"input": "..."}` when the task was not submitted through this bridge. The
inference realm stores each task's input hash (lowercase hex sha256) at
`SubmitTask` and `MarkPaid` refuses (`ref_mismatch`) a hold whose `ref` is
not it. Before any tx the service checks the same: it refuses (403) an input
whose hash is not the task's, or a hold whose ref is not it, and (409) a hold
that is not held, not to the realm, not for this task, under the price or too
close to its deadline. On the x402 path the offer's `ref` is the task's input
hash. Anyone may pay a task with its correct input: they pay for it, and the
owner's own hold then stays held until its deadline, reclaimable.

A grant bound to an AP2 mandate refuses `Authorize` (`ap2_required`): its
holds are placed with `AuthorizeAP2`, e.g. `behalfd ap2-authorize` or
`clients/ap2` `pay` ([AP2 service](../clients/ap2/README.md)), then asked for
the same way with `?hold=`.

**Crash.** If behalfd dies between the hold and `Complete`, the hold stays
`held` (the task `WORKING`) until its deadline; then `behalfd reclaim` (or
anyone) returns it to the grant. With an `inference` section, `behalfd
reclaim` then has the operator `Fail` each task it stranded that way: a
`WORKING` task whose linked hold (the realm's `TaskHold`) it just reclaimed. Two holds for one task (two grants paying at
once) leave the second unlinked, likewise reclaimable after its deadline.

## ERC-8004 registration

With an `erc8004` section behalfd serves, for every `realm` agent,
`GET /agents/<name>/registration.json` (ERC-8004 `registration-v1`) and
`GET /.well-known/agent-registration.json` (the `registrations` of all agents).
The file is r/agents' `<realm>/registration.json` render (name, description with
`repo@sha`, the realm-path service) plus two services the bridge adds: `A2A`
(the card at `<baseURL>/agents/<name>/.well-known/agent-card.json`) and `gno`
(`gno:<chainId>:<realm g1 address>`), and `registrations` from config
(`{agentId, agentRegistry: "eip155:84532:<registry>"}`, empty until registered).
`make e2e` diffs the served file against the realm render.

Register the demo agents on Base Sepolia's Identity Registry
(`0x8004A818BFB912233c491871b3d84c89A494BD9e`; Reputation Registry
`0x8004B663056A597Dffe9eCcC1965A193B7388713`). You provide:

- the public HTTPS bridge origin as `baseURL`: the agentURI is
  `<baseURL>/agents/<name>/registration.json` and 8004scan crawls it, so
  register after the bridge is reachable;
- an encrypted keystore (`cast wallet new ~/.foundry/keystores behalf-8004`);
  the key never goes in the config or the shell history;
- Base Sepolia ETH on that address from a faucet (3 registrations are about
  165k gas each, well under 0.001 ETH).

```sh
# list the txs; sends nothing
scripts/erc8004-register.sh --config behalfd.json --keystore ~/.foundry/keystores/behalf-8004
# send them
scripts/erc8004-register.sh --config behalfd.json --keystore ~/.foundry/keystores/behalf-8004 --confirm
```

cast prompts for the keystore password, twice per run: once to read the owner
address for the plan, once per tx. `--password-file <f>` (mode 600; the script
warns otherwise) skips the prompts. `--agents echo,names` restricts the set
(default: every realm agent without an id); `--allow-http` accepts a non-https
`baseURL` and only works together with a non-default `--rpc` (local forks). The
script refuses a registry whose `getVersion()` is not `2.0.0`. If the config
write fails after a tx mined, it dies naming the agentId to record by hand.

Each `register(string)` tx's `Registered` event gives the agent id; the script
checks `tokenURI(id)` and writes the id and registry under `erc8004` in the
config (agents with an id are skipped, so a rerun is safe). Restart behalfd so
the served files carry the `registrations` entry 8004scan validates against the
on-chain id. Agents show up at
`https://8004scan.io/agents/base-sepolia/<agentId>` (also on
`testnet.8004scan.io`). `--rpc` selects another endpoint, e.g. a local anvil
fork: `make erc8004-fork-test` runs the whole flow against
`anvil --fork-url https://sepolia.base.org` (needs foundry and network; not
part of CI, which has neither). The realm agents' `repo@sha` names the commit
their realms were deployed from.

## Running locally

```sh
make dev          # gnodev only, for the realms (gnoweb on 127.0.0.1:8888)
make e2e-up       # gnodev + tx-indexer + x402 facilitator + dev seed, in the background
make e2e          # fresh stack, bridge e2e tests, teardown
make bridge       # .cache/bin/behalfd
make facilitator  # .cache/bin/gnofacilitator, the fork version bridge/go.mod pins
make demo-e2e     # stack + behalfd + the stock ADK, a2a-python and x402 clients
make web-e2e      # stack + behalfd + the web app clicked through with the real Adena (headed; make adena fetches it)
```

`behalfd serve` on the running stack with your own session key:

```sh
cp bridge/behalfd.local.example.json bridge/behalfd.json
cd bridge
../.cache/bin/behalfd session create -config behalfd.json -name demo-agent
export BEHALF_TOKEN=$(openssl rand -hex 24)
../.cache/bin/behalfd serve -config behalfd.json
```

The local example signs session creation and reclaims with gnodev's `test1`
(`.cache/dev-keys/test1.mnemonic`, written by the dev seed). A grant must name
the session key as its agent before that key can `Authorize` on it. Its
`inference` section expects `behalfd receipt-keygen -out keys/receipt.key` and
an LLM on `127.0.0.1:8091` (`scripts/fake-llm.py` answers deterministically).

The e2e stack's facilitator listens on `127.0.0.1:8402` and sends approvers to
`http://127.0.0.1:8090`. `scripts/demo.sh adk` pays the inference task with
the TypeScript client (`clients/x402-pay`, node ≥ 22; `npm ci` there installs
the fork's client from GitHub and builds it), as an `x402-payer` session made
by `behalfd session create -authorize-gas-fee 60000`.

## Running against onyx

| | |
|---|---|
| chain id | `onyx-1` |
| RPC | `https://rpc.onyx.testnets.gno.land:443` |
| indexer | `wss://indexer.onyx.testnets.gno.land/graphql/query` |
| gnoweb | `https://onyx.testnets.gno.land` |
| gnotif | `https://gnotif.xyz/onyx` (registry `gno.land/r/nym-gfanton001/gnotif/v1`) |

Deploy (contracts are immutable once deployed: review first). The live
deployment is `v1` under `g1z3es82a9ww66ahklr04gsam8x6j9stp0pzrxf4`:

1. **Packages.** [`scripts/deploy.sh`](../scripts/deploy.sh) stages the
   production files with the sources' namespace (gnodev's test1) replaced by
   the deployer's and every package path at `VERSION`, then submits
   `p/<ns>/a2a/v1`, `p/<ns>/policy/v1`, `r/<ns>/agents/v1`,
   `r/<ns>/behalf/v1`, `r/<ns>/agents/{echo,names,inference}/v1` in
   dependency order, each simulated and with a `-max-deposit`, waiting for
   gpao to enable each before the next. Keep the deployer funded: the
   enable-time storage deposit is charged to it.
   ```sh
   VERSION=v1 scripts/deploy.sh --network onyx --dry-run
   VERSION=v1 REPO_SHA=$(git rev-parse HEAD) scripts/deploy.sh --network onyx
   ```
2. The agent realms register in `r/agents` from their `init`.
3. **EnableNotifications** (the script's `call:notifications`, signed by the
   deployer key) declares the gnotif triggers for `ApprovalRequested` (owner
   and approver); a repeat call is a no-op. Check them at
   `https://gnotif.xyz/onyx/v1/triggers?target=gno.land/r/$NS/behalf/v1`.
4. **Bridge.** Start from `behalfd.example.json`: set `namespace` (the
   placeholder fails validation until replaced; gnodev's test1 address is
   refused on any chain but `dev`), `baseURL`
   (the public HTTPS origin; gnotif links are `<baseURL>/a/…`), the keybase
   signers, the push `subject`; `behalfd vapid-keygen -out secrets/vapid.json`;
   `behalfd session create` per external agent; a token per client in its
   `tokenEnv`. Put it behind a TLS proxy (`trustForwardedFor: true` only then).
5. Optionally run `behalfd reclaim` from cron with a funded sweeper key.

## Hosting

[`docker-compose.yml`](../docker-compose.yml) runs the bridge (onyx unless the
chain variables below say otherwise) from the
root [`Dockerfile`](../Dockerfile): `behalfd` (web app embedded, the only
public service, port 8090), `facilitator` (the pinned `gnofacilitator`,
internal) and `fake-llm` (`scripts/fake-llm.py`, internal: the inference
agent's LLM when none is set). Images run as uid 10001. At start
[`deploy/entrypoint.sh`](../deploy/entrypoint.sh) writes `behalfd.json` and
the key files from the environment into a tmpfs (`/run/behalf`), then runs
`behalfd serve`; no key is in the image or the repo.

| Variable | |
|---|---|
| `BEHALF_OPERATOR_MNEMONIC` | **required**: the inference operator's mnemonic (the key `SetOperator` named; a plain account with GNOT for its `MarkPaid`/`Complete`/`Fail`) |
| `BEHALF_RECEIPT_KEY` | **required**: base64 ed25519 seed, the content of `behalfd receipt-keygen -out receipt.key`. Keep it: receipts are checked against its public key |
| `BEHALF_TOKEN_APP_AGENT` | the managed app-agent's bearer token (≥ 16 chars); default: a random one per start |
| `DEMO_ENABLED`, `DEMO_OWNERS`, `DEMO_PAYEE`, `DEMO_PER_HOUR`, `DEMO_KEY_TTL`, `DEMO_OPEN_BINDING` | demo agent: on by default; owners comma-separated `g1…` (their grants are the hosted demo); the dataset seller; actions an hour per owner (default 4, at most 10); longest key the owners may bind it to (Go duration, default `24h`); `true` lets any owner bind it and run the demo on their own grant (default `false`) |
| `BEHALF_CHAIN_ID`, `BEHALF_RPC_PUBLIC`, `BEHALF_INDEXER_WS`, `BEHALF_GNOWEB`, `BEHALF_GNOTIF_SERVER`, `BEHALF_GNOTIF_NETWORK` | the chain, onyx by default: chain id (also the facilitator's), the RPC browsers' wallets use (default `BEHALF_RPC`), tx-indexer GraphQL WS, gnoweb, gnotif server (set but empty disables gnotif) and its network label |
| `BEHALF_GAS_FEE`, `BEHALF_GAS_WANTED` | every bridge tx's fee and gas (default `100000ugnot`, `50000000`) |
| `BEHALF_RECLAIM_INTERVAL` | `reclaim.interval`, default `30m` (set but empty: off): the operator reclaims expired holds |
| `BEHALF_LLM_BASE_URL`, `BEHALF_LLM_MODEL`, `BEHALF_LLM_API_KEY` | OpenAI-compatible LLM; unset: `fake-llm` answers `answer: <prompt>` |
| `BEHALF_VAPID_PUBLIC_KEY`, `BEHALF_VAPID_PRIVATE_KEY`, `BEHALF_PUSH_SUBJECT` | backup Web Push, the two fields of `behalfd vapid-keygen`'s file; both unset disables it. Subject: `mailto:` or `https:`, default `BEHALF_BASE_URL` |
| `BEHALF_OFFER_SECRET` | offer HMAC key (≥ 32 bytes); unset, a new one each start (open offers die on restart) |
| `BEHALF_BASE_URL`, `BEHALF_NAMESPACE`, `BEHALF_RPC` | default `https://behalf.reza.dev`, the onyx deployer `g1z3es82a9ww66ahklr04gsam8x6j9stp0pzrxf4`, the onyx RPC; the facilitator's `-escrow-realm` and `-approval-url` follow them |
| `BEHALF_RPC_RATE`, `BEHALF_FEED_POLL_INTERVAL` | node RPC requests per second over the whole process (`rpcRateLimit.perSecond`, default 5) and the event feed's poll interval while the indexer stream is down (`feed.pollInterval`, default `5s`) |
| `BEHALF_TRUST_FORWARDED_FOR` | default `true`: behalfd must sit behind exactly one proxy that appends `X-Forwarded-For` (Traefik). Set `false` with a CDN in front, or per-IP limits see the CDN |

Keys and secrets for the env: `docker run --rm --entrypoint sh <behalfd image> -c
'behalfd receipt-keygen -out /tmp/k >&2 && cat /tmp/k'` (same for `vapid-keygen`).

The volume `behalf-data` (`/data`) holds `sessions/` (0700: the managed
app-agent's session keys, one per owner who bound it in the app) and
`push-subscriptions.json`. Lose it and the app-agent is unbound (the owners'
sessions stay on chain until revoked). Keys are per chain: behalfd refuses to
start on a key file of another chain id, so a switch of chain needs a fresh
volume.

Dokploy:

1. Create a Compose service from this GitHub repo, compose path
   `./docker-compose.yml`.
2. Environment tab: the variables above (at least the two required ones).
3. Domains tab: service `behalfd`, port `8090`, host `behalf.reza.dev`, HTTPS
   with Let's Encrypt. Dokploy adds the Traefik labels and `dokploy-network`;
   the compose file has none.
4. Deploy. Health: `GET /api/config`. Other subcommands run in the container
   against the generated config, e.g. `behalfd reclaim -config
   /run/behalf/behalfd.json -dry-run` (signed by the operator).

## Trust & failure modes

- **The bridge holds each external agent's session key.** It signs only
  `SubmitTask`/`CancelTask` on the configured realms, for the client whose
  bearer token was presented. A compromised bridge host is a compromised agent
  key, bounded by the grant's rules and the session's `SpendLimit` and expiry.
  Plain (non-session) keys for clients are refused off chain `dev`/`tck`.
- **The paid service holds the realm operator's key** and an ed25519 receipt
  key. Every paid request gets an LLM call only after its hold is linked.
  The prompt is the A2A input this bridge recorded, not the paying request's.
- **One signer process per key.** Do not also use a session key from `gnokey`,
  gnomcp or a second bridge: concurrent txs race on the account sequence.
- **`sessions.master` must be the grant owner's account**: sessions are
  registered on it, and approval cancels are accepted only from that grant
  agent's session key.
- **Startup needs the RPC** (agent cards are read from chain). Config files with
  secrets (session, mnemonic, password files) must be mode 0600.
- **A fatal error exits the process.** Run behalfd under a restart policy
  (systemd `Restart=on-failure`, Docker `restart: unless-stopped`).
- **Indexer or gnotif down.** All event subscriptions share one feed: while
  the indexer WebSocket is down it polls the indexer's GraphQL every
  `feed.pollInterval`, falling back to node blocks over RPC (batched, within
  `rpcRateLimit`) only when the indexer cannot be queried; failures and 429s
  back off up to `feed.maxBackoff`. The approvals event feed resubscribes with
  capped backoff and re-imports the pending window; with `indexerWS` unset it
  polls blocks over RPC (slow for a large `approvalsLookback`; a warning is
  logged at start). Realm agent tasks follow their `TaskUpdated` events, and
  open tasks the bridge started are also polled, so they keep updating while
  the feed is down. gnotif is the
  primary push channel; if it is down, only the bridge's backup Web Push (when
  configured) notifies, and approvals still work from the approve page.

## Honest limits

- **State is in memory.** The task cache, push configs and SSE subscribers live
  in the process. A restart re-imports pending approval tasks (lookback window
  only) and re-reads any task asked for by id, but ListTasks forgets other
  tasks and A2A message history kept by the bridge, and push configs must be
  registered again. Backup Web Push subscriptions persist in `storeFile`.
- **Cache bounds.** Forgotten tasks reappear when read by id; a client counting
  tasks through ListTasks may see fewer than exist on chain.
- **Task events only from the feed's start.** `TaskUpdated` events are followed
  from behalfd's start, not replayed; open tasks the bridge started are also
  polled (`pollInterval`) for at most 24 h after first seen.
- **Sessions.** Expiry and the 16-per-account limit are the chain's; `list`
  shows chain state, not what clients still hold. SpendLimit is a lifetime cap
  sized from estimates: a session that runs out fails its txs until replaced.
  The sizing constants come from measured storage at 100 ugnot/byte and drift
  with the realm's storage per call.
- **Reclaim** sees only holds whose `HoldAuthorized` is inside the lookback
  window, and relies on the indexer (without one it scans blocks over RPC, which
  is slow for long windows). Reclaim txs cost the sweeper gas; the realm pays
  nothing back for them.
- **Time.** Deadlines and expiries are checked against the latest block time;
  a node without empty blocks can lag wall time.
- **A2A conformance** is as stated in [TCK-REPORT.md](TCK-REPORT.md).
