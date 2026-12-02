"""Demo §5.6 step 3: a stock ADK agent looks a name up on the names realm agent,
then hires the paid inference agent and stops at "payment required". With
--pay it pays the task's x402 offer with the gnolang/x402 fork's TypeScript
auth-capture client (clients/x402-pay, run with node; its BEHALF_* environment
names the payer) and waits for the A2A task to complete with a signed receipt.

Deterministic mode (default, no LLM key): each prompt goes straight to the
remote agent through ADK's own A2A client (an ADK Runner whose root is the
RemoteA2aAgent). --llm instead lets an LLM root agent (behalf_agent) pick the
remote agent. Exit status 0 iff the lookup completed and the inference task is
waiting for payment.

    BEHALF_TOKEN=... uv run demo.py [--lookup test1] [--prompt "summarize ..."] [--llm] [--pay] [--timeout 120]
"""

from __future__ import annotations

import argparse
import asyncio
import json
import os
import sys
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

import httpx
from a2a.client import A2ACardResolver, ClientConfig, create_client
from a2a.types import GetTaskRequest, TaskState
from google.adk.agents import BaseAgent
from google.adk.events import Event
from google.adk.runners import InMemoryRunner
from google.genai import types
from google.protobuf.json_format import MessageToDict

from behalf_remote import bridge, client_factory, remote

X402_STATUS = "x402.payment.status"
X402_REQUIRED = "x402.payment.required"


@dataclass
class Outcome:
    """The last A2A task an ADK run saw, from the events' a2a:response metadata."""

    agent: str = ""
    task: dict[str, Any] = field(default_factory=dict)
    texts: list[str] = field(default_factory=list)

    @property
    def state(self) -> str:
        return self.task.get("status", {}).get("state", "")

    @property
    def task_id(self) -> str:
        return self.task.get("id", "")

    def artifact_text(self) -> str:
        return " ".join(
            p["text"]
            for a in self.task.get("artifacts", [])
            for p in a.get("parts", [])
            if "text" in p
        )

    def status_message(self) -> dict[str, Any]:
        return self.task.get("status", {}).get("message", {})

    def payment(self) -> dict[str, Any] | None:
        """The a2a-x402 payment requirement, if the task is waiting for one."""
        meta = self.status_message().get("metadata", {})
        if self.state != "TASK_STATE_INPUT_REQUIRED" or meta.get(X402_STATUS) != "payment-required":
            return None
        accepts = meta.get(X402_REQUIRED, {}).get("accepts", [])
        return accepts[0] if accepts else None


def observe(out: Outcome, ev: Event) -> None:
    meta = ev.custom_metadata or {}
    resp = meta.get("a2a:response")
    if isinstance(resp, dict) and "status" in resp:
        out.agent = ev.author
        out.task = resp
    if ev.content and ev.content.parts:
        out.texts += [p.text for p in ev.content.parts if p.text and not p.thought]


async def run(agent: BaseAgent, prompt: str) -> Outcome:
    runner = InMemoryRunner(agent=agent, app_name="behalf-demo")
    session = await runner.session_service.create_session(app_name="behalf-demo", user_id="demo")
    out = Outcome()
    msg = types.Content(role="user", parts=[types.Part(text=prompt)])
    async for ev in runner.run_async(user_id="demo", session_id=session.id, new_message=msg):
        observe(out, ev)
    return out


def report_payment(p: dict[str, Any]) -> str:
    extra = p.get("extra", {})
    return (
        f"payment required: {p.get('maxAmountRequired')} {p.get('asset')} to {p.get('payTo')}"
        f" (scheme {p.get('scheme')}, {extra.get('func')} on {extra.get('escrow')},"
        f" paymentId {extra.get('paymentId')})"
    )


PAY_SCRIPT = Path(__file__).resolve().parent.parent / "x402-pay" / "pay.mjs"


def pay_report(stdout: str) -> dict[str, Any]:
    """The last JSON line pay.mjs printed: status, body, settle, approval."""
    for line in reversed(stdout.strip().splitlines()):
        try:
            report = json.loads(line)
        except ValueError:
            continue
        if isinstance(report, dict) and "status" in report:
            return report
    raise ValueError("pay.mjs printed no report")


async def pay_task(resource: str) -> dict[str, Any]:
    """Runs the TypeScript x402 client against the task's paid endpoint."""
    proc = await asyncio.create_subprocess_exec(
        "node", str(PAY_SCRIPT), resource, stdout=asyncio.subprocess.PIPE
    )
    out, _ = await proc.communicate()
    return pay_report(out.decode())


