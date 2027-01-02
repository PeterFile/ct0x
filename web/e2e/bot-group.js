async page => {
  const by = (role, name) => page.getByRole(role, { name, exact: true });
  const button = name => by("button", name);
  const message = by("textbox", "消息");
  const timeline = by("region", "消息时间线");
  const request = async (target, suffix, method = "POST") => {
    const [response] = await Promise.all([
      page.waitForResponse(r => r.request().method() === method && new URL(r.url()).pathname.endsWith(suffix)),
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
  const customize = button("选择项目和成员");
  await customize.hover();
  await page.getByRole("tooltip").filter({ hasText: /^自定义$/ }).waitFor();
  await customize.click();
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
  const joins = [...team];
  await joined.nth(2).waitFor();
  if (await joined.count() !== 3) throw Error("加入记录重复");
  const checkTimeline = async () => {
    const issue = await timeline.evaluate(node => {
      const dates = node.querySelectorAll('[role="separator"] time');
      const list = node.getBoundingClientRect();
      if (!dates.length || node.querySelector("article .message-time")) return "群聊未按时间段显示时间";
      for (const date of dates) {
        const box = date.getBoundingClientRect();
        if (Math.abs(box.left + box.width / 2 - list.left - list.width / 2) >= 1) return "群聊时间没有居中";
      }
      for (const row of node.querySelectorAll("article[data-message]")) {
        if (!row.getAttribute("aria-description")?.startsWith("发送于 ")) return "缺少可访问的完整发送时间";
      }
    });
    if (issue) throw Error(issue);
  };
  const checkMenu = async (row, screenshot) => {
    const stamp = await row.getAttribute("aria-description");
    if (!stamp?.startsWith("发送于 ")) throw Error("缺少完整发送时间");
    await row.hover();
    await row.getByRole("button", { name: "消息操作", exact: true }).click();
    const actions = by("menu", "消息操作");
    await actions.getByText(stamp, { exact: true }).waitFor();
    await actions.getByRole("menuitem", { name: "回复", exact: true }).waitFor();
    await capture(screenshot, 1440);
    await page.keyboard.press("Escape");
    await actions.waitFor({ state: "hidden" });
  };
  await checkTimeline();
  await checkMenu(joined.first(), "group-event-time");
  await button("添加附件或引用文件、任务").click();
  const [artifacts] = await Promise.all([
    page.waitForResponse(r => {
      const url = new URL(r.url());
      return url.pathname === "/api/v1/projects/" + channel.project_id + "/artifacts" && url.searchParams.get("channel_id") === channel.id;
    }),
    by("menuitem", "频道产物").click(),
  ]);
  if (!artifacts.ok()) throw Error("群聊产物读取失败");
  const dialog = by("dialog", "项目产物");
  await dialog.getByText("没有匹配的产物", { exact: true }).waitFor();
  await capture("group-artifacts", 1440);
  await button("关闭产物").click();
  await dialog.waitFor({ state: "hidden" });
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
  await send("请查找相关论文", ["研究员"]);
  const quote = replies.first();
  const checkBubble = async row => {
    const bubble = row.locator(".message-body > .chat-markdown");
    const visible = await bubble.evaluate(node => {
      const style = getComputedStyle(node);
      return style.backgroundColor !== "rgba(0, 0, 0, 0)" && style.fontSize === "16px" && node.getBoundingClientRect().width <= 593;
    });
    if (!visible) throw Error("群聊消息未使用私聊气泡");
  };
  const outgoing = text => timeline.locator('article[data-outgoing="true"]').filter({ hasText: text });
  const sent = outgoing("请查找相关论文");
  await checkBubble(sent);
  await checkBubble(quote);
  if (await sent.locator(".message-route, time").count()) throw Error("点名成功后仍显示回执或逐条时间");
  await checkMenu(quote, "group-reply-time");
  await quote.hover();
  await quote.getByRole("button", { name: "回复", exact: true }).click();
  const followup = await send("补充具体来源", []);
  const first = await received();
  if (!followup.reply_to_message_id || first.some(row => row.sender_id !== ids["研究员"])) throw Error("回复未回到被引用的 Bot");
  await message.fill("@");
  await button("编码助手 编码助手").click();
  await page.keyboard.insertText("@");
  await button("文件检索员 文件检索员").click();
  await send("请一起核对资料", ["编码助手", "文件检索员"]);
  await message.fill("@everyone");
  await page.getByRole("button", { name: /@everyone/ }).click();
  const mentions = await message.inputValue();
  if (await by("group", "指定成员").count() || team.some(m => !mentions.includes("@" + m.name + " "))) {
    throw Error("群发未在正文列出全体成员");
  }
  await send("请各自确认", team.map(m => m.name));
  await message.fill("");
  await send("谁能复核计划？", []);
  await checkBubble(outgoing("谁能复核计划？"));
  const before = await received();
  const authors = await replies.evaluateAll(rows => rows.map(row => ({
    id: row.dataset.message,
    name: row.querySelector(".message-author")?.innerText,
    avatar: row.querySelector(".message-heading button")?.getAttribute("aria-label"),
  })));
  for (const item of before) {
    const author = authors.find(row => row.id === item.id);
    const member = team.find(m => m.id === item.sender_id);
    if (!member || author?.name !== member.name || !author.avatar?.includes(member.name)) throw Error("群聊消息与原发言人不一致");
  }
  await checkTimeline();
  await capture("group-channel", 1440);
  await page.reload();
  await replies.nth(count - 1).waitFor();
  await joined.nth(2).waitFor();
  const after = await received();
  if (await joined.count() !== 3 || before.some(row => !after.some(peer => peer.id === row.id && peer.sender_id === row.sender_id))) {
    throw Error("刷新后消息不一致");
  }
  await capture("group-chat-mobile", 390);
  await checkTimeline();
  await page.setViewportSize({ width: 1440, height: 900 });
  const details = by("complementary", "频道详情");
  const inDetails = name => details.getByRole("button", { name, exact: true });
  const memberTrigger = button("频道成员，共 3 人");
  await button("频道侧栏").click();
  await details.getByRole("region", { name: "任务列表" }).waitFor();
  await page.locator(".channel-flight").waitFor({ state: "detached" });
  const faces = inDetails("查看成员");
  if (await memberTrigger.count() || await faces.locator(".avatar-art").count() !== 3) throw Error("群聊头像未正确交接到侧栏");
  const responder = details.getByRole("combobox", { name: "默认接话人" });
  await responder.getByRole("option", { name: "自动选择" }).waitFor({ state: "attached" });
  if (await responder.inputValue()) throw Error("群聊初始接话人不是自动选择");
  for (const id of [ids["研究员"], ""]) {
    await responder.selectOption({ value: id });
    const saved = await request(inDetails("保存"), "/channels/" + channel.id, "PATCH");
    if (!saved.bot_group || (saved.default_chat_member_id ?? "") !== id) throw Error("群聊接话人未正确保存");
    await inDetails("保存").waitFor({ state: "hidden" });
  }
  await inDetails("资料库").click();
  await inDetails("项目技能").click();
  await inDetails("项目经验").click();
  await inDetails("更多频道操作").click();
  await by("menuitem", "项目变更").click();
  const changes = details.getByRole("region", { name: "实时变更列表", exact: true });
  await changes.getByRole("button", { name: "项目产物" }).click();
  await dialog.getByText("暂无产物", { exact: true }).waitFor();
  await button("关闭产物").click();
  await dialog.waitFor({ state: "hidden" });
  await inDetails("成员").click();
  await inDetails("将文件检索员移出频道").click();
  await inDetails("确认移出文件检索员").waitFor();
  await inDetails("取消").click();
  await inDetails("关闭详情").click();
  await page.locator(".channel-flight").waitFor({ state: "detached" });
  await memberTrigger.click();
  const panel = by("dialog", "频道成员");
  await button("成员操作 文件检索员").click();
  await by("menuitem", "将文件检索员移出频道").click();
  const left = await request(button("确认移出文件检索员"), "/members/" + ids["文件检索员"], "DELETE");
  if (left.status !== "left" || left.id !== ids["文件检索员"]) throw Error("群聊移除成员错误");
  await panel.getByRole("heading", { name: "已加入 2" }).waitFor();
  await timeline.getByText(/文件检索员.*退出了群聊/).first().waitFor();
  for (const open of [
    () => button("成员操作 研究员").click(),
    () => panel.getByRole("button", { name: /^成员头像 研究员/ }).click({ button: "right" }),
  ]) {
    await open();
    const leave = page.getByRole("menuitem", { name: /^将研究员移出频道/ });
    await leave.getByText("群聊至少保留 2 个 Bot").waitFor();
    if (await leave.isEnabled()) throw Error("群聊剩两人仍可移出");
    await page.keyboard.press("Escape");
  }
  const checkMinimum = async root => {
    const remove = root.getByRole("button", { name: "将研究员移出频道", exact: true });
    await remove.waitFor();
    if (await remove.isEnabled() || await remove.getAttribute("aria-description") !== "群聊至少保留 2 个 Bot") {
      throw Error("群聊剩两人时行内操作未锁定");
    }
  };
  await checkMinimum(panel);
  await button("关闭成员列表").click();
  await button("频道侧栏").click();
  await faces.click();
  await checkMinimum(details);
  await inDetails("成员操作 研究员").click();
  const disabled = page.getByRole("menuitem", { name: /^将研究员移出频道/ });
  if (await disabled.isEnabled()) throw Error("侧栏允许把群聊移至不足两人");
  await capture("group-sidebar-minimum", 1440);
  await page.keyboard.press("Escape");
  await inDetails("关闭详情").click();
  await button("频道成员，共 2 人").click();
  const add = panel.getByRole("button", { name: "添加 Bot", exact: true });
  let size = 2;
  for (const name of ["文件检索员", "设计师", "实验员", "校对员"]) {
    await add.click();
    const choices = by("dialog", "选用已有 Bot");
    const existing = choices.getByRole("button", { name: "研究员", exact: true });
    await existing.waitFor();
    if (await existing.isEnabled()) throw Error("已入群的 Bot 可以重复加入");
    await choices.getByRole("button", { name, exact: true }).click();
    if (name === left.name) {
      const config = by("dialog", "将 Bot 加入频道");
      await config.getByRole("switch", { name: "覆盖角色", exact: true }).click();
      await config.getByRole("textbox", { name: "频道角色", exact: true }).fill("复核");
    }
    const member = await request(button("加入频道"), "/members");
    if (member.name !== name || !member.bot_id || member.id === ids[name]) throw Error("加入成员身份不符 " + name);
    joins.push(member);
    await panel.getByRole("heading", { name: "已加入 " + ++size }).waitFor();
  }
  const blocked = "群聊最多容纳 6 个 Bot";
  await panel.getByText(blocked).waitFor();
  if (await add.isEnabled() || await add.getAttribute("aria-description") !== blocked) throw Error("群聊人数已满时缺少原因");
  await capture("group-members-full", 1440);
  await capture("group-members-mobile", 390);
  await page.setViewportSize({ width: 1440, height: 900 });
  await button("关闭成员列表").click();
  const task = await page.evaluate(async path => {
    const response = await fetch(path + "/tasks", {
      method: "POST",
      headers: { "Content-Type": "application/json", "Idempotency-Key": "group-task-everyone" },
      body: JSON.stringify({ title: "everyone" }),
    });
    if (!response.ok) throw Error("无法创建同名任务");
    return response.json();
  }, path);
  await page.reload();
  await joined.nth(joins.length - 1).waitFor();
  const notices = await page.evaluate(async path => {
    const response = await fetch(path + "/messages");
    if (!response.ok) throw Error("无法读取群聊事件历史");
    return (await response.json()).items.filter(item => item.source_kind === "platform" && / (加入|退出)了群聊$/.test(item.content));
  }, path);
  const expected = joins.map(member => [member.id, member.name + " 加入了群聊"]);
  expected.push([left.id, left.name + " 退出了群聊"]);
  if (notices.length !== expected.length) throw Error("群聊事件数量发生变化");
  for (const [sender, content] of expected) {
    const notice = notices.find(item => item.sender_id === sender && item.content === content);
    if (!notice) throw Error("群聊事件的成员身份或历史名称错误 " + content);
    const event = timeline.locator('article[data-message="' + notice.id + '"]');
    await event.getByText(content, { exact: true }).waitFor();
    const member = joins.find(item => item.id === sender);
    const link = event.getByRole("button", { name: "提及 " + member.name, exact: true });
    await link.locator("svg.avatar-art").waitFor();
    if (await link.textContent() !== member.name) throw Error("群聊通知未保留原成员名称");
    if (await link.isDisabled() !== (sender === left.id)) throw Error("重入前后的通知未按原成员身份限制提及");
  }
  const rejoined = joins.find(item => item.bot_id === left.bot_id && item.id !== left.id);
  const pastReply = before.find(item => item.sender_id === left.id);
  if (!rejoined || !pastReply) throw Error("缺少重入成员或原成员的历史回复");
  await message.fill("@" + rejoined.name + " 再核对");
  const addressed = await request(button("发送"), "/messages");
  if (addressed.message.recipient_member_ids?.join() !== rejoined.id) throw Error("重入后仍发送给旧成员");
  count++;
  await replies.nth(count - 1).waitFor();
  const newReply = (await received()).find(item => item.sender_id === rejoined.id);
  if (!newReply) throw Error("新回复未保留重入成员 ID");
  const author = async (reply, label, english) => {
    const header = page.locator('article[data-message="' + reply.id + '"] .message-heading');
    const name = header.getByRole("button", { name: (english ? "View Bot " : "查看 Bot ") + label, exact: true });
    const avatar = header.getByRole("button", { name: (english ? "Member avatar for " : "成员头像 ") + label, exact: true });
    const description = (english ? "Member " : "成员 ") + reply.sender_id;
    if (await name.textContent() !== label || await name.getAttribute("aria-description") !== description ||
        await avatar.getAttribute("aria-description") !== description || await avatar.isDisabled() !== (reply.sender_id === left.id)) {
      throw Error("重入群聊前后的作者标签或收件权限错误");
    }
    return name;
  };
  await author(newReply, rejoined.name, false);
  if (rejoined.role !== "复核" || rejoined.bot_overrides?.role !== "复核") throw Error("重入后未保留频道角色");
  const draft = "待核对的频道草稿";
  await message.fill(draft);
  const row = timeline.locator('article[data-message="' + newReply.id + '"]');
  const speaker = row.getByRole("button", { name: "成员头像 " + rejoined.name, exact: true });
  await speaker.click();
  const card = by("menu", rejoined.name);
  const description = "成员 " + rejoined.id;
  if (await card.getAttribute("aria-description") !== description ||
      await card.locator(".profile-name-row strong").textContent() !== rejoined.name ||
      await card.locator(".profile-role").textContent() !== "复核") throw Error("资料卡作者、原成员 ID 或角色详情有误");
  const more = card.getByRole("menuitem", { name: "更多操作", exact: true });
  await more.click();
  const actions = by("menu", rejoined.name + "的更多操作");
  if (await actions.getAttribute("aria-description") !== description) throw Error("更多操作没有指向原成员");
  await actions.getByRole("menuitem", { name: "成员工作记录", exact: true }).waitFor();
  await capture("group-author-menu", 1440);
  await page.keyboard.press("Escape");
  await actions.waitFor({ state: "hidden" });
  if (!await more.evaluate(node => document.activeElement === node)) throw Error("更多操作关闭后未归还焦点");
  await card.getByRole("menuitem", { name: "Agent 设置", exact: true }).click();
  const edit = by("dialog", "编辑频道配置");
  const role = edit.getByRole("textbox", { name: "频道角色", exact: true });
  if (await role.inputValue() !== "复核" || !await edit.getByRole("switch", { name: "覆盖角色", exact: true }).isChecked()) {
    throw Error("设置入口未打开重入后的频道配置");
  }
  await capture("group-author-settings", 1440);
  await edit.getByRole("button", { name: "关闭", exact: true }).click();
  await edit.waitFor({ state: "hidden" });
  await row.locator(".member-avatar:focus").waitFor();
  if (await message.inputValue() !== draft) throw Error("查看作者资料后频道草稿发生变化");
  const pastAuthor = await author(pastReply, left.name + "（已退出）", false);
  await pastAuthor.scrollIntoViewIfNeeded();
  await capture("group-past-author", 1440);
  await page.setViewportSize({ width: 390, height: 844 });
  await pastAuthor.scrollIntoViewIfNeeded();
  await capture("group-past-author-mobile", 390);
  await page.setViewportSize({ width: 1440, height: 900 });
  await message.fill("@ever");
  await page.getByRole("button", { name: /^everyone/ }).click();
  if (await message.inputValue() !== "#everyone " || await page.getByText("将发送给群内全部 Bot").count()) {
    throw Error("引用 everyone 任务时错误提示群发");
  }
  await page.keyboard.insertText("请看进度");
  const reference = await request(button("发送"), "/messages");
  if (reference.message.recipient_member_ids?.length || reference.message.references?.[0]?.task_id !== task.id) {
    throw Error("选择任务变成了群发或丢失原任务");
  }
  await page.evaluate(async ({ path, owner }) => {
    const response = await fetch(path + "/subareas", {
      method: "POST",
      headers: { "Content-Type": "application/json", "Idempotency-Key": "group-lesson" },
      body: JSON.stringify({ title: "群内复核", assignee_member_id: owner }),
    });
    if (!response.ok || (await response.json()).assignee_member_id !== owner) throw Error("群聊无法创建核对任务");
  }, { path, owner: ids["研究员"] });
  await button("频道侧栏").click();
  await inDetails("群内复核 已完成").click();
  await button("更多任务操作").click();
  await by("menuitem", "任务产物").waitFor();
  await by("menuitem", "任务变更").waitFor();
  await by("menuitem", "示教为技能").click();
  const lesson = by("dialog", "示教为技能");
  await lesson.getByRole("textbox", { name: "操作步骤" }).waitFor();
  await capture("group-teach", 1440);
  await page.keyboard.press("Escape");
  await lesson.waitFor({ state: "hidden" });
  await button("Bot").click();
  const primary = button("研究员");
  await primary.locator(".tree-primary-star").waitFor();
  if (!(await primary.getAttribute("aria-description"))?.startsWith("主 Bot")) throw Error("主 Bot 标记丢失");
  await button("管理 研究员").press("Enter");
  await by("menuitem", "工作日志").click();
  await by("heading", "研究员的工作日志").waitFor();
  const log = by("region", "工作日志");
  const original = before.find(item => item.sender_id === ids["研究员"]);
  const source = log.locator('a[href*="' + original.id + '"]');
  await source.waitFor();
  await capture("group-work-log", 1440);
  await source.click();
  await timeline.locator('[data-message="' + original.id + '"][data-located="true"]').waitFor();
  await button("工作区设置").click();
  await button("通用").click();
  await button("English").click();
  await button("Back to workspace").click();
  await page.getByText("文件检索员 left the group", { exact: true }).waitFor();
  await page.getByText("文件检索员 joined the group", { exact: true }).nth(1).waitFor();
  await page.getByText("谁能复核计划？", { exact: true }).first().waitFor();
  await author(newReply, rejoined.name, true);
  const historical = await author(pastReply, left.name + " (left)", true);
  await historical.scrollIntoViewIfNeeded();
  await capture("group-language", 1440);
  const exit = notices.find(item => item.sender_id === left.id && item.content === left.name + " 退出了群聊");
  const exitRow = by("region", "Message timeline").locator('article[data-message="' + exit.id + '"]');
  const pastMention = exitRow.getByRole("button", { name: "Mention " + left.name, exact: true });
  if (!await pastMention.isDisabled()) throw Error("旧退出通知不应提及重入成员");
  await historical.click();
  const profile = by("region", "Bot workspace");
  const name = await profile.getByRole("textbox", { name: "Name", exact: true }).inputValue();
  if (name !== left.name || new URLSearchParams(new URL(page.url()).hash.slice(4)).get("bot") !== left.bot_id) {
    throw Error("重新入群后，历史发言人打开了错误的 Bot");
  }
  return "bot-group-e2e passed";
}
