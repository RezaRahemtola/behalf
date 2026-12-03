# AP2 mandates for Behalf grants

Claim: **AP2 v0.2 mandates, enforced on-chain (signatures verified off-chain,
reproducible).** Built on the stock AP2 Python SDK, pinned to the
`google-agentic-commerce/AP2` tag `v0.2.0` (commit `b4587ac`, in `uv.lock`).
The `ap2` package on PyPI is a different project, so the SDK is installed from git.

Three roles, one CLI (`uv run cli.py …`):

| Role | Command | Key |
|---|---|---|
| Trusted Agent Provider (TAP) | `issue` | P-256 JWK, signs the open mandate (ES256 SD-JWT) |
| Agent | `present`, `pay` | P-256 JWK (the open mandate's `cnf`), plus its behalfd session key |
| Verifier | `serve` | ed25519 seed (bound on chain), plus a P-256 JWK for receipts |

## Flow

1. The user opens a grant (`OpenGrant`) for the agent's session key.
2. **TAP** `issue` reads the grant's rules (`GetGrant`), mirrors them into an
   AP2 Open Payment Mandate (`mandate.payment.open.1`, `cnf` = agent key),
   signs it and prints `sha256(open SD-JWT)` plus the `gnokey … BindAP2`
   command. The user signs that command with their own key: `BindAP2(gid,
   mandateHash, verifierKey)` is owner-only and can run once per grant. The
   service never signs as the user. A bound grant is AP2-only: plain
   `Authorize`/`Charge` answer `ap2_required`.
3. **Agent** `pay`: builds the closed Payment Mandate (`mandate.payment.1`),
   presents `open~~closed` (KB-SD-JWT, `aud` = the verifier's, `nonce` =
   paymentID), and posts it to the verifier's `/attest`.
4. **Verifier** checks the chain (below), then signs with ed25519 exactly the
   message `behalf.AuthorizeAP2` verifies:
   `behalf/ap2/v1\n<chainId>\n<behalf realm>\n<gid>\n<mandate hash>\n<closed hash>\n<payee>\n<amount ugnot>\n<paymentID>\n<deadline>\n<ref>`.
   The golden vector `bridge/internal/ap2/testdata/attestation-v1.json` is
   matched byte for byte by Go, Gno and `tests/test_attest.py`.
5. **Agent** runs `behalfd ap2-authorize` with its session key. The realm
   verifies the attestation against the grant's bound key (`unauthorized`
   otherwise) and allows one live presentation per grant: while the last AP2
   hold is `held`, another `AuthorizeAP2` answers `mandate_in_use`, at any
   payee. The grant's rules, counters and approvals then apply as for
   `Authorize`.
6. The payee captures. `POST /receipts {hold, tx, authorizeTx}` (`cli.py receipt`) returns
   an ES256 AP2 Payment Receipt JWT.

`behalfd ap2-authorize` is a Go subcommand rather than Python: it reuses the
bridge's session key files and amino/session-account signing
(`internal/chain`), and nothing in Python can sign those. `pay` calls it as a
subprocess.

### Verifier checks (`behalf_ap2/verifier.py`)

- The grant is bound to an AP2 mandate, its `ap2Verifier` is this verifier's
  key, and the grant is not revoked.
- `sha256(open token)` equals the grant's `ap2Mandate`.
- `MandateClient.verify`: TAP signature on the open mandate, key binding by the
  `cnf` key, `aud`, and `nonce` = paymentID.
- `PaymentMandateChain.verify(expected_transaction_id=paymentID,
  mandate_context=…)`: amount range, payees, payment instrument and budget
  against the grant's on-chain `spent`. Recurrence is passed as 0 uses: the
  mandate's `payment.agent_recurrence` is display-only and the realm enforces
  the grant's `recurrence` per period (`periodCount` read off-chain may belong
  to a window that already ended).
- The request matches the closed mandate: `payee.id` = payee, `amount × 10 000`
  = ugnot, `payment_instrument` = `{id: <gid>, type: gno.behalf.grant}`.
- One set of terms per (grant, paymentID). Presenting the same terms again is
  re-attested (new closed hash); different terms are refused.

### Receipts

`payment_id` = hold id (`<root>/<paymentID>`), `psp_confirmation_id` =
`network_confirmation_id` = the capture tx hash (lowercase hex; base64 is
accepted on input), `reference` = the closed mandate hash, `iss` = `--iss`.
Before signing, the verifier checks that `GetHold` is `captured`, that
`authorizeTx` (the `AuthorizeAP2` tx `pay` prints) carries the realm's
`AP2Presented` event for that hold with an attested closed hash and the bound
mandate, and that `tx` carries its `HoldCaptured` event. A realm payee such as
inference captures inside its own `Complete`, so the event is checked, not the
function name. `cli.py verify-receipt` runs the SDK's
`ReceiptClient.verify_receipt` with the key from `/info`.

- Request the receipt before the realm garbage-collects the closed hold
  (about deadline + 24 h): after that `GetHold` no longer finds it.
