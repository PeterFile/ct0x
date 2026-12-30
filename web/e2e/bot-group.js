async page => {
  const by = (role, name) => page.getByRole(role, { name, exact: true });
  const button = name => by("button", name);
  const message = by("textbox", "消息");
  const timeline = by("region", "消息时间线");
  const request = async (target, suffix) => {
    const [response] = await Promise.all([
      page.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname.endsWith(suffix)),
      target.click(),
    ]);
    if (!response.ok()) throw Error(suffix + " 请求失败 " + response.status());
    return response.json();
  };
  const capture = async (name, width) => {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    if (await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)) throw Error(name + " 页面横向溢出");
    await page.screenshot({ path: name + ".png", animations: "disabled" });
  };

  await page.setViewportSize({ width: 1440, height: 900 });
  await button("选择项目和成员").click();
  await button("Bot 群聊").click();
  await by("textbox", "群聊名称").fill("发布计划");
  await by("checkbox", "研究员").check();
  const create = button("创建群聊");
  if (await create.isEnabled()) throw Error("单人群仍能提交");
  await by("checkbox", "编码助手").check();
  await by("checkbox", "文件检索员").check();
  await capture("group-create-mobile", 390);
  await capture("group-create", 1440);
  const channel = await request(create, "/quick-channels");
  if (!channel.bot_group || channel.name !== "发布计划" || channel.default_chat_member_id) throw Error("新建群聊有额外接话人");
  await by("heading", "发布计划").first().waitFor();
  await page.getByRole("button", { name: /^频道成员/ }).first().waitFor();
  const path = "/api/v1/projects/" + channel.project_id + "/channels/" + channel.id;
  const team = await page.evaluate(async path => (await (await fetch(path + "/members")).json()).items, path);
  if (team.length !== 3 || team.some(m => !m.bot_id)) throw Error("群聊成员不符");
  const ids = Object.fromEntries(team.map(m => [m.name, m.id]));
  const joined = timeline.getByRole("article").filter({ hasText: "加入了群聊" });
  await joined.nth(2).waitFor();
  if (await joined.count() !== 3) throw Error("加入记录重复");
  const offset = await joined.first().evaluate(el => {
    const range = document.createRange();
    range.selectNodeContents(el.querySelector(".member-notice-text"));
    const rect = range.getBoundingClientRect();
    const row = el.getBoundingClientRect();
    return Math.abs(rect.left + rect.width / 2 - row.left - row.width / 2);
  });
  if (offset > 3) throw Error("入群消息未居中 " + offset);
  const replies = timeline.locator('article[data-message][data-outgoing="false"]').filter({
    has: page.locator(".message-body .chat-markdown p").filter({ hasText: /^已收到$/ }),
  });
  const received = async () => {
    const visible = await replies.evaluateAll(rows => rows.map(row => row.dataset.message));
    const stored = await page.evaluate(async path => {
      const history = await fetch(path + "/messages");
      if (!history.ok) throw Error("消息历史读取失败");
      return (await history.json()).items.filter(item => item.source_kind === "member");
    }, path);
    if (stored.length !== count || visible.length !== count ||
        new Set(visible).size !== count || stored.some(row => !visible.includes(row.id))) {
      throw Error("回复与历史不一致，页面 " + visible.length + "，存储 " + stored.length + "，应有 " + count);
    }
    return stored;
  };
  let count = 0;
  const send = async (text, recipients) => {
    await message.focus();
    await page.keyboard.insertText(text);
    const { message: sent } = await request(button("发送"), "/messages");
    const expected = recipients.map(name => ids[name]);
    if ((sent.recipient_member_ids ?? []).sort().join() !== expected.sort().join()) throw Error("收件人不符 " + text);
    count += Math.max(1, recipients.length);
    await replies.nth(count - 1).waitFor();
    if (await replies.count() !== count) throw Error("回复重复 " + text);
    return sent;
  };
  await message.fill("@");
  await button("研究员 研究员").click();
  await send(" 请查找相关论文", ["研究员"]);
  const quote = replies.first();
  await quote.hover();
  await quote.getByRole("button", { name: "回复", exact: true }).click();
  const followup = await send("补充具体来源", []);
  const first = await received();
  if (!followup.reply_to_message_id || first.some(row => row.sender_id !== ids["研究员"])) throw Error("回复未回到被引用的 Bot");
  await message.fill("@");
  await button("编码助手 编码助手").click();
  await page.keyboard.insertText(" @");
  await button("文件检索员 文件检索员").click();
  await send(" 请一起核对资料", ["编码助手", "文件检索员"]);
  await message.fill("@everyone");
  await page.getByRole("button", { name: /@everyone/ }).click();
  const recipients = by("group", "指定成员");
  if (await recipients.getByRole("button").count() !== 3) throw Error("群发未列出全体成员");
  await send("请各自确认", team.map(m => m.name));
  await message.fill("");
  await send("谁能复核计划？", []);
  const before = await received();
  await capture("group-channel", 1440);
  await page.reload();
  await replies.nth(count - 1).waitFor();
  await joined.nth(2).waitFor();
  const after = await received();
  if (await joined.count() !== 3 || before.some(row => !after.some(peer => peer.id === row.id && peer.sender_id === row.sender_id))) {
    throw Error("刷新后消息不一致");
  }
  await capture("group-chat-mobile", 390);
  return "bot-group-e2e passed";
}
