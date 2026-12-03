import pytest
from conftest import INFERENCE, NAMES, REALM
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey

from behalf_ap2 import attest, keys, mandates
from behalf_ap2.keys import ed25519_public_hex
from behalf_ap2.verifier import Refused


def refused(env, req) -> str:
    with pytest.raises(Refused) as e:
        env.v.attest(req)
    return e.value.reason


def test_attestation_is_what_the_realm_verifies(env):
    req = env.request()
    got = env.v.attest(req)
    _, closed_seg = mandates.split_chain(req["mandate"])
    p = attest.Payment(
        "dev",
        REALM,
        7,
        mandates.sha256_hex(env.open),
        mandates.sha256_hex(closed_seg),
        INFERENCE,
        100000,
        "task-1",
        1800000000,
        "in:3f2a",
    )
    assert got["closed"] == p.closed and got["mandate"] == p.mandate
    assert got["payment"] == p.as_json()
    assert attest.verify(env.v.public, p, got["attestation"])


def test_same_mandate_two_merchants_both_attested(env):
    # One live presentation per mandate is the realm's rule (mandate_in_use).
    env.v.attest(env.request(payee=INFERENCE, pid="a"))
    env.v.attest(env.request(payee=NAMES, pid="b"))


def test_grant_checks(env):
    assert refused(env, env.request(gid=99)) == "unknown_grant"
    env.chain.grants[7]["ap2Mandate"] = ""
    assert refused(env, env.request()) == "not_bound"
    env.bind(8, "budget=2000000;payees=", verifier=ed25519_public_hex(Ed25519PrivateKey.generate()))
    assert refused(env, env.request(gid=8)) == "wrong_verifier"


def test_open_mandate_must_be_the_bound_one(env):
    other = mandates.issue(env.tap, mandates.open_mandate(7, "budget=9000000;payees=", env.agent))
    assert refused(env, env.request(open=other)) == "mandate_mismatch"


def test_signatures(env):
    rogue = keys.new_p256("rogue")
    forged = mandates.issue(rogue, mandates.open_mandate(7, "budget=2000000;payees=", env.agent))
    env.chain.grants[7]["ap2Mandate"] = mandates.sha256_hex(forged)
    assert refused(env, env.request(open=forged)) == "invalid_mandate"
    env.chain.grants[7]["ap2Mandate"] = mandates.sha256_hex(env.open)
    assert refused(env, env.request(agent=rogue)) == "invalid_mandate"
    assert refused(env, env.request(aud="elsewhere")) == "invalid_mandate"
    # key-binding nonce is the payment id
    req = env.request(pid="p1")
    req["paymentId"] = "p2"
    assert refused(env, req) == "invalid_mandate"


def test_constraints(env):
    assert refused(env, env.request(payee="g1nottheinferencerealm")) == "constraint_violation"
    assert refused(env, env.request(amount=1010000)) == "constraint_violation"
    env.chain.grants[7]["spent"] = 1950000
    assert refused(env, env.request()) == "constraint_violation"


def test_recurrence_is_left_to_the_realm(env):
    # periodCount of a past window at the limit: the realm resets it.
    env.chain.grants[7]["periodCount"] = 3
    assert len(env.v.attest(env.request())["attestation"]) == 128


def test_request_must_match_the_closed_mandate(env):
    req = env.request()
    req["amount"] = 200000
    assert refused(env, req) == "terms_mismatch"
    req = env.request()
    req["payee"] = NAMES
    assert refused(env, req) == "terms_mismatch"


def test_payment_id_bound_to_one_set_of_terms(env):
    first = env.v.attest(env.request())
    again = env.v.attest(env.request())
    assert again["mandate"] == first["mandate"] and again["closed"] != first["closed"]
    assert refused(env, env.request(amount=200000)) == "payment_id_reused"
    assert refused(env, env.request(payee=NAMES)) == "payment_id_reused"


@pytest.mark.parametrize(
    "change",
    [
        {"grant": 0},
        {"paymentId": "a b"},
        {"ref": "x" * 65},
        {"amount": "x"},
        {"payee": 5},
        {"payee": "g1a\nb"},
        {"paymentId": 7},
    ],
)
def test_bad_requests(env, change):
    assert refused(env, env.request() | change) == "bad_request"
