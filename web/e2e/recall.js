async page => {
  const button = (root, name) => root.getByRole("button", { name, exact: true });
  const timeline = page.getByRole("region", { name: "消息时间线" });
  const area = page.getByRole("region", { name: "当前子区" });
  const create = async (title, owner) => {
    await button(page, "子区").click();
    const menu = page.getByRole("dialog", { name: "子区", exact: true });
    await button(menu, "创建").click();
    await menu.getByLabel("子区名称", { exact: true }).fill(title);
    await menu.getByRole("combobox", { name: "负责人" }).selectOption({ label: owner });
    await button(menu, "创建并开始").click();
    const current = area.locator(".subarea-current");
    await current.locator(".subarea-current-owner").filter({ hasText: owner }).waitFor();
    await current.filter({ hasText: /已完成$/ }).waitFor();
    if (await current.getAttribute("data-tip") !== "负责人 " + owner + " · 已完成") throw Error("子区负责人或状态不符");
  };
  await page.setViewportSize({ width: 1440, height: 900 });
  await button(page, "测试").click();
  await button(page, "群").click();
  await page.getByRole("textbox", { name: "消息", exact: true }).fill("明天去打球");
  await button(page, "发送").click();
  await timeline.getByText("明天再聊。").waitFor();
  await create("周末订单沿用旧表头", "小李");
  await timeline.getByText("已核对旧版表头。", { exact: true }).waitFor();
  const checkBackground = async () => {
    if (await timeline.getByText(/后台成员已完成检查|成员已交回工作报告|样本共有七列/).count()) throw Error("后台协作泄漏到前台");
  };
  await checkBackground();
  await page.screenshot({ path: "delegation.png" });
  const decision = timeline.getByRole("article").filter({ hasText: "周末订单沿用旧表头" }).first();
  await decision.hover();
  await button(decision, "消息操作").click();
  await page.getByRole("menuitem", { name: "收录项目经验" }).click();
  const collection = page.getByRole("dialog", { name: "收录项目经验" });
  await button(collection, "确认收录 1 条").click();
  await collection.getByText("已收录 1 条项目经验", { exact: true }).waitFor();
  await button(collection, "完成").click();
  await button(area, "返回主频道").click();
  await timeline.getByText(/已完成.*已核对旧版表头/).waitFor();
  await checkBackground();
  await create("回查上次决定、样本和执行详情", "小周");
  await timeline.getByText("周末订单沿用旧表头。样本共有七列。已检查历史导出记录", { exact: true }).waitFor();
  await page.screenshot({ path: "recall.png" });
  return "recall-e2e passed";
}
