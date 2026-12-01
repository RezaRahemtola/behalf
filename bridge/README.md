# behalfd

`behalfd` connects A2A agents and clients to the Behalf realms:

- `serve`: A2A JSON-RPC + HTTP+JSON for each realm agent (`/agents/<name>`) and
  for Behalf approval tasks, the approval page `/a/<grant>/<task>`, the notify
  page and the backup Web Push channel.
- `session create|list|revoke|size`: the session keys external agents sign with.
- `reclaim`: returns expired held payments to their grant vaults.
- `verify-card`, `vapid-keygen`.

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
| `cache` | `taskTTL` (1h): terminal tasks forgotten after this long unchanged; `maxTasks` (10000) per agent, least recently updated first (terminal ones first). A forgotten task is re-read from the chain when asked for; it just drops out of ListTasks. Its push configs go with it |
| `approvalsLookback` | blocks searched at start for approval tasks still pending (50000), so a restart does not lose them |
| `signers` | named keys: `{"sessionFile": …}` (written by `session create`), `{"mnemonicFile": …}` or `{"keybase": {"home", "name", "passwordFile"}}`; a mnemonic or keybase key with `"master": "g1…"` signs as that account's session |
| `clients` | the only callers: `{"name", "signer", "tokenSHA256" or "tokenEnv"}`. Each client's txs are signed by its signer; tasks belong to the client whose key is their on-chain client |
| `agents` | `{"name", "realm", "kind": "realm" or "approvals", "paid"}` |
| `sessions` | `session` CLI defaults: `master` (signer of the account sessions are created on), `dir` (key files, default `sessions`) |
| `reclaim` | `reclaim` CLI defaults: `signer` (pays the txs), `lookback` (100000 blocks), `max` (20 per run) |
| `web` | approval/notify pages: `gnoweb` (base URL for Approve/Reject links), `gnotif` (`server`, `network`), `push` (backup Web Push: `vapidFile` from `vapid-keygen`, `subject`, `storeFile`, limits), `rateLimit`, `trustForwardedFor` |

Secrets never go in the config: bearer tokens are given as a sha256 digest or
read from an environment variable; keys live in files (mode 0600 for session
key files, which are refused otherwise).

## Session keys

One session key per external agent: a fresh secp256k1 key, registered on the
master account with `AllowPaths = ["vm/exec:gno.land/r/<ns>"]` (one entry covers
every Behalf realm), an expiry and a lifetime `SpendLimit`.

```sh
behalfd session size -authorizes 20 -approvals 5 -calls 20     # just the number
behalfd session create -config behalfd.json -name demo-agent -authorizes 20 -approvals 5 -ttl 168h
behalfd session list   -config behalfd.json
behalfd session revoke -config behalfd.json -name demo-agent   # or -address g1…
```

- `create` writes `<sessions.dir>/<name>.json` (0600, never overwritten) before
  sending the tx, prints the address, limit, expiry and the `signers` entry to
  add, and never prints the key.
- **SpendLimit sizing.** Storage deposits count against SpendUsed and are never
  re-credited, so the limit is
  `(authorizes × (0.35 GNOT + fee) + approvals × (0.33 GNOT + fee) + calls × (call-bytes × 100 ugnot + fee)) × (1 + margin)`,
  with the fee from `gas.fee` (spec §5.4, §6c). Defaults: 2000 bytes per other
  call, 20 % margin. `-spend-limit <ugnot>` overrides it.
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

## Running locally

```sh
make dev          # gnodev only, for the realms (gnoweb on 127.0.0.1:8888)
make e2e-up       # gnodev + tx-indexer + dev seed, in the background
make e2e          # fresh stack, bridge e2e tests, teardown
make bridge       # .cache/bin/behalfd
make demo-e2e     # stack + behalfd + the stock ADK and a2a-python clients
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
the session key as its agent before that key can `Authorize` on it.

## Running against onyx

| | |
|---|---|
| chain id | `onyx-1` |
| RPC | `https://rpc.onyx.testnets.gno.land:443` |
| indexer | `wss://indexer.onyx.testnets.gno.land/graphql/query` |
| gnoweb | `https://onyx.testnets.gno.land` |
| gnotif | `https://gnotif.xyz/onyx` (registry `gno.land/r/nym-gfanton001/gnotif/v1`) |

