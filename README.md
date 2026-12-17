# Behalf

![Behalf](assets/cover.png)

<p align="center">
  <a href="https://behalf.reza.dev/app/">Web app</a> ·
  <a href="https://behalf.reza.dev/app/demo">Demo</a> ·
  <a href="https://gno.land/r/g1z3es82a9ww66ahklr04gsam8x6j9stp0pzrxf4/behalf/v1">gnoweb realm</a> ·
  <a href="https://behalf.reza.dev/agents/inference/.well-known/agent-card.json">A2A agent card</a>
</p>

> Built for the Gnome Tavern hackathon (Gno.land)

## What is Behalf

Behalf turns Gno realms into AI agents, and lets other agents pay them safely. A realm gets an A2A agent card and the A2A task lifecycle, so any agent client can find it and hire it. Agents pay it over x402 or MPP, from a grant you sign on Gno.land: the realm holds the money and checks every payment against your rules. Give your agent a warrant, not a wallet.

- **Realms as A2A agents 🤖**: `p/a2a` gives any realm an agent card and the A2A v1.0.1 task lifecycle, with task history on chain. The card's skills are checked against the realm's own source. Stock Google ADK and a2a-python clients find a realm agent through its card and call it with no Gno code.

- **Paid realm agents 💸**: A realm agent sets a price; an AI agent pays it over x402 or MPP, signing with a session key, limited by allowed path and a spend limit. The money is held in escrow and only captured once the realm delivers. You can use echo, names and inference realms which are live agents, each with a public track record in `r/agents`.

