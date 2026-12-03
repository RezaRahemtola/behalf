"""ES256 AP2 Payment Receipts for captured AP2 holds."""

import time

from ap2.sdk.generated.payment_receipt import PaymentReceipt
from ap2.sdk.jwt_helper import create_jwt
from ap2.sdk.receipt_wrapper import ReceiptClient
from jwcrypto.jwk import JWK


def issue(key: JWK, iss: str, closed_hash: str, hold_id: str, capture_tx: str) -> str:
    """payment_id is the hold id; psp_confirmation_id and
    network_confirmation_id are the capture tx hash; reference is the closed
    mandate hash."""
    receipt = PaymentReceipt.model_validate(
        {
            "status": "Success",
            "iss": iss,
            "iat": int(time.time()),
            "reference": closed_hash,
            "payment_id": hold_id,
            "psp_confirmation_id": capture_tx,
            "network_confirmation_id": capture_tx,
        }
    )
    header = {"alg": "ES256", "typ": "JWT"}
    if key.get("kid"):
        header["kid"] = key.get("kid")
    return create_jwt(header, receipt.root.model_dump(mode="json", exclude_none=True), key)


def verify(receipt_jwt: str, issuer: JWK, closed_hash: str) -> dict:
    """The SDK's verify_receipt: {"verified": True} or {"error", "message"}."""
    return ReceiptClient().verify_receipt(
        receipt_jwt, JWK.from_json(issuer.export_public()), lambda ref: ref == closed_hash
    )
