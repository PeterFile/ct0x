import errno
import json
import sys
from pathlib import Path

root = Path(sys.argv[1])
control = json.loads((root / "control.json").read_text())
worker = json.loads((root / "worker.json").read_text())
host = json.loads((root / "egress.json").read_text())
assert "error" not in host
assert control["version"] == "codex-cli 0.172.0"
assert control["interfaces"] == worker["interfaces"] == ["lo"]
for name in ("pid", "net"):
    assert len({control[name], worker[name], host[f"host_{name}"]}) == 3
assert worker["unix_errno"] == worker["auth_errno"] == errno.ENOENT
assert worker["tcp_errno"] == errno.ECONNREFUSED
assert control["oauth_and_auth_write_errno"][0] in (errno.EPERM, errno.EACCES)
assert control["oauth_and_auth_write_errno"][1] in (errno.EPERM, errno.EACCES, errno.EROFS)
assert control["oauth_denied_tcp_accepts"] == 0 and control["auth_unchanged"]
assert control["account"]["result"]["account"]["type"] == "chatgpt"
assert not control["thread_environments"]
assert control["positive"]["status"] == "completed"
assert any(item.get("text") == "fixture text across private TLS egress" for item in control["positive"]["items"])
assert control["unauthorized"]["status"] == "failed"
assert control["unauthorized"]["error"]["message"] == f'error sending request for url ({control["denied_url"]})'
assert "role=control" in (root / "control.stderr.log").read_text()
assert sum(path == "POST /v1/responses" for path in host["model_paths"]) == 3
assert not any("/oauth/" in path for path in host["model_paths"])
assert {c["authority"] for c in host["connects"] if c["accepted"]} == {"models.fixture.invalid:443"}
assert {c["authority"] for c in host["connects"] if not c["accepted"]} == {
    "outside.fixture.invalid:443", "models.fixture.invalid:444",
}
print("PASS: Codex TLS through exact CONNECT gate, fake origin and blocked OAuth have zero refresh requests, "
      "independent worker cannot reach relay or auth")
