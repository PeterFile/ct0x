import io
import json
import re
import unittest
from contextlib import redirect_stderr, redirect_stdout
from unittest.mock import patch

import go_required


class RequiredGoTest(unittest.TestCase):
    def run_events(self, *events, code=0):
        with patch("subprocess.run") as execute, redirect_stdout(io.StringIO()), redirect_stderr(io.StringIO()) as err:
            execute.return_value.stdout = "\n".join(json.dumps(event) for event in events)
            execute.return_value.returncode = code
            status = go_required.run("./internal/provider", ["TestConfig", "TestWarm/reuse"], ["-race"])
            command = execute.call_args.args[0]
            self.assertIn("-race", command)
            self.assertIn("./internal/provider", command)
            pattern = command[command.index("-run") + 1]
            self.assertTrue(re.search(pattern, "TestWarm"))
            self.assertTrue(re.search(pattern, "TestConfig"))
            self.assertFalse(re.search(pattern, "TestConfigExtra"))
            return status, err.getvalue()

    def test_only_matching_pass_events_count(self):
        events = [
            {"Action": "pass", "Test": "TestConfig"},
            {"Action": "pass", "Test": "TestWarm"},
            {"Action": "pass"},
        ]
        for other in [
            {"Action": "skip", "Test": "TestWarm/reuse"},
            {"Action": "pass", "Test": "TestWarm/reuse-old"},
            {"Action": "output", "Output": "--- PASS: TestWarm/reuse (0.01s)"},
        ]:
            with self.subTest(other=other):
                status, error = self.run_events(*events, other)
                self.assertNotEqual(status, 0)
                self.assertIn("TestWarm/reuse", error)
        events.append({"Action": "pass", "Test": "TestWarm/reuse"})
        self.assertEqual(self.run_events(*events), (0, ""))
        self.assertNotEqual(self.run_events(*events, code=1)[0], 0)
