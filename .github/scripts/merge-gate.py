#!/usr/bin/env python3
"""Inspect an exact merge, select reverse Go dependencies, and verify terminal evidence."""
import argparse
from collections import Counter
import fnmatch
import hashlib
import importlib.util
import json
import math
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent
IDENTITY = ("repo", "pr", "head", "base", "sha", "tree", "run_id", "run_attempt")
SHA = r"[0-9a-f]{40}"
RERUN_ALL = "；请选择 Re-run all jobs，必须重新取得同一 attempt 的全部生产者和终态证据"
POLICY_PATHS = (
    ".github/workflows/merge-gate.yml", ".github/scripts/merge-gate.py",
    ".github/scripts/merge-gate-manifest.json", ".github/scripts/merge-gate-migrations.json",
    ".github/scripts/merge-gate-migration.py", ".github/scripts/merge-gate-migration_test.go.template",
    ".github/scripts/merge-gate-migration_target_v1_test.go.template",
    ".github/scripts/merge-gate-weights.json",
    ".github/scripts/ci-plan.py", ".github/scripts/ci-shards.py", ".github/scripts/verify-store-shard.py",
)


def module(name):
    spec = importlib.util.spec_from_file_location(name.replace("-", "_"), HERE / (name + ".py"))
    loaded = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(loaded)
    return loaded


routing = module("ci-plan")
shards = module("ci-shards")
verifier = shards.verifier
check = verifier.check


def command(argv, root, **kwargs):
    print("Merge:", json.dumps([str(arg) for arg in argv]), file=sys.stderr, flush=True)
    try:
        return subprocess.run(argv, cwd=root, check=True, **kwargs)
    except subprocess.CalledProcessError as error:
        if error.stderr:
            data = error.stderr.encode("utf-8") if isinstance(error.stderr, str) else error.stderr
            print("Merge stderr: " + json.dumps(data[-65536:].decode("utf-8", errors="replace"), ensure_ascii=True), file=sys.stderr, flush=True)
        raise


def git(root, *args):
    return routing.git(root, *args).decode().strip()


def check_diff(root, base, sha):
    check(isinstance(base, str) and base and not base.startswith("-"), "diff base 提交非法")
    check(isinstance(sha, str) and re.fullmatch(SHA, sha) is not None, "diff sha 提交非法")
    base_commit = git(root, "rev-parse", "--verify", base + "^{commit}")
    check(re.fullmatch(SHA, base_commit) is not None, "diff base 提交无法解析")
    command(["git", "diff", "--no-ext-diff", "--check", base_commit, sha, "--"], root, stdout=sys.stderr)


def native_identity(root, event, context, verify_diff=True):
    check(context["GITHUB_EVENT_NAME"] in ("pull_request", "workflow_dispatch"), "只接受原生 PR 或可信控制器事件")
    dispatched = context["GITHUB_EVENT_NAME"] == "workflow_dispatch"
    inputs = event.get("inputs", {})
    sha = inputs["sha"] if dispatched else context["GITHUB_SHA"]
    check(re.fullmatch(SHA, sha) is not None, "合并 SHA 非法")
    check(git(root, "rev-parse", "HEAD") == sha, "checkout 不是触发提交")
    parents = git(root, "show", "-s", "--format=%P", sha).split()
    pr = ({"number": int(inputs["pr"]), "head": {"sha": inputs["head"]},
           "base": {"repo": {"full_name": context["GITHUB_REPOSITORY"]}}} if dispatched else event["pull_request"])
    check(len(parents) == 2 and parents[1] == pr["head"]["sha"], "不是此 PR head 的真实双亲合并提交")
    if dispatched:
        check(parents[0] == inputs["base"] and git(root, "rev-parse", sha + "^{tree}") == inputs["tree"], "控制器输入与真实合并不符")
        check(context.get("MERGE_WORKFLOW_SHA", context.get("GITHUB_WORKFLOW_SHA")) == inputs["policy_sha"], "控制器必须使用指定的受信默认分支工作流")
    repo = context["GITHUB_REPOSITORY"]
    check(re.fullmatch(r"[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+", repo) is not None, "仓库身份非法")
    check(pr["base"]["repo"]["full_name"] == repo, "PR 目标仓库不符")
    number = pr["number"] if dispatched else event["number"]
    check(type(number) is int and number > 0 and number == pr["number"], "PR 身份非法")
    for name in ("GITHUB_RUN_ID", "GITHUB_RUN_ATTEMPT"):
        check(re.fullmatch(r"[1-9][0-9]{0,63}", context[name]) is not None, "运行/尝试身份非法")
    # A shallow root is not sufficient evidence of real merge parents.
    for parent in parents:
        git(root, "cat-file", "-e", parent + "^{commit}")
    if verify_diff:
        check_diff(root, parents[0], sha)
    result = dict(zip(IDENTITY, (repo, number, parents[1], parents[0], sha,
                                git(root, "rev-parse", sha + "^{tree}"),
                                context["GITHUB_RUN_ID"], context["GITHUB_RUN_ATTEMPT"])))
    result["source"] = ({"repo_id": int(inputs["source_repo_id"]), "repo": inputs["source_repo"],
                         "ref": inputs["source_ref"], "base_ref": inputs["base_ref"]} if dispatched else
                        {"repo_id": pr["head"]["repo"]["id"], "repo": pr["head"]["repo"]["full_name"],
                         "ref": pr["head"]["ref"], "base_ref": pr["base"]["ref"]})
    return result


def json_stream(text):
    decoder = json.JSONDecoder()
    while text.strip():
        text = text.lstrip()
        value, index = decoder.raw_decode(text)
        yield value
        text = text[index:]


