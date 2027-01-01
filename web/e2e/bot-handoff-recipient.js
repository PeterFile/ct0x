async page => {
  page.setDefaultTimeout(15000);
  const button = (name, area = page) => area.getByRole("button", { name, exact: true });
  await page.setViewportSize({ width: 1440, height: 900 });
  await button("Bot", page.getByRole("group", { name: "会话导航" })).click();
  await button("小云", page.locator("#project-list")).click();
  const chat = page.locator("#channel-chat");
  const composer = chat.getByRole("textbox", { name: "消息", exact: true });
  await composer.fill("@Yuan Chen: Check this list: March");
  await composer.press("Enter");
  const approval = chat.getByRole("group", { name: "确认交接" });
  await approval.getByText("发送给 Yuan Chen？", { exact: true }).waitFor();
  await approval.getByText("Check this list: March", { exact: true }).waitFor();
  const receipt = await page.evaluate(async () => {
    const chats = await (await fetch("/api/v1/direct-chats")).json();
    const { bots } = await (await fetch("/api/v1/conversations")).json();
    const short = bots.find(b => b.name === "Yuan");
    const long = bots.find(b => b.name === "Yuan Chen");
    if (chats.items.length !== 1 || !short || !long || short.id === long.id) throw Error("审批前产生了收件会话或目录不完整");
    const source = chats.items[0].id;
    const activity = await (await fetch("/api/v1/direct-chats/" + source + "/activity")).json();
    const pending = activity.handoffs;
    if (pending?.length !== 1 || pending[0].recipient_id !== long.id || pending[0].blocked ||
      pending[0].content !== "Check this list: March") throw Error("审批未保留完整收件人和正文");
    return { source, short: short.id, long: long.id, request: pending[0].id };
  });
  await page.setViewportSize({ width: 390, height: 844 });
  const confirm = button("仅这一次", approval);
  await confirm.scrollIntoViewIfNeeded();
  if (!await confirm.isEnabled() || !await confirm.evaluate(el => {
    const rect = el.getBoundingClientRect();
    return rect.left >= 0 && rect.right <= innerWidth && rect.top >= 0 && rect.bottom <= innerHeight &&
      el.contains(document.elementFromPoint(rect.left + rect.width / 2, rect.top + rect.height / 2)) && document.documentElement.scrollWidth <= innerWidth;
  })) throw Error("审批控件不可用或被遮挡");
  await page.screenshot({ path: "approval-mobile.png", animations: "disabled" });
  await page.setViewportSize({ width: 1440, height: 900 });
  await button("工作区设置").click();
  await page.getByRole("searchbox", { name: "查找设置项" }).fill("互发消息");
  await button("通用设置").click();
  await page.getByText("在私聊中交接", { exact: true }).click();
  await page.getByText(/请在完整的 Bot 名称后加冒号/).waitFor();
  await button("English").click();
  await page.getByRole("switch", { name: "Messaging between Bots" }).waitFor();
  const example = page.getByText("Enter “@Yuan Chen: Check this list”. Replace “Yuan Chen” with the Bot’s full name, including any spaces. Only the specified text is sent. The result comes back to the original chat.", { exact: true });
  if (!await example.isVisible()) await page.getByText("Hand off work in a private chat", { exact: true }).click();
  await example.waitFor();
  await page.setViewportSize({ width: 390, height: 844 });
  await example.scrollIntoViewIfNeeded();
  if (!await example.evaluate(el => el.getBoundingClientRect().right <= innerWidth && document.documentElement.scrollWidth <= innerWidth)) {
    throw Error("英文姓名示例超出手机界面");
  }
  await page.screenshot({ path: "example-mobile.png", animations: "disabled" });
  return { result: "bot-handoff-recipient-e2e passed", receipt };
}
