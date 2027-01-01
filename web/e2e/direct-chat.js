async page => {
  page.setDefaultTimeout(15000);
  const button = (name, root = page) => root.getByRole("button", { name, exact: typeof name === "string" });
  const dialog = name => page.getByRole("dialog", { name, exact: true });
  const byText = text => page.getByText(text, { exact: true });
  const composer = page.getByRole("textbox", { name: "消息", exact: true });
  const a = "周报核对";
  const b = "阅读计划";
  const first = "核对海棠表格的日期列";
  const second = "只讨论云杉书单";
  const one = "海棠表格有日期和金额两列。";
  const two = "云杉书单已按作者排序。";
  const row = title => button(new RegExp("^私聊 " + title), page.locator("#project-list"));
  const capture = async (name, width, target) => {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await target.scrollIntoViewIfNeeded();
    const issue = await target.evaluate(async node => {
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
      if (document.documentElement.scrollWidth > innerWidth) return "页面横向溢出";
      const rect = node.getBoundingClientRect();
      const element = document.elementFromPoint(rect.left + rect.width / 2, rect.top + rect.height / 2);
      if (!node.contains(element)) return "操作被遮挡";
      if (rect.x < 0 || rect.right > innerWidth) return "操作超出窗口";
    });
    await page.screenshot({ path: name + "-" + width + ".png", animations: "disabled" });
    if (issue) throw Error(name + " " + issue);
  };
  const views = page.getByRole("group", { name: "会话导航" });
  const bot = button("林星", page.locator("#project-list"));
  const openBot = async () => {
    await button("会话", views).press("ArrowRight");
    const bots = button("Bot", views);
    if (!await bots.evaluate(node => node === document.activeElement && node.getAttribute("aria-pressed") === "false")) {
      throw Error("方向键应只移动焦点");
    }
    await page.keyboard.press("Enter");
    await bot.waitFor();
    if (await button("新建私聊").count() || await bot.count() !== 1) throw Error("Bot 列表出现额外的私聊入口");
    await bot.click();
    await page.getByRole("heading", { name: a, exact: true }).waitFor();
    if (await bot.getAttribute("aria-current") !== "page") throw Error("Bot 主聊没有选中");
  };
  const assertDraft = async text => {
    await composer.waitFor();
    if (await composer.inputValue() !== text) throw Error("当前私聊草稿不符");
  };
  const assertHidden = async text => {
    if (await byText(text).count()) throw Error("私聊出现了其他会话的内容");
  };
  await page.setViewportSize({ width: 1440, height: 900 });
  await openBot();
  await capture("primary", 1440, bot);
  const { items: chats } = await page.evaluate(async () => (await fetch("/api/v1/direct-chats")).json());
  const chatA = chats.find(item => item.title === a);
  const chatB = chats.find(item => item.title === b);
  if (chats.length !== 2 || !chatA?.id || !chatB?.id || chatA.project_id || chatB.project_id ||
      chatA.id === chatB.id || !chatA.bot_id || chatA.bot_id !== chatB.bot_id) throw Error("历史私聊身份不符");
  await composer.fill(first);
  await button("添加附件").waitFor();
  const [uploaded] = await Promise.all([
    page.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname.endsWith("/" + chatA.id + "/attachments")),
    page.getByLabel("选择附件文件", { exact: true }).setInputFiles({ name: "海棠.csv", mimeType: "text/csv", buffer: Buffer.from("日期,金额\n12月,16") }),
  ]);
  if (!uploaded.ok()) throw Error("附件上传失败");
  await byText("海棠.csv").first().waitFor();
  await page.setViewportSize({ width: 390, height: 844 });
  await button("展开侧栏").click();
  await capture("primary", 390, bot);
  await button("会话", views).click();
  await row(b).click();
  await assertDraft("");
  await assertHidden("海棠.csv");
  await composer.fill(second);
  await page.setViewportSize({ width: 1440, height: 900 });
  await openBot();
  await button("会话", views).click();
  await assertDraft(first);
  await byText("海棠.csv").first().waitFor();
  await composer.press("Enter");
  await byText("正在逐行核对海棠表格").first().waitFor();
  const active = page.getByRole("region", { name: "当前运行", exact: true });
  await active.getByRole("status").filter({ hasText: "正在回复" }).waitFor();
  if (!await active.locator(".avatar-art").first().isVisible()) throw Error("私聊执行中缺少 Bot 头像");
  await capture("stream", 1200, composer);
  await row(b).click();
  await assertDraft(second);
  await assertHidden("正在逐行核对海棠表格");
  await assertHidden("海棠.csv");
  await composer.press("Enter");
  await byText(two).first().waitFor();
  await row(a).filter({ hasText: /未读\s*1/ }).waitFor();
  await assertHidden(one);
  const local = "明天再读下一章";
  await composer.fill(local);
  await capture("unread", 1440, row(a));
  await button("Bot", views).click();
  await bot.filter({ hasText: one }).waitFor();
  if (!await bot.getAttribute("data-unread") || await bot.getAttribute("aria-current")) throw Error("Bot 未正确标出主聊未读");
  await capture("primary-unread", 1440, bot);
  await button("会话", views).click();
  await button("收件箱").click();
  await page.getByRole("tab", { name: "未读消息", exact: true }).click();
  await button(new RegExp("^私聊 " + a), dialog("收件箱")).click();
  await byText(one).first().waitFor();
  await assertDraft("");
  await assertHidden(second);
  await assertHidden(two);
  await row(a).filter({ hasText: /未读\s*1/ }).waitFor({ state: "hidden" });
  await composer.fill("继续核对海棠表格");
  await composer.press("Enter");
  await byText("继续核对时保留原表头。").first().waitFor();
  await page.reload();
  await byText(one).first().waitFor();
  await assertHidden(two);
  await capture("history", 900, composer);
  await capture("history", 390, composer);
  const timeline = page.getByRole("region", { name: "消息时间线" });
  const issue = await timeline.evaluate(node => {
    const header = document.querySelector(".direct-heading");
    const dates = node.querySelectorAll('[role="separator"] time');
    const center = target => {
      const box = target.getBoundingClientRect();
      const list = node.getBoundingClientRect();
      return Math.abs(box.left + box.width / 2 - list.left - list.width / 2) < 1;
    };
    if (!header || !center(header) || header.innerText.trim() !== "林星") return "私聊标题应只显示居中的 Bot 名称和头像";
    if (node.getBoundingClientRect().top >= header.getBoundingClientRect().bottom) return "消息列表应可滚动至悬浮标题下方";
    if (!dates.length || !center(dates[0]) || node.querySelector("article time")) return "私聊时间应独立居中显示";
    for (const bubble of node.querySelectorAll(".message-body > .chat-markdown")) {
      if (bubble.getBoundingClientRect().width > 593 || getComputedStyle(bubble).fontSize !== "16px") return "私聊消息字号或宽度不符";
    }
  });
  if (issue) throw Error(issue);
  const reply = timeline.getByRole("article").filter({ hasText: "继续核对时保留原表头。" });
  const sentAt = await reply.getAttribute("aria-description");
  if (!sentAt?.startsWith("发送于 ")) throw Error("私聊未提供具体发送时间");
  await reply.click({ button: "right" });
  const actions = page.getByRole("menu", { name: "消息操作" });
  await actions.getByText(sentAt, { exact: true }).waitFor();
  await capture("message-menu", 390, actions.getByRole("menuitem", { name: "回复", exact: true }));
  await page.keyboard.press("Escape");
  await actions.waitFor({ state: "hidden" });
  await button("展开侧栏").click();
  await row(b).click();
  await byText(two).first().waitFor();
  await assertDraft(local);
  await assertHidden(one);
  await capture("draft", 390, composer);
  await page.setViewportSize({ width: 1440, height: 900 });
  const ledger = await page.request.get(new URL("/api/v1/me/usage", page.url()).href);
  const { items } = await ledger.json();
  const rows = items.filter(item => item.direct_chat_id === chatA.id);
  if (rows.length !== 2 || items.filter(item => item.direct_chat_id === chatB.id).length !== 1 ||
      items.some(item => item.channel_id || item.project_id || item.member_id || item.bot_id !== chatA.bot_id || !item.reply_message_id) ||
      new Set(items.map(item => item.reply_message_id)).size !== 3) throw Error("私聊用量没有归入各自的消息和 Bot");
  const tokens = row => row.input + row.output + row.cache_read + row.cache_write;
  const expected = items.reduce((sum, item) => sum + tokens(item), 0);
  if (expected !== 360) throw Error("三轮私聊原始用量不符");
  const read = group => page.waitForResponse(response => {
    const url = new URL(response.url());
    return response.ok() && url.pathname === "/api/v1/me/usage" && url.searchParams.get("summary") === group;
  });
  await button("工作区设置").click();
  const model = read("model");
  await button("用量分析").click();
  const report = await (await model).json();
  const ranking = page.getByRole("region", { name: "用量分布" });
  const agents = read("agent");
  await button("按 Agent", ranking).click();
  const grouped = await (await agents).json();
  const [agent] = grouped.rankings.agent;
  if ("items" in report || "items" in grouped || grouped.rankings.agent.length !== 1 ||
      agent.id !== "bot:" + chatA.bot_id || agent.name !== "林星" || grouped.totals.completed_tasks !== 0 ||
      [agent, report.totals, grouped.totals].some(row => tokens(row) !== expected)) {
    throw Error("同一 Bot 的私聊用量未完整汇总，或私聊轮次被计为完成任务");
  }
  const entry = ranking.getByRole("option", { name: /林星.*360.*100%/ });
  await entry.waitFor();
  if (page.url().includes(chatB.id) || page.url().includes(chatA.id)) throw Error("用量页分享地址包含私聊标识");
  await capture("usage", 1440, entry);
  await page.goBack();
  await ranking.getByRole("listbox", { name: "模型 Token 占比" }).waitFor();
  await button("返回工作区").click();
  await byText(two).first().waitFor();
  await assertDraft(local);
  await assertHidden(one);
  await row(a).click();
  await page.locator('[data-message="' + rows[0].reply_message_id + '"]').waitFor();
  await byText(one).first().waitFor();
  await assertHidden(two);
  await assertDraft("");
  return "direct-chat-e2e passed";
}
