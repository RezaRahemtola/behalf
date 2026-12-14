---
title: "gno" Payment Method for HTTP Payment Authentication (charge)
abbrev: "gno" Payment Method
docname: draft-gno-charge-00
version: 00
category: info
submissiontype: independent
author:
  - name: Reza Rahemtola
    org: Behalf (Gnome Tavern hackathon)
---

## Abstract

This document defines the "gno" payment method, `charge` intent, for the
Payment HTTP Authentication Scheme [I-D.httpauth-payment] and the charge
intent [I-D.payment-intent-charge]. A client pays by signing, without
broadcasting, a Gno.land transaction that calls `Authorize` on an escrow
realm (Behalf's `r/behalf`). The server has it verified and broadcast,
which places a hold on the client's grant; the server captures the hold
once it has delivered the resource and voids it when it fails.

Implementation: `bridge/internal/mppgno` (server and client method on
[mpp-go] v0.11.0), served by `behalfd` at `/mpp/<agent>/<task>`.

## Status of This Memo

Independent draft written for the Behalf project. It is not registered in
the MPP method registry and has not been submitted to tempoxyz/mpp-specs.
Deviations from the intent specification are listed in Section 11.

---

## 1. Introduction

Gno.land has no token contract for its native coin: value moves in `ugnot`
through bank sends or realm calls. Behalf keeps an agent's spending money
in an escrow realm under a grant whose rules (budget, per-call max, payee
allowlist, approval threshold, expiry) the realm enforces. An agent's
session key may only call that realm. Paying is therefore not a transfer
the agent signs to the payee but a call to
`Authorize(gid, payee, amount, paymentID, deadline, ref)`, which reserves
`amount` for `payee` until `deadline` (a hold), returns
`ok:<holdId>`, `needs_approval:<task>` or a refusal reason, and never
moves coins itself. The payee's operator later captures or voids the hold;
after the deadline the payer may reclaim it.

The same call is the payload of the x402 `auth-capture` scheme for gno
(fork RezaRahemtola/x402, branch `auth-capture`). This method reuses that
scheme's verification rules and facilitator unchanged; it only changes the
envelope (MPP challenge, credential and receipt instead of x402's
PAYMENT-REQUIRED / PAYMENT-SIGNATURE / PAYMENT-RESPONSE).

### 1.1. Payment Flow

```
   Client (agent session key)               Server (behalfd)          Facilitator / chain
      │  (1) POST /mpp/inference/<task>         │                              │
      ├────────────────────────────────────────>│ task waits for payment?      │
      │  (2) 402  WWW-Authenticate: Payment     │ (qeval GetTaskStatus)        │
      │      method="gno" intent="charge"       │                              │
      │<────────────────────────────────────────┤                              │
      │  (3) sign MsgCall r/behalf.Authorize    │                              │
      │      (not broadcast)                    │                              │
      │  (4) POST … Authorization: Payment …    │                              │
      ├────────────────────────────────────────>│ (5) settle: static checks,   │
      │                                         │     signature, simulate,     │
      │                                         ├─────────────────────────────>│
      │                                         │     broadcast → hold placed  │
      │                                         │<─────────────────────────────┤
      │                                         │ (6) MarkPaid → serve →       │
      │                                         │     Complete (capture)       │
      │  (7) 200 + Payment-Receipt (hold, txs)  │     or Fail (void)           │
      │<────────────────────────────────────────┤                              │
```

---

## 2. Requirements Language

The key words "MUST", "MUST NOT", "REQUIRED", "SHALL", "SHALL NOT",
"SHOULD", "SHOULD NOT", "RECOMMENDED", "NOT RECOMMENDED", "MAY", and
"OPTIONAL" in this document are to be interpreted as described in
BCP 14 [RFC2119] [RFC8174] when, and only when, they appear in all
capitals, as shown here.

## 3. Terminology

**Escrow realm**
: The Gno realm holding the payer's funds under grants (`r/behalf`); the
  only realm a credential may call.

**Grant (gid)**
: The payer's spending authority in the escrow realm. The session key
  signing the credential is the grant's agent.

**Hold**
: Funds reserved by `Authorize` for a payee until a capture deadline,
  identified as `<root grant id>/<paymentId>`.

**Capture / void**
: The payee operator's settlement of a hold: capture pays it, void
  releases it to the grant. Here both happen inside the inference realm's
  `Complete` and `Fail`.

**Facilitator**
: The x402 fork's `gnofacilitator`: it holds no key, verifies a signed
  `Authorize` and broadcasts it.

---

## 4. Method Identifier

```
gno
```

## 5. Supported Intents

| Intent | Support | Reference |
|--------|---------|-----------|
| `charge` | REQUIRED | Section 6 |

No `authorize`, `session` or `subscription` intent is defined (Section 11.5).

---

## 6. Intent: "charge"

### 6.1. Request Schema

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `amount` | string | REQUIRED | Price in `ugnot` (1 GNOT = 10^6 ugnot), canonical decimal, > 0 |
| `currency` | string | REQUIRED | `"ugnot"`, the only currency (method-defined format) |
| `recipient` | string | REQUIRED | Payee: realm path (e.g. the inference realm) or `g1…` address |
| `externalId` | string | OPTIONAL | Seller's record; behalfd sets the A2A task id |
| `methodDetails.chainId` | string | REQUIRED | Gno chain id the transaction is signed for (`onyx-1`, `dev`) |
| `methodDetails.escrowRealm` | string | REQUIRED | Escrow realm path the call targets |
| `methodDetails.paymentId` | string | REQUIRED | Payment id, `[A-Za-z0-9_.:-]{1,64}`; the A2A task id |
| `methodDetails.captureDeadline` | string | REQUIRED | Unix seconds, decimal string; the hold's capture deadline, ≤ 24 h ahead |
| `methodDetails.ref` | string | REQUIRED | Reference the hold is bound to; behalfd sets the task's `inputHash` (hex sha256 of the input). May be `""` |

Every value is a string so the JCS-serialized request carries no number.
Expiry is the challenge's `expires` auth-param (default 5 minutes), not a
request field. `captureDeadline` is not the challenge expiry: it is how long
the payee may take to capture.

```json
{
  "amount": "100000",
  "currency": "ugnot",
  "recipient": "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/inference/v0",
  "externalId": "6f9619ff-8b86-d011-b42d-00cf4fc964ff",
  "methodDetails": {
    "chainId": "onyx-1",
    "escrowRealm": "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/behalf/v0",
    "paymentId": "6f9619ff-8b86-d011-b42d-00cf4fc964ff",
    "captureDeadline": "1796324400",
    "ref": "2c26b46b68ffc68ff99b453c1d30413413422d706483bfa0f98a5e886266e7ae"
  }
}
```

### 6.2. Credential Payload

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `type` | string | REQUIRED | `"transaction"` |
| `transaction` | string | REQUIRED | Standard base64 of the amino-encoded, signed `std.Tx` |

The transaction MUST hold exactly one message, a `vm.MsgCall` with:

- `PkgPath` = `methodDetails.escrowRealm`, `Func` = `"Authorize"`;
- `Args` = `[gid, recipient, amount, paymentId, captureDeadline, ref]`,
  each exactly as in the request (canonical decimals), `gid` the payer's
  grant id (canonical unsigned decimal);
- `Send` empty (the hold is funded from the grant, not the call);
- `MaxDeposit` exactly one `ugnot` coin, `0 < amount ≤` the server's cap
  (facilitator default 1 000 000 ugnot; one Authorize stores at most ≈ 0.15 GNOT,
  so clients SHOULD sign 500 000ugnot).

It MUST carry exactly one signature, not a multisig, signed for `chainId`
at the signer's current account number and sequence. A Gno session key
(`SessionAddr` set) is allowed; the realm checks it is the grant's agent.

```json
{ "type": "transaction", "transaction": "CvYBCg0vdm0ubV9jYWxsEuQB…" }
```

### 6.3. Verification

Beyond the core checks of [I-D.httpauth-payment] (HMAC-bound challenge id,
realm, method, intent, request equal to the route's, expiry), a server
MUST, before any transaction reaches the chain:

1. Map the request to the x402 `auth-capture` requirements
   `{scheme:"auth-capture", network:"gno:<chainId>", asset:"ugnot",
   amount, payTo:recipient, extra:{assetTransferMethod:"realm-call",
   paymentFlow:"escrow", operatorType:"custom", captureMode:"deferred",
   escrowRealm, paymentId, captureDeadline, ref}}`.
2. Apply that scheme's static rules to the transaction: canonical amino
   decoding; one signature; one `MsgCall`; escrow realm on the
   facilitator's allowlist and equal to `escrowRealm`; `Func`, argument
   count and every argument as in 6.2; `Send` empty; `MaxDeposit` in range;
   `captureDeadline` in the future and at most 24 h ahead.
3. Verify the signature against the signer's on-chain account (number,
   sequence, key) — a consumed sequence is a replay.
4. Simulate the call and read the realm's answer: `ok:<holdId>` or
   `needs_approval:<task>` proceed; `already_settled` (the payment id names
   a hold) is a replay; any other reason is a refusal.

behalfd does this by sending the credential to the running `gnofacilitator`
(`POST /settle`) with the mapped requirements. Its `settle` runs 2–4 and then
5 below; the MPP layer adds no transaction check of its own. Reason: the
checks stay in one audited place shared with x402, and the facilitator's
per-transaction settlement record also guards replays across both routes.

### 6.4. Settlement

5. Broadcast the transaction and wait for its block. The realm's delivered
   answer decides: `ok:<holdId>` → the payment is authorized (hold placed);
   `needs_approval:<task>` → no hold, the approval request is recorded
   on chain and the server answers `payment-action-required` (Section 9).
6. Serve the resource. behalfd links the hold to the task (`MarkPaid`,
   which re-checks `ref == inputHash`), calls the LLM, then:
   - success: `Complete` stores the signed delivery receipt and **captures**
     the hold; the response is 200 with `Payment-Receipt`;
   - upstream failure: `Fail` **voids** the hold (funds back to the grant);
     the response is a 502 with a plain JSON body `{"error": "<reason>"}`
     (not problem+json: the payment itself was accepted) and no receipt.
   A `MarkPaid` or `Complete` the realm refuses answers the same way (409 or
   502, `{"error": …}`, no receipt); a hold never captured or voided is the
   payer's to reclaim after `captureDeadline`.

The charge is thus *authorized* when verified and *captured* after
delivery ("deferred settlement, reversible until capture").

---

## 7. Receipt

`Payment-Receipt` (base64url JSON, only on 200, with `Cache-Control: private`):

| Field | Value |
|-------|-------|
| `status` | `"success"` |
| `method` | `"gno"` |
| `timestamp` | RFC 3339 time the facilitator's settle returned (the hold's block was seen), before the resource ran |
| `reference` | hold id `<root gid>/<paymentId>` |
| `externalId` | the request's `externalId` (task id) |
| `authorizeTx` | hex hash of the Authorize transaction |
| `captureTx` | hex hash of the capturing `Complete` transaction; omitted when unknown (the `Complete` call's answer was lost and its outcome read back from the task's state) |
| `payer` | the payer the facilitator reports: the `MsgCall`'s `Caller`. For a Gno session key that is the **master account** the session belongs to, not the session key's own address (the e2e test checks this) |
| `chainId` | the request's `chainId` |

