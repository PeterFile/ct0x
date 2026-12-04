import errno
import hashlib
import hmac
import http.client
import json
import os
import socket
import socketserver
import subprocess
import threading
from http.server import BaseHTTPRequestHandler
from pathlib import Path

import fixture

PORT = 31843
BROKER = "/aw-model.sock"
ADAPTER = "/opt/opencode"
CWD = Path("/scratch/cwd")
SESSION_KEY = "synthetic-run-capability-not-a-model-account"
MODEL_ROUTE = "/v1/chat/completions"
MAX_REQUEST = 1048576

def reject(operation, errors):
    try:
        operation()
    except OSError as error:
        if error.errno in errors:
            return error.errno
        raise
    raise AssertionError("expected isolated synthetic canary to fail")

def output(path, item):
    path.write_text(json.dumps(item, indent=2) + "\n")

def loopback_connect(port):
    with socket.create_connection(("127.0.0.1", port), timeout=1):
        pass

def child_checks(parent, negative_port, protected, output_dir):
    interfaces = [name for _, name in socket.if_nameindex()]
    child = os.readlink("/proc/self/ns/net")
    if child == parent or interfaces != ["lo"]:
        raise RuntimeError(f"unexpected namespace {child} {interfaces}")
    denied_file = reject(lambda: Path(protected).read_bytes(), {errno.ENOENT, errno.EPERM, errno.EACCES})
    denied_host_tcp = reject(lambda: loopback_connect(negative_port), {errno.ECONNREFUSED, errno.EPERM, errno.EACCES})
    output(output_dir / "namespace.json", {"host": parent, "private": child, "interfaces": interfaces,
          "synthetic_host_file_errno": denied_file, "synthetic_host_listener_errno": denied_host_tcp})

class UntrustedRelay(socketserver.StreamRequestHandler):
    def handle(self):
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as peer:
            peer.settimeout(8)
            peer.connect(BROKER)
            def copy(src, dst):
                try:
                    while data := src.recv(16384):
                        dst.sendall(data)
                except OSError:
                    pass
                try:
                    dst.shutdown(socket.SHUT_WR)
                except OSError:
                    pass
            forward = threading.Thread(target=copy, args=(self.request, peer))
            forward.start()
            copy(peer, self.request)
            forward.join(10)

class ThreadedIPv4(socketserver.ThreadingTCPServer):
    daemon_threads = True
    allow_reuse_address = True

class ThreadedUnix(socketserver.ThreadingUnixStreamServer):
    daemon_threads = True

def host_broker(sock, target, evidence):
    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *_):
            pass

        def do_GET(self):
            fixture.append(evidence / "broker.jsonl", {"status": 405, "method": self.command})
            self.send_error(405)

        def do_POST(self):
            expected = "Bearer " + SESSION_KEY
            if self.path != MODEL_ROUTE or not hmac.compare_digest(self.headers.get("Authorization", ""), expected):
                fixture.append(evidence / "broker.jsonl", {"status": 403, "method": self.command, "path": self.path})
                self.send_error(403)
                return
            try:
                size = int(self.headers.get("Content-Length", "0"))
                if not 0 < size <= MAX_REQUEST:
                    raise ValueError("size")
                incoming = json.loads(self.rfile.read(size))
                if incoming.get("model") != fixture.MODEL or incoming.get("stream") is not True:
                    raise ValueError("model or stream")
                data = json.dumps(incoming).encode()
            except (ValueError, AttributeError):
                self.send_error(400)
                return
            with _client(target) as client:
                client.request("POST", MODEL_ROUTE, data, {"Content-Type": "application/json", "Accept": "text/event-stream"})
                response = client.getresponse()
                if response.status != 200 or not response.getheader("Content-Type", "").startswith("text/event-stream"):
                    self.send_error(502)
                    return
                fixture.append(evidence / "broker.jsonl", {"status": 200, "path": MODEL_ROUTE, "upstream_authorization": False})
                self.send_response(200)
                self.send_header("Content-Type", "text/event-stream")
                self.send_header("Connection", "close")
                self.end_headers()
                while data := response.read1(16384):
                    self.wfile.write(data)
                    self.wfile.flush()

    return ThreadedUnix(str(sock), Handler)

class _client(http.client.HTTPConnection):
    def __init__(self, port):
        super().__init__("127.0.0.1", port, timeout=10)
    def __enter__(self):
        return self
    def __exit__(self, *args):
        self.close()

def launch(server):
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    return thread

def rejected_requests():
    cases = [
        ("GET", MODEL_ROUTE, None, {}),
        ("POST", "/fixture/session", "{}", {"Authorization": "Bearer " + SESSION_KEY}),
        ("POST", MODEL_ROUTE, "{}", {}),
        ("POST", MODEL_ROUTE, '{"model":"other","stream":true}', {"Authorization": "Bearer " + SESSION_KEY}),
    ]
    statuses = []
    for method, path, data, headers in cases:
        with _client(PORT) as client:
            client.request(method, path, data, headers)
            result = client.getresponse()
            statuses.append(result.status)
    if statuses != [405, 403, 403, 400]:
        raise RuntimeError(f"broker admitted an invalid request {statuses}")
    return statuses

