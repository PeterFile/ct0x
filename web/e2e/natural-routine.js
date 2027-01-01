async page => {
  const role = (root, type, name) => root.getByRole(type, { name, exact: true });
  const button = (name, root = page) => role(root, "button", name);
  const text = (root, name) => root.getByText(name, { exact: true });
  const chat = role(page, "region", "消息时间线");
  const composer = role(page, "textbox", "消息");
  const cards = role(chat, "region", "定时工作方案");
  const team = role(chat, "region", "Bot 团队方案");
  const notices = chat.locator(".direct-routine-notice");
  const panel = role(page, "complementary", "Bot 详情");
  const errors = [];
  const visits = [];
  let decisions = 0;
  page.on("request", request => {
    if (request.method() !== "GET" && /\/(routines|schedules)(\/|$)/.test(new URL(request.url()).pathname)) decisions++;
  });
  page.on("pageerror", error => errors.push(error.message));
  const frame = () => page.evaluate(() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(() => done()))));
  const send = async content => {
    await composer.fill(content);
    const [reply] = await Promise.all([
      page.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname.endsWith("/messages")),
      composer.press("Enter"),
    ]);
    if (!reply.ok()) throw Error("发送请求失败 " + reply.status());
    return (await reply.json()).message;
  };
  const decide = async (control, action) => {
    const [reply] = await Promise.all([
      page.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname.includes("/routines/")),
      control.click(),
    ]);
    const body = reply.request().postDataJSON();
    if (!reply.ok() || !reply.request().headers()["idempotency-key"] || body.action !== action || !body.review_id ||
        Object.keys(body).length !== 2) throw Error("决策输入、幂等键或回执错误");
    return reply.json();
  };
  const preview = async (card, title, zone) => {
    await text(card, title).waitFor();
    const times = await card.locator("time").evaluateAll(nodes => nodes.map(node => node.dateTime));
    if (times.length !== 2 || !times[0] || times[0] !== times[1]) throw Error("两种时区的时刻不一致");
    const at = new Date(times[0]);
    if (!Number.isFinite(at.getTime()) || at <= new Date()) throw Error("展示了过去的预览时间");
    await text(card, "茉莉 · 花店例行工作").waitFor();
    await text(card, zone).first().waitFor();
    return times[0];
  };
  const capture = async (name, control) => {
    await page.mouse.move(1, 1);
    await frame();
    if (await text(chat, "提交结果待核对，请重新读取原方案。").count()) throw Error("原方案显示了未确认的提交");
    if (await panel.isVisible()) {
      await button("新建计划", panel).and(panel.locator("button:enabled")).waitFor();
      if (name !== "new-1440") await text(panel, "花店例行工作").waitFor();
    }
    await control.evaluate(node => node.scrollIntoView({ block: "center", behavior: "instant" }));
    await frame();
    if (await control.evaluate(node => node.tagName === "BUTTON")) await control.click({ trial: true });
    const bad = await control.evaluate(node => {
      const card = node.closest(".direct-routine") ?? node;
      if (document.documentElement.scrollWidth > innerWidth || card.scrollWidth > card.clientWidth + 1) return "横向溢出";
      const rect = node.getBoundingClientRect();
      if (!node.contains(document.elementFromPoint(rect.left + rect.width / 2, rect.top + rect.height / 2))) return "操作被遮挡";
      if (innerWidth <= 390 && node.tagName === "BUTTON" && rect.height < 44) return "触控高度不足";
    });
    await page.screenshot({ path: name + ".png", animations: "disabled" });
    if (bad) throw Error(name + " " + bad);
  };
  const checkBot = async (card, action, name) => {
    const link = button("查看 Bot 茉莉", card);
    const avatar = link.locator("svg.avatar-art");
    await avatar.waitFor();
    const size = await link.boundingBox();
    const width = page.viewportSize().width;
    if (!size || width <= 390 && Math.min(size.width, size.height) < 44) throw Error("Bot 入口触控范围不足");
    if (await link.textContent() !== "茉莉" || await card.locator("dd").first().textContent() !== "茉莉 · 花店例行工作") {
      throw Error("定时目标姓名或标题错误");
    }
    const before = decisions;
    if (name === "new-1440") await link.press("Enter");
    else await link.click();
    const profile = role(page, "region", "Bot 工作区");
    const matches = await role(profile, "textbox", "名称").inputValue() === "茉莉" &&
      await page.evaluate(id => new URLSearchParams(location.hash.slice(4)).get("bot") === id, botID);
    if (!matches) throw Error("打开了其他 Bot");
    await page.goBack();
    await link.waitFor();
    await frame();
    await page.screenshot({ path: "return-" + name + ".png", animations: "disabled" });
    if (!await link.evaluate(node => document.activeElement === node)) throw Error(name + " 未回焦至目标 Bot");
    if (decisions !== before || !await button(action, card).isEnabled()) throw Error("查看 Bot 导致定时工作被提交或不可编辑");
    visits.push(name);
    if (width === 1440 && !await panel.isVisible()) await button("Bot 侧栏").click();
  };
  const checkNotice = async (n, label) => {
    const notice = notices.nth(n);
    await text(notice, "销售日报").waitFor();
    const placed = await notice.evaluate(node => {
      const row = node.closest("article").getBoundingClientRect();
      const inner = node.getBoundingClientRect();
      return Math.abs(inner.left + inner.width / 2 - row.left - row.width / 2) <= 2 && !!node.querySelector("svg");
    });
    if (!placed || !(await notice.innerText()).includes(label)) throw Error("通知未居中或缺少时钟");
  };
  await page.setViewportSize({ width: 1440, height: 900 });
  await button("私聊 花店例行工作").click();
  await button("dr eggbot · 规划 Bot 团队").waitFor();
  await button("Bot 侧栏").click();
  await button("新建计划", panel).waitFor();
  await text(panel, "暂无定时工作").waitFor();
  const [response, first] = await Promise.all([
    page.waitForResponse(r => r.request().method() === "GET" && new URL(r.url()).pathname.includes("/routines/")),
    send("请在美东时间每个工作日早上九点汇总销售日报"),
  ]);
  const botID = (await response.json()).target.bot_id;
  if (!botID) throw Error("定时目标缺少 Bot 身份");
  const start = await preview(cards.nth(0), "周一至周五 09:00", "America/New_York");
  if (await notices.count() || await button("销售日报", panel).count()) throw Error("确认前已创建任务");
  await capture("new-1440", button("添加", cards.nth(0)));
  await checkBot(cards.nth(0), "添加", "new-1440");
  const added = await decide(button("添加", cards.nth(0)), "add");
  if (added.state !== "created" || added.source_id !== first.id || added.saved.next_at !== start ||
      added.saved.target.direct_chat_id !== first.direct_chat_id || added.saved.version !== 1) throw Error("添加回执或首次时间不匹配");
  await text(cards.first(), "已确认").waitFor();
  await checkNotice(0, "已创建定时工作");
  await button("销售日报", panel).waitFor();
  await capture("saved-1440", notices.first());
  for (const entry of [button("查看计划「销售日报」", notices.first()), button("查看计划", cards.first())]) {
    const before = decisions;
    await entry.click();
    const automation = role(page, "region", "自动化");
    const details = role(automation, "region", "计划详情");
    await text(details, "查看计划消息").click();
    await text(details, added.saved.target.content).waitFor();
    const params = new URLSearchParams(new URL(page.url()).hash.slice(4));
    if (params.get("page") !== "automation" || params.get("schedule") !== added.saved.id || params.get("direct") !== first.direct_chat_id) {
      throw Error("未定位原私聊确认的计划");
    }
    await page.goBack();
    await entry.waitFor();
    if (decisions !== before || !await panel.isVisible()) throw Error("查看计划产生写入或丢失原私聊侧栏");
  }
  await send("把销售日报改到北京时间每周一下午三点");
  const edit = cards.nth(1);
  const changed = await preview(edit, "每周一 15:00", "Asia/Shanghai");
  await text(edit, "周一至周五 09:00 · America/New_York").waitFor();
  await capture("edit-1440", button("确认修改", edit));
  await checkBot(edit, "确认修改", "edit-1440");
  const updated = await decide(button("确认修改", edit), "update");
  if (updated.state !== "updated" || updated.saved.id !== added.saved.id || updated.saved.next_at !== changed ||
      updated.saved.version !== 2 || updated.saved.target.content !== "汇总销售日报") throw Error("更新了错误的目标或时间");
  await text(edit, "已确认").waitFor();
  await checkNotice(1, "已更新定时工作");
  await panel.getByText("每周一 15:00 · Asia/Shanghai", { exact: true }).waitFor();
  await button("关闭详情", panel).click();
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.setViewportSize({ width: 390, height: 844 });
  await send("请在美东时间每逢礼拜二跟礼拜四上午九点汇总花圃报告");
  const complex = cards.nth(2);
  await text(complex, "花圃报告").waitFor();
  await capture("complex-390", button("忽略", complex));
  await checkBot(complex, "添加", "complex-390");
  await decide(button("忽略", complex), "dismiss");
  await text(complex, "已忽略").waitFor();
  const done = text(chat, "已核对本周花卉进货与销售记录。");
  for (let i = 0; i < 3; i++) {
    await send("汇总鲜花采购周报");
    await done.nth(i).waitFor();
    if (await team.count() || i < 2 && await cards.count() !== 3) throw Error("同轮重复建议或提前接手");
  }
  const suggested = cards.nth(3);
  await text(suggested, "建议定时接手").waitFor();
  await page.setViewportSize({ width: 320, height: 760 });
  await capture("suggested-320", button("添加", suggested));
  await checkBot(suggested, "添加", "suggested-320");
  await decide(button("忽略", suggested), "dismiss");
  await text(suggested, "已忽略").waitFor();
  await page.reload();
  await text(suggested, "已忽略").waitFor();
  await send("汇总鲜花采购周报");
  await done.nth(3).waitFor();
  if (await cards.count() !== 4 || await notices.count() !== 2 || await team.count()) throw Error("忽略后又出现了建议或写入");
  await page.setViewportSize({ width: 1440, height: 900 });
  for (const [i, period] of ["上周", "本周", "今天"].entries()) {
    await send("整理" + period + "的销售数据");
    if (i < 2) await done.nth(4 + i).waitFor();
  }
  await text(team, "销售专员").waitFor();
  if (await cards.count() !== 4 || await team.count() !== 1) throw Error("两种重复工作建议没有择一显示");
  await capture("specialist-1440", button("忽略", team));
  await button("忽略", team).click();
  await text(team, "已忽略").waitFor();
  if (errors.length || (await chat.innerText()).includes('"proposal"')) throw Error("脚本错误或显示了原始模型提案");
  if (decisions !== 4) throw Error("定时提交次数错误 " + decisions);
  return "natural-routine-e2e passed " + JSON.stringify({ initial: start, updated: changed, suggestions: 1, notices: 2, visits, decisions });
}
