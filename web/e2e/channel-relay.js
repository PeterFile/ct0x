async page => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const button = name => page.getByRole("button", { name, exact: true });
  await button("项目").click();
  await page.getByRole("button", { name: /^(创建空白项目|新建项目)$/ }).click();
  await page.getByRole("textbox", { name: "项目名称", exact: true }).fill("Agent 空间开发");
  await button("创建").click();
  await page.getByRole("heading", { name: "日常", exact: true }).waitFor();
  await page.route("**/api/v1/providers", async route => {
    const response = await route.fetch();
    const agents = await response.json();
    await route.fulfill({ response, json: [
      { id: "codex", display_name: "Codex", install: "unchecked", models: [
        { id: "atlas", name: "Atlas", is_default: true, thinking_levels: ["minimal", "low", "medium", "high", "xhigh"], default_thinking_level: "medium" },
        { id: "atlas-mini", name: "Atlas Mini", thinking_levels: ["low", "high"] },
        { id: "swift", name: "Swift" },
        { id: "legacy", is_hidden: true },
      ] },
      { id: "claude", display_name: "Claude Code", install: "unchecked", models: [{ id: "sonnet", name: "Sonnet", thinking_levels: ["low", "high"] }] },
      { id: "gemini", display_name: "Gemini CLI", install: "unchecked" },
      { id: "pi", display_name: "Pi", install: "unchecked", connection: {
        candidates: [{ provider: "local", model: "basic", local_http: true }],
        resolved_model: { provider: "local", model: "basic" },
      } }, ...agents, { id: "offline", display_name: "离线测试", install: "missing" },
    ] });
  });
  const memberButton = page.getByRole("button", { name: /^频道成员/ });
  const members = page.getByRole("dialog", { name: "频道成员", exact: true });
  await memberButton.click();
  await members.getByRole("button", { name: "添加 Bot" }).click();
  await page.getByRole("menuitem", { name: "浏览模板" }).click();
  const pickerDialog = page.getByRole("dialog", { name: "浏览模板", exact: true });
  const search = pickerDialog.getByRole("searchbox", { name: "搜索模板" });
  await pickerDialog.getByRole("button", { name: "管理模板" }).focus();
  const searchStyle = node => {
    const field = node.closest(".ui-text-control");
    return Promise.all(field.getAnimations().map(animation => animation.finished)).then(() => {
      const css = getComputedStyle(field);
      return [css.boxShadow, field.offsetWidth, getComputedStyle(node).outlineStyle];
    });
  };
  const [before, width] = await search.evaluate(searchStyle);
  await search.focus();
  const [focused, currentWidth, outline] = await search.evaluate(searchStyle);
  if (!await search.evaluate(el => el === document.activeElement) || before === focused || width !== currentWidth || outline !== "none") {
    throw Error("模板搜索应显示共享输入框焦点且尺寸不变");
  }
  await search.press("Tab");
  const manage = pickerDialog.getByRole("button", { name: "管理模板" });
  await manage.click();
  const templates = page.getByRole("dialog", { name: "管理模板", exact: true });
  await button("新建模板").click();
  const profileTrigger = templates.getByRole("button", { name: /^选择 Agent/ });
  await profileTrigger.click();
  const profilePicker = page.getByRole("dialog", { name: "选择 Agent 和模型", exact: true });
  const pi = profilePicker.getByRole("button", { name: "Pi", exact: true });
  await pi.waitFor();
  await profilePicker.evaluate(el => Promise.all(el.getAnimations().map(animation => animation.finished)));
  const origin = await profilePicker.boundingBox();
  await pi.click();
  await profilePicker.getByRole("button", { name: "Pi", pressed: true }).waitFor();
  const selected = await profilePicker.boundingBox();
  if (!await profileTrigger.isVisible() || !origin || !selected || origin.x !== selected.x || origin.y !== selected.y ||
      origin.height !== selected.height || await page.getByText(/HTTP 会明文传输/).count()) {
    throw Error("选择 Pi 后模板或选择器位置发生变化，或出现 HTTP 提醒");
  }
  await profilePicker.getByRole("searchbox").fill("atlas-mini");
  await profilePicker.getByRole("button", { name: /^Atlas Mini/ }).click();
  await profilePicker.getByRole("button", { name: "低", exact: true }).click();
  await page.screenshot({ path: "template-picker.png" });
  await profilePicker.getByRole("button", { name: "应用选择" }).click();
  if (!(await profileTrigger.innerText()).includes("Codex Atlas Mini 低")) throw Error("模板未回填三栏选择");
  await page.screenshot({ path: "template-selection.png" });
  const templateName = "核对列名";
  await templates.getByRole("textbox", { name: "名称", exact: true }).fill(templateName);
  await templates.getByRole("textbox", { name: "角色", exact: true }).fill("检查列名和数据类型");
  const saveProfile = page.waitForResponse(response => response.request().method() === "POST" &&
    new URL(response.url()).pathname === "/api/v1/agent-profiles" && response.status() === 201);
  await button("创建模板").click();
  const created = await (await saveProfile).json();
  if (!created.id || created.name !== templateName || created.provider_id !== "codex" ||
      created.model !== "atlas-mini" || created.thinking_level !== "low") throw Error("模板保存值不符");
  const row = templates.getByRole("article", { name: templateName });
  const archive = row.getByRole("button", { name: "归档", exact: true });
  await archive.click();
  const cancel = row.getByRole("button", { name: "取消" });
  if (!await cancel.evaluate(el => el === document.activeElement)) throw Error("确认时未聚焦取消");
  await page.keyboard.press("Escape");
  if (!await archive.evaluate(el => el === document.activeElement)) throw Error("取消归档未回到模板");
  await archive.click();
  const archived = page.waitForResponse(response => response.request().method() === "DELETE" &&
    new URL(response.url()).pathname === "/api/v1/agent-profiles/" + created.id && response.ok());
  await page.screenshot({ path: "template-archive.png" });
  await row.getByRole("button", { name: "确认归档" }).click();
  const receipt = await (await archived).json();
  if (receipt.id !== created.id || !receipt.archived_at) throw Error("模板归档对象或时间缺失");
  await row.waitFor({ state: "hidden" });
  await templates.locator("button:enabled:focus").filter({ hasText: "新建模板" }).waitFor();
  await page.keyboard.press("Escape");
  await templates.waitFor({ state: "hidden" });
  await pickerDialog.waitFor();
  if (!await manage.evaluate(el => document.activeElement === el)) throw Error("退出后未回到模板选择器");
  await page.keyboard.press("Escape");
  await members.waitFor();
  for (const name of ["Yangjian", "codex", "离线成员"]) {
    await members.getByRole("button", { name: "添加 Bot" }).click();
    const menu = page.getByRole("menu", { name: "添加成员" });
    await menu.getByText("浏览模板").waitFor();
    if (name === "离线成员") await page.screenshot({ path: "invite.png", animations: "disabled" });
    await page.getByRole("menuitem", { name: "从空白开始" }).click();
    const dialog = page.getByRole("dialog", { name: "添加成员" });
    await dialog.waitFor();
    if (await dialog.getByText("成员类型").count()) throw Error("仍然显示成员类型");
    await page.getByRole("textbox", { name: "名称", exact: true }).fill(name);
    if (name === "codex") {
      await page.setViewportSize({ width: 390, height: 720 });
      await dialog.evaluate(node => Promise.all(node.getAnimations().map(animation => animation.finished)));
    }
    const trigger = dialog.getByRole("button", { name: /^选择 Agent/ });
    const picker = page.getByRole("dialog", { name: "选择 Agent 和模型", exact: true });
    const search = picker.getByRole("searchbox");
    await trigger.click();
    if (name !== "离线成员") {
      const checkPicker = async () => {
        const bounds = await picker.evaluate(node => [node.scrollWidth, node.clientWidth, node.getBoundingClientRect().bottom, innerHeight]);
        if (bounds[0] > bounds[1] || bounds[2] > bounds[3]) throw Error("模型选择器超出视口 " + bounds);
      };
      await picker.evaluate(node => Promise.all(node.getAnimations().map(animation => animation.finished)));
      await checkPicker();
      await button("Codex").click();
      await button("高").click();
      if (!await search.isVisible()) throw Error("选择 Agent 后未保持选择器打开");
      await checkPicker();
      await page.screenshot({ path: name === "codex" ? "agent-mobile.png" : "agent-options.png" });
      await search.fill("sonnet");
      await search.press("Enter");
      await picker.getByRole("button", { name: "Claude Code", pressed: true }).waitFor();
      await picker.getByRole("button", { name: "沿用默认", pressed: true }).waitFor();
      await search.press("Escape");
      await trigger.waitFor();
      if (!await trigger.evaluate(el => document.activeElement === el)) throw Error("取消选择后焦点丢失");
      await trigger.press("ArrowDown");
      await search.fill("test");
      await search.press("Enter");
    } else {
      await button("离线测试").click();
    }
    await picker.getByRole("button", { name: "应用选择" }).click();
    if (name === "Yangjian" && !(await trigger.innerText()).toLowerCase().includes("test")) throw Error("键盘未选中测试 Agent");
    if (name === "codex") await page.setViewportSize({ width: 1440, height: 900 });
    const joining = page.waitForResponse(response => response.request().method() === "POST" && response.url().endsWith("/members"));
    await button("保存成员").click();
    const joined = await joining;
    const member = await joined.json();
    if (joined.request().postDataJSON().role || member.name !== name || member.role !== "频道协作成员" || member.status !== "active") {
      throw Error("空白成员的姓名、默认角色或当前状态错误");
    }
    await page.getByRole("heading", { name: "添加成员" }).waitFor({ state: "hidden" });
  }
  await button("关闭成员列表").click();
  await button("管理频道 日常").locator("..").hover();
  await button("管理频道 日常").click();
  const selection = page.getByLabel("默认接话人");
  await selection.getByRole("option", { name: "频道管理员" }).waitFor({ state: "attached" });
  if (await selection.inputValue() !== await selection.getByRole("option", { name: "频道管理员" }).getAttribute("value")) {
    throw new Error("频道管理员未自动设为管理员");
  }
  await page.screenshot({ path: "settings.png" });
  await button("关闭弹窗").click();
  await selection.waitFor({ state: "detached" });
  const input = page.getByRole("textbox", { name: "消息", exact: true });
  await input.fill("让 codex 自己介绍一下");
  await input.press("Enter");
  const timeline = page.getByRole("region", { name: "消息时间线" });
  const answer = timeline.getByText("我能帮助团队编写和检查代码。", { exact: true });
  await answer.waitFor();
  const article = timeline.getByRole("article").filter({ hasText: "我能帮助团队编写和检查代码。" });
  await article.getByText("codex", { exact: true }).first().waitFor();
  await article.getByText(/让 codex 自己介绍一下/).first().waitFor();
  await page.screenshot({ path: "relay.png" });
  await input.fill("你们讨论一下当前项目的技术栈");
  await input.press("Enter");
  const view = timeline.locator(".chat-markdown").getByText("我建议保持轻量，你怎么看？", { exact: true });
  const reply = timeline.getByText("我倾向保留框架，先验证兼容性。", { exact: true });
  const backstage = timeline.getByText(/我去问问队友|我已经发给队友|我来回应|已邀请成员|独立进程能隔离故障|额外进程会增加本机开销/);
  await reply.waitFor();
  await page.screenshot({ path: "discussion.png" });
  if (await view.count() !== 1 || await backstage.count()) throw new Error("公开讨论缺少观点或夹带了协调消息");
  await timeline.getByRole("button", { name: "我建议保持轻量，你怎么看？", exact: true }).waitFor();
  await input.fill("你们私下讨论一下存储方案，只告诉我最终结论");
  await input.press("Enter");
  const decision = timeline.getByText("建议继续使用 SQLite，减少跨进程开销。", { exact: true });
  await decision.waitFor();
  if (await backstage.count()) throw new Error("后台讨论出现在频道里");
  await page.screenshot({ path: "private-discussion.png" });
  await input.fill("请联系离线成员");
  await input.press("Enter");
  await timeline.getByText("联系未成功。", { exact: true }).waitFor();
  await page.screenshot({ path: "unavailable.png" });
  await button("管理频道 日常").locator("..").hover();
  await button("管理频道 日常").click();
  await selection.selectOption({ label: "codex" });
  await button("保存频道").click();
  await selection.waitFor({ state: "detached" });
  await input.fill("现在谁接话");
  await input.press("Enter");
  await timeline.getByText("接话人已变更。", { exact: true }).waitFor();
  await page.reload();
  await timeline.getByText("接话人已变更。", { exact: true }).waitFor();
  if (await answer.count() !== 1) throw new Error("刷新后原问题答复不唯一");
  if (await view.count() !== 1 || await reply.count() !== 1 || await decision.count() !== 1 || await backstage.count()) throw new Error("刷新后频道未能保留唯一讨论结论");
  await button("管理频道 日常").locator("..").hover();
  await button("管理频道 日常").click();
  await selection.getByRole("option", { name: "codex" }).waitFor({ state: "attached" });
  if (await selection.inputValue() !== await selection.getByRole("option", { name: "codex" }).getAttribute("value")) {
    throw new Error("改选未持久化");
  }
  await page.screenshot({ path: "changed.png" });
  await button("关闭弹窗").click();
  await memberButton.click();
  const avatar = members.getByRole("button", { name: /^成员头像 codex/ });
  const edit = async () => {
    await avatar.click({ button: "right" });
    await page.getByRole("menuitem", { name: "更换头像" }).waitFor();
    await page.screenshot({ path: "member-actions.png", animations: "disabled" });
    await page.getByRole("menuitem", { name: "更换头像" }).click();
  };
  await edit();
  const editor = members.getByRole("form", { name: "更换头像" });
  const choice = name => editor.getByRole("radio", { name, exact: true });
  const shape = await choice("花瓣").isChecked() ? "云朵" : "花瓣";
  const tint = await choice("绿色").isChecked() ? "紫色" : "绿色";
  const appearance = item => item.locator(".avatar-art").evaluate(svg => [
    svg.getAttribute("fill"), svg.getAttribute("data-shape"),
  ].join(","));
  const checkPreview = async () => {
    await editor.getByRole("img", { name: "预览 " + tint + shape }).waitFor();
    if (await editor.evaluate(form => form.scrollWidth > form.clientWidth ||
      new Set([...form.querySelectorAll("button")].map(button => button.offsetTop)).size !== 1)) {
      throw new Error("更换头像超出成员列表或操作按钮换行");
    }
  };
  const previous = await appearance(avatar);
  await page.setViewportSize({ width: 390, height: 844 });
  await choice(tint).check();
  await choice("南瓜").check();
  await editor.getByText("固定橙色，头像仅存此浏览器", { exact: true }).waitFor();
  if (await editor.getByRole("group", { name: "颜色" }).count() ||
    await appearance(editor.getByRole("img", { name: "预览 橙色南瓜" })) !== "#FF6700,pumpkin") {
    throw new Error("南瓜头像未固定为橙色");
  }
  await choice(shape).check();
  await checkPreview();
  await page.screenshot({ path: "avatar-mobile.png" });
  if (await appearance(avatar) !== previous) throw new Error("预览影响已保存头像");
  await button("保存头像").click();
  const chosen = await appearance(avatar);
  if (chosen === previous) throw new Error("成员外观未更新");
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.reload();
  const sender = article.getByRole("button", { name: /^成员头像 codex/ });
  if (await appearance(sender) !== chosen) throw new Error("重开后的消息头像未保留");
  if (await sender.locator("[data-mood]").count()) throw new Error("历史头像播放了实时动作");
  await memberButton.click();
  if (await appearance(avatar) !== chosen) throw new Error("重开后的名单头像未保留");
  await edit();
  await checkPreview();
  await page.screenshot({ path: "avatar-desktop.png" });
  await button("恢复默认").click();
  await button("保存头像").click();
  if (await appearance(sender) !== previous) throw new Error("未恢复默认头像");
  await button("关闭成员列表").click();
  await sender.click();
  const menu = page.getByRole("menu", { name: /^codex/ });
  const editAvatar = menu.getByRole("menuitem", { name: "更换头像" });
  const pencil = editAvatar.locator(".profile-avatar-pencil");
  await pencil.waitFor();
  const box = await pencil.boundingBox();
  const centerX = box.x + box.width / 2;
  const centerY = box.y + box.height / 2;
  const avatarDialog = page.getByRole("dialog", { name: "更换头像" });
  for (const [x, y] of [[centerX, centerY], [box.x + 1, centerY], [centerX, box.y + box.height - 1]]) {
    await page.mouse.move(x, y);
    if (!await editAvatar.locator(".avatar-art").evaluate(node => node.matches(":hover"))) {
      throw new Error("编辑图标打断头像的指针跟随");
    }
    await page.mouse.click(x, y);
    await avatarDialog.waitFor();
    await page.keyboard.press("Escape");
    await avatarDialog.waitFor({ state: "hidden" });
  }
  const more = page.getByRole("menu", { name: /^codex.*的更多操作$/ });
  await menu.getByRole("menuitem", { name: "设为「日常」的收件人" }).click();
  if (await input.inputValue() !== "@codex " || await button("移除收件人 codex").count()) throw new Error("成员菜单未在正文提及 codex");
  await sender.click();
  await menu.getByRole("menuitem", { name: "更多操作" }).click();
  await more.getByRole("menuitem", { name: "成员工作记录" }).click();
  const panel = page.getByRole("complementary", { name: "频道详情" });
  const history = panel.getByRole("group", { name: "历史记录" });
  await history.getByRole("button", { name: /现在谁接话.*追踪/ }).waitFor();
  if (await history.getByText("请联系离线成员", { exact: true }).count()) throw new Error("出现了其他成员的运行");
  await page.screenshot({ path: "member-history.png" });
  await history.getByRole("button", { name: /现在谁接话.*追踪/ }).click();
  const trace = page.getByRole("heading", { name: "运行时间线", exact: true });
  await trace.waitFor();
  if (!await trace.evaluate(node => node === document.activeElement)) throw new Error("未定位到运行追踪");
  await page.getByRole("region", { name: "运行详情" }).getByText("接话人已变更。", { exact: true }).first().waitFor();
  if (await page.getByRole("dialog", { name: "追踪" }).count()) throw new Error("无实测步骤时打开了空追踪");
  await page.getByText("回执未提供累计用量。", { exact: true }).waitFor();
  await page.screenshot({ path: "member-trace.png" });
  return "channel-relay-e2e passed";
}
