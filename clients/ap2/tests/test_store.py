import os
import stat

from behalf_ap2.store import Store


def test_store_persists_and_hands_out_copies(tmp_path):
    path = str(tmp_path / "state.json")
    s = Store(path)
    terms = {"mandate": "m", "payee": "p", "amount": 1}
    assert s.put_attestation(7, "a", terms, "c1")
    s.attestation(7, "a")["closed"].append("forged")
    assert s.attestation(7, "a")["closed"] == ["c1"]
    assert not s.put_attestation(7, "a", {**terms, "amount": 2}, "c2")
    s.put_receipt("7/a", "jwt")
    assert stat.S_IMODE(os.stat(path).st_mode) == 0o600
    again = Store(path)
    assert again.attestation(7, "a")["closed"] == ["c1"] and again.receipt("7/a") == "jwt"
