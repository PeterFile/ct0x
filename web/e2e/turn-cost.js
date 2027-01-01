async page => {
  const usage = page.locator("#workspace-page");
  const summary = usage.getByRole("group", { name: "累计用量" });
  const models = usage.getByRole("region", { name: "用量分布" });
  await page.setViewportSize({ width: 1360, height: 940 });
  await page.goto(new URL("#aw?page=usage&range=all", page.url()).href);
  await summary.getByText("估算费用").waitFor();
  await summary.getByText("$0.50", { exact: true }).waitFor();
  if (await summary.getByText("部分费用待确认").count()) throw Error("已校正费用仍标为待确认");
  await page.screenshot({ path: "cost-total.png" });
  await models.getByRole("option", { name: /first/ }).click();
  await summary.getByText("部分费用待确认").waitFor();
  await summary.getByText("$0.125", { exact: true }).waitFor();
  if (await summary.getByText("$0.50", { exact: true }).count()) throw Error("模型筛选后仍显示整轮差额");
  await page.screenshot({ path: "cost-partial.png" });
  await models.getByRole("option", { name: /second/ }).click();
  await summary.getByText("暂不可用", { exact: true }).waitFor();
  if (await summary.getByText(/\$/).count()) throw Error("整轮差额被误分配给未报价的调用");
  await page.setViewportSize({ width: 390, height: 844 });
  if (await usage.evaluate(el => el.scrollWidth > el.clientWidth)) throw Error("窄屏费用说明越界");
  await page.screenshot({ path: "cost-unknown.png" });
  return "turn-cost-e2e passed";
}
