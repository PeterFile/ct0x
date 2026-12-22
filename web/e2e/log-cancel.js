async page => {
  page.setDefaultTimeout(12000);
  await page.setViewportSize({ width: 1440, height: 900 });
  const button = (name, root = page) => root.getByRole("button", { name, exact: true });
  const requests = [];
  page.on("request", request => {
    if (request.url().endsWith("/cancel")) requests.push(request);
  });
  await button("测试").click();
  await button("群").click();
  const input = page.getByRole("textbox", { name: "消息", exact: true });
  const prompt = "请检查新版 CSV 的列名。";
  const sent = page.waitForResponse(r => new URL(r.url()).pathname.endsWith("/messages") && r.request().method() === "POST");
  await input.fill(prompt);
  await input.press("Enter");
  if (!(await sent).ok()) throw new Error("未成功发送测试消息");
  await page.getByRole("region", { name: "消息时间线" }).getByText(prompt, { exact: true }).waitFor();
  await button("停止运行").waitFor();
  await page.getByRole("region", { name: "回复进度" }).getByText("正在思考", { exact: true }).waitFor();
  await input.fill("保留原频道草稿");
  await button("工作区设置").click();
  await button("Agent 运行日志").click();
  const response = page.waitForResponse(r => /\/me\/agent-runs\/[^/]+$/.test(r.url()) && r.ok());
  const directory = page.getByRole("region", { name: "运行列表" });
  await directory.getByRole("button", { name: /运行中.*记录核验员/ }).click();
  const run = await (await response).json();
  const panel = page.getByRole("region", { name: "运行详情" });
  const heading = panel.getByText("取消运行", { exact: true });
  const submit = button("确认请求取消", panel);
  await heading.press("Enter");
  await panel.locator(".run-cancel form p").filter({ hasText: "记录核验员 · 运行 " + run.id }).waitFor();
  await panel.getByText("仅请求停止本轮执行，实际结果以终态回执为准。").waitFor();
  await heading.press("Enter");
  if (await submit.isVisible() || requests.length) throw new Error("未确认就发起了取消");
  await page.setViewportSize({ width: 390, height: 844 });
  await heading.click();
  await submit.waitFor();
  await page.screenshot({ path: "before.png" });
  const reply = page.waitForResponse(r => r.url().endsWith("/cancel"));
  await submit.press("Enter");
  const result = await reply;
  const receipt = await result.json();
  if (!result.ok() || receipt.id !== run.id || receipt.project_id !== run.project_id || receipt.state !== "cancel_requested") {
    throw new Error("取消回执与原运行不符");
  }
  await panel.locator(".run-heading .run-state").filter({ hasText: /^已终止$/ }).waitFor();
  await panel.getByText("取消请求时间", { exact: true }).waitFor();
  if (requests.length !== 1 || requests[0].method() !== "POST" || !requests[0].headers()["idempotency-key"] ||
      !requests[0].url().endsWith("/projects/" + run.project_id + "/attempts/" + run.id + "/cancel") ||
      await submit.count() || await heading.count() || (await panel.innerText()).includes("等待执行终态回执")) {
    throw new Error("取消请求目标、次数或终态展示异常");
  }
  await page.screenshot({ path: "terminal.png" });
  await page.keyboard.press("Escape");
  await input.waitFor();
  if (await input.inputValue() !== "保留原频道草稿") throw new Error("取消运行后草稿丢失");
  return "log-cancel-e2e passed";
}
