import json
import subprocess
import sys
from pathlib import Path


PLATFORM_PACKAGE = "internal/platform"
PLATFORM_WRITE_LIMITS_SHARDS = {
    "platform-write-limits-1": "TestChatComposesWorkspaceWriteLimits",
    "platform-write-limits-2": "TestChatComposesWorkspaceWriteLimitsApprovalsAndCoordination",
    "platform-write-admission": "TestChatWriteAdmissionRespectsRequestedScope",
}
SPLIT_PACKAGES = {
    PLATFORM_PACKAGE: 9,
    "internal/httpapi": 3,
    "internal/provider": 2,
}
TEST_FLAGS = ["-race", "-p", "1", "-count=1", "-timeout", "8m", "-v"]


def shards():
    result = {
        "remaining-packages": (None, 0, 1),
    }
    for shard, test_name in PLATFORM_WRITE_LIMITS_SHARDS.items():
        result[shard] = (PLATFORM_PACKAGE, test_name, 1)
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
        tests = package_tests(package)
        if isinstance(index, str):
            selected = [name for name in tests if name == index]
            if not selected:
                raise ValueError(f"Go race shard {shard} test {index} is missing")
        else:
            if package == PLATFORM_PACKAGE:
                excluded = set(PLATFORM_WRITE_LIMITS_SHARDS.values())
                tests = [name for name in tests if name not in excluded]
            selected = tests[index::count]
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