- The verifier trusts its RPC node for holds, txs and events: point `--rpc`
  at a node you run or trust.

## Run it (local stack)

```sh
make e2e-up && make bridge            # chain + .cache/bin/behalfd
cd clients/ap2
uv run cli.py keygen p256 --kid tap -o tap.jwk          # + tap.jwk.pub
uv run cli.py keygen p256 --kid agent -o agent.jwk      # + agent.jwk.pub
uv run cli.py keygen p256 --kid receipts -o receipts.jwk
uv run cli.py keygen ed25519 -o verifier.key            # prints the public key
uv run cli.py issue --tap-key tap.jwk --agent-pub agent.jwk.pub --grant 7 \
  --verifier-key <verifier pubkey> -o open.sdjwt        # prints the BindAP2 command
# the user signs BindAP2 with gnokey
uv run cli.py serve --verifier-key verifier.key --tap-pub tap.jwk.pub \
  --receipt-key receipts.jwk --state verifier-state.json &
uv run cli.py pay --agent-key agent.jwk --open open.sdjwt --grant 7 \
  --payee gno.land/r/<ns>/agents/inference/v0 --amount 100000 --payment-id <task> \
  --ref <input sha256> --deadline <now+3600> --verifier http://127.0.0.1:8403 \
  --session-key ../../bridge/sessions/agent.json --behalfd ../../.cache/bin/behalfd
# inference: POST /pay/inference/<task>?hold=<gid>/<task> (bridge/README.md)
uv run cli.py receipt --verifier http://127.0.0.1:8403 --hold <gid>/<task> \
  --tx <capture tx> --authorize-tx <pay's tx>
uv run cli.py verify-receipt --verifier http://127.0.0.1:8403 --closed <closed hash> <jwt>
```

Key files and the state file in this directory are git-ignored. Private keys
are written with mode 0600 and refused when group or others can
read them. Size the agent's session with `behalfd session create
-ap2-authorizes N`.

## Declared deviations

- **GNOT is not ISO 4217.** Mandates use the currency string `GNOT`, declared
  with 2 decimals, so 1 minor unit = 0.01 GNOT = 10 000 ugnot. The SDK's
  `BudgetEvaluator` hard-codes cents (`budget.max × 100`). Amounts and rule
  limits that are not multiples of 10 000 ugnot are refused.
- **AP2 signatures are verified off-chain.** Gno has no P-256, so the realm
  never sees ES256. It verifies an ed25519 attestation from the verifier key
  the owner bound with `BindAP2`. The verifier is reproducible: anyone holding
  the presented chain can re-run the same SDK checks and compare the hashes
  (`AP2Presented` event: mandate and closed hash). Merchants should trust the
  pair (grant, `ap2Verifier`), not the mandate hash alone.
- **Behalf extensions are not in AP2 mandates.** `approve_above`, `sub_max`,
  `period_budget`, `not_before`, `charge` and `max_per_call` (already folded
  into `max`) have no AP2 constraint and are enforced on chain only. The hold
  `deadline` and `ref` are signed in the attestation, not carried in the
  mandate. AP2 has no hourly frequency, so `period=hour` maps to `ON_DEMAND`.
- **Mirrored, not parsed.** The open mandate's constraints are generated from
  the grant's rules by `mandates.open_mandate`. The realm does not parse
  mandates; it enforces the grant's rules.
- **Only the leaf grant's mandate is attested.** `AuthorizeAP2` needs the leaf
  bound; a mandate bound to an ancestor grant is not checked by the verifier
  for a child's payment. The ancestors' rules and counters are still enforced
  on chain.
- **SDK v0.2.0 workarounds.** `AgentRecurrence` is built with
  `model_construct`, because its `Frequency` enum breaks `MandateClient.create`.
  `AgentRecurrenceEvaluator` counts lifetime uses, not per period, so the
  verifier leaves recurrence to the realm (see above).
- **Trust.** The TAP and the verifier are operated by us. Receipts are issued
  by the verifier service. There is one live presentation per grant, not per
  mandate: an owner who binds the same mandate hash to two grants gets two.
- The SDK appends every mandate operation, presentation JWTs included, to
  `.venv/lib/python3.13/.logs/mandate_operations.log`. It is never rotated:
  delete or rotate it yourself (it holds bearer-like presentations).

## Tests

- `make clients-test`: ruff and pytest. Covers the golden vector, the SDK
  round trip, every verifier refusal, receipt issue and verify (SDK), the HTTP
  API and the RPC client.
- `make e2e` (`bridge/e2e/ap2_test.go`; needs uv):
  - The same mandate at two merchants: the second is refused on chain with
    `mandate_in_use` until the first is captured, then goes through. The
    receipt verifies.
  - An attestation from an unregistered verifier key is refused with
    `unauthorized` and places no hold.
  - An AP2 payment to the inference realm is served via `?hold=`, with a
    receipt naming `Complete`'s tx.
