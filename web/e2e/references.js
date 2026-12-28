async page => {
  await page.setViewportSize({ width: 1366, height: 820 });
  const button = name => page.getByRole("button", { name, exact: true });
  await button("项目").click();
  await button("群").click();
  const message = page.getByRole("textbox", { name: "消息", exact: true });
  await message.fill("只讨论这项工作的背景");
  const openReference = async () => {
    await button("添加附件或引用文件、任务").click();
    await page.getByRole("menuitem", { name: "引用文件或任务", exact: true }).click();
  };
  await openReference();
  const shaded = await page.getByRole("dialog", { name: "引用文件或任务" }).evaluate(dialog => {
    const { backgroundColor, backdropFilter } = getComputedStyle(dialog, "::backdrop");
    return dialog.matches(":modal") && backdropFilter === "none" && backgroundColor !== "transparent" && !backgroundColor.endsWith(", 0)");
  });
  if (!shaded) throw Error("引用弹窗应显示无模糊的遮罩");
  if (!await page.getByRole("searchbox", { name: "搜索项目文件" }).evaluate(node => node === document.activeElement)) throw Error("文件搜索未获焦点");
  await page.getByRole("searchbox", { name: "搜索项目文件" }).fill("导出");
  await button("项目原目录 docs/导出.md").click();
  if (!await message.evaluate(node => node === document.activeElement)) throw Error("引用后未回正文");
  await button("移除引用 项目原目录 docs/导出.md").click();
  await openReference();
  await button("项目原目录 docs/导出.md").click();
  await openReference();
  await page.keyboard.press("Shift+Tab");
  const files = page.getByRole("tab", { name: "项目文件", selected: true });
  if (!await files.evaluate(node => node === document.activeElement)) throw Error("未从文件搜索返回来源标签");
  await page.keyboard.press("ArrowRight");
  if (!await page.getByRole("tab", { name: "历史任务" }).evaluate(node => node === document.activeElement)) throw Error("方向键未聚焦历史任务");
  await files.waitFor();
  await page.keyboard.press("Enter");
  if (!await page.getByRole("searchbox", { name: "搜索历史任务" }).evaluate(node => node === document.activeElement)) throw Error("任务搜索未获焦点");
  await button("显示编号").click();
  await button("收起编号").click();
  await page.getByRole("searchbox", { name: "搜索历史任务" }).fill("CSV");
  await page.getByRole("dialog").getByRole("button", { name: /旧版 CSV/ }).click();
  await page.reload();
  await button("移除引用 任务 旧版 CSV").waitFor();
  await button("移除引用 项目原目录 docs/导出.md").waitFor();
  await page.screenshot({ path: "references.png" });
  const sent = page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/messages") && response.request().method() === "POST");
  await button("发送").click();
  const response = await sent;
  const body = response.request().postDataJSON();
  if (!response.ok() || body.task_id || body.subarea_id || body.references?.length !== 2 || body.content !== "只讨论这项工作的背景") throw Error("引用改变了消息位置、原话或执行目标");
  await page.getByRole("article").filter({ hasText: body.content }).getByText("项目原目录 docs/导出.md").waitFor();
  return "references-e2e passed";
}
