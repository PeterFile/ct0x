async page => {
  const base = "/api/v1/schedules";
  const errors = [];
  const openDialogs = client => client.locator(
    'dialog[open], dialog:visible, [role="dialog"]:visible, [role="alertdialog"]:visible, [aria-modal="true"]:visible',
  );
  const by = (root, role, name) => root.getByRole(role, { name, exact: true });
  const automation = client => by(client, "region", "自动化");
  const center = client => by(client, "dialog", "死信中心");
  const button = (name, root = automation(page)) => by(root, "button", name);
  const tab = (name, root = automation(page)) => by(root, "tab", name);
  const field = name => automation(page).getByLabel(name, { exact: true });
  const select = name => by(automation(page), "combobox", name);
  const row = name => by(automation(page), "article", name);
  const original = "周报初稿";
  const existing = "核对每周报表";
  const fresh = "每月读书清单";
  const memory = "复核完全重复的记忆";
  const unavailable = "待核对的记忆整理";
  const monitor = client => {
    client.setDefaultTimeout(18000);
    client.on("pageerror", error => errors.push(error.message));
    client.on("request", request => {
      const path = new URL(request.url()).pathname;
      if (request.method() !== "POST" && request.method() !== "PUT") return;
      if ((path.startsWith(base) || path.startsWith("/api/v1/schedule-failures")) && !request.headers()["idempotency-key"]) {
        errors.push("计划请求缺少幂等键");
      }
      if (path.endsWith("/messages") || path.endsWith("/dead-letters/actions")) errors.push("页面错误地发起了聊天写入或重放");
    });
  };
  const capture = async (client, stage, target, width) => {
    await client.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await target.scrollIntoViewIfNeeded();
    const issue = await target.evaluate(async node => {
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
      if (document.documentElement.scrollWidth > innerWidth) return "页面横向溢出";
      const root = node.closest("#workspace-page") || node.closest("dialog");
      const nodes = [root, ...root.querySelectorAll("section, fieldset, article, button, .ui-dialog-body, .schedules, .schedule-fields, .schedule-result")];
      for (const el of nodes) {
        if (!el.clientWidth || el.closest("select")) continue;
        const box = el.getBoundingClientRect();
        if (el.scrollWidth > el.clientWidth + 1 || box.left < 0 || box.right > innerWidth) {
          return "内容横向溢出 " + (el.getAttribute("aria-label") || el.className || el.tagName);
        }
      }
      const rect = node.getBoundingClientRect();
      if (!node.contains(document.elementFromPoint(rect.x + rect.width / 2, rect.y + rect.height / 2))) return "操作被遮挡";
    });
    await client.screenshot({ path: stage + "-" + width + ".png", animations: "disabled" });
    if (issue) throw Error(stage + " " + width + " " + issue);
  };
  const send = async (path, control, method = "POST") => {
    const [response] = await Promise.all([
      page.waitForResponse(r => r.request().method() === method && new URL(r.url()).pathname === path),
      control.click(),
    ]);
    if (!response.ok()) throw Error("操作失败 " + response.status());
    return response.json();
  };
  const begin = async (title, kind) => {
    await button("新建计划").click();
    const name = field("计划名称");
    if (!await name.evaluate(node => document.activeElement === node)) throw Error("未聚焦计划名称");
    await name.fill(title);
    await select("执行内容").selectOption(kind);
    await select("执行 Bot").selectOption({ label: "林星" });
  };
  const create = async title => {
    await automation(page).getByText(/预计执行时间/).waitFor();
    const plan = await send(base, button("创建计划"));
    await button("立即执行", row(title)).waitFor();
    if (plan.title !== title || !plan.next_at || plan.state !== "active") throw Error("计划创建回执不符");
    return base + "/" + plan.id;
  };
  const execute = async (title, path, count = 1) => {
    const saved = await send(path + "/runs", button("立即执行", row(title)));
    if (saved.trigger !== "manual") throw Error("手动执行回执错误");
    const link = title === memory ? "管理记忆" : "查看回复";
    try {
      await row(title).getByRole("button", { name: link, exact: true }).nth(count - 1).waitFor();
    } catch (error) {
      await page.screenshot({ path: "missing-result.png", animations: "disabled" });
      const history = await page.evaluate(async url => (await (await fetch(url)).json()).items.map(run => run.state), path + "/runs");
      throw Error("未找到计划结果，服务端状态 " + JSON.stringify(history) + " " + error);
    }
    return saved;
  };
  const checkReply = async (title, path, run, text) => {
    const latest = await page.evaluate(async url => (await (await fetch(url)).json()).items[0], path + "/runs");
    if (latest.id !== run.id || latest.state !== "succeeded" || !latest.direct_chat_id || !latest.message_id) throw Error("执行结果不完整");
    await button("查看回复", row(title)).first().click();
    const message = page.locator('[data-message="' + latest.message_id + '"][data-located="true"]');
    await message.filter({ hasText: text }).waitFor();
    const params = new URLSearchParams(new URL(page.url()).hash.slice(4));
    if (params.get("direct") !== latest.direct_chat_id || params.get("message") !== latest.message_id) throw Error("私聊定位与执行记录不符");
    await page.screenshot({ path: "reply-" + title + ".png", animations: "disabled" });
    await page.goBack();
    await button("查看回复", row(title)).first().waitFor();
  };

  monitor(page);
  await page.setViewportSize({ width: 1440, height: 900 });
  const tree = page.locator("#project-list");
  await button("Bot", tree).click();
  await button("备用助手", tree).click();
  await button("Bot 侧栏", page).click();
  const panel = by(page, "complementary", "Bot 详情");
  const automatic = by(panel, "article", unavailable);
  await automatic.filter({ hasText: "已自动暂停" }).waitFor();
  const control = by(automatic, "switch", unavailable);
  if (await control.isChecked() || await control.isEnabled()) throw Error("系统暂停的单次工作不能直接恢复");
  await button(unavailable, automatic).click();
  await automatic.getByText(/记忆版本|文档冲突/).waitFor();
  await page.screenshot({ path: "auto-paused-1440.png", animations: "disabled" });
  await button("关闭详情", panel).click();
  await button("会话", tree).click();
  await button("私聊 周报讨论", page).click();
  await button("自动化", page).click();
  await by(automation(page), "heading", "自动化").waitFor();
  if (new URLSearchParams(new URL(page.url()).hash.slice(4)).get("page") !== "automation") throw Error("未使用工作区自动化地址");
  await row(unavailable).filter({ hasText: "已自动暂停" }).waitFor();
  await tab("失败记录").click();
  const failuresPanel = by(automation(page), "region", "失败记录");
  await by(failuresPanel, "article", unavailable).getByText(/记忆版本|文档冲突/).waitFor();
  if (await openDialogs(page).count()) throw Error("失败记录不应打开弹窗");
  if (!await tab("失败记录").evaluate(node => node === document.activeElement && node.getAttribute("aria-selected") === "true")) {
    throw Error("失败记录页签未选中或失去焦点");
  }
  if (await button("重放", failuresPanel).count()) throw Error("记忆整理失败不应进入消息重放");
  for (const width of [390, 1200]) await capture(page, "failures", button("查看计划", failuresPanel), width);
  await button("查看计划", failuresPanel).click();
  await button("立即执行", row(unavailable)).waitFor();

  await begin(original, "direct_chat");
  await select("已有私聊").selectOption({ label: "周报讨论" });
  await field("私聊消息").fill("核对海棠周报");
  await select("重复方式").selectOption("weekly");
  await field("时区").fill("UTC");
  const weekday = (new Date().getUTCDay() + 2) % 7;
  if (weekday !== 1) {
    await field("周一").uncheck();
    await field("周" + "日一二三四五六"[weekday]).check();
  }
  await automation(page).getByText(/预计执行时间/).waitFor();
  for (const width of [1440, 1200, 900, 390, 1440]) await capture(page, "weekly", button("创建计划"), width);
  const triggers = automation(page).getByText("事件触发器", { exact: true });
  await triggers.click();
  const preview = by(automation(page), "region", "事件触发器");
  await preview.getByText(/尚未接入/).waitFor();
  const unavailableServices = preview.getByText(/X Chat.*暂不支持.*团队 Bot.*Slack.*求助/);
  await unavailableServices.waitFor();
  for (const width of [390, 1200]) {
    await capture(page, "triggers", triggers, width);
    await capture(page, "trigger-status", unavailableServices, width);
  }
  await triggers.click();
  await field("私聊消息").press("Escape");
  if (!await button("继续编辑").evaluate(node => document.activeElement === node)) throw Error("退出确认未聚焦继续编辑");
  await button("继续编辑").click();
  if (await field("私聊消息").inputValue() !== "核对海棠周报") throw Error("放弃退出后草稿丢失");
  const existingPath = await create(original);
  const paused = await send(existingPath + "/actions", button("暂停", row(original)));
  await button("编辑计划", row(original)).click();
  if (!await select("执行 Bot").isDisabled() || !await select("已有私聊").isDisabled() ||
      await field("私聊消息").inputValue() !== "核对海棠周报") throw Error("未保留原私聊的范围和消息");
  await field("计划名称").fill(existing);
  await field("私聊消息").fill("核对海棠周报，补充本月趋势");
  await field("时区").fill("Asia/Shanghai");
  for (const width of [390, 1440]) await capture(page, "edit", button("保存修改"), width);
  const edited = await send(existingPath, button("保存修改"), "PUT");
  if (edited.version !== paused.version + 1 || edited.state !== "paused" || edited.next_at ||
      edited.rule.timezone !== "Asia/Shanghai" || edited.target.direct_chat_id !== paused.target.direct_chat_id ||
      edited.target.content !== "核对海棠周报，补充本月趋势") throw Error("编辑改变了目标或意外恢复了原计划");
  const mine = await page.evaluate(async id => (await (await fetch("/api/v1/bots/" + id + "/schedules?limit=50")).json()).items, edited.target.bot_id);
  if (mine.length !== 1 || mine[0].id !== edited.id || mine[0].title !== existing) throw Error("Bot 计划没有同步修改");
  const resumed = await send(existingPath + "/actions", button("恢复", row(existing)));
  if (paused.state !== "paused" || paused.next_at || resumed.state !== "active" || !resumed.next_at) throw Error("暂停或恢复未生效");
  const reply = await execute(existing, existingPath);
  await checkReply(existing, existingPath, reply, "海棠周报已核对。");

  await begin(fresh, "new_direct_chat");
  await field("私聊消息").fill("整理本月读书清单");
  await select("重复方式").selectOption("interval");
  await field("间隔分钟数").fill("180");
  await field("间隔分钟数").blur();
  const freshPath = await create(fresh);
  await execute(fresh, freshPath);
  const second = await execute(fresh, freshPath, 2);
  await checkReply(fresh, freshPath, second, "本月读书清单已分组。");
  await button("停用", row(fresh)).click();
  await send(freshPath + "/actions", button("确认停用", row(fresh)));
  await row(fresh).locator(".schedule-state").getByText("已停用", { exact: true }).waitFor();
  if (await button("立即执行", row(fresh)).count()) throw Error("已停用的计划仍允许手动执行");

  await begin(memory, "memory");
  await select("重复方式").selectOption("monthly");
  await field("每月几日").fill("31");
  await field("每月几日").blur();
  await field("时区").fill("Asia/Shanghai");
  await automation(page).getByText(/预计执行时间/).waitFor();
  if (!await button("创建计划").isDisabled()) throw Error("未取得记忆整理授权");
  const consent = automation(page).getByRole("switch", { name: /授权.*林星.*完全重复/ });
  await capture(page, "monthly", consent, 900);
  await select("重复方式").selectOption("once");
  await field("执行时间").fill("2045-11-10T09:00");
  await consent.click();
  const memoryPath = await create(memory);
  await execute(memory, memoryPath);
  await row(memory).getByText("移出 1 条完全重复的记忆").waitFor();
  for (const width of [1440, 1200, 900, 390, 1440]) await capture(page, "history", button("管理记忆", row(memory)), width);
  await button("管理记忆", row(memory)).click();
  const home = by(page, "region", "Bot 工作区");
  await by(home, "tab", "记忆").waitFor();
  const entries = by(home, "region", "记忆条目");
  await by(entries, "article", "记忆 2").filter({ hasText: "上季度的旧排班。" }).filter({ hasText: "已过期" }).waitFor();
  await button("撤销上次操作", entries).click();
  await button("确认撤销", entries).click();
  await entries.getByRole("status").filter({ hasText: "已撤销上次操作" }).waitFor();
  await by(entries, "article", "记忆 3").filter({ hasText: "上季度的旧排班。" }).waitFor();
  await page.goBack();
  await row(memory).getByText("移出 1 条完全重复的记忆").waitFor();

  const touch = await page.context().browser().newPage({ hasTouch: true, viewport: { width: 1440, height: 900 } });
  try {
    monitor(touch);
    await touch.goto(new URL("/", page.url()).href);
    await button("项目", touch).tap();
    const project = by(touch, "region", "报表项目");
    const expand = button("报表项目", project);
    if (await expand.getAttribute("aria-expanded") === "false") await expand.tap();
    await button("汇总", project).tap();
    await touch.setViewportSize({ width: 390, height: 844 });
    await button("死信中心", by(touch, "navigation", "频道工具")).tap();
    await button("自动化", center(touch)).tap();
    await by(center(touch), "article", unavailable).waitFor();
    await button("频道消息", center(touch)).tap();
    await center(touch).getByLabel("搜索死信", { exact: true }).waitFor();
    await button("自动化", center(touch)).tap();
    if (await openDialogs(touch).count() !== 1 || !await touch.locator("dialog.dead-letters[open]").isVisible()) throw Error("切换死信来源时叠加了弹窗");
    await capture(touch, "touch-failure", button("归档", center(touch)), 390);
    await button("归档", center(touch)).tap();
    await center(touch).getByText("暂无待处理的失败记录").waitFor();
    await button("已归档", center(touch)).tap();
    await button("查看计划", center(touch)).tap();
    await by(automation(touch), "article", unavailable).getByText("已自动暂停", { exact: true }).waitFor();
    await button(existing, automation(touch)).tap();
    await capture(touch, "touch-history", button("查看回复", automation(touch)), 390);
    await button("新建计划", automation(touch)).tap();
    await capture(touch, "touch-create", automation(touch).getByLabel("计划名称", { exact: true }), 390);
    await button("返回计划", automation(touch)).tap();
    await button("新建计划", automation(touch)).waitFor();
  } finally {
    await touch.close();
  }
  if (errors.length) throw Error(errors.join("\n"));
  return "schedules-e2e passed";
}