async def completed_task(name: str, task_id: str, timeout: float) -> dict[str, Any]:
    """Reads the A2A task through the bridge until it is COMPLETED."""
    headers = {"Authorization": f"Bearer {os.environ['BEHALF_TOKEN']}"}
    async with httpx.AsyncClient(headers=headers, timeout=30) as http:
        card = await A2ACardResolver(http, f"{bridge()}/agents/{name}").get_agent_card()
        client = await create_client(card, client_config=ClientConfig(httpx_client=http))
        loop = asyncio.get_running_loop()
        deadline = loop.time() + timeout
        try:
            while True:
                task = await client.get_task(GetTaskRequest(id=task_id))
                if task.status.state == TaskState.TASK_STATE_COMPLETED:
                    return MessageToDict(task)
                if loop.time() > deadline:
                    raise TimeoutError(f"task {task_id} is {TaskState.Name(task.status.state)}")
                await asyncio.sleep(0.5)
        finally:
            await client.close()


async def main(args: argparse.Namespace) -> int:
    factory = client_factory()
    lookup_prompt = f"lookup: {args.lookup}"
    if args.llm:
        from behalf_agent.agent import build_root

        root = build_root()
        steps = [
            (root, f"Who is {args.lookup}? Look the name up.", "names"),
            (root, f"Ask the inference agent to {args.prompt}.", "inference"),
        ]
    else:
        steps = [
            (remote("names", factory), lookup_prompt, "names"),
            (remote("inference", factory), args.prompt, "inference"),
        ]

    print(f"== names: {steps[0][1]}")
    names = await run(steps[0][0], steps[0][1])
    print(f"   task {names.task_id} {names.state}: {names.artifact_text()}")
    if args.llm and names.texts:
        print(f"   agent: {names.texts[-1]}")
    if names.state != "TASK_STATE_COMPLETED" or names.agent != "names":
        print("names lookup did not complete", file=sys.stderr)
        return 1

    print(f"== inference: {steps[1][1]}")
    inf = await run(steps[1][0], steps[1][1])
    print(f"   task {inf.task_id} {inf.state}")
    if args.llm and inf.texts:
        print(f"   agent: {inf.texts[-1]}")
    pay = inf.payment()
    if pay is None or inf.agent != "inference":
        print("inference task is not waiting for payment", file=sys.stderr)
        return 1
    print(f"   {report_payment(pay)}")
    if not args.pay:
        print("   stopped: pass --pay to pay")
        return 0
    print(f"== pay {pay.get('resource')} (x402 auth-capture, TypeScript client)")
    paid = await pay_task(pay.get("resource", ""))
    if paid.get("status") != 200:
        print(f"payment not served: {paid}", file=sys.stderr)
        return 1
    result = json.loads(paid["body"])
    print(f"   served: {result['output']}")
    print(f"   hold {result['hold']} authorized in tx {paid['settle'].get('transaction')}")
    task = await completed_task("inference", inf.task_id, 60)
    art = task["artifacts"][0]
    receipt = art.get("metadata", {}).get("gno", {}).get("receipt", {})
    if receipt.get("sig") != result["receipt"]["sig"]:
        print(f"artifact receipt {receipt} is not the served one", file=sys.stderr)
        return 1
    print(f"   task {inf.task_id} COMPLETED: {art['parts'][0].get('text', '')}")
    print(f"   receipt: sha256 {receipt['sha256'][:16]}… signed by {receipt['key']}")
    return 0


def parser() -> argparse.ArgumentParser:
    p = argparse.ArgumentParser(
        description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter
    )
    p.add_argument("--lookup", default="test1", help="name or address for the names agent")
    p.add_argument("--prompt", default="summarize the grant", help="inference request")
    p.add_argument("--llm", action="store_true", help="route through an LLM root agent")
    p.add_argument("--pay", action="store_true", help="pay the inference task (x402, node)")
    p.add_argument(
        "--timeout", type=float, default=120, help="seconds for the whole demo before giving up"
    )
    return p


async def bounded(args: argparse.Namespace) -> int:
    try:
        return await asyncio.wait_for(main(args), args.timeout)
    except TimeoutError:
        print(f"demo did not finish within {args.timeout:g}s", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(asyncio.run(bounded(parser().parse_args())))
