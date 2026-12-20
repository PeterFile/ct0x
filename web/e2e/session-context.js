async page => {
  page.setDefaultTimeout(10000);
  await page.setViewportSize({ width: 1440, height: 900 });
  const button = name => page.getByRole("button", { name, exact: true });
  await page.addInitScript(() => {
    window.EventSource = class extends EventSource {
      constructor(...args) {
        super(...args);
        this.addEventListener("open", () => {
          if (new URL(this.url).searchParams.get("activity_channel_id")) window.channelSource = this;
        });
      }
    };
  });
  await page.reload();
  await button("测试").click();
  await button("群").click();
  await page.waitForFunction(() => window.channelSource?.readyState === EventSource.OPEN);
  await button("频道侧栏").click();
  const detail = page.waitForResponse(r => r.request().method() === "GET" && /\/sessions\/[^/]+\/context$/.test(new URL(r.url()).pathname));
  const ledger = page.waitForResponse(r => r.ok() && new URL(r.url()).pathname === "/api/v1/me/usage");
  await button("会话").click();
  const data = await (await detail).json();
  if (data.window?.latest_tokens !== 13000 || data.items?.[0]?.before?.latest_tokens !== 42000 || data.items[0].first_after?.latest_tokens !== 13000) {
    throw new Error("窗口和压缩记录与运行回执不符");
  }
  const panel = page.getByRole("region", { name: "会话", exact: true });
  const meter = panel.getByRole("region", { name: "上下文占用" });
  const history = panel.getByRole("region", { name: "压缩历史" });
  await meter.getByText("13%", { exact: true }).waitFor();
  await meter.getByText("估算", { exact: true }).waitFor();
  if (await history.getByRole("listitem").count()) throw new Error("历史应默认折叠");
  await page.screenshot({ path: "session-overview.png" });
  await history.getByText("压缩历史", { exact: true }).click();
  await history.getByText("42,000", { exact: true }).waitFor();
  await history.getByText("13,000", { exact: true }).waitFor();
  const usage = panel.getByRole("region", { name: "累计消耗" });
  const response = await ledger;
  const report = await response.json();
  const filter = new URL(response.url()).searchParams;
  if (filter.get("session_id") !== data.session_id || !filter.get("project_id") || !filter.get("channel_id") ||
      report.items.length !== 5 || report.items.some(row => row.session_id !== data.session_id) ||
      report.totals.calls !== 3 || report.totals.aggregates !== 2) throw new Error("累计消耗没有按当前会话读取");
  const receipts = {
    turn: [812100, 0, 245, 0, "unknown", undefined],
    compaction: [16, 5, 3, 1, "unknown", undefined],
    "model-a": [5, 1, 2, 2, "actual", 0],
    "model-b": [10, 5, 2, 3, "estimated", 0.0045],
    "model-c": [13, 4, 3, 0, "subscription", 0.001],
  };
  for (const [source, expected] of Object.entries(receipts)) {
    const row = report.items.find(item => (item.kind === "call" ? item.model : item.kind) === source);
    if (!row || [row.input, row.output, row.cache_read, row.cache_write, row.cost_basis, row.cost_usd].some((v, i) => v !== expected[i])) {
      throw new Error(source + " 的用量与原始回执不符");
    }
  }
  await usage.getByText("812,420", { exact: true }).waitFor();
  await usage.getByText("用量构成与费用").click();
  const summary = usage.getByRole("group", { name: "累计用量" });
  for (const value of ["812,144", "15", "255", "6", "$0.00", "$0.0045", "$0.001", "2 条"]) {
    await summary.getByText(value, { exact: true }).waitFor();
  }
  if ((await meter.innerText()).includes("812,345")) throw new Error("累计用量不应计作当前窗口");
  await page.screenshot({ path: "session-desktop.png" });
  await page.setViewportSize({ width: 390, height: 844 });
  await button("请求压缩会话").waitFor();
  if (await panel.evaluate(node => node.scrollWidth > node.clientWidth)) throw new Error("会话页横向溢出");
  await page.screenshot({ path: "session-mobile.png" });
  const records = usage.getByText(/用量明细/);
  await records.press("Enter");
  await usage.getByText(/会话压缩/).waitFor();
  for (const text of ["812,345 Token", "25 Token", "实际 $0.00", "估算 $0.0045", "订阅等价 $0.001"]) {
    await usage.getByText(text, { exact: true }).waitFor();
  }
  const model = usage.getByText(/上下文助手 · model-b/);
  await model.click();
  await usage.getByRole("button", { name: "查看答复" }).focus();
  if (await panel.evaluate(node => node.scrollWidth > node.clientWidth)) throw new Error("窄屏明细横向溢出");
  await page.screenshot({ path: "session-records.png" });
  await records.press("Enter");
  const request = page.waitForResponse(r => r.request().method() === "POST" && r.url().endsWith("/compact"));
  await button("请求压缩会话").click();
  if (!(await request).ok()) throw new Error("手动压缩请求失败");
  await history.getByRole("listitem").nth(1).waitFor();
  await history.getByRole("listitem").first().getByText("已完成", { exact: true }).waitFor();
  await meter.getByText("暂无可核对的上下文回执").waitFor();
  if ((await panel.innerText()).includes("等待回执")) throw new Error("压缩已完成后仍显示等待回执");
  await usage.getByText("812,445", { exact: true }).waitFor();
  await page.screenshot({ path: "session-after.png" });
  await records.press("Enter");
  await usage.getByRole("button", { name: "下一页" }).click();
  await usage.getByText(/整轮汇总/).waitFor();
  await usage.getByText("812,445", { exact: true }).waitFor();
  const refreshed = page.waitForResponse(r => {
    const url = new URL(r.url());
    return r.ok() && url.pathname === "/api/v1/me/usage" && url.searchParams.get("session_id") === data.session_id && url.searchParams.has("before");
  });
  await page.evaluate(() => {
    const previous = window.channelSource;
    window.channelSource = undefined;
    previous.dispatchEvent(new Event("error"));
  });
  await page.waitForFunction(() => window.channelSource?.readyState === EventSource.OPEN);
  await refreshed;
  await usage.getByText(/整轮汇总/).waitFor();
  await usage.getByText("812,445", { exact: true }).waitFor();
  await usage.getByRole("button", { name: "回到第一页" }).click();
  await model.click();
  await usage.getByRole("button", { name: "查看答复" }).click();
  const current = report.items.find(row => row.model === "model-b");
  await page.locator('[data-message="' + current.reply_message_id + '"][data-located=true]').getByText("收到", { exact: true }).waitFor();
  await page.screenshot({ path: "session-reply.png" });
  return "session-context-e2e passed";
}
