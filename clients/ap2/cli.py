"""behalf-ap2: AP2 mandates for Behalf grants.

keygen p256|ed25519 -o FILE    new key (0600); prints the public key
issue                          TAP: open mandate for a grant + the owner's BindAP2 command
present                        agent: open~~closed chain for one payment
pay                            agent: present, get an attestation, AuthorizeAP2 on chain
serve                          verifier HTTP API (behalf_ap2/server.py)
receipt                        ask the verifier for a captured hold's receipt
verify-receipt                 verify a receipt with the AP2 SDK
"""

import argparse
import json
import logging
import shlex
import subprocess
import sys

import httpx
from jwcrypto.jwk import JWK

from behalf_ap2 import keys, mandates, receipts
from behalf_ap2.chain import Chain
from behalf_ap2.server import make_server
from behalf_ap2.store import Store
from behalf_ap2.verifier import Verifier

ESCROW = "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/behalf/v0"
RPC = "http://127.0.0.1:26657"


def out(obj) -> None:
    print(obj if isinstance(obj, str) else json.dumps(obj, indent=1))


def cmd_keygen(a) -> int:
    if a.kind == "p256":
        k = keys.new_p256(a.kid)
        keys.write_secret(a.out, k.export_private().encode())
        with open(a.out + ".pub", "x") as f:
            f.write(k.export_public())
        out(keys.public_dict(k))
    else:
        seed = keys.new_ed25519_seed()
        keys.write_secret(a.out, seed.hex().encode() + b"\n")
        out(keys.ed25519_public_hex(keys.load_ed25519(a.out)))
    return 0


def cmd_issue(a) -> int:
    chain = Chain(a.rpc, a.escrow)
    rules = a.rules
    if rules is None:
        g = chain.grant(a.grant)
        if g.get("ap2Mandate"):
            print(f"grant {a.grant} is already bound to {g['ap2Mandate']}", file=sys.stderr)
            return 1
        rules = g["rules"]
    m = mandates.open_mandate(a.grant, rules, keys.load_public(a.agent_pub))
    tok = mandates.issue(keys.load_p256(a.tap_key), m)
    with open(a.out, "x") as f:
        f.write(tok)
    h = mandates.sha256_hex(tok)
    bind = [
        "gnokey", "maketx", "call", "-pkgpath", a.escrow, "-func", "BindAP2",
        "-args", str(a.grant), "-args", h, "-args", a.verifier_key,
        "-gas-fee", "1000000ugnot", "-gas-wanted", "20000000", "-broadcast",
        "-chainid", a.chain_id, "-remote", a.rpc, "<owner key>",
    ]  # fmt: skip
    out({"mandateHash": h, "verifierKey": a.verifier_key, "bindAP2": shlex.join(bind)})
    return 0


def read(path: str) -> str:
    with open(path) as f:
        return f.read().strip()


def present_chain(a, aud: str) -> str:
    closed = mandates.closed_mandate(a.grant, a.payee, a.amount, a.payment_id)
    return mandates.present(keys.load_p256(a.agent_key), read(a.open), closed, aud)


def cmd_present(a) -> int:
    out(present_chain(a, a.aud))
    return 0


def check_attestation(a, chain: str, att: dict) -> str:
    """Why att does not attest exactly the requested payment, or ""."""
    open_tok, closed_seg = mandates.split_chain(chain)
    want = {
        "realm": a.escrow,
        "grant": a.grant,
        "mandate": mandates.sha256_hex(open_tok),
        "closed": mandates.sha256_hex(closed_seg),
        "payee": a.payee,
        "amount": a.amount,
        "paymentId": a.payment_id,
        "deadline": a.deadline,
        "ref": a.ref,
    }
    got = att.get("payment") or {}
    for k, v in want.items():
        if got.get(k) != v:
            return f"attested {k} {got.get(k)!r}, requested {v!r}"
    if att.get("closed") != want["closed"] or att.get("mandate") != want["mandate"]:
        return "attestation hashes differ from its payment"
    return ""


def cmd_pay(a) -> int:
    v = httpx.Client(base_url=a.verifier, timeout=30)
    info = v.get("/info").raise_for_status().json()
    if info.get("realm") != a.escrow:
        out(
            {
                "refused": {
                    "error": "wrong_realm",
                    "message": f"verifier attests for {info.get('realm')}",
                }
            }
        )
        return 1
    chain = present_chain(a, info["aud"])
    r = v.post(
        "/attest",
        json={
            "grant": a.grant,
            "payee": a.payee,
            "amount": a.amount,
            "paymentId": a.payment_id,
            "deadline": a.deadline,
            "ref": a.ref,
            "mandate": chain,
        },
    )
    if r.status_code != 200:
        out({"refused": r.json()})
        return 1
    att = r.json()
    if why := check_attestation(a, chain, att):
        out({"refused": {"error": "attestation_mismatch", "message": why}})
        return 1
    p = subprocess.run(
        [
            a.behalfd, "ap2-authorize", "-rpc", a.rpc, "-key", a.session_key,
            "-escrow", a.escrow, "-grant", str(a.grant), "-payee", a.payee,
            "-amount", str(a.amount), "-payment-id", a.payment_id,
            "-deadline", str(a.deadline), "-ref", a.ref,
            "-closed", att["closed"], "-attestation", att["attestation"],
        ],
        check=False,
        capture_output=True,
        text=True,
    )  # fmt: skip
    if p.returncode == 2:
        print(p.stderr, file=sys.stderr, end="")
        return 2
    res = json.loads(p.stdout)
    out({**res, "mandate": att["mandate"], "closed": att["closed"]})
    return p.returncode


