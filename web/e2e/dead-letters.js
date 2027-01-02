async page => {
  const touch = await page.context().browser().newPage({ hasTouch: true, viewport: { width: 1440, height: 900 } });
  const button = (root, name) => root.getByRole("button", { name, exact: true });
  const center = client => client.getByRole("dialog", { name: "死信中心" });
  const failure = client => center(client).getByRole("article").filter({ hasText: "请核对周五的出库数量" });
  const replay = client => button(failure(client), "重放");
  const checkWidth = async (client, width) => {
    await client.setViewportSize({ width, height: width < 700 ? 844 : 900 });
    await replay(client).waitFor();
    if (await center(client).evaluate(node => {
      const rect = node.getBoundingClientRect();
      return document.documentElement.scrollWidth > innerWidth || node.scrollWidth > node.clientWidth ||
        rect.left < 0 || rect.right > innerWidth;
    })) throw Error("死信中心横向溢出 " + width);
  };
  try {
    await page.setViewportSize({ width: 1440, height: 900 });
    await touch.goto(new URL("/", page.url()).href);
    for (const client of [page, touch]) {
      client.setDefaultTimeout(12000);
      await button(client, "项目").click();
      await button(client, "群").click();
      const entry = button(client.getByRole("navigation", { name: "频道工具" }), "死信中心");
      if (client === touch) {
        await client.setViewportSize({ width: 390, height: 844 });
        await entry.tap();
      } else {
        await entry.press("Enter");
      }
      await failure(client).filter({ hasText: "不可用" }).waitFor();
      await replay(client).waitFor();
    }
    for (const width of [1440, 1200, 900, 390, 1440]) await checkWidth(page, width);
    await checkWidth(touch, 390);
    await page.screenshot({ path: "desktop.png" });
    await touch.screenshot({ path: "mobile.png" });

    const add = button(center(page), "添加筛选");
    await add.press("Enter");
    await button(center(page), "收件人").press("Enter");
    const recipient = center(page).getByRole("searchbox", { name: "搜索收件人" });
    await recipient.fill("库存");
    await recipient.press("ArrowDown");
    const member = center(page).getByRole("radio", { name: "库存核对员" });
    if (!await member.evaluate(node => node === document.activeElement)) throw Error("键盘无法聚焦收件人");
    await member.press("Space");
    await button(center(page), "应用").click();
    await button(center(page), "移除收件人筛选").waitFor();
    await replay(page).waitFor();
    await button(center(page), "移除收件人筛选").click();
    await replay(page).waitFor();

    const stage = button(center(touch), "阶段");
    await stage.tap();
    const panel = center(touch).getByRole("dialog", { name: "阶段" });
    await panel.getByRole("radio", { name: "未能安排" }).tap();
    if (await panel.evaluate(node => {
      const rect = node.getBoundingClientRect();
      return node.scrollWidth > node.clientWidth || rect.left < 0 || rect.right > innerWidth || rect.top < 0 || rect.bottom > innerHeight;
    })) throw Error("窄屏筛选菜单超出可见范围");
    await touch.screenshot({ path: "mobile-filter.png" });
    await touch.keyboard.press("Escape");
    await panel.waitFor({ state: "hidden" });
    if (!await stage.evaluate(node => node === document.activeElement)) throw Error("关闭筛选后未回到阶段按钮");
    await replay(touch).waitFor();

    const target = "**/dead-letters/actions";
    const requests = [];
    let release;
    const sent = new Promise(resolve => { release = resolve; });
    for (const client of [page, touch]) await client.route(target, async route => {
      requests.push(route.request());
      if (requests.length === 2) release();
      await sent;
      await route.continue();
    });
    const [desktop, mobile] = await Promise.all([
      page.waitForResponse(target), touch.waitForResponse(target),
      replay(page).click(), replay(touch).tap(),
    ]);
    const keys = requests.map(request => request.headers()["idempotency-key"]);
    const actions = requests.map(request => request.postDataJSON());
    if (requests.length !== 2 || !keys.every(Boolean) || keys[0] === keys[1] ||
        !actions.every(action => action.action === "replay" && action.items.length === 1 && action.items[0].id) ||
        actions[0].items[0].id !== actions[1].items[0].id) throw Error("两个页面没有用独立请求键重放同一条死信");
    const statuses = [];
    for (const [client, response] of [[page, desktop], [touch, mobile]]) {
      if (!response.ok()) throw Error("重放请求失败 " + response.status());
      const result = await response.json();
      const item = result.items[0];
      if (result.items.length !== 1 || item.id !== actions[0].items[0].id || !item.detail) throw Error("重放回执未对应原死信");
      statuses.push(item.status);
      await center(client).getByRole("status").filter({ hasText: item.detail }).waitFor();
      await replay(client).waitFor({ state: "hidden" });
    }
    if (statuses.sort().join() !== "replayed,unchanged") throw Error("同一次失败被重复处理 " + statuses);
    await button(center(page), "状态").click();
    await center(page).getByRole("radio", { name: "已请求重放" }).click();
    await button(center(page), "应用").click();
    const history = failure(page).locator("details").filter({ hasText: "重试历史" });
    await history.locator("summary").click();
    await history.getByText(/不可用/).first().waitFor();
    await history.getByText(/重放/).first().waitFor();
    await page.screenshot({ path: "history.png" });
    await button(failure(page), "定位原消息").click();
    const timeline = page.getByRole("region", { name: "消息时间线" });
    const original = timeline.locator('[data-located="true"]').filter({ hasText: "请核对周五的出库数量" });
    await original.waitFor();
    await timeline.getByText("已收到", { exact: true }).waitFor();
    await original.getByText(/本次未安排|重新安排|查看死信/).first().waitFor({ state: "hidden" });
    if (await original.getByText(/已投递|本次未安排|重新安排|查看死信/).count()) throw Error("原消息仍显示已经处理的投递状态");
    await page.screenshot({ path: "delivered.png" });
    return "dead-letters-e2e passed " + statuses.join();
  } catch (error) {
    await page.screenshot({ path: "desktop-error.png" });
    await touch.screenshot({ path: "mobile-error.png" });
    throw error;
  } finally {
    await touch.close();
  }
}
