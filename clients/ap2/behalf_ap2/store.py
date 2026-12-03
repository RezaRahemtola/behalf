"""Verifier state: attested payments and issued receipts, in one JSON file."""

import copy
import json
import os
import threading


class Store:
    def __init__(self, path: str | None):
        self.path = path
        self.lock = threading.Lock()
        self.data = {"attestations": {}, "receipts": {}}
        if path and os.path.exists(path):
            with open(path) as f:
                self.data = json.load(f)

    def _save(self) -> None:
        if not self.path:
            return
        tmp = self.path + ".tmp"
        fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
        with os.fdopen(fd, "w") as f:
            json.dump(self.data, f, indent=1)
            f.flush()
            os.fsync(f.fileno())
        os.replace(tmp, self.path)

    def attestation(self, grant: int, payment_id: str) -> dict | None:
        with self.lock:
            return copy.deepcopy(self.data["attestations"].get(f"{grant}/{payment_id}"))

    def put_attestation(self, grant: int, payment_id: str, terms: dict, closed: str) -> bool:
        """Records closed for (grant, payment_id); False when the pair was
        attested with other terms."""
        with self.lock:
            rec = self.data["attestations"].setdefault(
                f"{grant}/{payment_id}", {"terms": terms, "closed": []}
            )
            if rec["terms"] != terms:
                return False
            if closed not in rec["closed"]:
                rec["closed"].append(closed)
                self._save()
            return True

    def receipt(self, hold_id: str) -> str | None:
        with self.lock:
            return self.data["receipts"].get(hold_id)

    def put_receipt(self, hold_id: str, jwt: str) -> str:
        with self.lock:
            cur = self.data["receipts"].setdefault(hold_id, jwt)
            if cur == jwt:
                self._save()
            return cur
