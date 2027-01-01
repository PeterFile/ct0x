async page => {
  const button = (scope, name) => scope.getByRole("button", { name, exact: true });
  const composer = page.getByRole("textbox", { name: "消息", exact: true });
  const timeline = page.getByRole("region", { name: "消息时间线", exact: true });
  const capture = async (name, width) => {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await page.evaluate(() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done))));
    if (await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)) throw Error("页面横向溢出 " + name);
    await page.screenshot({ path: name + ".png", animations: "disabled" });
  };
  await page.setViewportSize({ width: 1440, height: 900 });
  await button(page.getByRole("group", { name: "会话导航" }), "Bot").click();
  const leader = button(page.locator("#project-list"), "总管");
  await leader.locator(".tree-primary-star").waitFor();
  await leader.click();

  async function ask(text) {
    await composer.fill(text);
    const [sent] = await Promise.all([
      page.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname.endsWith("/messages")),
      composer.press("Enter"),
    ]);
    if (!sent.ok()) throw Error("无法发送查询 " + sent.status());
    const { message, deliveries } = await sent.json();
    if (message.source_kind !== "local_user_chat" || message.content !== text || !message.has_bot_lookup || deliveries.length) {
      throw Error("查询未标记真实用户原文或产生了投递");
    }
    const result = await page.evaluate(async msg => {
      const path = "/api/v1/direct-chats/" + msg.direct_chat_id;
      const res = await fetch(path + "/messages?after_sequence=" + msg.sequence);
      if (!res.ok) throw Error("读取查询历史失败");
      const { items } = await res.json();
      if (items.length !== 1 || items[0].source_kind !== "platform" || items[0].sender_id !== "platform" ||
          !items[0].has_bot_lookup || items[0].direct_chat_id !== msg.direct_chat_id) throw Error("平台结果未与原输入同步写入");
      const lookup = await fetch(path + "/bot-lookups/" + items[0].id);
      if (!lookup.ok) throw Error("无法读取公开资料");
      const data = await lookup.json();
      if (data.message_id !== items[0].id || data.chat_id !== msg.direct_chat_id ||
          data.public_role && items[0].content.includes(data.public_role)) throw Error("公开职责被写入历史或核对了其他私聊");
      return data;
    }, message);
    const original = timeline.locator('article[data-message="' + message.id + '"]');
    await original.getByText(text, { exact: true }).waitFor();
    if (await original.locator(".chat-bot-link").count()) throw Error("原问题被再次按姓名猜测身份");
    const row = timeline.locator('article[data-system="true"][data-message="' + result.message_id + '"]');
    const card = row.getByRole("group", { name: "名册查询", exact: true });
    await card.waitFor();
    if ((await timeline.innerText()).includes("不公开的内部任务") || await timeline.locator(".live-run").count()) {
      throw Error("泄露私有角色或启动了模型");
    }
    return { card, result };
  }

  const first = await ask("我能找到小圆吗");
  if (first.result.state !== "found" || first.result.name !== "小圆" || !first.result.bot_id) throw Error("未找到小圆");
  const id = first.result.bot_id;
  const open = button(first.card, "查看 Bot 小圆");
  await open.locator("svg.avatar-art").waitFor();
  await first.card.getByText("整理收据并按日期核对报销单", { exact: true }).waitFor();
  await capture("lookup-current", 1440);
  await capture("lookup-current-mobile", 390);
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.reload();
  await open.waitFor();

  const update = async (target, name, role) => {
    return page.evaluate(async ({ target, name, role }) => {
      const response = await fetch("/api/v1/bots" + (target ? "/" + target : ""), {
        method: target ? "PUT" : "POST",
        headers: { "Content-Type": "application/json", "Idempotency-Key": crypto.randomUUID() },
        body: JSON.stringify({ name, public_role: role, role: "不公开的内部任务", provider_id: "test" }),
      });
      if (!response.ok) throw Error("修改公开资料失败 " + response.status);
      const saved = await response.json();
      if (saved.name !== name || target && saved.id !== target || (saved.public_role ?? "") !== role) throw Error("公开名册回执错误");
      return saved.id;
    }, { target, name, role });
  };
  await update(id, "小圆", "");
  await first.card.getByText("尚未公开职责。", { exact: true }).waitFor();
  const missing = await ask("我能找到小圆工作室吗");
  if (missing.result.state !== "missing" || await missing.card.locator("button").count()) throw Error("名字前缀被当作完整成员");
  const ambiguous = await ask("你能找到 qa lead 吗？");
  if (ambiguous.result.state !== "ambiguous" || await ambiguous.card.locator("button").count()) throw Error("大小写相同的候选被强行选中");
  await update(id, "小月", "只看新身份");
  await first.card.getByText("这位 Bot 已改名或不再可见，请重新查询。", { exact: true }).waitFor();
  const replacement = await update("", "小圆", "整理新的材料");
  if (id === replacement) throw Error("未创建不同身份的同名成员");
  const latest = await ask("你可以找到小圆吗？");
  if (latest.result.bot_id !== replacement) throw Error("新查询没有命中实际新成员");
  await latest.card.getByText("整理新的材料", { exact: true }).waitFor();
  await page.reload();
  await first.card.getByText("这位 Bot 已改名或不再可见，请重新查询。", { exact: true }).waitFor();
  if (await first.card.locator("button").count() || (await timeline.innerText()).includes("整理收据并按日期核对报销单")) {
    throw Error("历史结果误链新成员或保留旧职责");
  }
  await capture("lookup-after-rename", 1440);
  await button(latest.card, "查看 Bot 小圆").click();
  const home = page.getByRole("region", { name: "Bot 工作区", exact: true });
  if (await home.getByRole("textbox", { name: "名称", exact: true }).inputValue() !== "小圆" ||
      new URLSearchParams(new URL(page.url()).hash.slice(4)).get("bot") !== replacement) throw Error("打开了错误的 Bot");
  return "direct-lookup-e2e passed";
}
