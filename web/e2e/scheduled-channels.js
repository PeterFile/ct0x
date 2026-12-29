async page => {
  const base = "/api/v1/schedules";
  let client = page;
  const errors = [];
  const by = (root, role, name) => root.getByRole(role, { name, exact: true });
  const settings = () => by(client, "region", "工作区设置");
  const button = (name, root = settings()) => by(root, "button", name);
  const field = name => settings().getByLabel(name, { exact: true });
  const select = name => by(settings(), "combobox", name);
  const row = title => by(settings(), "article", title);
  const press = control => client === page ? control.click() : control.tap();
  const focused = control => control.evaluate(node => node === document.activeElement);
  const visit = async () => {
    client.setDefaultTimeout(18000);
    client.on("pageerror", error => errors.push(error.message));
    client.on("request", request => {
      if (request.method() !== "POST") return;
      const path = new URL(request.url()).pathname;
      if (path.startsWith(base) && !request.headers()["idempotency-key"]) errors.push("定时工作缺少幂等键");
      if (/\/(messages|tasks|subareas|channels|work-inputs)$/.test(path)) errors.push("浏览器绕开定时工作直接投递");
    });
    await client.setViewportSize({ width: 1440, height: 900 });
    await press(button("项目", client));
    await press(button("群", client));
    await press(button("工作区设置", client));
    await press(button("定时工作"));
    await button("新建计划").waitFor();
  };
  const capture = async (name, target, width) => {
    await client.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await target.scrollIntoViewIfNeeded();
    const issue = await target.evaluate(async node => {
      await new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done)));
      if (document.documentElement.scrollWidth > innerWidth) return "页面横向溢出";
      const root = node.closest("#workspace-page");
      for (const item of [root, ...root.querySelectorAll("section,fieldset,article,button,.schedule-fields,.schedule-result,.schedule-target")]) {
        if (!item.clientWidth || item.closest("select")) continue;
        const box = item.getBoundingClientRect();
        if (item.scrollWidth > item.clientWidth + 1 || box.left < 0 || box.right > innerWidth) return "内容横向溢出 " + item.className;
      }
      const box = node.getBoundingClientRect();
      if (!node.contains(document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2))) return "操作被遮挡";
      if (matchMedia("(pointer:coarse)").matches && box.height < 40) return "触控目标过小";
    });
    await client.screenshot({ path: name + "-" + width + ".png", animations: "disabled" });
    if (issue) throw Error(name + " " + width + " " + issue);
  };
  const post = async (path, control) => {
    const [response] = await Promise.all([
      client.waitForResponse(item => item.request().method() === "POST" && new URL(item.url()).pathname === path),
      press(control),
    ]);
    if (!response.ok()) throw Error("定时工作请求失败 " + response.status());
    const saved = await response.json();
    if (path === base) {
      const target = response.request().postDataJSON().target;
      if (target.kind === "subarea" ? !target.assignment_id || saved.target.assignment_id !== target.assignment_id :
        Object.hasOwn(target, "assignment_id")) throw Error("请求及回执必须保留所选任务的原分派");
      if (target.kind !== "new_channel" && Object.hasOwn(target, "bot_id")) throw Error("频道成员按成员身份接收计划");
    }
    return saved;
  };
  const choose = async kind => {
    await select("执行内容").selectOption(kind);
    await select("执行项目").selectOption({ label: "测试" });
    if (kind === "new_channel") await select("执行 Bot").selectOption({ label: "林星" });
    else await select("频道").selectOption({ label: "群" });
  };
  const begin = async (title, kind) => {
    await press(button("新建计划"));
    if (!await focused(field("计划名称"))) throw Error("未聚焦计划名称");
    await field("计划名称").fill(title);
    await select("重复方式").selectOption("interval");
    await field("间隔分钟数").fill("180");
    await field("间隔分钟数").blur();
    await choose(kind);
  };
  const create = async (title, kind) => {
    await settings().getByText(/预计执行时间/).waitFor();
    const plan = await post(base, button("创建计划"));
    const target = plan.target;
    if (plan.title !== title || plan.state !== "active" || !plan.next_at || target.kind !== kind ||
        !target.project_id || !target.content || target.direct_chat_id || target.allow_duplicate_removal ||
        (kind === "new_channel" ? !target.bot_id || target.channel_id || target.member_id : !target.channel_id || !target.member_id || target.bot_id) ||
        (kind === "subarea" ? !target.task_id || !target.assignment_id : target.task_id || target.assignment_id)) {
      throw Error("执行位置或授权与创建请求不一致");
    }
    await button("立即执行", row(title)).waitFor();
    if (!await focused(button(title))) throw Error("创建后未聚焦原计划");
    return plan;
  };
  const execute = async (plan, reply, count = 1) => {
    const path = base + "/" + plan.id + "/runs";
    const item = row(plan.title);
    const run = await post(path, button("立即执行", item));
    await item.getByText(/已提交执行请求/).first().waitFor();
    const links = button("查看回复", item);
    await links.nth(count - 1).waitFor({ timeout: 90000 });
    if (await item.getByText(/执行中/).count()) throw Error("已完成仍显示执行中");
    const history = await client.evaluate(async url => (await (await fetch(url)).json()).items, path);
    const latest = history[0];
    const result = latest.channel_result;
    const target = plan.target;
    if (history.length !== count || run.id !== latest.id || latest.trigger !== "manual" || latest.state !== "succeeded" ||
        !result?.message_id || !result.reply_message_id || !result.turn_id || !result.delivery_id ||
        result.project_id !== target.project_id || target.channel_id && target.channel_id !== result.channel_id ||
        target.member_id && target.member_id !== result.member_id || target.task_id && target.task_id !== result.task_id) {
      throw Error("计划与实际执行结果不符 " + plan.title);
    }
    await capture("result-" + target.kind, links.first(), client === page ? 1200 : 390);
    await press(links.first());
    await client.locator('[data-message="' + result.reply_message_id + '"][data-located="true"][aria-current="location"]')
      .filter({ hasText: reply }).waitFor();
    const params = new URLSearchParams(new URL(client.url()).hash.slice(4));
    if (params.get("message") !== result.reply_message_id || params.get("channel") !== result.channel_id ||
        params.get("project") !== result.project_id || params.get("subarea") !== (result.task_id || null) || params.has("direct")) {
      throw Error("回跳未定位本次实际回复");
    }
    await client.screenshot({ path: "reply-" + target.kind + "-" + count + ".png", animations: "disabled" });
    await client.goBack();
    await links.nth(count - 1).waitFor();
    if (!await focused(button(plan.title))) throw Error("回退未返回原计划");
    return result;
  };

  await visit();
  const existing = "补充时区核查";
  await begin(existing, "subarea");
  const task = select("任务子区").locator("option").filter({ hasText: "核查导出格式" });
  await select("任务子区").selectOption(await task.getAttribute("value"));
  await settings().getByText(/追加给当前负责人「阮楠」/).waitFor();
  await field("追加内容").fill("请核查日期列的时区");
  await choose("channel");
  await settings().getByText(/只发送给「夏青」/).waitFor();
  await field("频道消息").fill("保留频道草稿");
  await select("收件人").selectOption({ label: "白露" });
  if (await field("频道消息").inputValue()) throw Error("切换成员时带入了其他收件人的草稿");
  await select("执行内容").selectOption("subarea");
  if (await field("追加内容").inputValue() !== "请核查日期列的时区") throw Error("任务子区草稿丢失");
  await field("追加内容").press("Escape");
  if (!await focused(button("继续编辑"))) throw Error("未聚焦继续编辑");
  await button("继续编辑").press("Enter");
  for (const width of [1440, 1200, 900, 390, 1440]) await capture("edit-subarea", button("创建计划"), width);
  const area = await create(existing, "subarea");
  await execute(area, "日期列统一使用北京时间。");

  const monthly = "每月核对发票";
  await begin(monthly, "channel");
  await select("收件人").selectOption({ label: "白露" });
  await field("频道消息").fill("核对月度发票");
  await Promise.all([
    client.waitForResponse(response => /\/members$/.test(new URL(response.url()).pathname) && response.ok()),
    client.evaluate(() => window.dispatchEvent(new Event("focus"))),
  ]);
  await settings().getByText(/只发送给「白露」/).waitFor();
  if (await field("频道消息").inputValue() !== "核对月度发票") throw Error("目标刷新丢失频道草稿");
  const channel = await create(monthly, "channel");
  await row(monthly).getByText(/收件人「白露」/).waitFor();
  const actions = base + "/" + channel.id + "/actions";
  if ((await post(actions, button("暂停", row(monthly)))).state !== "paused" ||
      (await post(actions, button("恢复", row(monthly)))).state !== "active") throw Error("暂停或恢复失败");
  await execute(channel, "月度发票数量一致。");

  const weekly = "独立简报频道";
  await begin(weekly, "new_channel");
  await settings().getByText(/每次执行都会在所选项目新建频道/).waitFor();
  await field("频道消息").fill("整理本周简报");
  const fresh = await create(weekly, "new_channel");
  const one = await execute(fresh, "本周简报已整理。");
  const two = await execute(fresh, "本周简报已整理。", 2);
  if (one.channel_id === two.channel_id || one.message_id === two.message_id) throw Error("未分别新开频道");
  await press(button("停用", row(weekly)));
  if (!await focused(button("取消", row(weekly)))) throw Error("停用默认焦点不安全");
  await post(base + "/" + fresh.id + "/actions", button("确认停用", row(weekly)));
  await row(weekly).locator(".schedule-state").getByText("已停用", { exact: true }).waitFor();

  client = await page.context().browser().newPage({ hasTouch: true, viewport: { width: 1440, height: 900 } });
  try {
    await client.goto(new URL("/", page.url()).href);
    await visit();
    const report = "每周订单子区";
    await client.setViewportSize({ width: 390, height: 844 });
    await begin(report, "new_subarea");
    await select("任务负责人").selectOption({ label: "白露" });
    await settings().getByText(/每次执行都会新建任务子区/).waitFor();
    await field("任务内容").fill("汇总本周订单");
    await capture("touch-create", button("创建计划"), 390);
    const work = await create(report, "new_subarea");
    const first = await execute(work, "本周订单已汇总。");
    const second = await execute(work, "本周订单已汇总。", 2);
    if (!first.task_id || !second.task_id || first.task_id === second.task_id) throw Error("未分别新开任务子区");
  } finally {
    await client.close();
  }
  if (errors.length) throw Error(errors.join("\n"));
  return "scheduled-channels-e2e passed";
}
