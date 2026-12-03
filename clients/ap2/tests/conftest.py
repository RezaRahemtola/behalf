import pytest
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey

from behalf_ap2 import keys, mandates
from behalf_ap2.chain import ChainError
from behalf_ap2.store import Store
from behalf_ap2.verifier import Verifier

REALM = "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/behalf/v0"
INFERENCE = "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/inference/v0"
NAMES = "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/names/v0"
RULES = f"budget=2000000;max=1000000;payees={INFERENCE},{NAMES};period=day;recurrence=3"
AUD = "test-verifier"


class FakeChain:
    realm = REALM

    def __init__(self):
        self.grants, self.holds, self.txs = {}, {}, {}

    def grant(self, gid):
        if gid not in self.grants:
            raise ChainError(f"grant {gid} not found")
        return self.grants[gid]

    def hold(self, hold_id):
        if hold_id not in self.holds:
            raise ChainError(f"hold {hold_id} not found")
        return self.holds[hold_id]

    def tx(self, h):
        return self.txs.get(h)


class Env:
    def __init__(self):
        self.tap = keys.new_p256("tap")
        self.agent = keys.new_p256("agent")
        self.vkey = Ed25519PrivateKey.generate()
        self.receipt_key = keys.new_p256("receipts")
        self.chain = FakeChain()
        self.v = Verifier(
            self.chain, "dev", self.vkey, self.tap, AUD, Store(None), self.receipt_key, "test"
        )
        self.open = self.bind(7, RULES)

    def bind(self, gid, rules, verifier=None):
        tok = mandates.issue(self.tap, mandates.open_mandate(gid, rules, self.agent))
        self.chain.grants[gid] = {
            "id": gid,
            "rules": rules,
            "spent": 0,
            "periodCount": 0,
            "revoked": False,
            "ap2Mandate": mandates.sha256_hex(tok),
            "ap2Verifier": verifier or self.v.public,
            "ap2Live": "",
        }
        return tok

    def chain_for(self, gid=7, payee=INFERENCE, amount=100000, pid="task-1", **kw):
        closed = mandates.closed_mandate(gid, payee, amount, pid)
        return mandates.present(
            kw.get("agent", self.agent), kw.get("open", self.open), closed, kw.get("aud", AUD)
        )

    def request(self, gid=7, payee=INFERENCE, amount=100000, pid="task-1", **kw):
        return {
            "grant": gid,
            "payee": payee,
            "amount": amount,
            "paymentId": pid,
            "deadline": 1800000000,
            "ref": "in:3f2a",
            "mandate": kw.pop("mandate", None) or self.chain_for(gid, payee, amount, pid, **kw),
        }


@pytest.fixture
def env():
    return Env()
