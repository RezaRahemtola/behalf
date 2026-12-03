"""Key files: P-256 JWKs (TAP, agent, receipts) and the verifier's ed25519 seed."""

import json
import os
import stat

from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey
from cryptography.hazmat.primitives.serialization import Encoding, PublicFormat
from jwcrypto.jwk import JWK


def read_secret(path: str) -> bytes:
    """Reads a secret file, refusing one that group or others can access."""
    mode = stat.S_IMODE(os.stat(path).st_mode)
    if mode & 0o077:
        raise PermissionError(f"{path}: mode {mode:o}, want 0600")
    with open(path, "rb") as f:
        return f.read()


def write_secret(path: str, data: bytes) -> None:
    """Creates path with mode 0600; never overwrites."""
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "wb") as f:
        f.write(data)


def new_p256(kid: str) -> JWK:
    return JWK.generate(kty="EC", crv="P-256", kid=kid)


def load_p256(path: str) -> JWK:
    """A private P-256 JWK from a 0600 file."""
    key = JWK.from_json(read_secret(path))
    if key.get("crv") != "P-256" or not key.has_private:
        raise ValueError(f"{path}: not a private P-256 JWK")
    return key


def load_public(path: str) -> JWK:
    with open(path, "rb") as f:
        key = JWK.from_json(f.read())
    if key.get("crv") != "P-256":
        raise ValueError(f"{path}: not a P-256 JWK")
    return JWK.from_json(key.export_public())


def public_dict(key: JWK) -> dict:
    return json.loads(key.export_public())


def new_ed25519_seed() -> bytes:
    return Ed25519PrivateKey.generate().private_bytes_raw()


def load_ed25519(path: str) -> Ed25519PrivateKey:
    """The verifier key: a 0600 file holding the 32-byte seed as hex."""
    seed = bytes.fromhex(read_secret(path).decode().strip())
    if len(seed) != 32:
        raise ValueError(f"{path}: want a 32-byte hex seed")
    return Ed25519PrivateKey.from_private_bytes(seed)


def ed25519_public_hex(key: Ed25519PrivateKey) -> str:
    return key.public_key().public_bytes(Encoding.Raw, PublicFormat.Raw).hex()
