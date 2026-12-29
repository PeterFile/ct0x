async page => {
  page.setDefaultTimeout(10000);
  const by = (host, role, name) => host.getByRole(role, { name, exact: true });
  const button = (name, host = page) => by(host, "button", name);
  const home = by(page, "region", "Bot 工作区");
  const promotion = by(page, "region", "提升为项目经验");
  const field = name => promotion.getByLabel(name, { exact: true });
  const row = text => home.getByRole("article").filter({ hasText: text });
  const timeline = by(page, "region", "消息时间线");
  const notice = "已确认一条来自 Bot 记忆的项目经验。";
  const canceled = "尚未确认的试排方案。";
  const errors = [];
  let confirmations = 0;
  page.on("pageerror", error => errors.push(error.message));
  page.on("request", request => {
    const path = new URL(request.url()).pathname;
    if (request.method() === "POST" && path.endsWith("/memory/promotions")) confirmations++;
    if (request.method() === "POST" && /\/(memory\/actions|project-experiences|share)$/.test(path) ||
        request.method() === "PUT" && path.includes("/documents/")) errors.push("提升时调用了其他写入接口");
  });
  const read = path => page.evaluate(async path => {
    const response = await fetch(path);
    if (!response.ok) throw Error("读取失败 " + response.status);
    const result = await response.json();
    if (!Array.isArray(result.items) || result.next_cursor) throw Error("未拿到完整的测试记录");
    return result.items;
  }, path);
  const matches = (value, expected) => Object.entries(expected).every(([key, text]) => value?.[key] === text);
  const capture = async (stage, width, target) => {
    await target.waitFor();
    const issue = await target.evaluate(async el => {
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
      const box = el.getBoundingClientRect();
      const hit = document.elementFromPoint(box.left + box.width / 2, box.top + box.height / 2);
      if (!el.contains(hit) || box.top < 0 || box.bottom > innerHeight) return "重要提示或操作不可见";
      const root = el.closest('[aria-label="提升为项目经验"],[aria-label="经验详情"]') ?? el;
      if (document.documentElement.scrollWidth > innerWidth || root.scrollWidth > root.clientWidth ||
          box.left < 0 || box.right > innerWidth) return "横向溢出";
    });
    await page.screenshot({ path: stage + "-" + width + ".png", animations: "disabled" });
    if (issue) throw Error(stage + " 在 " + width + " 像素宽度下" + issue);
  };

  await page.setViewportSize({ width: 1440, height: 900 });
  await button("项目").click();
  for (const [width, channel, report, reader] of [[1440, "群", "周报", "小周"], [390, "复审", "月报", "小月"]]) {
    await button(channel).click();
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    const composer = by(page, "form", "发到 #" + channel);
    await composer.waitFor();
    const origin = await timeline.getByRole("article").filter({ hasText: "核对报告页码" }).getAttribute("data-message");
    if (width === 390) await button("展开侧栏").click();
    await button("返回会话").click();
    await button("Bot").click();
    await button("管理 林星").click();
    await by(page, "menuitem", "Bot 文档").click();
    await by(home, "tab", "记忆").click();
    const [loaded] = await Promise.all([
      page.waitForResponse(r => /^\/api\/v1\/bots\/[^/]+\/memory$/.test(new URL(r.url()).pathname) && r.ok()),
      button("管理记忆", home).click(),
    ]);
    const memory = await loaded.json();
    const path = new URL(loaded.url()).pathname + "/promotions";
    const handwritten = memory.items.find(item => item.content === report + "手稿保留批注。");
    const approved = memory.items.find(item => item.content === report + "校对底稿含内部页码。");
    if (!handwritten || handwritten.source || !origin || approved?.source?.message_id !== origin ||
        !approved.project_id || !approved.channel_id) throw Error("手稿或已批准建议与当前频道原始消息不符");
    const expired = row("失效的页码规则。");
    await expired.getByText("已过期", { exact: true }).waitFor();
    if (await button("提升为项目经验", expired).count()) throw Error("已过期的记忆仍可提升");
    const scope = { project_id: approved.project_id, channel_id: approved.channel_id };
    const project = "/api/v1/projects/" + scope.project_id;
    const snapshot = () => Promise.all([
      read(project + "/channels/" + scope.channel_id + "/messages"),
      read(project + "/project-experiences?channel_id=" + scope.channel_id),
      read("/api/v1/me/agent-runs?project_id=" + scope.project_id + "&channel_id=" + scope.channel_id),
    ]);
    const [history, existing, runs] = await snapshot();
    if (existing.length || runs.length !== 1 || runs[0].state !== "succeeded" ||
        !history.some(message => message.id === origin)) throw Error("初始经验、运行状态或来源消息不符");
    const privateText = [canceled, "个人偏好先看附录。", "私有设定先核对页脚。", approved.source.source,
      ...memory.items.map(item => item.content)];
    const saved = [];
    const previous = confirmations;
    const verify = async () => {
      const [messages, items, current] = await snapshot();
      if (current.length !== runs.length || current[0].id !== runs[0].id || current[0].state !== runs[0].state) {
        throw Error("提升期间意外唤醒了成员");
      }
      if (items.length !== saved.length || confirmations !== previous + saved.length) throw Error("确认次数或项目经验数量不符");
      for (const { record, source, fields } of saved) {
        const item = items.find(item => item.id === record.id);
        if (!matches(item, fields) || !matches(item?.memory_source, source) ||
            item.original_message_id !== record.original_message_id) throw Error("经验复读丢失了公开字段或来源");
      }
      const added = messages.filter(item => !history.some(before => before.id === item.id));
      const count = saved.length ? 1 : 0;
      if (messages.length !== history.length + count || added.length !== count ||
          count && (!matches(added[0], { ...scope, id: saved[0].record.original_message_id,
            sender_id: "platform", source_kind: "platform", content: notice }) || added[0].recipient_member_ids?.length)) {
        throw Error("手稿确认应只新增一条原样系统记录，取消和复用原消息都不应留言");
      }
      const visible = JSON.stringify([messages, items, current]);
      if (privateText.some(text => visible.includes(text))) throw Error("频道消息、经验或运行记录泄露了未确认资料");
      const stored = await page.evaluate(values => values.some(text => JSON.stringify(localStorage).includes(text) ||
        JSON.stringify(sessionStorage).includes(text)), privateText);
      if (stored) throw Error("浏览器存储中出现了私有资料或已取消草稿");
      if (errors.length) throw Error(errors.join("\n"));
    };
    const submit = async (label, url, expected, status) => {
      const [response] = await Promise.all([
        page.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname === url),
        button(label, promotion).click(),
      ]);
      const body = response.request().postDataJSON();
      if (response.status() !== status || !matches(body, expected) || Object.keys(body).length !== Object.keys(expected).length) {
        throw Error(label + "的字段或状态不符，HTTP " + response.status());
      }
      return response.json();
    };

    for (const item of [handwritten, approved]) {
      const reuse = item === approved;
      const kind = reuse ? "原文" : "手稿";
      const trigger = button("提升为项目经验", row(item.content));
      const fields = { ...scope, problem: report + kind + "如何标页", decision: report + (reuse ? "附录单独编号。" : "封面不计页码。"),
        component: report + "排版", applicable_version: "v2", conditions: "仅限纸质版" };
      const preview = async decision => {
        await trigger.click();
        const projectSelect = by(promotion, "combobox", "目标项目");
        const channelSelect = by(promotion, "combobox", "目标频道");
        if (reuse) {
          await by(channelSelect, "option", channel).waitFor({ state: "attached" });
          if (!await projectSelect.isDisabled() || !await channelSelect.isDisabled()) throw Error("频道记忆仍能扩大目标范围");
        } else {
          await projectSelect.selectOption(scope.project_id);
          await channelSelect.selectOption(scope.channel_id);
        }
        if (await projectSelect.inputValue() !== scope.project_id || await channelSelect.inputValue() !== scope.channel_id ||
            await field("确认的结论").inputValue() !== item.content) throw Error("提升默认内容或目标范围不符");
        await field("问题").fill(fields.problem);
        await field("确认的结论").fill(decision);
        await field("适用组件").fill(fields.component);
        await field("适用版本").fill(fields.applicable_version);
        await field("适用或失效条件").fill(fields.conditions);
        const body = { ...fields, decision, base_revision: memory.revision, id: item.id };
        const result = await submit("预览提升", path + "/preview", body, 200);
        await button("确认提升", promotion).waitFor();
        const text = await promotion.innerText();
        if (!result.preview_id || !matches(result, { ...body, bot_id: memory.bot_id, project_name: "测试",
            channel_name: channel, source_revision: item.source_revision }) ||
            (reuse ? result.original_message_id !== origin || result.notice || !text.includes(origin) || text.includes(notice)
              : result.notice !== notice || result.original_message_id) ||
            ["测试", channel, fields.problem, decision, fields.component, fields.applicable_version, fields.conditions].some(value => !text.includes(value))) {
          throw Error("预览缺少目标、可公开内容或正确的来源说明");
        }
        if (privateText.some(value => value !== decision && text.includes(value))) throw Error("预览仍显示非公开原文或出处");
        await verify();
        return result;
      };
      await preview(canceled);
      if (reuse) await page.keyboard.press("Escape");
      else await button("取消", promotion).click();
      await button("放弃草稿", promotion).click();
      await promotion.waitFor({ state: "hidden" });
      if (!await trigger.evaluate(el => el === document.activeElement)) throw Error("放弃草稿后焦点没有回到提升按钮");
      await verify();
      const result = await preview(fields.decision);
      await capture(reuse ? "reuse" : "notice", width, promotion.getByText(reuse ? "复用原始消息" : notice));
      const record = await submit("确认提升", path, { ...result, confirm: true }, 201);
      const source = { bot_id: memory.bot_id, source_memory_id: item.id, source_revision: item.source_revision, system_receipt: !reuse };
      if (!record.id || !matches(record, fields) || !matches(record.memory_source, source) ||
          !record.original_message_id || (record.original_message_id === origin) !== reuse) throw Error("确认回执缺失公开字段或记忆来源");
      await promotion.getByText("已提升为项目经验").waitFor();
      await button("完成", promotion).click();
      await promotion.waitFor({ state: "hidden" });
      saved.push({ record, source, fields });
      await verify();
    }
    await button("返回 Bot 列表", home).click();
    await home.waitFor({ state: "hidden" });
    if (width === 390) await button("折叠侧栏").click();
    else {
      await button("会话").click();
      await button("项目").click();
    }
    await composer.waitFor();
    await timeline.getByText(notice, { exact: true }).waitFor();
    for (const { record, source, fields } of saved) {
      await button("频道侧栏").click();
      await button("项目经验").click();
      await page.getByRole("button", { name: new RegExp(fields.problem) }).click();
      const detail = by(page, "region", "经验详情");
      const link = button(source.system_receipt ? "查看系统确认记录" : "查看原始消息", detail);
      await link.waitFor();
      const identifiers = detail.getByText("收录时间与技术标识", { exact: true });
      if ((await detail.innerText()).includes(source.source_memory_id)) throw Error("技术标识未默认折叠");
      await identifiers.click();
      const text = await detail.innerText();
      if (["Bot 记忆", "来源版本", source.source_revision, source.source_memory_id, fields.problem, fields.decision,
        fields.component, fields.applicable_version, fields.conditions].some(value => !text.includes(value)) ||
          privateText.some(value => text.includes(value))) throw Error("项目经验详情缺少来源或公开字段，或直接展示私有原文");
      await identifiers.click();
      const lookup = detail.getByText("查看来源记忆", { exact: true });
      const original = memory.items.find(item => item.id === source.source_memory_id);
      await lookup.click();
      const selected = detail.getByText(original.content, { exact: true });
      await selected.waitFor();
      const expanded = await detail.innerText();
      if (memory.items.some(item => item.id !== original.id && expanded.includes(item.content))) {
        throw Error("查看来源记忆时展示了其他条目");
      }
      await lookup.click();
      await selected.waitFor({ state: "hidden" });
      await link.scrollIntoViewIfNeeded();
      await capture(source.system_receipt ? "receipt" : "origin", width, link);
      await link.click();
      const located = timeline.locator('article[data-located="true"]');
      await located.getByText(source.system_receipt ? notice : "核对报告页码", { exact: true }).waitFor();
      if (await located.getAttribute("data-message") !== record.original_message_id) throw Error("经验详情定位到了错误消息");
    }
    await verify();
    await by(page, "textbox", "消息").fill("@" + reader);
    await by(page, "group", "选择要提及的成员").getByRole("button", { name: new RegExp(reader) }).click();
    await page.keyboard.insertText(" 请复核本频道的项目经验。");
    await button("发送", composer).click();
    const reply = timeline.getByRole("article").filter({ hasText: saved[0].fields.decision }).filter({ hasText: saved[1].fields.decision });
    await reply.waitFor();
    const [messages, , active] = await snapshot();
    const run = active.find(run => run.member_name === reader);
    const published = JSON.stringify([messages, active]);
    if (messages.length !== history.length + 3 || active.length !== runs.length + 1 || run?.state !== "succeeded" ||
        run.reply?.id !== await reply.getAttribute("data-message") || privateText.some(text => published.includes(text))) {
      throw Error("显式提问后未得到唯一的普通成员回复，或泄露了私有内容");
    }
    for (const { fields } of saved) {
      if ([fields.problem, fields.decision, fields.component, fields.applicable_version, fields.conditions]
        .some(text => !run.reply.content.includes(text))) throw Error("普通成员未读到完整的本频道经验");
    }
    await page.screenshot({ path: "next-turn-" + width + ".png", animations: "disabled" });
  }
  if (errors.length || confirmations !== 4) throw Error(errors.join("\n") || "提升次数不符");
  return "bot-memory-promotion-e2e passed";
}
