async page => {
  page.setDefaultTimeout(9000);
  const button = (root, name) => root.getByRole("button", { name, exact: true });
  const select = async root => {
    await root.setViewportSize({ width: 1440, height: 900 });
    await button(root, "项目").click();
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
  const checkLatest = async root => {
    await root.waitForFunction(() => {
      const event = document.querySelector(".task-timeline li:last-child");
      if (!event || event.dataset.kind !== "completed") return false;
      const panel = event.closest(".task-body").getBoundingClientRect();
      const row = event.getBoundingClientRect();
      return row.bottom <= panel.bottom + 1 && row.top >= panel.top;
    });
  };
  const check = async (owner, state, stage) => {
    await main.filter({ hasText: owner }).filter({ hasText: state }).waitFor();
    await area.getByRole("img", { name: state, description: "负责人 " + owner, exact: true }).waitFor();
    await detail.locator(".task-byline").filter({ hasText: state }).waitFor();
    if (state === "已完成") await checkLatest(other);
    await other.screenshot({ path: stage + ".png" });
  };
  try {
    await check("小林", "执行失败", "failed");
    await button(detail, "任务依赖图").click();
    const graph = other.getByRole("dialog", { name: "任务依赖图", exact: true });
    const [retry] = await Promise.all([
      other.waitForResponse(response => response.request().method() === "POST" && new URL(response.url()).pathname.endsWith("/restore")),
      button(graph, "重试任务").click(),
    ]);
    if (!retry.ok()) throw Error("重试任务失败 " + retry.status());
    await button(graph, "关闭任务依赖图").click();
    await graph.waitFor({ state: "hidden" });
    await events.getByText("重新开始执行").waitFor();
    await check("小林", "等待你", "waiting");
    const question = detail.locator(".decision-card").filter({ hasText: "需要保留哪一列？" });
    await button(question, "在此作答").click();
    const answer = detail.getByRole("textbox", { name: "答复", exact: true });
    await answer.waitFor();
    if (await button(other, "确认答复").count() !== 1) throw Error("同一问题重复提交");
    if (await other.getByText("执行状态：正在启动。").count() ||
      !(await answer.evaluate(node => node.getBoundingClientRect().top < node.closest(".task-body").getBoundingClientRect().bottom))) {
      throw Error("重试后的问题被旧状态或执行记录挡住");
    }
    await answer.fill("保留订单号");
    await button(detail, "确认答复").click();
    await check("小林", "进行中", "answered");
    await events.getByText("保留订单号", { exact: true }).waitFor();
    const composer = other.getByRole("form", { name: "发到 修复导出列顺序", exact: true });
    const text = composer.getByRole("textbox");
    await text.fill("@小王");
    await composer.getByRole("group", { name: "选择要提及的成员" }).getByText("本频道 Bot", { exact: true }).waitFor();
    await composer.getByRole("group", { name: "选择要提及的成员" }).getByRole("button", { name: /小王/ }).click();
    await text.fill("@小王 请接手修改导出列顺序");
    await button(composer, "发送").click();
    await check("小林", "等待你", "handover");
    const confirm = detail.getByRole("radio", { name: /确认接手.*小王/ });
    await confirm.waitFor();
    if (await confirm.isChecked() || await button(other, "确认答复").count() !== 1) throw Error("未确认便转交或出现重复交接入口");
    await confirm.check();
    await button(detail, "确认答复").click();
    await check("小王", "已完成", "done");
    await events.locator(".owner-transfer").filter({ hasText: /小林.*小王/ }).waitFor();
    await button(page, "频道侧栏").click();
    await button(page, "修复导出列顺序 已完成").click();
    const reading = page.getByRole("region", { name: "任务详情", exact: true });
    const body = reading.locator(".task-body");
    await checkLatest(page);
    await body.evaluate(node => { node.scrollTop = 75; });
    const latest = button(reading, "最新活动");
    await latest.waitFor();
    await text.fill("继续修改导出列顺序，补上日期列");
    await button(composer, "发送").click();
    await events.locator('li[data-kind="task_reopened"]').filter({ hasText: "继续工作" }).filter({ hasText: "要求继续推进任务。" }).waitFor();
    await events.locator('li[data-kind="input"]').filter({ hasText: "继续修改导出列顺序，补上日期列" }).waitFor();
    await events.getByText("任务已完成", { exact: true }).nth(1).waitFor();
    await check("小王", "已完成", "continued");
    await reading.getByText("任务已完成", { exact: true }).nth(1).waitFor();
    if (Math.abs(await body.evaluate(node => node.scrollTop) - 75) > 1 || !await latest.isVisible()) {
      throw Error("任务续做后丢失手动阅读位置或最新活动入口");
    }
    await page.screenshot({ path: "reading.png" });
    await latest.click();
    await checkLatest(page);
    await events.locator('li[data-kind="delivery"]').last().getByRole("button", { name: "查看报告" }).click();
    await events.getByText("已补上日期列。", { exact: true }).waitFor();
    await other.reload();
    await button(area, "详情").click();
    await events.getByText("任务已完成", { exact: true }).nth(1).waitFor();
    await check("小王", "已完成", "reload");
    const chat = other.getByRole("region", { name: "消息时间线" });
    await chat.getByText("已补上日期列。", { exact: true }).waitFor();
    await events.getByText("执行失败", { exact: true }).waitFor();
    if (await chat.getByText(/^(运行失败|执行失败)$/).count()) throw Error("续做完成后旧失败被当作最新结果");
    await button(detail, "更多任务操作").click();
    await other.getByRole("menuitem", { name: "示教为技能", exact: true }).waitFor();
    await other.getByRole("menuitem", { name: "任务产物", exact: true }).click();
    const artifacts = other.getByRole("dialog", { name: "项目产物", exact: true });
    await button(artifacts, "关闭产物").click();
    await artifacts.waitFor({ state: "hidden" });
    await button(area, "详情").click();
    await detail.getByRole("heading", { name: "修复导出列顺序", exact: true }).waitFor();
    await button(detail, "更多任务操作").click();
    await other.getByRole("menuitem", { name: "示教为技能", exact: true }).click();
    const lesson = other.getByRole("dialog", { name: "示教为技能", exact: true });
    await lesson.getByRole("textbox", { name: "操作步骤", exact: true }).waitFor();
    for (const width of [1440, 390]) {
      await other.setViewportSize({ width, height: width === 390 ? 844 : 900 });
      const fits = await lesson.evaluate(async node => {
        await Promise.allSettled(node.getAnimations().map(item => item.finished));
        const wrap = node.querySelector(".teach-lesson");
        return node.getBoundingClientRect().width === Math.min(540, innerWidth - 32) && node.scrollWidth <= node.clientWidth
          && getComputedStyle(wrap).display === "grid" && getComputedStyle(wrap.querySelector("form")).display === "grid";
      });
      if (!fits) throw Error("示教步骤显示不完整");
      await other.screenshot({ path: "journey-teach-" + width + ".png" });
    }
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
