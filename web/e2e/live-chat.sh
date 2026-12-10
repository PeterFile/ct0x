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
browser run-code "$(cat "$scripts/$flow.js")" > browser-receipt.txt
browser console error > browser-console.log
grep -Fq -- "$flow-e2e passed" browser-receipt.txt
grep -Fq "Errors: 0" browser-console.log
