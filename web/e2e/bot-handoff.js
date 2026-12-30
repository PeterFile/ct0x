async page => {
  page.setDefaultTimeout(15000);
  const button = (name, area = page) => area.getByRole("button", { name, exact: typeof name === "string" });
  const nav = page.getByRole("group", { name: "会话导航" });
  const list = page.locator("#project-list");
  const chat = page.locator("#channel-chat");
  const composer = chat.getByRole("textbox", { name: "消息", exact: true });
  const send = async text => {
    await composer.fill(text);
    await composer.press("Enter");
  };
  const capture = async (name, target) => {
    await target.scrollIntoViewIfNeeded();
    if (!await target.evaluate(el => {
      const rect = el.getBoundingClientRect();
      return rect.left >= 0 && rect.right <= innerWidth && rect.top >= 0 && rect.bottom <= innerHeight &&
        el.contains(document.elementFromPoint(rect.left + rect.width / 2, rect.top + rect.height / 2)) &&
        document.documentElement.scrollWidth <= innerWidth;
    })) throw Error("交接控件被遮挡 " + name);
    await page.screenshot({ path: name + ".png", animations: "disabled" });
  };
  await page.setViewportSize({ width: 1440, height: 900 });
  await button("Bot", nav).click();
  await button("小云", list).click();
  await send("不要私下联系其他 Bot，先问我");
  await chat.getByText(/已记住，小云 联系其他 Bot 前会先问你/).waitFor();
  await send("@小圆 检查四月报表");
  const approval = chat.getByRole("group", { name: "确认交接" });
  await approval.getByText("检查四月报表", { exact: true }).waitFor();
  await button("取消交接", approval).click();
  await chat.getByText(/已取消发给 小圆 的消息/).waitFor();
  await approval.waitFor({ state: "hidden" });
  const before = await page.evaluate(async () => (await fetch("/api/v1/direct-chats")).json());
  if (before.items.length !== 1) throw Error("未确认的交接已创建收件会话");
  await send("发给小圆：检查三月报表");
  await approval.getByText("检查三月报表", { exact: true }).waitFor();
  const confirm = button("仅这一次", approval);
  await capture("approval", confirm);
  await page.setViewportSize({ width: 390, height: 844 });
  await capture("approval-mobile", confirm);
  await confirm.click();
  const report = chat.getByRole("article").filter({ hasText: "三月报表有两行缺日期" });
  await report.getByText("三月报表有两行缺日期", { exact: true }).waitFor();
  await report.getByText("小圆", { exact: true }).waitFor();
  await report.getByText("发给小圆：检查三月报表", { exact: true }).waitFor();
  await page.setViewportSize({ width: 1440, height: 900 });
  await send("告诉我结论");
  await chat.getByText("请补上两处日期", { exact: true }).waitFor();
  await capture("returned", composer);
  await button("会话", nav).click();
  await button(/^私聊 交接 · 小云/, list).click();
  await chat.getByText("此交接会话仅供核对，请在原私聊继续。").waitFor();
  if (await composer.count() || await chat.getByText(/四月报表/).count()) throw Error("交接会话可写或串入了另一次任务");
  await page.screenshot({ path: "recipient.png", animations: "disabled" });
  await button("工作区设置").click();
  const search = page.getByRole("searchbox", { name: "查找设置项" });
  await search.fill("互发消息");
  await button("通用设置").click();
  await page.getByRole("group", { name: "界面语言" }).waitFor();
  await page.getByText("在私聊中交接", { exact: true }).click();
  await page.getByText(/只交接指定的文字，结果会回到原私聊/).waitFor();
  const toggle = page.getByRole("switch", { name: "Bot 间互发消息" });
  await page.getByRole("switch", { name: "Bot 间互发消息", checked: true }).waitFor();
  await toggle.click();
  await page.getByRole("switch", { name: "Bot 间互发消息", checked: false }).waitFor();
  await page.reload();
  await page.getByRole("switch", { name: "Bot 间互发消息", checked: false }).waitFor();
  await capture("workspace", toggle);
  await page.setViewportSize({ width: 390, height: 844 });
  await button("English").click();
  const english = page.getByRole("switch", { name: "Messaging between Bots", checked: false });
  await english.waitFor();
  await capture("workspace-mobile", english);
  await button("简体中文").click();
  await page.getByRole("switch", { name: "Bot 间互发消息", checked: false }).waitFor();
  return "bot-handoff-e2e passed";
}
