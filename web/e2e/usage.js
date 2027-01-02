async page => {
  const button = (scope, name) => scope.getByRole("button", { name, exact: typeof name === "string" });
  const usage = page.locator("#workspace-page");
  const ranking = usage.getByRole("region", { name: "用量分布" });
  const summary = usage.getByRole("group", { name: "累计用量" });
  const trend = usage.getByRole("region", { name: "每日用量" });
  const read = accepts => page.waitForResponse(response => {
    const url = new URL(response.url());
    return response.ok() && url.pathname === "/api/v1/me/usage" && accepts(url.searchParams);
  });
  const params = () => new URLSearchParams(new URL(page.url()).hash.slice(4));
  const tokens = row => row.input + row.output + row.cache_read + row.cache_write;
  const options = ranking.getByRole("option");
  const checkRange = (report, group) => {
    if ("items" in report || "next_cursor" in report || report.days.length !== 7 ||
        report.days.reduce((sum, day) => sum + tokens(day), 0) !== tokens(report.totals) ||
        report.rankings[group].reduce((sum, row) => sum + tokens(row), 0) !== 14566) {
      throw Error("摘要包含明细，或日期和分类合计不一致");
    }
  };
  await page.setViewportSize({ width: 1440, height: 980 });
  const opened = read(p => p.get("summary") === "model" && p.has("timezone") && p.has("from") && p.has("to") && !p.has("limit"));
  await button(page, "工作区设置").click();
  await page.locator('#settings-navigation [data-route="usage"]').click();
  const report = await (await opened).json();
  checkRange(report, "model");
  if (report.totals.calls !== 4 || report.totals.aggregates !== 1 ||
      report.totals.actual_usd !== 0.023 || report.totals.subscription_usd !== 0.00063 ||
      report.totals.estimated_usd !== 0.00451 || report.totals.unknown_costs !== 2) {
    throw Error("工作区原始回执金额不一致");
  }
  await summary.getByText("14.57K", { exact: true }).waitFor();
  await summary.getByText("$0.023", { exact: true }).waitFor();
  await summary.getByText("部分费用待确认").waitFor();
  if (await summary.getByText(/订阅等价|输入|输出|缓存|次调用/).count() ||
      await usage.getByRole("tab").count() || await usage.getByText("用量明细").count() ||
      await usage.getByRole("button", { name: /查看答复|定位消息|下一页/ }).count()) throw Error("用量分析仍有明细或技术入口");
  const initial = page.url();
  const dates = params();
  if (!dates.has("from") || !dates.has("to")) throw Error("日期没有写入链接");
  const layout = () => usage.evaluate(node => [".usage-metrics", ".usage-trend", ".usage-ranking", ".ui-treemap"].map(
    selector => node.querySelector(selector)?.getBoundingClientRect().top,
  ));
  const initialLayout = await layout();
  const checkLayout = async () => {
    const positions = await layout();
    if (positions.some((y, i) => y == null || Math.abs(y - initialLayout[i]) > 1) || await usage.locator(".read-skeleton").count()) {
      throw Error("切换分组时用量区域闪烁或跳动");
    }
  };
  let release;
  const pause = new Promise(resolve => { release = resolve; });
  await page.route("**/api/v1/me/usage?*", async route => {
    await pause;
    await route.continue();
  }, { times: 1 });
  const agentRead = read(p => p.get("summary") === "agent");
  try {
    await button(ranking, "按 Agent").click();
    await usage.locator(".usage[aria-busy=true]").waitFor();
    await checkLayout();
    if (!await ranking.getByRole("listbox", { name: "模型 Token 占比" }).isVisible()) throw Error("切换完成前丢失上次分布");
  } finally {
    release();
  }
  const agents = await (await agentRead).json();
  checkRange(agents, "agent");
  await ranking.getByRole("option", { name: /小雨.*数据分析/ }).waitFor();
  await checkLayout();
  if (await options.evaluateAll(tiles => tiles.every(tile => Number(getComputedStyle(tile).opacity) < 0.4))) {
    throw Error("切换后用量分布从空白重新淡入");
  }
  if (await ranking.getByRole("option", { name: /小雨/ }).count() !== 2) throw Error("同名成员错误合并");
  const shared = page.url();
  if (params().get("rank") !== "agent") throw Error("Agent 分组未写入链接");
  const other = await page.context().browser().newPage({ hasTouch: true });
  const requests = [];
  const streams = [];
  const start = Date.now();
  other.on("request", request => {
    const url = new URL(request.url());
    if (url.pathname === "/api/v1/events") streams.push({
      ms: Date.now() - start, channel: url.searchParams.has("activity_channel_id"), after: url.searchParams.has("after"),
    });
    if (url.pathname === "/api/v1/me/usage") requests.push([request.method(), url.searchParams, Date.now() - start]);
  });
  try {
    await other.goto(shared);
    for (const n of [1, 2]) {
      if (n === 2) await other.reload();
      await other.getByRole("listbox", { name: "Agent Token 占比" }).waitFor();
      if (requests.length !== n || requests.some(([method, p]) => method !== "GET" ||
        p.get("from") !== dates.get("from") || p.get("to") !== dates.get("to") || p.get("summary") !== "agent")) {
        const samples = requests.map(([method, query, ms]) => ({ method, query: Object.fromEntries(query), ms }));
        throw Error("刷新没有恢复分组与日期或重复读取 " + JSON.stringify({
          expected: { count: n, from: dates.get("from"), to: dates.get("to"), summary: "agent" }, samples, streams,
        }));
      }
    }
    await other.setViewportSize({ width: 390, height: 844 });
    await other.getByRole("group", { name: "累计用量" }).getByText("14.57K").tap();
    await other.getByRole("tooltip").filter({ hasText: "14,566 Token" }).waitFor();
    await other.screenshot({ path: "token-touch.png" });
    const touchChart = other.getByRole("listbox", { name: "Agent Token 占比" });
    await touchChart.getByRole("option").first().tap();
    await other.getByRole("tooltip").filter({ hasText: "11,043" }).waitFor();
    await other.screenshot({ path: "usage-touch.png" });
  } finally {
    await other.close();
  }
  await page.goBack();
  await ranking.getByRole("listbox", { name: "模型 Token 占比" }).waitFor();
  if (page.url() !== initial) throw Error("后退没有恢复用量视图");
  const chartBounds = await trend.boundingBox();
  if ((await ranking.boundingBox()).y < chartBounds.y + chartBounds.height - 2) throw Error("矩形图未排在趋势下方");
  await ranking.evaluate(async node => {
    const animations = node.getAnimations({ subtree: true });
    await Promise.allSettled(animations.map(animation => animation.finished));
  });
  await page.screenshot({ path: "usage-desktop.png", animations: "disabled" });
  const day = report.days.find(item => item.calls === 0 && item.aggregates === 0).date;
  const zero = button(trend, day + "，0 Token");
  let queries = 0;
  const countQueries = request => {
    if (new URL(request.url()).pathname === "/api/v1/me/usage") queries++;
  };
  page.on("request", countQueries);
  for (const width of [1200, 900, 390, 1440]) {
    await page.setViewportSize({ width, height: 900 });
    if (await usage.evaluate(el => el.scrollWidth > el.clientWidth + 1)) throw Error("用量视图横向溢出 " + width);
    await zero.focus();
    await trend.getByText("0 Token", { exact: true }).waitFor();
    if (width === 390) await page.screenshot({ path: "usage-mobile.png", animations: "disabled" });
  }
  await options.first().focus();
  await options.first().press("End");
  await ranking.getByRole("tooltip").waitFor();
  await page.keyboard.press("Escape");
  await ranking.getByRole("tooltip").waitFor({ state: "hidden" });
  if (queries || !await usage.isVisible()) throw Error("预览触发查询或退出页面");
  page.off("request", countQueries);
  const accountRead = read(p => p.get("account_id") === "host:test");
  await usage.getByRole("combobox", { name: "账号" }).selectOption("host:test");
  const account = await (await accountRead).json();
  if (account.totals.actual_usd !== 0.023) throw Error("账号筛选金额错误");
  const target = ranking.getByRole("option", { name: /atlas\/large/ });
  const selected = read(p => p.get("model") === "atlas/large" && p.get("provider_id") === "test" && p.get("account_id") === "host:test");
  await target.click();
  const filtered = await (await selected).json();
  await summary.getByText("6.57K", { exact: true }).waitFor();
  if (tokens(filtered.totals) !== 6570 || await options.count() !== account.rankings.model.length ||
      await target.getAttribute("aria-selected") !== "true" || params().get("model") !== "atlas/large") throw Error("色块筛选改变了分布或丢失选择");
  await target.click();
  await summary.getByText("14.57K", { exact: true }).waitFor();
  if (params().has("model") || params().has("provider")) throw Error("再次点击未取消筛选");
  await button(page, "设置消费上限").click();
  const budget = page.getByRole("region", { name: "预算管理" });
  await button(budget, "添加价格").click();
  await budget.getByLabel("服务商").selectOption({ index: 1 });
  await budget.getByLabel("模型名称").fill("atlas/large");
  await budget.getByLabel(/输入单价/).fill("1.5");
  await budget.getByLabel(/输出单价/).fill("12");
  await budget.getByLabel(/每轮预计输入/).fill("9000");
  await budget.getByLabel(/每轮预计输出/).fill("1024");
  await button(budget, "保存价格").click();
  await budget.getByText(/每百万 Token 输入/).waitFor();
  await button(budget, "添加预算").click();
  await budget.getByLabel("预算上限（美元）").fill("38.50");
  await button(budget, "保存预算").click();
  await budget.getByText(/可用 \$38\.50/).waitFor();
  await button(budget, "添加预算").click();
  await budget.getByLabel("预算范围").selectOption("member");
  const member = budget.getByRole("combobox", { name: "成员", exact: true });
  await member.fill("小雨");
  const choice = "小雨 数据分析 群";
  await budget.getByRole("option", { name: choice, exact: true }).click();
  if (await member.inputValue() !== choice) throw Error("预算成员与所选频道不符");
  await budget.getByLabel("预算上限（美元）").fill("1.5");
  await button(budget, "保存预算").click();
  await budget.getByText(/成员日预算 小雨/).waitFor();
  await page.screenshot({ path: "budget-desktop.png" });
  await page.setViewportSize({ width: 390, height: 844 });
  if (await budget.evaluate(el => el.scrollWidth > el.clientWidth + 1)) throw Error("窄屏预算内容超出容器");
  await page.screenshot({ path: "budget-mobile.png" });
  await page.keyboard.press("Escape");
  await budget.waitFor({ state: "hidden" });
  await page.setViewportSize({ width: 1440, height: 980 });
  if (!await summary.isVisible()) throw Error("关闭预算未回到原用量视图");
  return "usage-e2e passed";
}
