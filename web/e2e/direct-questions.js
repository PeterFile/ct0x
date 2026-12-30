async page => {
  page.setDefaultTimeout(15000);
  const button = (root, name) => root.getByRole("button", { name, exact: typeof name === "string" });
  const rail = page.locator("#project-list");
  const chat = page.getByRole("region", { name: "消息时间线" });
  const inbox = page.getByRole("dialog", { name: "收件箱" });
  const input = page.getByRole("textbox", { name: "消息", exact: true });
  const a = "月报核对";
  const b = "阅读计划";
  const first = "月报按哪个月汇总？";
  const second = "书单怎么排序？";
  const month = "按十二月汇总";
  const order = "按作者排序";
  const open = title => button(rail, new RegExp("^私聊 " + title)).click();
  const tab = name => inbox.getByRole("tab", { name, exact: true }).click();
  const form = (root, title) => root.getByRole("form", { name: title, exact: true });
  const answer = root => root.getByRole("textbox", { name: "回复全部问题", exact: true });
  const card = (root, text) => root.locator(".decision-card").filter({ hasText: text });
  const expand = async (root, title) => {
    const target = form(root, title);
    const compact = button(root, title);
    await target.or(compact).first().waitFor();
    if (!await target.isVisible()) await compact.click();
    await answer(target).waitFor();
    return target;
  };
  const viewport = width => page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
  const capture = async (name, width, target) => {
    await viewport(width);
    await target.scrollIntoViewIfNeeded();
    const issue = await target.evaluate(async node => {
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
      const box = node.getBoundingClientRect();
      if (document.documentElement.scrollWidth > innerWidth || box.left < 0 || box.right > innerWidth) return "横向溢出";
      const card = node.closest(".message-body .decision-card")?.getBoundingClientRect();
      if (card && (box.left < card.left || box.right > card.right)) return "答复按钮超出提问卡片";
      const hit = document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2);
      if (!hit || !node.contains(hit)) return "控件被遮挡";
    });
    await page.screenshot({ path: name + "-" + width + ".png", animations: "disabled" });
    if (issue) throw Error(name + " " + issue);
  };
  const submit = async (root, value, action = "确认答复") => {
    const [response] = await Promise.all([
      page.waitForResponse(r => r.request().method() === "POST" && /\/me\/decisions\/[^/]+\/answer$/.test(new URL(r.url()).pathname)),
      button(root, action).click(),
    ]);
    if (!response.ok()) throw Error("答复失败 " + response.status());
    const sent = response.request().postDataJSON();
    const receipt = await response.json();
    if (sent.chat_source || !sent.direct_source?.direct_chat_id || !sent.direct_source.message_id ||
      sent.direct_source.direct_chat_id !== receipt.direct_chat_id || sent.direct_source.message_id !== receipt.source_message_id ||
      sent.text !== value || receipt.answer_text !== value || !receipt.answer_id || !receipt.answer_message_id ||
      receipt.channel_id || receipt.project_id || receipt.answer_progress !== "saved") throw Error("回执范围错误或尚未接收就显示运行已恢复");
    return receipt;
  };
  const close = () => button(inbox, "关闭收件箱").click();
  const receipts = async () => {
    await button(page, "收件箱").click();
    await tab("已答回执");
  };
  await viewport(1440);
  await page.getByRole("status", { name: "待我处理：2" }).waitFor();
  await open(a);
  const aForm = await expand(chat, first);
  await answer(aForm).fill(month);
  await input.fill("月报下轮聊");
  await capture("first", 1440, button(aForm, "确认答复"));
  await open(b);
  const bForm = await expand(chat, second);
  if (await answer(bForm).inputValue() || await input.inputValue() || await chat.getByText(first, { exact: true }).count()) throw Error("月报草稿或问题进入书单");
  await answer(bForm).fill(order);
  await button(page, "收件箱").click();
  await tab("待我处理");
  const aInbox = await expand(inbox, first);
  if (await answer(aInbox).inputValue() !== month) throw Error("跨入口没有复用第一段私聊的答题草稿");
  await capture("pending", 1200, button(aInbox, "确认答复"));
  const pending = await page.evaluate(async () => (await fetch("/api/v1/me/pending-decisions")).json());
  const original = pending.items.find(item => item.question.text === first);
  const other = pending.items.find(item => item.question.text === second);
  if (!original?.direct_chat_id || !other?.direct_chat_id || original.direct_chat_id === other.direct_chat_id) throw Error("无法核对两段私聊的原题");
  const target = "**/me/decisions/" + original.id + "/answer";
  const attempts = [];
  let retrying = false;
  await page.route(target, async route => {
    attempts.push(route.request());
    if (retrying) return route.continue();
    await route.fulfill({ json: {
      ...original, direct_chat_id: other.direct_chat_id, status: "answered", answer_progress: "saved", answer_text: month,
      answer_id: "wrong-receipt", answer_message_id: "wrong-message", answered_at: new Date().toISOString(),
    } });
  });
  await button(aInbox, "确认答复").click();
  const retry = button(aInbox, "重试原答复");
  await retry.waitFor();
  const draft = await page.evaluate(key => JSON.parse(localStorage.getItem(key)), "aw:v1:answer:" + original.id + ":" + original.version);
  if (attempts.length !== 1 || draft?.question?.text !== month || !await aInbox.getByText(month, { exact: true }).isVisible() ||
      await inbox.getByText(/答复已保存|答复已接收|工作已恢复/).count()) throw Error("异聊回执清掉了原答复或提前确认了作答");
  await capture("mismatch", 1200, retry);
  retrying = true;
  const aReply = await submit(aInbox, month, "重试原答复");
  await page.unroute(target);
  const key = attempts[0].headers()["idempotency-key"];
  if (attempts.length !== 2 || !key || attempts[1].headers()["idempotency-key"] !== key ||
      JSON.stringify(attempts[0].postDataJSON()) !== JSON.stringify(attempts[1].postDataJSON())) throw Error("重试没有使用原请求标识和原答复");
  await tab("已答回执");
  await card(inbox, first).filter({ hasText: "答复已保存" }).waitFor();
  await capture("saved", 900, button(inbox, "关闭收件箱"));
  await close();
  await page.reload();
  const bRestored = await expand(chat, second);
  if (await answer(bRestored).inputValue() !== order) throw Error("另一聊天作答或刷新清掉了第二份答题草稿");
  await capture("second", 390, button(bRestored, "确认答复"));
  const bReply = await submit(bRestored, order);
  if (aReply.direct_chat_id === bReply.direct_chat_id || aReply.id === bReply.id || aReply.answer_id === bReply.answer_id ||
      aReply.bot_id !== bReply.bot_id || !aReply.bot_id) throw Error("同一 Bot 不能区分两段私聊的原生问题");
  await chat.getByText("云杉书单已按作者排序。", { exact: true }).first().waitFor();
  await viewport(1440);
  await receipts();
  await card(inbox, first).filter({ hasText: "答复已接收" }).waitFor();
  await card(inbox, second).filter({ hasText: "工作已恢复" }).waitFor();
  await capture("received", 1440, button(inbox, "关闭收件箱"));
  await close();
  await input.fill("继续复核云杉书单");
  await input.press("Enter");
  await chat.getByText("已复核云杉书单。", { exact: true }).first().waitFor();
  await receipts();
  const completed = card(inbox, first).filter({ hasText: "工作已恢复" });
  await completed.waitFor();
  const locate = button(completed, "查看原提问");
  await capture("resumed", 390, locate);
  await locate.click();
  await chat.getByText("海棠月报已按十二月汇总。", { exact: true }).first().waitFor();
  if (await input.inputValue() !== "月报下轮聊" || await chat.getByText(order, { exact: true }).count()) throw Error("原私聊的草稿或答复有误");
  await capture("original", 390, input);
  return "direct-questions-e2e passed";
}
