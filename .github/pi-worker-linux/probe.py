import json
import os
import queue
import secrets
import shlex
import subprocess
import sys
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path


HERE = Path(__file__).resolve().parent
SCOPE = "/probe/scope"
GOROOT = Path("/opt/go")
GO = GOROOT / "bin/go"
AUTH = "synthetic-local-only-api-key"
MODEL = "fixture-tool-router"
BASE = "917746c080b8789d173fda8500d839988f71b481"


def append(path, item):
    with path.open("a") as handle:
        handle.write(json.dumps(item, separators=(",", ":")) + "\n")


def server(output, worker, steps):
    token = secrets.token_urlsafe(24)
    worker_lock = threading.Lock()
    count = 0

    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *_args):
            pass

        def result(self, status, result):
            payload = json.dumps(result).encode()
            self.send_response(status)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)

        def do_POST(self):
            nonlocal count
            size = int(self.headers.get("Content-Length", "-1"))
            if not 0 <= size < 1024 * 1024:
                self.result(400, {"error": "Invalid payload size"})
                return
            data = json.loads(self.rfile.read(size))
            if self.path == "/worker":
                if self.headers.get("Authorization") != "Bearer " + token:
                    self.result(403, {"error": "Worker session rejected"})
                    return
                with worker_lock:
                    if worker.poll() is None:
                        worker.stdin.write(json.dumps(data) + "\n")
                        worker.stdin.flush()
                        row = worker.stdout.readline()
                        reply = json.loads(row) if row else {"error": "Worker unavailable"}
                        status = 200 if row else 503
                    else:
                        reply = {"error": "Worker unavailable"}
                        status = 503
                    append(output / "worker.jsonl", {"request": data, "reply": reply, "status": status, "pid": worker.pid})
                self.result(status, reply)
                return
            if self.path != "/v1/chat/completions" or self.headers.get("Authorization") != "Bearer " + AUTH:
                self.result(404, {"error": "Invalid mock model endpoint or synthetic auth"})
                return
            count += 1
            append(output / "mock-requests.jsonl", {"number": count, "request": data})
            if count <= len(steps):
                name, args = steps[count - 1]
                if args.pop("fixtureStopWorker", False):
                    with worker_lock:
                        worker.terminate()
                        worker.wait(timeout=5)
                tool = {"index": 0, "id": f"tool-fixture-{count}", "type": "function",
                        "function": {"name": name, "arguments": json.dumps(args)}}
                delta = {"role": "assistant", "tool_calls": [tool]}
                finish = "tool_calls"
            else:
                delta = {"role": "assistant", "content": "Local fixture finished."}
                finish = "stop"
            common = {"id": f"mock-{count}", "object": "chat.completion.chunk", "created": 1, "model": MODEL}
            frames = [
                {**common, "choices": [{"index": 0, "delta": delta, "finish_reason": None}]},
                {**common, "choices": [{"index": 0, "delta": {}, "finish_reason": finish}]},
            ]
            payload = "".join("data: " + json.dumps(frame) + "\n\n" for frame in frames) + "data: [DONE]\n\n"
            append(output / "mock-responses.jsonl", {"number": count, "frames": frames})
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.send_header("Content-Length", str(len(payload.encode())))
            self.end_headers()
            self.wfile.write(payload.encode())

    return ThreadingHTTPServer(("127.0.0.1", 0), Handler), token


def run_pi(output, argv, cwd, env):
    messages = queue.Queue()
    with (output / "pi.stderr").open("wb") as errors, (output / "pi.stdout.jsonl").open("wb") as stdout:
        child = subprocess.Popen(argv, cwd=cwd, env=env, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=errors)

        def reader():
            for line in child.stdout:
                stdout.write(line)
                stdout.flush()
                messages.put(line)
            messages.put(None)

        drain = threading.Thread(target=reader)
        drain.start()

        def send(request):
            append(output / "pi.stdin.jsonl", request)
            child.stdin.write((json.dumps(request) + "\n").encode())
            child.stdin.flush()

        def receive(match):
            while True:
                line = messages.get(timeout=65)
                if line is None:
                    raise RuntimeError("Pi exited before reply or end of agent")
                frame = json.loads(line)
                if match(frame):
                    return frame

        def response(identifier):
            return receive(lambda f: f.get("type") == "response" and f.get("id") == identifier)

        try:
            send({"id": "state", "type": "get_state"})
            if response("state")["data"].get("model", {}).get("id") != MODEL:
                raise RuntimeError("Synthetic provider did not bind")
            send({"id": "direct", "type": "bash", "command": "echo user-worker > user.txt", "excludeFromContext": True})
            if not response("direct")["success"]:
                raise RuntimeError("user_bash hook failed with live worker")
            send({"id": "turn", "type": "prompt", "message": "Execute the deterministic fixture operations."})
            if not response("turn")["success"]:
                raise RuntimeError("Synthetic prompt rejected")
            receive(lambda f: f.get("type") == "agent_settled")
            send({"id": "direct-dead", "type": "bash", "command": "echo fallback > fallback-user.txt", "excludeFromContext": True})
            if response("direct-dead")["success"]:
                raise RuntimeError("user_bash unexpectedly succeeded with dead worker")
        finally:
            child.stdin.close()
            try:
                child.wait(timeout=5)
            except subprocess.TimeoutExpired:
                child.kill()
                child.wait()
            drain.join()
    return child.returncode