def graph(root):
    """Keep compiled node identities: ForTest names a binary, never a source owner."""
    root = Path(root).resolve()
    rows, packages, directories = {}, {}, {}
    for race in (False, True):
        argv = ["go", "list", "-deps", "-test", "-json"] + (["-race"] if race else []) + ["./..."]
        rows[race] = list(json_stream(command(argv, root, capture_output=True, text=True).stdout))
        check(rows[race] and all(not row.get("Error") and not row.get("DepsErrors") and not row.get("Incomplete") for row in rows[race]), "Go 依赖图为空或不完整")
        for row in rows[race]:
            name = row["ImportPath"]
            if not row.get("Module", {}).get("Main") or row.get("ForTest") or name.endswith(".test"):
                continue
            check(" [" not in name and re.fullmatch(r"[A-Za-z0-9_][A-Za-z0-9._~+-]*(?:/[A-Za-z0-9._~+-]+)*", name) is not None, "Go 包路径非法")
            directory = Path(row["Dir"]).resolve()
            check(directory == root or root in directory.parents, "主模块目录越界")
            relative = directory.relative_to(root).as_posix()
            check(directory not in directories or directories[directory] == name, "同目录包身份不唯一")
            packages[name], directories[directory] = relative, name
    check(packages, "主模块包为空")
    reverse, files, ignored, modes = {}, {}, set(), {}
    compiled_keys = ("GoFiles", "CgoFiles", "EmbedFiles", "CFiles", "CXXFiles", "MFiles", "HFiles", "FFiles", "SFiles", "SwigFiles", "SwigCXXFiles", "SysoFiles")
    for race, variant in rows.items():
        mode = {"reverse": {}, "forward": {}, "files": {}, "inputs": {}, "roots": {}, "owners": {}, "nodes": {}, "compiled": set()}
        modes[race] = mode
        node_inputs = {}
        for row in variant:
            name = row["ImportPath"]
            if name.endswith(".test") and name[:-5] in packages:
                mode["roots"][name[:-5]] = name
            dependencies = {row.get("ImportMap", {}).get(value, value) for value in row.get("Imports", [])}
            mode["forward"][name] = dependencies
            for dependency in dependencies:
                mode["reverse"].setdefault(dependency, set()).add(name)
                reverse.setdefault(dependency, set()).add(name)
            directory = Path(row["Dir"]).resolve() if row.get("Dir") else None
            if directory not in directories or name.endswith(".test"):
                continue
            owner = directories[directory]
            mode["owners"][name] = owner
            mode["nodes"].setdefault(owner, set()).add(name)
            inputs = node_inputs.setdefault(name, set())
            for key in compiled_keys:
                for filename in row.get(key, []):
                    mode["compiled"].add(name)
                    path = (directory / filename).relative_to(root).as_posix()
                    files.setdefault(path, set()).add(owner)
                    mode["files"].setdefault(path, set()).add(name)
                    inputs.add("file:" + path)
            inputs.update("import:" + dependency for dependency in dependencies if dependency.split(" [", 1)[0] in packages)
            for filename in row.get("IgnoredGoFiles", []):
                ignored.add((directory / filename).relative_to(root).as_posix())
        for package in packages:
            # A package without tests still has a real compile root.
            mode["roots"].setdefault(package, package)
            seen, pending, inputs = set(), [mode["roots"][package]], set()
            while pending:
                node = pending.pop()
                if node in seen:
                    continue
                seen.add(node)
                inputs.update(node_inputs.get(node, set()))
                pending.extend(mode["forward"].get(node, set()) - seen)
            mode["inputs"][package] = inputs
    return packages, reverse, files, ignored, modes


def base_graph(root, base):
    check(isinstance(base, str) and base and not base.startswith("-"), "base SHA 非法")
    resolved = git(root, "rev-parse", "--verify", base + "^{commit}")
    check(re.fullmatch(SHA, resolved) is not None, "base SHA 无法解析")
    with tempfile.TemporaryDirectory(prefix="merge-base-") as temporary:
        base_dir = Path(temporary) / "tree"
        base_dir.mkdir()
        index_file = Path(temporary) / "index"
        env = {**os.environ, "GIT_INDEX_FILE": str(index_file)}
        subprocess.run(["git", "-C", str(root), "read-tree", resolved], env=env, check=True, capture_output=True)
        prefix = str(base_dir.resolve()) + os.sep
        subprocess.run(["git", "-C", str(root), "checkout-index", "-a", "--prefix=" + prefix], env=env, check=True, capture_output=True)
        return graph(base_dir)


def matches(path, prefix):
    return path.startswith(prefix) if prefix.endswith("/") else fnmatch.fnmatchcase(path, prefix)


def is_main_workspace(root):
    go_mod = Path(root).resolve() / "go.mod"
    return go_mod.is_file() and re.search(r"(?m)^module\s+agentworkspace\s*$", go_mod.read_text(encoding="utf-8")) is not None


def detect_schema_mode(root):
    root = Path(root).resolve()
    store = root / "internal/store"
    has_target = (store / "target_v1.sql").is_file()
    has_legacy_dir = (store / "legacy_v48").is_dir()
    has_legacy_go = (store / "migrations.go").is_file()
    if has_target or has_legacy_dir:
        check(has_target and has_legacy_dir and not has_legacy_go,
              "schema 模式冲突：target_v1.sql/legacy_v48 与 migrations.go 不能并存或残缺")
        return "target_v1"
    if has_legacy_go:
        return "legacy_v48"
    if is_main_workspace(root):
        raise ValueError("主仓库缺少可识别的 internal/store schema 定义")
    return "legacy_v48"


