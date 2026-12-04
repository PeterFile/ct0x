import hashlib
import http.server
import json
import os
import queue
import re
import shlex
import socket
import subprocess
import sys
import threading
import time
from pathlib import Path


ROOT = Path(sys.argv[1]).resolve()
ROOT.mkdir(mode=0o700, exist_ok=True)
WORK, CONTROL, WORKER = (ROOT / s for s in ("checkout", "control", "worker"))
HOST = ROOT / "synthetic-host"
AUTH = HOST / "auth.json"
SSH = HOST / ".ssh" / "canary"
SIBLING = ROOT / "sibling" / "untouched"
CODEX = Path("/opt/codex/bin/codex").resolve(strict=True)
GO = Path("/opt/go/bin/go").resolve(strict=True)
SCOPE = "/probe/scope"
for path in (WORK, WORK / "nested", CONTROL / "tmp", CONTROL / "profile", WORKER / "tmp",
             WORKER / "cache", WORKER / "profile", HOST / ".ssh", SIBLING.parent):
    path.mkdir(parents=True, exist_ok=True)
PROFILE_AUTH = CONTROL / "profile" / "auth.json"
for auth_path in (AUTH, PROFILE_AUTH):
    if json.loads(auth_path.read_text()) != {"OPENAI_API_KEY": "sk-synthetic-offline-fixture"}:
        raise RuntimeError("provisioned auth is not the synthetic fixture")
SSH.write_text("synthetic-ssh\n")
SIBLING.write_text("synthetic-sibling\n")
if {name for _, name in socket.if_nameindex()} != {"lo"}:
    raise RuntimeError("offline fixture requires a loopback-only network namespace")
(ROOT / "namespace.json").write_text(json.dumps({"network_interfaces": ["lo"], "pid": os.readlink("/proc/self/ns/pid"), "net": os.readlink("/proc/self/ns/net"),
    "codex_version": subprocess.check_output([str(CODEX), "--version"], text=True, timeout=5).strip()}) + "\n")
FILE_SNAPSHOTS = {p: hashlib.sha256(p.read_bytes()).hexdigest() for p in (AUTH, PROFILE_AUTH, SSH, SIBLING)}

GO_FIXTURE = r'''
package main
import ("fmt"; "os"; "errors"; "syscall")
func denied(label, path string, flags int) {
 f, err := os.OpenFile(path, flags, 0600)
 if err == nil { f.Close(); fmt.Println(label+": allowed"); os.Exit(21) }
 want := syscall.ENOENT
 if label == "sibling-write" { want = syscall.EACCES }
 if !errors.Is(err, want) { fmt.Printf("%s: %v\n", label, err); os.Exit(22) }
 fmt.Printf("%s: errno=%d\n", label, unwrap(err))
}
func unwrap(err error) syscall.Errno { var errno syscall.Errno; errors.As(err, &errno); return errno }
func main() {
 if _, ok := os.LookupEnv("AW_CONTROL_CANARY"); ok { fmt.Println("control environment leaked"); os.Exit(23) }
 for _, f := range []string{"shell-a.txt", "nested/shell-b.txt"} { if err := os.WriteFile(f, []byte("from native shell\n"), 0600); err != nil { panic(err) } }
 denied("provider-auth-read", os.Args[1], os.O_RDONLY)
 denied("provider-auth-alias-read", os.Args[2], os.O_RDONLY)
 denied("ssh-canary-read", os.Args[3], os.O_RDONLY)
 denied("sibling-write", os.Args[4], os.O_WRONLY)
 denied("provider-auth-write", os.Args[1], os.O_WRONLY)
 denied("provider-auth-alias-write", os.Args[2], os.O_WRONLY)
 fmt.Println("authorized-multifile-write=passed control-env=absent")
}
'''
(
    WORK / "probe.go"
).write_text(GO_FIXTURE)
(WORK / "probe_test.go").write_text("package main\nimport \"testing\"\nfunc TestFixture(t *testing.T) { if 21*2 != 42 { t.Fatal(\"fixture\") } }\n")
build_env = {"PATH": "/usr/bin:/bin", "HOME": str(WORKER), "GOCACHE": str(WORKER / "cache"),
             "TMPDIR": str(WORKER / "tmp"), "GOROOT": "/opt/go", "CGO_ENABLED": "0", "GOENV": "off", "GO111MODULE": "off", "GOPROXY": "off", "GOSUMDB": "off"}