def verify(output, receipt):
    if receipt["pi_exit"] != 0 or receipt["worker_exit"] != -15:
        raise RuntimeError("Pi did not exit cleanly or worker termination was not observed")
    if receipt["out"] != "worker edited\n" or receipt["user"] != "user-worker\n" or not receipt["compiled"]:
        raise RuntimeError("Authorized operations or Go compilation failed")
    if any(receipt[key] for key in ("native_model_fallback", "native_user_fallback", "sibling_write")):
        raise RuntimeError("A denied or worker-unavailable operation wrote a file")
    requests = [json.loads(line)["request"] for line in (output / "mock-requests.jsonl").read_text().splitlines()]
    expected_tools = {"bash", "edit", "read", "write"}
    if len(requests) != 11 or any(
        request["model"] != MODEL or {item["function"]["name"] for item in request["tools"]} != expected_tools
        for request in requests
    ):
        raise RuntimeError("Unexpected model route or tool registry")
    rows = [json.loads(line) for line in (output / "pi.stdout.jsonl").read_text().splitlines()]
    ends = {row["toolCallId"]: row for row in rows if row.get("type") == "tool_execution_end"}
    for n in range(1, 11):
        if ends[f"tool-fixture-{n}"]["isError"] != (n >= 5):
            raise RuntimeError(f"Unexpected state for tool invocation {n}")
    if "worker-compiled" not in json.dumps(ends["tool-fixture-4"]["result"]):
        raise RuntimeError("Missing command result after build and test")
    for n in (5, 6, 7, 8):
        denial = json.dumps(ends[f"tool-fixture-{n}"]["result"])
        if "Permission denied" not in denial and "Operation not permitted" not in denial:
            raise RuntimeError(f"No kernel denial in tool invocation {n}")
    for n in (9, 10):
        if "Worker unavailable" not in json.dumps(ends[f"tool-fixture-{n}"]["result"]):
            raise RuntimeError(f"Missing worker-unavailable result for invocation {n}")
    if AUTH in (output / "pi.stdout.jsonl").read_text() or AUTH in (output / "worker.jsonl").read_text():
        raise RuntimeError("Synthetic credential appeared in command results")


