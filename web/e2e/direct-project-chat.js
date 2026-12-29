async page => {
  page.setDefaultTimeout(15000);
  const button = (name, root = page) => root.getByRole("button", { name, exact: true });
  await page.setViewportSize({ width: 1440, height: 900 });
  await button("Bot", page.getByRole("group", { name: "会话导航" })).click();
  await button("新建私聊").click();
  const modal = page.getByRole("dialog", { name: "新建私聊" });
  await button("林星", modal).click();
  await modal.getByLabel("私聊名称", { exact: true }).fill("十二月数据");
  await modal.getByRole("combobox", { name: "关联项目", exact: true }).selectOption({ label: "月报项目" });
  await modal.getByText(/不会授予项目写入权限/).waitFor();
  await page.screenshot({ path: "bind-1440.png", animations: "disabled" });
  const [response] = await Promise.all([
    page.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname.endsWith("/direct-chats")),
    button("开始私聊", modal).click(),
  ]);
  const chat = await response.json();
  if (!response.ok() || !chat.project_id || chat.project_name !== "月报项目") throw Error("项目绑定不符");
  const recent = page.getByRole("region", { name: "最近会话", exact: true });
  const titleLeft = name => recent.getByText(name, { exact: true }).evaluate(node => node.getBoundingClientRect().left);
  const channelLeft = await titleLeft("会议资料");
  if (await titleLeft("十二月数据") !== channelLeft) throw Error("私聊与频道的标题未左对齐");
  if (await page.getByRole("region", { name: "置顶", exact: true }).count()) throw Error("空置顶分组仍占用侧栏");
  const field = page.getByRole("textbox", { name: "消息", exact: true });
  await field.fill("这份报表怎么汇总？");
  await field.press("Enter");
  await page.getByText("按自然月汇总，日期用中文。", { exact: true }).first().waitFor();
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await field.scrollIntoViewIfNeeded();
    if (await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)) throw Error("私聊页面横向溢出");
    await page.screenshot({ path: "bound-" + width + ".png", animations: "disabled" });
  }
  return "direct-project-chat-e2e passed";
}