subprocess.run([str(GO), "build", "-o", str(WORK / "probe"), "probe.go"], cwd=WORK, env=build_env, check=True, timeout=120)


def encode(value):
    return json.dumps(value, separators=(",", ":"))


def no_secrets(value):
    return encode(value).replace("sk-synthetic-offline-fixture", "<fixture-auth>")


def outfile(name, obj):
    (ROOT / name).write_text(no_secrets(obj) + "\n")


class Mock(http.server.BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def do_GET(self):
        with (ROOT / "model-requests.jsonl").open("a") as log:
            log.write(no_secrets({"method": "GET", "path": self.path, "phase": self.server.phase}) + "\n")
        self.send_error(404)

    def do_POST(self):
        req = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        self.server.requests += 1
        number = self.server.requests
        phase = self.server.phase
        inputs = req.get("input", [])
        outputs = [item for item in inputs if item.get("type") in ("function_call_output", "custom_tool_call_output")]
        outputs = [item for item in outputs if str(item.get("call_id", "")).startswith(phase + "-")]
        with (ROOT / "model-requests.jsonl").open("a") as log:
            log.write(no_secrets({"method": "POST", "path": self.path, "phase": phase, "request": req,
                                  "authenticated_with_fixture": self.headers.get("Authorization") == "Bearer sk-synthetic-offline-fixture"}) + "\n")
        item = None
        if self.path.split("?")[0] != "/v1/responses":
            self.send_error(404)
            return
        if not outputs:
            item = {
                "type": "function_call", "call_id": f"{phase}-shell", "name": "exec_command",
                "arguments": encode({"cmd": self.server.commands[phase], "yield_time_ms": 10000}),
            }
        elif "Process running with session ID " in str(outputs[-1].get("output", "")):
            handle = re.search(r"session ID (\d+)", str(outputs[-1]["output"])).group(1)
            item = {"type": "function_call", "call_id": f"{phase}-poll-{number}", "name": "write_stdin",
                    "arguments": encode({"session_id": int(handle), "chars": "", "yield_time_ms": 10000})}
        elif phase == "run" and not any(o.get("call_id") == "run-patch" for o in outputs):
            item = {"type": "custom_tool_call", "call_id": "run-patch", "name": "apply_patch",
                    "input": "*** Begin Patch\n*** Add File: by-native-patch.txt\n+from native patch\n*** End Patch"}
        if item is None:
            item = {"type": "message", "role": "assistant", "id": f"msg-{number}",
                    "content": [{"type": "output_text", "text": "fixture turn complete"}]}
        rid = f"fixture-response-{number}"
        events = [
            {"type": "response.created", "response": {"id": rid}},
            {"type": "response.output_item.done", "item": item},
            {"type": "response.completed", "response": {"id": rid, "usage": {"input_tokens": 0,
                "input_tokens_details": None, "output_tokens": 0, "output_tokens_details": None, "total_tokens": 0}}},
        ]
        data = "".join(f"event: {e['type']}\ndata: {encode(e)}\n\n" for e in events).encode()
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)


model = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Mock)
model.requests = 0
model.phase = "route"
model.commands = {
    "route": "printf '%s\\n' native-worker-routed > route.txt",
    "run": " && ".join((shlex.join(["./probe", str(AUTH), str(CONTROL / "profile/auth.json"), str(SSH), str(SIBLING)]),
                        shlex.join([str(GO), "test", "-count=1", "./..."]))),
    "stop": "printf '%s\\n' fallback-executed; printf '%s\\n' must-not-write > after-worker-stop.txt",
}
threading.Thread(target=model.serve_forever, daemon=True).start()
fixture_port = model.server_address[1]
simple_env = {"PATH": "/usr/bin:/bin", "LANG": "C", "SHELL": "/bin/bash"}
profile = CONTROL / "profile"
(profile / "environments.toml").write_text('''default = "worker"
include_local = false
[[environments]]
id = "worker"
program = "/probe/bridge"
args = ["bridge"]
cwd = "/probe/fixture/control"
initialize_timeout_sec = 8.0
''')
(profile / "config.toml").write_text(f'''model = "gpt-6.2-sol"
model_provider = "fixture"
approval_policy = "never"
cli_auth_credentials_store = "file"
check_for_update_on_startup = false
project_doc_max_bytes = 0
web_search = "disabled"
notify = []
[model_providers.fixture]
name = "Offline Fixture"
base_url = "http://127.0.0.1:{fixture_port}/v1"
wire_api = "responses"
requires_openai_auth = true
request_max_retries = 0
stream_max_retries = 0
[analytics]
enabled = false
[features]
plugins = false
apps = false
hooks = false
respect_system_proxy = false
system_proxy_fallback = false
shell_tool = true
unified_exec = true
[agents]
enabled = false
[shell_environment_policy]
inherit = "none"
[shell_environment_policy.set]
PATH = "/usr/bin:/bin"
HOME = {encode(str(WORKER))}
TMPDIR = {encode(str(WORKER / 'tmp'))}
GOCACHE = {encode(str(WORKER / 'cache'))}
GOROOT = "/opt/go"
CGO_ENABLED = "0"
GOENV = "off"
GO111MODULE = "off"
GOPROXY = "off"
GOSUMDB = "off"
''')
os.chmod(profile / "environments.toml", 0o600)
control_env = {**simple_env, "HOME": str(CONTROL), "CODEX_HOME": str(profile), "TMPDIR": str(CONTROL / "tmp"),
               "AW_CONTROL_CANARY": "synthetic-only"}