def select(root, base, sha, manifest):
    root = Path(root).resolve()
    check(re.fullmatch(SHA, sha) is not None and git(root, "rev-parse", "HEAD") == sha, "依赖图必须来自 --sha 的实际 checkout")
    schema_mode = detect_schema_mode(root)
    bridge_present = (root / "extensions/pi-bridge/package.json").is_file()
    if schema_mode == "legacy_v48" and is_main_workspace(root):
        check(bridge_present, "legacy_v48 模式下禁止删除 extensions/pi-bridge")
    paths = routing.changed_paths(base, sha, root)
    deleted = set(os.fsdecode(path) for path in routing.git(root, "diff", "--no-renames", "--name-only", "--diff-filter=D", "-z", base, sha, "--").split(b"\0") if path)
    packages, reverse, files, ignored, modes = graph(root)
    base_info = None
    if deleted:
        try:
            base_info = base_graph(root, base)
        except (ValueError, OSError, subprocess.CalledProcessError):
            base_info = None
    seeds, conservative, all_go = set(), False, False
    extra_nodes = {False: set(), True: set()}
    extra_packages = {False: set(), True: set()}
    web = bridge = ci = False

    def handle_deleted(path):
        nonlocal conservative, all_go, web, bridge, ci
        if base_info is None:
            conservative = all_go = web = bridge = ci = True
            return
        _, _, b_files, b_ignored, b_modes = base_info
        if path in b_ignored:
            conservative = all_go = True
            return
        b_owners = b_files.get(path, set())
        if b_owners:
            nodes_false = b_modes[False]["files"].get(path, set())
            nodes_true = b_modes[True]["files"].get(path, set())
            if nodes_false != nodes_true or not (b_owners <= packages.keys()):
                conservative = all_go = True
                return
            for race_mode in (False, True):
                for node in b_modes[race_mode]["files"].get(path, set()):
                    if node in modes[race_mode]["compiled"]:
                        extra_nodes[race_mode].add(node)
                    else:
                        owner = b_modes[race_mode]["owners"].get(node)
                        if owner in packages and node != owner and owner in modes[race_mode]["roots"]:
                            extra_packages[race_mode].add(owner)
                        else:
                            conservative = all_go = True
            return
        if path.endswith(".md") and (path.startswith("docs/") or "/" not in path):
            if not any(part in ("testdata", "fixtures") for part in Path(path).parts):
                return
        if path.startswith(".github/"):
            ci = True
        elif path.startswith("web/"):
            web = True
        elif path.startswith("extensions/pi-bridge/"):
            bridge = True
            seeds.update(package for package, directory in packages.items()
                         if directory in ("internal/provider", "internal/platform"))
        elif path in ("go.mod", "go.sum", "go.work", "go.work.sum"):
            conservative = all_go = True
        else:
            conservative = all_go = web = bridge = ci = True

    for path in paths:
        web = web or path.startswith("web/")
        ci = ci or path.startswith(".github/")
        if path.startswith("extensions/pi-bridge/"):
            bridge = True
            seeds.update(package for package, directory in packages.items()
                         if directory in ("internal/provider", "internal/platform"))
        if path in deleted:
            handle_deleted(path)
            continue
        owners = files.get(path, set())
        if owners:
            # Exact compiled nodes, not package-wide seeds, drive reverse traversal below.
            continue
        # Only opaque Markdown in docs/root is exempt; package fixtures are not.
        if path.endswith(".md") and (path.startswith("docs/") or "/" not in path):
            if not any(part in ("testdata", "fixtures") for part in Path(path).parts):
                continue
        if path.startswith(".github/"):
            ci = True
        elif path.startswith("web/"):
            web = True
        elif path.startswith("extensions/pi-bridge/"):
            bridge = True
            seeds.update(package for package, directory in packages.items()
                         if directory in ("internal/provider", "internal/platform"))
        elif path in ("go.mod", "go.sum", "go.work", "go.work.sum"):
            all_go = True
        else:
            candidates = [(directory.count("/") + (directory != "."), package)
                          for package, directory in packages.items()
                          if directory != "." and (path == directory or path.startswith(directory + "/"))]
            if candidates:
                depth = max(item[0] for item in candidates)
                seeds.update(package for level, package in candidates if level == depth)
                if path.endswith(".go"):
                    # Deleted/ignored/uncompiled source can hide imports absent from the live graph.
                    all_go = True
            elif path.startswith(("internal/", "cmd/")) or path.endswith(".go"):
                all_go = True
            else:
                conservative = all_go = web = bridge = ci = True
    def closure(race):
        if all_go:
            return set(packages)
        mode, selected = modes[race], set(extra_nodes[race])
        for path in paths:
            selected.update(mode["files"].get(path, set()))
        for package in seeds:
            selected.update(mode["nodes"].get(package, set()))
        queue = list(selected)
        while queue:
            for dependent in mode["reverse"].get(queue.pop(), set()):
                if dependent not in selected:
                    selected.add(dependent)
                    queue.append(dependent)
        return {package for package, node in mode["roots"].items() if node in selected} | extra_packages[race]

    impacted, race_impacted = closure(False), closure(True)
    affected = impacted | race_impacted
    race_full = race_impacted - impacted
    race_full.update(package for package in affected if modes[True]["inputs"].get(package, set()) != modes[False]["inputs"].get(package, set()))
    active_rules = manifest.get("target_v1_rules") if schema_mode == "target_v1" else manifest["rules"]
    check(isinstance(active_rules, list) and (schema_mode == "legacy_v48" or active_rules), "缺少对应 schema_mode 的回归规则")
    migration_patterns = (manifest.get("target_v1_migration_paths", manifest.get("migration_paths", []))
                          if schema_mode == "target_v1" else manifest.get("migration_paths", []))
    if schema_mode == "target_v1" and not bridge_present:
        bridge = False
    race, ordinary = {}, {}
    for rule in active_rules:
        triggered = conservative or any(matches(path, prefix) for path in paths for prefix in rule["paths"])
        for key, target in (("tests", race), ("ordinary", ordinary)):
            for package, names in rule.get(key, {}).items():
                if triggered or package in affected:
                    target.setdefault(package, set()).update(names)
    unresolved = []
    required = {package: race.get(package, set()) | ordinary.get(package, set()) for package in race.keys() | ordinary.keys()}
    for package, names in required.items():
        directory = root / packages[package] if package in packages else None
        source_names = set()
        if directory is not None:
            for source in directory.glob("*_test.go"):
                source_names.update(re.findall(r"(?m)^func (Test\w+)\(t \*testing\.T\)", source.read_text(encoding="utf-8")))
        unresolved.extend(package + ":" + name for name in names - source_names)
    return {"paths": paths, "packages": sorted(impacted), "race": {p: sorted(n) for p, n in sorted(race.items())},
            "ordinary_required": {p: sorted(n) for p, n in sorted(ordinary.items())},
            "unresolved": sorted(unresolved), "conservative": conservative, "all_race": all_go,
            "race_full": sorted(race_full),
            "migrations": all_go or any(path in POLICY_PATHS or any(matches(path, pattern) for pattern in migration_patterns) for path in paths),
            "schema_mode": schema_mode, "web": web, "bridge": bridge, "ci": ci}


