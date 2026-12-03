"""The AP2 verifier: checks a presented open~~closed mandate chain against the
grant it is bound to, then signs the attestation AuthorizeAP2 verifies."""

import re

from ap2.sdk.constraints import MandateContext
from ap2.sdk.mandate import MandateClient
from ap2.sdk.payment_mandate_chain import PaymentMandateChain
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey
from jwcrypto.jwk import JWK

from . import attest, mandates, receipts
from .chain import Chain, ChainError, canonical_hash
from .keys import ed25519_public_hex
from .store import Store

# r/behalf validToken: paymentID and ref.
TOKEN = re.compile(r"[A-Za-z0-9_.:-]{1,64}")
# A realm path or address: printable ASCII, no spaces or newlines.
PAYEE = re.compile(r"[\x21-\x7e]{1,256}")


class Refused(Exception):
    def __init__(self, reason: str, detail: str = ""):
        super().__init__(f"{reason}: {detail}" if detail else reason)
        self.reason = reason
        self.detail = detail


class Verifier:
    def __init__(
        self,
        chain: Chain,
        chain_id: str,
        key: Ed25519PrivateKey,
        tap: JWK,
        aud: str,
        store: Store,
        receipt_key: JWK | None = None,
        iss: str = "",
    ):
        self.chain = chain
        self.chain_id = chain_id
        self.key = key
        self.public = ed25519_public_hex(key)
        self.tap = JWK.from_json(tap.export_public())
        self.aud = aud
        self.store = store
        self.receipt_key = receipt_key
        self.iss = iss

    def info(self) -> dict:
        out = {
            "chainId": self.chain_id,
            "realm": self.chain.realm,
            "aud": self.aud,
            "verifierKey": self.public,
        }
        if self.receipt_key is not None:
            out["receiptKey"] = self.receipt_key.export_public(as_dict=True)
        return out

    def attest(self, req: dict) -> dict:
        """req: {grant, payee, amount (ugnot), paymentId, deadline, ref, mandate
        (the open~~closed chain)}. Returns {mandate, closed, attestation, payment}."""
        try:
            gid, amount, deadline = int(req["grant"]), int(req["amount"]), int(req["deadline"])
            payee, pid, ref, chain = (
                req["payee"],
                req["paymentId"],
                req.get("ref", ""),
                req["mandate"],
            )
        except (KeyError, TypeError, ValueError) as e:
            raise Refused("bad_request", f"field {e}") from e
        if not all(isinstance(x, str) for x in (payee, pid, ref, chain)):
            raise Refused("bad_request", "payee, paymentId, ref and mandate are strings")
        if gid <= 0 or amount <= 0 or deadline <= 0 or not PAYEE.fullmatch(payee):
            raise Refused("bad_request", "grant, amount and deadline must be > 0, payee printable")
        if not TOKEN.fullmatch(pid) or (ref and not TOKEN.fullmatch(ref)):
            raise Refused("bad_request", "paymentId and ref are [A-Za-z0-9_.:-]{1,64}")

        try:
            grant = self.chain.grant(gid)
        except ChainError as e:
            raise Refused("unknown_grant", str(e)) from e
        if not grant.get("ap2Mandate"):
            raise Refused("not_bound", f"grant {gid} has no AP2 mandate")
        if grant.get("ap2Verifier") != self.public:
            raise Refused("wrong_verifier", f"grant {gid} trusts another verifier key")
        if grant.get("revoked"):
            raise Refused("revoked", f"grant {gid}")

        try:
            open_tok, closed_seg = mandates.split_chain(chain)
        except ValueError as e:
            raise Refused("invalid_mandate", str(e)) from e
        mandate_hash = mandates.sha256_hex(open_tok)
        if mandate_hash != grant["ap2Mandate"]:
            raise Refused("mandate_mismatch", "open mandate is not the one bound to the grant")
        try:
            payloads = MandateClient().verify(
                token=chain,
                key_or_provider=lambda _t: self.tap,
                expected_aud=self.aud,
                expected_nonce=pid,
            )
            parsed = PaymentMandateChain.parse(payloads)
        except Exception as e:
            raise Refused("invalid_mandate", f"{type(e).__name__}: {e}") from e

        # total_uses=0: the realm enforces recurrence per period; the SDK
        # counts lifetime uses and periodCount may be from a past window.
        ctx = MandateContext(
            total_amount=-(-int(grant["spent"]) // mandates.UGNOT_PER_MINOR),
            total_uses=0,
        )
        violations = parsed.verify(expected_transaction_id=pid, mandate_context=ctx)
        if violations:
            raise Refused("constraint_violation", "; ".join(violations))

        closed = parsed.closed_mandate
        inst = closed.payment_instrument
        if (
            closed.payee.id != payee
            or closed.payment_amount.currency != mandates.CURRENCY
            or closed.payment_amount.amount * mandates.UGNOT_PER_MINOR != amount
            or inst is None
            or inst.id != str(gid)
            or inst.type != mandates.INSTRUMENT_TYPE
        ):
            raise Refused("terms_mismatch", "payee, amount or grant differ from the closed mandate")

        closed_hash = mandates.sha256_hex(closed_seg)
        terms = {"mandate": mandate_hash, "payee": payee, "amount": amount}
        if not self.store.put_attestation(gid, pid, terms, closed_hash):
            raise Refused("payment_id_reused", f"{pid} was attested with other terms")

        p = attest.Payment(
            self.chain_id,
            self.chain.realm,
            gid,
            mandate_hash,
            closed_hash,
            payee,
            amount,
            pid,
            deadline,
            ref,
        )
        return {
            "mandate": mandate_hash,
            "closed": closed_hash,
            "attestation": attest.attest(self.key, p),
            "payment": p.as_json(),
        }

    def receipt(self, hold_id: str, capture_tx: str, authorize_tx: str) -> str:
        """The receipt of a captured hold this verifier attested: authorize_tx
        must carry the hold's AP2Presented event, capture_tx its HoldCaptured."""
        if self.receipt_key is None:
            raise Refused("no_receipts", "verifier has no receipt key")
        if got := self.store.receipt(hold_id):
            return got
        try:
            capture_tx, authorize_tx = canonical_hash(capture_tx), canonical_hash(authorize_tx)
        except ValueError as e:
            raise Refused("bad_request", str(e)) from e
        try:
            hold = self.chain.hold(hold_id)
        except ChainError as e:
            raise Refused("unknown_hold", str(e)) from e
        if hold["state"] != "captured":
            raise Refused("not_captured", f"hold {hold_id} is {hold['state']}")
        rec = self.store.attestation(int(hold["grant"]), hold["paymentId"])
        if rec is None:
            raise Refused("unknown_hold", f"no attestation for hold {hold_id}")
        ev = self._event(authorize_tx, "AP2Presented", hold_id)
        closed = ev and ev["attrs"].get("closed")
        if closed not in rec["closed"] or ev["attrs"].get("mandate") != rec["terms"]["mandate"]:
            raise Refused("bad_authorize_tx", f"{authorize_tx} did not present {hold_id}")
        # Realm payees capture inside their own realm's call: the event, not
        # the tx's function, proves the capture.
        if not self._event(capture_tx, "HoldCaptured", hold_id):
            raise Refused("bad_capture_tx", f"{capture_tx} did not capture {hold_id}")
        jwt = receipts.issue(self.receipt_key, self.iss, closed, hold_id, capture_tx)
        return self.store.put_receipt(hold_id, jwt)

    def _event(self, tx_hash: str, kind: str, hold_id: str) -> dict | None:
        """The realm's kind event for hold_id in committed, successful tx_hash."""
        tx = self.chain.tx(tx_hash)
        if tx is None or tx["error"]:
            return None
        for ev in tx["events"]:
            if (
                ev["type"] == kind
                and ev["pkg_path"] == self.chain.realm
                and ev["attrs"].get("hold") == hold_id
            ):
                return ev
        return None
