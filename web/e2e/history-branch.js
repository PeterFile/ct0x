async entry => {
  if (new URL(entry.url()).hostname !== "127.0.0.1") throw Error("仅允许在本机测试服务上验证临时项目");
  const page = await entry.context().browser().newPage({ hasTouch: true, viewport: { width: 1440, height: 900 } });
  page.setDefaultTimeout(15000);
  const errors = [];
  page.on("pageerror", e => errors.push(e.message));
  page.on("console", msg => { if (msg.type() === "error") errors.push(msg.text()); });
  const button = (name, root = page) => root.getByRole("button", { name, exact: typeof name === "string" });
  const dialog = name => page.getByRole("dialog", { name, exact: true });
  const stream = page.getByRole("region", { name: "消息时间线" });
  const composer = page.getByRole("textbox", { name: "消息", exact: true });
  const text = value => stream.locator("[data-message]").getByText(value, { exact: true });
  const row = content => stream.locator("[data-message]").filter({ hasText: content });
  const inherited = stream.locator('[data-message][data-inherited="true"]');
  const back = button("返回原消息");
  const tree = page.locator("#project-list");
  const create = dialog("新建分支");
  const action = page.getByRole("menuitem", { name: "从此处分支", exact: true });
  const viewport = width => page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
  const location = () => page.evaluate(() => Object.fromEntries(new URLSearchParams(window.location.hash.split("?")[1])));
  const draft = async expected => {
    await composer.waitFor();
    if (await composer.inputValue() !== expected) throw Error("来源和分支的草稿混用或丢失");
  };
  const capture = async (name, target) => {
    await target.waitFor();
    const issue = await target.evaluate(async node => {
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
      const rect = node.getBoundingClientRect();
      const modal = node.closest("dialog");
      const timeline = document.querySelector('[role="region"][aria-label="消息时间线"]');
      if (document.documentElement.scrollWidth > innerWidth || modal && modal.scrollWidth > modal.clientWidth ||
        timeline && timeline.scrollWidth > timeline.clientWidth || rect.x < 0 || rect.right > innerWidth) return "横向溢出";
      const hit = document.elementFromPoint(rect.left + rect.width / 2, rect.top + rect.height / 2);
      if (!hit || !node.contains(hit)) return "没有滚到目标，或操作被遮挡";
    });
    await page.screenshot({ path: name + "-" + page.viewportSize().width + ".png", animations: "disabled" });
    if (issue) throw Error(name + " " + issue);
  };
  const checkContent = async (required, excluded) => {
    const actual = await stream.innerText();
    for (const marker of required) if (!actual.includes(marker)) throw Error("历史缺少 " + marker);
    for (const marker of excluded) if (actual.includes(marker)) throw Error("历史越过了选点或会话边界 " + marker);
    if (await stream.locator('a[href*="/attachments/"],img[src*="/attachments/"]').count() ||
      await button("仅允许本次", stream).count() || await button("拒绝本次", stream).count()) throw Error("旧附件或操作仍然可用");
  };
  const branch = async (target, title, count, { bot, model, touch, change } = {}) => {
    await target.scrollIntoViewIfNeeded();
    const id = await target.getAttribute("data-message");
    const menu = button("消息操作", target);
    if (touch) {
      await capture("touch-" + title, menu);
      await menu.tap();
      await action.tap();
    } else {
      await target.hover();
      await menu.click();
      await action.click();
    }
    await create.waitFor();
    if (change) await button("更换 Bot", create).click();
    if (bot) {
      await create.getByRole("searchbox", { name: "搜索 Bot" }).fill(bot);
      await button(bot, create).click();
    }
    if (model) {
      await button(/^选择 Agent 和模型，当前/, create).click();
      const picker = dialog("选择 Agent 和模型");
      await button("review", picker).click();
      await button("高", picker).click();
      await button("应用选择", picker).click();
      await button(/^选择 Agent 和模型，当前 .*review.*高/, create).waitFor();
    }
    await create.getByRole("textbox", { name: "分支名称", exact: true }).fill(title);
    const note = await create.innerText();
    if (!note.includes("包含这条消息") || !note.includes("不会重发")) throw Error("缺少分支的范围或重发说明");
    const submit = button("创建分支", create);
    if (model || touch) await capture("create-" + title, submit);
    const [response] = await Promise.all([
      page.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname === "/api/v1/direct-chats/branches"),
      submit.click(),
    ]);
    if (!response.ok()) throw Error("创建分支失败 " + response.status());
    const chat = await response.json();
    const sent = response.request().postDataJSON();
    const b = chat.branch;
    if (!id || !chat.id || !chat.project_id || chat.title !== title || chat.bot_name !== (bot || "林星") || chat.unread !== 0 ||
      sent.source.message_id !== id || b?.source.message_id !== id || !b.source_title || !b.anchor_message_id || b.anchor_message_id === id ||
      b.message_count !== count || chat.last_message_id !== b.anchor_message_id || chat.through_message_id !== b.anchor_message_id || chat.id === b.source.direct_chat_id) {
      throw Error(title + " 的来源、选点、Bot 或阅读位置不正确");
    }
    if (model && (b.model?.model !== "review" || b.model.thinking_level !== "high")) throw Error("同 Bot 的模型覆盖没有保存");
    await create.waitFor({ state: "hidden" });
    await stream.locator('[data-message="' + b.anchor_message_id + '"][data-inherited="true"]').waitFor();
    await back.waitFor();
    await stream.getByRole("separator", { name: "从这里开始分支" }).waitFor();
    await draft("");
    if ((await location()).direct !== chat.id || await inherited.count() !== Math.min(count, 50)) throw Error(title + " 首屏有遗漏或多余消息");
    return chat;
  };
  const send = async chat => {
    const content = "继续" + chat.title;
    await composer.fill(content);
    await composer.press("Enter");
    await text("已完成" + content).waitFor();
    await draft("");
  };
  const located = async chat => {
    const source = chat.branch.source;
    const target = stream.locator('[data-message="' + source.message_id + '"][data-located="true"][aria-current="location"]');
    await target.waitFor();
    const route = await location();
    if (route.message !== source.message_id || route.direct !== source.direct_chat_id || route.project !== source.project_id ||
      route.channel !== source.channel_id || route.subarea !== source.subarea_id) throw Error(chat.title + " 未返回正确来源");
    await capture("located-" + chat.title, target);
    if (!await target.evaluate(node => node === document.activeElement)) throw Error(chat.title + " 高亮后焦点没有回到原消息");
    return target;
  };
  const older = async () => {
    await button("加载更早的消息", stream).click();
    await text("第020笔对账记录").waitFor();
    await button("加载更早的消息", stream).click();
    await text("频道初版先看总额").waitFor();
  };
  try {
    await page.goto(entry.url());
    await button("项目", tree).click();
    const project = button("临时春季账本", tree);
    if (await project.getAttribute("aria-expanded") === "false") await project.click();
    await button("春季对账", tree).click();
    await text("频道改用月报").waitFor();
    await composer.fill("主频道草稿");
    const main = row("频道选中季度汇总");
    const trigger = button("消息操作", main);
    await main.hover();
    await trigger.press("Shift+F10");
    await action.press("Enter");
    await create.waitFor();
    await page.keyboard.press("Escape");
    await create.waitFor({ state: "hidden" });
    if (!await trigger.evaluate(node => document.activeElement === node)) throw Error("取消创建后未恢复消息操作的焦点");
    const channel = await branch(main, "频道复核", 109, { bot: "林星" });
    await checkContent(["第105笔对账记录", "频道选中季度汇总", "handlers[0](42)", "handlers?.[0](/ok/.test(s))", "rows[1](record)", "处理器[0](/ok/.test(s))", "账单预览"], ["频道改用月报", "thumbnail.png", "original.png"]);
    if (await inherited.locator('a[href*="/private/"], img[src*="/private/"]').count()) throw Error("本地缩略图或原图地址仍能访问");
    const inline = inherited.locator("p code").filter({ hasText: "handlers[0](42)" });
    const snippet = inherited.locator("pre code").filter({ hasText: "rows[1](record)" });
    await inline.waitFor();
    await snippet.scrollIntoViewIfNeeded();
    await capture("code", inherited.locator("pre").filter({ hasText: "rows[1](record)" }));
    const readable = await snippet.evaluate(node => {
      const parts = Array.from(node.getClientRects()).filter(part => part.width && part.height);
      return parts.length > 0 && parts.every(part =>
        node.contains(document.elementFromPoint(part.left + part.width / 2, part.top + part.height / 2)));
    });
    if (!readable) throw Error("继承的代码行被遮挡");
    await older();
    if (await inherited.count() !== 109) throw Error("长分支翻页后出现重复或缺失");
    await checkContent(["频道初版先看总额", "复核春季账单的日期和金额"], ["后台预算更新", "子区先看开票日", "子区后补汇率"]);
    await text("频道初版先看总额").scrollIntoViewIfNeeded();
    await capture("long-history", text("频道初版先看总额"));
    await send(channel);
    await composer.fill("频道分支草稿");
    await back.click();
    await located(channel);
    await draft("主频道草稿");
    await page.goBack();
    await text("已完成继续频道复核").waitFor();
    await draft("频道分支草稿");
    await page.goForward();
    await located(channel);
    await older();
    await viewport(390);
    const card = stream.locator(".message-subarea[data-message]").filter({ hasText: "复核春季账单的日期和金额" });
    await button("子区").tap();
    await dialog("子区").getByText(/子区后补汇率/).waitFor();
    await page.keyboard.press("Escape");
    await dialog("子区").waitFor({ state: "hidden" });
    const entryChat = await branch(card, "入口复核", 3, { bot: "周舟", touch: true });
    await checkContent(["频道初版先看总额", "复核春季账单的日期和金额"], ["第001笔对账记录", "子区选中付款日", "子区后补汇率"]);
    await send(entryChat);
    await composer.fill("保留入口草稿");
    const lookup = url => url.pathname.endsWith("/history") && url.searchParams.get("message_id") === entryChat.branch.source.message_id;
    let missing = true;
    await page.route(lookup, route => missing ? route.fulfill({ json: { items: [] } }) : route.continue());
    await back.tap();
    const retry = button("重新定位");
    await capture("missing", retry);
    if ((await location()).direct !== entryChat.id) throw Error("定位失败时离开了原分支");
    await draft("保留入口草稿");
    missing = false;
    await retry.tap();
    await located(entryChat);
    await button("加载中间消息", stream).waitFor();
    await page.reload();
    const originalEntry = await located(entryChat);
    await draft("主频道草稿");
    await button(/复核春季账单的日期和金额/, originalEntry).tap();
    await text("子区后补汇率").waitFor();
    await composer.fill("子区草稿");
    const area = await branch(row("子区选中付款日"), "子区复核", 2, { bot: "林星", touch: true });
    await checkContent(["子区先看开票日", "子区选中付款日", "吴桐"], ["频道初版先看总额", "其他子区的折扣", "子区后补汇率"]);
    await button("子区先看开票日", stream).tap();
    await stream.locator('[data-located="true"][data-inherited="true"]').filter({ hasText: "子区先看开票日" }).waitFor();
    await send(area);
    await back.tap();
    await located(area);
    await draft("子区草稿");

    await viewport(1440);
    await button("展开", tree).click();
    await button("私聊 春季原表", tree).click();
    await text("第二问的答复").waitFor();
    await text("首问迟到的汇总").waitFor();
    await row("工作已恢复").waitFor();
    await composer.fill("私聊原稿");
    const direct = await branch(row("私聊选中第二列"), "私聊复核", 2, { model: true });
    const originalFile = inherited.first();
    const excluded = ["首问迟到的汇总", "第二问的答复", "另一私聊的税率", "拒绝本次", "private-ledger", "/attachments/"];
    await checkContent(["核对原表第一列", "原表.csv", "私聊选中第二列"], [...excluded, "CLI 请求确认本次操作"]);
    for (const width of [1440, 1200, 900, 390]) {
      await viewport(width);
      await capture("private", back);
      if (width >= 1200) {
        const previous = button("分支 频道复核", tree);
        await previous.getByText("草稿", { exact: true }).waitFor();
        const aligned = await previous.evaluate(node => {
          const row = node.getBoundingClientRect();
          const labels = Array.from(node.querySelectorAll("small"));
          return labels.length >= 2 && labels.every(label => {
            const box = label.getBoundingClientRect();
            return box.right <= row.right && Math.abs(box.top + box.height / 2 - row.top - row.height / 2) < 2;
          });
        });
        if (!aligned) throw Error("分支、草稿或未读状态错行");
      }
    }
    await send(direct);
    await composer.fill("私聊分支草稿");
    const copyId = await originalFile.getAttribute("data-message");
    const child = await branch(originalFile, "再次复核", 1, { bot: "周舟", change: true, touch: true });
    if (child.branch.source.direct_chat_id !== direct.id || child.branch.source.message_id !== copyId || child.bot_id === direct.bot_id) {
      throw Error("二次分支没有从所选副本换用另一 Bot");
    }
    await checkContent(["核对原表第一列", "原表.csv"], [...excluded, "私聊选中第二列", "继续私聊复核"]);
    await send(child);
    await page.reload();
    await text("已完成继续再次复核").waitFor();
    await capture("child", back);
    await back.tap();
    await located(child);
    await draft("私聊分支草稿");
    await back.tap();
    await located(direct);
    await draft("私聊原稿");
    await viewport(1440);
    const question = await branch(row("工作已恢复"), "原题复核", 3);
    await checkContent(["CLI 请求确认本次操作", "私聊选中第二列"], [...excluded, "工作已恢复"]);
    await send(question);
    await capture("static-question", back);
    await button("展开", tree).click();
    await button("分支 再次复核", tree).click();
    await text("已完成继续再次复核").waitFor();
    await composer.fill("删除前未发送的草稿");

    await entry.setViewportSize({ width: 1440, height: 900 });
    const projects = entry.locator("#project-list");
    await button("项目", projects).click();
    await button("管理项目 临时春季账本", projects).click();
    await button("永久删除项目", entry).click();
    const remove = entry.getByRole("dialog", { name: "永久删除项目" });
    await remove.getByRole("textbox", { name: "输入名称 临时春季账本 确认" }).fill("临时春季账本");
    const [deleted] = await Promise.all([
      entry.waitForResponse(r => r.request().method() === "DELETE" && new URL(r.url()).pathname === "/api/v1/projects/" + channel.project_id),
      button("确认永久删除", remove).click(),
    ]);
    if (!deleted.ok()) throw Error("删除临时项目失败 " + deleted.status());
    await page.bringToFront();
    const readOnly = page.getByText(/此私聊仅保留只读历史/);
    const checkRetired = async (expected, marker) => {
      await readOnly.waitFor();
      await text(marker).waitFor();
      if ((await location()).direct !== expected || await composer.count() || await back.count() ||
        await button("添加附件").count() || await button("发送").count()) throw Error("只读会话仍可操作，或错误打开了另一会话");
      await checkContent([], ["private-ledger", "项目只用人民币核算", "删除前未发送的草稿"]);
      const source = row(marker);
      await source.hover();
      await button("消息操作", source).click();
      await page.getByRole("menu", { name: "消息操作" }).waitFor();
      if (await action.count()) throw Error("只读消息仍允许分支");
      await page.keyboard.press("Escape");
    };
    await checkRetired(child.id, "已完成继续再次复核");
    for (const item of [channel, entryChat, area, direct, question]) {
      await button("分支 " + item.title, tree).filter({ hasText: "只读" }).click();
      await checkRetired(item.id, "已完成继续" + item.title);
    }
    await button("私聊 春季原表", tree).filter({ hasText: "只读" }).click();
    await checkRetired(direct.branch.source.direct_chat_id, "第二问的答复");
    const file = text("原表.csv").first();
    if (await file.evaluate(node => !!node.closest("a[href],button:not([disabled]),[role=button]"))) throw Error("删除后仍可访问原附件");
    await capture("retired-source", readOnly);
    await button("分支 再次复核", tree).click();
    await viewport(390);
    await page.reload();
    await checkRetired(child.id, "已完成继续再次复核");
    await checkContent(["核对原表第一列", "原表.csv"], excluded);
    await capture("retired-child", readOnly);
    if (errors.length) throw Error("浏览器运行错误 " + errors.join("，"));
    return "history-branch-e2e passed";
  } finally {
    await page.close();
  }
}
