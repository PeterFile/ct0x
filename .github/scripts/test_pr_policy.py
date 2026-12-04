import copy
import io
import json
import os
import subprocess
import tempfile
import unittest
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path
from unittest.mock import patch

import pr_policy


class PullRequestPolicyTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        temp = tempfile.TemporaryDirectory()
        cls.addClassCleanup(temp.cleanup)
        cls.repo = Path(temp.name)
        cls.event_path = cls.repo / "event.json"
        cls.git("init", "-b", "master")
        cls.git("config", "user.name", "CI test")
        cls.git("config", "user.email", "ci-test@example.invalid")
        cls.git("config", "commit.gpgSign", "false")

        cls.write_file("internal/old.go", b"delete\n" * 7000)
        cls.write_file("internal/rename.go", b"rename\n" * 20)
        common = cls.commit("Base")
        cls.write_file("internal/base_only.go", b"target advance\n" * 6000)
        cls.base = cls.commit("Advance target")
        cls.git("switch", "-c", "feature", common)

        (cls.repo / "internal/old.go").unlink()
        cls.git("mv", "internal/rename.go", "internal/new\tname\n.go")
        cls.write_file("internal/new\tname\n.go", b"rename\n" * 20 + b"changed\n")
        cls.write_file("internal/new.go", b"production\n" * 4999)
        cls.write_file("internal/model_test.go", b"test\n" * 6000)
        cls.write_file("internal/httpapi/testdata/transport.go", b"fixture\n")
        cls.write_file("web/src/basic.test.tsx", b"web test\n")
        cls.write_file("web/src/test/setup.ts", b"test setup\n")
        cls.write_file("web/package-lock.json", b"npm dependency\n" * 2000)
        cls.write_file("docs/feature.md", b"guide\n")
        cls.write_file("web/image.png", b"\0binary")
        cls.limit_head = cls.commit("At the limit")

        cls.write_file("internal/new.go", b"production\n" * 5000)
        cls.oversized_head = cls.commit("Past the limit")

    @classmethod
    def git(cls, *args):
        return subprocess.run(
            ["git", *args], cwd=cls.repo, capture_output=True, check=True, text=True
        ).stdout.strip()

    @classmethod
    def write_file(cls, path, data):
        file = cls.repo / path
        file.parent.mkdir(parents=True, exist_ok=True)
        file.write_bytes(data)

    @classmethod
    def commit(cls, message):
        cls.git("add", ".")
        cls.git("commit", "-m", message)
        return cls.git("rev-parse", "HEAD")

    def setUp(self):
        self.pr = {
            "title": "feat(ci): Keep PR checks fast",
            "body": "## Why\nShards run independently.\n## What changed\nSharded Go tests.\n## Verification\nGo and web checks passed.\n",
            "labels": [],
            "base": {"ref": "master", "sha": self.base},
            "head": {"sha": self.limit_head},
        }
        self.repository = {
            "squashMergeAllowed": True,
            "mergeCommitAllowed": False,
            "rebaseMergeAllowed": False,
        }

    def run_policy(self, event_pr=None):
        if event_pr is None:
            event_pr = self.pr
        event = {"number": 34, "pull_request": event_pr}
        self.event_path.write_text(json.dumps(event))
        stdout, stderr = io.StringIO(), io.StringIO()
        previous_dir = os.getcwd()
        self.addCleanup(os.chdir, previous_dir)
        os.chdir(self.repo)
        api_url = "https://example.invalid/api/v3"
        graphql_url = "https://example.invalid/api/graphql"
        responses = {
            f"{api_url}/repos/example/repo/pulls/34": self.pr,
            graphql_url: {"data": {"repository": self.repository}},
        }

        def open_response(request, timeout):
            self.assertEqual(request.get_header("Authorization"), "Bearer fixture-token")
            if request.full_url == graphql_url:
                self.assertEqual(request.get_method(), "POST")
                self.assertEqual(json.loads(request.data)["variables"], {"owner": "example", "name": "repo"})
            else:
                self.assertEqual(request.get_header("X-github-api-version"), "2022-11-28")
            self.assertGreater(timeout, 0)
            return io.BytesIO(json.dumps(responses[request.full_url]).encode())

        with (
            patch.dict(os.environ, {
                "GITHUB_EVENT_PATH": str(self.event_path),
                "GITHUB_REPOSITORY": "example/repo",
                "GITHUB_API_URL": api_url,
                "GITHUB_GRAPHQL_URL": graphql_url,
                "GH_TOKEN": "fixture-token",
            }),
            patch.object(pr_policy, "urlopen", side_effect=open_response),
            redirect_stdout(stdout),
            redirect_stderr(stderr),
        ):
            result = pr_policy.main()
        return result, stdout.getvalue(), stderr.getvalue()

    def test_counts_additions_and_deletions_independently_at_the_limit(self):
        result, output, errors = self.run_policy()
        self.assertEqual(result, 0)
        self.assertEqual(errors, "")
        self.assertEqual(output.splitlines(), [
            "Production additions: 5000",
            "Test additions: 6003",
            "Other additions: 2001",
            "Deletions: 7000",
            "Binary files: 1",
        ])

    def test_rejects_over_limit_when_removing_more_lines_than_it_adds(self):
        self.pr["head"]["sha"] = self.oversized_head
        result, output, errors = self.run_policy()
        self.assertEqual(result, 1)
        self.assertIn("Production additions: 5001", output)
        self.assertIn(pr_policy.WAIVER_LABEL, errors)

    def test_requires_waiver_reason_under_scope(self):
        self.pr["head"]["sha"] = self.oversized_head
        self.pr["labels"] = [{"name": pr_policy.WAIVER_LABEL}]
        self.pr["body"] += "Size waiver: This is part of Verification.\n## Scope\nSize waiver:  \n"
        result, _, errors = self.run_policy()
        self.assertEqual(result, 1)
        self.assertIn("add a nonempty Size waiver:", errors)

    def test_uses_live_waiver_and_body_on_same_head(self):
        self.pr["head"]["sha"] = self.oversized_head
        event_pr = copy.deepcopy(self.pr)
        self.pr["labels"] = [{"name": pr_policy.WAIVER_LABEL}]
        self.pr["body"] += "## Scope\nSize waiver: One atomic file migration.\n"
        self.assertEqual(self.run_policy(event_pr)[0], 0)

    def test_rejects_revoked_waiver_on_same_head(self):
        self.pr["head"]["sha"] = self.oversized_head
        self.pr["body"] += "## Scope\nSize waiver: One atomic file migration.\n"
        event_pr = copy.deepcopy(self.pr)
        event_pr["labels"] = [{"name": pr_policy.WAIVER_LABEL}]
        self.assertEqual(self.run_policy(event_pr)[0], 1)

    def test_rejects_drift_before_measuring_git(self):
        event_pr = copy.deepcopy(self.pr)
        event_pr["head"]["sha"] = self.oversized_head
        result, output, errors = self.run_policy(event_pr)
        self.assertEqual(result, 1)
        self.assertEqual(output, "")
        self.assertIn("base or head moved", errors)

    def test_rejects_missing_metadata_and_non_squash_settings(self):
        self.pr["title"] = "private title"
        self.pr["body"] = "## Why\n<!-- private body -->\n## What changed\n"
        self.repository["mergeCommitAllowed"] = True
        result, _, errors = self.run_policy()
        self.assertEqual(result, 1)
        self.assertIn("type(scope): subject", errors)
        self.assertIn("nonempty ## Why", errors)
        self.assertIn("nonempty ## What changed", errors)
        self.assertIn("nonempty ## Verification", errors)
        self.assertIn("allow squash merges only", errors)
        self.assertNotIn("private", errors)


if __name__ == "__main__":
    unittest.main()
