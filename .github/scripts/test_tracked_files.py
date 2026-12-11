import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path


class TrackedFilesTest(unittest.TestCase):
    def test_only_tracked_private_paths_fail(self):
        script = Path(__file__).resolve().with_name("check_tracked_files.py")
        with tempfile.TemporaryDirectory() as directory:
            repo = Path(directory)
            subprocess.run(["git", "init", "-q"], cwd=repo, check=True)
            shutil.copyfile(script.parents[2] / ".gitignore", repo / ".gitignore")
            allowed = [
                "data/query.sql", ".env.example", "web/.env.example",
                ".codex/agents/review.toml", ".codex/rules/team.rules", ".codex/config.toml",
                ".claude/settings.json",
                ".cursor/rules/project.mdc", ".claude/rules/project.md",
                ".agents/skills/build/SKILL.md", "internal/provider/testdata/.codex/auth.json",
                "internal/provider/testdata/settings.json", "testdata/.env.local",
            ]
            paths = [
                ".local/session\nrecord", ".codex/auth.json",
                ".codex/sessions/2026/run.jsonl", ".codex/archived_sessions/run.jsonl",
                ".pi/agent/auth.json", ".pi/agent/models.json", ".pi/agent/settings.json",
                ".pi/agent/mcp.json", ".pi/agent/sessions/run.jsonl", ".claude.json",
                ".claude/settings.local.json",
                ".config/opencode/opencode.json", ".git-credentials", ".netrc",
                ".env.local", "web/.env.local",
            ]
            for extension in ("db", "sqlite", "sqlite3"):
                paths.extend(f"data/cache.{extension}{suffix}" for suffix in ("", "-wal", "-shm", "-journal"))
            for path in allowed + paths:
                file = repo / path
                file.parent.mkdir(parents=True, exist_ok=True)
                file.touch()
            subprocess.run(["git", "-c", "core.excludesFile=/dev/null", "add", "--", ".gitignore", *allowed],
                           cwd=repo, check=True)
            command = [sys.executable, str(script)]
            subprocess.run(command, cwd=repo / "data", check=True)
            for path in paths:
                with self.subTest(path=path):
                    subprocess.run(["git", "add", "-f", "--", path], cwd=repo, check=True)
                    result = subprocess.run(command, cwd=repo / "data", capture_output=True)
                    self.assertEqual(result.returncode, 1)
                    self.assertIn(b"Git index", result.stderr)
                    subprocess.run(["git", "rm", "-q", "--cached", "--", path], cwd=repo, check=True)
