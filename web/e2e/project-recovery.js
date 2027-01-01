async page => {
  page.setDefaultTimeout(15000);
  await page.setViewportSize({ width: 1440, height: 900 });
  const button = (name, root = page) => root.getByRole("button", { name, exact: true });
  const inboxButton = button("收件箱");
  const missing = { method: "POST", path: "/api/v1/projects/" + "a".repeat(32) + "/channels/" + "b".repeat(32) + "/messages",
    key: "local-inbox-sample", body: { content: "不可访问的原消息正文" } };
  await page.evaluate(write => localStorage.setItem("aw:v1:writes", JSON.stringify([write])), missing);
  await page.reload();
  await inboxButton.waitFor();
  await page.screenshot({ path: "missing-reopen.png", animations: "disabled" });
  const description = await inboxButton.getAttribute("aria-description");
  await inboxButton.click();
  const box = page.getByRole("dialog", { name: "收件箱" });
  await button("查看结果", box).waitFor();
  await page.screenshot({ path: "missing-inbox.png", animations: "disabled" });
  if (description !== "未读消息 0 条，待我处理 1 项") throw Error("一条原消息等待确认，收件箱却报告 " + description);
  if (!await box.getByRole("tab", { name: "待我处理" }).getByText("1").count() || (await box.innerText()).includes(missing.body.content)) {
    throw Error("收件箱待办总数不一致或泄漏原文");
  }
  await button("关闭收件箱", box).click();
  await box.waitFor({ state: "hidden" });
  await page.evaluate(() => localStorage.removeItem("aw:v1:writes"));
  await page.reload();
  const marker = page.getByText(/正在确认创建结果/);
  const names = ["发出前中断", "回执丢失"];
  const arrivals = new Map();
  let lookups = 0;
  await page.route("**/api/v1/projects", async route => {
    const request = route.request();
    if (request.method() !== "POST") return route.continue();
    const name = request.postDataJSON().name;
    const key = request.headers()["idempotency-key"];
    if (!key || !names.includes(name)) throw Error("缺少原请求或项目名称错误");
    const prior = arrivals.get(name);
    if (prior) {
      if (name !== names[0] || prior.key !== key || prior.body !== request.postData() || prior.retried) throw Error("重复创建或原请求已变化");
      prior.retried = true;
      return route.continue();
    }
    arrivals.set(name, { key, body: request.postData() });
    if (name === names[1] && !(await route.fetch()).ok()) throw Error("服务端创建失败");
    await route.fulfill({ status: 200, contentType: "application/json", body: "{" });
  });
  await page.route("**/api/v1/projects/receipt", async route => {
    const request = route.request();
    const original = arrivals.get(names[1]);
    if (!original || request.postData() !== original.body || request.headers()["idempotency-key"] !== original.key) {
      throw Error("查询未使用原请求");
    }
    lookups++;
    await route.continue();
  });
  for (const name of names) {
    await button("项目").click();
    await button("新建项目").click();
    const dialog = page.getByRole("dialog", { name: "新建空白项目" });
    await dialog.getByRole("textbox", { name: "项目名称" }).fill(name);
    await button("创建", dialog).click();
    await dialog.getByText(/写入结果未知/).waitFor();
    await button("创建", dialog).click();
    await dialog.getByText(/存在同名项目的待确认请求/).waitFor();
    await page.reload();
    await marker.waitFor();
    if (name === names[0]) {
      await button("收件箱").click();
      const inbox = page.getByRole("dialog", { name: "收件箱" });
      const row = inbox.getByRole("article", { name: /创建项目「发出前中断」/ });
      await button("重试原请求", row).click();
      await row.waitFor({ state: "hidden" });
      await button("关闭收件箱", inbox).click();
      await inbox.waitFor({ state: "hidden" });
    } else {
      await page.screenshot({ path: "project-pending.png", animations: "disabled" });
      await button("查看结果", page.locator("#project-list")).click();
    }
    await marker.waitFor({ state: "hidden" });
    await page.reload();
    await button("项目").waitFor();
    if (await marker.isVisible()) throw Error("刷新后仍有已核对的记录");
  }
  if (!arrivals.get(names[0])?.retried || arrivals.get(names[1])?.retried || lookups !== 1) throw Error("不符合预期的重试或查询次数");
  return "project-recovery-e2e passed";
}
