"""The attestation behalf.AuthorizeAP2 verifies (holds.gno ap2Message)."""

from dataclasses import asdict, dataclass

from cryptography.exceptions import InvalidSignature
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey, Ed25519PublicKey


@dataclass(frozen=True)
class Payment:
    chain_id: str
    realm: str  # behalf realm path
    grant: int
    mandate: str  # sha256 of the open mandate, lowercase hex, as bound by BindAP2
    closed: str  # sha256 of the closed mandate, lowercase hex
    payee: str
    amount: int  # ugnot
    payment_id: str
    deadline: int  # unix seconds
    ref: str

    def message(self) -> bytes:
        """Exact bytes the realm verifies; fields are newline-separated."""
        fields = [
            "behalf/ap2/v1",
            self.chain_id,
            self.realm,
            str(self.grant),
            self.mandate,
            self.closed,
            self.payee,
            str(self.amount),
            self.payment_id,
            str(self.deadline),
            self.ref,
        ]
        if any("\n" in f for f in fields):
            raise ValueError("ap2: field contains a newline")
        return "\n".join(fields).encode()

    def as_json(self) -> dict:
        d = asdict(self)
        return {
            "chainId": d["chain_id"],
            "realm": d["realm"],
            "grant": d["grant"],
            "mandate": d["mandate"],
            "closed": d["closed"],
            "payee": d["payee"],
            "amount": d["amount"],
            "paymentId": d["payment_id"],
            "deadline": d["deadline"],
            "ref": d["ref"],
        }

    @classmethod
    def from_json(cls, d: dict) -> "Payment":
        return cls(
            d["chainId"],
            d["realm"],
            d["grant"],
            d["mandate"],
            d["closed"],
            d["payee"],
            d["amount"],
            d["paymentId"],
            d["deadline"],
            d["ref"],
        )


def attest(key: Ed25519PrivateKey, p: Payment) -> str:
    """The ed25519 signature of p.message(), lowercase hex."""
    return key.sign(p.message()).hex()


def verify(public_hex: str, p: Payment, attestation: str) -> bool:
    try:
        pub = Ed25519PublicKey.from_public_bytes(bytes.fromhex(public_hex))
        pub.verify(bytes.fromhex(attestation), p.message())
    except (ValueError, InvalidSignature):
        return False
    return True
