# Stock A2A clients for behalfd

Both clients know only the bridge URL and a bearer token; neither has
Gno-specific code. Versions are pinned in each `uv.lock`
(google-adk 2.15.1, a2a-sdk 1.4.0; Python 3.13 from `.python-version`).

## Run the demo (spec §5.6 steps 3 and 5)

```sh
make demo-e2e        # fresh stack + behalfd, both steps headless, teardown
# or, step by step on a running stack:
make e2e-up
make demo-adk        # verify-card, ADK: names lookup, inference stops at payment required
make demo-approval   # a2a-cli follows an approval task; APPROVER=human to approve yourself
scripts/demo.sh down # stop behalfd; make e2e-down for the chain
```

`scripts/demo.sh up` writes `.cache/demo/behalfd.json` (one client,
`demo-agent`, signing with dev-seed's `agent` session key) and a random token in
`.cache/demo/token`.

## `adk/`: Google ADK

- `behalf_remote.py`: each realm agent is a stock `RemoteA2aAgent` built from its
  card URL `<BEHALF_BRIDGE>/agents/<name>/.well-known/agent-card.json`; the token
  (`BEHALF_TOKEN`) is set on the httpx client of ADK's A2A client factory.
- `demo.py` (deterministic, no LLM key): runs each prompt through an ADK `Runner`
  whose root is the `RemoteA2aAgent`, so ADK's own A2A client sends it. Exit 0
  iff the lookup completes and the inference task reports a2a-x402
  `payment-required`.
- LLM mode: `uv run demo.py --llm`, or `uv run adk run behalf_agent` /
  `uv run adk web` for a chat. An `LlmAgent` routes to the two remote agents.
  `BEHALF_ADK_MODEL` selects the model: `claude-*` uses the Anthropic API
  (`ANTHROPIC_API_KEY`; default `claude-opus-5-5`), anything else is passed to
  ADK as a Gemini model id (`GOOGLE_API_KEY`).

## `a2a-cli/`: a2a-python

`cli.py` is a thin CLI on the stock a2a-python client (`create_client`,
`A2ACardResolver`): `card`, `list [--wait TASK]`, `get`, `watch TASK [--until
STATE]` (SSE `SubscribeToTask`), `cancel`, `send`. The sample CLI shipped in
a2a-python (`samples/cli.py` at v1.4.0) only sends messages interactively and
has no auth option, so it can neither reach the bridge nor list or follow
approval tasks, which the approvals agent only serves through
list/get/subscribe.

## `ap2/`: AP2 mandates

Trusted Agent Provider, verifier and receipts for `AuthorizeAP2` on the stock
AP2 SDK (v0.2.0): see [`ap2/README.md`](ap2/README.md).

## Protocol version

The bridge serves A2A v1.0 only. a2a-sdk 1.4.0 (which google-adk 2.15.1
accepts) picks the card's v1.0 interfaces and sends `A2A-Version: 1.0`, so no
v0.3 compatibility handlers are needed in the bridge.
