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
  await button("项目").click();
  await button("群").click();
  await page.waitForFunction(() => window.channelSource?.readyState === EventSource.OPEN);
  await button("频道侧栏").click();
  const detail = page.waitForResponse(r => r.request().method() === "GET" && /\/sessions\/[^/]+\/context$/.test(new URL(r.url()).pathname));
  const ledger = page.waitForResponse(r => r.ok() && new URL(r.url()).pathname === "/api/v1/me/usage");
  await button("更多频道操作").click();
  await page.getByRole("menuitem", { name: "会话", exact: true }).click();
  const data = await (await detail).json();
  if (data.window?.latest_tokens !== 13000 || data.items?.[0]?.before?.latest_tokens !== 42000 || data.items[0].first_after?.latest_tokens !== 13000) {
    throw new Error("窗口和压缩记录与运行回执不符");
  }
  const panel = page.getByRole("region", { name: "会话", exact: true });
  const meter = panel.getByRole("region", { name: "上下文占用" });
  const history = panel.getByRole("region", { name: "压缩历史" });
  await meter.getByText("13%", { exact: true }).waitFor();
  await meter.getByText("估算", { exact: true }).waitFor();
  const reading = meter.getByRole("meter", { name: "上下文占用" });
  if (await reading.getAttribute("aria-valuemin") !== "0" ||
      await reading.getAttribute("aria-valuenow") !== String(data.window.latest_tokens) ||
      await reading.getAttribute("aria-valuemax") !== String(data.window.window_tokens) ||
      await reading.getAttribute("aria-valuetext") !== "13,000 / 100,000 Token，13%" ||
      await meter.locator("time").getAttribute("datetime") !== data.window.observed_at) {
    throw Error("窗口读数、上限或采样时间不符");
  }
  if (await history.getByRole("listitem").count()) throw new Error("历史应默认折叠");
  await page.screenshot({ path: "session-overview.png" });
  await history.getByText("压缩历史", { exact: true }).click();
  await history.getByText("42K", { exact: true }).waitFor();
  await history.getByText("13K", { exact: true }).waitFor();
  const original = history.getByRole("listitem").first();
  if (await original.locator(".compaction-times time").first().getAttribute("datetime") !== data.items[0].requested_at ||
      await original.locator(".compaction-times time").last().getAttribute("datetime") !== data.items[0].finished_at ||
      !(await original.innerText()).includes("后续首轮 Token")) throw Error("压缩起止时间或采样标签与请求不符");
  const usage = panel.getByRole("region", { name: "累计消耗" });
  const response = await ledger;
  const report = await response.json();
  const filter = new URL(response.url()).searchParams;
  if (filter.get("session_id") !== data.session_id || !filter.get("project_id") || !filter.get("channel_id") ||
      report.items.length !== 1 || report.items.some(row => row.session_id !== data.session_id) ||
      report.totals.calls !== 3 || report.totals.aggregates !== 2) throw new Error("累计消耗没有按当前会话读取");
  const logs = panel.getByRole("region", { name: "会话日志" });
  const records = logs.locator("summary");
  await records.getByText(/2 轮 812\.4K Token/).waitFor();
  if (await records.count() !== 1 || await logs.getByRole("button", { name: "定位消息" }).count()) throw Error("原生会话被拆成了多条调用");
  await usage.getByText("812.42K", { exact: true }).waitFor();
  await usage.getByText("812.42K", { exact: true }).click();
  await page.getByRole("tooltip").filter({ hasText: "812,420 Token" }).waitFor();
  await page.keyboard.press("Escape");
  await usage.getByText("用量构成与费用").click();
  const summary = usage.getByRole("group", { name: "累计用量" });
  for (const value of ["812.14K", "15", "255", "≥ 6", "$0.00", "$0.0045", "$0.001", "2 条"]) {
    await summary.getByText(value, { exact: true }).waitFor();
  }
  if ((await meter.innerText()).includes("812.35K")) throw new Error("累计用量不应计作当前窗口");
  await page.screenshot({ path: "session-desktop.png" });
  await page.setViewportSize({ width: 390, height: 844 });
  await button("请求压缩会话").waitFor();
  if (await panel.evaluate(node => node.scrollWidth > node.clientWidth)) throw new Error("会话页横向溢出");
  await page.screenshot({ path: "session-mobile.png" });
  await usage.getByText("用量构成与费用").click();
  const details = usage.getByText("用量明细 5 条", { exact: true });
  const lines = usage.locator(".usage-record");
  if (await lines.count()) throw Error("未展开本代明细就出现了逐条记录");
  const readEntries = page.waitForResponse(r => {
    const url = new URL(r.url());
    return url.pathname === "/api/v1/me/usage" && url.searchParams.get("session_id") === data.session_id &&
      url.searchParams.get("limit") === "5";
  });
  await details.press("Enter");
  const entries = await (await readEntries).json();
  await lines.nth(4).waitFor();
  if (entries.items.length !== 5 || entries.items.some(item => item.session_id !== data.session_id) ||
      await records.count() !== 1) throw Error("明细与当前代次不符或拆开了会话日志");
  await lines.first().locator(":scope > details > summary").press("Enter");
  await lines.first().locator(".usage-detail").waitFor();
  if (await panel.evaluate(node => node.scrollWidth > node.clientWidth)) throw Error("窄屏用量明细越界");
  await page.screenshot({ path: "session-usage-entries.png" });
  await details.press("Enter");
  await records.press("Enter");
  const rounds = logs.getByRole("list", { name: "会话轮次" });
  await rounds.getByText(/812\.35K Token/).waitFor();
  const roundTime = rounds.locator(".log-time").first();
  await roundTime.scrollIntoViewIfNeeded();
  await roundTime.hover();
  const rawTime = await roundTime.locator("time").getAttribute("datetime");
  await roundTime.click();
  await page.getByRole("tooltip").filter({ hasText: rawTime }).waitFor();
  await page.keyboard.press("Escape");
  if (!await rounds.isVisible() || await panel.evaluate(node => node.scrollWidth > node.clientWidth)) throw Error("时间提示影响会话日志");
  await rounds.getByText(/50 Token/).waitFor();
  if (await rounds.getByRole("listitem").count() !== 2) throw Error("会话轮次与运行记录不一致");
  await rounds.getByRole("button", { name: "查看答复" }).first().focus();
  if (await panel.evaluate(node => node.scrollWidth > node.clientWidth)) throw new Error("窄屏明细横向溢出");
  await page.screenshot({ path: "session-records.png" });
  await records.press("Enter");
  const request = page.waitForResponse(r => r.request().method() === "POST" && r.url().endsWith("/compact"));
  await button("请求压缩会话").click();
  const compact = await request;
  if (!compact.ok()) throw new Error("手动压缩请求失败");
  const confirmation = await compact.json();
  if (confirmation.id !== data.session_id || confirmation.channel_id !== filter.get("channel_id") ||
      confirmation.project_id !== filter.get("project_id") || !["requested", "completed", "replaced"].includes(confirmation.compaction_state)) {
    throw Error("压缩回执未匹配本代、项目、频道或请求状态");
  }
  const receipt = panel.getByRole("status").filter({ hasText: "压缩请求已送达。" });
  await receipt.waitFor();
  if (!(await receipt.innerText()).includes("第 " + confirmation.generation + " 代")) throw Error("压缩请求回执缺少发起代次");
  await history.getByRole("listitem").nth(1).waitFor();
  await history.getByRole("listitem").first().getByText("已完成", { exact: true }).waitFor();
  await meter.getByText("暂无可核对的上下文回执").waitFor();
  if (await reading.count() || await meter.locator("time").count()) throw Error("无窗口回执时沿用了旧占用或旧采样时刻");
  await history.getByRole("heading", { name: /^压缩\s*已完成$/ }).waitFor();
  await history.getByText("已请求，等待回执", { exact: true }).waitFor({ state: "detached" });
  if ((await panel.innerText()).includes("等待回执")) throw new Error("压缩已完成后仍显示等待回执");
  await usage.getByText("812.45K", { exact: true }).waitFor();
  await page.screenshot({ path: "session-after.png" });
  await records.getByText(/2 轮 812\.4K Token/).waitFor();
  const refreshed = page.waitForResponse(r => {
    const url = new URL(r.url());
    return r.ok() && url.pathname === "/api/v1/me/session-logs" && url.searchParams.get("session_id") === data.session_id;
  });
  await page.evaluate(() => {
    const previous = window.channelSource;
    window.channelSource = undefined;
    previous.dispatchEvent(new Event("error"));
  });
  await page.waitForFunction(() => window.channelSource?.readyState === EventSource.OPEN);
  await refreshed;
  await usage.getByText("812.45K", { exact: true }).waitFor();
  await records.press("Enter");
  await rounds.getByRole("button", { name: "查看答复" }).first().click();
  const current = report.items[0];
  await page.locator('[data-message="' + current.reply_message_id + '"][data-located=true]').getByText("收到", { exact: true }).waitFor();
  await page.screenshot({ path: "session-reply.png" });
  return "session-context-e2e passed";
}
