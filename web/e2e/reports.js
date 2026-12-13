async page => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const button = name => page.getByRole("button", { name, exact: true });
  await button("测试").click();
  await button("群").click();
  await button("任务").click();
  const list = page.getByRole("region", { name: "任务列表", exact: true });
  await list.getByRole("button", { name: /核查固定版本/ }).click();
  const detail = page.getByRole("region", { name: "任务详情", exact: true });
  await detail.getByText("任务内协作", { exact: true }).click();
  const delegation = detail.getByRole("region", { name: "任务委派" });
  const handback = detail.getByRole("region", { name: "报告与回交" });
  await delegation.getByText("核对周末样本", { exact: true }).waitFor();
  const report = handback.getByRole("article").filter({ hasText: "周末样本已核对" });
  await report.getByText("查看技术标识").click();
  await report.getByText("报告 ID", { exact: true }).waitFor();
  await report.getByText("关联轮次", { exact: true }).waitFor();
  await page.screenshot({ path: "report-source.png" });
  await report.getByText("查看技术标识").click();
  await handback.getByLabel("回交说明").fill("两组样本已核对");
  if (await detail.getByText(/附上(委派|回交)成果版本/).count()) throw new Error("委派或报告仍要求成果版本");
  const posted = page.waitForResponse(r => r.request().method() === "POST" && r.url().endsWith("/handbacks"));
  await handback.getByRole("button", { name: "回交协调员" }).click();
  const response = await posted;
  if (!response.ok() || "artifacts" in response.request().postDataJSON()) throw new Error("未能仅用正文交回报告");
  await handback.getByText("两组样本已核对", { exact: true }).waitFor();
  await page.screenshot({ path: "report-handback.png" });
  return "reports-e2e passed";
}
