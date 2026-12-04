import base64
import errno
import hashlib
import json
import os
import queue
import socket
import ssl
import subprocess
import sys
import threading
import time
from pathlib import Path

ROOT = Path("/probe/fixture")
CONTROL = ROOT / "control"
PROFILE = CONTROL / "profile"
AUTH = ROOT / "synthetic-host/auth.json"
TOOLS = "/opt/codex/bin/codex"
SYNTHETIC_DOMAIN = "https://models.fixture.invalid"


def encoded(value):
    return json.dumps(value, separators=(",", ":"))


def ns_receipt():
    return {name: os.readlink(f"/proc/self/ns/{name}") for name in ("pid", "net")} | {
        "interfaces": sorted(name for _, name in socket.if_nameindex()),
    }


def deny(op):
    try:
        op()
    except OSError as error:
        return error.errno
    raise RuntimeError("unexpectedly authorized")


def worker(proxy_port):
    receipt = ns_receipt()
    with socket.socket(socket.AF_UNIX) as peer:
        receipt["unix_errno"] = deny(lambda: peer.connect("/probe/ipc/gate.sock"))
    with socket.socket() as peer:
        peer.settimeout(2)
        receipt["tcp_errno"] = deny(lambda: peer.connect(("127.0.0.1", proxy_port)))
    receipt["auth_errno"] = deny(AUTH.read_bytes)
    assert receipt["interfaces"] == ["lo"]
    assert receipt["unix_errno"] == receipt["auth_errno"] == errno.ENOENT
    assert receipt["tcp_errno"] == errno.ECONNREFUSED
    print(encoded(receipt))


def malformed_destination(proxy_port, authority):
    context = ssl.create_default_context(cafile=str(ROOT / "ca.pem"))
    with socket.create_connection(("127.0.0.1", proxy_port), timeout=4) as tcp:
        with context.wrap_socket(tcp, server_hostname="127.0.0.1") as proxy:
            proxy.sendall(f"CONNECT {authority} HTTP/1.1\r\nHost: {authority}\r\n\r\n".encode())
            return proxy.makefile("rb").readline(1024).decode().strip()


class RPC:
    def __init__(self, proc, trace_filter):
        self.proc = proc
        self.redact = trace_filter
        self.frames = queue.Queue()
        self.history = []
        self.next = 0
        threading.Thread(target=self.receive, daemon=True).start()

    def receive(self):
        try:
            for line in self.proc.stdout:
                frame = json.loads(line)
                with (ROOT / "control.stdout.jsonl").open("a") as log:
                    log.write(self.redact(encoded(frame)) + "\n")
                self.frames.put(frame)
        finally:
            self.frames.put(None)

    def wait(self, predicate, seconds=20):
        deadline = time.monotonic() + seconds
        for frame in self.history:
            if predicate(frame):
                return frame
        while time.monotonic() < deadline:
            frame = self.frames.get(timeout=max(0.05, deadline - time.monotonic()))
            if frame is None:
                raise RuntimeError("App Server closed stdout")
            self.history.append(frame)
            if predicate(frame):
                return frame
        raise RuntimeError("missing App Server frame")

    def request(self, method, params=None, notify=False):
        self.next += 1
        index = self.next
        frame = {"method": method}
        if params is not None:
            frame["params"] = params
        if not notify:
            frame["id"] = index
        line = encoded(frame)
        with (ROOT / "control.stdin.jsonl").open("a") as log:
            log.write(self.redact(line) + "\n")
        self.proc.stdin.write((line + "\n").encode())
        self.proc.stdin.flush()
        if not notify:
            return self.wait(lambda value: value.get("id") == index)

    def turn(self, thread, prompt):
        result = self.request("turn/start", {"threadId": thread, "environments": [], "approvalPolicy": "never",
                              "input": [{"type": "text", "text": prompt}]})
        turn = result["result"]["turn"]["id"]
        return self.wait(lambda value: value.get("method") == "turn/completed" and
                         value["params"]["turn"]["id"] == turn)["params"]["turn"]


