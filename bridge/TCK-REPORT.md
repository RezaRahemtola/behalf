# A2A TCK report: behalfd echo agent

## Run

| | |
|---|---|
| TCK | `a2aproject/a2a-tck@5e6f37c2d38eb3d7684686243c34d365c83df49b` (spec v1.0.1), Python 3.15.2 via `uv` |
| Command | `make tck` (fresh local stack + `scripts/tck.sh`): `run_tck.py --sut-host http://127.0.0.1:8096/agents/echo --transport jsonrpc,http_json --level must -- --webhook-host 127.0.0.1` |
| Auth | behalfd requires a client bearer token on every A2A request (cards are public) and declares HTTP bearer in the card. The TCK cannot send credentials, so it talks to `e2e/tckproxy` (port 8096), which adds a test client's token; behalfd's card advertises the proxy URL. Without the token behalfd answers 401 (checked by the script). Rate limit and open-task cap are raised for the run. |
| SUT | `behalfd` (a2a-go v2.9.0) serving `gno.land/r/<ns>/agents/echo/v0` on a local gnodev chain (`dev`); every task is a `SubmitTask` tx, every state is read back with `GetTaskStatus` (on the realm's `TaskUpdated` events, and by polling open tasks); the one message-only reply is a read-only `Reply` query (no tx, no task) |
| Declared | JSON-RPC and HTTP+JSON (gRPC not served), `streaming: true`, `pushNotifications: true`, `extendedAgentCard: false` |
| Push | the TCK webhook is on 127.0.0.1, so this run sets `allowPrivatePush` (the bridge push sender's private-address guard off). Keep it off in production. |
| Date | 2026-12-01, about 72 s |

## Result

**MUST requirements (115):**

| Status | Count | Requirements |
|---|---|---|
| PASS | 81 | Every automated MUST requirement |
| FAIL | 0 | |
| NOT TESTED | 16 | The TCK has no test for these: GRPC-SVC-003, AUTH-SERVER-002, AUTH-INTASK-001…004, AUTH-SCOPE-001…003, VER-CLIENT-001, VER-SERVER-001, VER-CLIENT-002, BIND-EQUIV-001…004 |
| MANUAL | 7 | CARD-CLIENT-001, CARD-SIGN-001…004, AUTH-TLS-001, BIND-CUSTOM-002 |
| SKIPPED | 11 | Not applicable to what the card declares: GRPC-* (6, gRPC not served); CORE-CAP-001/002/004 (inverse tests that need streaming/push undeclared); CARD-EXT-001/002 (no extended card) |

- TCK score: `must_compatibility` 83.5%. NOT TESTED counts as not passing for every implementation.
- Pytest totals: 151 passed, 0 failed, 78 skipped, 34 deselected (gRPC).
- SHOULD/MAY levels were not run in this pass.

### Artifact kinds and message replies (DM-ART-001, DM-MSG-001)

The echo realm produces every artifact kind these tests check, and answers
message-only requests with its read-only `Reply`:

| Test (both `[jsonrpc]` and `[http_json]`) | Echo realm input (adapter) | On-chain artifact URI | A2A part |
|---|---|---|---|
| `TestFileArtifact` | `artifact-file tck` | `data:text/plain;name=output.txt;base64,dGNr` | raw, `output.txt`, `text/plain` |
| `TestFileUrlArtifact` | `artifact-url https://example.com/output.txt` | `https://example.com/output.txt` | url, `output.txt`, `text/plain` |
| `TestDataArtifact` | `artifact-data key=value&count=42` | `data:application/json;base64,…` (`{"key":"value","count":42}`) | data |
| `TestMessageResponse` | `Reply("Direct message response")` (QEval) | none: no task | Message with a text part |

## Claim

Spec §5.5 wording is **allowed**, with the adapter note:

> "Passes every automated MUST test in a2a-tck@5e6f37c (spec v1.0.1) on all declared transports, streaming and push on; untested/manual TCK items listed as such"

Adapter note (to state with the claim): "Measured on behalfd's echo agent with the TCK scenario adapter enabled (`tck: true`): the bridge maps the TCK's scenario message ids to the echo realm's own inputs; every state, artifact and reply comes from the realm."

Listed as such:
- 16 MUST requirements have no TCK test (NOT TESTED above) and 7 are manual (MANUAL above).
- 11 MUST requirements are skipped as not applicable to the card (gRPC not served, no extended card, inverse capability tests).
- Not claimed: "100% conformant"; SHOULD/MAY levels; gRPC.

## Bridge workarounds for stock a2a-go v2.9.0 (all in `internal/a2a`)

| TCK requirement(s) | Problem with stock a2a-go | Workaround |
|---|---|---|
| all JSON-RPC tests | the TCK posts to `base + "/"` | JSON-RPC is mounted on `p` and `p/` (`server.go`) |
| PUSH-CREATE-001, CORE-HIST-002 (jsonrpc `historyLength` ignored) | the TCK sends proto field names (`task_id`, `history_length`); a2a-go reads only JSON names, which ProtoJSON parsers must both accept | `rpcCompat` renames snake_case params keys, except inside `metadata` and `data` (`compat.go`) |
| STREAM-SUB-003, STREAM-SUB-004 | errors raised before the first event (unknown or terminal task) are sent inside a 200 SSE stream | streaming requests also accept `application/json`, and `SubscribeToTask` checks the task before streaming, so these errors come back as plain errors (`compat.go`, `handler.go`) |
| STREAM-SUB-002 | a2a-go only streams tasks that have a live execution; an INPUT_REQUIRED task has none | `SubscribeToTask` streams from the bridge's hub: execution events plus chain changes seen through `TaskUpdated` events or polling (`hub.go`) |
| CORE-SEND-003, HTTP_JSON-STATUS-001 | no check of part media types against the card | `ContentTypeNotSupported` for parts outside the card's input modes (`handler.go`) |
| JSONRPC-SSE-002 (content-type test, skipped before this fix) | a body sent as `text/plain` was executed | refused with -32005 (`compat.go`) |
| CORE-LIST-001…005 | `"tasks": null` on an empty list | always `[]` (`handler.go`) |

## TCK scenario adapter (echo agent only, `tck: true` in config)

The TCK picks agent behaviour by `messageId` prefix. The bridge translates a prefix into the echo realm's own input language, and the realm then produces the state, artifact or reply:

| Prefix | Echo input | On-chain result |
|---|---|---|
| `tck-input-required` | `input <text>` | INPUT_REQUIRED |
| `tck-reject-task` | `reject <text>` | REJECTED |
| `tck-artifact-text` | `Generated text content` | text artifact with that text |
| `tck-artifact-file-url` | `artifact-url https://example.com/output.txt` | URL artifact |
| `tck-artifact-file` | `artifact-file tck` | file artifact `output.txt` |
| `tck-artifact-data` | `artifact-data key=value&count=42` | JSON data artifact |
| `tck-message-response` | `Reply("Direct message response")`, a query | an agent Message; no tx, no task |
| anything else | the message text | COMPLETED, text artifact = input |

## Reproduce

```
make tck        # fresh gnodev + tx-indexer, behalfd on 127.0.0.1:8095, reports in .cache/tck/reports
```
