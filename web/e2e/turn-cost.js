async page => {
  const button = (root, name) => root.getByRole("button", { name, exact: typeof name === "string" });
  const usage = page.getByRole("region", { name: "工作区用量", exact: true });
  const summary = usage.getByRole("group", { name: "累计用量" });
  const included = "已计入 1 轮差额（估算 $0.375），未拆分到单次调用。";
  await page.setViewportSize({ width: 1360, height: 940 });
  await button(page, "工作区设置").click();
  await button(page, "工作区用量").click();
  await button(usage, "全部日期").click();
  await summary.getByText(included, { exact: true }).waitFor();
  await summary.getByText("$0.50", { exact: true }).waitFor();
  await summary.getByText("1 条", { exact: true }).waitFor();
  await page.screenshot({ path: "cost-total.png" });

  await usage.getByLabel("排行维度").selectOption("model");
  await usage.getByRole("region", { name: "Token 分布" }).getByRole("option", { name: /first/ }).click();
  await summary.getByText("1 轮仅部分覆盖，未补入差额。").waitFor();
  await summary.getByText("$0.125", { exact: true }).waitFor();
  if (await summary.getByText(included).count()) throw Error("模型筛选后仍显示整轮差额");
  await page.screenshot({ path: "cost-partial.png" });

  await button(page, "Agent 运行日志").click();
  const list = page.getByRole("region", { name: "运行列表" });
  await button(list, /^已完成/).click();
  const traced = page.waitForResponse(response => response.ok() && new URL(response.url()).pathname.endsWith("/trace"));
  await button(page, "查看追踪").click();
  const trace = page.getByRole("dialog", { name: "追踪" });
  await trace.getByText("估算 $0.50", { exact: true }).waitFor();
  await trace.getByText(included, { exact: true }).waitFor();
  const graph = await (await traced).json();
  const calls = graph.runs.find(run => run.id === graph.run_id)?.usage_calls;
  const second = calls?.find(call => call.model === "second");
  if (calls?.length !== 2 || second?.cost_basis !== "unknown" || second.cost_usd != null) {
    throw Error("整轮差额被误分配给未报价的调用");
  }
  await trace.getByText("未知 1 条", { exact: true }).waitFor();
  await page.setViewportSize({ width: 390, height: 844 });
  if (await trace.evaluate(el => el.scrollWidth > el.clientWidth)) throw Error("窄屏追踪费用说明越界");
  await page.screenshot({ path: "cost-trace.png" });
  return "turn-cost-e2e passed";
}
