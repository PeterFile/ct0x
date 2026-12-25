async page => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const button = name => page.getByRole("button", { name, exact: true });
  const field = name => page.getByLabel(name, { exact: true });
  async function choose(label, name) {
    const select = page.getByRole("combobox", { name: label, exact: true });
    const option = select.getByRole("option", { name });
    try {
      await option.waitFor({ state: "attached", timeout: 10000 });
      await select.selectOption(await option.getAttribute("value"));
    } catch (error) {
      await page.screenshot({ path: "experience-error.png" });
      throw error;
    }
  }
  await button("测试").click();
  await button("群").click();
  await button("频道侧栏").click();
  await button("项目经验").click();
  const search = page.getByRole("searchbox", { name: "问题、组件或版本" });
  await search.fill("  不存在的版本-000  ");
  await search.press("Enter");
  await page.getByText("本页没有匹配的项目经验。", { exact: true }).waitFor();
  await search.fill("");
  await button("搜索项目经验").click();
  await page.getByText("本页暂无可见的项目经验。", { exact: true }).waitFor();
  await button("新建经验").click();
  let saves = 0;
  page.on("request", req => {
    if (req.method() === "POST" && new URL(req.url()).pathname.endsWith("/project-experiences")) saves++;
  });
  await field("问题").fill("  旧版导出顺序  ");
  await field("确认的结论").fill("按原列顺序导出");
  await field("适用组件").fill("CSV");
  await field("适用版本").fill("v1");
  await button("添加适用或失效条件").press("Enter");
  await field("适用或失效条件").fill("  限旧版 CSV\n保留  原行号  ");
  await choose("原始消息", /主频道讨论新版导出/);
  await choose("消息位置", /核查固定版本/);
  await choose("原始消息", /CSV-725 导出旧格式/);
  await button("添加确认消息（选填）").press("Enter");
  const confirmation = page.getByRole("combobox", { name: "确认消息", exact: true });
  if (!await confirmation.evaluate(el => el === document.activeElement)) throw Error("未聚焦确认消息");
  await choose("确认消息", /适用旧导出器/);
  await page.screenshot({ path: "experience-sources.png" });
  const links = page.locator("summary").filter({ hasText: "关联任务与报告" });
  await links.press("Enter");
  await choose("来源任务", /核查固定版本/);
  await choose("任务报告", /导出保留初版列顺序/);
  await links.press("Enter");
  await links.filter({ hasText: /核查固定版本.*导出保留初版列顺序/ }).waitFor();
  const values = async () => field("问题").evaluate(el => Object.fromEntries(new FormData(el.form)));
  const draft = await values();
  await button("返回经验列表").click();
  await button("继续编辑经验").press("Enter");
  await links.filter({ hasText: /核查固定版本.*导出保留初版列顺序/ }).waitFor();
  if (JSON.stringify(await values()) !== JSON.stringify(draft) || saves !== 0) throw Error("返回后经验或消息依据改变");
  const receipt = page.waitForResponse(response => response.request().method() === "POST" &&
    new URL(response.url()).pathname.endsWith("/project-experiences"));
  await button("保存项目经验").click();
  const response = await receipt;
  const actual = await response.json();
  if (!response.ok() || !actual.id || actual.problem !== "旧版导出顺序" || actual.conditions !== "限旧版 CSV\n保留  原行号" ||
    ["original_message_id", "confirmation_message_id", "task_id", "report_id"].some(key => !draft[key] || actual[key] !== draft[key]) ||
    saves !== 1) throw Error("保存回执与原经验、消息或任务不符");
  await button("查看原始消息").waitFor();
  await page.locator(".experience-conditions dd").filter({ hasText: "保留  原行号" }).waitFor();
  await button("返回经验列表").click();
  await search.fill("  v1  ");
  await search.press("Enter");
  const saved = page.getByRole("button", { name: /旧版导出顺序.*v1/ });
  await saved.click();
  await button("返回经验列表").click();
  if (await search.inputValue() !== "v1" || !await saved.evaluate(el => el === document.activeElement)) throw Error("经验原行或检索词丢失");
  await saved.press("Enter");
  await page.getByText("查看来源报告", { exact: true }).click();
  await page.getByText("导出保留初版列顺序", { exact: true }).waitFor();
  const detail = page.getByRole("region", { name: "经验详情" });
  const facts = detail.getByText("收录时间与技术标识", { exact: true });
  await facts.press("Enter");
  await detail.getByText("收录时间", { exact: true }).waitFor();
  await detail.getByText("来源报告", { exact: true }).waitFor();
  await facts.press("Enter");
  if (!await detail.getByText("导出保留初版列顺序", { exact: true }).isVisible()) throw Error("关闭技术标识后丢失报告");
  const source = detail.getByText("查看来源报告", { exact: true });
  const again = page.waitForResponse(response => response.ok() && /\/tasks\/[^/]+\/reports\/[^/]+$/.test(new URL(response.url()).pathname));
  await source.press("Enter");
  await source.press("Enter");
  await again;
  await detail.getByText("导出保留初版列顺序", { exact: true }).waitFor();
  await page.screenshot({ path: "experience.png" });
  const share = detail.getByText("发送经验给成员", { exact: true });
  await share.click();
  await detail.getByText("#群", { exact: true }).waitFor();
  await choose("接收成员", /协调员/);
  const recipient = await field("接收成员").inputValue();
  const sharing = page.waitForResponse(response => response.request().method() === "POST" && response.url().endsWith("/share"));
  await button("发送此经验").click();
  const queued = await sharing;
  const body = queued.request().postDataJSON();
  const result = await queued.json();
  const delivery = result.deliveries?.[0];
  if (!queued.ok() || !recipient || body.recipient_member_id !== recipient || body.channel_id !== result.message.channel_id ||
      result.deliveries?.length !== 1 || delivery.recipient_member_id !== recipient || delivery.state !== "queued" ||
      delivery.message_id !== result.message.id || delivery.channel_id !== result.message.channel_id) throw Error("未匹配本次经验通知和投递");
  const status = page.getByRole("status").filter({ hasText: "所选经验已排队投递。" });
  await status.waitFor();
  if (!(await status.innerText()).includes("协调员")) throw Error("分享回执丢失原成员");
  await detail.getByRole("button", { name: "查看投递给协调员的通知" }).waitFor();
  await page.screenshot({ path: "experience-sent.png" });
  await detail.getByRole("button", { name: "查看投递给协调员的通知" }).click();
  await page.locator(`article[data-message="${result.message.id}"][data-located="true"]`).waitFor();
  const notification = page.locator(`article[data-message="${result.message.id}"]`);
  await notification.getByText("项目经验「旧版导出顺序」已排队发给协调员", { exact: true }).waitFor();
  const inspect = notification.getByRole("button", { name: "查看经验" });
  await inspect.press("Enter");
  await detail.getByText("按原列顺序导出", { exact: true }).waitFor();
  await button("关闭详情").click();
  await page.screenshot({ path: "experience-return.png" });
  if (!await inspect.evaluate(el => el === document.activeElement)) throw Error("未返回刚查看的投递通知");
  await notification.getByText("查看原请求", { exact: true }).press("Enter");
  await notification.getByText(result.message.content, { exact: true }).waitFor();
  await page.screenshot({ path: "experience-notice.png" });
  await inspect.press("Enter");
  await page.getByText("停用经验", { exact: true }).click();
  await choose("消息位置", /核查固定版本/);
  const attempts = [];
  page.on("request", request => {
    if (request.method() === "POST" && new URL(request.url()).pathname.endsWith("/retire")) {
      attempts.push(request.postDataJSON());
    }
  });
  await choose("停用决定消息", /确认适用旧导出器/);
  await field("替代版本（选填）").fill("v2");
  await detail.getByText("将停用「旧版导出顺序」（v1）。来源与原结论仍可查看。", { exact: true }).waitFor();
  await detail.getByText("停用决定须晚于确认消息。", { exact: true }).waitFor();
  const rejected = page.waitForResponse(response => response.request().method() === "POST" &&
    new URL(response.url()).pathname.endsWith("/retire"));
  await button("确认停用经验").click();
  const refusal = await rejected;
  if (refusal.status() !== 412) throw Error("同一确认消息不能同时作为停用决定");
  await detail.getByText("未停用。请核对决定消息是否晚于确认消息。", { exact: true }).waitFor();
  if (attempts.length !== 1 || await field("替代版本（选填）").inputValue() !== "v2" ||
      await detail.getByRole("heading", { name: /已停用/ }).count()) throw Error("停用失败后的原记录或输入不正确");
  await page.screenshot({ path: "retirement-rejected.png" });
  await choose("停用决定消息", /决定停用旧格式/);
  await button("确认停用经验").click();
  await button("查看停用消息").waitFor();
  if (attempts.length !== 2 || attempts[0].retirement_message_id === attempts[1].retirement_message_id ||
      attempts.some(input => input.replacement_version !== "v2" || Object.keys(input).length !== 2)) throw Error("停用请求重复或决定未更新");
  await page.getByText("v2", { exact: true }).waitFor();
  await detail.getByRole("heading", { name: /旧版导出顺序.*已停用/ }).waitFor();
  if (await detail.getByText("停用经验", { exact: true }).count() ||
      !await detail.getByText("发送经验给成员", { exact: true }).isVisible()) throw Error("停用后操作入口错误");
  const action = page.getByRole("region", { name: "消息时间线" }).locator('article[data-located="true"]');
  for (const [label, text] of [["查看停用消息", "决定停用旧格式。"], ["查看确认消息", "确认适用旧导出器。"]]) {
    await button(label).click();
    await action.getByText(text, { exact: true }).waitFor();
    await button("频道侧栏").click();
    await button("项目经验").click();
    await page.getByRole("button", { name: /旧版导出顺序/ }).click();
  }
  await button("查看原始消息").click();
  await action.getByText("CSV-725 导出旧格式。", { exact: true }).waitFor();
  const originalId = await action.getAttribute("data-message");
  if (!originalId) throw Error("未定位到原始消息");
  const original = page.getByRole("region", { name: "消息时间线" }).locator(`article[data-message="${originalId}"]`);
  await button("返回主频道").waitFor();
  await original.hover();
  const open = original.getByRole("button", { name: "消息操作" });
  await open.click();
  await page.getByRole("menuitem", { name: "收录项目经验" }).click();
  const dialog = page.getByRole("dialog", { name: "收录项目经验" });
  await dialog.getByRole("button", { name: "取消" }).click();
  await original.hover();
  await open.press("Shift+F10");
  await page.getByRole("menuitem", { name: "收录项目经验" }).click();
  await dialog.getByRole("checkbox", { name: /确认适用旧导出器/ }).check();
  await page.screenshot({ path: "collect-experience.png" });
  await dialog.getByRole("button", { name: /确认收录/ }).click();
  await dialog.getByText(/已收录 2 条/).waitFor();
  await dialog.getByRole("button", { name: "完成" }).click();
  return "experience-e2e passed " + new URL(refusal.url()).pathname;
}
