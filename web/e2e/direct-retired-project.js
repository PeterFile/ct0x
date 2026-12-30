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
  const panel = page.getByRole("complementary", { name: "Bot 详情" });
  await button("Bot 侧栏").click();
  await panel.getByRole("tab", { name: "资料库" }).click();
  await panel.getByText("记忆", { exact: true }).click();
  await panel.getByText("内部里程碑", { exact: true }).waitFor();
  await button("项目", tree).click();
  await button("查看「临时月报」的产物", tree).click();
  const artifacts = page.getByRole("dialog", { name: "项目产物" });
  await button("关闭产物", artifacts).click();
  await artifacts.waitFor({ state: "detached" });
  await button("返回会话", tree).click();
  await panel.getByText("内部里程碑", { exact: true }).waitFor();
  const original = page.url();
  const settings = await page.context().newPage();
  await settings.setViewportSize({ width: 1440, height: 900 });
  await settings.goto(new URL(original).origin);
  const projects = settings.locator("#project-list");
  await button("项目", projects).click();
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
  await panel.getByText("此私聊仅保留历史记录。", { exact: true }).waitFor();
  if (await panel.getByRole("tab").count() || await button("新建计划", panel).count() ||
      await panel.getByText("内部里程碑", { exact: true }).count()) throw Error("已删除项目仍能操作计划或读取旧记忆");
  await page.screenshot({ path: "retired-panel-1440.png", animations: "disabled" });
  await button("关闭详情", panel).click();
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
  await button("展开侧栏").click();
  await chat("未关联笔记").click();
  await composer.fill("只用公开资料");
  await composer.press("Enter");
  await page.getByText("只查公开资料。", { exact: true }).first().waitFor();
  return "direct-retired-project-e2e passed";
}