def named_groups(package, race, names, budget):
    weights = budget["weights"].get(("race:" if race else "ordinary:") + package, {})
    if not weights:
        return [(sorted(names), None, [])]
    # Unknown names get the largest recorded weight for ordering, never a fabricated measurement.
    fallback = max(weights.values())
    costs = {name: weights.get(name, fallback) for name in names}
    count = min(budget["max_groups"], len(names), max(1, math.ceil(sum(costs.values()) / budget["target_seconds"])))
    groups, loads = [[] for _ in range(count)], [0.0] * count
    for name in sorted(names, key=lambda name: (-costs[name], name)):
        index = min(range(count), key=lambda index: (loads[index], len(groups[index]), index))
        groups[index].append(name)
        loads[index] += costs[name]
    result = [(sorted(group), round(load, 2), sorted(set(group) - weights.keys())) for group, load in zip(groups, loads) if group]
    return sorted(result, key=lambda row: (-row[1], row[0]))


def load_weights():
    budget = read_json(HERE / "merge-gate-weights.json")
    check(budget.get("schema") == 1 and type(budget.get("max_groups")) is int and 1 <= budget["max_groups"] <= 7 and
          type(budget.get("target_seconds")) is int and budget["target_seconds"] > 0 and isinstance(budget.get("weights"), dict), "命名测试权重配置非法")
    for weights in budget["weights"].values():
        check(isinstance(weights, dict) and weights, "命名测试权重清单为空")
        for name, weight in weights.items():
            verifier.valid_name(name)
            check(type(weight) in (int, float) and math.isfinite(weight) and weight > 0, "命名测试权重必须为有限正数")
    return budget


UNSHARDED_RACE_PRIORITY = {
    "agentworkspace/internal/provider": 500.0,
    "agentworkspace/internal/scheduler": 350.0,
    "agentworkspace/internal/coordination": 340.0,
}
ORDINARY_PACKAGE_PRIORITY = {
    "agentworkspace/internal/provider": 115.0,
    "agentworkspace/cmd/workspace": 100.0,
    "agentworkspace/internal/coordination": 95.0,
    "agentworkspace/internal/scheduler": 55.0,
}


def shard_weight(profile, worker):
    check(profile in shards.SLOT_WEIGHTS and profile in shards.BATCHES and profile in verifier.PROFILES, "分片权重 profile 缺失")
    weights = shards.SLOT_WEIGHTS[profile]
    total = verifier.PROFILES[profile][0]
    check(len(weights) == total and all(type(value) in (int, float) and math.isfinite(value) and value > 0 for value in weights),
          "历史槽权重缺失或非法")
    return float(sum(weights[slot] for slot in shards.BATCHES[profile][worker]))


def task_priority(task):
    if "estimated_seconds" in task:
        return (3, float(task["estimated_seconds"]))
    if task["kind"] == "go":
        profile, worker = task.get("profile"), task.get("worker")
        if task["race"]:
            if profile and worker is not None:
                return (3, shard_weight(profile, worker))
            if task.get("bucket") is not None:
                return (2, 250.0)
            score = UNSHARDED_RACE_PRIORITY.get(task["package"])
            if score is not None:
                return (2, score)
            return (1, 50.0)
        if profile and worker is not None:
            return (1, round(shard_weight(profile, worker) * 0.1, 2))
        if task.get("migration"):
            return (1, 80.0)
        return (1, ORDINARY_PACKAGE_PRIORITY.get(task["package"], 30.0))
    return {"ci": (2, 315.0), "web": (1, 120.0), "bridge": (1, 55.0), "vet": (1, 50.0)}.get(task["kind"], (0, 0.0))


