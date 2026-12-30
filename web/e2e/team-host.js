async page => {
  page.setDefaultTimeout(15000);
  const capture = async (name, width, control) => {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await control.scrollIntoViewIfNeeded();
    const issue = await control.evaluate(async node => {
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
      const bounds = node.getBoundingClientRect();
      const center = document.elementFromPoint(bounds.left + bounds.width / 2, bounds.top + bounds.height / 2);
      if (document.documentElement.scrollWidth > innerWidth) return "页面横向溢出";
      if (!node.contains(center)) return "控件被遮挡";
      if (bounds.left < 0 || bounds.right > innerWidth) return "控件超出页面";
    });
    await page.screenshot({ path: name + "-" + width + ".png", animations: "disabled" });
    if (issue) throw Error(name + " " + issue);
  };
  const directory = page.getByRole("button", { name: "选择团队 Bot" });
  const panel = page.getByRole("dialog", { name: "选择团队 Bot" });
  const assistant = panel.getByRole("button", { name: "项目助理" });
  const heading = page.getByRole("heading", { name: "项目助理" });
  await page.getByText("团队专用主机", { exact: true }).waitFor();
  await page.getByText(/获准设备共享整个工作区，包括所有 Bot 和私聊记录/).waitFor();
  await page.getByText("暂无会话", { exact: true }).waitFor();
  for (const width of [1440, 390]) {
    await capture("directory", width, directory);
    await directory.click();
    await capture("picker", width, assistant);
    await assistant.click();
    await panel.waitFor({ state: "hidden" });
    await heading.waitFor();
    const composer = page.getByRole("textbox", { name: "消息内容" });
    await capture("primary", width, composer);
    if (!(await composer.isEnabled())) throw Error("可操作设备没有进入可用的主会话");
    await page.getByRole("button", { name: "返回会话列表" }).click();
    await heading.waitFor({ state: "hidden" });
    if (await page.getByRole("navigation").getByRole("button", { name: /项目助理/ }).count() !== 1) {
      throw Error("同一团队 Bot 的主会话不唯一");
    }
  }
  await page.getByRole("button", { name: "切换主机" }).click();
  await page.getByRole("heading", { name: "连接主机" }).waitFor();
  if (await directory.count() || await page.getByText("项目助理").count()) throw Error("切换主机后仍显示原团队目录");
  return "team-host-e2e passed";
}