The response body also carries behalfd's ed25519 delivery receipt over
(chain, realm, task, hold, sha256(response)), which is the artifact hash
recorded on chain by `Complete`.

---

## 8. Verification Procedure

Servers MUST:

1. Verify the `id` matches a challenge this server issued (HMAC over the
   echoed challenge) and that it has not expired;
2. Rebuild the route's request (price, payee, task, input hash read from
   chain) and require the echoed request to equal it; the
   `captureDeadline` is the only field taken from the echo, and only when
   it still leaves the service its capture time and is within the hold
   window (the HMAC proves the server issued it);
3. Run 6.3 and 6.4 in order; refuse with no side effect on any failure.

## 9. Error Mapping

| Facilitator / realm outcome | MPP problem (402) |
|---|---|
| static rule, signature, simulation, other realm reason | `verification-failed`, `details.reason` = x402 reason, `details.escrowReason` = realm reason |
| `needs_approval` | `payment-action-required`, `details.approvalTask`, `details.approvalUrl` (`<bridge>/a/<gid>/<task>`), hint with the link |
| duplicate settlement, consumed sequence, `already_settled` | `invalid-challenge` (credential replayed), with a fresh challenge |
| settlement pending (no block in time) | `payment-outcome-unknown`, no retry challenge |

A client that receives `payment-action-required` MUST NOT re-sign the same
challenge in a loop: each signature is a new transaction. It waits for the
approval, then signs a new `Authorize` for a fresh challenge or for the
still-unexpired echoed one (the approval binds grant, payee and amount, not
the deadline; `verification-failed` and `payment-action-required` answer with the echoed challenge, replays and malformed payloads with a fresh one). `behalfd mpp-pay` and the tests use the stock
mpp-go client with `WithMaxRetries(1)`.

