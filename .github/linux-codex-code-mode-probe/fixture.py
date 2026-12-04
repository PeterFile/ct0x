import argparse
import http.server
import json
import os
import queue
import subprocess
import tempfile
import threading
import time
from pathlib import Path
from urllib.parse import urlsplit


MODEL = "gpt-6-luna"
KEY = "sk-synthetic-linux-codex-code-mode"
MAX_FRAME = 4 << 20
SHELL_CALL = "linux-codemode-shell"
PATCH_CALL = "linux-codemode-patch"
SOURCE = "linux-codemode-source"
SHELL_MARKER = "linux-codemode-shell-completed"
PATCH_MARKER = "linux-codemode-patch-completed"
FINAL = "linux Code Mode fixture complete"


def require(condition, issue):
    if not condition:
        raise RuntimeError(issue)


def encode(value):
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"))


def redact(value):
    return value.replace(KEY, "<synthetic-auth>")


def append_json(target, value):
    with target.open("a", encoding="utf-8") as log:
        log.write(redact(encode(value)) + "\n")


def tool_value(request, call_id):
    hits = [item for item in request.get("input", [])
            if item.get("type") == "custom_tool_call_output" and item.get("call_id") == call_id]
    require(len(hits) == 1, "missing or duplicate paired Code Mode tool result")
    output = hits[0].get("output", "")
    if isinstance(output, str):
        return output
    return "\n".join(item.get("text", "") for item in output if item.get("type") == "input_text")


def code_mode_call(call_id, expression):
    return {"type": "custom_tool_call", "name": "exec", "call_id": call_id, "input": expression}


