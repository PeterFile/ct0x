async page => {
  page.setDefaultTimeout(8000);
  await page.setViewportSize({ width: 390, height: 844 });
  const prompt = "请检查新版 CSV 的列名。";
  const chat = page.getByRole("button", { name: "返回工作区", exact: true });
  const input = page.getByRole("textbox", { name: "消息", exact: true });
  const dialog = page.getByRole("dialog", { name: "追踪" });
  const panel = page.getByRole("complementary", { name: "频道详情" });
  const menu = page.getByRole("menu", { name: /^导出开发/ });
  const more = page.getByRole("menu", { name: /^导出开发.*的更多操作$/ });
  const history = panel.getByRole("group", { name: "历史记录" });
  const draft = await input.inputValue();
  async function openHistory() {
    await page.getByRole("button", { name: /^频道成员/ }).click();
    await page.getByRole("dialog", { name: "频道成员", exact: true }).getByRole("button", { name: /^成员头像 导出开发/ }).click();
    await menu.getByRole("menuitem", { name: "更多操作" }).click();
    const response = page.waitForResponse(r => /\/members\/[^/]+\/work$/.test(new URL(r.url()).pathname) && r.ok());
    await more.getByRole("menuitem", { name: "成员工作记录" }).click();
    const records = await (await response).json();
    await panel.getByRole("heading", { name: /^导出开发.*工作记录$/ }).waitFor();
    await panel.getByRole("button", { name: "按此成员查看运行日志" }).waitFor();
    await panel.getByRole("region", { name: "最近工作记录" }).waitFor();
    const selected = records.items.find(item => item.kind === "turn" && item.title === prompt && item.state === "aborted");
    if (!selected) throw new Error("成员历史缺少已停止的运行");
    return selected.id;
  }
  const id = await openHistory();
  await history.getByRole("button", { name: /^记录于 / }).first().click();
  await page.getByRole("tooltip").waitFor();
  await page.keyboard.press("Escape");
  await history.waitFor();
  const response = page.waitForResponse(r => new URL(r.url()).pathname.endsWith("/me/agent-runs/" + id) && r.ok());
  await history.getByRole("button", { name: /追踪.*已停止/ }).click();
  const run = await (await response).json();
  await dialog.getByRole("listitem").filter({ hasText: "读取样例" }).waitFor();
  await dialog.getByRole("listitem").filter({ hasText: "运行测试" }).waitFor();
  await page.screenshot({ path: "mobile/member-trace.png" });
  await dialog.getByRole("button", { name: "定位触发消息" }).press("Enter");
  await dialog.waitFor({ state: "detached" });
  const located = page.getByRole("region", { name: "消息时间线" }).locator('[data-located="true"]');
  await located.getByText(prompt, { exact: true }).waitFor();
  if (await located.getAttribute("data-message") !== run.trigger?.id || await input.inputValue() !== draft) {
    throw new Error("头像追踪没有定位本轮触发消息或未保留草稿");
  }
  await page.screenshot({ path: "mobile/member-origin.png" });
  if (await openHistory() !== id) throw new Error("头像再次打开后轮次不一致");
  await history.getByRole("button", { name: "用量 " + prompt }).click();
  const usage = page.getByRole("heading", { name: "本轮用量", exact: true });
  await usage.waitFor();
  if (!await usage.evaluate(node => document.activeElement === node) || await dialog.count()) {
    throw new Error("未直接定位到所选轮次的用量");
  }
  const table = page.getByRole("table", { name: "本轮用量" });
  const first = page.getByRole("button", { name: "首次调用", exact: true });
  if (await first.getAttribute("aria-expanded") !== "false" || await table.getByRole("columnheader").count() !== 2) {
    throw new Error("首次调用没有默认收起");
  }
  await first.press("Enter");
  const headers = await table.getByRole("columnheader").allInnerTexts();
  if (headers.join() !== "指标,累计,首次调用") throw new Error("两种口径没有分列");
  const figures = await table.evaluate(node => [1, 2].map(column =>
    Object.fromEntries([...node.tBodies[0].rows].map(row => {
      const cell = row.cells[column];
      return [row.cells[0].textContent, cell.querySelector("[aria-description]")?.getAttribute("aria-description").replace(/ Token$/, "") ?? cell.textContent];
    }))));
  for (const [index, record] of [run.receipt.usage, run.receipt.first_call_usage].entries()) {
    const item = figures[index];
    const number = value => value.toLocaleString("zh-CN");
    const percentage = record.input_tokens ? new Intl.NumberFormat("zh-CN", { style: "percent", maximumFractionDigits: 1 })
      .format(record.cache_read_tokens / record.input_tokens) : "无输入 Token";
    if (item["输入 Token"] !== number(record.input_tokens) || item["输出 Token"] !== number(record.output_tokens) ||
        item["缓存读取 Token"] !== number(record.cache_read_tokens) || item["缓存命中率"] !== percentage) {
      throw new Error("成员用量与原始回执不一致");
    }
  }
  const inputUsage = table.getByText("1.02K", { exact: true });
  await inputUsage.evaluate(async node => {
    node.scrollIntoView({ block: "center", behavior: "instant" });
    await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
  });
  await inputUsage.click();
  await page.getByRole("tooltip").filter({ hasText: run.receipt.usage.input_tokens.toLocaleString("zh-CN") + " Token" }).waitFor();
  await page.keyboard.press("Escape");
  await page.screenshot({ path: "mobile/member-usage.png" });
  await chat.click();
  if (await input.inputValue() !== draft) throw new Error("查看成员追踪后草稿丢失");
  return { result: "member-work-e2e passed", figures };
}
