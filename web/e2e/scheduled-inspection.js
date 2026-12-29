async page => {
  const touch = await page.context().browser().newPage({ hasTouch: true, viewport: { width: 1440, height: 900 } });
  const errors = [];
  const openDialogs = client => client.locator(
    'dialog[open], dialog:visible, [role="dialog"]:visible, [role="alertdialog"]:visible, [aria-modal="true"]:visible',
  );
  const plans = "/api/v1/schedules";
  const grants = "/api/v1/me/look-around/grants";
  const reports = "/api/v1/me/look-around/inspections";
  const firstTitle = "核对库存下限";
  const secondTitle = "复核库存下限和待办";
  const by = (root, role, name) => root.getByRole(role, { name, exact: true });
  const button = (root, name) => by(root, "button", name);
  const suggestions = by(page, "dialog", "主动建议");
  const settings = client => by(client, "region", "工作区设置");
  const result = client => by(settings(client), "region", "巡检结果");
  const row = (client, title) => by(settings(client), "article", title);
  const field = (client, label) => settings(client).getByLabel(label, { exact: true });
  const select = (client, name) => by(settings(client), "combobox", name);
  const focus = async (control, name) => {
    if (!await control.evaluate(node => node === document.activeElement)) throw Error(name + "未获得焦点");
  };
  const activate = (client, control) => client === touch ? control.tap() : control.press("Enter");
  const request = async (client, method, path, control) => {
    const [response] = await Promise.all([
      client.waitForResponse(r => r.request().method() === method && new URL(r.url()).pathname === path),
      activate(client, control),
    ]);
    if (!response.ok()) throw Error("请求失败 " + path + " " + response.status());
    return response.json();
  };
  const read = path => page.evaluate(async path => {
    const response = await fetch(path);
    if (!response.ok) throw Error("读取验收记录失败 " + path + " " + response.status);
    return response.json();
  }, path);
  const snapshot = async () => {
    const projects = (await read("/api/v1/projects")).items;
    const project = projects.find(item => item.name === "测试");
    const channelsPath = "/api/v1/projects/" + project.id + "/channels";
    const channels = (await read(channelsPath)).items;
    const scope = channelsPath + "/" + channels.find(item => item.name === "群").id;
    return {
      projects, channels, tasks: (await read(scope + "/tasks")).items,
      messages: (await read(scope + "/messages")).items, chats: (await read("/api/v1/direct-chats")).items,
    };
  };
  const capture = async (client, control, stage, width) => {
    await client.setViewportSize({ width, height: width < 700 ? 844 : 900 });
    await control.scrollIntoViewIfNeeded();
    const issue = await control.evaluate(async node => {
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
      if (document.documentElement.scrollWidth > innerWidth) return "页面横向溢出";
      const root = node.closest("#workspace-page") || node.closest("dialog");
      for (const item of [root, ...root.querySelectorAll("section, article, fieldset, button, .ui-dialog-body, .suggestion-toolbar, .schedule-inspection")]) {
        if (!item.clientWidth || item.closest("select")) continue;
        const rect = item.getBoundingClientRect();
        if (item.scrollWidth > item.clientWidth + 1 || rect.left < 0 || rect.right > innerWidth) {
          return "内容横向溢出 " + (item.getAttribute("aria-label") || item.className || item.tagName);
        }
      }
      const rect = node.getBoundingClientRect();
      if (!node.contains(document.elementFromPoint(rect.x + rect.width / 2, rect.y + rect.height / 2))) return "操作被遮挡";
    });
    await client.screenshot({ animations: "disabled", path: stage + "-" + width + ".png" });
    if (issue) throw Error(stage + " " + width + " " + issue);
  };
  const authorize = async name => {
    await by(suggestions, "combobox", "接收任务的频道").selectOption({ label: "#群" });
    await by(suggestions, "combobox", "提出并执行建议的 Bot").selectOption({ label: name });
    const grant = await request(page, "POST", grants, button(suggestions, "授权此项目只读巡检"));
    await by(suggestions, "article", name).waitFor();
    return grant;
  };
  const create = async (client, title, grant) => {
    const dialog = settings(client);
    await dialog.getByText("test", { exact: true }).waitFor();
    await dialog.getByText("inspection-model", { exact: true }).waitFor();
    await dialog.getByText(/工作区月预算.*10.00/).waitFor();
    await dialog.getByText(/只读检查项目任务.*采纳前不会改文件/).waitFor();
    if (await select(client, "执行内容").inputValue() !== "inspection" || await select(client, "巡检授权").inputValue() !== grant.id ||
        await field(client, "私聊消息").count() || await select(client, "执行 Bot").count()) throw Error("计划未锁定原授权");
    await field(client, "计划名称").fill(title);
    await select(client, "重复方式").selectOption("interval");
    await field(client, "间隔分钟数").fill("180");
    await field(client, "间隔分钟数").blur();
    await dialog.getByText(/预计执行时间/).waitFor();
    const save = button(dialog, "创建计划");
    if (client === page) {
      for (const width of [1440, 1200, 900, 390, 1440]) await capture(client, select(client, "巡检授权"), "editor", width);
    } else await capture(client, save, "touch-create", 390);
    const plan = await request(client, "POST", plans, save);
    const target = plan.target;
    if (plan.state !== "active" || !plan.next_at || target.kind !== "inspection" || target.grant_id !== grant.id ||
        target.project_id !== grant.project_id || target.bot_id !== grant.bot_id || Object.keys(target).length !== 4) {
      throw Error("创建计划回执与项目或授权不符");
    }
    await button(row(client, title), "立即执行").waitFor();
    await focus(button(row(client, title), title), "新计划");
    return plan;
  };
  const execute = async (client, plan, added) => {
    const detail = row(client, plan.title);
    const path = plans + "/" + plan.id + "/runs";
    const run = await request(client, "POST", path, button(detail, "立即执行"));
    await detail.getByText("已完成", { exact: true }).waitFor();
    const saved = (await read(path)).items;
    if (saved.length !== 1 || saved[0].id !== run.id || !saved[0].inspection_id ||
        saved[0].schedule_id !== plan.id || saved[0].message_id || saved[0].direct_chat_id) throw Error("巡检执行记录关联错误");
    const link = button(detail, "查看巡检结果");
    await capture(client, link, client === page ? "history" : "touch-history", client === page ? 1440 : 390);
    const report = await request(client, "GET", reports + "/" + saved[0].inspection_id, link);
    const hit = report.suggestions[0];
    const item = report.inspection;
    if (item.id !== saved[0].inspection_id || item.grant_id !== plan.target.grant_id || item.bot_id !== plan.target.bot_id ||
        item.added !== added || item.found !== 1 || item.actual_usd !== 0.01 || report.suggestions.length !== 1 || !hit) {
      throw Error("历史打开了其他巡检或遗漏去重后的建议");
    }
    if (await openDialogs(client).count()) throw Error("巡检结果不应打开弹窗");
    const panel = result(client);
    await focus(by(panel, "heading", "巡检结果"), "巡检结果标题");
    await panel.getByText(client === page ? /^主动巡检\s*已完成$/ : /^库存复核员\s*已完成$/).waitFor();
    await panel.getByText(new RegExp("发现 1 项，新增 " + added + " 项。检查 1 条线索、1 个文件")).waitFor();
    await panel.getByText(/实际费用.*0.01/).waitFor();
    const finding = by(panel, "article", "补齐库存校验");
    await finding.getByText(/由「主动巡检」提出/).waitFor();
    const accept = button(finding, "采纳并创建任务，指派「主动巡检」开工");
    await accept.waitFor();
    if (client === page) {
      for (const width of [1440, 1200, 900, 390, 1440]) await capture(client, accept, "review", width);
    } else await capture(client, accept, "touch-review", 390);
    return { finding, hit, link };
  };
  for (const client of [page, touch]) {
    client.setDefaultTimeout(18000);
    client.on("pageerror", error => errors.push(error.message));
    client.on("request", req => {
      if (req.method() !== "POST") return;
      const path = new URL(req.url()).pathname;
      if (path.startsWith(plans) && !req.headers()["idempotency-key"]) errors.push("计划请求缺少幂等键");
      if (/\/(messages|tasks|inspect)$/.test(path)) errors.push("页面发起了非计划巡检或项目写入");
    });
  }
  try {
    await page.setViewportSize({ width: 1440, height: 900 });
    await button(page, "项目").click();
    await button(page, "群").click();
    const draft = by(page, "textbox", "消息");
    await draft.fill("待确认的库存草稿");
    const before = await snapshot();
    await button(page, "工作区设置").click();
    await button(settings(page), "定时工作").click();
    await button(settings(page), "主动建议").press("Enter");
    await button(suggestions, "巡检与授权").click();
    const first = await authorize("主动巡检");
    await suggestions.getByText("授权其他 Bot", { exact: true }).click();
    const second = await authorize("库存复核员");
    await button(by(suggestions, "article", "主动巡检"), "安排巡检").press("Enter");
    await field(page, "计划名称").waitFor();
    await focus(field(page, "计划名称"), "计划名称");
    const initial = await create(page, firstTitle, first);
    if ((await read(reports)).items.length) throw Error("创建计划时立即发起了巡检");
    const firstResult = await execute(page, initial, 1);
    await page.keyboard.press("Escape");
    await result(page).waitFor({ state: "hidden" });
    await focus(firstResult.link, "查看巡检结果");
    await button(settings(page), "返回工作区").click();
    if (await draft.inputValue() !== "待确认的库存草稿") throw Error("安排巡检丢失了频道草稿");

    await touch.goto(new URL("/", page.url()).href);
    await button(touch, "工作区设置").tap();
    await button(settings(touch), "定时工作").tap();
    await row(touch, firstTitle).waitFor();
    await touch.setViewportSize({ width: 390, height: 844 });
    await button(settings(touch), "新建计划").tap();
    await select(touch, "执行内容").selectOption("inspection");
    await field(touch, "计划名称").fill(secondTitle);
    const selector = select(touch, "巡检授权");
    await selector.locator("option").filter({ hasText: "测试（库存复核员）" }).waitFor({ state: "attached" });
    if (await selector.inputValue() || !await button(settings(touch), "创建计划").isDisabled()) throw Error("未经选择就使用了已有授权");
    await selector.selectOption(second.id);
    const other = await create(touch, secondTitle, second);
    const duplicate = await execute(touch, other, 0);
    if (duplicate.hit.id !== firstResult.hit.id || duplicate.hit.seen_count !== 2 || duplicate.hit.bot_id !== first.bot_id ||
        duplicate.hit.original_grant_id !== first.id) throw Error("后续巡检覆盖了原提议者");
    const disclosure = duplicate.finding.getByText("查看代码片段", { exact: true });
    await disclosure.tap();
    const code = by(duplicate.finding, "region", "待办源码");
    await code.locator('[aria-current="location"]').filter({ hasText: "检查负库存" }).waitFor();
    if (await openDialogs(touch).count()) throw Error("代码片段不应打开弹窗");
    await focus(disclosure, "代码片段入口");
    const deferred = await request(touch, "POST", "/api/v1/me/suggestions/" + duplicate.hit.id + "/actions", button(duplicate.finding, "延后 24 小时"));
    const until = duplicate.finding.getByText(/^延后至/).locator("time");
    await until.waitFor();
    if (deferred.status !== "deferred" || deferred.id !== duplicate.hit.id || await until.getAttribute("datetime") !== deferred.until) {
      throw Error("延后建议回执或期限与当前建议不符");
    }
    await button(result(touch), "返回计划").tap();
    await focus(duplicate.link, "触屏历史入口");

    await button(page, "工作区设置").click();
    await button(settings(page), "定时工作").click();
    await button(settings(page), "主动建议").click();
    await button(suggestions, "巡检与授权").click();
    const author = by(suggestions, "article", "主动巡检");
    await request(page, "DELETE", grants + "/" + first.id, button(author, "撤销授权"));
    await author.waitFor({ state: "hidden" });
    const paused = await read(plans + "/" + initial.id);
    if (paused.state !== "paused" || paused.next_at || paused.target.grant_id !== first.id) throw Error("撤销后计划未保留原授权并暂停");
    await suggestions.getByText("授权其他 Bot", { exact: true }).click();
    const renewed = await authorize("主动巡检");
    if (renewed.bot_id !== first.bot_id || renewed.id === first.id) throw Error("再次授权没有生成独立授权");
    await touch.evaluate(() => window.dispatchEvent(new Event("focus")));
    const old = row(touch, firstTitle);
    await old.getByText("已暂停", { exact: true }).waitFor();
    await button(old, firstTitle).tap();
    await old.getByText(/原巡检授权已失效/).waitFor();
    if (await button(old, "恢复").count() || await button(old, "立即执行").count()) throw Error("旧计划借用新授权执行");
    await capture(touch, button(old, "停用"), "touch-revoked", 390);
    await button(old, "查看巡检结果").tap();
    const hidden = by(result(touch), "article", "原建议已不可访问");
    await hidden.waitFor();
    if (await hidden.getByText("查看代码片段").count() || await hidden.getByText(/stock[.]go/).count()) throw Error("原建议在重新确认前泄露依据");
    await button(hidden, "重新确认原 Bot").tap();
    await result(touch).getByText("重新确认「主动巡检」", { exact: true }).waitFor();
    await button(result(touch), "返回巡检结果").tap();
    await hidden.waitFor();
    if (JSON.stringify(await snapshot()) !== JSON.stringify(before)) throw Error("巡检改变了项目、频道、任务或聊天");
    if (errors.length) throw Error(errors.join("\n"));
    return "scheduled-inspection-e2e passed";
  } catch (error) {
    await page.screenshot({ animations: "disabled", path: "desktop-error.png" });
    await touch.screenshot({ animations: "disabled", path: "touch-error.png" });
    throw error;
  } finally {
    await touch.close();
  }
}
