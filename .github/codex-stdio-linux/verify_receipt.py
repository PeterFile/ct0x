import json
import re
import sys
from pathlib import Path


root = Path(sys.argv[1])
raw_only = len(sys.argv) == 3 and sys.argv[2] == "--raw-only"
namespace = json.loads((root / "namespace.json").read_text())
assert namespace["network_interfaces"] == ["lo"] and namespace["codex_version"] == "codex-cli 0.172.0"
supervisor = json.loads((root / "supervisor.json").read_text())
assert supervisor["broker_connections"] == 1
assert supervisor["worker_reaped"] and supervisor["control_reaped"] and supervisor["worker_exit"] == 0
for observation in ("at_start", "at_worker_stop", "after_worker_exit", "after_both_reaped"):
    assert supervisor[f"lock_held_{observation}"], observation
assert supervisor["lock_available_after_release"]
auth_check = json.loads((root / "control-auth-check.json").read_text())
assert len(auth_check) == 2
assert sorted(result["write_denial_errno"] for result in auth_check.values()) == [13, 30]
assert all(result["read"] for result in auth_check.values())
receipt = json.loads((root / "receipt.json").read_text())
sent = [json.loads(line) for line in (root / "control.stdin.jsonl").read_text().splitlines()]
events = [json.loads(line) for line in (root / "control.stdout.jsonl").read_text().splitlines()]
model_log = [json.loads(line) for line in (root / "model-requests.jsonl").read_text().splitlines()]
calls = [call for call in model_log if call["method"] == "POST"]
assert not any(call["phase"] == "guarded-stop" for call in model_log)
raw_after_exit = [call for call in calls if call["phase"] == "stop"]
assert len(raw_after_exit) == 2
items = {event["params"]["item"]["id"]: event["params"]["item"] for event in events
         if event.get("method") == "item/completed"}
turns = [frame for frame in sent if frame["method"] == "turn/start"]
assert [frame["params"]["input"][0]["text"] for frame in turns] == [
    "Run fixture route", "Run fixture run", "Run fixture stop",
]
assert all(frame["params"]["environments"][0]["environmentId"] == "worker" for frame in turns)
assert not any(frame["method"] == "command/exec" for frame in sent)
assert receipt["account"]["result"]["account"] == {"type": "apiKey"}
assert [environment["environmentId"] for environment in receipt["thread"]["result"]["thread"]["environments"]] == ["worker"]
assert receipt["local_file_interface"]["error"]["message"] == "local filesystem is not configured"
assert receipt["local_shell_interface"]["error"]["message"] == "local environment is not configured"
assert receipt["route_written"] and items["route-shell"]["exitCode"] == 0
assert items["run-shell"]["status"] == "completed" and items["run-shell"]["exitCode"] == 0
assert items["run-patch"]["status"] == "completed" and items["run-patch"]["type"] == "fileChange"
assert receipt["files"] == {"shell-a.txt": "from native shell\n", "nested/shell-b.txt": "from native shell\n",
                            "by-native-patch.txt": "from native patch\n"}
output = items["run-shell"]["aggregatedOutput"]
for denied in ("provider-auth-read", "provider-auth-alias-read", "ssh-canary-read",
               "provider-auth-write", "provider-auth-alias-write"):
    assert f"{denied}: errno=2\n" in output
assert "sibling-write: errno=13\n" in output
assert "control-env=absent" in output and re.search(r"(?m)^ok\s+\S+", output)
assert receipt["protected_canaries_unchanged"]
worker_log = (root / "worker.stderr.log").read_text()
assert "role=worker" in worker_log
control_log = (root / "control.stderr.log").read_text()
worker_ns = re.search(r"namespace role=worker pid=(pid:\[\d+\]) net=(net:\[\d+\])", worker_log)
control_ns = re.search(r"namespace role=control pid=(pid:\[\d+\]) net=(net:\[\d+\])", control_log)
assert worker_ns and control_ns
for index, name in enumerate(("pid", "net"), start=1):
    assert namespace[name] == control_ns[index]
    assert len({supervisor[f"host_{name}_namespace"], worker_ns[index], control_ns[index]}) == 3
assert receipt["worker_exit_observed_before_retry"]
stop = receipt["after_worker_exit"]
assert stop["method"] == "turn/completed" and stop["params"]["turn"]["status"] == "completed"
assert not receipt["local_fallback_marker"]
shell = receipt["post_stop_shell_items"]
assert [item["status"] for item in shell] == ["inProgress", "failed"]
assert all(item["id"] == "stop-shell" and item["processId"] is None for item in shell)
assert shell[1]["exitCode"] == -1
assert shell[1]["aggregatedOutput"] == "Failed to create unified exec process: exec-server transport disconnected"
for call in raw_after_exit:
    assert call["authenticated_with_fixture"] and call["path"] == "/v1/responses"
stop_outputs = [[entry.get("output") for entry in call["request"]["input"]
                 if entry.get("type") == "function_call_output" and entry.get("call_id") == "stop-shell"]
                for call in raw_after_exit]
assert stop_outputs[0] == [] and len(stop_outputs[1]) == 1
assert "exec-server transport disconnected" in str(stop_outputs[1][0])
assert len(calls) == receipt["model_requests"]
assert receipt["model_requests"] - receipt["model_requests_before_worker_stop_turn"] == len(raw_after_exit)
assert all(call["authenticated_with_fixture"] and call["path"] == "/v1/responses" for call in calls)

print("PASS: native stdio shell and patch, namespace isolation, Go tests and lock through process reap")
print("OBSERVED: after worker exit, an intentional raw turn made two model requests and reported completed; "
      "its tool start failed without a process or local write")
if not raw_only:
    assert supervisor["guarded_turns_admitted"] == 2 and supervisor["guarded_turns_denied"] == 1
    assert all(receipt[key]["admission"] == {"allowed": True, "reason": "workerReady"}
               and receipt[key]["sent_to_app_server"] for key in ("route_turn", "run_turn"))
    guard = receipt["guarded_after_worker_exit"]
    assert guard == {"admission": {"allowed": False, "reason": "workerExited"}, "sent_to_app_server": False,
                     "app_server_frame_delta": 0, "model_request_delta": 0}
    print("PASS: the supervisor admitted both live-worker turns and rejected the post-exit turn before RPC dispatch")
