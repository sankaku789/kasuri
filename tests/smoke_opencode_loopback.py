"""Run real OpenCode 2 and Pi delegation against a non-billing loopback fixture.

Usage: python3 tests/smoke_opencode_loopback.py ./kasuri
"""

import http.server
import json
import os
from pathlib import Path
import re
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
    skill_results = []
    reads = []
    pi_tools = []

    class Model(http.server.BaseHTTPRequestHandler):
        def log_message(self, *_args):
            pass

        def do_POST(self):
            request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
            messages = request.get("messages", [])
            second = any("FOREIGN_FIXTURE" in json.dumps(m) for m in messages if m.get("role") == "user")
            names = [tool["function"]["name"] for tool in request.get("tools", []) if "function" in tool]
            results = [m["content"] for m in messages if m.get("role") == "tool"]
            if request.get("model") == "pi-coder":
                pi_tools.append(set(names))
                if results:
                    reads.extend(results)
                    delta = {"role": "assistant", "content": "Pi read complete"}
                    finish = "stop"
                else:
                    delta = {"role": "assistant", "tool_calls": [{"index": 0, "id": "call_pi_read", "type": "function", "function": {"name": "read", "arguments": json.dumps({"path": "sample.txt"})}}]}
                    finish = "tool_calls"
            elif any("READ_ONLY_FIXTURE" in str(m) for m in messages):
                if results:
                    reads.extend(results)
                    delta = {"role": "assistant", "content": "OpenCode read complete"}
                    finish = "stop"
                else:
                    delta = {"role": "assistant", "tool_calls": [{"index": 0, "id": "call_read", "type": "function", "function": {"name": "read", "arguments": json.dumps({"path": str(root / "sample.txt")})}}]}
                    finish = "tool_calls"
            elif any("SKILL_FIXTURE" in str(m) for m in messages):
                if results:
                    skill_results.extend(results)
                    delta = {"role": "assistant", "content": "skill check complete"}
                    finish = "stop"
                else:
                    delta = {"role": "assistant", "tool_calls": [{"index": 0, "id": "call_denied", "type": "function", "function": {"name": "skill", "arguments": json.dumps({"id": "fixture"})}}]}
                    finish = "tool_calls"
            elif results:
                outcomes[second] = json.dumps(results)
                if not second:
                    ready.set()
                    release.wait(20)
                delta = {"role": "assistant", "content": "loopback fixture complete"}
                finish = "stop"
            else:
                # OpenCode 2.4.5+ can list only the namespace, without tool signatures.
                prompt = "\n".join(str(m["content"]) for m in messages)
                catalog = re.findall(r'tools\["(kasuri-[\w-]+)"\]\.list_harnesses', prompt)
                if not catalog:
                    catalog = re.findall(r'(?m)^\s*- (kasuri-[\w-]+) \(\d+ tools?\b', prompt)
                if not catalog or "execute" not in names:
                    self.send_error(400, "registration not visible in fixture")
                    return
                if not second:
                    first_tool.extend(catalog)
                code = f'return await tools["{first_tool[0]}"].list_harnesses()'
                if not second:
                    code = f'const k = tools["{first_tool[0]}"];' + """
                        const catalog = await k.list_models({harness: "pi"});
                        const child = await k.delegate_task({
                            harness: "pi", model: catalog.models[0].id, reasoning: "medium",
                            permission_mode: "read_only", prompt: "Read sample.txt",
                            handoff: {goal: "Inspect", summary: "Read the fixture"}
                        });
                        return {catalog, child, harnesses: await k.list_harnesses()};
                    """
                delta = {"role": "assistant", "tool_calls": [{"index": 0, "id": "call_fixture", "type": "function", "function": {"name": "execute", "arguments": json.dumps({"code": code})}}]}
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
        skill = config_dir / "skills" / "fixture"
        skill.mkdir(parents=True)
        (skill / "SKILL.md").write_text("---\nname: fixture\ndescription: test\n---\nPRIVATE_MARKER\n")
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
        agent = root / "pi"
        agent.mkdir(mode=0o700)
        env["PI_CODING_AGENT_DIR"] = str(agent)
        (agent / "models.json").write_text(json.dumps({"providers": {"fixture-pi": {
            "baseUrl": f"http://127.0.0.1:{port}/v1", "api": "openai-completions", "apiKey": "fixture",
            "models": [{"id": "pi-coder", "name": "Fixture", "reasoning": True, "contextWindow": 32768, "maxTokens": 8192}],
        }}}))
        (root / "sample.txt").write_text("READ_FIXTURE_SUCCESS")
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

            def start(prompt, permission="default"):
                thread = rpc("thread.create", harness="opencode", permission_mode=permission, cwd=tmp, model="fixture/coder")
                rpc("run.send", thread_id=thread["id"], client_msg_id="fixture", prompt=prompt)
                return thread["id"]

            def completed(thread):
                items = rpc("thread.timeline", thread_id=thread)["items"]
                failed = [i for i in items if i["kind"] == "error" or i["payload"].get("status") == "turn_failed"]
                assert not failed, failed
                return any(i["kind"] == "status" and i["payload"].get("status") == "turn_completed" for i in items)

            def check_skill(permission):
                skill_results.clear()
                thread = start("SKILL_FIXTURE", permission)
                await_value(lambda: completed(thread))
                result = "\n".join(skill_results)
                if permission == "default":
                    # Prove the skill exists before accepting its absence in restricted modes.
                    assert "PRIVATE_MARKER" in result, result
                else:
                    assert "PRIVATE_MARKER" not in result, result
                    if "permission.rejected" not in result:
                        error = json.loads(result)["error"]
                        assert error["type"] == "tool.execution", error
                        assert error["message"].startswith('No tool named "skill" is currently available.'), error

            try:
                await_value((state / "kasuri.sock").is_socket)
                first = start("OWN_FIXTURE")
                assert ready.wait(20), "own MCP call did not reach the mock model"
                assert "native_resume" in outcomes[False], outcomes[False]
                assert "fixture-pi/pi-coder" in outcomes[False] and "child_thread_id" in outcomes[False], outcomes[False]
                child = next(t for t in rpc("thread.list") if t["harness"] == "pi")
                assert child["permission_mode"] == "read_only" and child["reasoning"] == "medium", child
                await_value(lambda: completed(child["id"]))
                assert pi_tools and all(names == {"read", "grep", "find", "ls"} for names in pi_tools), pi_tools
                assert "READ_FIXTURE_SUCCESS" in str(reads), reads
                reads.clear()
                second = start("FOREIGN_FIXTURE")
                await_value(lambda: completed(second))
                assert "Unknown tool" in outcomes[True] and first_tool[0] in outcomes[True], outcomes[True]
                release.set()
                await_value(lambda: completed(first))
                items = rpc("thread.timeline", thread_id=first)["items"]
                assert any(i["kind"] == "assistant_message" and "loopback fixture complete" in i["payload"]["text"] for i in items), items
                assert {"tool_call", "tool_result"} <= {i["kind"] for i in items}
                check_skill("default")
                check_skill("no_tools")
                inspect = start("READ_ONLY_FIXTURE", "read_only")
                await_value(lambda: completed(inspect))
                assert "READ_FIXTURE_SUCCESS" in str(reads), reads
                check_skill("read_only")
                print("PASS: ACP, MCP isolation, Pi model discovery and delegation, read_only and no_tools")
            finally:
                release.set()
                daemon.terminate()
                daemon.wait(timeout=12)
                model.shutdown()
                worker.join(timeout=2)


if __name__ == "__main__":
    run(str(Path(sys.argv[1]).resolve()))
