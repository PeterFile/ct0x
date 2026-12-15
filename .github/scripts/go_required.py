import argparse
import json
import re
import subprocess
import sys


def run(package, tests, flags):
    names = sorted({re.escape(test.partition("/")[0]) for test in tests})
    pattern = "^(" + "|".join(names) + ")$"
    result = subprocess.run(
        ["go", "test", "-json", "-count=1", *flags, "-run", pattern, package],
        stdout=subprocess.PIPE, text=True,
    )
    missing = set(tests)
    for line in result.stdout.splitlines():
        event = json.loads(line)
        if event["Action"] == "pass":
            missing.discard(event.get("Test"))
        if "Output" in event:
            print(event["Output"], end="")
    if missing:
        print(f"{package} 缺少通过回执：{', '.join(sorted(missing))}", file=sys.stderr)
    return result.returncode or int(bool(missing))


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--race", action="store_true")
    parser.add_argument("--timeout", default="10m")
    parser.add_argument("package")
    parser.add_argument("tests", nargs="+")
    args = parser.parse_args()
    flags = ["-timeout", args.timeout]
    if args.race:
        flags.append("-race")
    sys.exit(run(args.package, args.tests, flags))
