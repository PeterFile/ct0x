async page => {
  page.setDefaultTimeout(15000);
  const button = (area, name) => area.getByRole("button", { name, exact: true });
  const chat = page.locator("#channel-chat");
  const plan = chat.getByRole("region", { name: "接力分工", exact: true });
  const writes = [];
  page.on("request", request => {
    const path = new URL(request.url()).pathname;
    if (request.method() === "POST" && path.includes("/direct-chats") && !path.endsWith("/read")) writes.push(path);
  });
  await page.setViewportSize({ width: 1440, height: 900 });
  await button(page.getByRole("group", { name: "会话导航" }), "Bot").click();
  await button(page.locator("#project-list"), "小云").click();
  const approve = button(plan, "确认接力");
  await approve.click({ trial: true });
  const response = page.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname.includes("/relays/"));
  await approve.click();
  const result = await response;
  const receipt = await result.json();
  if (!result.ok() || receipt.state !== "running" || !receipt.id) throw Error("没有接到本次审批回执");
  await plan.getByText("全部完成", { exact: true }).waitFor();
  const source = chat.locator('article[data-message="' + receipt.id + '"]');
  await source.getByText("按职责分工，请小圆核对预算与表格", { exact: true }).waitFor();
  if (await source.locator(".chat-bot-link").count()) throw Error("申请原话按现有名字猜测了收件人");
  const progress = chat.locator("article[data-system]").filter({ hasText: "已将接力任务交给 小圆" });
  const name = button(progress, "查看 Bot 小圆");
  await name.locator("svg.avatar-art").waitFor();
  const message = await progress.getAttribute("data-message");
  const proof = await page.evaluate(async ({ message, id }) => {
    const { bots } = await (await fetch("/api/v1/conversations")).json();
    const source = bots.find(bot => bot.primary)?.primary_chat_id;
    const recipient = bots.find(bot => bot.name === "小圆")?.id;
    const { items } = await (await fetch("/api/v1/direct-chats/" + source + "/messages")).json();
    const original = items.find(m => m.id === id);
    if (!original?.relay_request || original.handoff_request || original.relay_id) throw Error("申请原话的身份标记不符");
    const status = items.find(m => m.id === message);
    const reports = items.filter(m => m.source_kind === "member" && m.reply_to_message_id === id);
    if (!source || !recipient || status?.source_kind !== "platform" || status.handoff_request ||
        status.direct_bot_parts?.length !== 1 || status.direct_bot_parts[0].bot_id !== recipient ||
        reports.length !== 1 || reports[0].sender_id !== recipient) throw Error("进度、实际收件人或唯一回报不符");
    return { id, source, recipient, message, report: reports[0].id };
  }, { message, id: receipt.id });
  await name.click({ trial: true });
  await page.screenshot({ path: "progress.png", animations: "disabled" });
  await name.click();
  await page.getByRole("region", { name: "Bot 工作区" }).waitFor();
  const url = new URLSearchParams(new URL(page.url()).hash.slice(4));
  if (url.get("bot") !== proof.recipient || url.get("direct") !== proof.source || writes.length !== 1 ||
      writes[0] !== "/api/v1/direct-chats/" + proof.source + "/relays/" + proof.id) throw Error("查看资料改变了原聊天或触发写入");
  return { result: "bot-relay-progress-e2e passed", proof };
}
