async page => {
  await page.setViewportSize({ width: 1344, height: 980 });
  const button = (scope, name) => scope.getByRole("button", { name, exact: typeof name === "string" });
  const usage = page.getByRole("region", { name: "工作区用量", exact: true });
  const ranking = usage.getByRole("region", { name: "用量排行" });
  const ledger = usage.getByRole("region", { name: "用量明细" });
  const read = parameter => page.waitForResponse(response => {
    const url = new URL(response.url());
    return response.ok() && url.pathname === "/api/v1/me/usage" && parameter(url.searchParams);
  });
  const opened = read(params => params.has("from") && params.has("to"));
  await button(page, "工作区设置").click();
  await button(page, "工作区用量").click();
  const report = await (await opened).json();
  if (report.items.length !== 5 || report.days.length !== 7 || report.totals.calls !== 4 ||
    report.totals.aggregates !== 1 || report.totals.actual_usd !== 0.023 || report.totals.subscription_usd !== 0.00063 ||
    report.totals.estimated_usd !== 0.00451 || report.totals.unknown_costs !== 2) throw Error("工作区回执金额不一致");
  for (const text of ["14,566", "6,233", "1,527", "6,460", "346", "$0.023", "$0.00451", "$0.00063", "2 条"]) {
    await usage.getByText(text, { exact: true }).first().waitFor();
  }
  if (await button(ledger, "定位消息").count() !== 5 || await button(ranking, /小雨/).count() !== 2) throw Error("同名成员或明细被合并");
  const chartBounds = await usage.getByRole("region", { name: "用量趋势" }).boundingBox();
  if ((await ranking.boundingBox()).x < chartBounds.x + chartBounds.width) throw Error("桌面排行未与趋势并排显示");
  await page.screenshot({ path: "usage-desktop.png" });
  const day = report.days.find(item => item.calls === 0 && item.aggregates === 0).date;
  await button(usage, day + "，0 Token").press("Enter");
  await usage.getByText("当前范围没有用量记录。").waitFor();
  await button(usage, "近 7 天").click();
  await usage.getByLabel("排行维度").selectOption("channel");
  const target = report.items.find(item => item.project_name === "测试" && item.model === "atlas/large");
  const channelRead = read(params => params.get("project_id") === target.project_id && params.get("channel_id") === target.channel_id);
  await button(ranking, /测试/).click();
  const channel = await (await channelRead).json();
  if (channel.totals.calls !== 4 || channel.totals.aggregates !== 0) throw Error("同名频道被错误合并");
  await usage.getByText("11,043", { exact: true }).first().waitFor();
  await usage.getByLabel("排行维度").selectOption("account");
  const accountRead = read(params => params.get("account_id") === "host:test" && params.get("channel_id") === target.channel_id);
  await button(ranking, /本机配置/).click();
  const account = await (await accountRead).json();
  if (account.totals.actual_usd !== 0.023 || account.items.some(row => row.account_name !== "本机配置")) throw Error("按账号筛选后金额或归属错误");
  await usage.getByLabel("排行维度").selectOption("model");
  await button(ranking, /atlas\/large/).click();
  await usage.getByText("6,570", { exact: true }).first().waitFor();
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
  await ledger.getByText("小雨 · atlas/large").first().click();
  await ledger.getByText("2,410", { exact: true }).waitFor();
  await ledger.getByText("账号 · 本机配置", { exact: true }).first().waitFor();
  await button(ledger, "查看答复").waitFor();
  if (await usage.evaluate(region => region.scrollWidth > region.clientWidth)) throw Error("窄屏明细横向溢出");
  await button(ledger, "定位消息").first().focus();
  await page.screenshot({ path: "usage-mobile.png" });
  await button(ledger, "定位消息").first().click();
  const message = page.locator('[data-message="' + target.message_id + '"][data-located=true]');
  await message.getByText("请核对这一周的费用", { exact: true }).waitFor();
  await page.screenshot({ path: "usage-origin.png" });
  return "usage-e2e passed";
}