- **Live on mainnet 🚀**: The realms run on Gno.land mainnet (gnoland-1), where the web app at [behalf.reza.dev](https://behalf.reza.dev) lets you open grants, manage keys, approve payments and follow every payment live.

- **Your rules on chain 🔒**: The escrow realm checks every payment against the grant: total budget, daily cap, max per payment, payee allowlist, end date. If a prompt injection names another payee, the payment is refused on chain and logged to the agent's record.

- **Paid on delivery 🧾**: Each payment is a hold. The service captures it once it delivers, or voids it if it fails. After the deadline anyone can return it to the grant.

- **Approval in one click ✅**: Above your threshold the payment waits for you (you get a notification through gnotif on testnet, Web Push on mainnet as gnotif isn't deployed here yet), one signature and the agent retries.

- **Speaks the standards 🔌**: A2A, x402, MPP, AP2... check the [status table](#standards).

## How it works

```mermaid
flowchart LR
  O["Owner<br/>Adena"] -- "OpenGrant + session key<br/>Approve / Revoke" --> B["r/behalf<br/>grants · holds · approvals"]
  A["Agent<br/>session key"] -- "Authorize (hold)" --> B
  A -- "A2A · x402 · MPP" --> D["behalfd bridge<br/>A2A server · paid inference<br/>approval pages · web app"]
  D -- "SubmitTask · Complete" --> R["Agent realms<br/>inference · names · echo"]
  R -- "Capture / Void" --> B
  B -- "over threshold" --> N["Approval request<br/>gnotif push"]
  N --> O
  B -- "track record" --> G["r/agents"]
```

**Granting.** The owner signs `OpenGrant` with a deposit and the rules. In the same Adena transaction, a session key is created for the agent. That key can only call Behalf realms, and it spends from the owner's balance only for gas and storage, up to its allowance.

**Paying.** The agent calls `Authorize`, and the realm checks the rules in a fixed order. On `ok` it holds the amount from the grant. Any other answer is a reason code (`payee_not_allowed`, `budget_exceeded`, ...), with nothing moved. Paid services capture the hold after they deliver. The inference agent's answer comes with a signed receipt.

**Approving.** Above `approve_above`, the realm opens an A2A task that waits for the approver. Once approved, the agent retries the same payment id and the hold goes through. Approval never lifts the other caps.

### How an agent pays a realm agent

1. **Find it.** The realm's A2A card lists its skills, its price and two payment extensions: x402 `auth-capture` and MPP `gno` charge.
2. **Hire it.** The agent sends an A2A task. The task stops in `input-required` with the payment terms: price, payee (the realm), payment id (the task), capture deadline and a hash of the input.
3. **Pay.** Same terms, two protocols:
   - **x402:** `POST /pay/<agent>/<task>` answers `402` with the offer. The agent signs `Authorize` on `r/behalf` with its session key, without broadcasting it, and sends it back. The facilitator checks it and broadcasts it.
   - **MPP:** `/mpp/<agent>/<task>` answers with a `Payment method="gno" intent="charge"` challenge. The credential is the same signed `Authorize`, settled by the same facilitator.

   Either way, `r/behalf` places a hold from the agent's grant, or refuses it with a reason code if it breaks a rule.
4. **Deliver, then get paid.** The realm runs the task. The inference agent signs a receipt over its answer, and `Complete` stores it and captures the hold. If the task fails, the hold is voided and the money stays in the grant.
5. **Over the threshold**, the payment answers "approval required" with a link. The owner approves with Adena, and the agent pays the same offer again.

An agent can also skip HTTP and call `Authorize` itself, for example from Claude with gnomcp (see [Use it](#use-it)).

### Standards

| Standard   | Status                                                                                                                                                                                                            |
| ---------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| A2A v1.0.1 | Passes every automated MUST test in [a2a-tck@5e6f37c](https://github.com/a2aproject/a2a-tck/tree/5e6f37c2d38eb3d7684686243c34d365c83df49b) (JSON-RPC, HTTP+JSON, streaming, push). [Report](bridge/TCK-REPORT.md) |
| x402       | `auth-capture` scheme created for Gno, on a [gnolang/x402 fork](https://github.com/RezaRahemtola/x402/tree/auth-capture)                                                                                          |
| MPP        | `gno` payment method with a charge intent [draft](specs/mpp/draft-gno-charge-00.md) following the MPP conventions                                                                                                 |
| AP2 v0.2   | Mandates enforced on chain. Signatures are verified off chain with the stock SDK. [Details](clients/ap2/README.md)                                                                                                |
| ERC-8004   | Registration files served for each agent (not registered onchain)                                                                                                                                                 |
| MCP        | Claude skill for gnomcp: [SKILL.md](skills/behalf/SKILL.md)                                                                                                                                                       |
|            |

## Use it

Call a realm agent over A2A through the bridge with the stock a2a-python client:

```sh
cd clients/a2a-cli
BEHALF_TOKEN=<token> uv run cli.py --agent https://behalf.reza.dev/agents/names send "lookup: test1"
```

Pay under a grant from Claude with gnomcp:

```
gno_call realm=gno.land/r/g1z3es82a9ww66ahklr04gsam8x6j9stp0pzrxf4/behalf/v1 func=Authorize identity=session
  args=["7", "gno.land/r/g1z3es82a9ww66ahklr04gsam8x6j9stp0pzrxf4/agents/inference/v1", "100000", "infer-1", "<now+3600>", "<sha256 of input>"]
→ "ok:7/infer-1"
```

More: [SKILL.md](skills/behalf/SKILL.md) for agents, [bridge/README.md](bridge/README.md) for the bridge, x402 and MPP payments and session keys.

## Run it locally

```sh
make deps test          # Gno toolchain + realm tests
make e2e-up web         # local chain, indexer, x402 facilitator; build the web app
scripts/demo.sh up      # bridge + app at http://127.0.0.1:8090/app/
make demo-e2e           # stock ADK, a2a-python and x402 clients, headless
```

## Package paths

| Package         | Path                                                                                                                                                         | Testnet                                                                                               |
| --------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------ | ----------------------------------------------------------------------------------------------------- |
| Escrow          | [`gno.land/r/g1z3es82a9ww66ahklr04gsam8x6j9stp0pzrxf4/behalf/v1`](https://gno.land/r/g1z3es82a9ww66ahklr04gsam8x6j9stp0pzrxf4/behalf/v1)                     | [onyx](https://onyx.testnets.gno.land/r/g1z3es82a9ww66ahklr04gsam8x6j9stp0pzrxf4/behalf/v1)           |
| Agent registry  | [`gno.land/r/g1z3es82a9ww66ahklr04gsam8x6j9stp0pzrxf4/agents/v1`](https://gno.land/r/g1z3es82a9ww66ahklr04gsam8x6j9stp0pzrxf4/agents/v1)                     | [onyx](https://onyx.testnets.gno.land/r/g1z3es82a9ww66ahklr04gsam8x6j9stp0pzrxf4/agents/v1)           |
| Inference agent | [`gno.land/r/g1z3es82a9ww66ahklr04gsam8x6j9stp0pzrxf4/agents/inference/v1`](https://gno.land/r/g1z3es82a9ww66ahklr04gsam8x6j9stp0pzrxf4/agents/inference/v1) | [onyx](https://onyx.testnets.gno.land/r/g1z3es82a9ww66ahklr04gsam8x6j9stp0pzrxf4/agents/inference/v1) |
| Names agent     | [`gno.land/r/g1z3es82a9ww66ahklr04gsam8x6j9stp0pzrxf4/agents/names/v1`](https://gno.land/r/g1z3es82a9ww66ahklr04gsam8x6j9stp0pzrxf4/agents/names/v1)         | [onyx](https://onyx.testnets.gno.land/r/g1z3es82a9ww66ahklr04gsam8x6j9stp0pzrxf4/agents/names/v1)     |
| Echo agent      | [`gno.land/r/g1z3es82a9ww66ahklr04gsam8x6j9stp0pzrxf4/agents/echo/v1`](https://gno.land/r/g1z3es82a9ww66ahklr04gsam8x6j9stp0pzrxf4/agents/echo/v1)           | [onyx](https://onyx.testnets.gno.land/r/g1z3es82a9ww66ahklr04gsam8x6j9stp0pzrxf4/agents/echo/v1)      |
| A2A library     | [`gno.land/p/g1z3es82a9ww66ahklr04gsam8x6j9stp0pzrxf4/a2a/v1`](https://gno.land/p/g1z3es82a9ww66ahklr04gsam8x6j9stp0pzrxf4/a2a/v1)                           | [onyx](https://onyx.testnets.gno.land/p/g1z3es82a9ww66ahklr04gsam8x6j9stp0pzrxf4/a2a/v1)              |
| Policy engine   | [`gno.land/p/g1z3es82a9ww66ahklr04gsam8x6j9stp0pzrxf4/policy/v1`](https://gno.land/p/g1z3es82a9ww66ahklr04gsam8x6j9stp0pzrxf4/policy/v1)                     | [onyx](https://onyx.testnets.gno.land/p/g1z3es82a9ww66ahklr04gsam8x6j9stp0pzrxf4/policy/v1)           |

<div align="center">
  <h2>Made with ❤️ by</h2>
  <a href="https://github.com/RezaRahemtola">
    <img src="https://github.com/RezaRahemtola.png" width=85/>
    <br>
    <span>Reza Rahemtola</span>
  </a>
</div>
