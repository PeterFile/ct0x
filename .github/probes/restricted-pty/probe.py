import argparse
import array
import base64
import errno
import fcntl
import json
import os
import pty
import select
import signal
import socket
import subprocess
import tempfile
import termios
import time
from pathlib import Path

CAPACITY = 65536
KEYS = b"x\x1b[A\xc3\xa9\n"


class Lines:
    def __init__(self, fd):
        self.fd = fd
        self.pending = bytearray()

    def frame(self, timeout=5):
        end = time.monotonic() + timeout
        while b"\n" not in self.pending:
            if not select.select([self.fd], [], [], max(0, end - time.monotonic()))[0]:
                raise TimeoutError("control frame deadline")
            part = os.read(self.fd, 4096)
            if not part:
                raise EOFError("control closed")
            self.pending.extend(part)
            if len(self.pending) > 8192:
                raise ValueError("control frame exceeds budget")
        point = self.pending.index(10)
        frame = json.loads(self.pending[:point])
        del self.pending[:point + 1]
        return frame


def transmit(fd, frame):
    data = json.dumps(frame, separators=(",", ":")).encode() + b"\n"
    if len(data) > 4096 or os.write(fd, data) != len(data):
        raise ValueError("cannot transmit bounded control frame")


def ready_fd(fd, timeout):
    poll = select.poll()
    poll.register(fd, select.POLLIN)
    return bool(poll.poll(timeout))


class Terminal:
    def __init__(self, master):
        self.master = master
        self.prefix = bytearray()
        self.tail = bytearray()
        self.seen = 0
        self.high = 0
        self.closed = False

    def receive(self, until=None):
        end = time.monotonic() + 4
        while not self.closed and (until is None or until not in self.tail):
            if not select.select([self.master], [], [], max(0, end - time.monotonic()))[0]:
                raise TimeoutError(f"terminal deadline waiting for {until!r}")
            try:
                chunk = os.read(self.master, 4096)
            except OSError as exc:
                if exc.errno != errno.EIO:
                    raise
                chunk = b""
            if not chunk:
                self.closed = True
                break
            self.seen += len(chunk)
            self.prefix.extend(chunk[:max(0, 1024 - len(self.prefix))])
            keep = CAPACITY - len(chunk)
            if len(self.tail) > keep:
                del self.tail[:len(self.tail) - keep]
            self.tail.extend(chunk)
            self.high = max(self.high, len(self.tail))
        if until is not None and until not in self.tail:
            raise RuntimeError(f"terminal ended before {until!r}, data={bytes(self.prefix)!r}")

    def receipt(self):
        return {"bytes": self.seen, "peak_retained": self.high, "retained_from": self.seen - len(self.tail),
                "closed": self.closed, "prefix_hex": self.prefix.hex(), "tail_hex": self.tail[-48:].hex()}


def launch_child(mode, master, slave, foreign, other_tty):
    ready, ready_write = os.pipe()
    permit_read, permit = os.pipe()
    termios.tcsetwinsize(master, (24, 80))

    def terminal_child():
        os.setsid()
        fcntl.ioctl(0, termios.TIOCSCTTY, 0)

    fds = (ready_write, permit_read, foreign) if foreign >= 0 else (ready_write, permit_read)
    proc = subprocess.Popen(["/probe/fixture", mode, str(ready_write), str(permit_read), str(foreign),
                             "/canary/credential", other_tty, "/canary/host.sock"],
                            stdin=slave, stdout=slave, stderr=slave, cwd="/work",
                            env={"HOME": "/work", "TERM": "xterm-256color", "LANG": "C"},
                            preexec_fn=terminal_child, pass_fds=fds)
    for fd in (slave, ready_write, permit_read):
        os.close(fd)
    return proc, ready, permit


