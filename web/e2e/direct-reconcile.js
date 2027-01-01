async page => {
  page.setDefaultTimeout(15000);
  const button = (name, root = page) => root.getByRole("button", { name, exact: typeof name === "string" });
  await page.setViewportSize({ width: 1440, height: 900 });
  await button(/^私聊 周报排版/, page.locator("#project-list")).click();
  const review = button("核对私聊执行");
  const dialog = page.getByRole("dialog", { name: "核对私聊执行", exact: true });
  const confirm = button("确认标记为失败", dialog);
  const composer = page.getByRole("textbox", { name: "消息", exact: true });
  await composer.fill("试试新格式");
  await review.click();
  await dialog.waitFor();
  if (!(await button("取消", dialog).evaluate(node => node === document.activeElement))) throw Error("未优先聚焦取消");
  await page.screenshot({ path: "reconcile-1440.png", animations: "disabled" });
  const activity = "**/direct-chats/*/activity";
  let release;
  const hold = new Promise(resolve => { release = resolve; });
  await page.route(activity, async route => { await hold; await route.continue(); }, { times: 1 });
  await Promise.all([
    page.waitForRequest(activity),
    page.evaluate(() => window.dispatchEvent(new Event("online"))),
  ]);
  if (!await confirm.isDisabled()) throw Error("刷新私聊时仍能提交核对");
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "hidden" });
  if (!(await review.evaluate(node => node === document.activeElement))) throw Error("退出核对后焦点丢失");
  if (!await review.isDisabled()) throw Error("刷新私聊时仍能开始核对");
  for (const key of ["Enter", "Space"]) {
    await page.keyboard.press(key);
    if (await dialog.isVisible()) throw Error("刷新时键盘重新打开了核对弹窗");
  }
  await review.click({ force: true });
  if (await dialog.isVisible()) throw Error("刷新时点击重新打开了核对弹窗");
  release();
  await page.setViewportSize({ width: 390, height: 844 });
  await review.click();
  await confirm.scrollIntoViewIfNeeded();
  if (!await confirm.evaluate(node => {
    const r = node.getBoundingClientRect();
    return node.contains(document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2)) &&
      document.documentElement.scrollWidth <= innerWidth && !document.body.innerText.includes("private-receipt");
  })) throw Error("核对操作不可用或泄露了回执");
  await page.screenshot({ path: "reconcile-390.png", animations: "disabled" });
  const [result] = await Promise.all([
    page.waitForResponse(r => new URL(r.url()).pathname.endsWith("/reconcile") && r.request().method() === "POST"),
    confirm.click(),
  ]);
  if (!result.ok()) throw Error("核对失败 " + result.status());
  const receipt = await result.json();
  if (!receipt.turn_id || receipt.turn_id !== result.request().postDataJSON().turn_id || receipt.state !== "failed") throw Error("回执不匹配");
  await dialog.waitFor({ state: "hidden" });
  await review.waitFor({ state: "hidden" });
  if ((await composer.inputValue()) !== "试试新格式") throw Error("核对丢失了草稿");
  await composer.press("Enter");
  await page.getByText("已收到", { exact: true }).first().waitFor();
  await page.reload();
  const history = page.getByRole("region", { name: "消息时间线" });
  const notice = history.getByText(/已确认工作中断/).first();
  await notice.waitFor();
  if (!await notice.evaluate(node => {
    const list = node.closest('[role="region"]').getBoundingClientRect();
    const body = node.getBoundingClientRect();
    return Math.abs(body.left + body.width / 2 - list.left - list.width / 2) < 1;
  })) throw Error("私聊系统通知没有居中");
  await page.getByText("已收到", { exact: true }).first().waitFor();
  await page.screenshot({ path: "recovered-390.png", animations: "disabled" });
  return "direct-reconcile-e2e passed";
}
