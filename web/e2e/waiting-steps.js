async page => {
  page.setDefaultTimeout(12000);
  const button = (root, name) => root.getByRole("button", { name, exact: true });
  const timeline = page.getByRole("region", { name: "消息时间线" });
  const row = text => timeline.getByRole("article").filter({ has: page.getByText(text, { exact: true }) });
  const question = row("要导出所有列吗？");
  const reply = row("已读取数据，等待你的选择。");
  const reads = [];
  page.on("request", request => {
    if (new URL(request.url()).pathname.includes("/agent-runs/")) reads.push(request.method());
  });
  await page.setViewportSize({ width: 1380, height: 900 });
  await button(page, "项目").click();
  await button(page, "群").click();
  const check = async () => {
    const narrow = page.viewportSize().width < 704;
    if (narrow) await button(page, "展开侧栏").click();
    await page.getByRole("status", { name: "待我处理：2" }).waitFor();
    if (narrow) await button(page, "群").click();
    await button(page, "频道侧栏").getByText("可答 2", { exact: true }).waitFor();
    for (const target of [reply, question]) {
      const steps = target.getByLabel("回复步骤");
      await target.getByText("等待回答", { exact: true }).waitFor();
      const status = target === question ? target.locator(".decision-card") : steps;
      if (await target.getByText("等待回答", { exact: true }).count() !== 1 ||
          !await status.getByText("等待回答", { exact: true }).isVisible()) throw Error("待答状态重复或未贴近原题");
      if (await steps.getByText("读取样本", { exact: true }).isVisible()) throw Error("常规成功步骤默认展开");
      await steps.getByText("最近 1 项", { exact: true }).click();
      await steps.getByText("读取样本", { exact: true }).waitFor();
      await steps.getByText("最近 1 项", { exact: true }).click();
      await steps.getByText("读取样本", { exact: true }).waitFor({ state: "hidden" });
    }
    if (await timeline.getByLabel("回复步骤").count() !== 2) throw Error("同一轮步骤重复显示");
  };
  await check();
  await page.screenshot({ path: "waiting.png" });
  await page.reload();
  await page.setViewportSize({ width: 390, height: 844 });
  await check();
  if (reads.length) throw Error("待答步骤逐条请求了运行详情");
  await page.screenshot({ path: "waiting-mobile.png" });
  await question.getByRole("button", { name: /查看追踪.*1 个步骤/ }).click();
  const trace = page.getByRole("dialog", { name: "追踪" });
  await trace.getByText(/读取样本/).first().waitFor();
  await button(trace, "关闭追踪").click();
  await question.hover();
  await button(question, "回复").click();
  const input = page.getByRole("textbox", { name: "消息", exact: true });
  await input.fill("只导出第一列");
  await button(page, "发送答复").click();
  await timeline.getByText("收到答复，继续导出。", { exact: true }).waitFor();
  await question.getByText("等待回答", { exact: true }).waitFor({ state: "hidden" });
  await question.getByText("1 个步骤", { exact: true }).waitFor();
  if (await question.getByText("读取样本", { exact: true }).isVisible()) throw Error("已答轮的成功步骤没有收起");
  await reply.getByText(/等待回答/).waitFor();
  await page.screenshot({ path: "answered.png" });
  return "waiting-steps-e2e passed";
}