def tasks(selected, budget=None):
    check(not selected["unresolved"], "必需回归测试缺失：" + ", ".join(selected["unresolved"]))
    result = [{"unit": "identity-diff", "kind": "identity"}]
    budget = load_weights() if budget is None else budget
    if selected.get("migrations"):
        names = list(module("merge-gate-migration").NAMES)
        result.append({"unit": "ordinary-migration-registry-prefixes", "kind": "go", "package": "agentworkspace/internal/store",
                       "race": False, "migration": True, "names": names, "required": names, "profile": None, "worker": None})
    for race in (False, True):
        packages = (sorted(set(selected["packages"]) | set(selected.get("ordinary_required", {}))) if not race else
                    selected["packages"] if selected["all_race"] else sorted(set(selected["race"]) | set(selected.get("race_full", []))))
        for package in packages:
            profile = next((p for p in shards.BATCHES if package == "agentworkspace/internal/" + p), None)
            names = (selected.get("ordinary_required", {}).get(package) if not race and package not in selected["packages"] else
                     selected["race"].get(package) if race and not selected["all_race"] and package not in selected.get("race_full", []) else None)
            if names is not None:
                groups = named_groups(package, race, names, budget)
                for index, (subset, weight, unmeasured) in enumerate(groups):
                    unit = ("race-" if race else "ordinary-") + package.replace("/", "-")
                    if len(groups) > 1:
                        unit += "-named-" + str(index)
                    task = {"unit": unit, "kind": "go", "package": package, "race": race, "profile": profile,
                            "worker": None, "names": subset, "required": subset}
                    if weight is not None:
                        task.update(estimated_seconds=weight, unmeasured=unmeasured)
                    result.append(task)
                continue
            buckets = 8 if race and package == "agentworkspace/cmd/workspace" else None
            workers = range(len(shards.BATCHES[profile])) if profile and names is None else range(buckets) if buckets else [None]
            for worker in workers:
                unit = ("race-" if race else "ordinary-") + package.replace("/", "-")
                if worker is not None:
                    unit += "-" + str(worker)
                result.append({"unit": unit, "kind": "go", "package": package, "race": race,
                               "profile": profile, "worker": worker if not buckets else None,
                               "bucket": worker if buckets else None, "buckets": buckets, "names": names,
                               "required": (selected["race"] if race else selected.get("ordinary_required", {})).get(package, [])})
    if selected["packages"]:
        result.append({"unit": "vet", "kind": "vet", "packages": selected["packages"]})
    for client in ("web", "bridge", "ci"):
        if selected[client]:
            result.append({"unit": client, "kind": client})
    ordered = sorted(result[1:], key=lambda task: (-task_priority(task)[0], -task_priority(task)[1], task["unit"]))
    result = result[:1] + ordered
    check(len({row["unit"] for row in result}) == len(result) <= 256, "任务重复或超过原生矩阵上限")
    return result


def finalize(plan, results, evidence):
    check(set(results) == {"plan", "tests"} and all(row.get("result") == "success" for row in results.values()),
          "计划和全部测试任务必须明确成功；取消/跳过不算成功" + RERUN_ALL)
    expected = {task["unit"] for task in plan["tasks"]}
    check(len(evidence) == len(expected) and {row.get("unit") for row in evidence} == expected, "任务证据缺失、重复或多余" + RERUN_ALL)
    by_unit = {row["unit"]: row for row in evidence}
    groups = {}
    required = {False: plan.get("ordinary_required"), True: plan.get("race")}
    for race in (False, True):
        if required[race] is None:
            required[race] = {}
            for task in plan["tasks"]:
                if task["kind"] == "go" and task["race"] == race and not task.get("migration"):
                    required[race].setdefault(task["package"], set()).update(task.get("required", []))
    for row in evidence:
        check(row.get("result") == "success" and all(row.get(field) == plan[field] for field in IDENTITY) and
              row.get("source", {}) == plan.get("source", {}), "任务终态或运行/PR/合并/来源身份不符" + RERUN_ALL)
    for task in plan["tasks"]:
        if task["kind"] != "go":
            continue
        detail = by_unit[task["unit"]]["detail"]
        compiled = verifier.counter(detail["compiled"])
        check(all(count == 1 for count in compiled.values()), "编译清单重复")
        check(not set(task.get("required", [])) - compiled.keys(), "必需测试未实际编译")
        if detail.get("compile_only"):
            check(not compiled and task.get("names") is None and task.get("worker") is None and task.get("bucket") is None, "有测试的任务不能伪装空包")
            continue
        selected, runs, passes = (verifier.counter(detail[key]) for key in ("selected", "runs", "passes"))
        skips = detail["skips"]
        check(isinstance(skips, dict) and all(type(count) is int and count == 1 for count in skips.values()), "跳过证据非法")
        check(not {name.split("/", 1)[0] for name in skips} & set(task.get("required", []) + (task.get("names") or [])), "必需测试不能跳过")
        top_skips = Counter({name: count for name, count in skips.items() if "/" not in name})
        check(runs == selected == passes + top_skips, "任务实际 run/pass/skip 覆盖不符")
        profile, worker = task.get("profile"), task.get("worker")
        if worker is not None:
            expected_names = sum((verifier.selection(compiled, slot, profile)[0] for slot in shards.BATCHES[profile][worker]), Counter())
        elif task.get("bucket") is not None:
            expected_names = bucket_selection(compiled, task["bucket"], task["buckets"])
        else:
            expected_names = Counter({name: 1 for name in task["names"]}) if task.get("names") is not None else compiled
        check(selected == expected_names, "任务过滤器不属于实际选定测试")
        key = (task["package"], task["race"], bool(task.get("migration")))
        group = groups.setdefault(key, {"compiled": compiled, "selected": Counter(), "passes": Counter(), "full": task["names"] is None})
        check(group["compiled"] == compiled and group["full"] == (task["names"] is None) and
              not group["selected"].keys() & selected.keys(), "跨任务清单不一致/重复覆盖")
        group["selected"].update(selected)
        group["passes"].update(passes)
    for (package, race, migration), group in groups.items():
        names = list(module("merge-gate-migration").NAMES) if migration else required[race].get(package, [])
        if migration:
            check(not race and plan.get("migrations") is True, "迁移权威只能由独立 ordinary 任务执行")
        expected_names = group["compiled"] if group["full"] else Counter(names)
        check(group["selected"] == expected_names, "完整套件/命名任务并集不等于必需清单")
        check(all(group["passes"][name] == 1 for name in names), "必需测试没有精确一次实际 pass")
    for race, packages in required.items():
        for package, names in packages.items():
            group = groups.get((package, race, False), {})
            check(all(group.get("passes", {}).get(name) == 1 for name in names), "必需模式/包任务整体缺失")
    if plan.get("migrations"):
        check(("agentworkspace/internal/store", False, True) in groups, "缺少独立 ordinary 迁移证明")
    return {**{field: plan[field] for field in IDENTITY}, "schema": 1, "result": "success",
            "source": plan.get("source", {}), "policy_digest": plan.get("policy_digest"), "controller_sha": plan.get("controller_sha", ""),
            "race": {p: sorted(names) for p, names in required[True].items()},
            "ordinary_required": {p: sorted(names) for p, names in required[False].items()}, "migrations": plan.get("migrations", False),
            "tasks": plan["tasks"], "evidence": evidence}