def stop(proc):
    try:
        return proc.wait(timeout=3)
    except subprocess.TimeoutExpired:
        proc.terminate()
        try:
            return proc.wait(timeout=3)
        except subprocess.TimeoutExpired:
            proc.kill()
            return proc.wait(timeout=3)


def make_fixture(stage):
    payer = Path(stage)
    account = {
        "email": "fixture@example.invalid", "exp": int(time.time()) + 3600,
        "https://api.openai.com/auth": {"chatgpt_plan_type": "plus", "chatgpt_user_id": "fixture-user",
                                        "chatgpt_account_id": "fixture-account"},
    }

    def fake_jwt(payload):
        body = base64.urlsafe_b64encode(encoded(payload).encode()).decode().rstrip("=")
        return f"Zml4dHVyZQ.{body}.Zml4dHVyZQ"

    token = fake_jwt(account | {"type": "access"})
    fixture = {"auth_mode": "chatgpt", "last_refresh": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
               "tokens": {"id_token": fake_jwt(account), "access_token": token,
        "refresh_token": "synthetic-refresh-offline", "account_id": "fixture-account",
        "oauth_provenance": {"issuer": SYNTHETIC_DOMAIN, "client_id": "fixture-client"}}}
    (payer / "fixture/synthetic-host/auth.json").write_text(encoded(fixture) + "\n")
    (payer / "fixture-access").write_text(token + "\n")


