set -euo pipefail

address=$1
scripts=$2
flow=${3:-live-chat}
session="workspace-chat-$$"

browser() {
  if [[ -n "${AW_PLAYWRIGHT_CLI:-}" ]]; then
    "$AW_PLAYWRIGHT_CLI" --session="$session" "$@"
  else
    npx --yes --package @playwright/cli playwright-cli --session="$session" "$@"
  fi
}

trap 'browser close >/dev/null 2>&1 || true' EXIT
browser open "$address" --browser="${AW_WORKTREE_BROWSER:-chrome}"
if [[ "$flow" == inbox && "${AW_MEASURE_INBOX:-}" == 1 ]]; then
  browser run-code "$(cat "$scripts/inbox-timing.js")" --raw > inbox-timing.json
  rg -q '"samples"' inbox-timing.json
fi
script=$(cat "$scripts/$flow.js")
if [[ "$flow" == activity-flow || "$flow" == live-chat ]]; then
  script="page => ($script)(page, $(cat "$scripts/avatar-frames.js"))"
fi
browser run-code "$script" > browser-receipt.txt
if [[ "$flow" == activity-flow ]]; then
  rg -q "$flow-e2e passed" browser-receipt.txt
  browser run-code "$(cat "$scripts/member-work.js")" >> browser-receipt.txt
  rg -q "member-work-e2e passed" browser-receipt.txt
fi
browser console error > browser-console.log
rg -q "$flow-e2e passed" browser-receipt.txt
rg -q "Errors: 0" browser-console.log
