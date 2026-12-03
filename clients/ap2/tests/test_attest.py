import dataclasses
import json
from pathlib import Path

from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey

from behalf_ap2 import attest
from behalf_ap2.keys import ed25519_public_hex

GOLDEN = Path(__file__).parents[3] / "bridge/internal/ap2/testdata/attestation-v1.json"


def golden():
    g = json.loads(GOLDEN.read_text())
    return g, Ed25519PrivateKey.from_private_bytes(bytes.fromhex(g["seed"]))


def test_golden_vector_byte_for_byte():
    g, key = golden()
    p = attest.Payment.from_json(g["payment"])
    assert ed25519_public_hex(key) == g["publicKey"]
    assert p.message() == g["message"].encode()
    assert attest.attest(key, p) == g["attestation"]
    assert attest.verify(g["publicKey"], p, g["attestation"])
    assert p.as_json() == g["payment"]


def test_any_change_breaks_the_attestation():
    g, _ = golden()
    p = attest.Payment.from_json(g["payment"])
    for change in [
        {"chain_id": "onyx-1"},
        {"realm": p.realm + "x"},
        {"grant": p.grant + 1},
        {"mandate": p.closed},
        {"closed": p.mandate},
        {"payee": "g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5"},
        {"amount": p.amount + 1},
        {"payment_id": "task-2"},
        {"deadline": p.deadline + 1},
        {"ref": ""},
    ]:
        assert not attest.verify(g["publicKey"], dataclasses.replace(p, **change), g["attestation"])
    assert not attest.verify(g["publicKey"], p, g["attestation"][:126])
    other = ed25519_public_hex(Ed25519PrivateKey.generate())
    assert not attest.verify(other, p, g["attestation"])


def test_newline_refused():
    g, key = golden()
    p = dataclasses.replace(attest.Payment.from_json(g["payment"]), ref="a\nb")
    try:
        attest.attest(key, p)
    except ValueError:
        return
    raise AssertionError("newline accepted")
