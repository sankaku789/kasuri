"""Run real OpenCode 2 turns against a non-billing loopback fixture.

Usage: python3 tests/smoke_opencode_loopback.py ./kasuri
"""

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


def await_value(find, timeout=20):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        value = find()
        if value:
            return value
        time.sleep(0.05)
    raise AssertionError("timed out waiting for fixture")


def run(binary):
    ready, release = threading.Event(), threading.Event()
    first_tool = []
    outcomes = {}

    class Model(http.server.BaseHTTPRequestHandler):
        def log_message(self, *_args):
            pass

        def do_POST(self):
            request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
            messages = request.get("messages", [])
            second = any("FOREIGN_FIXTURE" in json.dumps(m) for m in messages if m.get("role") == "user")
            names = [tool["function"]["name"] for tool in request.get("tools", []) if "function" in tool]
            results = [m["content"] for m in messages if m.get("role") == "tool"]
            if results:
                outcomes[second] = json.dumps(results)
                if not second:
                    ready.set()
                    release.wait(20)
                delta = {"role": "assistant", "content": "loopback fixture complete"}
                finish = "stop"
            else:
                if not second:
                    first_tool.extend(name for name in names if name.startswith("kasuri-") and name.endswith("_list_harnesses"))
                if not first_tool or first_tool[0] not in names:
                    self.send_error(400, "registration not visible in fixture")
                    return
                delta = {"role": "assistant", "tool_calls": [{"index": 0, "id": "call_fixture", "type": "function", "function": {"name": first_tool[0], "arguments": "{}"}}]}
                finish = "tool_calls"
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.end_headers()
            for choice in ({"index": 0, "delta": delta, "finish_reason": None}, {"index": 0, "delta": {}, "finish_reason": finish}):
                frame = {"id": "chatcmpl-fixture", "object": "chat.completion.chunk", "created": int(time.time()), "model": "coder", "choices": [choice]}
                self.wfile.write(f"data: {json.dumps(frame)}\n\n".encode())
            self.wfile.write(b"data: [DONE]\n\n")

    with tempfile.TemporaryDirectory() as tmp, http.server.ThreadingHTTPServer(("127.0.0.1", 0), Model) as model:
        root = Path(tmp)
        config_dir = root / "config" / "opencode"
        config_dir.mkdir(parents=True)
        state = root / "kasuri"
        state.mkdir(mode=0o700)
        port = model.server_port
        config = {
            "model": "fixture/coder",
            "providers": {"fixture": {
                "name": "Local fixture",
                "package": "@opencode/ai/providers/openai-compatible",
                "settings": {"baseURL": f"http://127.0.0.1:{port}/v1"},
                "models": {"coder": {"modelID": "coder", "capabilities": {"tools": True, "input": ["text"], "output": ["text"]},
                                      "limit": {"context": 32768, "output": 8192}}},
            }},
        }
        (config_dir / "opencode.json").write_text(json.dumps(config))
        env = {"PATH": os.environ["PATH"], "HOME": tmp, "KASURI_HOME": str(state)}
        for name in ("CONFIG", "STATE", "DATA", "CACHE"):
            env[f"XDG_{name}_HOME"] = str(root / name.lower())
        worker = threading.Thread(target=model.serve_forever, daemon=True)
        worker.start()
        with subprocess.Popen([binary, "daemon"], env=env) as daemon:
            def rpc(method, **params):
                req = {"jsonrpc": "2.0", "id": 1, "method": method, "params": params}
                with socket.socket(socket.AF_UNIX) as conn:
                    conn.settimeout(5)
                    conn.connect(str(state / "kasuri.sock"))
                    conn.sendall(f"{json.dumps(req)}\n".encode())
                    with conn.makefile() as reader:
                        response = json.loads(reader.readline())
                assert "result" in response, response
                return response["result"]

            def start(prompt):
                thread = rpc("thread.create", harness="opencode", cwd=tmp, model="fixture/coder")
                rpc("run.send", thread_id=thread["id"], client_msg_id="fixture", prompt=prompt)
                return thread["id"]

            def completed(thread):
                items = rpc("thread.timeline", thread_id=thread)["items"]
                failed = [i for i in items if i["kind"] == "error" or i["payload"].get("status") == "turn_failed"]
                assert not failed, failed
                return any(i["kind"] == "status" and i["payload"].get("status") == "turn_completed" for i in items)

            try:
                await_value((state / "kasuri.sock").is_socket)
                first = start("OWN_FIXTURE")
                assert ready.wait(20), "own MCP call did not reach the mock model"
                assert "native_resume" in outcomes[False], outcomes[False]
                second = start("FOREIGN_FIXTURE")
                await_value(lambda: completed(second))
                assert "invalid or inactive session token" in outcomes[True], outcomes[True]
                release.set()
                await_value(lambda: completed(first))
                print("PASS: own OpenCode MCP call succeeds; another live session cannot use that registration")
            finally:
                release.set()
                daemon.terminate()
                daemon.wait(timeout=12)
                model.shutdown()
                worker.join(timeout=2)


if __name__ == "__main__":
    run(str(Path(sys.argv[1]).resolve()))
