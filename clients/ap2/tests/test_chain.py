import base64
import json

import httpx
import pytest
from conftest import REALM

from behalf_ap2.chain import Chain, ChainError, canonical_hash, first_string, go_string


def chain(handler) -> tuple[Chain, list]:
    seen = []

    def h(req):
        body = json.loads(req.content)
        seen.append(body)
        return httpx.Response(200, json={"jsonrpc": "2.0", "id": 1, **handler(body)})

    c = Chain("http://node", REALM)
    c.http = httpx.Client(transport=httpx.MockTransport(h))
    return c, seen


def test_qeval_quotes_args_and_parses_the_result():
    data = base64.b64encode(b'("{\\"id\\":\\"7/a\\",\\"state\\":\\"held\\"}" string)\n').decode()
    c, seen = chain(lambda _b: {"result": {"response": {"ResponseBase": {"Data": data}}}})
    assert c.hold('7/a") + x("') == {"id": "7/a", "state": "held"}
    expr = base64.b64decode(seen[0]["params"]["data"]).decode()
    assert expr == REALM + '.GetHold("7/a\\") + x(\\"")'


def test_unknown_grant_and_query_errors():
    data = base64.b64encode(b'("{}" string)').decode()
    c, _ = chain(lambda _b: {"result": {"response": {"ResponseBase": {"Data": data}}}})
    with pytest.raises(ChainError):
        c.grant(9)
    c, _ = chain(lambda _b: {"result": {"response": {"ResponseBase": {"Error": {}, "Log": "x"}}}})
    with pytest.raises(ChainError):
        c.grant(9)
    with pytest.raises(ChainError):
        first_string("(5 int)")


def test_tx_events_and_hex_hashes():
    res = {
        "height": "12",
        "tx_result": {
            "ResponseBase": {
                "Error": None,
                "Events": [
                    {
                        "type": "HoldCaptured",
                        "pkg_path": REALM,
                        "attrs": [{"key": "hold", "value": "7/a"}],
                    }
                ],
            }
        },
    }
    c, seen = chain(lambda _b: {"result": res})
    got = c.tx("ab" * 32)
    assert got == {
        "height": 12,
        "error": None,
        "events": [{"type": "HoldCaptured", "pkg_path": REALM, "attrs": {"hold": "7/a"}}],
    }
    assert seen[0]["params"]["hash"] == base64.b64encode(bytes.fromhex("ab" * 32)).decode()
    c, _ = chain(lambda _b: {"error": {"message": "Could not find tx result"}})
    assert c.tx(base64.b64encode(bytes(32)).decode()) is None


def test_canonical_hash():
    raw = bytes(range(32))
    assert canonical_hash(base64.b64encode(raw).decode()) == raw.hex()
    assert canonical_hash(raw.hex().upper()) == raw.hex()
    for bad in ["", "AAAA", "zz" * 32, base64.b64encode(bytes(31)).decode()]:
        with pytest.raises(ValueError):
            canonical_hash(bad)


def test_go_string_is_ascii():
    assert go_string('a"\né') == '"a\\"\\n\\u00e9"'
