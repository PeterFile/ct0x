set -euo pipefail

address=$1
project=$2
channel=$3
task=$4
branch=$5
evidence=$6
mode=${7:-current}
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
      if [[ "${2:-}" == "expand" ]] && rg -Fq "$1 [expanded]" "$evidence/current.yml"; then
        return 0
      fi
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
browser resize 1440 900
click 'button "项目"'
click "button \"$project\"" expand
click "button \"$channel\""
status=已完成
click 'button "频道侧栏"'
click "button \"${task} ${status}\""
click 'button "更多任务操作"'
click 'menuitem "工作树"'
click 'button "查看本轮变更"'
browser run-code 'async page => {
  const review = page.getByRole("dialog", { name: "审阅工作树变更" });
  await review.getByText("new contents", { exact: true }).waitFor();
  await page.context().grantPermissions(["clipboard-read", "clipboard-write"]);
  await review.getByRole("button", { name: "复制补丁" }).click();
  await review.getByText("补丁已复制。", { exact: true }).waitFor();
  const copy = await page.evaluate(() => navigator.clipboard.readText());
  if (!copy.includes("+new contents")) throw new Error("clipboard does not contain the reviewed patch");
  const downloadEvent = page.waitForEvent("download");
  await review.getByRole("link", { name: "导出 .patch" }).click();
  const download = await downloadEvent;
  if (download.suggestedFilename() !== "worktree.patch") throw new Error("unexpected downloaded patch filename");
  await download.saveAs("task-worktree.patch");
  await review.getByRole("button", { name: "关闭审阅" }).click();
  const open = page.getByRole("button", { name: "查看本轮变更", exact: true });
  await open.waitFor();
  if (!await open.evaluate(el => el === document.activeElement)) throw new Error("关闭后没有回到原工作树");
  return "task worktree patch passed";
}' > "$evidence/task-worktree-receipt.txt"
rg -q '^"task worktree patch passed"$' "$evidence/task-worktree-receipt.txt"
rg -q '^\+new contents' "$evidence/task-worktree.patch"
click 'button "查看本轮变更"'
browser run-code 'async page => {
  await page.getByRole("dialog", { name: "审阅工作树变更" }).getByText("new contents", { exact: true }).waitFor();
}' > /dev/null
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
click 'button "选择合回方式"'
if [[ "$mode" == "new_branch" ]]; then
  browser run-code 'async page => {
    const review = page.getByRole("dialog", { name: "审阅工作树变更" });
    const mode = await review.getByLabel("合入方式").inputValue();
    const defaultAuthor = await review.getByLabel("提交作者").inputValue();
    const defaultMessage = await review.getByLabel("提交说明").inputValue();
    if (mode !== "new_branch" || defaultAuthor !== "源仓库作者" || !defaultMessage) throw new Error("incorrect merge defaults");
    await review.getByLabel("新分支名称").fill("reviewed/fix-notes");
    await review.getByLabel("提交说明").fill("编辑后的说明");
    await review.getByLabel("提交作者").fill("提交作者");
    await review.getByLabel("作者邮箱").fill("custom@example.invalid");
    await page.screenshot({ path: "new-branch-confirmation.png" });
    return "new branch defaults passed";
  }' > "$evidence/worktree-new-branch-receipt.txt"
  rg -q '^"new branch defaults passed"$' "$evidence/worktree-new-branch-receipt.txt"
fi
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
click 'button "确认安全释放"'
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
rg -q "Errors: 0" "$evidence/browser-console.log"
