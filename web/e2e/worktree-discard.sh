set -euo pipefail

address=$1
project=$2
channel=$3
task_card=$4
evidence=$5
preview_path=${6:-}
session="workspace-worktree-discard-$$"

browser() {
  if [[ -n "${AW_PLAYWRIGHT_CLI:-}" ]]; then
    "$AW_PLAYWRIGHT_CLI" --session="$session" "$@"
  else
    npx --yes --package @playwright/cli playwright-cli --session="$session" "$@"
  fi
}

mkdir -p "$evidence"
evidence=$(cd "$evidence" && pwd)
cd "$evidence"
trap 'browser close >/dev/null 2>&1 || true' EXIT
browser open "$address" --browser="${AW_WORKTREE_BROWSER:-chrome}"
browser resize 1440 900
fixture=$(node -e 'process.stdout.write(JSON.stringify(process.argv.slice(1)))' -- "$project" "$channel" "$task_card" "$evidence" "$preview_path")
review=$(cat <<'JS'
  const tree = page.getByRole("navigation", { name: "项目与频道", exact: true });
  await tree.getByRole("button", { name: "项目", exact: true }).click();
  const group = tree.getByRole("region", { name: project, exact: true });
  const toggle = group.getByRole("button", { name: project, exact: true });
  if (await toggle.getAttribute("aria-expanded") === "false") await toggle.click();
  await group.getByRole("button", { name: channel, exact: true }).click();
  const tools = page.getByRole("navigation", { name: "频道工具" });
  await tools.waitFor();
  await tools.getByRole("button", { name: "频道侧栏", exact: true }).click();
  const tasks = page.getByRole("region", { name: "任务列表", exact: true });
  await tasks.getByRole("button", { name: task, exact: true }).click();
  await page.getByRole("button", { name: "更多任务操作", exact: true }).click();
  await page.getByRole("menuitem", { name: "工作树", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "丢弃工作树", exact: true });
  const open = page.getByRole("button", { name: "丢弃工作树 · 先核对范围", exact: true });
  const submit = dialog.getByRole("button", { name: "确认丢弃本轮工作树", exact: true });
  const input = dialog.getByRole("textbox", { name: "确认文字" });
  async function showPreview() {
    const previewResponse = page.waitForResponse(response =>
      new URL(response.url()).pathname.endsWith("/worktree/discard") && response.request().method() === "GET");
    await open.click();
    const response = await previewResponse;
    if (!response.ok()) throw new Error("discard preview request failed");
    const preview = await response.json();
    await input.waitFor();
    if (!preview.confirmation || !preview.revision) throw new Error("discard preview is missing the confirmation");
    await dialog.getByText(preview.confirmation, { exact: true }).waitFor();
    return preview;
  }
  await showPreview();
  await dialog.getByRole("button", { name: "取消", exact: true }).click();
  await dialog.waitFor({ state: "hidden" });
  if (!await open.evaluate(el => el === document.activeElement)) throw new Error("取消后没有回到原执行入口");
  const preview = await showPreview();
  await dialog.getByText("待删除内容 · 共 " + preview.file_count + " 项", { exact: preview.paths.length === preview.file_count }).waitFor();
  await dialog.getByText(/包括未跟踪和已忽略的内容/).waitFor();
  if (previewPath) await dialog.getByText(previewPath, { exact: true }).waitFor();
  if (!await submit.isDisabled()) throw new Error("unconfirmed discard button is enabled");
  await input.fill(preview.confirmation + " ");
  if (!await submit.isDisabled()) throw new Error("incorrect confirmation enabled discard");
  await input.fill(preview.confirmation);
  if (!await submit.isEnabled()) throw new Error("exact confirmation did not enable discard");
  await page.screenshot({ path: evidence + "/worktree-discard.png" });
  await page.setViewportSize({ width: 390, height: 844 });
  const bounds = await dialog.boundingBox();
  if (!bounds || bounds.x < 0 || bounds.x + bounds.width > 390 || bounds.y < 0 || bounds.y + bounds.height > 844) {
    throw new Error("discard dialog extends outside the mobile viewport");
  }
  await page.screenshot({ path: evidence + "/worktree-discard-mobile.png" });
  const discardResponse = page.waitForResponse(response =>
    new URL(response.url()).pathname.endsWith("/worktree/discard") && response.request().method() === "POST");
  await submit.click();
  const response = await discardResponse;
  if (!response.ok()) throw new Error("confirmed discard request failed");
  const inputBody = response.request().postDataJSON();
  if (inputBody.revision !== preview.revision || inputBody.confirmation !== preview.confirmation) {
    throw new Error("discard was not bound to the confirmed preview");
  }
  const receipt = await response.json();
  if (receipt.worktree?.state !== "released") throw new Error("discard response did not confirm release");
  await page.getByText(/更新于.*本轮工作树已丢弃。/).waitFor();
  await page.getByText("工作树 · 已释放", { exact: true }).waitFor();
  await open.waitFor({ state: "hidden" });
  return "worktree discard passed";
JS
)
browser run-code "async page => { const [project, channel, task, evidence, previewPath] = $fixture;
$review
}" > "$evidence/worktree-discard-receipt.txt"
grep -Fxq '"worktree discard passed"' "$evidence/worktree-discard-receipt.txt"
browser console error > "$evidence/browser-console.log"
grep -Fq "Errors: 0" "$evidence/browser-console.log"
