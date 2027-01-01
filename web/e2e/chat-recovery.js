async page => {
  page.setDefaultTimeout(12000);
  await page.setViewportSize({ width: 1440, height: 900 });
  const button = name => page.getByRole("button", { name, exact: true });
  await button("项目").click();
  await button("群").click();
  const timeline = page.getByRole("region", { name: "消息时间线" });
  const input = page.getByRole("textbox", { name: "消息", exact: true });
  const title = "导出助手 暂时无法确认是否完成";
  const original = timeline.getByRole("article").filter({ hasText: "请检查导出的表头" });
  const queued = timeline.getByRole("article").filter({ hasText: "补充一个问题" });
  const action = original.locator("summary").filter({ hasText: title });
  const verify = original.getByRole("button", { name: "检查结果" });
  const requests = [];
  page.on("request", request => {
    if (request.method() === "POST" && request.url().endsWith("/reconcile")) requests.push(request.url());
  });

  async function fixture(name) {
    const status = await page.evaluate(async name => (await fetch("/__fixture/" + name, { method: "POST" })).status, name);
    if (status !== 204) throw new Error("夹具操作失败 " + name);
  }

  await input.fill("请检查导出的表头");
  await input.press("Enter");
  await action.waitFor();
  await input.fill("补充一个问题");
  await input.press("Enter");
  await queued.getByText("等待确认结果", { exact: true }).waitFor();
  await action.waitFor();
  if (await timeline.locator("summary").filter({ hasText: title }).count() !== 1) throw new Error("给同一成员的排队输入不应重复提供核对操作");
  if (/private-reason|执行锁|进程诊断|PID|PGID/.test(await timeline.innerText())) throw new Error("泄露了内部运行说明");
  if (await timeline.getByRole("button", { name: "核对原运行" }).count()) throw new Error("消息和工作状态重复提供处理操作");
  await action.press("Enter");
  await verify.waitFor();
  await page.screenshot({ path: "desktop.png" });
  await fixture("disconnect");
  await page.getByText("连接中断，正在重连", { exact: true }).waitFor();
  await action.waitFor({ state: "hidden" });
  if (requests.length) throw new Error("没有确认就发起了对账");
  await fixture("reconnect");
  await action.waitFor();
  await action.press("Enter");
  await verify.waitFor();
  for (const width of [1200, 900, 320, 390]) {
    await page.setViewportSize({ width, height: 844 });
    await verify.waitFor();
    if (await original.evaluate(node => node.scrollWidth > node.clientWidth)) throw new Error("移动端核对操作横向溢出");
    if (await verify.evaluate(node => node.scrollWidth > node.clientWidth || node.getBoundingClientRect().right > document.documentElement.clientWidth)) {
      throw new Error("核验按钮未完整显示");
    }
  }
  await page.screenshot({ path: "mobile.png" });
  const response = page.waitForResponse("**/attempts/*/reconcile");
  await original.getByText(/不会重发原消息/).waitFor();
  await verify.click();
  const result = await response;
  const receipt = await result.json();
  if (!result.ok() || !receipt.audit_id || receipt.attempt.state !== "failed_reconciled") throw new Error("没有取得已核对的真实回执");
  await original.getByText("导出助手 工作已中断，未重发原消息。", { exact: true }).waitFor();
  await timeline.getByText("第二条已收到", { exact: true }).waitFor();
  await queued.getByText("等待确认结果", { exact: true }).waitFor({ state: "hidden" });
  await timeline.getByText("运行失败", { exact: true }).waitFor();
  const ordered = await timeline.innerText();
  if (ordered.indexOf("运行失败") > ordered.indexOf("第二条已收到")) throw new Error("原运行的核对回执被排到了新回复之后");
  await page.screenshot({ path: "settled.png" });
  if ((await timeline.innerText()).includes(receipt.audit_id) || /执行锁|进程诊断|PID|PGID/.test(await timeline.innerText())) {
    throw new Error("原消息泄露了内部执行信息");
  }
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.reload();
  await timeline.getByText("第二条已收到", { exact: true }).waitFor();
  if (await timeline.getByText(title).count() || await timeline.getByText("等待确认结果").count() || requests.length !== 1) {
    throw new Error("核对后出现过期异常或多次提交");
  }
  if (await original.count() !== 1 || await queued.count() !== 1) throw new Error("消息重复或丢失");
  return "chat-recovery-e2e passed";
}
