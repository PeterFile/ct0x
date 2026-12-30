async page => {
  page.setDefaultTimeout(15000);
  const button = (name, root = page) => root.getByRole("button", { name, exact: true });
  await page.setViewportSize({ width: 1440, height: 900 });
  const views = page.getByRole("group", { name: "会话导航" });
  await button("Bot", views).click();
  await button("林星", page.locator("#project-list")).click();
  const heading = page.getByRole("heading", { name: "十二月数据", exact: true });
  await heading.waitFor();
  if ((await heading.innerText()) !== "林星" || await heading.getAttribute("aria-description") !== "林星 · 月报项目") {
    throw Error("应显示 Bot 名称，并保留关联项目说明");
  }
  await page.screenshot({ path: "bind-1440.png", animations: "disabled" });
  await button("会话", views).click();
  const response = await page.request.get(new URL("/api/v1/direct-chats", page.url()).href);
  const { items: [chat] } = await response.json();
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
