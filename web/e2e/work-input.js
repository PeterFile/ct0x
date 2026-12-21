async page => {
  page.setDefaultTimeout(9000);
  const requests = [];
  page.on("request", request => {
    if (request.method() === "POST" && request.url().endsWith("/work-inputs")) requests.push(request.postDataJSON());
  });
  const button = name => page.getByRole("button", { name, exact: true });
  await page.setViewportSize({ width: 1440, height: 900 });
  await button("测试").click();
  await button("群").click();
  await button("频道侧栏").click();
  await page.locator(".task-row").first().click();
  await button("任务管理").click();
  const detail = page.getByRole("region", { name: "任务详情" });
  await detail.getByText("工作输入与约束版本", { exact: true }).click();
  const field = detail.getByLabel("补充输入 · 必填");
  const submit = button("提交工作输入");
  const input = detail.getByRole("region", { name: "输入记录" });
  await button("补充输入").click();
  await field.fill("  请补充计算依据  ");
  await submit.click();
  await input.getByText("请补充计算依据", { exact: true }).waitFor();
  await button("补充输入").click();
  await button("添加或修改约束").click();
  await detail.getByLabel("任务约束 · 选填").fill("  保留两位小数  ");
  if (await submit.isEnabled()) throw Error("只填约束即可提交");
  await detail.getByText("请先填写补充输入").waitFor();
  await field.fill("请核对合计");
  await detail.getByLabel("约束处理").selectOption("replace");
  await detail.getByText(/无法核实完整内容/).waitFor();
  await detail.getByText(/重新分派给原负责人并发送变更通知/).waitFor();
  await page.screenshot({ path: "before.png" });
  await submit.click();
  await input.getByText("请核对合计", { exact: true }).waitFor();
  await detail.getByText("约束变更影响", { exact: true }).waitFor();
  await input.getByText("保留两位小数", { exact: true }).waitFor();
  if (requests.length !== 2 || requests[0].content !== "请补充计算依据" || "constraint_mode" in requests[0] ||
      requests[1].content !== "请核对合计" || requests[1].constraint_mode !== "replace") throw Error("写入次数或内容错误");
  await button("补充输入").click();
  await field.fill("待核对的下一条");
  await input.locator("article").filter({ hasText: "请核对合计" }).getByRole("button", { name: "查看补充原话" }).click();
  await page.getByRole("region", { name: "消息时间线" }).getByText("请核对合计", { exact: true }).first().waitFor();
  const change = page.locator(".constraint-notice").getByRole("button", { name: "查看变更" });
  await change.waitFor();
  if (await change.count() !== 1) throw Error("普通补充也显示了约束变更");
  await change.press("Enter");
  const comparison = page.getByRole("dialog", { name: "任务约束变更" });
  await comparison.getByText("保留两位小数", { exact: true }).waitFor();
  if (!await comparison.getByText("请核对合计", { exact: true }).count() ||
      !await comparison.getByText(/任务版本 2/).count() || await comparison.getByText(/已恢复/).count()) {
    throw Error("工作输入、影响版本或执行状态错误");
  }
  await comparison.getByText("查看技术标识", { exact: true }).click();
  const message = await change.evaluate(el => el.closest("[data-message]").dataset.message);
  await comparison.getByText(message, { exact: true }).waitFor();
  await page.screenshot({ path: "constraint-notice.png" });
  await page.keyboard.press("Escape");
  await comparison.waitFor({ state: "hidden" });
  if (!await change.evaluate(el => el === document.activeElement)) throw Error("未回到原变更通知");
  await button("返回工作输入").click();
  await field.waitFor();
  if (await field.inputValue() !== "待核对的下一条" || requests.length !== 2) throw Error("回到输入记录后草稿丢失或重复提交");
  await field.scrollIntoViewIfNeeded();
  await page.screenshot({ path: "after.png" });
  return "work-input-e2e passed";
}