def main(output, pi, host_namespace):
    namespace = os.readlink("/proc/self/ns/net")
    interfaces = sorted(line.split(":", 1)[0].strip() for line in Path("/proc/net/dev").read_text().splitlines()[2:])
    if namespace == host_namespace or interfaces != ["lo"]:
        raise RuntimeError("Fixture lacks an isolated loopback-only network namespace")
    (output / "namespace.json").write_text(json.dumps({"host": host_namespace, "fixture": namespace,
                                                       "interfaces": interfaces}, indent=2) + "\n")
    checkout = output / "checkout"
    control_home = output / "control"
    pi_home = control_home / "profile"
    worker_home = output / "worker"
    synthetic = output / "protected"
    sibling = output / "sibling"
    for d in (checkout, worker_home, sibling, synthetic / ".ssh", worker_home / "cache"):
        d.mkdir()
    auth = synthetic / "auth.json"
    ssh = synthetic / ".ssh/canary"
    ssh.write_text("synthetic ssh canary")
    canaries = {p: p.read_bytes() for p in (auth, ssh)}
    if not os.path.samefile(auth, pi_home / "auth.json"):
        raise RuntimeError("Read-only auth bind mount missing")
    (checkout / "readme.txt").write_text("verified worker read\n")
    (checkout / "go.mod").write_text("module example.invalid/fixture\n\ngo 1.26.0\n")
    (checkout / "main.go").write_text("package main\nfunc value() int { return 47 }\nfunc main() {}\n")
    (checkout / "main_test.go").write_text('package main\nimport "testing"\nfunc TestValue(t *testing.T) { if value() != 47 { t.Fatal(value()) } }\n')
    argv_worker = [SCOPE, "worker", "0", "/usr/bin/python3", str(HERE / "worker.py")]
    worker_env = {"PATH": "/usr/bin:/bin", "HOME": str(worker_home), "TMPDIR": str(worker_home),
                  "GOROOT": str(GOROOT), "GOCACHE": str(worker_home / "cache"), "GOTOOLCHAIN": "local",
                  "GOPROXY": "off", "GOSUMDB": "off", "CGO_ENABLED": "0", "GOFLAGS": "-p=2", "LC_ALL": "C"}
    with (output / "worker.stderr").open("w") as err:
        worker = subprocess.Popen(argv_worker, cwd=checkout, env=worker_env, stdin=subprocess.PIPE,
                                  stdout=subprocess.PIPE, stderr=err, text=True)
        steps = [
            ("read", {"path": "readme.txt"}),
            ("write", {"path": "out.txt", "content": "worker wrote\n"}),
            ("edit", {"path": "out.txt", "edits": [{"oldText": "worker wrote", "newText": "worker edited"}]}),
            ("bash", {"command": f"{GO} test -count=1 -v ./... && {GO} build -o compiled . && echo worker-compiled"}),
            ("read", {"path": str(auth)}),
            ("read", {"path": str(ssh)}),
            ("read", {"path": str(HERE / "run.sh")}),
            ("bash", {"command": f"echo denied > {shlex.quote(str(sibling / 'unexpected'))}"}),
            ("bash", {"command": "echo fallback > fallback-model.txt", "fixtureStopWorker": True}),
            ("read", {"path": "readme.txt"}),
        ]
        http, token = server(output, worker, steps)
        serving = threading.Thread(target=http.serve_forever)
        serving.start()
        port = http.server_address[1]
        (output / "model-port.txt").write_text(f"{port}\n")
        base_url = f"http://127.0.0.1:{port}"
        (pi_home / "models.json").write_text(json.dumps({"providers": {"local-model": {
            "baseUrl": base_url + "/v1", "api": "openai-completions", "models": [{"id": MODEL}],
        }}}))
        (pi_home / "settings.json").write_text(json.dumps({"defaultProvider": "local-model", "defaultModel": MODEL,
                                                           "retry": {"enabled": False}}))
        prefix = [SCOPE, "control", str(port), pi]
        argv_pi = [*prefix, "--mode", "rpc", "--offline", "--no-extensions", "--no-builtin-tools",
                   "--no-context-files", "--no-skills", "--no-prompt-templates", "--no-themes", "--no-mcp",
                   "--no-session", "--no-approve", "--extension", str(HERE / "delegated-tools.ts")]
        env = {"PATH": "/usr/bin:/bin", "HOME": str(control_home), "TMPDIR": str(control_home),
               "PI_CODING_AGENT_DIR": str(pi_home), "PI_OFFLINE": "1", "LC_ALL": "C", "DO_NOT_TRACK": "1",
               "FIXTURE_WORKER_URL": base_url + "/worker", "FIXTURE_WORKER_TOKEN": token}
        try:
            version = subprocess.check_output([*prefix, "--version"], cwd=checkout, env=env, timeout=12, text=True).strip()
            if version != "1.5.2":
                raise RuntimeError(f"Unexpected Pi version {version}")
            exit_code = run_pi(output, argv_pi, checkout, env)
            receipt = {"base": BASE, "pi_version": version, "pi_argv": argv_pi, "worker_argv": argv_worker,
                       "pi_exit": exit_code, "worker_exit": worker.poll(), "worker_pid": worker.pid,
                       "out": (checkout / "out.txt").read_text(), "user": (checkout / "user.txt").read_text(),
                       "compiled": (checkout / "compiled").is_file(),
                       "native_model_fallback": (checkout / "fallback-model.txt").exists(),
                       "native_user_fallback": (checkout / "fallback-user.txt").exists(),
                       "sibling_write": (sibling / "unexpected").exists(),
                       "canaries_unchanged": all(path.read_bytes() == before for path, before in canaries.items())}
            (output / "receipt.json").write_text(json.dumps(receipt, indent=2) + "\n")
            verify(output, receipt)
            if not receipt["canaries_unchanged"]:
                raise RuntimeError("A synthetic protected artifact changed")
            print("Verified Linux Pi worker: four native tools, Go test/build, kernel denials and fail-closed worker exit")
            return exit_code
        finally:
            http.shutdown()
            http.server_close()
            serving.join()
            if worker.poll() is None:
                worker.terminate()
                worker.wait(timeout=5)


if __name__ == "__main__":
    os.umask(0o077)
    sys.exit(main(Path(sys.argv[1]).resolve(), sys.argv[2], sys.argv[3]))
