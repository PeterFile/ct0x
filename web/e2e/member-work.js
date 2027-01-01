async page => {
  page.setDefaultTimeout(8000);
  await page.setViewportSize({ width: 390, height: 844 });
  const prompt = "请检查新版 CSV 的列名。";
  const chat = page.getByRole("button", { name: "返回工作区", exact: true });
  const input = page.getByRole("textbox", { name: "消息", exact: true });
  const dialog = page.getByRole("dialog", { name: "工作结果" });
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
    await panel.getByRole("button", { name: "查看成员用量" }).waitFor();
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
  const entry = history.getByRole("button", { name: /^请检查新版 CSV 的列名。 已停止$/ });
  await entry.click();
  const run = await (await response).json();
  await dialog.getByText("已终止", { exact: true }).waitFor();
  if (run.state !== "aborted" || await dialog.getByText(/读取样例|运行测试|查看追踪|执行回执/).count() ||
    (await dialog.innerText()).includes(id)) throw new Error("成员工作结果与原记录不符或显示了技术内容");
  await dialog.getByRole("button", { name: "查看交付文件" }).waitFor();
  await page.screenshot({ path: "mobile/member-result.png" });
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "detached" });
  if (!await entry.evaluate(button => document.activeElement === button)) throw new Error("关闭工作结果后没有回到原记录");
  await entry.click();
  await dialog.getByRole("button", { name: "定位触发消息" }).press("Enter");
  await dialog.waitFor({ state: "detached" });
  const located = page.getByRole("region", { name: "消息时间线" }).locator('[data-located="true"]');
  await located.getByText(prompt, { exact: true }).waitFor();
  if (await located.getAttribute("data-message") !== run.trigger?.id || await input.inputValue() !== draft) {
    throw new Error("工作结果没有定位本轮触发消息或未保留草稿");
  }
  await page.screenshot({ path: "mobile/member-origin.png" });
  if (await openHistory() !== id) throw new Error("头像再次打开后轮次不一致");
  const usage = page.waitForResponse(response => {
    const url = new URL(response.url());
    return url.pathname === "/api/v1/me/usage" && url.searchParams.get("member_id") === run.member_id && response.ok();
  });
  await panel.getByRole("button", { name: "查看成员用量" }).click();
  const { rankings, totals } = await (await usage).json();
  const { input: uncached, cache_read, cache_write, output } = totals;
  if (!rankings.member.some(member => member.id === run.member_id) ||
      uncached + cache_read + cache_write !== run.receipt.usage.input_tokens || output !== run.receipt.usage.output_tokens ||
      cache_read !== run.receipt.usage.cache_read_tokens || cache_write !== run.receipt.accounting.cache_write_tokens) {
    throw new Error("总用量与所选成员的回执不符");
  }
  const filters = new URLSearchParams(new URL(page.url()).hash.slice(4));
  if (filters.get("page") !== "usage" || filters.get("member") !== run.member_id) throw new Error("成员筛选丢失");
  await page.getByText("总 Token", { exact: true }).first().waitFor();
  await page.screenshot({ path: "mobile/member-usage.png" });
  await chat.click();
  await history.waitFor();
  await panel.getByRole("button", { name: "返回聊天" }).click();
  if (await input.inputValue() !== draft) throw new Error("查看成员用量后草稿丢失");
  return "member-work-e2e passed";
}
