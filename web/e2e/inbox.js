async page => {
  page.setDefaultTimeout(8000);
  const button = (root, name) => root.getByRole("button", { name, exact: true });
  const text = (root, name) => root.getByText(name, { exact: true });
  const input = page.getByRole("textbox", { name: "消息", exact: true });
  const inbox = page.getByRole("dialog", { name: "收件箱" });
  const channel = (project, name = "日常") => button(inbox, project + " / " + name);
  async function checkKeyboardFocus(target, key) {
    const appearance = node => {
      const style = getComputedStyle(node);
      return [style.backgroundColor, style.boxShadow, style.outline].join("|");
    };
    const resting = await target.evaluate(appearance);
    await page.keyboard.press(key);
    const focused = await target.evaluate(async node => {
      await Promise.allSettled(node.getAnimations().map(animation => animation.finished));
      return node === document.activeElement && node.matches(":focus-visible");
    });
    if (!focused || await target.evaluate(appearance) === resting) throw Error("键盘焦点不可见");
  }
  async function previewVisible() {
    await page.waitForFunction(() => {
      const article = document.querySelector(".inbox-message")?.getBoundingClientRect();
      const list = document.querySelector(".inbox-scroll")?.getBoundingClientRect();
      return article && list && article.top >= list.top && article.bottom <= list.bottom;
    });
  }
  const payment = "支付团队";
  const settlement = "结算团队";
  const question = "是否纳入周末样本？";
  const late = "点击全部已读后到达的新消息";
  const draft = "核对完后再发这条";
  const timeline = page.getByRole("region", { name: "消息时间线" });
  const status = name => page.getByRole("status", { name, exact: true });
  const projectGroup = (root, project) => root.locator("#project-list").getByRole("region", { name: project, exact: true });
  async function select(root, project) {
    await root.setViewportSize({ width: 1440, height: 900 });
    await button(root, "项目").click();
    const toggle = button(root, project);
    if (await toggle.getAttribute("aria-expanded") === "false") await toggle.click();
    await button(projectGroup(root, project), project === settlement ? "验收" : "日常").click();
    await text(root.getByRole("region", { name: "消息时间线" }), question).waitFor();
  }
  async function checkReturn() {
    await inbox.waitFor({ state: "hidden" });
    await button(page, "取消引用").waitFor();
    if (await input.inputValue() !== draft || !await input.evaluate(node => node === document.activeElement)) throw Error("没有恢复草稿、引用和输入焦点");
  }
  await select(page, settlement);
  await status("未读消息：11").waitFor();
  await status("待我处理：12").waitFor();
  for (const project of [payment, settlement]) {
    if (await button(page, project).getAttribute("aria-description") !== (project === settlement ? "5 条未读" : "6 条未读")) throw Error(project + "未读数量错误");
  }
  if (await button(projectGroup(page, settlement), "验收").getAttribute("aria-description") !== "1 项待决") throw Error("已读频道的待决数量错误");
  const source = timeline.getByRole("article").filter({ hasText: question });
  await source.hover();
  await button(source, "回复").click();
  await input.fill(draft);
  const trigger = button(page, "收件箱");
  const historyReads = [];
  const checkReads = request => {
    if (/\/(history|messages)$/.test(new URL(request.url()).pathname)) historyReads.push(request.method());
  };
  page.on("request", checkReads);
  await trigger.click();
  await channel(payment).waitFor();
  await channel(settlement).waitFor();
  const pending = inbox.getByRole("tab", { name: "待我处理", selected: true });
  const receipts = inbox.getByRole("tab", { name: "已答回执" });
  const receiptReads = [];
  const watchReceipts = request => {
    if (new URL(request.url()).searchParams.get("status") === "answered") receiptReads.push(request.method());
  };
  page.on("request", watchReceipts);
  await page.mouse.move(1000, 400);
  await pending.focus();
  await checkKeyboardFocus(button(inbox, "关闭收件箱"), "Shift+Tab");
  await pending.press("End");
  if (!await receipts.evaluate(node => node === document.activeElement)) throw Error("End 未聚焦已答回执");
  await pending.waitFor();
  await channel(payment).waitFor();
  page.off("request", watchReceipts);
  if (receiptReads.length) throw Error("浏览分类时提前读取已答回执");
  await page.screenshot({ path: "pending.png" });
  await page.keyboard.press("Escape");
  await checkReturn();
  await trigger.click();
  const box = await inbox.boundingBox();
  await page.mouse.click(box.x > 30 ? box.x - 20 : box.x + box.width + 20, box.y + 20);
  await checkReturn();
  await trigger.click();
  await page.goBack();
  await checkReturn();
  await trigger.click();
  await pending.press("ArrowLeft");
  if (!await inbox.getByRole("tab", { name: "提及" }).evaluate(node => node === document.activeElement)) throw Error("方向键未聚焦提及");
  await page.keyboard.press("Space");
  await text(inbox, "暂无未读提及").waitFor();
  if (new URL(page.url()).hash !== "#aw?inbox=mentions") throw Error("提及标签没有独立链接");
  await page.goBack();
  await channel(payment).waitFor();
  await page.goForward();
  await text(inbox, "暂无未读提及").waitFor();
  await inbox.getByRole("tab", { name: "未读消息", exact: true }).click();
  await channel(payment, "数据分析").press("Enter");
  await text(inbox, question).waitFor();
  await text(inbox, "小夏").waitFor();
  await previewVisible();
  await page.screenshot({ path: "unread.png" });
  await inbox.screenshot({ path: "actual.png" });
  page.off("request", checkReads);
  if (historyReads.length) throw Error("收件箱额外拉取了频道历史");
  await page.mouse.move(1000, 400);
  await button(inbox, "在收件箱查看问题").focus();
  await checkKeyboardFocus(button(inbox, "到频道看原消息"), "Tab");
  await button(inbox, "到频道看原消息").click();
  const located = timeline.locator('[data-located="true"]');
  await text(located, question).waitFor();
  const messageId = await located.getAttribute("data-message");
  if (await button(page, payment).getAttribute("aria-current") !== "page" ||
    await button(projectGroup(page, payment), "数据分析").getAttribute("aria-current") !== "page") throw Error("原消息没有定位到支付团队的数据分析频道");
  await status("未读消息：10").waitFor();
  await trigger.click();
  await inbox.waitFor();
  await page.goBack();
  await inbox.waitFor({ state: "hidden" });
  await text(timeline.locator(`[data-message="${messageId}"]`), question).waitFor();
  if (await located.count()) throw Error("点击收件箱后仍保留定位高亮");
  await button(page, "返回原频道").click();
  await checkReturn();

  await page.setViewportSize({ width: 360, height: 760 });
  await button(page, "展开侧栏").click();
  await trigger.click();
  await inbox.getByRole("tab", { name: "未读消息", exact: true }).click();
  await channel(payment, "长标题频道里的技术评审和跨项目协作记录与跟进事项").click();
  await text(inbox, question).waitFor();
  await previewVisible();
  if (await inbox.evaluate(node => node.scrollWidth > node.clientWidth || node.getBoundingClientRect().right > innerWidth)) throw Error("窄屏收件箱溢出");
  await page.screenshot({ path: "narrow.png" });
  await button(inbox, "标为已读 结算团队 / 日常").click();
  await channel(settlement).waitFor({ state: "hidden" });
  await channel(payment).waitFor();
  await button(inbox, "关闭收件箱").click();
  await page.setViewportSize({ width: 1440, height: 900 });
  await status("未读消息：9").waitFor();
  await status("待我处理：12").waitFor();

  const other = await page.context().browser().newPage();
  other.setDefaultTimeout(8000);
  try {
    await other.addInitScript(() => Object.defineProperty(document, "hidden", { get: () => true }));
    await other.goto(page.url());
    await select(other, payment);
    await trigger.click();
    await inbox.getByRole("tab", { name: "未读消息", exact: true }).click();
    await channel(payment).click();
    await text(inbox, question).waitFor();
    let release;
    const gate = new Promise(resolve => { release = resolve; });
    const readPath = "**/me/inbox/read";
    await page.route(readPath, async route => {
      await gate;
      await route.continue();
    });
    const sent = page.waitForRequest(readPath);
    await button(inbox, "全部标为已读").click();
    const payload = (await sent).postDataJSON();
    if (payload.channels.length !== 9 || !payload.channels.every(c => c.through_message_id)) throw Error("全部已读未使用点击时的边界");
    const secondInput = other.getByRole("textbox", { name: "消息", exact: true });
    await secondInput.fill("再看一次");
    await secondInput.press("Enter");
    await text(other.getByRole("region", { name: "消息时间线" }), late).waitFor();
    await text(inbox, late).waitFor();
    const saved = page.waitForResponse(readPath);
    release();
    if (!(await saved).ok()) throw Error("全部已读写入失败");
    await page.unroute(readPath);
    await text(inbox, question).waitFor({ state: "hidden" });
    await text(inbox, late).waitFor();
    await button(inbox, "关闭收件箱").click();
    await status("未读消息：1").waitFor();
    await status("待我处理：12").waitFor();
    await page.reload();
    await status("未读消息：1").waitFor();
    await status("待我处理：12").waitFor();
    await input.focus();
    await trigger.click();
    await inbox.getByRole("tab", { name: "未读消息", exact: true }).click();
    await text(inbox, late).waitFor();
    await page.screenshot({ path: "after-read-reload.png" });
    await inbox.getByRole("tab", { name: "待我处理", exact: true }).click();
    await channel(payment).click();
    const card = inbox.getByRole("region", { name: payment, exact: true }).getByRole("article");
    await text(card, "主频道").waitFor();
    await button(other, "频道侧栏").click();
    await button(other, "待答问题").click();
    const original = other.getByRole("complementary", { name: "频道详情" }).getByRole("article", { name: "支付团队 / 日常", exact: true });
    await text(original, "主频道").waitFor();
    await button(original, "在此作答").waitFor();
    const otherChat = other.getByRole("region", { name: "消息时间线" });
    if (await original.getByRole("textbox").count() || !await button(otherChat, "确认答复").isVisible()) throw Error("打开列表接管了原题");
    await button(original, "在此作答").click();
    await text(original, "主频道").waitFor();
    if (await button(otherChat, "确认答复").count()) throw Error("转到侧栏后仍可从原题再次提交");
    for (const entry of [card, original]) await entry.getByRole("textbox", { name: "答复" }).fill("只看工作日");
    await page.screenshot({ path: "answer-inbox.png" });
    await other.screenshot({ path: "answer-channel.png" });
    let arrivals = 0;
    let proceed;
    const barrier = new Promise(resolve => { proceed = resolve; });
    const answerPath = "**/me/decisions/*/answer";
    for (const client of [page, other]) await client.route(answerPath, async route => {
      if (++arrivals === 2) proceed();
      await barrier;
      await route.continue();
    });
    const [a, b] = await Promise.all([
      page.waitForResponse(answerPath), other.waitForResponse(answerPath),
      button(card, "确认答复").click(), button(original, "确认答复").click(),
    ]);
    const replies = await Promise.all([a.json(), b.json()]);
    if (!a.ok() || !b.ok() || !replies[0].answer_id || replies[0].answer_id !== replies[1].answer_id) throw Error("双入口没有复用同一答复回执");
    await channel(payment).waitFor({ state: "hidden" });
    await channel(settlement).click();
    await text(inbox.getByRole("region", { name: settlement, exact: true }).getByRole("article"), question).waitFor();
    await inbox.getByRole("tab", { name: "已答回执", exact: true }).click();
    const receipt = text(inbox, "答复已接收 只看工作日");
    await receipt.waitFor();
    if (await text(inbox, question).isVisible()) throw Error("已答问题没有默认折叠");
    await receipt.click();
    await text(inbox, question).waitFor();
    const channelPanel = other.getByRole("complementary", { name: "频道详情" });
    await text(channelPanel, "本频道已答回执").click();
    await text(channelPanel, "答复已接收 只看工作日").waitFor();
    await page.screenshot({ path: "received.png" });
    const reconnected = page.waitForResponse(response => new URL(response.url()).pathname === "/api/v1/events" && response.ok());
    await page.evaluate(async () => {
      if (!(await fetch("/__fixture/disconnect", { method: "POST" })).ok) throw Error("未能主动断开事件流");
    });
    await reconnected;
    await status("未读消息：1").waitFor();
    await receipt.waitFor();
    await text(inbox, question).waitFor();
    await page.evaluate(async () => {
      if (!(await fetch("/__fixture/continue", { method: "POST" })).ok) throw Error("无法继续执行");
    });
    await text(other, "已按决定继续核对").waitFor();
    await text(channelPanel, "工作已恢复 只看工作日").waitFor();
    await text(inbox, "工作已恢复 只看工作日").waitFor();
    await text(inbox, question).waitFor();
    await page.screenshot({ path: "receipt.png" });
    await status("未读消息：2").waitFor();
    await button(inbox, "查看原频道答复").click();
    await text(timeline.locator('[data-located="true"]'), "只看工作日").waitFor();
    await button(page, "回到最新消息").waitFor();
    await page.screenshot({ path: "answer-location.png" });
    await page.goBack();
    await checkReturn();
    await status("未读消息：2").waitFor();
    await status("待我处理：11").waitFor();
  } finally {
    await other.close();
  }
  return "inbox-e2e passed • 2 项目 12 频道 • 同一回执 • 0 次逐频道拉历史 • 刷新后保留新消息";
}
