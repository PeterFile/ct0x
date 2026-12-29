async page => {
  const touch = await page.context().browser().newPage({ hasTouch: true, viewport: { width: 390, height: 844 } });
  const button = (root, name) => root.getByRole("button", { name, exact: true });
  const center = client => client.getByRole("dialog", { name: "主动建议", exact: true });
  const finding = client => center(client).getByRole("article", { name: "补齐库存校验" });
  const accept = client => button(finding(client), "采纳并创建任务，指派「主动巡检」开工");
  const settings = client => client.getByRole("dialog", { name: "工作区设置", exact: true });
  const entry = client => button(settings(client), "主动建议");
  const schedules = async client => {
    const activate = item => client === touch ? item.tap() : item.click();
    await activate(button(client, "工作区设置"));
    if (client === touch) await settings(client).locator('[aria-controls="settings-navigation"]').tap();
    await activate(button(settings(client), "定时工作"));
  };
  const read = async path => page.evaluate(async path => {
    const response = await fetch("/api/v1" + path);
    if (!response.ok) throw Error("读取验收记录失败 " + path + " " + response.status);
    return response.json();
  }, path);
  const snapshot = async () => {
    const projects = (await read("/projects")).items;
    const project = projects.find(item => item.name === "测试");
    const path = "/projects/" + project.id + "/channels";
    const channels = (await read(path)).items;
    const channel = channels.find(item => item.name === "群");
    const scope = path + "/" + channel.id;
    const tasks = (await read(scope + "/tasks")).items;
    const messages = (await read(scope + "/messages")).items;
    return { projects, channels, tasks, messages, scope };
  };
  const checkWidth = async (client, width) => {
    await client.setViewportSize({ width, height: width < 700 ? 844 : 900 });
    const dialog = center(client);
    if (await dialog.evaluate(node => {
      const rect = node.getBoundingClientRect();
      return document.documentElement.scrollWidth > innerWidth || rect.left < 0 || rect.right > innerWidth ||
        rect.top < 0 || rect.bottom > innerHeight || [node, ...node.querySelectorAll(".ui-dialog-body, .suggestion-row, .suggestion-toolbar")]
          .some(element => element.scrollWidth > element.clientWidth + 1);
    })) throw Error("主动建议超出可见范围 " + width);
  };
  const actions = "**/me/suggestions/*/actions";
  const requests = [];
  const errors = [];
  for (const client of [page, touch]) {
    client.setDefaultTimeout(15000);
    client.on("pageerror", error => errors.push(error.message));
  }
  try {
    await page.setViewportSize({ width: 1440, height: 900 });
    await button(page, "项目").click();
    await button(page, "群").click();
    const chat = page.getByRole("textbox", { name: "消息", exact: true });
    await chat.fill("原频道尚未发送的检查清单");
    const before = await snapshot();
    if (before.tasks.length || (await read("/me/look-around/grants")).length) throw Error("夹具应从没有任务和授权的项目开始");
    if (await button(page, "主动建议").count()) throw Error("侧栏仍有主动建议");
    await schedules(page);
    await entry(page).press("Enter");
    await center(page).getByText("暂无待审阅的建议").waitFor();
    await page.keyboard.press("Escape");
    await center(page).waitFor({ state: "hidden" });
    if (!await entry(page).evaluate(node => node === document.activeElement)) throw Error("关闭主动建议未回到原入口");
    await button(settings(page), "关闭设置，返回聊天").click();
    if (await chat.inputValue() !== "原频道尚未发送的检查清单") throw Error("查看主动建议丢失了频道草稿");
    await schedules(page);
    await entry(page).click();
    await button(center(page), "巡检与授权").click();
    const authorize = async (name, firstGrant = false) => {
      const grant = button(center(page), "授权此项目只读巡检");
      await grant.waitFor();
      if (await grant.isEnabled()) throw Error("未手动选择 Bot 就允许授权");
      await center(page).getByRole("combobox", { name: "接收任务的频道" }).selectOption({ label: "#群" });
      await center(page).getByRole("combobox", { name: "提出并执行建议的 Bot" }).selectOption({ label: name });
      if (firstGrant) {
        await center(page).getByText("test", { exact: true }).waitFor();
        await center(page).getByText("inspection-model", { exact: true }).waitFor();
        await center(page).getByText(/工作区月预算.*10\.00/).waitFor();
        for (const width of [1440, 1200, 900, 390, 1440]) await checkWidth(page, width);
        await page.screenshot({ animations: "disabled", path: "authorize.png" });
      }
      const [authorized] = await Promise.all([
        page.waitForResponse(response => response.url().endsWith("/me/look-around/grants") && response.request().method() === "POST"),
        grant.click(),
      ]);
      if (!authorized.ok()) throw Error("未能授权 " + authorized.status());
      return authorized.json();
    };
    const inspect = async (name, target, added) => {
      const row = center(page).getByRole("article", { name, exact: true });
      const start = button(row, "立即巡检");
      await start.waitFor();
      if ((await read("/me/look-around/inspections")).items.some(run => run.grant_id === target.id)) throw Error("授权后自动发起了巡检");
      const [response] = await Promise.all([page.waitForResponse("**/look-around/grants/*/inspect"), start.click()]);
      if (!response.ok()) throw Error("巡检请求失败 " + response.status());
      const run = await response.json();
      if (run.state !== "succeeded" || run.added !== added || run.found !== 1 || run.bot_id !== target.bot_id ||
        run.model !== "inspection-model" || run.actual_usd !== 0.01) throw Error("巡检结果、模型或费用不符 " + run.state);
      await center(page).getByText(new RegExp("发现 1 项，新增 " + added + " 项")).waitFor();
      return run;
    };
    const target = await authorize("主动巡检", true);
    const first = await inspect("主动巡检", target, 1);
    await center(page).getByText("授权其他 Bot", { exact: true }).click();
    const other = await authorize("补货核对员");
    if (other.bot_id === target.bot_id) throw Error("第二次授权没有选择另一位 Bot");
    const second = await inspect("补货核对员", other, 0);
    await center(page).getByText(/工作区月预算.*9\.98/).first().waitFor();
    await center(page).getByRole("region", { name: "巡检记录" }).evaluate(node => node.scrollIntoView({ block: "end" }));
    await page.screenshot({ animations: "disabled", path: "inspections.png" });
    await button(center(page), "返回建议").click();
    await touch.goto(new URL("/", page.url()).href);
    await schedules(touch);
    await entry(touch).tap();
    for (const client of [page, touch]) {
      await finding(client).getByText(/发现 2 次/).waitFor();
      await accept(client).waitFor();
      if (await center(client).getByRole("article").count() !== 1) throw Error("两次巡检重复生成建议");
    }
    await finding(page).getByText("发现记录", { exact: true }).click();
    const discoveries = finding(page).getByRole("list", { name: "发现记录" });
    await discoveries.getByText("首次提出").waitFor();
    const rows = discoveries.getByRole("listitem");
    if (await rows.count() !== 2 || !(await rows.nth(0).innerText()).includes("补货核对员") ||
        !(await rows.nth(1).innerText()).includes("主动巡检") || await discoveries.locator("time").count() !== 2) {
      throw Error("发现记录未保留首发 Bot 及另一位 Bot 的巡检时间");
    }
    for (const width of [1440, 1200, 900, 390, 1440]) {
      await checkWidth(page, width);
      await page.screenshot({ animations: "disabled", path: "review-" + width + ".png" });
    }
    await checkWidth(touch, 390);
    await touch.screenshot({ animations: "disabled", path: "review-touch.png" });
    const locate = button(finding(touch), "定位代码待办");
    await locate.tap();
    const code = touch.getByRole("dialog", { name: "代码待办" });
    await code.getByText("stock.go:3", { exact: true }).waitFor();
    await code.locator('[aria-current="location"]').filter({ hasText: "检查负库存" }).waitFor();
    await code.getByText(/func canShip/).waitFor();
    await touch.screenshot({ animations: "disabled", path: "source-touch.png" });
    await touch.keyboard.press("Escape");
    await code.waitFor({ state: "hidden" });
    if (!await locate.evaluate(node => node === document.activeElement)) throw Error("关闭源码后没有回到定位按钮");
    if (JSON.stringify(await snapshot()) !== JSON.stringify(before)) throw Error("采纳前项目、频道、任务或聊天已经发生变化");
    const suggestions = (await read("/me/suggestions")).items;
    if (suggestions.length !== 1 || suggestions[0].status !== "pending" || suggestions[0].seen_count !== 2 || suggestions[0].task_id) {
      throw Error("重复巡检未保留同一条待审建议");
    }
    const suggestion = suggestions[0];
    if (suggestion.first_inspection_id !== first.id || suggestion.original_grant_id !== target.id ||
        suggestion.bot_id !== target.bot_id || suggestion.title !== "补齐库存校验" || first.id === second.id) {
      throw Error("另一位 Bot 的发现覆盖了首发建议");
    }
    let release;
    const bothSent = new Promise(resolve => { release = resolve; });
    for (const client of [page, touch]) await client.route(actions, async route => {
      requests.push(route.request());
      if (requests.length === 2) release();
      await bothSent;
      await route.continue();
    });
    const [desktop, mobile] = await Promise.all([
      page.waitForResponse(actions), touch.waitForResponse(actions), accept(page).click(), accept(touch).tap(),
    ]);
    const keys = requests.map(request => request.headers()["idempotency-key"]);
    if (requests.length !== 2 || !keys.every(Boolean) || keys[0] === keys[1] || !requests.every(request =>
      request.url().endsWith("/suggestions/" + suggestions[0].id + "/actions") &&
      request.postDataJSON().action === "accept" && request.postDataJSON().version === suggestions[0].version)) {
      throw Error("两页没有使用不同的请求标识采纳同一版本的建议");
    }
    let taskID;
    for (const [client, response] of [[page, desktop], [touch, mobile]]) {
      if (!response.ok()) throw Error("采纳请求失败 " + response.status());
      const result = await response.json();
      if (result.id !== suggestions[0].id || result.status !== "accepted" || !result.task_id || result.member_id !== target.member_id ||
        taskID && result.task_id !== taskID) throw Error("并发采纳回执没有指向同一任务和原 Bot");
      taskID = result.task_id;
      await button(center(client), "查看已创建的任务").waitFor();
    }
    const after = await snapshot();
    if (after.tasks.length !== 1 || after.tasks[0].id !== taskID || after.tasks[0].assignee_member_id !== target.member_id) {
      throw Error("采纳后没有唯一指派给原 Bot 的任务");
    }
    await page.emulateMedia({ reducedMotion: "reduce" });
    await center(page).getByRole("tab", { name: "已采纳" }).click();
    await finding(page).getByText("处理记录").click();
    await finding(page).locator("p").filter({ hasText: /采纳$/ }).click({ trial: true });
    await page.screenshot({ animations: "disabled", path: "accepted.png" });

    await button(center(page), "巡检与授权").click();
    const author = center(page).getByRole("article", { name: "主动巡检", exact: true });
    const [revoked] = await Promise.all([
      page.waitForResponse(r => r.request().method() === "DELETE" && r.url().endsWith("/grants/" + target.id)),
      button(author, "撤销授权").click(),
    ]);
    if (!revoked.ok()) throw Error("撤销原授权失败");
    await author.waitFor({ state: "hidden" });
    await button(center(page), "返回建议").click();
    const hidden = center(page).getByRole("article", { name: "原建议已不可访问" });
    await hidden.waitFor();
    if (await button(hidden, "查看已创建的任务").count() || await hidden.getByText(/stock[.]go/).count()) {
      throw Error("其他 Bot 的授权暴露了已采纳任务或依据");
    }
    await button(center(page), "巡检与授权").click();
    await center(page).getByText("授权其他 Bot", { exact: true }).click();
    const restored = await authorize("主动巡检");
    if (restored.id === target.id || restored.member_id !== target.member_id) throw Error("未重新确认原 Bot");
    const history = (await read("/me/suggestions?status=accepted")).items;
    if (history.length !== 1 || history[0].task_id !== taskID || history[0].original_grant_id !== target.id ||
        history[0].grant_id !== target.id || history[0].unavailable || history[0].seen_count !== 2) {
      throw Error("重新授权原 Bot 后未恢复同一任务与两次发现记录");
    }
    await button(center(page), "返回建议").click();
    await finding(page).getByText("发现记录", { exact: true }).click();
    const records = finding(page).getByRole("list", { name: "发现记录" }).getByRole("listitem");
    await records.filter({ hasText: "主动巡检" }).waitFor();
    await records.filter({ hasText: "补货核对员" }).waitFor();
    await page.screenshot({ animations: "disabled", path: "restored.png" });
    for (const client of [page, touch]) {
      const link = button(center(client), "查看已创建的任务");
      if (client === touch) await link.tap();
      else await link.click();
      await client.getByRole("region", { name: "任务详情" }).getByRole("heading", { name: after.tasks[0].title, exact: true }).waitFor();
      await client.screenshot({ animations: "disabled", path: client === touch ? "task-touch.png" : "task.png" });
    }
    if (errors.length) throw Error(errors.join("\n"));
    return "suggestions-e2e passed 两位 Bot 分别巡检，一条建议，两页并发采纳，首发 Bot 收到一个任务";
  } catch (error) {
    await page.screenshot({ animations: "disabled", path: "desktop-error.png" });
    await touch.screenshot({ animations: "disabled", path: "touch-error.png" });
    throw error;
  } finally {
    await touch.close();
  }
}
