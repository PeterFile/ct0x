async page => {
  const button = name => page.getByRole("button", { name, exact: true });
  const target = { provider_id: "codex", account_id: "" };
  const current = {
    ...target, auth_revision: 0, default: true, paused: false, stale: false, status: "ok", plan: "pro",
    updated_at: new Date().toISOString(), balance: { amount: 120, unit: "credits" },
    windows: [
      { key: "five_hour", minutes: 300, used_percent: 82, resets_at: new Date(Date.now() + 7200000).toISOString() },
      { key: "seven_day", minutes: 10080, used_percent: 32, resets_at: new Date(Date.now() + 172800000).toISOString() },
    ],
  };
  const report = {
    monitoring: true, threshold: 80, items: [current, {
      ...current, provider_id: "claude", plan: "max", balance: null,
      extra_usage: { used: 20, limit: 40, unit: "USD" }, windows: [{ ...current.windows[0], used_percent: 41 }],
    }, { ...target, provider_id: "pi", status: "unsupported", default: true }],
    alerts: [{ ...target, id: "warning", key: "five_hour", threshold: 80, used_percent: 82 }],
  };
  await page.route("**/api/v1/me/quotas**", route => {
    const request = route.request();
    if (request.method() === "PUT") Object.assign(report, request.postDataJSON());
    if (request.url().endsWith("/dismiss") && request.postDataJSON().id === "warning") report.alerts = [];
    if (request.url().endsWith("/refresh") && request.postDataJSON().provider_id === "codex") current.balance.amount = 119;
    return route.fulfill({ json: report });
  });
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.reload();
  const shortcut = button("查看账号与额度，1 条提醒");
  await shortcut.waitFor();
  if (!(await shortcut.innerText()).includes("5h 18% 周 68%")) throw Error("侧栏摘要没有显示本机额度");
  await page.screenshot({ path: "quota-sidebar.png" });
  await shortcut.click();
  const settings = page.locator("#workspace-page");
  await settings.getByText("剩余 18%").waitFor();
  await settings.getByText(/余额 120 积分/).waitFor();
  await settings.getByText(/额外消费 20 USD/).waitFor();
  await page.screenshot({ path: "quota-desktop.png" });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.screenshot({ path: "quota-mobile.png" });
  if (await settings.evaluate(el => el.scrollWidth > el.clientWidth + 1)) throw Error("额度页面横向溢出");
  await button("关闭Codex · 本机配置 · 5 小时提醒").click();
  await settings.getByText(/达到 80% 提醒线/).waitFor({ state: "detached" });
  await button("刷新Codex · 本机配置额度").click();
  await settings.getByText(/余额 119 积分/).waitFor();
  await settings.getByRole("spinbutton").fill("78");
  await settings.getByLabel("自动监控额度").uncheck();
  await button("保存设置").click();
  await settings.getByText(/监控已关闭/).waitFor();
  if (report.threshold !== 78) throw Error("提醒线未保存");
  return "quotas-e2e passed";
}
