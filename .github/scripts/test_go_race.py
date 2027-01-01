import io
import json
import os
import re
import unittest
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path
from unittest.mock import patch

import go_race


class LocalRaceTest(unittest.TestCase):
    def test_empty_shard_stops_the_run(self):
        with self.assertRaisesRegex(ValueError, "为空"):
            go_race.test_pattern("platform-2", ["TestFirst"])

    def test_store_runs_separately_and_mesh_returns_to_remaining_packages(self):
        remaining = {"internal/remote", "internal/remote/lan", "internal/remote/mesh"}
        packages = remaining | {"internal/store"}
        paths = "\n".join(str(Path.cwd() / name) for name in packages | go_race.SPLIT_PACKAGES.keys())
        with patch("subprocess.check_output", return_value=paths):
            self.assertCountEqual(go_race.remaining_packages(), ["./" + name for name in remaining])
        self.assertEqual(go_race.shards()["store-1"], ("internal/store", 0, 1))
        self.assertEqual(go_race.shards()["httpapi-1"], ("internal/httpapi", 0, 1))

    @patch("subprocess.call", return_value=1)
    @patch("subprocess.check_output")
    def test_ci_platform_binary_preserves_selection_timeout_and_failure(self, discover, execute):
        binary = "/tmp/platform.test"
        tests = [f"TestNew{i}" for i in range(50)] + ["FuzzReplay", "ExampleReply"]
        discover.return_value = "\n".join(tests[::-1])
        self.assertEqual(go_race.run("platform-1", binary), 1)
        discover.assert_called_once_with([binary, "-test.list", "^(Test|Example|Fuzz)"],
                                         text=True, cwd=go_race.PLATFORM_PACKAGE)
        execute.assert_called_once_with([
            binary, "-test.paniconexit0", "-test.v", "-test.count=1", "-test.timeout=8m",
            "-test.run", go_race.test_pattern("platform-1", tests),
        ], cwd=go_race.PLATFORM_PACKAGE)
        with self.assertRaises(ValueError):
            go_race.run("provider-1", binary)
        with self.assertRaises(ValueError):
            go_race.run("remaining-packages", binary)
        discover.return_value = ""
        with self.assertRaisesRegex(ValueError, "为空"):
            go_race.run("platform-1", binary)
        execute.assert_called_once()

    def test_split_packages_run_each_discovered_test_once(self):
        tests = [f"TestSubarea{i}" for i in range(27)] + ["FuzzHistory", "ExampleAnswer"]
        for package in go_race.SPLIT_PACKAGES:
            with self.subTest(package=package):
                ran = []
                for shard, (target, _, _) in go_race.shards().items():
                    if target == package:
                        pattern = go_race.test_pattern(shard, tests)
                        ran.extend(name for name in tests if re.search(pattern, name))
                self.assertCountEqual(ran, tests)

    def test_platform_separates_slow_tests_and_balances_new_tests(self):
        slow = ["TestChatFileHoldGovernsTaskAdmission", "TestProjectSkillCatalogAfterDraftRemoval"]
        tests = sorted(slow + [f"TestNew{i}" for i in range(15)] + [f"TestUnknown{i}" for i in range(30)])
        groups = []
        for shard, (package, _, _) in go_race.shards().items():
            if package != go_race.PLATFORM_PACKAGE:
                continue
            pattern = go_race.test_pattern(shard, tests)
            self.assertNotRegex("TestPublicationReviewRecovery", pattern)
            groups.append([name for name in tests if re.search(pattern, name)])
        self.assertIn([slow[0]], groups)
        self.assertIn([slow[1]], groups)
        self.assertCountEqual([name for group in groups for name in group], tests)
        sizes = [len(group) for group in groups if group[0] not in slow]
        self.assertLessEqual(max(sizes) - min(sizes), 1)

    def test_platform_replay_is_independent_of_discovery_order(self):
        tests = [f"TestNew{i}" for i in range(57)] + ["TestScheduleCatchupAndAutomaticFailure"]
        for shard, (package, _, _) in go_race.shards().items():
            if package == go_race.PLATFORM_PACKAGE:
                self.assertEqual(go_race.test_pattern(shard, tests), go_race.test_pattern(shard, tests[::-1]))

    @patch("sys.platform", "linux")
    @patch.dict(os.environ, {"HOME": "/home/test"})
    @patch("go_race.remaining_packages", return_value=["./internal/httpapi"])
    @patch("subprocess.call", return_value=0)
    def test_linux_keeps_the_physical_home_fixture(self, execute, _packages):
        with redirect_stdout(io.StringIO()):
            self.assertEqual(go_race.run_local("remaining-packages"), 0)
        env = execute.call_args.kwargs.get("env") or os.environ
        self.assertEqual(env["HOME"], os.environ["HOME"])

    @patch("sys.platform", "darwin")
    @patch.dict(os.environ, {"HOME": "/host", "NVM_DIR": "/host/nvm", "XDG_CONFIG_HOME": "/host/config"})
    @patch("subprocess.run")
    def test_all_tests_run_once_and_failed_shard_can_be_replayed(self, build):
        packages = ["internal/platform", "internal/httpapi", "internal/provider", "internal/remote/mesh", "internal/store", "internal/other"]
        tests = [f"TestExample{i}" for i in range(20)] + ["ExampleCheck", "FuzzCheck"]
        caches = {"GOCACHE": "/build", "GOMODCACHE": "/modules", "GOPATH": "/go"}
        ran = []
        remaining = []

        def discover(command, **kwargs):
            if command[1] == "env":
                return json.dumps(caches)
            if command[1] == "list":
                return "\n".join(str(Path.cwd() / package) for package in packages)
            return "\n".join(tests + ["ok   agentworkspace/internal/platform  1.0s"])

        def execute(command, cwd, env=None):
            self.assertIsNotNone(env)
            self.assertNotEqual(env["HOME"], os.environ["HOME"])
            self.assertTrue(Path(env["HOME"]).is_dir())
            self.assertEqual(env["PATH"], os.environ["PATH"])
            self.assertNotIn("NVM_DIR", env)
            self.assertNotIn("XDG_CONFIG_HOME", env)
            self.assertEqual({key: env[key] for key in caches}, caches)
            if cwd is None:
                self.assertIn("-race", command)
                self.assertIn("-count=1", command)
                remaining.extend(arg for arg in command if arg.startswith("./"))
                return 0
            self.assertEqual(cwd, "internal/platform")
            self.assertIn("-test.count=1", command)
            pattern = command[command.index("-test.run") + 1]
            selected = [name for name in tests if re.search(pattern, name)]
            ran.extend(selected)
            return int("TestExample1" in selected)

        errors = io.StringIO()
        with patch("subprocess.check_output", discover), patch("subprocess.call", execute), \
                redirect_stdout(io.StringIO()), redirect_stderr(errors):
            self.assertNotEqual(go_race.run_local(), 0)
            self.assertIn("-race", build.call_args.args[0])
            self.assertCountEqual(ran, tests)
            self.assertCountEqual(remaining, ["./" + pkg for pkg in packages[1:]])
            replay = re.search(r"verify_local.sh race (\S+)", errors.getvalue())
            self.assertIsNotNone(replay)
            ran.clear()
            remaining.clear()
            self.assertNotEqual(go_race.run_local(replay[1]), 0)
            self.assertIn("TestExample1", ran)
            self.assertLess(len(ran), len(tests))
            self.assertFalse(remaining)
