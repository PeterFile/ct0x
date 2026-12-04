import json
import subprocess
import sys
from pathlib import Path


SPLIT_PACKAGES = {
    "internal/platform": 5,
    "internal/httpapi": 4,
    "internal/provider": 2,
}
TEST_FLAGS = ["-race", "-p", "1", "-count=1", "-timeout", "8m", "-v"]


def shards():
    result = {"remaining-packages": (None, 0, 1)}
    for package, count in SPLIT_PACKAGES.items():
        name = package.rsplit("/", 1)[-1]
        for index in range(count):
            result[f"{name}-{index + 1}"] = (package, index, count)
    return result


def remaining_packages():
    output = subprocess.check_output(
        ["go", "list", "-race", "-f", "{{.Dir}}", "./..."],
        text=True,
    )
    root = Path.cwd()
    paths = {Path(line).relative_to(root).as_posix() for line in output.splitlines()}
    if not SPLIT_PACKAGES.keys() <= paths:
        raise ValueError("a sharded Go package is missing from go list ./...")
    return [f"./{path}" for path in sorted(paths - SPLIT_PACKAGES.keys())]


def package_tests(package):
    output = subprocess.check_output(
        ["go", "test", "-race", "-p", "1", "-list", "^(Test|Example|Fuzz)", f"./{package}"],
        text=True,
    )
    return sorted(
        line for line in output.splitlines() if line.isidentifier() and line.startswith(("Test", "Example", "Fuzz"))
    )


def run(shard):
    package, index, count = shards()[shard]
    if package is None:
        packages = remaining_packages()
        if not packages:
            raise ValueError("there are no remaining Go packages to test")
        command = ["go", "test", *TEST_FLAGS, *packages]
    else:
        selected = package_tests(package)[index::count]
        if not selected:
            raise ValueError(f"Go race shard {shard} is empty")
        pattern = "^(" + "|".join(selected) + ")$"
        command = ["go", "test", *TEST_FLAGS, "-run", pattern, f"./{package}"]
    return subprocess.call(command)


if __name__ == "__main__":
    if sys.argv[1:] == ["matrix"]:
        print(json.dumps({"shard": list(shards())}))
    elif len(sys.argv) == 3 and sys.argv[1] == "test" and sys.argv[2] in shards():
        sys.exit(run(sys.argv[2]))
    else:
        sys.exit("usage: go_race.py matrix | test SHARD")