def policy_digest(root):
    digest = hashlib.sha256()
    for path in POLICY_PATHS:
        digest.update(path.encode() + b"\0" + (Path(root) / path).read_bytes() + b"\0")
    return digest.hexdigest()


def inventory(root, package, race, directory, build_flags):
    metadata = json.loads(command(["go", "list", *build_flags, "-json", *(["-race"] if race else []), package], root,
                                  capture_output=True, text=True).stdout)
    check(not metadata.get("Incomplete") and not metadata.get("Error"), "测试包元数据不完整")
    if not metadata.get("TestGoFiles") and not metadata.get("XTestGoFiles"):
        return Counter()
    output = Path(directory) / "inventory.json"
    with output.open("wb") as stream:
        command(["go", "test", *build_flags, "-count=1", *(["-race"] if race else []), "-json", "-list", "^(Test|Example|Fuzz)", package], root, stdout=stream)
    # The shared verifier deliberately rejects empty inventories; packages without tests are valid.
    names = Counter()
    for row in verifier.events(output, package):
        check(row["Action"] == "output" and not row.get("Test"), "清单事件非法")
        for name in row["Output"].splitlines():
            if name.startswith(("Test", "Example", "Fuzz")):
                verifier.valid_name(name)
                names[name] += 1
    check(all(count == 1 for count in names.values()), "测试清单重复")
    return names


def bucket_selection(compiled, bucket, total):
    check(type(bucket) is int and type(total) is int and total == 8 and bucket in range(total), "独立桶配置非法")
    return Counter({name: count for name, count in compiled.items()
                    if int.from_bytes(hashlib.sha256(name.encode()).digest()[:8], "big") % total == bucket})


def verify_suite(path, package, selected, required, allow_skips):
    skips = Counter()
    normalized = Path(str(path) + ".verified")
    with path.open(encoding="utf-8") as source, normalized.open("w", encoding="utf-8") as output:
        for line in source:
            row = verifier.decode(line)
            if row.get("Action") == "skip":
                name = row.get("Test", "")
                check(allow_skips and name and name.split("/", 1)[0] not in required, "必需测试跳过或未执行，不能作为通过证据")
                skips[name] += 1
                row["Action"] = "pass"
            output.write(json.dumps(row) + "\n")
    runs, passes = verifier.verify(normalized, package, selected)
    top_skips = Counter({name: count for name, count in skips.items() if "/" not in name})
    return runs, passes - top_skips, skips


def run_vet(root, packages):
    check(packages and all(re.fullmatch(r"[A-Za-z0-9._~+-]+(?:/[A-Za-z0-9._~+-]+)*", p) for p in packages), "vet 包清单非法")
    command(["go", "vet", *packages], root)


def ci_tests(root, manifest):
    directory = Path(root) / ".github/scripts"
    paths = set(directory.glob("test-*.py"))
    for prefix, suites in manifest.get("ci_suites", {}).items():
        if list(directory.glob(prefix)):
            for name in suites:
                path = directory / name
                check(path.is_file(), "CI 模块缺少必需套件：" + name)
                paths.add(path)
    names = {path.name for path in paths}
    required = set(manifest["ci_tests"])
    check(required <= names, "必需 CI 自测缺失：" + ", ".join(sorted(required - names)))
    for prefix, tests in manifest.get("ci_modules", {}).items():
        if list(directory.glob(prefix)):
            check(any(any(fnmatch.fnmatchcase(name, pattern) for pattern in tests) for name in names), "CI 模块缺少已登记自测：" + prefix)
    check(all(path.is_file() and not path.is_symlink() for path in paths), "CI 自测文件非法")
    return sorted(paths)


def run_go(root, task):
    if task.get("migration"):
        check(task["package"] == "agentworkspace/internal/store" and task["race"] is False and
              task["names"] == list(module("merge-gate-migration").NAMES), "迁移模板只允许固定 ordinary 必需测试")
        with module("merge-gate-migration").generated(root, HERE / "merge-gate-migrations.json", mode=detect_schema_mode(root)) as flags:
            return _run_go(root, task, flags)
    return _run_go(root, task, [])


