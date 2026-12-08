"""Validate real Pi generation and native resume without credentials or billing.

Usage: python3 tests/smoke_pi_loopback.py ./kasuri
"""

import contextlib
import http.server
import json
import os
from pathlib import Path
import socket
import subprocess
import sys
import tempfile
import threading
import time

from smoke_opencode_loopback import await_value


def run(binary):
    requests = []

    class Model(http.server.BaseHTTPRequestHandler):
        def log_message(self, *_args):
            pass

        def do_POST(self):
            req = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
            requests.append(req)
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.end_headers()
            for delta, finish in (({"role": "assistant", "content": "loopback Pi fixture answer"}, None), ({}, "stop")):
                chunk = {"id": "chatcmpl-pi-fixture", "object": "chat.completion.chunk", "created": int(time.time()), "model": "coder",
                         "choices": [{"index": 0, "delta": delta, "finish_reason": finish}]}
                self.wfile.write(f"data: {json.dumps(chunk)}\n\n".encode())
            self.wfile.write(b"data: [DONE]\n\n")

    with tempfile.TemporaryDirectory() as tmp, http.server.ThreadingHTTPServer(("127.0.0.1", 0), Model) as model:
        root = Path(tmp)
        agent, home = root / "pi", root / "kasuri"
        agent.mkdir(mode=0o700)
        home.mkdir(mode=0o700)
        (agent / "models.json").write_text(json.dumps({"providers": {"fixture": {
            "baseUrl": f"http://127.0.0.1:{model.server_port}/v1", "api": "openai-completions", "apiKey": "fixture",
            "models": [{"id": "coder", "name": "Fixture", "reasoning": True, "contextWindow": 32768, "maxTokens": 8192}],
        }}}))
        env = {"PATH": os.environ["PATH"], "HOME": tmp, "KASURI_HOME": str(home), "PI_CODING_AGENT_DIR": str(agent)}
        worker = threading.Thread(target=model.serve_forever, daemon=True)
        worker.start()
        sock = home / "kasuri.sock"

        @contextlib.contextmanager
        def daemon():
            p = subprocess.Popen([binary, "daemon"], env=env)
            try:
                await_value(sock.is_socket)
                yield
            finally:
                p.terminate()
                p.wait(timeout=12)

        def rpc(method, **params):
            req = {"jsonrpc": "2.0", "id": 1, "method": method, "params": params}
            with socket.socket(socket.AF_UNIX) as conn:
                conn.settimeout(5)
                conn.connect(str(sock))
                conn.sendall(f"{json.dumps(req)}\n".encode())
                with conn.makefile() as src:
                    reply = json.loads(src.readline())
            assert "result" in reply, reply
            return reply["result"]

        def send(thread, key, prompt):
            receipt = rpc("run.send", thread_id=thread, client_msg_id=key, prompt=prompt)

            def finished():
                rows = rpc("thread.timeline", thread_id=thread, after_seq=receipt["seq"])["items"]
                assert not any(i["kind"] == "error" or i["payload"].get("status") == "turn_failed" for i in rows), rows
                return rows if any(i["payload"].get("status") == "turn_completed" for i in rows) else None

            rows = await_value(finished)
            assert any(i["kind"] == "assistant_message" and "loopback Pi fixture answer" in json.dumps(i) for i in rows), rows
            return receipt["seq"]

        try:
            with daemon():
                thread = rpc("thread.create", harness="pi", cwd=tmp, model="fixture/coder", reasoning="off", permission_mode="no_tools")["id"]
                first = send(thread, "first", "FIRST_FIXTURE")
            with daemon():
                assert rpc("thread.list")[0]["state"] == "dormant"
                second = send(thread, "second", "SECOND_FIXTURE")
                assert second > first
            assert len(requests) == 2, len(requests)
            assert all(req["model"] == "coder" for req in requests)
            replay = json.dumps(requests[-1]["messages"])
            assert all(mark in replay for mark in ("FIRST_FIXTURE", "loopback Pi fixture answer", "SECOND_FIXTURE")), replay
            print("PASS: real Pi generated against loopback and resumed native history after daemon restart")
        finally:
            model.shutdown()
            worker.join(timeout=2)


if __name__ == "__main__":
    run(str(Path(sys.argv[1]).resolve()))
