import json
import os
import stat

import httpx
import pytest
from conftest import AUD, INFERENCE, REALM

import cli
from behalf_ap2 import keys


@pytest.fixture
def agent(env, tmp_path):
    keys.write_secret(str(tmp_path / "agent.jwk"), env.agent.export_private().encode())
    (tmp_path / "open.sdjwt").write_text(env.open)
    # A behalfd stand-in recording its args.
    fake = tmp_path / "behalfd"
    fake.write_text(
        "#!/bin/sh\n"
        f'echo "$@" > {tmp_path}/args\n'
        'echo \'{"result":"ok:7/task-1","hold":"7/task-1","tx":"T"}\'\n'
    )
    fake.chmod(fake.stat().st_mode | stat.S_IXUSR)
    return tmp_path


def args(tmp, **over):
    a = [
        "pay", "--escrow", REALM, "--agent-key", str(tmp / "agent.jwk"),
        "--open", str(tmp / "open.sdjwt"), "--grant", "7", "--payee", INFERENCE,
        "--amount", "100000", "--payment-id", "task-1", "--deadline", "1800000000",
        "--ref", "in:3f2a", "--verifier", "http://verifier", "--session-key", "s.json",
        "--behalfd", str(tmp / "behalfd"),
    ]  # fmt: skip
    for k, v in over.items():
        a[a.index("--" + k.replace("_", "-")) + 1] = v
    return a


def run(env, monkeypatch, capsys, argv, tamper=None, realm=REALM):
    def handle(req):
        if req.url.path == "/info":
            return httpx.Response(200, json={**env.v.info(), "realm": realm})
        att = env.v.attest(json.loads(req.content))
        if tamper:
            tamper(att)
        return httpx.Response(200, json=att)

    real = httpx.Client
    monkeypatch.setattr(
        cli.httpx, "Client", lambda **kw: real(transport=httpx.MockTransport(handle), **kw)
    )
    code = cli.main(argv)
    return code, json.loads(capsys.readouterr().out)


def test_pay_sends_the_attested_payment(env, agent, monkeypatch, capsys):
    code, got = run(env, monkeypatch, capsys, args(agent))
    assert code == 0 and got["hold"] == "7/task-1"
    sent = (agent / "args").read_text().split()
    assert sent[sent.index("-escrow") + 1] == REALM
    assert sent[sent.index("-closed") + 1] == got["closed"]
    assert env.v.aud == AUD


@pytest.mark.parametrize(
    "field,value",
    [
        ("payee", "g1other"),
        ("amount", 200000),
        ("paymentId", "task-2"),
        ("deadline", 1),
        ("ref", ""),
        ("grant", 8),
        ("closed", "00" * 32),
        ("mandate", "00" * 32),
        ("realm", REALM + "x"),
    ],
)
def test_pay_refuses_an_attestation_for_other_terms(env, agent, monkeypatch, capsys, field, value):
    code, got = run(
        env,
        monkeypatch,
        capsys,
        args(agent),
        tamper=lambda a: a["payment"].__setitem__(field, value),
    )
    assert code == 1 and got["refused"]["error"] == "attestation_mismatch"
    assert not os.path.exists(agent / "args")


def test_pay_refuses_a_verifier_for_another_realm(env, agent, monkeypatch, capsys):
    code, got = run(env, monkeypatch, capsys, args(agent), realm=REALM + "x")
    assert code == 1 and got["refused"]["error"] == "wrong_realm"
    assert not os.path.exists(agent / "args")
