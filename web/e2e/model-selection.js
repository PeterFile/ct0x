async page => {
  const button = name => page.getByRole("button", { name, exact: typeof name === "string" });
  await page.setViewportSize({ width: 1280, height: 920 });
  await button("工作区设置").click();
  await button("用量分析").click();
  const trigger = button("设置消费上限");
  await trigger.click();
  const dialog = page.getByRole("dialog", { name: "设置消费上限" });
  const budget = dialog.getByRole("region", { name: "预算管理" });
  const open = async () => {
    await budget.getByRole("button", { name: "设置选模策略" }).click();
    await budget.getByRole("combobox", { name: "选择成员", exact: true }).selectOption({ index: 1 });
    await budget.getByRole("combobox", { name: "选模策略", exact: true }).waitFor();
  };
  await open();
  const strategy = budget.getByRole("combobox", { name: "选模策略", exact: true });
  if (await strategy.inputValue() !== "quality") throw Error("质量优先策略未加载");
  await strategy.selectOption("cost");
  await button("上移 small").click();
  await button("移除 pro").click();
  await page.screenshot({ path: "selection-desktop.png" });
  const saved = page.waitForResponse(r => r.request().method() === "PUT" && r.url().endsWith("/me/budgets"));
  await button("保存选模策略").click();
  const report = await (await saved).json();
  const policy = report.selections[0];
  if (policy.strategy !== "cost" || policy.options.length !== 2 || policy.options[0].model !== "small") throw Error("选模顺序保存失败");
  await page.getByText("选模策略已保存，下一轮生效。").waitFor();
  await page.setViewportSize({ width: 390, height: 844 });
  await open();
  if (await strategy.inputValue() !== "cost") throw Error("预算优先策略未加载");
  if (await budget.evaluate(el => el.scrollWidth > el.clientWidth + 1)) throw Error("选模内容超出容器");
  await page.screenshot({ path: "selection-mobile.png" });
  await strategy.selectOption("fixed");
  const reset = page.waitForResponse(r => r.request().method() === "PUT" && r.url().endsWith("/me/budgets"));
  await button("保存选模策略").click();
  const fixed = await (await reset).json();
  if (fixed.selections?.length || fixed.limits.length !== 1 || fixed.limits[0].limit_usd !== 1 || fixed.rates.length !== 3) {
    throw Error("恢复固定模型时未清除策略或改变了预算与价格");
  }
  await budget.getByText("选模策略已保存，下一轮生效。").waitFor();
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "hidden" });
  if (!await trigger.evaluate(node => node === document.activeElement)) throw Error("关闭预算未回焦原入口");
  return "model-selection-e2e passed";
}
