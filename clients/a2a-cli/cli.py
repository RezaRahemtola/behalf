"""A2A client for behalfd agents, built on the stock a2a-python SDK (a2a-sdk).

Talks to one agent: its base URL (`<bridge>/agents/<name>`, card at
`.well-known/agent-card.json` below it) and the client's bearer token.
Nothing here is Gno-specific: Gno data is read from `metadata.gno` only for
display.

    uv run cli.py --agent http://127.0.0.1:8090/agents/approvals list
    uv run cli.py --agent ... get <task-id>
    uv run cli.py --agent ... watch <task-id> --until TASK_STATE_COMPLETED
    uv run cli.py --agent ... cancel <task-id>
    uv run cli.py --agent http://127.0.0.1:8090/agents/names send "lookup: test1"
"""

from __future__ import annotations

import argparse
import asyncio
import json
import os
import sys
import time
import uuid
from typing import Any, Self

import httpx
from a2a.client import A2ACardResolver, ClientConfig, create_client
from a2a.client.errors import A2AClientError
from a2a.helpers import get_artifact_text, get_message_text
from a2a.types import (
    CancelTaskRequest,
    GetTaskRequest,
    ListTasksRequest,
    Message,
    Part,
    Role,
    SendMessageRequest,
    SubscribeToTaskRequest,
    Task,
    TaskState,
)
from google.protobuf.json_format import MessageToDict

TERMINAL = {
    "TASK_STATE_COMPLETED",
    "TASK_STATE_FAILED",
    "TASK_STATE_CANCELED",
    "TASK_STATE_REJECTED",
}


def state_name(state: int) -> str:
    return TaskState.Name(state)


def gno_meta(task: Task) -> dict[str, Any]:
    meta = MessageToDict(task.metadata) if task.HasField("metadata") else {}
    g = meta.get("gno")
    return g if isinstance(g, dict) else {}


def describe(task: Task) -> str:
    """One line per task: id, state, status text and, for approvals, what is asked."""
    line = f"{task.id} {state_name(task.status.state)}"
    if task.status.HasField("message"):
        text = get_message_text(task.status.message, delimiter=" ")
        if text:
            line += f" | {text}"
    g = gno_meta(task)
    if g.get("skill") == "approval":
        amount = g.get("amount")
        # Struct numbers decode as floats.
        if isinstance(amount, float) and amount.is_integer():
            amount = int(amount)
        line += f" | {amount} ugnot to {g.get('payee')} (grant {task.context_id})"
    for a in task.artifacts:
        line += f" | artifact: {get_artifact_text(a, delimiter=' ')}"
    return line


class Agent:
    def __init__(self, url: str, token: str, timeout: float):
        self.url = url.rstrip("/")
        self.http = httpx.AsyncClient(headers={"Authorization": f"Bearer {token}"}, timeout=timeout)
        self.client = None
        self.card = None

    async def __aenter__(self) -> Self:
        self.card = await A2ACardResolver(self.http, self.url).get_agent_card()
        self.client = await create_client(
            self.card, client_config=ClientConfig(httpx_client=self.http, streaming=True)
        )
        return self

    async def __aexit__(self, *exc: object) -> None:
        await self.client.close()
        await self.http.aclose()


async def cmd_card(a: Agent, _: argparse.Namespace) -> int:
    print(json.dumps(MessageToDict(a.card), indent=2))
    return 0


async def cmd_list(a: Agent, args: argparse.Namespace) -> int:
    deadline = time.monotonic() + args.wait_timeout
    while True:
        tasks = (await a.client.list_tasks(ListTasksRequest())).tasks
        if not args.wait or any(t.id == args.wait for t in tasks):
            break
        if time.monotonic() > deadline:
            print(f"task {args.wait} not listed after {args.wait_timeout}s", file=sys.stderr)
            return 1
        await asyncio.sleep(0.5)
    for t in tasks:
        print(describe(t))
    return 0


async def cmd_get(a: Agent, args: argparse.Namespace) -> int:
    task = await a.client.get_task(GetTaskRequest(id=args.task))
    if args.json:
        print(json.dumps(MessageToDict(task), indent=2))
    else:
        print(describe(task))
    return 0


