async page => {
  const button = name => page.getByRole("button", { name, exact: true });
  const target = { provider_id: "meter", account_id: "" };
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
  await page.route("**/api/v1/providers", route => route.fulfill({ json: [
    { id: "meter", display_name: "额度助手", capabilities: { quota: true } },
    { id: "claude", display_name: "Claude Code", capabilities: { quota: true } },
    { id: "pi", display_name: "Pi", install: "installed", capabilities: { accounts: true },
      account_spec: { home_env_var: "FIXTURE_HOME", credential_file: "session.local", login_command_template: "fixture login" } },
  ] }));
  let releaseSave;
  const delayed = new Promise(resolve => { releaseSave = resolve; });
  await page.route("**/api/v1/me/quotas**", async route => {
    const request = route.request();
    if (request.method() === "PUT") {
      await delayed;
      Object.assign(report, request.postDataJSON());
    }
    if (request.url().endsWith("/dismiss") && request.postDataJSON().id === "warning") report.alerts = [];
    if (request.url().endsWith("/refresh") && request.postDataJSON().provider_id === "meter") current.balance.amount = 119;
    return route.fulfill({ json: report });
  });
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.reload();
  const shortcut = button("查看模型与账号，1 条提醒");
  await shortcut.waitFor();
  await shortcut.getByText("68%").waitFor();
  await shortcut.getByText("59%").waitFor();
  await page.screenshot({ path: "quota-sidebar.png" });
  await shortcut.press("Enter");
  const popover = page.getByRole("dialog", { name: "使用量" });
  await popover.waitFor();
  await popover.and(page.locator(":focus")).waitFor();
  await page.keyboard.press("Tab");
  if (!await popover.evaluate(node => node.contains(document.activeElement) && node !== document.activeElement)) {
    throw Error("键盘无法进入使用量面板操作区");
  }
  await page.keyboard.press("Escape");
  await popover.waitFor({ state: "detached" });
  await shortcut.and(page.locator(":focus")).waitFor();
  await shortcut.click();
  await popover.getByText("5h 剩余").first().waitFor();
  await popover.getByText("周剩余").waitFor();
  await page.screenshot({ path: "quota-popover.png" });
  await popover.getByRole("button", { name: "管理模型与账号" }).click();
  const settings = page.locator("#workspace-page");
  await settings.getByText("剩余 18%", { exact: true }).waitFor();
  await settings.getByText(/余额 120 积分/).waitFor();
  await settings.getByText(/额外消费 20 \/ 40 USD/).waitFor();
  await page.screenshot({ path: "quota-desktop.png" });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.screenshot({ path: "quota-mobile.png" });
  if (await settings.evaluate(el => el.scrollWidth > el.clientWidth + 1)) throw Error("额度页面横向溢出");
  await button("管理Pi").click();
  if (await button("添加 额度助手 账号").count() || await page.getByRole("menuitem", { name: "刷新额度" }).count()) {
    throw Error("混用了账号与额度能力");
  }
  await page.keyboard.press("Escape");
  await settings.getByRole("button", { name: "知道了", exact: true }).click();
  await settings.getByText(/剩余不高于 20% 时提醒/).waitFor({ state: "detached" });
  await button("管理额度助手").click();
  await page.getByRole("menuitem", { name: "刷新额度", exact: true }).click();
  await settings.getByText(/余额 119 积分/).waitFor();
  const thresholdInput = settings.getByRole("spinbutton");
  await thresholdInput.scrollIntoViewIfNeeded();
  const position = () => thresholdInput.evaluate(input => input.getBoundingClientRect().top);
  const top = await position();
  const refreshed = settings.getByRole("status").filter({ hasText: /已检查.*额度/ });
  await refreshed.getByRole("button", { name: "关闭通知" }).click();
  await refreshed.waitFor({ state: "detached" });
  if (await position() !== top) throw Error("关闭额度通知挤动了提醒设置");
  const saving = page.waitForRequest(req => req.url().endsWith("/api/v1/me/quotas") && req.method() === "PUT");
  const thresholdSaved = page.waitForResponse(res => res.url().endsWith("/api/v1/me/quotas") && res.request().method() === "PUT");
  if (await thresholdInput.inputValue() !== "20") throw Error("剩余阈值显示错误");
  await thresholdInput.fill("22");
  await thresholdInput.blur();
  await saving;
  await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
  if (await settings.locator(".toast-card").count() || await position() !== top) throw Error("保存额度提醒时出现了等待通知或布局位移");
  releaseSave();
  await thresholdSaved;
  if (report.threshold !== 78) throw Error("提醒线未保存");
  const toggleSaved = page.waitForResponse(res => res.url().endsWith("/api/v1/me/quotas") && res.request().method() === "PUT");
  await settings.getByRole("switch", { name: "额度低时提醒" }).click();
  await toggleSaved;
  await thresholdInput.waitFor({ state: "detached" });
  if (report.monitoring !== false) throw Error("监控关闭未保存");
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.setViewportSize({ width: 1440, height: 900 });
  current.windows[0].resets_at = new Date(Date.now() - 60000).toISOString();
  await button("返回工作区").click();
  await page.reload();
  await button("查看模型与账号").click();
  await popover.getByText("待确认恢复", { exact: true }).waitFor();
  const progress = popover.getByRole("progressbar", { name: "额度助手 5h 额度" });
  if (await progress.getAttribute("aria-valuenow") !== "18") throw Error("重置到期不能提前恢复额度");
  current.windows[0].used_percent = 0;
  current.windows[0].resets_at = new Date(Date.now() + 7200000).toISOString();
  await popover.getByRole("button", { name: "刷新 额度助手 额度" }).click();
  await popover.getByText("+82% 已恢复").waitFor();
  if (!await progress.evaluate(bar => {
    const segments = [...bar.querySelectorAll(".ui-progress-segment")];
    return bar.getAttribute("aria-valuenow") === "100" && segments.length === 5 &&
      segments.every(part => part.clientWidth > 0 && Number(getComputedStyle(part).opacity) > 0);
  })) throw Error("减少动态效果时恢复的额度不可见");
  await page.screenshot({ path: "quota-restored.png" });
  return "quotas-e2e passed";
}
