async page => {
  page.setDefaultTimeout(10000);
  const button = (root, name) => root.getByRole("button", { name, exact: true });
  await page.setViewportSize({ width: 1440, height: 900 });
  await button(page, "测试").click();
  await button(page, "群").click();
  const main = page.locator(".message-subarea .subarea-open").first();
  await main.filter({ hasText: "进行中" }).waitFor();
  const other = await page.context().newPage();
  await other.goto(page.url());
  other.setDefaultTimeout(10000);
  await other.setViewportSize({ width: 1440, height: 900 });
  await other.locator(".message-subarea .subarea-open").first().click();
  const area = other.getByRole("region", { name: "当前子区" });
  await button(area, "详情").click();
  const detail = other.getByRole("region", { name: "任务详情" });
  const participants = detail.getByRole("group", { name: "参与成员" });
  const events = detail.getByRole("region", { name: "任务活动" });
  const delegate = async question => {
    await detail.getByRole("combobox", { name: "协作成员", exact: true }).selectOption({ label: "协作成员" });
    await detail.getByLabel("委派问题").fill(question);
    await button(detail, "委派工作").click();
    await events.getByText(question, { exact: true }).waitFor();
  };
  const check = async (status, name) => {
    await participants.getByRole("button", { name: new RegExp("协作成员.*" + status) }).waitFor();
    await main.filter({ hasText: "进行中" }).waitFor();
    await area.filter({ hasText: "进行中" }).waitFor();
    await detail.locator(".task-byline").filter({ hasText: "进行中" }).waitFor();
    const first = detail.getByRole("article").filter({ has: other.getByText("检查共享权限", { exact: true }) });
    await first.getByText("执行失败", { exact: true }).waitFor();
    if (await other.getByRole("region", { name: "消息时间线" }).getByText("运行失败", { exact: true }).count()) {
      throw Error("委派失败被误显示为聊天失败");
    }
    await other.screenshot({ path: name + ".png" });
  };
  try {
    await detail.getByRole("button", { name: "任务管理" }).click();
    await detail.getByText("任务内协作", { exact: true }).click();
    const start = button(detail, "发起委派");
    await start.waitFor();
    if (await detail.getByLabel("委派问题").count()) throw new Error("初次打开协作时问答草稿不为空");
    await start.click();
    await delegate("检查共享权限");
    await check("执行失败", "failure");
    await delegate("重新检查共享权限");
    await events.getByText("重新开始执行").waitFor();
    await check("已回报", "report");
    await events.getByRole("listitem").filter({ hasText: "你委派了" }).nth(1).waitFor();
    await events.getByText("查看报告").click();
    await events.getByText("重试后全部通过").waitFor();
    await other.screenshot({ path: "expanded.png" });
    return "delegate-journey-e2e passed";
  } catch (error) {
    await other.screenshot({ path: "failure-view.png" });
    throw Error(String(error) + await other.locator("body").innerText());
  } finally {
    await other.close();
  }
}