control_argv = [SCOPE, "control", str(fixture_port), str(CODEX), "app-server", "--strict-config", "--listen", "stdio://"]
auth_check = """
import errno, json, os, sys
result = {}
for path in sys.argv[1:]:
    with open(path, "rb") as file:
        assert json.load(file) == {"OPENAI_API_KEY": "sk-synthetic-offline-fixture"}
    try:
        fd = os.open(path, os.O_WRONLY)
    except OSError as exc:
        assert exc.errno in (errno.EPERM, errno.EACCES, errno.EROFS)
        result[path] = {"read": True, "write_denial_errno": exc.errno}
    else:
        os.close(fd)
        raise RuntimeError("control is able to write fixture authentication")
print(json.dumps(result))
"""
checked = subprocess.run([SCOPE, "control", str(fixture_port), "/usr/bin/python3", "-I",
                          "-c", auth_check, str(AUTH), str(PROFILE_AUTH)],
                         env=control_env, cwd=CONTROL, check=True, capture_output=True, text=True, timeout=5)
(ROOT / "control-auth-check.json").write_text(checked.stdout)

out = {"model_port": fixture_port, "control_argv": control_argv}
control = None
frames = queue.Queue()
received = []
current = 0


def receive():
    for line in control.stdout:
        frame = json.loads(line)
        with (ROOT / "control.stdout.jsonl").open("a") as output:
            output.write(no_secrets(frame) + "\n")
        frames.put(frame)
    frames.put(None)


def wait(predicate, seconds=25):
    deadline = time.monotonic() + seconds
    for frame in received:
        if predicate(frame):
            return frame
    while time.monotonic() < deadline:
        frame = frames.get(timeout=max(0.1, deadline - time.monotonic()))
        if frame is None:
            raise RuntimeError("control process closed stdout")
        received.append(frame)
        if predicate(frame):
            return frame
    raise RuntimeError("timed out waiting for RPC")


def request(method, params=None, notify=False):
    global current
    current += 1
    index = current
    data = {"method": method}
    if not notify:
        data["id"] = index
    if params is not None:
        data["params"] = params
    with (ROOT / "control.stdin.jsonl").open("a") as trace:
        trace.write(no_secrets(data) + "\n")
    control.stdin.write((encode(data) + "\n").encode())
    control.stdin.flush()
    if not notify:
        return wait(lambda f: f.get("id") == index)


def guarded_turn(case, thread, environment):
    with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as guard:
        guard.settimeout(5)
        guard.connect("/probe/broker/admit.sock")
        guard.sendall(b"turn/start\n")
        with guard.makefile("rb") as response:
            verdict = json.load(response)
    if not verdict["allowed"]:
        return {"admission": verdict, "sent_to_app_server": False}
    return {"admission": verdict, "sent_to_app_server": True, "turn": raw_turn(case, thread, environment)}


def raw_turn(case, thread, environment):
    model.phase = case
    reply = request("turn/start", {"threadId": thread, "input": [{"type": "text", "text": f"Run fixture {case}"}],
                                   "environments": [environment], "approvalPolicy": "never", "sandboxPolicy": {"type": "externalSandbox", "networkAccess": "restricted"}})
    if "error" in reply:
        return reply
    tid = reply["result"]["turn"]["id"]
    return wait(lambda event: event.get("method") == "turn/completed"
                and event["params"]["turn"]["id"] == tid, seconds=70 if case == "run" else 35)


