async page => {
  page.setDefaultTimeout(10000);
  const by = (host, role, name) => host.getByRole(role, { name, exact: true });
  const button = (host, name) => by(host, "button", name);
  const field = (host, name) => by(host, "textbox", name);
  const settings = by(page, "region", "工作区设置");
  const panel = by(page, "dialog", "频道成员");
  const home = by(page, "region", "Bot 工作区");
  const sidebar = page.locator("#project-list");
  const manage = () => page.getByRole("button", { name: /^频道成员/ }).click();
  const save = async (trigger, method, path) => {
    const [response] = await Promise.all([
      page.waitForResponse(r => r.request().method() === method && new URL(r.url()).pathname.endsWith(path)),
      trigger.click(),
    ]).catch(error => { throw Error(method + " " + path + " " + error.message); });
    if (!response.ok()) throw Error(method + " " + path + " 返回 " + response.status());
    return response.json();
  };
  const read = path => page.evaluate(async path => {
    const response = await fetch("/api/v1/" + path);
    if (!response.ok) throw Error("读取 " + path + " 返回 " + response.status);
    return response.json();
  }, path);
  const capture = async (stage, width, host) => {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await host.waitFor();
    const overflow = await host.evaluate(async el => {
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
      const rect = el.getBoundingClientRect();
      return document.documentElement.scrollWidth > innerWidth || el.scrollWidth > el.clientWidth ||
        rect.left < 0 || rect.right > innerWidth;
    });
    await page.screenshot({ path: stage + "-" + width + ".png", animations: "disabled" });
    if (overflow) throw Error(stage + " 横向溢出，宽度 " + width);
  };
  const chooseAvatar = async (shape, tint) => {
    await by(home, "radio", shape).check();
    await by(home, "radio", tint).check();
    await by(home, "img", "预览 " + tint + shape).waitFor();
  };
  const chooseModel = async (host, model) => {
    const trigger = host.getByRole("button", { name: /^选择 Agent/ });
    await trigger.click();
    const picker = by(page, "dialog", "选择 Agent 和模型");
    await button(picker, "测试助手").waitFor();
    if (host === home) {
      await picker.evaluate(el => Promise.all(el.getAnimations().map(animation => animation.finished)));
      const anchor = await trigger.boundingBox();
      const box = await picker.boundingBox();
      if (!anchor || !box || await settings.isVisible() || box.x >= anchor.x + anchor.width || box.x + box.width <= anchor.x ||
          Math.min(Math.abs(anchor.y - box.y - box.height), Math.abs(box.y - anchor.y - anchor.height)) > 12) {
        throw Error("Agent 选择器脱离首页 Bot 表单");
      }
    }
    await button(picker, "测试助手").click();
    if (model) {
      await button(picker, "自定义模型").click();
      await field(picker, "模型 ID").fill(model);
    }
    await button(picker, "应用选择").click();
  };

  const checkGreeting = async (bot, width) => {
    await by(page, "heading", bot.name).waitFor();
    const timeline = by(page, "region", "消息时间线");
    const greeting = "你好，我是" + bot.name + "，可以帮你" + bot.role + "。";
    await timeline.getByRole("article").filter({ hasText: greeting }).waitFor();
    await capture("bot-greeting-" + bot.name, width, timeline);
    const chat = new URLSearchParams(new URL(page.url()).hash.slice(4)).get("direct");
    if (!chat || chat !== bot.primary_chat_id) throw Error("创建 Bot 后没有进入主私聊");
    const { items } = await read("direct-chats/" + chat + "/messages");
    if (items.length !== 1 || items[0].content !== greeting || items[0].sender_id !== bot.id || items[0].source_kind !== "member" ||
        await timeline.getByRole("article").count() !== 1 || await by(page, "region", "主 Bot 跟进").count()) {
      throw Error("新 Bot 的私聊应只有它发出的一条问候");
    }
  };
  const name = "林星";
  const role = "核对原文和页码";
  const localRole = "复核引用日期";
  const editBot = async () => {
    await button(sidebar, "管理 " + name).click();
    await by(page, "menuitem", "编辑 Bot").click();
  };
  const changeName = async value => {
    const input = field(home, "名称");
    const controls = [input, field(home, "角色"), home.getByRole("button", { name: /^选择 Agent/ }), field(home, "技能")];
    const positions = () => Promise.all(controls.map(control => control.evaluate(el => el.getBoundingClientRect().top)));
    await input.focus();
    await page.evaluate(() => document.fonts.ready);
    const before = await positions();
    await input.fill(value);
    await home.getByText("未保存", { exact: true }).waitFor();
    const after = await positions();
    if (before.some((top, i) => top !== after[i])) throw Error("未保存提示改变了 Bot 表单位置");
  };
  await page.setViewportSize({ width: 1440, height: 900 });
  const firstBot = button(sidebar, "创建第一个 Bot");
  await capture("first-bot", 1440, firstBot);
  await firstBot.click();
  await field(home, "名称").waitFor();
  await button(home, "返回 Bot 列表").click();
  await button(sidebar, "会话").click();
  await button(page, "项目").click();
  await button(page, "群").click();
  await button(sidebar, "返回会话").click();
  await button(sidebar, "Bot").click();
  await button(sidebar, "从模板创建").click();
  await by(home, "searchbox", "搜索模板").fill("资料");
  await button(home, "资料校对").click();
  if (await field(home, "名称").inputValue() !== "资料校对" || await field(home, "角色").inputValue() !== role ||
      !await button(home, "移除 review").isVisible() || await field(home, "技能").inputValue() !== "") {
    throw Error("未预填模板的名称、角色和技能");
  }
  await changeName(name);
  await field(home, "公开职责").fill("核对引用");
  await chooseAvatar("星星", "蓝色");
  for (const width of [1440, 1200, 900, 390]) await capture("bot-form", width, home);
  await button(home, "返回 Bot 列表").click();
  const resume = button(home, "继续编辑");
  await resume.waitFor();
  const tint = by(home, "radio", "蓝色");
  if (!await tint.isChecked() || await tint.evaluate(el => getComputedStyle(el).opacity !== "0")) {
    throw Error("离开确认时原生单选框遮住头像选项或丢失已选颜色");
  }
  await resume.click();
  await by(home, "img", "预览 蓝色星星").waitFor();
  const saveBot = button(home, "创建 Bot");
  const bot = await save(saveBot, "POST", "/api/v1/bots");
  if (!bot.id || !bot.workspace_id || !bot.template_profile_id || bot.name !== name || bot.role !== role || bot.public_role !== "核对引用" ||
      bot.provider_id !== "test" || bot.model !== "proofread" || bot.skills?.join() !== "review" ||
      bot.avatar?.shape !== "star" || bot.avatar.tint !== "blue") throw Error("模板创建的 Bot 身份或资料不符");
  await checkGreeting(bot, 390);
  await button(page, "展开侧栏").click();
  await button(sidebar, name).waitFor();
  if (!bot.primary || await firstBot.count()) throw Error("首个 Bot 未自动成为主 Bot，或首次创建入口未收起");
  await button(sidebar, name).locator(".tree-primary-star").waitFor();
  await capture("bots", 390, sidebar);
  await page.setViewportSize({ width: 1440, height: 900 });
  await button(sidebar, "新建 Bot").click();
  await changeName("小叶");
  await field(home, "角色").fill("汇总审阅意见");
  await chooseModel(home);
  const blank = await save(saveBot, "POST", "/api/v1/bots");
  if (!blank.id || blank.id === bot.id || blank.name !== "小叶" || blank.role !== "汇总审阅意见" || blank.template_profile_id ||
      blank.provider_id !== "test" || blank.model || blank.skills?.length) throw Error("空白 Bot 混入模板资料");
  await checkGreeting(blank, 1440);
  await button(sidebar, "小叶").waitFor();
  if (blank.primary) throw Error("后建的 Bot 取代了主 Bot");
  await button(sidebar, "管理 小叶").click();
  const selected = await save(by(page, "menuitem", "设为主 Bot"), "PUT", "/bots/" + blank.id + "/primary");
  if (!selected.primary || selected.id !== blank.id) throw Error("主 Bot 回执不符");
  await button(sidebar, "小叶").locator(".tree-primary-star").waitFor();
  if (await sidebar.locator(".tree-primary-star").count() !== 1 || (await read("bots/" + bot.id)).primary) {
    throw Error("工作区主 Bot 必须唯一");
  }
  await capture("bots", 1440, sidebar);
  await button(sidebar, "工作区设置").click();
  if (await settings.getByRole("button", { name: /Bot 管理|Bot 与模板/ }).count()) throw Error("设置仍有重复的 Bot 入口");
  await button(settings, "返回工作区").click();
  await button(sidebar, "新建 Bot").click();
  await button(home, "复制已有 Bot").click();
  await button(home, name).click();
  await field(home, "名称").fill("林星副本");
  const duplicate = await save(saveBot, "POST", "/api/v1/bots");
  if (!duplicate.id || duplicate.id === bot.id || duplicate.primary || duplicate.template_profile_id ||
      duplicate.role !== role || duplicate.model !== bot.model || duplicate.skills?.join() !== "review" ||
      duplicate.public_role !== bot.public_role || duplicate.avatar?.shape !== "star" ||
      (await read("bots/" + bot.id)).name !== name) throw Error("副本未保留原配置或改写原 Bot");
  await checkGreeting(duplicate, 1440);
  await button(sidebar, "新建 Bot").click();
  await button(home, "使用模板").click();
  const manageTemplates = button(home, "管理模板");
  await manageTemplates.click();
  const templates = by(page, "dialog", "管理模板");
  const templateRow = by(templates, "article", "资料校对");
  await button(templateRow, "编辑模板").click();
  await field(templates, "角色").fill("只查新稿");
  await button(templates, "移除 review").click();
  await field(templates, "技能").fill("draft");
  const template = await save(button(templates, "保存更改"), "PUT", "/agent-profiles/" + bot.template_profile_id);
  if (template.role !== "只查新稿" || template.skills?.join() !== "draft") throw Error("模板修改未保存");
  await templateRow.waitFor();
  await button(templates, "关闭").click();
  await templates.waitFor({ state: "hidden" });
  if (!await manageTemplates.evaluate(el => document.activeElement === el)) throw Error("关闭模板未回到触发器");
  await button(home, "返回 Bot 列表").click();
  await editBot();
  await field(home, "角色").waitFor();
  await page.reload();
  if (await field(home, "角色").inputValue() !== role || await field(home, "公开职责").inputValue() !== "核对引用") {
    throw Error("刷新 Bot 编辑页后公开职责或角色改变");
  }
  const persisted = await read("bots/" + bot.id);
  if (!(await read("bots/" + blank.id)).primary || persisted.primary) throw Error("刷新后主 Bot 改变");
  if (persisted.id !== bot.id || persisted.role !== role || persisted.skills?.join() !== "review" ||
      persisted.avatar?.shape !== "star" || persisted.avatar.tint !== "blue") throw Error("改模板后 Bot 资料发生变化");
  await button(home, "返回 Bot 列表").click();
  await button(sidebar, "会话").click();
  await button(sidebar, "项目").click();
  await button(sidebar, "测试").click();
  await button(sidebar, "群").click();

  const dialog = page.getByRole("dialog", { name: /^(选用已有 Bot|将 Bot 加入频道)$/ });
  const selectBot = async label => {
    await button(panel, "添加 Bot").click();
    await by(page, "menuitem", "选用已有 Bot").click();
    await by(dialog, "searchbox", "搜索 Bot").fill(label);
    await button(dialog, label).click();
  };
  const join = async label => {
    const member = await save(button(dialog, "加入频道"), "POST", "/members");
    if (!member.id || member.bot_id !== bot.id || member.name !== label || member.status !== "active" ||
        member.provider_id !== "test" || member.skills?.join() !== "review") throw Error("频道成员未关联原 Bot");
    await panel.getByRole("article").filter({ has: button(page, "设置 " + label + " 的 Agent") })
      .getByRole("button", { name: "成员头像 " + label + " " + member.role, exact: true }).waitFor();
    return member;
  };
  const channel = member => "projects/" + member.project_id + "/channels/" + member.channel_id;
  const checkInherited = member => {
    if (member.role !== role || member.model !== "proofread" || member.bot_overrides?.role || member.bot_overrides?.model ||
        member.avatar?.shape !== "star" || member.avatar.tint !== "blue") throw Error("频道没有继承 Bot 默认配置");
  };
  await manage();
  await selectBot(name);
  const first = await join(name);
  checkInherited(first);
  await button(panel, "关闭成员列表").click();
  await button(page, "复审").click();
  await by(page, "heading", "复审").waitFor();
  await manage();
  await page.setViewportSize({ width: 390, height: 844 });
  await selectBot(name);
  const roleOverride = by(page, "switch", "覆盖角色");
  const modelOverride = by(page, "switch", "覆盖模型");
  if (!await roleOverride.evaluate(el => el === document.activeElement)) throw Error("未聚焦覆盖角色开关");
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.keyboard.press("Space");
  await button(dialog, "返回 Bot 列表").click();
  await button(dialog, "继续编辑").click();
  await field(page, "频道角色").fill(localRole);
  await modelOverride.press("Enter");
  await chooseModel(dialog, "cross-check");
  await capture("bot-overrides", 390, dialog);
  await page.emulateMedia({ reducedMotion: null });
  const second = await join(name);
  if (second.id === first.id || second.channel_id === first.channel_id || second.role !== localRole ||
      second.model !== "cross-check" || second.bot_overrides?.role !== localRole ||
      second.bot_overrides.model?.model !== "cross-check") throw Error("复审频道未单独保存角色和模型");
  const original = await read(channel(first) + "/members");
  if (original.items.length !== 1 || original.items[0].id !== first.id) throw Error("复用 Bot 改变了原频道成员");
  checkInherited(original.items[0]);
  await button(panel, "关闭成员列表").click();
  const input = field(page, "消息");
  await input.fill("@");
  await button(page, name + " " + localRole).click();
  await page.keyboard.insertText(" 请复核引用日期。");
  const { message } = await save(button(page, "发送"), "POST", "/messages");
  if (message.recipient_member_ids?.join() !== second.id) throw Error("消息没有发给复审频道的 Bot");
  const timeline = by(page, "region", "消息时间线");
  const answer = timeline.getByRole("article").filter({ has: page.getByText("已收到", { exact: true }) });
  const checkHistory = async () => {
    const author = answer.getByText(name, { exact: true });
    await author.waitFor();
    await answer.locator('[data-shape="star"]').waitFor();
    if (await author.getAttribute("data-member-tint") !== "blue") throw Error("历史消息未保留原 Bot 的头像颜色");
  };
  await checkHistory();
  await capture("bot-reply", 390, timeline);
  await page.reload();
  await checkHistory();
  await manage();
  await button(panel, "设置 " + name + " 的 Agent").click();
  const editing = by(page, "dialog", "编辑频道配置");
  await editing.waitFor();
  if (await roleOverride.getAttribute("aria-checked") !== "true" || await modelOverride.getAttribute("aria-checked") !== "true" ||
      await field(editing, "频道角色").inputValue() !== localRole || !(await editing.innerText()).includes("cross-check")) {
    throw Error("刷新后频道覆盖配置丢失");
  }
  await roleOverride.click();
  await modelOverride.click();
  const reset = await save(button(editing, "保存频道配置"), "PATCH", "/members/" + second.id);
  checkInherited(reset);
  await editing.waitFor({ state: "hidden" });
  await panel.getByRole("article").filter({ has: button(page, "设置 " + name + " 的 Agent") })
    .getByRole("button", { name: "成员头像 " + name + " " + role, exact: true }).waitFor();
  await button(panel, "成员操作 " + name).click();
  await by(page, "menuitem", "将" + name + "移出频道").click();
  const left = await save(button(panel, "确认移出" + name), "DELETE", "/members/" + second.id);
  if (left.id !== second.id || left.status !== "left") throw Error("移出了错误的频道成员");
  await by(panel, "article", name + " 已退出").waitFor();
  await button(panel, "关闭成员列表").click();
  await page.setViewportSize({ width: 1440, height: 900 });

  await button(sidebar, "Bot").click();
  await editBot();
  const renamed = "林青";
  await changeName(renamed);
  await chooseAvatar("叶子", "绿色");
  const updated = await save(button(home, "保存更改"), "PUT", "/bots/" + bot.id);
  if (updated.id !== bot.id || updated.name !== renamed || updated.avatar?.shape !== "leaf" ||
      updated.avatar.tint !== "green") throw Error("修改 Bot 身份或头像失败");
  await button(sidebar, renamed).waitFor();
  const active = await read(channel(first) + "/members");
  if (active.items.length !== 1 || active.items[0].id !== first.id || active.items[0].name !== renamed ||
      active.items[0].avatar?.shape !== "leaf") throw Error("仍在原频道的 Bot 没有同步最新身份");
  await manage();
  await selectBot(renamed);
  const rejoined = await join(renamed);
  if (rejoined.id === second.id || rejoined.channel_id !== second.channel_id || rejoined.avatar?.shape !== "leaf") {
    throw Error("再次加入频道时没有保留独立的成员记录");
  }
  await page.reload();
  await manage();
  await button(panel, "设置 " + renamed + " 的 Agent").waitFor();
  await by(panel, "article", name + " 已退出").waitFor();
  await checkHistory();
  const history = await read(channel(second) + "/history");
  const replies = history.items.filter(item => item.content === "已收到");
  const runs = await read("me/agent-runs?member_id=" + second.id);
  if (replies.length !== 1 || replies[0].sender_id !== second.id || runs.items.length !== 1 ||
      runs.items[0].trigger?.id !== message.id || runs.items[0].reply_message_id !== replies[0].id ||
      runs.items[0].member_id !== second.id || runs.items[0].member_name !== name) {
    throw Error("重新加入后原回复丢失、重复或归属错误");
  }
  await capture("bot-history", 1440, panel);
  return "bot-e2e passed";
}
