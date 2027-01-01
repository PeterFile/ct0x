import json
import os
import subprocess
import sys
import tempfile
import time
from pathlib import Path


PLATFORM_PACKAGE = "internal/platform"
PLATFORM_SECONDS = json.loads(Path(__file__).with_name("platform_race_seconds.json").read_text())
SPLIT_PACKAGES = {
    PLATFORM_PACKAGE: 18,
    "internal/httpapi": 1,
    "internal/provider": 2,
    "internal/store": 1,
}
TEST_FLAGS = ["-race", "-p", "1", "-count=1", "-timeout", "8m", "-v"]


def shards():
    result = {
        "remaining-packages": (None, 0, 1),
    }
    for package, count in SPLIT_PACKAGES.items():
        name = package.rsplit("/", 1)[-1]
        for index in range(count):
            result[f"{name}-{index + 1}"] = (package, index, count)
    return result


def remaining_packages(excluded=SPLIT_PACKAGES.keys()):
    output = subprocess.check_output(
        ["go", "list", "-race", "-f", "{{.Dir}}", "./..."],
        text=True,
    )
    root = Path.cwd()
    paths = {Path(line).relative_to(root).as_posix() for line in output.splitlines()}
    if not excluded <= paths:
        raise ValueError("go list ./... 未找到需要分组的 Go 包")
    if paths == excluded:
        raise ValueError("没有其他可运行竞态测试的 Go 包")
    return [f"./{path}" for path in sorted(paths - excluded)]


def package_tests(package, binary=None):
    if binary:
        command = [binary, "-test.list", "^(Test|Example|Fuzz)"]
    else:
        command = ["go", "test", "-race", "-p", "1", "-list", "^(Test|Example|Fuzz)", f"./{package}"]
    output = subprocess.check_output(command, text=True, cwd=package if binary else None)
    return sorted(
        line for line in output.splitlines() if line.isidentifier() and line.startswith(("Test", "Example", "Fuzz"))
    )


def platform_groups(tests, count):
    seconds = {name: PLATFORM_SECONDS.get(name, 3) for name in tests}
    groups = [[] for _ in range(count)]
    loads = [0] * count
    for name in sorted(seconds, key=lambda name: (-seconds[name], name)):
        index = min(range(count), key=loads.__getitem__)
        groups[index].append(name)
        loads[index] += seconds[name]
    return groups


def test_pattern(shard, tests):
    package, index, count = shards()[shard]
    if package == PLATFORM_PACKAGE:
        selected = platform_groups(tests, count)[index]
    else:
        selected = tests[index::count]
    if not selected:
        raise ValueError(f"竞态测试分组 {shard} 为空")
    return "^(" + "|".join(selected) + ")$"


def platform_command(binary, shard, tests, timeout):
    return [
        binary, "-test.paniconexit0", "-test.v", "-test.count=1", f"-test.timeout={timeout}",
        "-test.run", test_pattern(shard, tests),
    ]


def run(shard, binary=None):
    package = shards()[shard][0]
    if binary is not None:
        if package != PLATFORM_PACKAGE:
            raise ValueError("预编译的平台测试程序只能运行平台分组")
        tests = package_tests(package, binary)
        return subprocess.call(platform_command(binary, shard, tests, "8m"), cwd=package)
    if package is None:
        return subprocess.call(["go", "test", *TEST_FLAGS, *remaining_packages()])
    pattern = test_pattern(shard, package_tests(package))
    return subprocess.call(["go", "test", *TEST_FLAGS, "-run", pattern, f"./{package}"])


def local_test_env(home):
    if sys.platform != "darwin":
        return None
    env = os.environ.copy()
    caches = subprocess.check_output(["go", "env", "-json", "GOCACHE", "GOMODCACHE", "GOPATH"], text=True)
    env.update(json.loads(caches))
    home.mkdir()
    env["HOME"] = str(home)
    for key in ("NVM_DIR", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME"):
        env.pop(key, None)
    return env


def run_local(requested=None):
    plan = {name: package for name, (package, _, _) in shards().items() if package in (None, PLATFORM_PACKAGE)}
    if requested is not None:
        if requested not in plan:
            sys.exit(f"未知的本地竞态测试分组 {requested}")
        plan = {requested: plan[requested]}

    failed = []
    with tempfile.TemporaryDirectory(dir=os.getenv("GOTMPDIR") or None) as directory:
        root = Path(directory).resolve()
        binary = root / "platform.test"
        env = local_test_env(root / "home")
        tests = None
        for shard, package in plan.items():
            print(f"[race] {shard}", flush=True)
            started = time.monotonic()
            if package is None:
                packages = remaining_packages({PLATFORM_PACKAGE})
                command = ["go", "test", "-race", "-p", "1", "-count=1", "-timeout", "40m", "-v", *packages]
            else:
                if tests is None:
                    subprocess.run(["go", "test", "-race", "-p", "1", "-c", "-o", binary, f"./{package}"], check=True)
                    tests = package_tests(package, binary)
                command = platform_command(binary, shard, tests, "40m")
            if subprocess.call(command, cwd=package, env=env):
                failed.append(shard)
            print(f"[race] {shard} 用时 {time.monotonic() - started:.2f} 秒", flush=True)
    for shard in failed:
        print(f"分组 {shard} 失败，复跑请执行 .github/scripts/verify_local.sh race {shard}", file=sys.stderr)
    return int(bool(failed))


if __name__ == "__main__":
    if sys.argv[1:] == ["matrix"]:
        print(json.dumps({"shard": list(shards())}))
    elif len(sys.argv) in (3, 4) and sys.argv[1] == "test" and sys.argv[2] in shards():
        sys.exit(run(*sys.argv[2:]))
    elif sys.argv[1:2] == ["local"] and len(sys.argv) <= 3:
        try:
            sys.exit(run_local(*sys.argv[2:]))
        except (OSError, ValueError, subprocess.CalledProcessError) as error:
            sys.exit(f"本地竞态测试准备失败，{error}")
    else:
        sys.exit("用法：go_race.py matrix | test SHARD [PLATFORM_BINARY] | local [SHARD]")
