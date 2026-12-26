async page => {
  page.setDefaultTimeout(15000);
  const button = (name, root = page) => root.getByRole("button", { name, exact: typeof name === "string" });
  const dialog = name => page.getByRole("dialog", { name, exact: true });
  const open = "切换 Agent 和模型";
  const wait = "等待本轮结束后切换";
  const pending = "等待切换";
  const panel = dialog(open);
  const picker = dialog("选择 Agent 和模型");
  const draft = "先留在本地，核对后再发送";
  const composer = page.getByRole("textbox", { name: "消息", exact: true });
  const capture = async (stage, width, action) => {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await action.scrollIntoViewIfNeeded();
    const issue = await action.evaluate(async node => {
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
      const rect = node.getBoundingClientRect();
      const hit = document.elementFromPoint(rect.left + rect.width / 2, rect.top + rect.height / 2);
      if (!node.contains(hit)) return "操作被遮挡";
      if (document.documentElement.scrollWidth > innerWidth) return "页面横向溢出";
      const modal = node.closest("dialog");
      if (modal && modal.scrollWidth > modal.clientWidth) return "切换弹窗横向溢出";
    });
    await page.screenshot({ path: stage + "-" + width + ".png", animations: "disabled" });
    if (issue) throw Error(stage + "，" + width + " 像素，" + issue);
  };
  const choose = async (agent, model, level) => {
    await button(open).click();
    await button(/^选择 Agent 和模型，当前/, panel).click();
    await button(agent, picker).click();
    await button(model, picker).click();
    if (level) await button(level, picker).click();
    await button("应用选择", picker).click();
  };
  const submit = async (label, expected) => {
    const [response] = await Promise.all([
      page.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname.endsWith("/executor-switch")),
      button(label, panel).click(),
    ]);
    if (!response.ok()) throw Error(label + " 返回 " + response.status() + " " + await response.text());
    const result = await response.json();
    if (result.status !== expected || !result.id || !result.turn_id) throw Error(label + " 回执不符");
    await panel.waitFor({ state: "hidden" });
    return result;
  };
  await page.setViewportSize({ width: 1440, height: 900 });
  await button("测试").click();
  await button("群").click();
  await button("子区").click();
  await button(/修订周报导出/, dialog("子区")).click();
  await composer.fill(draft);
  await button(open).press("Enter");
  await panel.waitFor();
  await page.keyboard.press("Escape");
  await panel.waitFor({ state: "hidden" });
  if (!await button(open).evaluate(node => document.activeElement === node)) throw Error("关闭切换弹窗后焦点未返回");
  await choose("星河", "draft");
  for (const width of [1440, 1200, 900, 390, 1440]) await capture("switch", width, button(wait, panel));
  const first = await submit(wait, "waiting");
  await capture("pending", 390, button(pending));
  await button(pending).click();
  const cancelled = await submit("取消等待", "cancelled");
  if (first.id !== cancelled.id) throw Error("撤销了错误的切换请求");
  await choose("星河", "review", "高");
  const deferred = await submit(wait, "waiting");
  if (deferred.turn_id !== first.turn_id || deferred.id === first.id) throw Error("撤销等待改变了当前运行");
  await page.getByText("日期列已写入，金额待补。", { exact: true }).first().waitFor();
  await button(open).click();
  await button(/选择 Agent 和模型，当前 .*review.*高/, panel).waitFor();
  await button(/^选择 Agent 和模型，当前/, panel).click();
  await button("晨光", picker).click();
  await button("draft", picker).click();
  await button("应用选择", picker).click();
  await capture("force", 390, button("立即切换", panel));
  const forced = await submit("立即切换", "stopping");
  if (forced.turn_id === first.turn_id || forced.target.provider_id !== "morning") throw Error("立即切换目标不符");
  const result = page.getByText("已保留日期和金额，补齐备注。", { exact: true }).first();
  await result.waitFor();
  await capture("completed", 1440, result);
  if (await composer.inputValue() !== draft) throw Error("切换执行者丢失子区草稿");
  return "executor-switch-e2e passed";
}
