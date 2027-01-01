async page => {
  page.setDefaultTimeout(15000);
  const button = (area, name) => area.getByRole("button", { name, exact: true });
  await page.setViewportSize({ width: 1440, height: 900 });
  await button(page.getByRole("group", { name: "会话导航" }), "Bot").click();
  await button(page.locator("#project-list"), "总管").click();
  const chat = page.locator("#channel-chat");
  const report = chat.getByRole("article").filter({ hasText: "名单已核对，暂缺一项" });
  const author = button(report, "查看 Bot 小月");
  await author.locator('svg.avatar-art[data-shape="leaf"]').waitFor();
  if (await author.locator("strong").getAttribute("data-member-tint") !== "cyan") throw Error("没有使用实际回报人的头像与颜色");
  for (const text of ["@小圆：核对名单", "已发消息给 小圆", "收到 小圆 的回复"]) {
    const message = chat.getByRole("article").filter({ hasText: text });
    await message.first().waitFor();
    if (await button(message, "查看 Bot 小圆").count() || await button(message, "与小圆私聊").count()) throw Error("旧记录被链接到接管原名的 Bot");
  }
  const receipt = await page.evaluate(async () => {
    const { bots } = await (await fetch("/api/v1/conversations")).json();
    const source = bots.find(b => b.name === "总管")?.primary_chat_id;
    const original = bots.find(b => b.name === "小月");
    const replacement = bots.find(b => b.name === "小圆");
    if (!source || !original || !replacement || original.id === replacement.id) throw Error("缺少收件人或旧名接管者");
    const history = await (await fetch("/api/v1/direct-chats/" + source + "/messages")).json();
    const request = history.items.find(m => m.handoff_request);
    const replies = history.items.filter(m => m.reply_to_message_id === request?.id);
    if (request?.content !== "@小圆：核对名单" || replies.length !== 1 || replies[0].sender_id !== original.id) throw Error("原申请与真实回报身份不符");
    return { source, original: original.id, replacement: replacement.id, request: request.id };
  });
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await author.scrollIntoViewIfNeeded();
    if (!await author.evaluate(el => {
      const rect = el.getBoundingClientRect();
      return rect.left >= 0 && rect.right <= innerWidth && rect.top >= 0 && rect.bottom <= innerHeight &&
        el.contains(document.elementFromPoint(rect.left + rect.width / 2, rect.top + rect.height / 2)) && document.documentElement.scrollWidth <= innerWidth;
    })) throw Error("回报作者入口溢出或被遮挡");
    await page.screenshot({ path: "report-" + width + ".png", animations: "disabled" });
  }
  await author.click();
  await page.setViewportSize({ width: 1440, height: 900 });
  const profile = page.getByRole("region", { name: "Bot 工作区" });
  const field = name => profile.getByRole("textbox", { name, exact: true }).inputValue();
  if (await field("名称") !== "小月" || await field("角色") !== "原收件人校对名单") throw Error("打开的资料不属于原收件人");
  await page.screenshot({ path: "profile.png", animations: "disabled" });
  return { result: "bot-handoff-author-e2e passed", receipt };
}
