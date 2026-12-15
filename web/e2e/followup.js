async page => {
  const button = (root, name) => root.getByRole("button", { name, exact: true });
  const timeline = page.getByRole("region", { name: "消息时间线" });
  const area = page.getByRole("region", { name: "当前子区" });
  const menu = page.getByRole("dialog", { name: "子区", exact: true });
  const create = async (title, owner, reference) => {
    await button(page, "子区").click();
    await button(menu, "创建").click();
    await menu.getByLabel("子区名称", { exact: true }).fill(title);
    await menu.getByRole("combobox", { name: "负责人" }).selectOption({ label: owner });
    if (reference) {
      await button(menu, "引用文件或任务").click();
      await button(page, "历史任务").click();
      await page.getByRole("searchbox", { name: "搜索历史任务" }).fill(reference);
      await page.getByRole("dialog", { name: "引用文件或任务" }).getByRole("button", { name: new RegExp(reference) }).click();
      await button(menu, "移除引用 任务 · " + reference).waitFor();
    }
    await button(menu, "创建并开始").click();
    await area.getByText(title, { exact: true }).waitFor();
    await area.getByText(owner + " · 已完成").waitFor();
  };
  const send = async text => {
    await page.getByRole("textbox", { name: "消息", exact: true }).fill(text);
    await button(page, "发送").click();
  };
  await page.setViewportSize({ width: 1440, height: 900 });
  await button(page, "测试").click();
  await button(page, "群").click();
  await create("导出字段", "小李");
  await timeline.getByText("已按本地时间导出。", { exact: true }).waitFor();
  await send("修改前的行为是什么");
  await timeline.getByText("之前使用本地时间。", { exact: true }).waitFor();
  await area.getByText("小李 · 已完成").waitFor();
  await send("继续修改导出字段，给日期列加上时区");
  await timeline.getByText("已为日期列标出时区。", { exact: true }).waitFor();
  await timeline.getByText("负责人已处理").waitFor();
  await page.reload();
  await area.getByText("小李 · 已完成").waitFor();
  await timeline.getByText("已按本地时间导出。", { exact: true }).waitFor();
  await timeline.getByText("已为日期列标出时区。", { exact: true }).waitFor();
  await page.screenshot({ path: "continued.png" });
  await button(area, "返回主频道").click();
  await create("月底统计", "小陈", "导出字段");
  await timeline.getByText("任务 · 导出字段", { exact: true }).waitFor();
  await timeline.getByText("已独立汇总订单。", { exact: true }).waitFor();
  await page.screenshot({ path: "independent.png" });
  await button(area, "返回主频道").click();
  await button(page, "成员").click();
  const panel = page.getByRole("complementary", { name: "频道详情" });
  await panel.getByRole("button", { name: /^成员操作 小李/ }).click();
  await page.getByRole("menuitem", { name: "将小李移出频道" }).click();
  await button(panel, "确认移出小李").click();
  await panel.getByText("已退出", { exact: true }).waitFor();
  await timeline.getByRole("button", { name: /导出字段.*已完成/ }).click();
  const blocked = "继续修改导出字段，增加金额列";
  await send(blocked);
  const message = timeline.getByRole("article").filter({ hasText: blocked });
  await message.getByText(/原负责人当前不可用/).waitFor();
  await page.reload();
  await message.getByText(/原负责人当前不可用/).waitFor();
  await page.screenshot({ path: "unavailable.png" });
  return "followup-e2e passed";
}
