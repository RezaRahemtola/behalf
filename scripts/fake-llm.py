#!/usr/bin/env python3
"""Deterministic OpenAI-compatible chat endpoint for local demos and tests:
POST /v1/chat/completions answers "answer: <last user message>". A prompt
containing "upstream-down" gets a 503.

    fake-llm.py [HOST:PORT]   (default 127.0.0.1:8091)
"""

import json
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer


class Handler(BaseHTTPRequestHandler):
    def do_POST(self):
        if self.path != "/v1/chat/completions":
            self.send_error(404)
            return
        try:
            req = json.loads(self.rfile.read(int(self.headers.get("Content-Length", 0))))
            prompt = req["messages"][-1]["content"]
        except (ValueError, KeyError, IndexError, TypeError):
            self.send_error(400)
            return
        if "upstream-down" in prompt:
            self.send_error(503, "overloaded")
            return
        body = json.dumps(
            {"choices": [{"message": {"role": "assistant", "content": f"answer: {prompt}"}}]}
        ).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, fmt, *args):
        sys.stderr.write("fake-llm: " + fmt % args + "\n")


if __name__ == "__main__":
    host, _, port = (sys.argv[1] if len(sys.argv) > 1 else "127.0.0.1:8091").rpartition(":")
    ThreadingHTTPServer((host, int(port)), Handler).serve_forever()
