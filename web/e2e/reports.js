async page => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const button = name => page.getByRole("button", { name, exact: true });
  await button("项目").click();
  await button("群").click();
  await button("频道侧栏").click();
  const list = page.getByRole("region", { name: "任务列表", exact: true });
  const row = list.getByRole("button", { name: /核查固定版本/ });
  const ring = row.locator(".status-mark[data-state=running] circle");
  const spinning = () => ring.evaluate(node => node.getAnimations().some(animation => animation.playState === "running"));
  await page.emulateMedia({ reducedMotion: "no-preference" });
  if (!await spinning()) throw Error("任务运行状态没有旋转");
  await page.emulateMedia({ reducedMotion: "reduce" });
  if (await spinning()) throw Error("启用减少动态效果后状态环仍在旋转");
  await page.emulateMedia({ reducedMotion: "no-preference" });
  await page.screenshot({ path: "task-list.png" });
  const readDetail = page.waitForResponse(response => /[/]tasks[/][^/]+$/.test(new URL(response.url()).pathname) && response.ok());
  await row.click();
  const currentTask = await readDetail;
  const task = await currentTask.json();
  const returned = task.activity.find(item => item.kind === "delivered");
  if (!returned?.run || returned.message) throw Error("报告缺少执行记录或错误地暴露了后台通知");
  const detail = page.getByRole("region", { name: "任务详情", exact: true });
  const events = detail.getByRole("region", { name: "任务活动" });
  await events.getByRole("button", { name: "查看报告" }).click();
  await events.getByText("周末样本已核对", { exact: true }).waitFor();
  const reportEvent = events.locator('li[data-kind="delivered"]').filter({ hasText: "周末样本已核对" });
  const time = reportEvent.locator("time");
  if (await time.count() !== 1 || await time.getAttribute("datetime") !== returned.at) throw Error("报告时间与执行回执不符");
  const stamp = reportEvent.getByRole("button", { name: /^发生于 / });
  await stamp.press("Enter");
  await page.getByRole("tooltip").filter({ hasText: /\d{4}\/\d{2}\/\d{2} \d{2}:\d{2}:\d{2}/ }).waitFor();
  await page.keyboard.press("Escape");
  if (await reportEvent.getByText(/报告正文/).count()) throw Error("报告上重复展示了时间标题");
  await events.getByRole("button", { name: "收起", exact: true }).click();
  if (/\d{2}:\d{2}:\d{2}/.test(await time.innerText())) throw Error("收起时没有还原短时间");
  const participants = detail.getByRole("group", { name: "参与成员" });
  await participants.getByRole("button", { name: /^查看参与成员/ }).click();
  const roster = page.getByRole("dialog", { name: "参与成员" });
  await roster.getByRole("button", { name: /协作成员.*已回报/ }).waitFor();
  await button("关闭参与成员列表").click();
  const composer = page.getByRole("group", { name: "子区讨论" });
  await composer.getByRole("textbox").waitFor();
  const top = async locator => (await locator.boundingBox()).y;
  const headY = await top(participants);
  const footY = await top(composer);
  await page.screenshot({ path: "timeline.png" });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.screenshot({ path: "mobile.png" });
  await page.setViewportSize({ width: 1440, height: 900 });
  await reportEvent.getByRole("button", { name: "查看报告", exact: true }).click();
  if (Math.abs(await top(participants) - headY) > 1 || Math.abs(await top(composer) - footY) > 1) {
    throw Error("展开协作记录时概览或输入框离开原位");
  }
  if (await detail.getByText(/报告 ID|登记人轮次|查看报告标识/).count()) throw Error("展开报告泄漏内部标识");
  await page.screenshot({ path: "report-source.png" });
  const readRun = page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/me/agent-runs/" + returned.run) && response.ok());
  await reportEvent.getByRole("button", { name: "查看记录", exact: true }).click();
  const result = page.getByRole("dialog", { name: "工作结果" });
  await result.getByRole("heading", { name: "协作成员", exact: true }).waitFor();
  const run = await (await readRun).json();
  if (run.task_id !== task.id || run.member_id !== returned.actor) throw Error("报告定位到了其他任务或成员");
  if ((await result.innerText()).includes(returned.run)) throw Error("工作结果出现内部执行编号");
  await page.keyboard.press("Escape");
  await result.waitFor({ state: "detached" });
  await reportEvent.getByText("周末样本已核对", { exact: true }).waitFor();
  const handback = await page.evaluate(async path => {
    const response = await fetch(path + "/handbacks", {
      method: "POST", headers: { "Content-Type": "application/json", "Idempotency-Key": crypto.randomUUID() },
      body: JSON.stringify({ report: "两组样本已核对" }),
    });
    if (response.status !== 201) throw Error("回交失败 " + response.status);
    return response.json();
  }, new URL(currentTask.url()).pathname);
  if (handback.task_id !== task.id || handback.kind !== "handback" || handback.artifacts?.length ||
      handback.report !== "两组样本已核对") throw Error("回交未按任务保存或包含额外文件");
  await events.getByText(handback.report, { exact: true }).waitFor();
  await page.screenshot({ path: "report-handback.png" });
  return "reports-e2e passed";
}
