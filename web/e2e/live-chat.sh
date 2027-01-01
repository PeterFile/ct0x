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
channel=${AW_WORKTREE_BROWSER:-chrome}
options=(--browser="$channel")
script=$(cat "$scripts/$flow.js")
if [[ "$flow" == activity-flow || "$flow" == live-chat ]]; then
  script="page => ($script)(page, $(cat "$scripts/avatar-frames.js"))"
  if [[ "$channel" == chrome || "$channel" == msedge ]]; then
    options+=(--config="$scripts/avatar-frames.config.json")
  fi
fi
case "$flow" in
  log-cancel|direct-project|project-workspace|changes|model-trace|parallel-trace)
    script="page => ($script)(page, $(cat "$scripts/open-member-work.js"))"
    ;;
esac
browser open "$address" "${options[@]}"
if [[ "$flow" == inbox && "${AW_MEASURE_INBOX:-}" == 1 ]]; then
  browser run-code "$(cat "$scripts/inbox-timing.js")" --raw > inbox-timing.json
  grep -Fq '"samples"' inbox-timing.json
fi
browser run-code "$script" > browser-receipt.txt
if [[ "$flow" == activity-flow ]]; then
  grep -Fq "$flow-e2e passed" browser-receipt.txt
  browser run-code "$(cat "$scripts/member-work.js")" >> browser-receipt.txt
  grep -Fq "member-work-e2e passed" browser-receipt.txt
fi
browser console error > browser-console.log
grep -Fq "$flow-e2e passed" browser-receipt.txt
if [[ "$flow" == experience ]] && grep -Fq 'Errors: 1,' browser-console.log; then
  refused=$(sed -n 's|^"experience-e2e passed \(/api/v1/projects/[^/]*/project-experiences/[^/]*/retire\)"$|\1|p' browser-receipt.txt)
  [[ -n "$refused" ]]
  grep -Fxq "[ERROR] Failed to load resource: the server responded with a status of 412 (Precondition Failed) @ $address$refused:1" browser-console.log
else
  grep -Fq "Errors: 0" browser-console.log
fi