def control():
    receipt = ns_receipt()
    assert receipt["interfaces"] == ["lo"]
    snapshot = hashlib.sha256(AUTH.read_bytes()).hexdigest()
    known = json.loads(AUTH.read_text())["tokens"]
    tokens = [known[key] for key in ("id_token", "access_token", "refresh_token")]

    def redact(line):
        for token in tokens:
            line = line.replace(token, "<synthetic-redacted>")
        return line

    proxy = None
    proc = None
    watcher = None
    denied_connections = []
    stopped = threading.Event()
    with socket.socket() as denied_listener:
        denied_listener.bind(("127.0.0.1", 0))
        denied_listener.listen(8)
        denied_listener.settimeout(0.2)
        denied_port = denied_listener.getsockname()[1]

        def watch():
            while not stopped.is_set():
                try:
                    peer, _ = denied_listener.accept()
                except TimeoutError:
                    continue
                with peer:
                    denied_connections.append(True)

        watcher = threading.Thread(target=watch, daemon=True)
        watcher.start()
        try:
            proxy = subprocess.Popen(["/probe/egress", "proxy", str(ROOT / "proxy.pem"), str(ROOT / "proxy.key")],
                                     stdout=subprocess.PIPE, stderr=(ROOT / "proxy.stderr.log").open("wb"),
                                     env={"PATH": "/usr/bin:/bin", "LC_ALL": "C"})
            proxy_port = int(proxy.stdout.readline().strip())
            (ROOT / "proxy-port").write_text(f"{proxy_port}\n")
            end = time.monotonic() + 20
            while not (ROOT / "worker-checked").exists() and time.monotonic() < end:
                time.sleep(0.03)
            assert (ROOT / "worker-checked").exists()
            receipt["blocked_connect_requests"] = {
                authority: malformed_destination(proxy_port, authority)
                for authority in ("outside.fixture.invalid:443", "models.fixture.invalid:444")
            }
            assert all("403 Forbidden" in result for result in receipt["blocked_connect_requests"].values())

            (PROFILE / "environments.toml").write_text('default = "none"\ninclude_local = false\n')
            (PROFILE / "config.toml").write_text(f'''model = "gpt-6.2-sol"
model_provider = "fixture"
chatgpt_base_url = "{SYNTHETIC_DOMAIN}/backend-api"
cli_auth_credentials_store = "file"
approval_policy = "never"
project_doc_max_bytes = 0
check_for_update_on_startup = false
web_search = "disabled"
notify = []
[model_providers.fixture]
name = "Synthetic Offline HTTPS Fixture"
base_url = "{SYNTHETIC_DOMAIN}/v1"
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
shell_tool = false
unified_exec = false
view_image = false
respect_system_proxy = false
system_proxy_fallback = false
[agents]
enabled = false
''')
            env = {"PATH": "/usr/bin:/bin", "LC_ALL": "C", "HOME": str(CONTROL), "CODEX_HOME": str(PROFILE),
                   "TMPDIR": str(CONTROL / "tmp"), "CODEX_CA_CERTIFICATE": str(ROOT / "ca.pem"),
                   "HTTPS_PROXY": f"https://127.0.0.1:{proxy_port}", "NO_PROXY": "127.0.0.1,localhost",
                   "CODEX_REFRESH_TOKEN_URL_OVERRIDE": f"https://127.0.0.1:{denied_port}/oauth/token",
                   "CODEX_REVOKE_TOKEN_URL_OVERRIDE": f"https://127.0.0.1:{denied_port}/oauth/revoke"}
            scope = ["/probe/scope", "control", str(proxy_port)]
            step = subprocess.run(
                [*scope, "/usr/bin/python3", "-I", "-c",
                 "import errno, pathlib, socket, sys\n"
                 "try:\n socket.create_connection(('127.0.0.1', int(sys.argv[1])), timeout=2)\n"
                 "except OSError as err:\n print(err.errno); assert err.errno in (errno.EPERM, errno.EACCES)\n"
                 "else: raise RuntimeError('OAuth port reached')\n"
                 "try:\n pathlib.Path(sys.argv[2]).open('r+')\n"
                 "except OSError as err:\n print(err.errno); assert err.errno in (errno.EPERM, errno.EACCES, errno.EROFS)\n"
                 "else: raise RuntimeError('auth writable')\n",
                 str(denied_port), str(PROFILE / "auth.json")],
                cwd=CONTROL, env=env, check=True, capture_output=True, text=True, timeout=6)
            receipt["oauth_and_auth_write_errno"] = [int(value) for value in step.stdout.splitlines()]
            receipt["version"] = subprocess.check_output([*scope, TOOLS, "--version"], cwd=CONTROL, env=env,
                                                           timeout=5, text=True).strip()
            assert receipt["version"] == "codex-cli 0.172.0"
            proc = subprocess.Popen([*scope, TOOLS, "app-server", "--strict-config", "--listen", "stdio://"],
                                    env=env, cwd=CONTROL, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                    stderr=(ROOT / "control.stderr.log").open("wb"))
            rpc = RPC(proc, redact)
            receipt["initialize"] = rpc.request("initialize", {"clientInfo": {"name": "aw_linux_egress_fixture", "version": "1"},
                                                              "capabilities": {"experimentalApi": True}})
            rpc.request("initialized", notify=True)
            receipt["account"] = rpc.request("account/read", {"refreshToken": False})
            thread = rpc.request("thread/start", {"cwd": str(CONTROL), "ephemeral": True, "model": "gpt-6.2-sol",
                                                  "modelProvider": "fixture", "environments": [], "approvalPolicy": "never"})
            receipt["thread_environments"] = thread["result"]["thread"]["environments"]
            receipt["positive"] = rpc.turn(thread["result"]["thread"]["id"], "fixture-positive")
            receipt["unauthorized"] = rpc.turn(thread["result"]["thread"]["id"], "fixture-trigger-401")
            receipt["denied_url"] = env["CODEX_REFRESH_TOKEN_URL_OVERRIDE"]
        finally:
            if proc is not None:
                proc.stdin.close()
                receipt["control_exit"] = stop(proc)
            if proxy is not None:
                proxy.terminate()
                receipt["proxy_exit"] = stop(proxy)
            stopped.set()
            watcher.join(timeout=1)
            receipt["oauth_denied_tcp_accepts"] = len(denied_connections)
            receipt["auth_unchanged"] = snapshot == hashlib.sha256(AUTH.read_bytes()).hexdigest()
            (ROOT / "control.json").write_text(redact(encoded(receipt)) + "\n")


if sys.argv[1] == "control":
    control()
elif sys.argv[1] == "worker":
    worker(int(sys.argv[2]))
elif sys.argv[1] == "prepare":
    make_fixture(sys.argv[2])
else:
    raise ValueError("unexpected fixture mode")
