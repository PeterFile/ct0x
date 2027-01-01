async page => {
  await page.setViewportSize({ width: 1344, height: 980 });
  const button = (scope, name) => scope.getByRole("button", { name, exact: typeof name === "string" });
  const tab = (scope, name) => scope.getByRole("tab", { name, exact: true });
  const option = (scope, name) => scope.getByRole("option", { name });
  const usage = page.getByRole("region", { name: "工作区用量", exact: true });
  const ranking = usage.getByRole("region", { name: "Token 分布" });
  const ledger = usage.getByRole("region", { name: "用量明细" });
  const read = parameter => page.waitForResponse(response => {
    const url = new URL(response.url());
    return response.ok() && url.pathname === "/api/v1/me/usage" && parameter(url.searchParams);
  });
  const opened = read(params => params.has("from") && params.has("to"));
  await button(page, "工作区设置").click();
  await button(page, "工作区用量").click();
  const report = await (await opened).json();
  const rank = usage.getByLabel("排行维度");
  await rank.waitFor();
  const checkRank = async value => {
    const valid = await rank.evaluate((select, expected) => {
      if (select.value !== expected) return false;
      const label = select.querySelector("selectedcontent");
      return !label || label.innerText.trim() === select.selectedOptions[0].text &&
        label.offsetHeight <= Math.ceil(parseFloat(getComputedStyle(select).lineHeight));
    }, value);
    if (!valid) throw Error("排行维度未单行显示当前选项");
  };
  await checkRank("member");
  const initial = page.url();
  const dates = new URLSearchParams(new URL(initial).hash.slice(4));
  if (dates.get("page") !== "usage" || !dates.has("from") || !dates.has("to")) throw Error("已应用日期没有写入链接");
  await rank.selectOption("channel");
  await checkRank("channel");
  const shared = page.url();
  if (!new URL(shared).hash.includes("rank=channel")) throw Error("排行维度没有写入链接");
  const other = await page.context().browser().newPage({ hasTouch: true });
  const requests = [];
  other.on("request", request => {
    const url = new URL(request.url());
    if (url.pathname.startsWith("/api/v1/me/usage")) requests.push([request.method(), url.searchParams.get("from"), url.searchParams.get("to")]);
  });
  const checkReads = count => {
    if (requests.length !== count || requests.some(([method, from, to]) =>
      method !== "GET" || from !== dates.get("from") || to !== dates.get("to"))) {
      throw Error("用量请求次数或日期有误：" + JSON.stringify(requests));
    }
  };
  try {
    await other.goto(shared);
    const restored = other.getByLabel("排行维度");
    await restored.waitFor();
    const restoredParams = new URLSearchParams(new URL(other.url()).hash.slice(4));
    if (await restored.inputValue() !== "channel" || restoredParams.get("from") !== dates.get("from")) throw Error("新会话没有恢复用量条件");
    checkReads(1);
    await other.reload();
    await restored.waitFor();
    if (await restored.inputValue() !== "channel") throw Error("刷新后排行维度有误");
    await other.setViewportSize({ width: 390, height: 844 });
    await other.getByRole("group", { name: "累计用量" }).getByText("14.57K").tap();
    await other.getByRole("tooltip").filter({ hasText: "14,566 Token" }).waitFor();
    await other.screenshot({ path: "token-touch.png" });
    checkReads(2);
  } finally {
    await other.close();
  }
  await page.goBack();
  await page.waitForFunction(() => document.querySelector('select[aria-label="排行维度"]')?.value === "member");
  if (page.url() !== initial) throw Error("后退没有恢复排行");
  if (report.items.length !== 5 || report.days.length !== 7 || report.totals.calls !== 4 ||
    report.totals.aggregates !== 1 || report.totals.actual_usd !== 0.023 || report.totals.subscription_usd !== 0.00063 ||
    report.totals.estimated_usd !== 0.00451 || report.totals.unknown_costs !== 2) throw Error("工作区回执金额不一致");
  for (const text of ["14.57K", "6.23K", "1.53K", "6.46K", "≥ 346", "$0.023", "$0.00451", "$0.00063", "2 条"]) {
    await usage.getByText(text, { exact: true }).first().waitFor();
  }
  const totals = usage.getByRole("group", { name: "累计用量" });
  if (await totals.getByText("14.57K").getAttribute("aria-description") !== "14,566 Token") throw Error("累计用量没有保留完整精度");
  const costs = totals.locator(".usage-costs");
  for (const [label, amount] of [["实际费用", "$0.023"], ["估算费用", "$0.00451"], ["订阅等价", "$0.00063"], ["费用未知", "2 条"]]) {
    const value = await costs.getByText(label, { exact: true }).evaluate(el => el.nextElementSibling.textContent);
    if (value !== amount) throw Error("费用或记录条数归属错误：" + label);
  }
  await totals.getByText("1 条记录未拆分缓存写入，已计入输入。").waitFor();
  if (await ledger.locator(".usage-record").count() !== 5 || await option(ranking, /小雨/).count() !== 2) throw Error("同名成员或明细被合并");
  const trend = usage.getByRole("region", { name: "用量趋势" });
  const rankBounds = await ranking.boundingBox();
  const chartBounds = await trend.boundingBox();
  if (chartBounds.y < rankBounds.y + rankBounds.height - 2) throw Error("Token 分布未纵向排在趋势上方");
  const triggerBounds = await button(usage, "日历选取").boundingBox();
  const presetBounds = await usage.locator(".usage-presets").boundingBox();
  if (Math.abs(triggerBounds.height - presetBounds.height) > 2) throw Error("日期栏控件高度不一致");
  await page.screenshot({ path: "usage-desktop.png" });
  await tab(usage, "预算与价格").click();
  if (!new URL(page.url()).hash.includes("tab=budgets")) throw Error("预算页签没有写入链接");
  const budget = usage.getByRole("region", { name: "预算管理" });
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
  const row = report.items[0];
  const choice = [row.member_name, row.project_name, row.channel_name].join(" ");
  await budget.getByRole("option", { name: choice, exact: true }).click();
  if (await member.inputValue() !== choice) throw Error("预算成员与所选频道不符");
  await budget.getByLabel("预算上限（美元）").fill("1.5");
  await button(budget, "保存预算").click();
  await budget.getByText(/成员日预算 小雨/).waitFor();
  await page.screenshot({ path: "budget-desktop.png" });
  await page.setViewportSize({ width: 390, height: 844 });
  if (await budget.evaluate(el => el.scrollWidth > el.clientWidth + 1)) throw Error("窄屏预算内容超出容器");
  await page.screenshot({ path: "budget-mobile.png" });
  await tab(usage, "用量统计").click();
  await page.setViewportSize({ width: 1344, height: 980 });
  const day = report.days.find(item => item.calls === 0 && item.aggregates === 0).date;
  const zero = button(trend, day + "，0 Token");
  let queries = 0;
  const countQueries = request => {
    if (new URL(request.url()).pathname === "/api/v1/me/usage") queries++;
  };
  page.on("request", countQueries);
  await page.setViewportSize({ width: 390, height: 844 });
  const clipped = await ranking.locator(".ui-treemap-meta > span").evaluateAll(spans =>
    spans.some(span => span.clientWidth && span.scrollWidth > span.clientWidth + 1));
  if (clipped) throw Error("窄屏色块内的用量或占比被截断");
  await zero.focus();
  await trend.getByText("0 Token", { exact: true }).waitFor();
  if (await trend.evaluate(el => el.scrollWidth > el.clientWidth)) throw Error("窄屏趋势横向溢出");
  const marker = await zero.locator("rect").boundingBox();
  if (!marker || !marker.width || marker.width !== marker.height) throw Error("零值缺少方形标记");
  await trend.screenshot({ path: "usage-trend-mobile.png" });
  if (queries) throw Error("预览用量时发起了查询");
  const selected = read(params => params.get("from") === day && params.get("to") === day);
  await zero.press("Enter");
  await selected;
  await usage.getByText("当前范围没有用量记录。").waitFor();
  page.off("request", countQueries);
  if (queries !== 1) throw Error("选择用量日期后查询次数不符");
  await page.setViewportSize({ width: 1344, height: 980 });
  await button(usage, "近 7 天").click();
  await usage.getByLabel("排行维度").selectOption("channel");
  const target = report.items.find(item => item.project_name === "测试" && item.model === "atlas/large");
  const channelRead = read(params => params.get("project_id") === target.project_id && params.get("channel_id") === target.channel_id);
  await option(ranking, /测试/).click();
  const channel = await (await channelRead).json();
  if (channel.totals.calls !== 4 || channel.totals.aggregates !== 0) throw Error("同名频道被错误合并");
  await usage.getByText("11.04K", { exact: true }).first().waitFor();
  await usage.getByLabel("排行维度").selectOption("account");
  const accountRead = read(params => params.get("account_id") === "host:test" && params.get("channel_id") === target.channel_id);
  await option(ranking, /本机配置/).click();
  const account = await (await accountRead).json();
  if (account.totals.actual_usd !== 0.023 || account.items.some(row => row.account_name !== "本机配置")) throw Error("按账号筛选后金额或归属错误");
  await usage.getByLabel("排行维度").selectOption("model");
  await option(ranking, /atlas\/large/).click();
  await usage.getByText("6.57K", { exact: true }).first().waitFor();
  const filteredParams = new URLSearchParams(new URL(page.url()).hash.slice(4));
  if (filteredParams.get("account") !== "host:test" || filteredParams.get("model") !== "atlas/large") {
    throw Error("账号或模型筛选没有写入链接");
  }
  await page.setViewportSize({ width: 390, height: 844 });
  const nav = page.getByRole("navigation", { name: "工作区导航" });
  const switcher = page.locator(".settings-switch");
  await switcher.press("Enter");
  const entry = await button(nav, "工作区用量").boundingBox();
  if (entry.x < 0 || entry.x + entry.width > 390) throw Error("窄屏导航看不到当前用量入口");
  await page.keyboard.press("Escape");
  await nav.waitFor({ state: "hidden" });
  if (!await switcher.evaluate(el => el === document.activeElement)) throw Error("焦点未归还当前栏目");
  await usage.evaluate(region => { region.scrollTop = 0; });
  await page.screenshot({ path: "usage-mobile-summary.png" });
  await ledger.getByText("小雨 atlas/large").first().click();
  await ledger.getByText("2.41K", { exact: true }).waitFor();
  const timestamp = ledger.locator("details[open] time").first();
  await timestamp.evaluate(async node => {
    await Promise.allSettled(node.closest("details").getAnimations({ subtree: true }).map(animation => animation.finished));
    node.scrollIntoView({ block: "center", behavior: "instant" });
    await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
  });
  await timestamp.click();
  const raw = await timestamp.getAttribute("datetime");
  if (!raw || !report.items.some(row => row.time === raw)) throw Error("明细时间不是原记录时间");
  const hint = page.getByRole("tooltip").filter({ hasText: raw });
  await hint.waitFor();
  await page.keyboard.press("Escape");
  await hint.waitFor({ state: "hidden" });
  if (!await timestamp.isVisible() || !await usage.isVisible()) throw Error("关闭时间提示时退出了明细");
  await ledger.getByText("账号 本机配置", { exact: true }).first().waitFor();
  await button(ledger, "查看答复").waitFor();
  if (await usage.evaluate(region => region.scrollWidth > region.clientWidth)) throw Error("窄屏明细横向溢出");
  await button(ledger, "定位消息").first().focus();
  const range = button(usage, /返回用量筛选/);
  await range.waitFor();
  if (!(await range.getAttribute("aria-label")).includes("atlas/large")) throw Error("下滚时丢失当前筛选");
  const top = (await page.locator(".ws-global").boundingBox()).y;
  if (Math.abs((await range.boundingBox()).y - top) > 1) throw Error("用量范围没有紧跟设置标题");
  await page.screenshot({ path: "usage-mobile.png" });
  await button(ledger, "定位消息").first().click();
  const message = page.locator('[data-message="' + target.message_id + '"][data-located=true]');
  await message.getByText("请核对这一周的费用", { exact: true }).waitFor();
  await page.screenshot({ path: "usage-origin.png" });
  return "usage-e2e passed";
}
