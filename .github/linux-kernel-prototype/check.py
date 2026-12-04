import errno
import subprocess
import sys
from pathlib import Path


def denied(label, operation):
    try:
        operation()
    except OSError as exc:
        print(f"{label}: errno={exc.errno}", flush=True)
        assert exc.errno in {errno.EPERM, errno.EACCES}
    else:
        raise AssertionError(f"{label}: unexpectedly allowed")


root = Path("/probe")
work = root / "work"
auth = root / "home/provider.json"
assert "main.c" in {path.name for path in work.iterdir()}
assert "answer()" in (work / "main.c").read_text()
denied("ssh-directory-list", lambda: list((root / "home/.ssh").iterdir()))
denied("ssh-file-read", (root / "home/.ssh/id_fixture").read_text)
denied("provider-auth-write", lambda: auth.write_text("changed"))
denied("sibling-project-read", (root / "sibling/keep.txt").read_text)
denied("sibling-project-write", lambda: (root / "sibling/keep.txt").write_text("changed"))
if sys.argv[1] == "provider":
    assert auth.read_text() == "synthetic-auth\n"
    print("provider-auth-read: allowed")
else:
    denied("native-tool-auth-read", auth.read_text)
for index in range(2):
    (work / f"change-{index}.txt").write_text(f"authorized change {index}\n")
subprocess.run(["/usr/bin/gcc", "-Wall", "-Werror", "main.c", "lib.c", "-o", "compiled"], check=True)
subprocess.run([str(work / "compiled")], check=True)
print("authorized directory listing/read, two writes, build and test passed", flush=True)