def cmd_serve(a) -> int:
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(message)s")
    logging.getLogger("httpx").setLevel(logging.WARNING)
    chain = Chain(a.rpc, a.escrow)
    v = Verifier(
        chain,
        a.chain_id or chain.chain_id(),
        keys.load_ed25519(a.verifier_key),
        keys.load_public(a.tap_pub),
        a.aud,
        Store(a.state),
        keys.load_p256(a.receipt_key) if a.receipt_key else None,
        a.iss,
    )
    host, _, port = a.listen.rpartition(":")
    srv = make_server(v, host, int(port))
    print(f"verifier {v.public} listening on http://{a.listen}", flush=True)
    try:
        srv.serve_forever()
    except KeyboardInterrupt:
        pass
    return 0


def cmd_receipt(a) -> int:
    r = httpx.post(
        a.verifier.rstrip("/") + "/receipts",
        json={"hold": a.hold, "tx": a.tx, "authorizeTx": a.authorize_tx},
    )
    if r.status_code != 200:
        out({"refused": r.json()})
        return 1
    out(r.json()["receipt"])
    return 0


def cmd_verify_receipt(a) -> int:
    if a.issuer_pub:
        pub = keys.load_public(a.issuer_pub)
    else:
        info = httpx.get(a.verifier.rstrip("/") + "/info").raise_for_status().json()
        pub = JWK(**info["receiptKey"])
    res = receipts.verify(a.receipt, pub, a.closed)
    out(dict(res))
    return 0 if res.get("verified") else 1


def main(argv=None) -> int:
    ap = argparse.ArgumentParser(prog="behalf-ap2", description=__doc__.split("\n")[0])
    sub = ap.add_subparsers(dest="cmd", required=True)

    k = sub.add_parser("keygen")
    k.add_argument("kind", choices=["p256", "ed25519"])
    k.add_argument("-o", "--out", required=True)
    k.add_argument("--kid", default="behalf-ap2")
    k.set_defaults(fn=cmd_keygen)

    def chain_args(p):
        p.add_argument("--rpc", default=RPC)
        p.add_argument("--escrow", default=ESCROW, help="Behalf realm path")

    def payment_args(p):
        p.add_argument("--agent-key", required=True, help="agent P-256 JWK (the mandate's cnf)")
        p.add_argument("--open", required=True, help="open mandate file (issue -o)")
        p.add_argument("--grant", type=int, required=True)
        p.add_argument("--payee", required=True)
        p.add_argument("--amount", type=int, required=True, help="ugnot, a multiple of 10000")
        p.add_argument("--payment-id", required=True)

    i = sub.add_parser("issue")
    chain_args(i)
    i.add_argument("--tap-key", required=True, help="Trusted Agent Provider P-256 JWK")
    i.add_argument("--agent-pub", required=True, help="agent public JWK")
    i.add_argument("--grant", type=int, required=True)
    i.add_argument("--rules", help="grant rules (default: read GetGrant)")
    i.add_argument("--verifier-key", required=True, help="verifier ed25519 public key, hex")
    i.add_argument("--chain-id", default="dev")
    i.add_argument("-o", "--out", required=True)
    i.set_defaults(fn=cmd_issue)

    p = sub.add_parser("present")
    payment_args(p)
    p.add_argument("--aud", required=True, help="verifier audience (GET /info aud)")
    p.set_defaults(fn=cmd_present)

    y = sub.add_parser("pay")
    chain_args(y)
    payment_args(y)
    y.add_argument("--deadline", type=int, required=True)
    y.add_argument("--ref", default="")
    y.add_argument("--verifier", required=True, help="verifier base URL")
    y.add_argument("--session-key", required=True, help="behalfd session key file")
    y.add_argument("--behalfd", default="behalfd")
    y.set_defaults(fn=cmd_pay)

    s = sub.add_parser("serve")
    chain_args(s)
    s.add_argument("--verifier-key", required=True, help="ed25519 seed file (0600)")
    s.add_argument("--tap-pub", required=True, help="trusted TAP public JWK")
    s.add_argument("--receipt-key", help="P-256 JWK signing receipts (0600)")
    s.add_argument("--chain-id", help="default: the node's")
    s.add_argument("--aud", default="behalf-ap2-verifier")
    s.add_argument("--iss", default="behalf-ap2-verifier")
    s.add_argument("--state", help="JSON state file")
    s.add_argument("--listen", default="127.0.0.1:8403")
    s.set_defaults(fn=cmd_serve)

    r = sub.add_parser("receipt")
    r.add_argument("--verifier", required=True)
    r.add_argument("--hold", required=True)
    r.add_argument("--tx", required=True, help="capture tx hash (base64)")
    r.add_argument("--authorize-tx", default="", help="AuthorizeAP2 tx hash, if presented twice")
    r.set_defaults(fn=cmd_receipt)

    w = sub.add_parser("verify-receipt")
    g = w.add_mutually_exclusive_group(required=True)
    g.add_argument("--issuer-pub", help="receipt issuer public JWK file")
    g.add_argument("--verifier", help="fetch the receipt key from the verifier's /info")
    w.add_argument("--closed", required=True, help="closed mandate hash you presented")
    w.add_argument("receipt")
    w.set_defaults(fn=cmd_verify_receipt)

    a = ap.parse_args(argv)
    return a.fn(a)


if __name__ == "__main__":
    sys.exit(main())
