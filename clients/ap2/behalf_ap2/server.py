"""Verifier HTTP API.

GET  /info                      chain, realm, aud, verifier key, receipt key
POST /attest                    Verifier.attest body -> attestation
POST /receipts {hold, tx[, authorizeTx]}  receipt for a captured hold
GET  /receipts/<hold id>        a receipt already issued
"""

import json
import logging
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from .verifier import Refused, Verifier

log = logging.getLogger(__name__)
MAX_BODY = 64 * 1024
STATUS = {
    "bad_request": 400,
    "too_large": 413,
    "unknown_grant": 404,
    "unknown_hold": 404,
    "no_receipts": 404,
}
# Seconds a connection may stay idle mid-request.
TIMEOUT = 10


def make_server(v: Verifier, host: str, port: int) -> ThreadingHTTPServer:
    class Handler(BaseHTTPRequestHandler):
        timeout = TIMEOUT

        def _send(self, code: int, body: dict) -> None:
            bz = json.dumps(body).encode()
            self.send_response(code)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(bz)))
            self.end_headers()
            self.wfile.write(bz)

        def _refused(self, e: Refused) -> None:
            self._send(STATUS.get(e.reason, 422), {"error": e.reason, "message": e.detail})

        def _body(self) -> dict:
            raw = self.headers.get("Content-Length")
            if raw is None or not raw.isascii() or not raw.isdigit():
                raise Refused("bad_request", "Content-Length required")
            n = int(raw)
            if n > MAX_BODY:
                raise Refused("too_large", f"body over {MAX_BODY} bytes")
            data = self.rfile.read(n)
            if len(data) != n:
                raise Refused("bad_request", "body shorter than Content-Length")
            try:
                body = json.loads(data)
            except json.JSONDecodeError as e:
                raise Refused("bad_request", f"json: {e}") from e
            if not isinstance(body, dict):
                raise Refused("bad_request", "body is not an object")
            return body

        def do_GET(self) -> None:
            if self.path == "/info":
                return self._send(200, v.info())
            if self.path.startswith("/receipts/"):
                got = v.store.receipt(self.path.removeprefix("/receipts/"))
                if got:
                    return self._send(200, {"receipt": got})
            self._send(404, {"error": "not_found"})

        def do_POST(self) -> None:
            try:
                if self.path == "/attest":
                    return self._send(200, v.attest(self._body()))
                if self.path == "/receipts":
                    body = self._body()
                    hold, tx = body.get("hold"), body.get("tx")
                    if not isinstance(hold, str) or not isinstance(tx, str):
                        raise Refused("bad_request", "hold and tx are strings")
                    auth = body.get("authorizeTx", "")
                    if not isinstance(auth, str):
                        raise Refused("bad_request", "authorizeTx is a string")
                    return self._send(200, {"receipt": v.receipt(hold, tx, auth)})
            except Refused as e:
                return self._refused(e)
            except Exception:
                log.exception("request %s", self.path)
                return self._send(500, {"error": "internal"})
            self._send(404, {"error": "not_found"})

        def log_message(self, fmt: str, *args) -> None:
            log.info("%s " + fmt, self.address_string(), *args)

    return ThreadingHTTPServer((host, port), Handler)
