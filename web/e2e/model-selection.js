async page => {
  const button = name => page.getByRole("button", { name, exact: typeof name === "string" });
  await page.setViewportSize({ width: 1280, height: 920 });
  await button("工作区设置").click();
  await button("工作区用量").click();
  await button(/预算与价格/).click();
  const open = async () => {
    await button("设置选模策略").click();
    await page.getByRole("combobox", { name: "选择成员", exact: true }).selectOption({ index: 1 });
    await page.getByRole("combobox", { name: "选模策略", exact: true }).waitFor();
  };
  await open();
  const strategy = page.getByRole("combobox", { name: "选模策略", exact: true });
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
  if (await page.getByRole("region", { name: "预算管理" }).evaluate(el => el.scrollWidth > el.clientWidth + 1)) throw Error("选模内容超出容器");
  await page.screenshot({ path: "selection-mobile.png" });
  await strategy.selectOption("fixed");
  await button("保存选模策略").click();
  await page.getByText("选模策略已保存，下一轮生效。").waitFor();
  return "model-selection-e2e passed";
}
