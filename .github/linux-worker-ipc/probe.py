#!/usr/bin/env python3
import argparse
import errno
import json
import os
import platform
import shutil
import socket
import subprocess
import sys
import tempfile
import time
from pathlib import Path

AUTH = Path("/private/auth.json")
CHECKOUT = Path("/checkout")
UNIX_SOCKET = "/peer/fixture.sock"
RECEIPT = "receipt="
TIMEOUT = 8


def denied(operation, allowed_errors):
    try:
        operation()
    except OSError as error:
        if error.errno in allowed_errors:
            return error.errno
        raise
    raise RuntimeError("unexpectedly authorized")


def namespaces():
    return {name: os.readlink(f"/proc/self/ns/{name}") for name in ("pid", "net")}


def connect_path():
    deadline = time.monotonic() + TIMEOUT
    while True:
        client = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        try:
            client.connect(UNIX_SOCKET)
            return client
        except (FileNotFoundError, ConnectionRefusedError):
            client.close()
            if time.monotonic() >= deadline:
                raise
            time.sleep(0.025)


def open_endpoint(role, descriptor):
    if descriptor is not None:
        return socket.socket(fileno=descriptor)
    if role == "worker":
        return connect_path()
    with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as listener:
        os.umask(0o077)
        listener.bind(UNIX_SOCKET)
        listener.listen(1)
        listener.settimeout(TIMEOUT)
        endpoint, _ = listener.accept()
        return endpoint


def endpoint(role, descriptor, host_smoke):
    receipt = {"role": role}
    if not host_smoke:
        receipt["namespaces"] = namespaces()
        receipt["interfaces"] = sorted(name for _, name in socket.if_nameindex())
        if role == "control":
            receipt["auth_read"] = AUTH.read_text() == "synthetic-control-fixture\n"
            receipt["auth_write_errno"] = denied(lambda: AUTH.write_text("unexpected"), {errno.EROFS})
            receipt["checkout_write_errno"] = denied(
                lambda: (CHECKOUT / "control.txt").write_text("unexpected"), {errno.EROFS}
            )
        else:
            receipt["auth_read_errno"] = denied(AUTH.read_text, {errno.ENOENT})
            (CHECKOUT / "worker.txt").write_text("authorized worker fixture\n")
            if descriptor is None:
                receipt["peer_write_errno"] = denied(
                    lambda: (Path(UNIX_SOCKET).parent / "unexpected.txt").write_text("unexpected"),
                    {errno.EROFS},
                )
    with open_endpoint(role, descriptor) as peer:
        peer.settimeout(TIMEOUT)
        with peer.makefile("rb") as incoming:
            if role == "worker":
                peer.sendall(b"fixture ping\n")
                assert incoming.readline(64) == b"fixture pong\n"
            else:
                assert incoming.readline(64) == b"fixture ping\n"
                peer.sendall(b"fixture pong\n")
    receipt["round_trip"] = True
    print(RECEIPT + json.dumps(receipt), flush=True)


def command(role, fixture, descriptor, host_smoke):
    args = ["--endpoint", role]
    if descriptor is not None:
        args += ["--descriptor", str(descriptor)]
    script = Path(__file__).resolve()
    if host_smoke:
        return [sys.executable, "-I", str(script), *args, "--host-smoke"]
    mount_checkout = "--bind" if role == "worker" else "--ro-bind"
    prefix = [
        "bwrap", "--unshare-user", "--unshare-ipc", "--unshare-pid", "--unshare-uts",
        "--unshare-net", "--die-with-parent", "--new-session", "--clearenv",
        "--setenv", "PATH", "/usr/bin:/bin", "--setenv", "LC_ALL", "C",
        "--ro-bind", "/usr", "/usr", "--symlink", "usr/bin", "/bin",
        "--symlink", "usr/lib", "/lib", "--symlink", "usr/lib64", "/lib64",
        "--dev", "/dev", "--proc", "/proc", "--dir", "/etc",
        "--ro-bind", "/etc/ld.so.cache", "/etc/ld.so.cache",
        "--ro-bind", str(script), "/probe.py",
        mount_checkout, str(fixture / "checkout"), str(CHECKOUT),
    ]
    if role == "control":
        prefix += ["--ro-bind", str(fixture / "private"), "/private"]
    else:
        prefix += ["--dir", "/private"]
    if descriptor is None:
        mount_peer = "--bind" if role == "control" else "--ro-bind"
        prefix += [mount_peer, str(fixture / "peer"), "/peer"]
    return [*prefix, "--chdir", "/", "--", "/usr/bin/python3", "-I", "/probe.py", *args]