def inside(mode, generation, fence_fd):
    fence = socket.socket(fileno=fence_fd)
    namespace = {axis: os.readlink(f"/proc/self/ns/{axis}") for axis in ("pid", "net", "ipc", "mnt")}
    if [name for _, name in socket.if_nameindex()] != ["lo"]:
        raise RuntimeError("probe intended only private loopback")
    stock = subprocess.run(["/probe/fixture", "stock"], cwd="/work", stdin=subprocess.DEVNULL,
                           capture_output=True, timeout=4, check=True, env={"LC_ALL": "C"})
    master, slave = pty.openpty()
    other_master, other_slave = pty.openpty()
    other_tty = os.ttyname(other_slave)
    own_tty = os.ttyname(slave)
    foreign = other_slave if mode == "normal" else -1
    proc, ready, permit = launch_child(mode, master, slave, foreign, other_tty)
    os.close(other_slave)
    try:
        if not ready_fd(ready, 4000):
            raise TimeoutError("sandboxed child never reached permit gate")
        message = os.read(ready, 128).decode().strip()
        if not message.startswith("landlock_abi="):
            status = proc.wait(timeout=2)
            terminal = Terminal(master)
            terminal.receive()
            raise RuntimeError(f"worker startup failed ({status=}, {message=}, terminal={bytes(terminal.prefix)!r})")
        abi = int(message.removeprefix("landlock_abi="))
        assert abi >= 6 and os.getsid(proc.pid) == os.getpgid(proc.pid) == proc.pid
        assert proc.poll() is None and not ready_fd(master, 100)
        terminal = Terminal(master)
        evidence = {"event": "ready", "generation": generation, "landlock_abi": abi,
                    "namespace": namespace, "devpts": os.stat("/dev/pts").st_dev,
                    "own_tty": own_tty, "other_tty": other_tty, "output_before_permit": False,
                    "stock": stock.stdout.decode().strip(), "resource_held": True, "task_outcome": None}
        pidfd = os.pidfd_open(1, 0)
        try:
            fence.sendmsg([json.dumps(evidence).encode()], [(socket.SOL_SOCKET, socket.SCM_RIGHTS, array.array("i", [pidfd]))])
        finally:
            os.close(pidfd)
            fence.close()
        control = Lines(0)

        def expect(operation):
            envelope = control.frame()
            assert envelope.pop("op") == operation and envelope.pop("generation") == generation
            return envelope

        def outcome(event, **extra):
            transmit(1, {"event": event, "generation": generation, "task_outcome": None, **extra})

        if mode == "withdraw":
            assert expect("withdraw") == {}
            os.close(permit)
            permit = -1
            terminal.receive()
            assert proc.wait(timeout=4) == 124 and terminal.seen == 0
        else:
            assert expect("permit") == {}
            os.write(permit, b"P")
            os.close(permit)
            permit = -1
            terminal.receive(b"FIRST controlling=1\n")
            terminal.receive(b"INITIAL rows=24 cols=80 ioctl=0\n")
            outcome("first", retained=terminal.seen, stream_data=terminal.prefix.hex(), resource_held=True)
            if mode == "normal":
                assert expect("resize") == {"rows": 42, "cols": 132}
                termios.tcsetwinsize(master, (42, 132))
                terminal.receive(b"WINCH rows=42 cols=132 ioctl=0\n")
                outcome("resized", rows=42, cols=132, resource_held=True)
                keys = base64.b64decode(expect("input")["bytes"], validate=True)
                assert keys == KEYS and os.write(master, keys) == len(KEYS)
                terminal.receive()
                assert terminal.seen > 2000000 and terminal.high == CAPACITY and terminal.tail.endswith(b"TAIL\n")
                assert b"INPUT_HEX 781b5b41c3a90a" in terminal.prefix and b"TASK SUCCEEDED" in terminal.prefix
                assert b"SCOPE visible=1 credential_read=13" in terminal.prefix
            elif mode == "cancel":
                assert expect("cancel") == {} and proc.poll() is None
                outcome("cancel_requested", resource_held=True)
                assert os.getpgid(proc.pid) == proc.pid
                os.killpg(proc.pid, signal.SIGTERM)
                terminal.receive()
            elif mode == "unknown":
                terminal.receive()
                assert proc.poll() is None
                outcome("unknown", reason="tty_eof_without_wait", resource_held=True)
        result = proc.wait(timeout=4)
        expected = {"normal": 0, "withdraw": 124, "cancel": -signal.SIGTERM, "unknown": 7}[mode]
        assert result == expected, (mode, result, bytes(terminal.prefix))
        try:
            os.killpg(proc.pid, 0)
        except ProcessLookupError:
            pass
        else:
            raise RuntimeError("worker process group still exists")
        outcome("child_waited", status=result, group_absent=True, capture=terminal.receipt(), resource_held=True)
    finally:
        if permit >= 0:
            os.close(permit)
        for fd in (master, other_master, ready):
            os.close(fd)
        if proc.poll() is None:
            proc.kill()
            proc.wait(timeout=3)


