async page => {
  page.setDefaultTimeout(11000);
  const stops = [];
  const isStop = request => request.method() === "POST" && /[/]tasks[/][^/]+[/]cancel$/.test(new URL(request.url()).pathname);
  page.on("request", request => {
    if (isStop(request)) stops.push({ path: new URL(request.url()).pathname, body: request.postDataJSON() });
  });
  const button = (name, root = page) => root.getByRole("button", { name, exact: true });
  await page.setViewportSize({ width: 1440, height: 900 });
  await button("测试").click();
  await button("群").click();
  await button("频道侧栏").click();
  const selected = page.getByRole("region", { name: "任务列表" }).getByRole("button", { name: /^核查附录 ·/ });
  const detailResponse = page.waitForResponse(r => /[/]tasks[/][^/]+$/.test(new URL(r.url()).pathname) && r.ok());
  await selected.click();
  const target = await (await detailResponse).json();
  if (target.title !== "核查附录" || !target.assignment?.id || !target.mandate?.id) throw Error("缺少停止前的委托和分派");
  const detail = page.getByRole("region", { name: "任务详情" });
  const trigger = button("更多任务操作", detail);
  const toggle = page.getByRole("menuitem", { name: "停止任务" });
  const dialog = page.getByRole("dialog", { name: "停止任务" });
  await trigger.click();
  await toggle.press("Enter");
  const reason = dialog.getByLabel("停止原因 · 选填");
  await reason.fill(" 等待来源确认 ");
  await reason.press("Enter");
  await reason.press("Escape");
  await dialog.waitFor({ state: "hidden" });
  if (!await trigger.evaluate(e => document.activeElement === e)) throw Error("停止确认关闭未回焦");
  await trigger.press("Enter");
  await toggle.press("Space");
  if (stops.length || (await reason.inputValue()).trim() !== "等待来源确认") throw Error("误停或理由丢失");
  await page.setViewportSize({ width: 390, height: 844 });
  await dialog.getByText("停止整个“核查附录”任务", { exact: true }).waitFor();
  const confirm = button("确认停止任务", dialog);
  await confirm.scrollIntoViewIfNeeded();
  await page.screenshot({ path: "before-stop.png" });
  const receipt = page.waitForResponse(r => isStop(r.request()));
  await confirm.press("Enter");
  const response = await receipt;
  const result = await response.json();
  const path = "/api/v1/projects/" + target.project_id + "/channels/" + target.channel_id + "/tasks/" + target.id + "/cancel";
  if (!response.ok() || result.id !== target.id || result.status !== "stopped" || result.cancel_reason !== "等待来源确认" ||
      !result.cancelled_at || stops.length !== 1 || stops[0].path !== path || JSON.stringify(stops[0].body) !== JSON.stringify({ reason: "等待来源确认" })) {
    throw Error("停止目标、原因、次数或回执不符");
  }
  await page.getByText(/任务状态：已停止。执行资源以各轮终态回执为准/).waitFor();
  await detail.locator(".task-byline").getByText("已停止", { exact: true }).waitFor();
  await dialog.waitFor({ state: "detached" });
  await trigger.click();
  if (await toggle.count()) throw Error("已停止的任务仍可再次停止");
  await page.keyboard.press("Escape");
  await detail.locator(".task-timeline").getByText("等待来源确认", { exact: true }).waitFor();
  await page.screenshot({ path: "after-stop.png" });
  return "task-stop-e2e passed";
}
