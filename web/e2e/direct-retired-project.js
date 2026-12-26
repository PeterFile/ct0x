async page => {
  page.setDefaultTimeout(15000);
  const button = (name, root = page) => root.getByRole("button", { name, exact: typeof name === "string" });
  const tree = page.locator("#project-list");
  const chat = title => button(new RegExp("^私聊 " + title), tree);
  const composer = page.getByRole("textbox", { name: "消息", exact: true });
  const readOnly = page.getByText(/此私聊仅保留只读历史/);
  await page.setViewportSize({ width: 1440, height: 900 });
  await chat("月报核对").click();
  await page.getByText("表格的日期列已经核对。", { exact: true }).first().waitFor();
  await composer.fill("这段草稿不应发送");
  const original = page.url();
  const settings = await page.context().newPage();
  await settings.setViewportSize({ width: 1440, height: 900 });
  await settings.goto(new URL(original).origin);
  const projects = settings.locator("#project-list");
  await button("临时月报", projects).click();
  await button("管理项目 临时月报", projects).click();
  await button("永久删除项目", settings).click();
  const modal = settings.getByRole("dialog", { name: "永久删除项目" });
  if (!(await modal.innerText()).includes("只读")) throw Error("删除确认没有说明关联私聊的保留方式");
  await modal.getByRole("textbox", { name: "输入名称 临时月报 确认" }).fill("临时月报");
  await settings.screenshot({ path: "remove-1440.png", animations: "disabled" });
  const [removed] = await Promise.all([
    settings.waitForResponse(r => r.request().method() === "DELETE" && /\/projects\/[^/]+$/.test(new URL(r.url()).pathname)),
    button("确认永久删除", modal).click(),
  ]);
  if (!removed.ok()) throw Error("删除临时项目失败 " + removed.status());
  await settings.close();
  await page.bringToFront();
  await readOnly.waitFor();
  await chat("月报核对").filter({ hasText: "只读" }).waitFor();
  for (const width of [1440, 390]) {
    if (width === 390) {
      await page.setViewportSize({ width: 390, height: 844 });
      await page.reload();
    }
    await readOnly.waitFor();
    await page.getByText("表格的日期列已经核对。", { exact: true }).first().waitFor();
    const file = page.getByText("海棠.csv", { exact: true }).first();
    await file.waitFor();
    const active = await file.evaluate(node => !!node.closest("a[href],button:not([disabled]),[role=button]"));
    if (active || await composer.count() || await button("添加附件").count()) throw Error("只读历史仍有文件或发送入口");
    if (page.url() !== original) throw Error("刷新后偏离原私聊");
    if (await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)) throw Error("只读历史横向溢出");
    await page.screenshot({ path: "read-only-" + width + ".png", animations: "disabled" });
  }
  await button("返回私聊和项目列表").click();
  await chat("未关联笔记").click();
  await composer.fill("只用公开资料");
  await composer.press("Enter");
  await page.getByText("只查公开资料。", { exact: true }).first().waitFor();
  return "direct-retired-project-e2e passed";
}