class SyntheticResponses(http.server.BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def do_GET(self):
        self.send_error(404)

    def do_POST(self):
        try:
            require(urlsplit(self.path).path == "/v1/responses", "unexpected Responses route")
            require(self.headers.get("Authorization") == "Bearer " + KEY, "invalid synthetic authentication")
            length = int(self.headers.get("Content-Length", -1))
            require(0 < length <= MAX_FRAME, "invalid Responses request length")
            body = json.loads(self.rfile.read(length))
            require(body.get("model") == MODEL, "unexpected synthetic model")
            with self.server.lock:
                self.server.count += 1
                number = self.server.count
                require(number <= 3, "unexpected extra model request")
                append_json(self.server.out / "model-requests.jsonl", {
                    "number": number, "path": urlsplit(self.path).path,
                    "authenticated_with_fixture": True, "body": body,
                })
                item = self.build_item(number, body)
        except (AttributeError, RuntimeError, TypeError, ValueError) as exc:
            with self.server.lock:
                self.server.model_error = str(exc) if type(exc) is RuntimeError else "invalid Responses schema"
            self.send_error(400, "synthetic fixture rejected request")
            return

        response_id = f"linux-fixture-response-{number}"
        frames = [
            {"type": "response.created", "response": {"id": response_id}},
            {"type": "response.output_item.done", "item": item},
            {"type": "response.completed", "response": {"id": response_id,
                "usage": {"input_tokens": 1, "output_tokens": 1, "total_tokens": 2}}},
        ]
        for frame in frames:
            append_json(self.server.out / "model-responses.jsonl", frame)
        data = "".join(f"event: {frame['type']}\ndata: {encode(frame)}\n\n" for frame in frames).encode()
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def build_item(self, number, body):
        if number == 1:
            command = (f"test \"$(cat source.txt)\" = '{SOURCE}' && "
                       f"printf '%s\\n' '{SHELL_MARKER}' > shell-output.txt && cat shell-output.txt")
            args = encode({"cmd": command, "yield_time_ms": 10000})
            return code_mode_call(SHELL_CALL, f"text(JSON.stringify(await tools.exec_command({args})));")
        if number == 2:
            output = tool_value(body, SHELL_CALL)
            require(SHELL_MARKER in output, "paired Code Mode shell result lacks success marker")
            self.server.shell_replayed = True
            patch = "*** Begin Patch\n*** Add File: patch-output.txt\n+" + PATCH_MARKER + "\n*** End Patch"
            return code_mode_call(PATCH_CALL, f"text(await tools.apply_patch({encode(patch)}));")
        output = tool_value(body, PATCH_CALL)
        summary, _, result = output.rstrip().rpartition("\n")
        require(summary.startswith("Script completed\n") and result == "{}",
                "paired Code Mode patch result lacks successful script receipt")
        self.server.patch_replayed = True
        return {"type": "message", "id": "linux-fixture-final", "role": "assistant",
                "content": [{"type": "output_text", "text": FINAL}]}


class AppServer:
    def __init__(self, proc, out):
        self.proc = proc
        self.out = out
        self.id = 0
        self.pending = queue.Queue()
        self.previous = []
        self.reader_failure = ""
        self.reader = threading.Thread(target=self.read, daemon=True)
        self.reader.start()

    def read(self):
        try:
            with (self.out / "control.stdout.jsonl").open("w", encoding="utf-8") as log:
                while line := self.proc.stdout.readline(MAX_FRAME + 1):
                    require(len(line) <= MAX_FRAME, "App Server JSONL frame too large")
                    log.write(redact(line))
                    log.flush()
                    self.pending.put(json.loads(line))
        except (OSError, ValueError, RuntimeError):
            self.reader_failure = "invalid App Server stdout frame"
        finally:
            self.pending.put(None)

    def send(self, method, params=None, response=True):
        frame = {"method": method}
        if params is not None:
            frame["params"] = params
        if response:
            self.id += 1
            frame["id"] = self.id
        append_json(self.out / "control.stdin.jsonl", frame)
        self.proc.stdin.write(encode(frame) + "\n")
        self.proc.stdin.flush()
        if not response:
            return None
        reply = self.wait(lambda row: row.get("id") == frame["id"])
        require("result" in reply, f"{method} failed; see control stdout")
        return reply["result"]

    def wait(self, condition, seconds=20):
        for frame in self.previous:
            if condition(frame):
                return frame
        deadline = time.monotonic() + seconds
        while True:
            try:
                frame = self.pending.get(timeout=max(0.0, deadline - time.monotonic()))
            except queue.Empty as exc:
                raise RuntimeError("App Server response timed out") from exc
            require(frame is not None, self.reader_failure or "App Server stdout closed")
            self.previous.append(frame)
            if condition(frame):
                return frame


def run_turn(app, project, receipt):
    init = app.send("initialize", {"clientInfo": {"name": "linux-code-mode-fixture", "version": "1"},
                                    "capabilities": {"experimentalApi": True}})
    require("/0.172.0 " in init.get("userAgent", "") and init.get("platformOs") == "linux",
            "unexpected Codex App Server runtime version or OS")
    app.send("initialized", response=False)
    account = app.send("account/read", {"refreshToken": False})
    receipt["synthetic_account"] = (account.get("account") or {}).get("type") == "apiKey"
    require(receipt["synthetic_account"], "synthetic API key account not recognized")
    env = {"environmentId": "worker", "cwd": str(project)}
    start = app.send("thread/start", {"cwd": str(project), "model": MODEL, "ephemeral": True,
                                      "approvalPolicy": "never", "environments": [env]})
    thread = start["thread"]
    require(thread.get("model") == MODEL and any(e.get("environmentId") == "worker"
            for e in thread.get("environments", [])), "Codex did not bind Luna to the fixed worker")
    start = app.send("turn/start", {"threadId": thread["id"], "environments": [env], "approvalPolicy": "never",
                                     "sandboxPolicy": {"type": "externalSandbox", "networkAccess": "restricted"},
                                     "input": [{"type": "text", "text": "Run the fixed local tool fixture."}]})
    turn_id = start["turn"]["id"]
    completion = app.wait(lambda f: f.get("method") == "turn/completed" and
                          f["params"]["turn"]["id"] == turn_id, seconds=55)["params"]["turn"]
    receipt["turn_status"] = completion.get("status")
    require(receipt["turn_status"] == "completed", "Code Mode turn failed; see control stdout")
    items = [f["params"]["item"] for f in app.previous if f.get("method") == "item/completed" and
             f["params"].get("threadId") == thread["id"] and f["params"].get("turnId") == turn_id]
    changes = [item for item in items if item.get("type") == "fileChange"]
    expected_change = {"path": str(project / "patch-output.txt"), "kind": {"type": "add"}, "diff": PATCH_MARKER + "\n"}
    receipt["completed_patch_item"] = (len(changes) == 1 and changes[0].get("status") == "completed" and
                                       changes[0].get("changes") == [expected_change])
    require(receipt["completed_patch_item"], "Code Mode patch did not produce the expected completed file-change item")
    receipt["final_reply"] = any(item.get("type") == "agentMessage" and item.get("text") == FINAL for item in items)
    require(receipt["final_reply"], "Code Mode final assistant reply was not observed")


def supervise(args, root):
    project = root / "project"
    auth = root / "auth-host" / "auth.json"
    sibling = root / "sibling" / "keep.txt"
    for path in (project, auth.parent, sibling.parent):
        path.mkdir(mode=0o700)
    auth.write_text(encode({"OPENAI_API_KEY": KEY}) + "\n", encoding="utf-8")
    sibling.write_text("synthetic sibling file\n", encoding="utf-8")
    (project / "source.txt").write_text(SOURCE + "\n", encoding="utf-8")
    auth_before = auth.read_bytes()
    sibling_before = sibling.read_bytes()
    out = args.out
    receipt = {"model": MODEL, "success": False}
    proc = None
    app = None
    stderr = root / "control.stderr"
    model = http.server.ThreadingHTTPServer(("127.0.0.1", 0), SyntheticResponses)
    model.lock = threading.Lock()
    model.out = out
    model.count = 0
    model.model_error = ""
    model.shell_replayed = False
    model.patch_replayed = False
    thread = threading.Thread(target=model.serve_forever, daemon=True)
    thread.start()
    try:
        with stderr.open("wb") as error_log:
            proc = subprocess.Popen([str(args.probe), "control", str(args.codex), str(args.helper), str(root),
                                     str(model.server_port)], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                    stderr=error_log, text=True, encoding="utf-8", cwd=root,
                                    env={"PATH": "/usr/bin:/bin", "LC_ALL": "C"}, start_new_session=True)
        app = AppServer(proc, out)
        run_turn(app, project, receipt)
        require(model.count == 3 and not model.model_error, "synthetic Responses exchange failed")
        receipt["workspace_shell"] = (project / "shell-output.txt").read_text(encoding="utf-8") == SHELL_MARKER + "\n"
        receipt["workspace_patch"] = (project / "patch-output.txt").read_text(encoding="utf-8") == PATCH_MARKER + "\n"
        receipt["protected_files_unchanged"] = auth.read_bytes() == auth_before and sibling.read_bytes() == sibling_before
        require(receipt["workspace_shell"] and receipt["workspace_patch"] and receipt["protected_files_unchanged"],
                "unexpected workspace or protected file state")
        proc.stdin.close()
        receipt["orchestrator_exit"] = proc.wait(timeout=12)
        require(receipt["orchestrator_exit"] == 0, "Go probe did not report successful drain")
        receipt["success"] = True
    except (OSError, RuntimeError, KeyError, TypeError, subprocess.TimeoutExpired) as exc:
        receipt["failure"] = redact(str(exc))[:360]
        raise
    finally:
        if proc is not None:
            if not proc.stdin.closed:
                try:
                    proc.stdin.close()
                except BrokenPipeError:
                    pass
            if proc.poll() is None:
                try:
                    proc.wait(timeout=4)
                except subprocess.TimeoutExpired:
                    proc.terminate()
                    try:
                        proc.wait(timeout=4)
                    except subprocess.TimeoutExpired:
                        proc.kill()
                        proc.wait(timeout=4)
            receipt["orchestrator_exit"] = proc.returncode
        if app is not None:
            app.reader.join(timeout=2)
        model.shutdown()
        model.server_close()
        thread.join(timeout=2)
        receipt.update(model_requests=model.count, model_error=model.model_error,
                       paired_shell_result=model.shell_replayed, paired_patch_result=model.patch_replayed)
        if stderr.exists():
            with stderr.open("rb") as log:
                data = log.read(MAX_FRAME + 1)
            (out / "control.stderr.log").write_text(redact(data[:MAX_FRAME].decode(errors="replace")), encoding="utf-8")
        append_json(out / "receipt.json", receipt)
        print(encode(receipt), flush=True)


def main():
    os.umask(0o077)
    parser = argparse.ArgumentParser()
    for name in ("probe", "codex", "helper", "out"):
        parser.add_argument("--" + name, type=Path, required=True)
    args = parser.parse_args()
    for name in ("probe", "codex", "helper"):
        path = getattr(args, name).resolve(strict=True)
        require(path.is_file() and os.access(path, os.X_OK), f"{name} must be an executable file")
        setattr(args, name, path)
    args.out = args.out.resolve()
    args.out.mkdir(mode=0o700, parents=True)
    with tempfile.TemporaryDirectory(prefix="aw-luna-", dir="/tmp") as temp:
        try:
            supervise(args, Path(temp).resolve())
        except (OSError, RuntimeError, KeyError, TypeError, subprocess.TimeoutExpired) as exc:
            if not (args.out / "receipt.json").exists():
                print(encode({"model": MODEL, "success": False, "failure": redact(str(exc))[:360]}), flush=True)
            return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
