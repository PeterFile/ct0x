async page => {
  const button = (name, root = page) => root.getByRole("button", { name, exact: true });
  const selected = async (name, lang) => {
    const active = page.getByRole("button", { name, exact: true, pressed: true });
    await active.waitFor();
    if (await page.locator("html").getAttribute("lang") !== lang) throw Error("文档语言与当前选择不符");
    if (await active.evaluate(el => el.scrollWidth > el.clientWidth)) throw Error("语言选项被截断");
  };
  await page.setViewportSize({ width: 1366, height: 844 });
  await button("工作区设置").click();
  await button("通用").click();
  await selected("简体中文", "zh-CN");
  const route = page.url();
  await button("English").click();
  await selected("English", "en-US");
  await page.getByRole("group", { name: "Interface language" }).waitFor();
  if (page.url() !== route) throw Error("切换语言改变了当前页面");
  await page.reload();
  await selected("English", "en-US");
  await button("Large").click();
  await button("Models and accounts").click();
  await button("Add service").waitFor();
  await page.setViewportSize({ width: 312, height: 675 });
  const switcher = page.locator(".settings-switch");
  const navigation = page.getByRole("navigation", { name: "Workspace navigation" });
  const checkHeader = async () => {
    const title = await switcher.boundingBox();
    const action = await page.locator(".settings-actions button").first().boundingBox();
    if (!title || !action || title.x + title.width > action.x && title.y + title.height > action.y) {
      throw Error("放大后标题和操作重叠");
    }
  };
  await checkHeader();
  await switcher.click();
  await button("Usage analytics", navigation).click();
  await button("Manage spending limits").waitFor();
  await checkHeader();
  if (await button("Last 30 days").evaluate(el => el.scrollWidth > el.clientWidth + 1)) throw Error("日期选项被截断");
  await button("Back to workspace").click();
  await button("Workspace settings").click();
  await page.setViewportSize({ width: 390, height: 844 });
  await page.locator(".settings-switch").click();
  await button("General", page.getByRole("navigation", { name: "Workspace navigation" })).click();
  await button("简体中文").click();
  await selected("简体中文", "zh-CN");
  await page.reload();
  await selected("简体中文", "zh-CN");
  await page.getByRole("heading", { name: "通用" }).waitFor();
  await button("返回工作区").click();
  await button("工作区设置").waitFor();
  return "language-e2e passed";
}
