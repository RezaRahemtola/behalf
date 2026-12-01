"""Behalf realm agents as stock ADK RemoteA2aAgents, configured only by
BEHALF_BRIDGE (bridge base URL, default http://127.0.0.1:8090; each agent's card
is at <bridge>/agents/<name>/.well-known/agent-card.json) and BEHALF_TOKEN (the
bearer token behalfd issued to this client)."""

from __future__ import annotations

import os

import httpx
from google.adk.a2a._compat import A2AClientConfig, A2AClientFactory
from google.adk.agents.remote_a2a_agent import RemoteA2aAgent

AGENTS = ("names", "inference")


def bridge() -> str:
    return os.environ.get("BEHALF_BRIDGE", "http://127.0.0.1:8090").rstrip("/")


def card_url(name: str) -> str:
    return f"{bridge()}/agents/{name}/.well-known/agent-card.json"


def client_factory() -> A2AClientFactory:
    token = os.environ.get("BEHALF_TOKEN")
    if not token:
        raise SystemExit("BEHALF_TOKEN is not set")
    # Paid tasks stay open until a hold is linked; streaming must not time out first.
    http = httpx.AsyncClient(
        headers={"Authorization": f"Bearer {token}"},
        timeout=httpx.Timeout(60, read=None),
    )
    return A2AClientFactory(A2AClientConfig(httpx_client=http, streaming=True))


def remote(name: str, factory: A2AClientFactory | None = None) -> RemoteA2aAgent:
    """The bridge-served realm agent `name`, known only by its card URL."""
    return RemoteA2aAgent(
        name=name, agent_card=card_url(name), a2a_client_factory=factory or client_factory()
    )