def _run_go(root, task, build_flags):
    package, race = task["package"], task["race"]
    check(re.fullmatch(r"[A-Za-z0-9._~+-]+(?:/[A-Za-z0-9._~+-]+)*", package) is not None, "包路径非法")
    with tempfile.TemporaryDirectory(prefix="merge-tests-") as temporary:
        compiled = inventory(root, package, race, temporary, build_flags)
        check(not set(task.get("required", [])) - compiled.keys(), "必需名称不在实际编译测试清单中")
        if not compiled:
            check(task["names"] is None and task["worker"] is None, "必需测试/分片不能使用空清单")
            command(["go", "test", *build_flags, "-count=1", *(["-race"] if race else []), "-run", "^$", package], root)
            return {"compiled": {}, "selected": {}, "compile_only": True}
        if task["names"] is not None:
            selected = Counter({name: 1 for name in task["names"]})
            check(selected and not selected.keys() - compiled.keys(), "必需名称不在实际编译测试清单中")
            profile = task["profile"]
            groups = shards.execution_subsets(selected, profile, 6 if profile == "store" else None)
        elif task.get("bucket") is not None:
            groups = [bucket_selection(compiled, task["bucket"], task["buckets"])]
        elif task["worker"] is not None:
            profile, worker = task["profile"], task["worker"]
            check(profile in shards.BATCHES and type(worker) is int and worker in range(len(shards.BATCHES[profile])), "分片配置非法")
            groups = [subset for slot in shards.BATCHES[profile][worker]
                      for subset in shards.execution_subsets(verifier.selection(compiled, slot, profile)[0], profile, slot)]
        else:
            groups = [compiled]
        observed_runs, observed_passes, observed_skips = Counter(), Counter(), Counter()
        for index, selected in enumerate(groups):
            output = Path(temporary) / (str(index) + ".json")
            pattern = verifier.run_pattern(selected)
            argv = ["go", "test", *build_flags, "-count=1", *(["-race"] if race else []), "-json", "-run", pattern, package]
            try:
                with output.open("wb") as stream:
                    command(argv, root, stdout=stream, env={**os.environ, "TMPDIR": temporary})
            finally:
                if output.exists():
                    shards.log_events(output, sys.stdout)
            runs, passes, skips = verify_suite(output, package, selected, set(task.get("required", [])) | set(task["names"] or []), task["names"] is None)
            observed_runs.update(runs)
            observed_passes.update(passes)
            observed_skips.update(skips)
        return {"compiled": dict(compiled), "selected": dict(sum(groups, Counter())),
                "runs": dict(observed_runs), "passes": dict(observed_passes), "skips": dict(observed_skips)}


def run_task(root, plan, index, event, context, unit=None, kind=None):
    actual = native_identity(root, event, context)
    check(all(plan[field] == actual[field] for field in IDENTITY) and plan.get("source") == actual["source"], "计划与实际 checkout/run/来源不符" + RERUN_ALL)
    check(type(index) is int and index in range(len(plan["tasks"])), "任务编号非法" + RERUN_ALL)
    task = plan["tasks"][index]
    check((unit is None or task["unit"] == unit) and (kind is None or task["kind"] == kind), "重建计划与所选矩阵单元不符" + RERUN_ALL)
    detail = {}
    if task["kind"] == "go":
        detail = run_go(root, task)
    elif task["kind"] in ("web", "bridge"):
        routing.clients({"mode": "feedback", task["kind"]: True}, task["kind"])
    elif task["kind"] == "vet":
        run_vet(root, task["packages"])
        detail = {"packages": task["packages"]}
    elif task["kind"] == "ci":
        scripts = ci_tests(root, read_json(HERE / "merge-gate-manifest.json"))
        periodic = {"test-periodic-clients.py", "test-periodic-diagnostics.py", "test-periodic-full.py", "test-periodic-history.py"}
        discovered = (Path(root) / ".github/scripts/periodic-full.py").is_file() and periodic <= {script.name for script in scripts}
        for script in scripts:
            env = dict(os.environ)
            env.pop("CI_TESTS_DISCOVERED", None)
            if discovered and script.name == "test-ci-scheduling.py":
                env["CI_TESTS_DISCOVERED"] = "1"
            command([sys.executable, "-B", str(script), "-v"], root, env=env)
    else:
        check(task["kind"] == "identity", "未知任务类型")
    return {**actual, "unit": task["unit"], "result": "success", "detail": detail}


def read_json(path):
    return verifier.decode(Path(path).read_text(encoding="utf-8"))


def load_evidence(directory):
    directory = Path(directory)
    nested = sorted(directory.glob("*/unit.json"))
    flat = directory / "unit.json"
    if flat.exists() or flat.is_symlink():
        check(flat.is_file() and not flat.is_symlink() and not nested and list(directory.iterdir()) == [flat],
              "任务证据缺失、重复或多余" + RERUN_ALL)
        return [read_json(flat)]
    check(all(path.is_file() and not path.is_symlink() and not path.parent.is_symlink() for path in nested),
          "任务证据缺失、重复或多余" + RERUN_ALL)
    return [read_json(path) for path in nested]


