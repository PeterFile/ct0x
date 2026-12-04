import argparse
import hashlib
import json
import os
import queue
import signal
import socket
import subprocess
import tempfile
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path


BUILD = "6f0514052a3c859894ad01bb14cc14dda1e44b96"
KEY = "synthetic-local-acp-key"
MODEL = "fixture-chat"
TEXT_PROBE = "AW_TEXT_PROBE"
READ_PROBE = "AW_READ_PROBE"
TEXT = "ACP fixture text reached the client."
READ_FINAL = "ACP fixture tool completed."
READ_MARKER = "synthetic-file-marker-for-acp"
CALL_ID = "call_acp_fixture_read"


def append(path, item):
    with path.open("a", encoding="utf-8") as handle:
        handle.write(json.dumps(item, separators=(",", ":"), ensure_ascii=False) + "\n")


def write(path, item):
    path.write_text(json.dumps(item, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")


def mock(output, fixture):
    class Endpoint(BaseHTTPRequestHandler):
        def log_message(self, *_):
            pass

        def do_GET(self):
            append(output / "model-requests.jsonl", {"method": "GET", "path": self.path})
            self.send_error(404)

        def do_POST(self):
            length = int(self.headers.get("Content-Length", "-1"))
            if not 0 <= length <= 1_000_000:
                self.send_error(400)
                return
            request = json.loads(self.rfile.read(length))
            authorization = self.headers.get("Authorization")
            auth = "synthetic" if authorization == f"Bearer {KEY}" else "absent" if not authorization else "unexpected"
            model = request.get("model")
            append(output / "model-requests.jsonl", {"path": self.path, "auth": auth, "body": request})
            if self.path != "/v1/chat/completions" or model != MODEL or auth == "unexpected":
                self.send_error(404)
                return
            messages = request.get("messages", [])
            last_user = next((json.dumps(m.get("content")) for m in reversed(messages) if m.get("role") == "user"), "")
            tool_messages = [m for m in messages if m.get("role") == "tool" and m.get("tool_call_id") == CALL_ID]
            has_read = any(t.get("function", {}).get("name") == "read" for t in request.get("tools", []))
            choice = "text"
            reason = "stop"
            if READ_PROBE in last_user and not tool_messages and has_read:
                choice, reason = "tool", "tool_calls"
                call = {"index": 0, "id": CALL_ID, "type": "function",
                        "function": {"name": "read", "arguments": json.dumps({"path": str(fixture)})}}
                payloads = [{"role": "assistant", "tool_calls": [call]}]
            else:
                answer = READ_FINAL if tool_messages else TEXT if TEXT_PROBE in last_user else "Fixture session"
                offset = len(answer) // 2
                payloads = [{"role": "assistant", "content": answer[:offset]}, {"content": answer[offset:]}]
            common = {"id": "chatcmpl-acp-fixture", "object": "chat.completion.chunk", "created": 1, "model": MODEL}
            frames = [{**common, "choices": [{"index": 0, "delta": delta, "finish_reason": None}]} for delta in payloads]
            frames.append({**common, "choices": [{"index": 0, "delta": {}, "finish_reason": reason}]})
            append(output / "model-responses.jsonl", {"choice": choice, "frames": frames})
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.send_header("Cache-Control", "no-cache")
            self.end_headers()
            for frame in frames:
                self.wfile.write(("data: " + json.dumps(frame) + "\n\n").encode())
                self.wfile.flush()
                time.sleep(0.35)
            self.wfile.write(b"data: [DONE]\n\n")
            self.wfile.flush()

    return ThreadingHTTPServer(("127.0.0.1", 0), Endpoint)


def run_wire(output, command, cwd, env, fixture, tool, digest):
    pending = queue.Queue()
    receipt = {"command": command, "cwd": str(cwd), "open_code_build": BUILD,
               "binary_sha256": digest, "requested_read_tool": tool, "responses": {}}
    with (output / "stdin.jsonl").open("wb") as sent, (output / "stdout.jsonl").open("wb") as received, (output / "stderr.log").open("wb") as errors:
        proc = subprocess.Popen(command, env=env, cwd=cwd, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                stderr=errors, start_new_session=True)

        def drain():
            for line in proc.stdout:
                received.write(line)
                received.flush()
                pending.put(line)
            pending.put(None)

        reader = threading.Thread(target=drain)
        reader.start()

        def send(frame):
            raw = (json.dumps(frame, separators=(",", ":")) + "\n").encode()
            sent.write(raw)
            sent.flush()
            proc.stdin.write(raw)
            proc.stdin.flush()

        def respond(frame):
            if frame.get("method") != "session/request_permission":
                send({"jsonrpc": "2.0", "id": frame["id"], "error": {"code": -32601, "message": "Fixture method unavailable"}})
                return
            options = frame["params"].get("options", [])
            call = frame["params"].get("toolCall", {})
            paths = [location.get("path") for location in call.get("locations", [])]
            if isinstance(call.get("rawInput"), dict) and call["rawInput"].get("path"):
                paths.append(call["rawInput"]["path"])
            exact_read = call.get("kind") == "read" and set(paths) == {str(fixture)}
            kind = "allow_once" if exact_read else "reject_once"
            selected = next((o["optionId"] for o in options if o.get("kind") == kind), None)
            disposition = {"outcome": "selected", "optionId": selected} if selected else {"outcome": "cancelled"}
            send({"jsonrpc": "2.0", "id": frame["id"], "result": {"outcome": disposition}})

        def call(identifier, method, params, seconds=18):
            send({"jsonrpc": "2.0", "id": identifier, "method": method, "params": params})
            deadline = time.monotonic() + seconds
            while True:
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    raise TimeoutError(f"Timed out awaiting {method}")
                raw = pending.get(timeout=remaining)
                if raw is None:
                    raise RuntimeError(f"OpenCode exited while awaiting {method}")
                frame = json.loads(raw)
                if "method" in frame and "id" in frame:
                    respond(frame)
                elif frame.get("id") == identifier:
                    receipt["responses"][f"{identifier}:{method}"] = frame
                    if "error" in frame:
                        raise RuntimeError(f"{method} failed: {frame['error']}")
                    return frame.get("result")

        try:
            ready = call(1, "initialize", {"protocolVersion": 1, "clientInfo": {"name": "agent-workspace-acp-fixture", "version": "1"},
                                           "clientCapabilities": {"fs": {"readTextFile": False, "writeTextFile": False}, "terminal": False}})
            if ready.get("protocolVersion") != 1 or ready.get("agentInfo", {}).get("version") != "2.4.1":
                raise RuntimeError("Unexpected ACP or OpenCode version")
            session = call(2, "session/new", {"cwd": str(cwd), "mcpServers": []})
            sid = session["sessionId"]
            terminal = call(3, "session/prompt", {"sessionId": sid, "prompt": [{"type": "text", "text": TEXT_PROBE}]}, 35)
            if terminal.get("stopReason") != "end_turn":
                raise RuntimeError(f"Unexpected stop reason: {terminal}")
            if tool:
                stopped = call(4, "session/prompt", {"sessionId": sid, "prompt": [{"type": "text", "text": READ_PROBE}]}, 35)
                if stopped.get("stopReason") != "end_turn":
                    raise RuntimeError(f"Unexpected synthetic read stop reason: {stopped}")
        except Exception as error:
            receipt["error"] = repr(error)
        finally:
            proc.stdin.close()
            try:
                proc.wait(timeout=4)
            except subprocess.TimeoutExpired:
                os.killpg(proc.pid, signal.SIGKILL)
                proc.wait(timeout=4)
            reader.join(timeout=3)
            receipt["exit"] = proc.returncode
            write(output / "receipt.json", receipt)
    return receipt


def verify(output, receipt, tool):
    if receipt.get("error") or receipt.get("exit") != 0:
        raise RuntimeError(receipt)
    rows = list(map(json.loads, (output / "stdout.jsonl").read_text().splitlines()))
    requests = list(map(json.loads, (output / "model-requests.jsonl").read_text().splitlines()))
    if not requests or any(r.get("path") != "/v1/chat/completions" or r.get("auth") != "synthetic" for r in requests):
        raise RuntimeError("Unexpected fixture model traffic")
    sid = receipt["responses"]["2:session/new"]["result"]["sessionId"]
    new_index = next(i for i, row in enumerate(rows) if row.get("id") == 2)
    terminal_index = next(i for i, row in enumerate(rows) if row.get("id") == 3)
    updates = [r["params"]["update"] for r in rows[new_index:terminal_index]
               if r.get("method") == "session/update" and r["params"]["sessionId"] == sid]
    chunks = [u["content"]["text"] for u in updates if u["sessionUpdate"] == "agent_message_chunk"
              and u.get("content", {}).get("type") == "text"]
    if len(chunks) < 2 or "".join(chunks) != TEXT:
        raise RuntimeError(f"Expected streamed text missing: {chunks}")
    print(f"Verified native ACP v1 text chunks={len(chunks)} terminal=end_turn OpenCode=2.4.1")
    if tool:
        read_terminal_index = next(i for i, row in enumerate(rows) if row.get("id") == 4)
        updates = [r["params"]["update"] for r in rows[terminal_index:read_terminal_index]
                   if r.get("method") == "session/update" and r["params"]["sessionId"] == sid]
        tool_updates = [u for u in updates if u["sessionUpdate"] in {"tool_call", "tool_call_update"}]
        states = [u.get("status") for u in tool_updates]
        tool_ids = {u.get("toolCallId") for u in tool_updates}
        tool_results = [m for r in requests for m in r["body"].get("messages", [])
                        if m.get("role") == "tool" and m.get("tool_call_id") == CALL_ID]
        answers = [u["content"]["text"] for u in updates if u["sessionUpdate"] == "agent_message_chunk"
                   and u.get("content", {}).get("type") == "text"]
        if (states != ["pending", "in_progress", "completed"] or len(tool_ids) != 1
                or None in tool_ids or tool_updates[0].get("kind") != "read"
                or READ_MARKER not in json.dumps(tool_updates[-1].get("content"))
                or not any(READ_MARKER in json.dumps(m.get("content")) for m in tool_results)
                or "".join(answers) != READ_FINAL):
            raise RuntimeError(f"Read result/tool lifecycle missing: {tool_updates}")
        print(f"Verified synthetic test file read through ACP tool start/completion, updates={len(tool_updates)}")


def main(output, binary, host_namespace):
    namespace = os.readlink("/proc/self/ns/net")
    interfaces = [name for _, name in socket.if_nameindex()]
    if namespace == host_namespace or interfaces != ["lo"]:
        raise RuntimeError(f"Expected private loopback only, got {namespace=} {interfaces=}")
    write(output / "network.json", {"host": host_namespace, "probe": namespace, "interfaces": interfaces})
    with binary.open("rb") as stream:
        digest = hashlib.file_digest(stream, "sha256").hexdigest()
    with tempfile.TemporaryDirectory(prefix="opencode-acp.", dir="/tmp") as temporary:
        root = Path(temporary)
        for name in ("home", "config", "data", "cache", "state", "tmp", "cwd"):
            (root / name).mkdir()
        cwd = root / "cwd"
        fixture = cwd / "synthetic-read.txt"
        fixture.write_text(READ_MARKER + "\n")
        server = mock(output, fixture)
        serving = threading.Thread(target=server.serve_forever, daemon=True)
        serving.start()
        config = {"model": f"fixture/{MODEL}", "providers": {"fixture": {
            "name": "Local ACP fixture", "package": "@opencode/ai/providers/openai-compatible",
            "env": ["AW_OPENCODE_TEST_KEY"],
            "settings": {"baseURL": f"http://127.0.0.1:{server.server_port}/v1", "timeout": 8000},
            "models": {MODEL: {"name": "Deterministic loopback model", "limit": {"context": 16000, "output": 1000},
                               "capabilities": {"toolCall": True}}},
        }}}
        config_path = root / "opencode.json"
        write(config_path, config)
        write(output / "config.json", config)
        env = {"HOME": str(root / "home"), "XDG_CONFIG_HOME": str(root / "config"), "XDG_DATA_HOME": str(root / "data"),
               "XDG_CACHE_HOME": str(root / "cache"), "XDG_STATE_HOME": str(root / "state"), "TMPDIR": str(root / "tmp"),
               "PATH": "/usr/bin:/bin", "LANG": "C.UTF-8", "CI": "true", "DO_NOT_TRACK": "1",
               "OPENCODE_CONFIG": str(config_path), "AW_OPENCODE_TEST_KEY": KEY, "OPENCODE_DISABLE_AUTOUPDATE": "true",
               "OPENCODE_DISABLE_MODELS_FETCH": "true", "OPENCODE_DISABLE_DEFAULT_PLUGINS": "true"}
        try:
            receipt = run_wire(output, [str(binary), "--print-logs", "acp"], cwd, env, fixture, True, digest)
        finally:
            server.shutdown()
            serving.join(timeout=3)
            server.server_close()
    verify(output, receipt, True)


if __name__ == "__main__":
    os.umask(0o077)
    parser = argparse.ArgumentParser()
    parser.add_argument("output", type=Path)
    parser.add_argument("binary", type=Path)
    parser.add_argument("host_namespace")
    args = parser.parse_args()
    main(args.output, args.binary, args.host_namespace)
