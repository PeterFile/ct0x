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
  await send("记住，不要私下联系其他 Bot，先问我");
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
  const source = before.items[0];
  const pending = await page.evaluate(async id => (await fetch("/api/v1/direct-chats/" + id + "/activity")).json(), source.id);
  if (pending.handoffs?.length !== 1 || pending.handoffs[0].content !== "检查三月报表" || pending.handoffs[0].blocked) {
    throw Error("先问策略没有绑定这次实际交接");
  }
  const request = pending.handoffs[0];
  const confirm = button("仅这一次", approval);
  await confirm.click({ trial: true });
  await capture("approval", confirm);
  await page.setViewportSize({ width: 390, height: 844 });
  await confirm.click({ trial: true });
  await capture("approval-mobile", confirm);
  await confirm.click();
  const report = chat.getByRole("article").filter({ hasText: "三月报表有两行缺日期" });
  await report.getByText("三月报表有两行缺日期", { exact: true }).waitFor();
  await report.getByText("小圆", { exact: true }).waitFor();
  await report.getByText("发给小圆：检查三月报表", { exact: true }).waitFor();
  const event = chat.getByText("收到 小圆 的回复", { exact: true });
  if (!await event.evaluate(node => {
    const row = node.closest("article[data-system]");
    const body = node.closest(".message-body");
    if (!row || !body || getComputedStyle(body).textAlign !== "center") return false;
    const a = row.getBoundingClientRect();
    const b = body.getBoundingClientRect();
    return Math.abs(a.left + a.right - b.left - b.right) < 3;
  })) throw Error("交接事件未居中");
  const portrait = async node => node.evaluate(el => ({ shape: el.getAttribute("data-shape"), fill: el.getAttribute("fill") }));
  const author = report.locator(".message-heading");
  const shown = await portrait(author.locator("svg.avatar-art"));
  if (shown.shape !== "leaf" || await author.locator("strong").getAttribute("data-member-tint") !== "cyan") {
    throw Error("原聊没有使用实际收件 Bot 的头像和姓名颜色");
  }
  await capture("returned-mobile", author);
  const receipt = await page.evaluate(async ({ source, request }) => {
    const read = async suffix => (await fetch("/api/v1/direct-chats" + suffix)).json();
    const target = (await read("")).items.find(c => c.handoff && c.bot_id === request.recipient_id);
    if (!target || !request.recipient_id || source.bot_id === request.recipient_id) throw Error("交接双方身份不符");
    const reports = (await read("/" + source.id + "/messages")).items.filter(m => m.reply_to_message_id === request.id);
    const replies = (await read("/" + target.id + "/messages")).items.filter(m => m.source_kind === "member");
    if (reports.length !== 1 || replies.length !== 1 || reports[0].sender_id !== target.bot_id ||
        replies[0].sender_id !== target.bot_id || reports[0].content !== replies[0].content) throw Error("回报与收件会话不符");
    const { bots } = await (await fetch("/api/v1/conversations")).json();
    const origin = bots.find(bot => bot.id === source.bot_id);
    const peer = bots.find(bot => bot.id === target.bot_id);
    if (!origin?.primary || origin.primary_chat_id !== source.id || !peer || peer.primary_chat_id || peer.primary) {
      throw Error("交接改变了工作区主 Bot 或收件人主聊");
    }
    return { sender: source.bot_id, recipient: request.recipient_id, delivery: target.id, reply: replies[0].sender_id, report: reports[0].sender_id };
  }, { source, request });
  await page.setViewportSize({ width: 1440, height: 900 });
  await send("告诉我结论");
  await chat.getByText("请补上两处日期", { exact: true }).waitFor();
  await capture("returned", composer);
  await send("你这次调用了哪些记忆？");
  const references = chat.getByRole("region", { name: "本轮记忆来源" });
  await references.getByText("MEMORY.md · 周五核对蓝表", { exact: true }).waitFor();
  if ((await references.innerText()).includes("只在接收方主聊使用")) throw Error("显示了收件人的保密记忆");
  await capture("memory", button("关闭", references));
  await button("关闭", references).click();
  await button("会话", nav).click();
  await button(/^私聊 交接 · 小云/, list).click();
  await chat.getByText("此交接会话仅供核对，请在原私聊继续。").waitFor();
  await chat.getByText("三月报表有两行缺日期", { exact: true }).waitFor();
  if (await composer.count() || await chat.getByText(/四月报表/).count()) throw Error("交接会话可写或串入了另一次任务");
  const received = await portrait(page.locator(".direct-heading svg.avatar-art"));
  if (shown.shape !== received.shape || shown.fill !== received.fill) throw Error("收件人头像与原聊回报不一致");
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
  return { result: "bot-handoff-e2e passed", receipt, shown, received };
}