def scenario(folder, build, mode, generation, credential, host_socket):
    root = folder / mode
    work = root / "work"
    work.mkdir(parents=True, mode=0o700)
    host, inner = socket.socketpair(socket.AF_UNIX, socket.SOCK_SEQPACKET)
    args = ["/usr/bin/bwrap", "--unshare-user", "--unshare-ipc", "--unshare-pid", "--unshare-uts", "--unshare-net",
            "--disable-userns", "--die-with-parent", "--new-session", "--clearenv", "--dev", "/dev", "--proc", "/proc",
            "--ro-bind", "/usr", "/usr", "--symlink", "usr/bin", "/bin", "--symlink", "usr/lib", "/lib",
            "--symlink", "usr/lib64", "/lib64", "--ro-bind", "/etc/ld.so.cache", "/etc/ld.so.cache",
            "--tmpfs", "/tmp", "--chdir", "/work", "--bind", str(work), "/work",
            "--ro-bind", str(credential), "/canary/credential", "--ro-bind", str(host_socket), "/canary/host.sock",
            "--ro-bind", str(build / "fixture"), "/probe/fixture", "--ro-bind", str(Path(__file__).resolve()), "/probe/probe.py",
            "--setenv", "PATH", "/usr/bin:/bin", "--setenv", "LANG", "C", "/usr/bin/python3", "/probe/probe.py",
            "--inner", mode, str(generation), str(inner.fileno())]
    with (root / "stderr.log").open("wb") as stderr, (root / "frames.jsonl").open("w") as frames:
        proc = subprocess.Popen(args, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=stderr,
                                pass_fds=(inner.fileno(),), env={"PATH": "/usr/bin:/bin", "LC_ALL": "C", "AW_PTY_HOST_ONLY": "fixture"})
        inner.close()
        host.settimeout(8)
        nsfd = None
        def record(frame):
            assert frame["generation"] == generation and frame["task_outcome"] is None
            frames.write(json.dumps(frame) + "\n")
            frames.flush()
            return frame
        try:
            rights = array.array("i")
            data, anc, flags, _ = host.recvmsg(4096, socket.CMSG_SPACE(rights.itemsize), socket.MSG_CMSG_CLOEXEC)
            for level, kind, payload in anc:
                assert level == socket.SOL_SOCKET and kind == socket.SCM_RIGHTS
                rights.frombytes(payload[:rights.itemsize])
            assert flags == 0 or flags == socket.MSG_CMSG_CLOEXEC
            if len(rights) != 1:
                raise RuntimeError(f"kernel supervisor failed before readiness ({data=}, {flags=}); see {root / 'stderr.log'}")
            nsfd = rights[0]
            assert not ready_fd(nsfd, 0)
            received = record(json.loads(data))
            assert received["event"] == "ready" and received["output_before_permit"] is False
            assert received["devpts"] != os.stat("/dev/pts").st_dev
            for axis, value in received["namespace"].items():
                assert value != os.readlink(f"/proc/self/ns/{axis}"), (axis, value)
            control = Lines(proc.stdout.fileno())

            def expect(event):
                value = record(control.frame())
                assert value["event"] == event, value
                return value

            def send(op, **options):
                value = {"op": op, "generation": generation, **options}
                transmit(proc.stdin.fileno(), value)
                frames.write(json.dumps({"direction": "host", **value}) + "\n")
                frames.flush()

            if mode == "withdraw":
                send("withdraw")
            else:
                send("permit")
                expect("first")
                if mode == "normal":
                    send("resize", rows=42, cols=132)
                    expect("resized")
                    send("input", bytes=base64.b64encode(KEYS).decode())
                elif mode == "cancel":
                    send("cancel")
                    expect("cancel_requested")
                elif mode == "unknown":
                    assert expect("unknown")["resource_held"] and not ready_fd(nsfd, 0)
            child = expect("child_waited")
            assert child["resource_held"] is True
            proc.stdin.close()
            assert proc.wait(timeout=5) == 0 and ready_fd(nsfd, 3000)
            result = {"normal": "exited", "cancel": "cancelled", "unknown": "exited", "withdraw": "not_started"}[mode]
            receipt = record({"event": "drained", "generation": generation, "state": result, "mode": mode,
                              "child_status": child["status"], "pid_namespace_waited": True,
                              "resource_held": False, "task_outcome": None})
            return receipt
        finally:
            if nsfd is not None:
                os.close(nsfd)
            host.close()
            if proc.poll() is None:
                proc.kill()
                proc.wait(timeout=5)


def outside(folder, build):
    folder.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="aw-pty-canary-") as tmp, socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as listener:
        tmp = Path(tmp)
        credential = tmp / "credential"
        credential.write_text("synthetic fixture\n")
        host_socket = tmp / "named.sock"
        listener.bind(str(host_socket))
        listener.listen(1)
        for generation, mode in enumerate(("normal", "withdraw", "cancel", "unknown"), 1):
            print(json.dumps(scenario(folder, build, mode, generation, credential, host_socket)), flush=True)
        assert credential.read_text() == "synthetic fixture\n" and not ready_fd(listener.fileno(), 0)
        assert (folder / "normal/work/private-output").read_bytes() == b"ok"


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--inner", nargs=3)
    parser.add_argument("--evidence", type=Path)
    parser.add_argument("--build", type=Path)
    parsed = parser.parse_args()
    if parsed.inner:
        inside(parsed.inner[0], int(parsed.inner[1]), int(parsed.inner[2]))
    else:
        outside(parsed.evidence.resolve(), parsed.build.resolve())