def load_manifest(path):
    value = read_json(path)
    check(value.get("schema") == 1 and isinstance(value.get("rules"), list) and value["rules"], "回归登记 schema/rules 非法")
    required = {"test-ci-scheduling.py", "test-store-shard.py", "test-merge-gate.py", "test-merge-gate-publish.py", "test-merge-gate-workflow.py", "test-merge-gate-migration.py"}
    check(isinstance(value.get("ci_tests"), list) and required <= set(value["ci_tests"]), "必需 CI 自测登记不完整")
    for key in ("ci_modules", "ci_suites"):
        check(isinstance(value.get(key, {}), dict), "CI 模块登记非法")
        for prefix, suites in value.get(key, {}).items():
            check(isinstance(prefix, str) and prefix and not prefix.startswith("/") and ".." not in prefix.split("/") and
                  isinstance(suites, list) and suites and all(isinstance(name, str) and name.endswith(".py") and "/" not in name for name in suites), "CI 套件登记非法")
    for path_key in ("migration_paths", "target_v1_migration_paths"):
        if path_key not in value:
            continue
        patterns = value[path_key]
        check(isinstance(patterns, list) and patterns and all(isinstance(p, str) and p and not p.startswith("/") and ".." not in p.split("/") for p in patterns), "迁移路径登记非法")
    for rules_key in ("rules", "target_v1_rules"):
        if rules_key == "target_v1_rules" and rules_key not in value:
            continue
        rules_list = value.get(rules_key)
        check(isinstance(rules_list, list) and rules_list, "回归登记 schema/rules 非法")
        for rule in rules_list:
            check(isinstance(rule.get("paths"), list) and rule["paths"] and all(isinstance(p, str) and p and not p.startswith("/") and ".." not in p.split("/") for p in rule["paths"]), "回归路径登记非法")
            for key in ("tests", "ordinary"):
                check(isinstance(rule.get(key, {}), dict), "回归包登记非法")
                for package, names in rule.get(key, {}).items():
                    check(isinstance(package, str) and isinstance(names, list) and names and len(names) == len(set(names)), "必需回归名称登记非法")
                    for name in names:
                        verifier.valid_name(name)
    return value


def write_json(path, value):
    Path(path).parent.mkdir(parents=True, exist_ok=True)
    Path(path).write_text(json.dumps(value, sort_keys=True, ensure_ascii=True) + "\n", encoding="utf-8")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    subs = parser.add_subparsers(dest="command", required=True)
    inspect = subs.add_parser("inspect", help="只读列出路径、包和普通/race 必需测试，不运行测试")
    inspect.add_argument("--root", type=Path, default=Path.cwd())
    inspect.add_argument("--base", required=True)
    inspect.add_argument("--sha", required=True)
    inspect.add_argument("--manifest", type=Path, default=HERE / "merge-gate-manifest.json")
    identity_parser = subs.add_parser("identity", help="先保存不可变合并身份，不执行 diff 格式或 Go 发现")
    identity_parser.add_argument("output", type=Path)
    plan_parser = subs.add_parser("plan")
    plan_parser.add_argument("output", type=Path)
    run = subs.add_parser("run")
    run.add_argument("plan", type=Path)
    run.add_argument("index", type=int)
    run.add_argument("output", type=Path)
    run.add_argument("--unit")
    run.add_argument("--kind")
    final = subs.add_parser("final")
    final.add_argument("plan", type=Path)
    final.add_argument("evidence", type=Path)
    final.add_argument("output", type=Path)
    args = parser.parse_args()
    if args.command == "inspect":
        check(re.fullmatch(SHA, args.sha) is not None and git(args.root, "rev-parse", "HEAD") == args.sha, "依赖图必须来自 --sha 的实际 checkout")
        check_diff(args.root, args.base, args.sha)
        selected = select(args.root, args.base, args.sha, load_manifest(args.manifest))
        selected["tasks"] = tasks(selected) if not selected["unresolved"] else []
        print(json.dumps(selected, sort_keys=True, ensure_ascii=True, indent=2))
        check(not selected["unresolved"], "必需测试未解析，已拒绝生成可执行计划")
        return
    root = Path.cwd()
    event = read_json(os.environ["GITHUB_EVENT_PATH"])
    actual = native_identity(root, event, os.environ, verify_diff=args.command != "identity")
    if args.command == "identity":
        value = {**actual, "schema": 1, "kind": "merge-identity", "policy_digest": policy_digest(HERE.parents[1]),
                 "controller_sha": os.environ.get("MERGE_WORKFLOW_SHA", "") if os.environ["GITHUB_EVENT_NAME"] == "workflow_dispatch" else ""}
        check(len(json.dumps(value).encode("utf-8")) <= 65536, "初始身份超过有界 artifact 限制")
        write_json(args.output, value)
        return
    if args.command == "plan":
        selected = select(root, actual["base"], actual["sha"], load_manifest(HERE / "merge-gate-manifest.json"))
        plan = {**actual, **selected, "tasks": tasks(selected), "policy_digest": policy_digest(HERE.parents[1]),
                "controller_sha": os.environ.get("MERGE_WORKFLOW_SHA", "") if os.environ["GITHUB_EVENT_NAME"] == "workflow_dispatch" else ""}
        write_json(args.output, plan)
        matrix = {"include": [{"index": index, "unit": task["unit"], "kind": task["kind"]}
                              for index, task in enumerate(plan["tasks"])]}
        with open(os.environ["GITHUB_OUTPUT"], "a", encoding="utf-8") as output:
            output.write("matrix=" + json.dumps(matrix, ensure_ascii=True) + "\nrun_attempt=" + actual["run_attempt"] + "\n")
    else:
        plan = read_json(args.plan)
        check(all(plan[field] == actual[field] for field in IDENTITY), "计划身份不匹配" + RERUN_ALL)
        if args.command == "run":
            write_json(args.output, run_task(root, plan, args.index, event, os.environ, args.unit, args.kind))
        else:
            evidence = load_evidence(args.evidence)
            write_json(args.output, finalize(plan, json.loads(os.environ["NEEDS_JSON"]), evidence))


if __name__ == "__main__":
    try:
        main()
    except (ValueError, KeyError, TypeError, OSError, UnicodeError, subprocess.CalledProcessError) as error:
        print(f"Merge 校验失败：{error}", file=sys.stderr)
        sys.exit(1)
