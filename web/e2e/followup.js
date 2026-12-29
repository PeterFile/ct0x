async page => {
  const button = (root, name) => root.getByRole("button", { name, exact: true });
  const timeline = page.getByRole("region", { name: "消息时间线" });
  const area = page.getByRole("region", { name: "当前子区" });
  const menu = page.getByRole("dialog", { name: "子区", exact: true });
  const completed = async owner => {
    await area.getByRole("img", { name: "已完成", description: "负责人 " + owner, exact: true }).waitFor();
  };
  const create = async (title, owner, reference) => {
    await button(page, "子区").click();
    await button(menu, "创建").click();
    await menu.getByLabel("子区名称", { exact: true }).fill(title);
    await menu.getByRole("combobox", { name: "负责人" }).selectOption({ label: owner });
    if (reference) {
      await button(menu, "引用文件或任务").click();
      await page.getByRole("tab", { name: "历史任务" }).click();
      await page.getByRole("searchbox", { name: "搜索历史任务" }).fill(reference);
      await page.getByRole("dialog", { name: "引用文件或任务" }).getByRole("button", { name: new RegExp(reference) }).click();
      await button(menu, "移除引用 任务 " + reference).waitFor();
    }
    await button(menu, "创建并开始").click();
    await area.getByText(title, { exact: true }).waitFor();
    await completed(owner);
  };
  const send = async text => {
    await page.getByRole("textbox", { name: "消息", exact: true }).fill(text);
    await button(page, "发送").click();
  };
  await page.setViewportSize({ width: 1440, height: 900 });
  await button(page, "项目").click();
  await button(page, "群").click();
  await create("导出字段", "小李");
  await timeline.getByText("已按本地时间导出。", { exact: true }).waitFor();
  await send("修改前的行为是什么");
  await timeline.getByText("之前使用本地时间。", { exact: true }).waitFor();
  await completed("小李");
  await send("继续修改导出字段，给日期列加上时区");
  await timeline.getByText("已为日期列标出时区。", { exact: true }).waitFor();
  await timeline.getByText("负责人已处理").waitFor();
  await page.reload();
  await completed("小李");
  await timeline.getByText("已按本地时间导出。", { exact: true }).waitFor();
  await timeline.getByText("已为日期列标出时区。", { exact: true }).waitFor();
  await page.screenshot({ path: "continued.png" });
  await button(area, "详情").click();
  const detail = page.getByRole("region", { name: "任务详情" });
  const events = detail.getByRole("region", { name: "任务活动" });
  const last = events.getByText("任务已完成", { exact: true }).nth(1);
  await last.waitFor();
  const visible = () => last.evaluate(node => {
    const panel = node.closest(".task-body").getBoundingClientRect();
    const row = node.getBoundingClientRect();
    return row.top >= panel.top && row.bottom <= panel.bottom;
  });
  await page.getByRole("group", { name: "子区讨论" }).getByRole("textbox").waitFor();
  await page.screenshot({ path: "opened.png" });
  if (!await visible()) throw Error("再次进入详情没有看到最近交付");
  if (await button(detail, "最新活动").count()) throw Error("已在末尾仍提示跳转");
  await page.setViewportSize({ width: 1440, height: 540 });
  await events.locator("li").first().scrollIntoViewIfNeeded();
  await button(detail, "最新活动").click();
  if (!await visible()) throw Error("最新活动未定位到最后一次完成");
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.screenshot({ path: "continued-detail.png" });
  await button(page, "关闭详情").click();
  await button(area, "返回主频道").click();
  await create("月底统计", "小陈", "导出字段");
  await timeline.getByText("任务 导出字段", { exact: true }).waitFor();
  await timeline.getByText("已独立汇总订单。", { exact: true }).waitFor();
  await page.screenshot({ path: "independent.png" });
  await button(area, "返回主频道").click();
  await page.getByRole("button", { name: /^频道成员/ }).click();
  const panel = page.getByRole("dialog", { name: "频道成员", exact: true });
  await panel.getByRole("button", { name: /^成员头像 小李/ }).click({ button: "right" });
  await page.getByRole("menuitem", { name: "将小李移出频道" }).click();
  if (!await button(panel, "取消").evaluate(node => node === document.activeElement)) throw Error("移出成员默认焦点不安全");
  await panel.getByText(/小李负责的未完任务可能进入待交接，待执行的委派可能停止/).waitFor();
  await button(panel, "确认移出小李").click();
  await panel.getByRole("heading", { name: "已退出 1" }).waitFor();
  const former = panel.getByRole("article", { name: "小李 已退出" });
  await former.waitFor();
  if (!await former.getByRole("button", { name: /^成员头像 小李/ }).isDisabled() ||
      await former.getByRole("button", { name: /成员操作|设置/ }).count()) throw Error("已退出成员仍可操作");
  await button(panel, "关闭成员列表").click();
  await timeline.getByRole("button", { name: /导出字段.*已完成/ }).click();
  const blocked = "继续修改导出字段，增加金额列";
  await send(blocked);
  const message = timeline.getByRole("article").filter({ hasText: blocked });
  const unavailable = message.getByText("原负责人不可用。请检查成员和 Agent，或明确指定接手人。", { exact: true });
  await unavailable.waitFor();
  await button(message, "重新安排").waitFor();
  await page.reload();
  await unavailable.waitFor();
  await button(message, "重新安排").waitFor();
  await page.screenshot({ path: "unavailable.png" });
  return "followup-e2e passed";
}