def child(evidence, parent, negative_port, protected):
    child_checks(parent, negative_port, protected, evidence)
    relay = ThreadedIPv4(("127.0.0.1", PORT), UntrustedRelay)
    serving = launch(relay)
    try:
        output(evidence / "broker-negatives.json", rejected_requests())
        for part in ("home","config","data","cache","state","tmp","cwd"):
            (Path("/scratch") / part).mkdir(exist_ok=True)
        file = CWD / "synthetic-read.txt"
        file.write_text(fixture.READ_MARKER + "\n")
        config = {"model": f"fixture/{fixture.MODEL}", "providers": {"fixture": {
            "name": "Verified local scope", "package": "@opencode/ai/providers/openai-compatible", "env": ["AW_OPENCODE_TEST_KEY"],
            "settings": {"baseURL": f"http://127.0.0.1:{PORT}/v1", "timeout": 8000},
            "models": {fixture.MODEL: {"name": "Local read fixture", "limit": {"context": 16000, "output": 1000},
                                     "capabilities": {"toolCall": True}}}}}}
        path = Path("/scratch/config/opencode.json")
        output(path, config)
        env = {"HOME": "/scratch/home", "XDG_CONFIG_HOME": "/scratch/config", "XDG_DATA_HOME": "/scratch/data",
               "XDG_CACHE_HOME": "/scratch/cache", "XDG_STATE_HOME": "/scratch/state", "TMPDIR": "/scratch/tmp",
               "PATH": "/usr/bin:/bin", "LANG": "C.UTF-8", "CI": "true", "DO_NOT_TRACK": "1", "OPENCODE_CONFIG": str(path),
               "AW_OPENCODE_TEST_KEY": SESSION_KEY, "OPENCODE_DISABLE_AUTOUPDATE": "true",
               "OPENCODE_DISABLE_MODELS_FETCH": "true", "OPENCODE_DISABLE_DEFAULT_PLUGINS": "true"}
        with Path(ADAPTER).open("rb") as binary:
            digest = hashlib.file_digest(binary, "sha256").hexdigest()
        answer = fixture.run_wire(evidence, [ADAPTER, "--print-logs", "acp"], CWD, env, file, True, digest)
        if answer.get("error") or answer.get("exit") != 0:
            raise RuntimeError(f"OpenCode failed: {answer}")
    finally:
        relay.shutdown()
        serving.join(5)
        relay.server_close()

def parent(binary, scripts, stage, evidence):
    fixture_path = CWD / "synthetic-read.txt"
    protected = stage / "synthetic-host-credentials.txt"
    protected.write_text("synthetic credential fixture\n", encoding="utf-8")
    model = fixture.mock(evidence, fixture_path)
    unrelated = fixture.mock(evidence, fixture_path)
    broker_socket = stage / "model.sock"
    gate = host_broker(broker_socket, model.server_port, evidence)
    os.chmod(broker_socket, 0o600)
    for server in (model, unrelated, gate):
        launch(server)
    try:
        parent_net = os.readlink("/proc/self/ns/net")
        args = ["bwrap", "--unshare-user", "--unshare-ipc", "--unshare-pid", "--unshare-uts", "--unshare-net",
                "--die-with-parent", "--new-session", "--disable-userns", "--clearenv",
                "--ro-bind", "/usr", "/usr", "--symlink", "usr/bin", "/bin", "--symlink", "usr/lib", "/lib",
                "--symlink", "usr/lib64", "/lib64", "--dir", "/etc", "--ro-bind", "/etc/ld.so.cache", "/etc/ld.so.cache",
                "--dev", "/dev", "--proc", "/proc", "--tmpfs", "/tmp", "--tmpfs", "/scratch",
                "--ro-bind", str(binary), ADAPTER, "--ro-bind", str(scripts), "/probe",
                "--ro-bind", str(broker_socket), BROKER, "--bind", str(evidence), "/evidence",
                "--setenv", "PATH", "/usr/bin:/bin", "--chdir", "/scratch",
                "/usr/bin/python3", "/probe/namespace.py", "child", "/evidence", parent_net, str(unrelated.server_port), str(protected)]
        call = subprocess.run(args, check=False, timeout=105)
        if call.returncode:
            raise RuntimeError(f"private namespace fixture failed: {call.returncode}")
    finally:
        for server in (model, unrelated, gate):
            server.shutdown()
            server.server_close()
    receipt = json.loads((evidence / "receipt.json").read_text())
    fixture.verify(evidence, receipt, True)
    print("private namespace, fixed target/port, no account, streamed ACP and tool states verified")

if __name__ == "__main__":
    import sys
    os.umask(0o077)
    if sys.argv[1] == "child":
        child(Path(sys.argv[2]), sys.argv[3], int(sys.argv[4]), sys.argv[5])
    else:
        parent(*(Path(p).resolve() for p in sys.argv[2:]))