def run_variant(fixture, transport, host_smoke):
    for name in ("checkout", "peer", "private"):
        (fixture / name).mkdir()
    canary = fixture / "private" / "auth.json"
    canary.write_text("synthetic-control-fixture\n")
    children = {}
    sockets = socket.socketpair() if transport == "fd" else (None, None)
    try:
        for role, sock in zip(("control", "worker"), sockets):
            fd = None if sock is None else sock.fileno()
            children[role] = subprocess.Popen(
                command(role, fixture, fd, host_smoke),
                stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                text=True, pass_fds=() if fd is None else (fd,),
            )
            if sock is not None:
                sock.close()
        observations = {}
        for role, child in children.items():
            stdout, stderr = child.communicate(timeout=TIMEOUT + 5)
            if child.returncode:
                raise RuntimeError(f"{transport}/{role}: exit {child.returncode}\n{stdout}{stderr}")
            if not stdout.startswith(RECEIPT):
                raise RuntimeError(f"{transport}/{role}: missing receipt\n{stdout}{stderr}")
            observations[role] = json.loads(stdout.removeprefix(RECEIPT))
        assert all(result["round_trip"] for result in observations.values())
        if not host_smoke:
            parent = namespaces()
            for name in parent:
                assert len({parent[name], *(r["namespaces"][name] for r in observations.values())}) == 3
            assert all(r["interfaces"] == ["lo"] for r in observations.values())
            assert observations["control"]["auth_read"]
            assert not (fixture / "checkout" / "control.txt").exists()
            assert (fixture / "checkout" / "worker.txt").read_text() == "authorized worker fixture\n"
            assert canary.read_text() == "synthetic-control-fixture\n"
            assert not (fixture / "peer" / "unexpected.txt").exists()
        return observations
    finally:
        for sock in sockets:
            if sock is not None:
                sock.close()
        for child in children.values():
            if child.poll() is None:
                child.kill()
                child.communicate(timeout=3)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--endpoint", choices=("control", "worker"))
    parser.add_argument("--descriptor", type=int)
    parser.add_argument("--host-smoke", action="store_true")
    parser.add_argument("--transport", choices=("fd", "pathname"))
    args = parser.parse_args()
    if args.endpoint:
        endpoint(args.endpoint, args.descriptor, args.host_smoke)
        return
    if args.host_smoke:
        if args.transport == "pathname":
            parser.error("--host-smoke supports only inherited descriptors")
        transports = ("fd",)
    else:
        if platform.system() != "Linux" or not shutil.which("bwrap"):
            parser.error("Linux with bubblewrap is required; --host-smoke only checks inherited descriptor I/O")
        transports = (args.transport,) if args.transport else ("fd", "pathname")
    result = {"scope": "host-transport-only" if args.host_smoke else "linux-bubblewrap",
              "platform": platform.system(), "transports": {}}
    if not args.host_smoke:
        result["bwrap_version"] = subprocess.check_output(["bwrap", "--version"], text=True).strip()
        result["kernel_release"] = platform.release()
    for transport in transports:
        with tempfile.TemporaryDirectory(prefix="aw-linux-peer-", dir=Path(__file__).resolve().parent) as fixture:
            result["transports"][transport] = run_variant(Path(fixture), transport, args.host_smoke)
    print(json.dumps(result, indent=2, sort_keys=True))


if __name__ == "__main__":
    main()