Deploy (contracts are immutable once deployed: review first):

1. **Namespace.** The sources use the local deployer `g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5`
   as `<ns>`. Replace it with the onyx deployer's address in a copy of `gno/`:
   ```sh
   NS=g1yourdeployeraddress
   cp -R gno /tmp/behalf-deploy && cd /tmp/behalf-deploy
   grep -rl g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5 p r | xargs sed -i '' "s/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/$NS/g"   # GNU sed: -i without ''
   ```
   `gno/deps/` is local-only (onyx has those packages; gnotif lives at
   `gno.land/r/nym-gfanton001/gnotif/v1` there).
2. **addpkg in dependency order**, each `-max-deposit` set, waiting for gpao to
   enable a package before the next one that imports it: `p/<ns>/a2a/v0`,
   `p/<ns>/policy/v0`, `r/<ns>/agents/v0`, `r/<ns>/behalf/v0`,
   `r/<ns>/agents/echo/v0`, `r/<ns>/agents/names/v0`,
   `r/<ns>/agents/inference/v0`. Keep the deployer funded: the enable-time
   storage deposit is charged to it.
   ```sh
   gnokey maketx addpkg -pkgpath gno.land/p/$NS/a2a/v0 -pkgdir p/a2a -gas-fee 1000000ugnot -gas-wanted 80000000 \
     -max-deposit 50000000ugnot -chainid onyx-1 -remote https://rpc.onyx.testnets.gno.land:443 <deployer>
   ```
3. **EnableNotifications**, signed directly by the deployer key (not a session).
   It stores ~40000 bytes (~4 GNOT of storage deposit at 100 ugnot/byte):
   ```sh
   gnokey maketx call -pkgpath gno.land/r/$NS/behalf/v0 -func EnableNotifications \
     -gas-fee 1000000ugnot -gas-wanted 80000000 -max-deposit 5000000ugnot \
     -chainid onyx-1 -remote https://rpc.onyx.testnets.gno.land:443 <deployer>
   ```
   It declares the gnotif triggers for `ApprovalRequested` (owner and
   approver); a repeat call is a no-op. Check them at
   `https://gnotif.xyz/onyx/v1/triggers?target=gno.land/r/$NS/behalf/v0`.
4. **Bridge.** Start from `behalfd.example.json`: set `namespace` (the
   placeholder fails validation until replaced; gnodev's test1 address is
   refused on any chain but `dev`), `baseURL`
   (the public HTTPS origin; gnotif links are `<baseURL>/a/…`), the keybase
   signers, the push `subject`; `behalfd vapid-keygen -out secrets/vapid.json`;
   `behalfd session create` per external agent; a token per client in its
   `tokenEnv`. Put it behind a TLS proxy (`trustForwardedFor: true` only then).
5. Optionally run `behalfd reclaim` from cron with a funded sweeper key.

## Trust & failure modes

- **The bridge holds each external agent's session key.** It signs only
  `SubmitTask`/`CancelTask` on the configured realms, for the client whose
  bearer token was presented. A compromised bridge host is a compromised agent
  key, bounded by the grant's rules and the session's `SpendLimit` and expiry.
  Plain (non-session) keys for clients are refused off chain `dev`/`tck`.
- **One signer process per key.** Do not also use a session key from `gnokey`,
  gnomcp or a second bridge: concurrent txs race on the account sequence.
- **`sessions.master` must be the grant owner's account**: sessions are
  registered on it, and approval cancels are accepted only from that grant
  agent's session key.
- **Startup needs the RPC** (agent cards are read from chain). Config files with
  secrets (session, mnemonic, password files) must be mode 0600.
- **A web feed failure exits the process.** Run behalfd under a restart policy
  (systemd `Restart=on-failure`, Docker `restart: unless-stopped`).
- **Indexer or gnotif down.** The approvals event feed resubscribes with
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
