set -euo pipefail

address=$1
project=$2
channel=$3
task=$4
branch=$5
evidence=$6
session="workspace-worktree-$$"

browser() {
  if [[ -n "${AW_PLAYWRIGHT_CLI:-}" ]]; then
    "$AW_PLAYWRIGHT_CLI" --session="$session" "$@"
  else
    npx --yes --package @playwright/cli playwright-cli --session="$session" "$@"
  fi
}

snapshot() {
  browser snapshot > "$evidence/current.yml"
}

click() {
  local ref
  for _ in {1..8}; do
    snapshot
    ref=$(awk -v label="$1" 'index($0, label) && match($0,/\[ref=[^]]+\]/) {print substr($0,RSTART+5,RLENGTH-6); exit}' "$evidence/current.yml")
    if [[ -n "$ref" ]]; then
      browser click "$ref"
      return
    fi
    sleep 1
  done
  cat "$evidence/current.yml" >&2
  return 1
}

trap 'browser close >/dev/null 2>&1 || true' EXIT
browser open "$address" --browser="${AW_WORKTREE_BROWSER:-chrome}"
click "button \"$project\""
click "button \"$channel\""
click 'button "任务"'
click "button \"${task} · 已接纳\""
click 'generic "执行记录与工作树"'
click 'button "查看变更"'
snapshot
rg -q 'dialog "审阅工作树变更"' "$evidence/current.yml"
rg -q 'note.txt' "$evidence/current.yml"
rg -q 'new contents' "$evidence/current.yml"
cp "$evidence/current.yml" "$evidence/worktree-review.yml"
browser screenshot --filename="$evidence/worktree-review.png"
browser resize 390 844
snapshot
rg -q 'region "文件差异"' "$evidence/current.yml"
browser screenshot --filename="$evidence/worktree-review-mobile.png"
click 'button "合回分支"'
click 'button "确认合回"'
for _ in {1..8}; do
  snapshot
  if rg -q --fixed-strings "已合回 $branch" "$evidence/current.yml"; then
    break
  fi
  sleep 1
done
rg -q --fixed-strings "已合回 $branch" "$evidence/current.yml"
cp "$evidence/current.yml" "$evidence/worktree-applied.yml"
browser press Escape
click 'button "安全释放工作树"'
for _ in {1..8}; do
  snapshot
  if rg -q --fixed-strings '工作树已释放。' "$evidence/current.yml"; then
    break
  fi
  sleep 1
done
rg -q --fixed-strings '工作树已释放。' "$evidence/current.yml"
cp "$evidence/current.yml" "$evidence/worktree-released.yml"
browser console error > "$evidence/browser-console.log"
