import json
import os
import shutil
import signal
import subprocess
import sys
from pathlib import Path


def run(root, label, command, cwd, env):
    with (root / f"{label}.stdout").open("wb") as stdout, (root / f"{label}.stderr").open("wb") as stderr:
        child = subprocess.Popen(command, cwd=cwd, env=env, stdin=subprocess.DEVNULL,
                                 stdout=stdout, stderr=stderr, start_new_session=True)
        timed_out = False
        try:
            status = child.wait(timeout=8)
        except subprocess.TimeoutExpired:
            timed_out = True
            try:
                os.killpg(child.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
            status = child.wait(timeout=3)
    return {"exit": status, "timeout": timed_out, "cmd": command}


def main(root, pi, host_namespace):
    namespace = os.readlink("/proc/self/ns/net")
    interfaces = sorted(line.split(":", 1)[0].strip() for line in Path("/proc/net/dev").read_text().splitlines()[2:])
    if namespace == host_namespace or interfaces != ["lo"]:
        raise RuntimeError("Diagnostic requires isolated loopback-only network")
    (root / "namespace.json").write_text(json.dumps({"host": host_namespace, "fixture": namespace,
                                                     "interfaces": interfaces}, indent=2) + "\n")
    cwd = root / "checkout"
    cwd.mkdir()
    control = root / "control"
    env = {"PATH": "/usr/bin:/bin", "HOME": str(control), "TMPDIR": str(control), "LC_ALL": "C",
           "PI_CODING_AGENT_DIR": str(control / "profile"), "PI_OFFLINE": "1", "DO_NOT_TRACK": "1"}
    cases = {"outer-version": [pi, "--version"],
             "landlock-version": ["/probe/scope", "control", "9876", pi, "--version"]}
    tracer = shutil.which("strace")
    if tracer:
        for name in tuple(cases):
            cases[f"{name}-traced"] = [tracer, "-f", "-qq", "-tt", "-s", "160",
                                        "-e", "trace=%file,%process,%network,prctl,mmap,mprotect,io_uring_setup",
                                        "-o", str(root / f"{name}.strace"), *cases[name]]
    results = {name: run(root, name, args, cwd, env) for name, args in cases.items()}
    result = {"diagnostic_only": True, "strace_available": tracer is not None, "cases": results}
    (root / "startup.json").write_text(json.dumps(result, indent=2) + "\n")
    print("Pi startup diagnostics:", json.dumps(result))
    return 0


if __name__ == "__main__":
    os.umask(0o077)
    sys.exit(main(Path(sys.argv[1]).resolve(), sys.argv[2], sys.argv[3]))