async def cmd_watch(a: Agent, args: argparse.Namespace) -> int:
    """Follows the task's SSE stream; exit 0 iff it ends in --until (any terminal state if unset)."""
    last = ""

    async def follow() -> None:
        nonlocal last
        async for ev in a.client.subscribe(SubscribeToTaskRequest(id=args.task)):
            if ev.HasField("task"):
                last = state_name(ev.task.status.state)
                print(f"task    {describe(ev.task)}", flush=True)
            elif ev.HasField("status_update"):
                st = ev.status_update.status
                last = state_name(st.state)
                text = get_message_text(st.message, delimiter=" ") if st.HasField("message") else ""
                print(f"status  {last}" + (f" | {text}" if text else ""), flush=True)
            elif ev.HasField("artifact_update"):
                art = ev.artifact_update.artifact
                print(f"artifact {get_artifact_text(art, delimiter=' ')}", flush=True)
            if last in TERMINAL:
                return

    try:
        await asyncio.wait_for(follow(), args.timeout)
    except TimeoutError:
        print(f"timed out after {args.timeout}s in {last or 'no state'}", file=sys.stderr)
        return 1
    except A2AClientError as e:
        print(f"stream ended in {last or 'no state'}: {e}", file=sys.stderr)
        return 1
    want = args.until
    ok = last == want if want else last in TERMINAL
    print(f"final   {last}")
    return 0 if ok else 1


async def cmd_cancel(a: Agent, args: argparse.Namespace) -> int:
    print(describe(await a.client.cancel_task(CancelTaskRequest(id=args.task))))
    return 0


async def cmd_send(a: Agent, args: argparse.Namespace) -> int:
    msg = Message(role=Role.ROLE_USER, message_id=str(uuid.uuid4()), parts=[Part(text=args.text)])
    task = None
    async for ev in a.client.send_message(SendMessageRequest(message=msg)):
        if ev.HasField("message"):
            print("message", get_message_text(ev.message, delimiter=" "))
            return 0
        if ev.HasField("task"):
            task = ev.task
        elif ev.HasField("status_update"):
            print("status ", state_name(ev.status_update.status.state), flush=True)
    if task is not None:
        task = await a.client.get_task(GetTaskRequest(id=task.id))
        print(describe(task))
    return 0


COMMANDS = {
    "card": cmd_card,
    "list": cmd_list,
    "get": cmd_get,
    "watch": cmd_watch,
    "cancel": cmd_cancel,
    "send": cmd_send,
}


def parser() -> argparse.ArgumentParser:
    p = argparse.ArgumentParser(
        description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter
    )
    p.add_argument(
        "--agent",
        default=os.environ.get("BEHALF_AGENT_URL", "http://127.0.0.1:8090/agents/approvals"),
    )
    p.add_argument(
        "--token", default=os.environ.get("BEHALF_TOKEN"), help="bearer token (env BEHALF_TOKEN)"
    )
    p.add_argument("--http-timeout", type=float, default=30)
    sub = p.add_subparsers(dest="cmd", required=True)
    sub.add_parser("card")
    ls = sub.add_parser("list")
    ls.add_argument("--wait", metavar="TASK", help="poll until TASK is listed")
    ls.add_argument("--wait-timeout", type=float, default=30)
    g = sub.add_parser("get")
    g.add_argument("task")
    g.add_argument("--json", action="store_true")
    w = sub.add_parser("watch")
    w.add_argument("task")
    w.add_argument("--until", choices=sorted(TERMINAL))
    w.add_argument("--timeout", type=float, default=300)
    c = sub.add_parser("cancel")
    c.add_argument("task")
    s = sub.add_parser("send")
    s.add_argument("text")
    return p


async def run(args: argparse.Namespace) -> int:
    if not args.token:
        print("set BEHALF_TOKEN or --token", file=sys.stderr)
        return 2
    async with Agent(args.agent, args.token, args.http_timeout) as a:
        return await COMMANDS[args.cmd](a, args)


def main() -> None:
    sys.exit(asyncio.run(run(parser().parse_args())))


if __name__ == "__main__":
    main()