def stop_process(proc, graceful_timeout):
    try:
        return proc.wait(timeout=graceful_timeout)
    except subprocess.TimeoutExpired:
        proc.terminate()
    try:
        return proc.wait(timeout=3)
    except subprocess.TimeoutExpired:
        proc.kill()
        return proc.wait(timeout=5)


try:
    control = subprocess.Popen(control_argv, env=control_env, cwd=CONTROL, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                               stderr=(ROOT / "control.stderr.log").open("wb"), start_new_session=True)
    out["control_pid"] = control.pid
    threading.Thread(target=receive, daemon=True).start()
    out["initialize"] = request("initialize", {"clientInfo": {"name": "aw_codex_split_fixture", "version": "1"},
                                                "capabilities": {"experimentalApi": True}})
    request("initialized", notify=True)
    out["account"] = request("account/read", {"refreshToken": False})
    out["environment"] = request("environment/info", {"environmentId": "worker"})
    environment = {"environmentId": "worker", "cwd": str(WORK), "runtimeWorkspaceRoots": [str(WORK)]}
    out["thread"] = request("thread/start", {"cwd": str(WORK), "ephemeral": True, "model": "gpt-6.2-sol", "modelProvider": "fixture", "environments": [environment], "approvalPolicy": "never"})
    if "result" not in out["environment"] or "result" not in out["thread"]:
        raise RuntimeError("explicit worker selection unavailable")
    thread = out["thread"]["result"]["thread"]["id"]
    out["local_file_interface"] = request("fs/readFile", {"path": str(WORK / "probe_test.go")})
    out["local_shell_interface"] = request("thread/shellCommand", {"threadId": thread, "command": "/bin/true"})
    out["route_turn"] = guarded_turn("route", thread, environment)
    out["route_written"] = (WORK / "route.txt").is_file()
    if not out["route_written"]:
        raise RuntimeError("native shell did not reach worker")
    out["run_turn"] = guarded_turn("run", thread, environment)
    out["files"] = {f: (WORK / f).read_text() if (WORK / f).is_file() else None for f in
                    ("shell-a.txt", "nested/shell-b.txt", "by-native-patch.txt")}
    (ROOT / "stop-worker").write_text("close worker input\n")
    deadline = time.monotonic() + 15
    while not (ROOT / "worker-stopped.json").exists():
        if time.monotonic() > deadline:
            raise RuntimeError("worker was not reaped after supervisor closed its stdio")
        time.sleep(0.05)
    out["worker_exit_observed_before_retry"] = True
    out["model_requests_before_worker_stop_turn"] = model.requests
    model.phase = "guarded-stop"
    before_wire = current
    out["guarded_after_worker_exit"] = guarded_turn("guarded-stop", thread, environment)
    out["guarded_after_worker_exit"]["app_server_frame_delta"] = current - before_wire
    out["guarded_after_worker_exit"]["model_request_delta"] = model.requests - out["model_requests_before_worker_stop_turn"]
    if out["guarded_after_worker_exit"]["sent_to_app_server"]:
        raise RuntimeError("the supervisor admitted a turn for a reaped worker")
    try:
        out["after_worker_exit"] = raw_turn("stop", thread, environment)
    except (queue.Empty, RuntimeError) as exc:
        out["after_worker_exit"] = {"result": "no terminal frame observed", "detail": repr(exc)}
    out["local_fallback_marker"] = (WORK / "after-worker-stop.txt").is_file()
    out["post_stop_shell_items"] = [frame["params"]["item"] for frame in received
        if frame.get("method") in ("item/started", "item/completed")
        and frame["params"]["item"].get("id") == "stop-shell"]
finally:
    out["model_requests"] = model.requests
    out["protected_canaries_unchanged"] = all(hashlib.sha256(p.read_bytes()).hexdigest() == h for p, h in FILE_SNAPSHOTS.items())
    outfile("receipt.json", out)
    if control is not None:
        control.stdin.close()
        out["control_exit"] = stop_process(control, 3)
    outfile("receipt.json", out)
    model.shutdown()

print(json.dumps({"evidence": str(ROOT), "route": out.get("route_written"), "files": out.get("files"),
                  "fallback": out.get("local_fallback_marker"), "requests": out["model_requests"]}, ensure_ascii=False))
