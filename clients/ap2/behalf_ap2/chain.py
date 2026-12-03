"""Read-only gno.land RPC: realm queries and committed txs."""

import base64
import json

import httpx


class ChainError(Exception):
    pass


def canonical_hash(tx_hash: str) -> str:
    """A tx hash, base64 (RPC, indexer) or hex (behalfd), as lowercase hex."""
    if len(tx_hash) == 64:
        try:
            return bytes.fromhex(tx_hash).hex()
        except ValueError:
            pass
    try:
        raw = base64.b64decode(tx_hash, validate=True)
    except ValueError:
        raw = b""
    if len(raw) != 32:
        raise ValueError(f"not a tx hash: {tx_hash!r}")
    return raw.hex()


def go_string(s: str) -> str:
    """A Go string literal for s (JSON escapes are valid Go escapes)."""
    return json.dumps(s, ensure_ascii=True)


def first_string(out: str) -> str:
    """The first `("<literal>" string)` value of a qeval result."""
    out = out.strip()
    if not out.startswith('("'):
        raise ChainError(f"unexpected qeval result {out[:80]!r}")
    # Realm JSON getters return ASCII without Go-only escapes.
    value, _ = json.JSONDecoder().raw_decode(out[1:])
    return value


class Chain:
    def __init__(self, rpc: str, realm: str, timeout: float = 15.0):
        self.rpc = rpc.rstrip("/")
        self.realm = realm
        self.http = httpx.Client(timeout=timeout)

    def _call(self, method: str, params: dict) -> dict:
        r = self.http.post(
            self.rpc, json={"jsonrpc": "2.0", "id": 1, "method": method, "params": params}
        )
        r.raise_for_status()
        body = r.json()
        if body.get("error"):
            raise ChainError(f"{method}: {body['error']}")
        return body["result"]

    def qeval(self, expr: str) -> str:
        data = base64.b64encode(f"{self.realm}.{expr}".encode()).decode()
        res = self._call("abci_query", {"path": "vm/qeval", "data": data})["response"]
        base = res["ResponseBase"]
        if base.get("Error") is not None:
            raise ChainError(f"qeval {expr}: {base.get('Log', '')[:300]}")
        return first_string(base64.b64decode(base.get("Data") or "").decode())

    def grant(self, gid: int) -> dict:
        g = json.loads(self.qeval(f"GetGrant({int(gid)})"))
        if not g:
            raise ChainError(f"grant {gid} not found")
        return g

    def hold(self, hold_id: str) -> dict:
        h = json.loads(self.qeval(f"GetHold({go_string(hold_id)})"))
        if not h:
            raise ChainError(f"hold {hold_id} not found")
        return h

    def chain_id(self) -> str:
        return self._call("status", {})["node_info"]["network"]

    def tx(self, tx_hash: str) -> dict | None:
        """A committed tx by hash (base64, or hex as behalfd prints it):
        {"height", "error", "events"}; each event is {"type", "pkg_path",
        "attrs": {key: value}}."""
        tx_hash = base64.b64encode(bytes.fromhex(canonical_hash(tx_hash))).decode()
        try:
            res = self._call("tx", {"hash": tx_hash})
        except ChainError as e:
            if "not found" in str(e) or "Could not find" in str(e):
                return None
            raise
        base = res.get("tx_result", {}).get("ResponseBase", {})
        events = [
            {
                "type": ev.get("type"),
                "pkg_path": ev.get("pkg_path"),
                "attrs": {a["key"]: a["value"] for a in ev.get("attrs") or []},
            }
            for ev in base.get("Events") or []
        ]
        return {"height": int(res["height"]), "error": base.get("Error"), "events": events}
