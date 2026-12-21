async page => {
  page.setDefaultTimeout(9000);
  const button = (root, name) => root.getByRole("button", { name, exact: true });
  const select = async root => {
    await root.setViewportSize({ width: 1440, height: 900 });
    await button(root, "测试").click();
    await button(root, "群").click();
  };
  await select(page);
  const main = page.locator(".message-subarea .subarea-open").first();
  const input = page.getByRole("textbox", { name: "消息", exact: true });
  await input.fill("请开始修复导出列顺序，必须兼容旧版 CSV");
  await input.press("Enter");
  await main.filter({ hasText: "执行失败" }).waitFor();
  const other = await page.context().newPage();
  other.setDefaultTimeout(9000);
  await other.goto(page.url());
  await other.setViewportSize({ width: 1440, height: 900 });
  await other.locator(".message-subarea .subarea-open").first().click();
  const area = other.getByRole("region", { name: "当前子区" });
  await button(area, "详情").click();
  const detail = other.getByRole("region", { name: "任务详情" });
  const events = detail.getByRole("region", { name: "任务活动" });
  const checkLatest = async () => {
    await other.waitForFunction(() => {
      const event = document.querySelector(".task-timeline li:last-child");
      if (!event || event.dataset.kind !== "completed") return false;
      const panel = event.closest(".task-body").getBoundingClientRect();
      const row = event.getBoundingClientRect();
      return row.bottom <= panel.bottom + 1 && row.top >= panel.top;
    });
  };
  const check = async (owner, state, stage) => {
    await main.filter({ hasText: owner }).filter({ hasText: state }).waitFor();
    await area.filter({ hasText: owner }).filter({ hasText: state }).waitFor();
    await detail.locator(".task-byline").filter({ hasText: owner }).filter({ hasText: state }).waitFor();
    if (state === "已完成") await checkLatest();
    await other.screenshot({ path: stage + ".png" });
  };
  try {
    await check("小林", "执行失败", "failed");
    await detail.getByRole("button", { name: "任务管理" }).click();
    await detail.getByText("执行记录与工作树", { exact: true }).click();
    await button(detail, "重试执行").click();
    await events.getByText("重新开始执行").waitFor();
    await check("小林", "等待你", "waiting");
    const question = detail.locator(".decision-card").filter({ hasText: "需要保留哪一列？" });
    await button(question, "在此作答").click();
    const answer = detail.getByRole("textbox", { name: "答复", exact: true });
    await answer.waitFor();
    if (await button(other, "提交答复").count() !== 1) throw Error("同一问题重复提交");
    if (await other.getByText("执行状态：正在启动。").count() ||
      !(await answer.evaluate(node => node.getBoundingClientRect().top < node.closest(".task-body").getBoundingClientRect().bottom))) {
      throw Error("重试后的问题被旧状态或执行记录挡住");
    }
    await answer.fill("保留订单号");
    await button(detail, "提交答复").click();
    await check("小林", "进行中", "answered");
    await events.getByText("保留订单号", { exact: true }).waitFor();
    const composer = other.getByRole("group", { name: "子区讨论" });
    const text = composer.getByRole("textbox");
    await text.fill("@小王");
    await composer.getByRole("group", { name: "选择要提及的成员" }).getByText("选择收件人", { exact: true }).waitFor();
    await composer.locator("#mention-choices").getByRole("button", { name: /小王/ }).click();
    await text.fill("@小王 请接手修改导出列顺序");
    await button(composer, "发送").click();
    await check("小林", "等待你", "handover");
    const confirm = detail.getByRole("radio", { name: /确认接手.*小王/ });
    await confirm.waitFor();
    if (await confirm.isChecked() || await button(other, "提交答复").count() !== 1) throw Error("未确认便转交或出现重复交接入口");
    await confirm.check();
    await button(detail, "提交答复").click();
    await check("小王", "已完成", "done");
    await events.locator(".owner-transfer").filter({ hasText: /小林.*小王/ }).waitFor();
    await text.fill("继续修改导出列顺序，补上日期列");
    await button(composer, "发送").click();
    await events.getByText("要求继续工作").waitFor();
    await events.getByText("任务已完成", { exact: true }).nth(1).waitFor();
    await check("小王", "已完成", "continued");
    await events.locator('li[data-kind="delivery"]').last().getByRole("button", { name: "查看报告" }).click();
    await events.getByText("已补上日期列。", { exact: true }).waitFor();
    await other.reload();
    await button(area, "详情").click();
    await events.getByText("任务已完成", { exact: true }).nth(1).waitFor();
    await check("小王", "已完成", "reload");
    const chat = other.getByRole("region", { name: "消息时间线" });
    await chat.getByText("已补上日期列。", { exact: true }).waitFor();
    await events.getByText("执行失败", { exact: true }).waitFor();
    if (await chat.getByText("运行失败", { exact: true }).count()) throw Error("续做完成后旧失败被当作最新结果");
    await page.screenshot({ path: "main.png" });
    return "task-journey-e2e passed";
  } catch (error) {
    await page.screenshot({ path: "main-error.png" });
    await other.screenshot({ path: "area-error.png" });
    throw Error(String(error) + " / " + await other.locator("body").innerText());
  } finally {
    await other.close();
  }
}
