import base64
import json
import os
import subprocess
import sys
from pathlib import Path


def run(message):
    operation = message["op"]
    if operation == "bash":
        completed = subprocess.run(["/bin/sh", "-c", message["command"]], cwd=message["cwd"],
                                   stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                                   stderr=subprocess.STDOUT, timeout=50)
        return {"output": completed.stdout.decode(errors="replace"), "exitCode": completed.returncode}
    path = Path(message["path"])
    if operation == "read-access":
        with path.open("rb"):
            return {}
    if operation == "edit-access":
        os.close(os.open(path, os.O_WRONLY))
        return {}
    if operation == "read":
        return {"data": base64.b64encode(path.read_bytes()).decode()}
    if operation == "write":
        path.write_text(message["content"])
        return {}
    if operation == "mkdir":
        path.mkdir(parents=True, exist_ok=True)
        return {}
    raise ValueError("Unknown worker operation")


for line in sys.stdin:
    try:
        result = run(json.loads(line))
    except (OSError, ValueError, subprocess.TimeoutExpired) as error:
        result = {"error": str(error)}
    print(json.dumps(result), flush=True)
