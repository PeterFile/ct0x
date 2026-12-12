import json
import os
import subprocess
import sys
import tempfile
import time
from pathlib import Path


PLATFORM_PACKAGE = "internal/platform"
PLATFORM_DEDICATED_SHARDS = {
    "platform-write-limits-1": ("TestChatComposesWorkspaceWriteLimits",),
    "platform-write-limits-2": ("TestChatComposesWorkspaceWriteLimitsApprovalsAndCoordination",),
    "platform-write-admission": (
        "TestChatWriteAdmissionRespectsRequestedScope",
        "TestParentheticalWorkspaceWriteAdmission",
    ),
    "platform-read-exclusion": (
        "TestChatWorkspaceReadExclusion",
        "TestChatReadExclusionFencesReadWriteGrant",
    ),
}
SPLIT_PACKAGES = {
    PLATFORM_PACKAGE: 9,
    "internal/httpapi": 2,
    "internal/provider": 2,
}
TEST_FLAGS = ["-race", "-p", "1", "-count=1", "-timeout", "8m", "-v"]


def shards():
    result = {
        "remaining-packages": (None, 0, 1),
    }
    for shard, test_names in PLATFORM_DEDICATED_SHARDS.items():
        result[shard] = (PLATFORM_PACKAGE, test_names, 1)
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


def test_pattern(shard, tests):
    package, index, count = shards()[shard]
    if isinstance(index, tuple):
        present = set(tests)
        missing = [name for name in index if name not in present]
        if missing:
            raise ValueError(f"竞态测试分组 {shard} 缺少用例 {', '.join(missing)}")
        selected = list(index)
    else:
        if package == PLATFORM_PACKAGE:
            excluded = {name for names in PLATFORM_DEDICATED_SHARDS.values() for name in names}
            tests = [name for name in tests if name not in excluded]
        selected = tests[index::count]
    if not selected:
        raise ValueError(f"竞态测试分组 {shard} 为空")
    return "^(" + "|".join(selected) + ")$"


def run(shard):
    package = shards()[shard][0]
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
                command = [
                    binary, "-test.paniconexit0", "-test.v", "-test.count=1", "-test.timeout=40m",
                    "-test.run", test_pattern(shard, tests),
                ]
            if subprocess.call(command, cwd=package, env=env):
                failed.append(shard)
            print(f"[race] {shard} 用时 {time.monotonic() - started:.2f} 秒", flush=True)
    for shard in failed:
        print(f"分组 {shard} 失败，复跑请执行 .github/scripts/verify_local.sh race {shard}", file=sys.stderr)
    return int(bool(failed))


if __name__ == "__main__":
    if sys.argv[1:] == ["matrix"]:
        print(json.dumps({"shard": list(shards())}))
    elif len(sys.argv) == 3 and sys.argv[1] == "test" and sys.argv[2] in shards():
        sys.exit(run(sys.argv[2]))
    elif sys.argv[1:2] == ["local"] and len(sys.argv) <= 3:
        try:
            sys.exit(run_local(*sys.argv[2:]))
        except (OSError, ValueError, subprocess.CalledProcessError) as error:
            sys.exit(f"本地竞态测试准备失败，{error}")
    else:
        sys.exit("用法：go_race.py matrix | test SHARD | local [SHARD]")
