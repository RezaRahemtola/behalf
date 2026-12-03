import base64
import json
import threading

import httpx
import pytest
from conftest import REALM

from behalf_ap2 import keys, receipts
from behalf_ap2.server import make_server
from behalf_ap2.verifier import Refused

HOLD = "7/task-1"


def capture(env, h="CAPTUREHASH=", hold=HOLD, ok=True, func=b"Capture"):
    env.chain.txs[h] = {
        "height": 9,
        "tx": b"\n\x0b" + func + b"\x12" + REALM.encode() + b"\x1a" + hold.encode(),
        "error": None if ok else {"@type": "/vm.VMError"},
    }
    return h


def captured_hold(env):
    got = env.v.attest(env.request())
    env.chain.holds[HOLD] = {"id": HOLD, "grant": 7, "paymentId": "task-1", "state": "captured"}
    return got


def test_receipt_round_trip(env):
    got = captured_hold(env)
    jwt = env.v.receipt(HOLD, capture(env))
    assert receipts.verify(jwt, env.receipt_key, got["closed"]) == {"verified": True}
    header, payload = (json.loads(base64.urlsafe_b64decode(p + "==")) for p in jwt.split(".")[:2])
    assert header["alg"] == "ES256"
    assert payload["payment_id"] == HOLD
    assert payload["psp_confirmation_id"] == payload["network_confirmation_id"] == "CAPTUREHASH="
    assert payload["reference"] == got["closed"] and payload["iss"] == "test"
    assert env.v.receipt(HOLD, "other") == jwt  # issued once


def test_receipt_verification_fails_on_other_key_or_reference(env):
    got = captured_hold(env)
    jwt = env.v.receipt(HOLD, capture(env))
    assert receipts.verify(jwt, keys.new_p256("x"), got["closed"])["error"] == "verification_failed"
    assert receipts.verify(jwt, env.receipt_key, "00" * 32)["error"] == (
        "receipt_reference_not_found_in_store"
    )


def reason(fn, *args):
    with pytest.raises(Refused) as e:
        fn(*args)
    return e.value.reason


def test_receipt_needs_a_captured_attested_hold(env):
    assert reason(env.v.receipt, HOLD, "x") == "unknown_hold"
    captured_hold(env)
    env.chain.holds[HOLD]["state"] = "held"
    assert reason(env.v.receipt, HOLD, capture(env)) == "not_captured"
    env.chain.holds[HOLD]["state"] = "captured"
    assert reason(env.v.receipt, HOLD, "missing") == "bad_capture_tx"
    assert reason(env.v.receipt, HOLD, capture(env, "F=", ok=False)) == "bad_capture_tx"
    assert reason(env.v.receipt, HOLD, capture(env, "V=", func=b"Void")) == "bad_capture_tx"
    assert reason(env.v.receipt, HOLD, capture(env, "O=", hold="7/task-2")) == "bad_capture_tx"
    env.chain.holds["7/zzz"] = {"grant": 7, "paymentId": "zzz", "state": "captured"}
    assert reason(env.v.receipt, "7/zzz", capture(env, hold="7/zzz")) == "unknown_hold"


def test_receipt_after_two_presentations_needs_the_authorize_tx(env):
    captured_hold(env)
    second = env.v.attest(env.request())
    h = capture(env)
    assert reason(env.v.receipt, HOLD, h) == "ambiguous"
    env.chain.txs["AUTH="] = {
        "height": 8,
        "tx": b"AuthorizeAP2" + REALM.encode() + second["closed"].encode(),
        "error": None,
    }
    jwt = env.v.receipt(HOLD, h, "AUTH=")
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
        r = c.post("/receipts", json={"hold": HOLD, "tx": capture(env)})
        assert r.status_code == 200
        assert c.get("/receipts/" + HOLD).json()["receipt"] == r.json()["receipt"]
        assert c.get("/receipts/1/nope").status_code == 404
        pub = keys.JWK(**info["receiptKey"])
        closed = env.v.store.attestation(7, "task-1")["closed"][0]
        assert receipts.verify(r.json()["receipt"], pub, closed) == {"verified": True}
    finally:
        srv.shutdown()
