import base64
import json
import socket
import threading

import httpx
import pytest
from conftest import REALM

from behalf_ap2 import keys, receipts
from behalf_ap2.server import make_server
from behalf_ap2.verifier import Refused

HOLD = "7/task-1"


def tx(kind="HoldCaptured", hold=HOLD, ok=True, pkg=REALM, **attrs):
    return {
        "height": 9,
        "error": None if ok else {"@type": "/vm.VMError"},
        "events": [{"type": kind, "pkg_path": pkg, "attrs": {"hold": hold, **attrs}}],
    }


def h(n: int) -> str:
    return f"{n:02x}" * 32


def capture(env, n=1, **kw):
    env.chain.txs[h(n)] = tx(**kw)
    return h(n)


def present(env, att, n=2, **kw):
    attrs = {"closed": att["closed"], "mandate": att["mandate"], **kw}
    env.chain.txs[h(n)] = tx("AP2Presented", **attrs)
    return h(n)


def captured_hold(env):
    got = env.v.attest(env.request())
    env.chain.holds[HOLD] = {"id": HOLD, "grant": 7, "paymentId": "task-1", "state": "captured"}
    return got, present(env, got)


def test_receipt_round_trip(env):
    got, auth = captured_hold(env)
    b64 = base64.b64encode(bytes.fromhex(capture(env))).decode()
    jwt = env.v.receipt(HOLD, b64, auth.upper())
    assert receipts.verify(jwt, env.receipt_key, got["closed"]) == {"verified": True}
    header, payload = (json.loads(base64.urlsafe_b64decode(p + "==")) for p in jwt.split(".")[:2])
    assert header["alg"] == "ES256"
    assert payload["payment_id"] == HOLD
    assert payload["psp_confirmation_id"] == payload["network_confirmation_id"] == h(1)
    assert payload["reference"] == got["closed"] and payload["iss"] == "test"
    assert env.v.receipt(HOLD, h(9), h(9)) == jwt  # issued once


def test_receipt_verification_fails_on_other_key_or_reference(env):
    got, auth = captured_hold(env)
    jwt = env.v.receipt(HOLD, capture(env), auth)
    assert receipts.verify(jwt, keys.new_p256("x"), got["closed"])["error"] == "verification_failed"
    assert receipts.verify(jwt, env.receipt_key, "00" * 32)["error"] == (
        "receipt_reference_not_found_in_store"
    )


def reason(fn, *args):
    with pytest.raises(Refused) as e:
        fn(*args)
    return e.value.reason


def test_receipt_needs_a_captured_presented_hold(env):
    r = env.v.receipt
    assert reason(r, HOLD, h(1), h(2)) == "unknown_hold"
    assert reason(r, HOLD, "nope", h(2)) == "bad_request"
    got, auth = captured_hold(env)
    env.chain.holds[HOLD]["state"] = "held"
    assert reason(r, HOLD, capture(env), auth) == "not_captured"
    env.chain.holds[HOLD]["state"] = "captured"
    assert reason(r, HOLD, h(7), auth) == "bad_capture_tx"
    assert reason(r, HOLD, capture(env, 3, ok=False), auth) == "bad_capture_tx"
    assert reason(r, HOLD, capture(env, 4, kind="HoldVoided"), auth) == "bad_capture_tx"
    assert reason(r, HOLD, capture(env, 5, hold="7/task-2"), auth) == "bad_capture_tx"
    assert reason(r, HOLD, capture(env, 6, pkg=REALM + "x"), auth) == "bad_capture_tx"
    c = capture(env)
    assert reason(r, HOLD, c, h(8)) == "bad_authorize_tx"
    assert reason(r, HOLD, c, present(env, got, 10, closed="00" * 32)) == "bad_authorize_tx"
    assert reason(r, HOLD, c, present(env, got, 11, mandate="00" * 32)) == "bad_authorize_tx"
    assert reason(r, HOLD, c, present(env, got, 12, hold="7/x")) == "bad_authorize_tx"
    env.chain.holds["7/zzz"] = {"grant": 7, "paymentId": "zzz", "state": "captured"}
    assert reason(r, "7/zzz", capture(env, hold="7/zzz"), auth) == "unknown_hold"


def test_receipt_names_the_presented_closed_mandate(env):
    captured_hold(env)
    second = env.v.attest(env.request())
    jwt = env.v.receipt(HOLD, capture(env), present(env, second, 3))
    assert receipts.verify(jwt, env.receipt_key, second["closed"]) == {"verified": True}


def test_http_api(env):
    srv = make_server(env.v, "127.0.0.1", 0)
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    try:
        c = httpx.Client(base_url=f"http://127.0.0.1:{srv.server_address[1]}")
        info = c.get("/info").json()
        assert info["verifierKey"] == env.v.public and info["realm"] == REALM
        r = c.post("/attest", json=env.request())
        assert r.status_code == 200 and len(r.json()["attestation"]) == 128
        r = c.post("/attest", json=env.request(payee="g1someoneelse"))
        assert r.status_code == 422 and r.json()["error"] == "constraint_violation"
        assert c.post("/attest", content=b"[").json()["error"] == "bad_request"
        env.chain.holds[HOLD] = {"grant": 7, "paymentId": "task-1", "state": "captured"}
        assert c.post("/receipts", json={"hold": HOLD, "tx": capture(env)}).status_code == 400
        att = env.v.attest(env.request())
        auth = present(env, att)
        r = c.post("/receipts", json={"hold": HOLD, "tx": capture(env), "authorizeTx": auth})
        assert r.status_code == 200
        assert c.get("/receipts/" + HOLD).json()["receipt"] == r.json()["receipt"]
        assert c.get("/receipts/1/nope").status_code == 404
        pub = keys.JWK(**info["receiptKey"])
        assert receipts.verify(r.json()["receipt"], pub, att["closed"]) == {"verified": True}
    finally:
        srv.shutdown()


def test_http_content_length_is_strict(env):
    srv = make_server(env.v, "127.0.0.1", 0)
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    port = srv.server_address[1]

    def raw(headers: str, body: bytes = b"") -> int:
        with socket.create_connection(("127.0.0.1", port), timeout=15) as s:
            s.sendall(f"POST /attest HTTP/1.1\r\nHost: x\r\n{headers}\r\n".encode() + body)
            s.shutdown(socket.SHUT_WR)
            return int(s.makefile("rb").readline().split()[1])

    try:
        assert raw("") == 400
        assert raw("Content-Length: x\r\n") == 400
        assert raw("Content-Length: -1\r\n") == 400
        assert raw(f"Content-Length: {64 * 1024 + 1}\r\n") == 413
        assert raw("Content-Length: 10\r\n", b"{}") == 400
    finally:
        srv.shutdown()
