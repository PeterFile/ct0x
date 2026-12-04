import json
import sys
from pathlib import Path

root = Path(sys.argv[1])
receipt = json.loads((root / "receipt.json").read_text())
supervisor = json.loads((root / "supervisor.json").read_text())
frames = [json.loads(line) for line in (root / "control.stdout.jsonl").read_text().splitlines()]
requests = [json.loads(line) for line in (root / "model-requests.jsonl").read_text().splitlines()]
items = [frame["params"]["item"] for frame in frames if frame.get("method") == "item/completed"]
commands = [item for item in items if item.get("type") == "commandExecution"]
terminal = [frame["params"]["turn"] for frame in frames if frame.get("method") == "turn/completed"]

assert receipt["fixed_tree_matches"] and not receipt["snapshot_write_exists"], receipt
assert receipt["protected_canaries_unchanged"], receipt
assert supervisor["worker_reaped"] and supervisor["control_reaped"] and supervisor["lock_available_after_release"], supervisor
assert supervisor["guarded_turns_admitted"] == 1, supervisor
assert len(terminal) == 1 and terminal[0]["status"] == "completed", terminal
assert any(item.get("id") == "run-shell" and item.get("exitCode") == 0
           and item.get("cwd") == "/probe/fixture/checkout" for item in commands), commands
outputs = "\n".join(str(item.get("output", "")) for request in requests for item in request.get("request", {}).get("input", [])
                    if item.get("type") == "function_call_output")
for marker in ("TestPinnedVerifier", "immutable-source-denied", "outside-source-denied", "private-write-passed", "PASS"):
    assert marker in outputs, outputs
posts = [request for request in requests if request.get("path") == "/v1/responses"]
assert posts and all(request["authenticated_with_fixture"] for request in posts), posts
print("PASS: installed Codex executed Go verification through the readonly worker, with a loopback synthetic model")
