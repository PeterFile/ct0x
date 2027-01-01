async page => {
  page.setDefaultTimeout(15000);
  const writes = [];
  const errors = [];
  page.on("pageerror", e => errors.push(e.name));
  page.on("request", r => {
    const path = new URL(r.url()).pathname;
    if (r.method() === "POST" && /\/(messages|direct-chats|handoffs|team-plans)(\/|$)/.test(path) && !path.endsWith("/read")) writes.push(path);
  });
  const button = (area, name) => area.getByRole("button", { name, exact: true });
  await page.setViewportSize({ width: 1440, height: 900 });
  await button(page.getByRole("group", { name: "会话导航" }), "Bot").click();
  await button(page.locator("#project-list"), "总管").click();
  const timeline = page.getByRole("region", { name: "消息时间线", exact: true });
  const short = "星🌙", long = "星🌙助理";
  const system = text => timeline.locator("article[data-system]").filter({ hasText: text });
  const created = timeline.locator("article").filter({ hasText: "已创建 Bot 星🌙、星🌙助理。" });
  const report = timeline.locator("article").filter({ hasText: "本次校对只需补齐日期" });
  const who = (area, name) => button(area, "查看 Bot " + name);
  const final = system("收到 星🌙助理 的回复");
  const proof = await page.evaluate(async () => {
    const response = await fetch("/api/v1/conversations");
    if (!response.ok) throw Error("读取名册失败");
    const { bots } = await response.json();
    const source = bots.find(b => b.name === "总管")?.primary_chat_id;
    const peer = bots.find(b => b.name === "星🌙助理")?.id;
    const history = await (await fetch("/api/v1/direct-chats/" + source + "/messages")).json();
    const original = history.items.find(m => m.handoff_request);
    const replies = history.items.filter(m => m.reply_to_message_id === original?.id);
    if (!source || !peer || !original?.id || replies.length !== 1 || replies[0].sender_id !== peer) throw Error("真实收件人与唯一回报不符");
    if (!replies[0].id) throw Error("缺少唯一回报的消息 ID");
    return { source, peer, message: original.id, reply: replies[0].id };
  });
  for (const width of [1440, 390]) {
    if (width === 390) await page.reload();
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    const body = created.locator(".message-body > .chat-markdown");
    for (const name of [short, long]) await who(body, name).waitFor();
    if (await body.locator(".chat-bot-link").count() !== 2) throw Error("建队正文的身份入口不唯一");
    for (const row of [system("等待你确认是否发给 星🌙助理"), system("已发消息给 星🌙助理"), final]) {
      await who(row, long).locator("svg.avatar-art").waitFor();
      if (await row.locator(".chat-bot-link").count() !== 1) throw Error("通知绑定了多余的姓名");
    }
    const author = who(report, long);
    await author.locator(".message-heading").waitFor();
    if (await author.evaluate(el => el.closest("article")?.dataset.message) !== proof.reply) throw Error("头像与回报消息不符");
    const request = timeline.locator('article[data-message="' + proof.message + '"]');
    await request.waitFor();
    if (await who(request, short).count() || await who(request, long).count() > 1) throw Error("交接正文里的同名文字获得了额外链接");
    for (const name of [short, long]) {
      if (await button(request, "与" + name + "私聊").count()) throw Error("原交接正文出现了私聊入口");
    }
    const target = who(final, long);
    await target.scrollIntoViewIfNeeded();
    if (!await target.evaluate(el => {
      const r = el.getBoundingClientRect();
      return el.contains(document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2)) &&
        r.left >= 0 && r.right <= innerWidth && document.documentElement.scrollWidth <= innerWidth &&
        getComputedStyle(el.closest(".message-body")).textAlign === "center";
    })) throw Error("回报姓名遮挡、出界或平台事件未居中");
    await page.screenshot({ path: "identity-" + width + ".png", animations: "disabled" });
  }
  await who(final, long).click();
  await page.setViewportSize({ width: 1440, height: 900 });
  const profile = page.getByRole("region", { name: "Bot 工作区" });
  if (await profile.getByRole("textbox", { name: "名称", exact: true }).inputValue() !== long) throw Error("打开了错误的 Bot 资料");
  const params = new URLSearchParams(new URL(page.url()).hash.slice(4));
  if (params.get("bot") !== proof.peer || params.get("direct") !== proof.source || writes.length || errors.length) throw Error("实际身份、原会话、写入或控制台检查失败");
  await page.screenshot({ path: "identity-profile.png", animations: "disabled" });
  return { result: "direct-identity-e2e passed", proof, writes, errors };
}
