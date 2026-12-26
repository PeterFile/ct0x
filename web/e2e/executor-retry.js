async page => {
  page.setDefaultTimeout(15000);
  const button = (name, root = page) => root.getByRole("button", { name, exact: typeof name === "string" });
  await page.setViewportSize({ width: 1440, height: 900 });
  await button("测试").click();
  await button("群").click();
  await button("子区").click();
  await button(/请修改文件并发布结果/, page.getByRole("dialog", { name: "子区", exact: true })).click();
  await button("详情", page.getByRole("region", { name: "当前子区" })).click();
  const detail = page.getByRole("region", { name: "任务详情" });
  const retry = button("重试切换", detail);
  await retry.waitFor();
  if (!(await detail.innerText()).includes("pro")) throw Error("未标明原目标模型");
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await retry.scrollIntoViewIfNeeded();
    const fits = await retry.evaluate(node => {
      const r = node.getBoundingClientRect();
      return document.documentElement.scrollWidth <= innerWidth && node.contains(document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2));
    });
    await page.screenshot({ path: "retry-" + width + ".png", animations: "disabled" });
    if (!fits) throw Error("重试切换操作被遮挡");
  }
  const [response] = await Promise.all([
    page.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname.endsWith("/attempts")),
    retry.click(),
  ]);
  const body = response.request().postDataJSON();
  if (!response.ok() || !body.switch_id || !body.active_attempt_id) throw Error("重试没有绑定当前切换与未启动的尝试");
  await retry.waitFor({ state: "hidden" });
  return "executor-retry-e2e passed";
}