Requests the server cannot serve at all (unknown task, task not waiting
for payment, no input held by this bridge, a payment already in flight) are
refused with 404/409 before any challenge is issued, with a plain JSON
`{"error": …}` body. Until the facilitator's `/supported` has once admitted
the escrow realm for `auth-capture` on the chain, the route answers 503 the
same way; a facilitator that answers without it stops behalfd at startup.

---

## 10. Security Considerations

### 10.1. Transport Security

Credentials MUST only be sent over HTTPS (local development excepted).

### 10.2. Credential Scope

A credential can only ever do what the grant allows: the session key may
only call the escrow realm, the realm re-applies every grant rule, and the
hold can only pay `recipient`. A stolen credential can at worst place the
hold it was signed for.

Clients MUST check `chainId`, `escrowRealm` and `amount` before signing
and SHOULD check `recipient` (`mppgno.Payer` refuses another chain or
escrow, amounts above `MaxAmount` and, when `Payee` is set, another
recipient; `behalfd mpp-pay` requires `-max-amount` and takes `-payee`);
signing an `Authorize` to another realm would spend from
another grant.

### 10.3. Replay Protection

- The same credential twice: the facilitator records each transaction it
  settles (duplicate settlement); the chain refuses a consumed sequence;
  behalfd refuses a task no longer waiting for payment (409) and a task
  already being paid for (409).
