set -euo pipefail

address=$1
project=$2
channel=$3
task=$4
evidence=$5
state=$6
conflict_path=${7:-}
conflict_text=${8:-}
session="workspace-worktree-three-way-$$"

browser() {
  if [[ -n "${AW_PLAYWRIGHT_CLI:-}" ]]; then
    "$AW_PLAYWRIGHT_CLI" --session="$session" "$@"
  else
    npx --yes --package @playwright/cli playwright-cli --session="$session" "$@"
  fi
}

mkdir -p "$evidence"
cd "$evidence"
evidence=$PWD
args=$(node -e 'process.stdout.write(JSON.stringify(process.argv.slice(1)))' "$project" "$channel" "$task" "$evidence" "$state" "$conflict_path" "$conflict_text")
trap 'browser close >/dev/null 2>&1 || true' EXIT
browser open "$address" --browser="${AW_WORKTREE_BROWSER:-chrome}"
browser resize 1440 900
browser run-code "async page => { const [project, channel, task, evidence, state, conflictPath, conflictText] = $args;"'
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
  await page.getByRole("button", { name: "查看本轮变更", exact: true }).click();
  const review = page.getByRole("dialog", { name: "审阅工作树变更", exact: true });
  const patch = review.getByRole("link", { name: "导出 .patch", exact: true });
  await patch.waitFor();
  const reviewed = new URL(await patch.getAttribute("href"), page.url()).searchParams.get("revision");
  await review.getByRole("button", { name: "选择合回方式", exact: true }).click();
  const mode = review.getByLabel("合入方式");
  if (await mode.inputValue() !== "new_branch") throw new Error("new branch was not recommended");
  const planRead = page.waitForResponse(response =>
    new URL(response.url()).pathname.endsWith("/worktree/three-way") && response.request().method() === "GET");
  await mode.selectOption("three_way");
  const planResponse = await planRead;
  if (new URL(planResponse.url()).searchParams.get("revision") !== reviewed) throw new Error("preview did not use reviewed revision");
  const plan = await planResponse.json();
  if (!planResponse.ok() || plan.state !== state || !plan.version) throw new Error("unexpected three-way plan");
  if (plan.message) await review.getByText(plan.message, { exact: true }).waitFor();
  const confirm = review.getByRole("button", { name: "确认合回", exact: true });
  if (conflictPath) {
    const file = review.getByRole("navigation", { name: "冲突文件", exact: true });
    await file.getByText(conflictPath, { exact: true }).click();
    const conflict = review.getByRole("region", { name: "冲突差异", exact: true });
    if (plan.paths.some(file => file.path === conflictPath && file.type === "content")) {
      await conflict.getByText(/<<<<<<< /).first().waitFor();
    }
    if (conflictText) await conflict.getByText(conflictText, { exact: true }).waitFor();
  }
  await page.screenshot({ path: evidence + "/three-way.png" });
  await page.setViewportSize({ width: 390, height: 844 });
  const bounds = await review.boundingBox();
  const button = await confirm.boundingBox();
  if (!bounds || !button || bounds.x < 0 || bounds.x + bounds.width > 390 || bounds.y < 0 || bounds.y + bounds.height > 844 || button.y + button.height > bounds.y + bounds.height) {
    throw new Error("three-way preview extends outside the mobile viewport");
  }
  await page.screenshot({ path: evidence + "/three-way-mobile.png" });
  if (state !== "ready") {
    if (!await confirm.isDisabled()) throw new Error("blocked plan allowed apply");
    await review.getByRole("button", { name: "补丁", exact: true }).click();
    await patch.waitFor();
    if (new URL(await patch.getAttribute("href"), page.url()).searchParams.get("revision") !== reviewed) throw Error("patch version changed");
    await page.keyboard.press("Escape");
    await mode.selectOption("new_branch");
    await review.getByLabel("新分支名称").waitFor();
    return "three-way preview passed";
  }
  for (const field of [review.getByLabel("提交作者"), review.getByLabel("作者邮箱"), review.getByLabel("提交说明"), confirm]) {
    if (!await field.evaluate(el => {
      const rect = el.getBoundingClientRect();
      const hit = document.elementFromPoint(rect.x + rect.width / 2, rect.y + rect.height / 2);
      return rect.left >= 0 && rect.right <= innerWidth && rect.top >= 0 && rect.bottom <= innerHeight && el.contains(hit);
    })) throw new Error("mobile controls are covered");
  }
  const message = "三方合并确认提交";
  await review.getByLabel("提交说明").fill(message);
  const applying = request => new URL(request.url()).pathname.endsWith("/apply-worktree") && request.method() === "POST";
  let posted = false;
  page.on("request", request => { if (applying(request)) posted = true; });
  const apply = page.waitForResponse(response => applying(response.request()));
  await confirm.click();
  const committed = await apply.catch(async error => {
    await page.screenshot({ path: evidence + "/three-way-submit-error.png" });
    throw new Error("three-way POST sent=" + posted + " " + error.message);
  });
  const sent = committed.request().postDataJSON();
  if (sent.mode !== "three_way" || sent.merge_version !== plan.version || sent.revision !== reviewed || sent.message !== message) {
    throw new Error("apply is not bound to the preview and edited message");
  }
  const receipt = await committed.json();
  if (!committed.ok() || !receipt.applied) throw new Error("expected applied receipt");
  await review.getByText("已合回 " + receipt.branch.replace(/^refs\/heads\//, "") + "。", { exact: true }).waitFor();
  return "three-way apply passed";
}' > "$evidence/three-way-receipt.txt"
grep -Eq '^"three-way (preview|apply) passed"$' "$evidence/three-way-receipt.txt"
browser console error > "$evidence/browser-console.log"
grep -Fq 'Errors: 0' "$evidence/browser-console.log"