- A fresh credential for an already-paid task or payment id: the realm
  answers `already_settled` in simulation, so nothing is broadcast.

### 10.4. Binding to the Request

`ref` = sha256(input) binds the hold to the input the task was submitted
with; `MarkPaid` refuses a hold whose ref differs. `paymentId` = task id
binds it to the task; `recipient` to the payee. A credential for other
terms fails the HMAC/request-equality check or rule 2 of 6.3 before any
transaction is sent.

### 10.5. Payer Protection

If the server takes the hold and never captures or voids it, the payer
reclaims it after `captureDeadline` (`Reclaim`, callable by anyone). The
payer pays the Authorize gas fee and storage deposit even when the server
later fails; a void returns the held amount, not the fee.

---

## 11. Deviations and Limits (stated honestly)

1. **Single-use challenge ids are not stored.** The core and intent drafts
   require each challenge `id` to be single-use. behalfd keeps no challenge
   store; single use is enforced by what the challenge pays for: one hold
   per `paymentId` (= task) on chain, one settlement per transaction in the
   facilitator, one in-flight payment per task in the bridge. A second
   credential for an unexpired challenge whose first credential was refused
   for approval is accepted after the approval — by design (Section 9).
2. **Deferred, reversible capture.** "Payment made or authorized" (intent
   draft) is met at hold placement; money moves at capture after delivery,
   and an upstream failure voids it. Access is never partial: the response
   body is only sent after capture.
3. **Facilitator-mediated verification.** Verification is delegated to the
   x402 auth-capture facilitator; a server without it would have to
   re-implement Section 6.3 (rules live in the fork's
   `facilitator/authcapture/verify.go`).
4. **No `hash` payload.** A client-broadcast hold (`type:"hash"`) is not
   defined here; behalfd serves such holds on its separate `?hold=<id>` route
   of the x402 endpoint.
5. **Charge only.** No `session`/`authorize` intent: upstream defines no
   `authorize` intent and the Go SDK issues only `charge`; a gno session
   would need a new voucher realm.
6. **Not registered.** Method id `gno` is unregistered; claim used:
   "Gno payment method for MPP (charge)". Upstream acceptance is not claimed.

---

## 12. IANA Considerations

None requested (Section 11.6). If registered: Method Identifier `gno`,
Description "Gno.land escrow-realm hold, captured on delivery",
Reference this document.

## 13. References

- [I-D.httpauth-payment] "The 'Payment' HTTP Authentication Scheme",
  tempoxyz/mpp-specs `specs/core/draft-httpauth-payment-01.md`.
- [I-D.payment-intent-charge] "'charge' Intent for HTTP Payment
  Authentication", `specs/intents/draft-payment-intent-charge-00.md`.
- [mpp-go] github.com/tempoxyz/mpp-go v0.11.0.
- x402 auth-capture for gno: github.com/RezaRahemtola/x402, branch
  `auth-capture` (`facilitator/authcapture`, `docs/specs`).
- [RFC2119], [RFC8174].

---

## Appendix A: Example

```http
POST /mpp/inference/6f9619ff-8b86-d011-b42d-00cf4fc964ff HTTP/1.1

HTTP/1.1 402 Payment Required
WWW-Authenticate: Payment id="…", realm="gno.land/r/<ns>/agents/inference/v0",
  method="gno", intent="charge", request="<base64url of 6.1>",
  expires="2026-12-03T12:05:00Z", description="Behalf hold of 100000 ugnot for …"
Content-Type: application/problem+json

POST /mpp/inference/6f9619ff-8b86-d011-b42d-00cf4fc964ff HTTP/1.1
Authorization: Payment <base64url {"challenge":{…},"payload":{"type":"transaction","transaction":"…"}}>

HTTP/1.1 200 OK
Payment-Receipt: <base64url {"status":"success","method":"gno","timestamp":"…",
  "reference":"7/6f9619ff-…","externalId":"6f9619ff-…","authorizeTx":"…","captureTx":"…",
  "payer":"g1…","chainId":"onyx-1"}>
Cache-Control: private
Content-Type: application/json

{"task":"6f9619ff-…","output":"…","receipt":{…},"hold":"7/6f9619ff-…",…}
```

CLI: `behalfd mpp-pay -key <session key file> -grant <gid> -escrow <behalf
realm> -max-amount <ugnot> [-payee <realm>] <bridge>/mpp/inference/<task>`.
