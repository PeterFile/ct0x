async page => {
  const panel = page.getByRole("complementary", { name: "频道详情" });
  const button = (root, name) => root.getByRole("button", { name, exact: true });
  const title = "核对本季度数据及附录中的同名文件和长中文项目路径".repeat(5);
  await page.route("**/channels/*/tasks*", async route => {
    const url = new URL(route.request().url());
    if (!url.pathname.endsWith("/tasks") || route.request().method() !== "GET") return route.continue();
    const items = Array.from({ length: 6 }, (_, i) => ({
      project_id: url.pathname.split("/")[4], channel_id: url.pathname.split("/")[6],
      id: "test-task-" + i, title: title + i, status: i ? "completed" : "stopped",
      revision: 1, created_at: "2026-12-10T08:00:00Z",
    }));
    await route.fulfill({ json: { items } });
  });
  await page.setViewportSize({ width: 1440, height: 900 });
  await button(page, "频道侧栏").click();
  const group = panel.getByRole("region", { name: "已结束" });
  const search = panel.getByRole("searchbox", { name: "筛选任务" });
  const row = button(group, title + "0 · 已停止");
  await row.waitFor();
  for (const width of [1440, 1200, 900, 704, 703, 390, 1440]) {
    await page.setViewportSize({ width, height: 900 });
    if (await group.locator(".task-row").count() !== 3) throw Error("已结束首屏条数错误");
    await search.fill("同名文件");
    if (await group.locator(".task-row").count() !== 6) throw Error("筛选遗漏已结束任务");
    const fits = await row.evaluate(el => {
      const time = el.querySelector("time");
      return el.offsetHeight >= 30 && el.querySelector(".status-mark").getBoundingClientRect().width === 14 &&
        getComputedStyle(time).fontSize === "11px" && time.getBoundingClientRect().right <= el.getBoundingClientRect().right &&
        el.querySelector(".ops-pick-title").getBoundingClientRect().right < time.getBoundingClientRect().left &&
        document.documentElement.scrollWidth <= innerWidth;
    });
    if (!fits) throw Error("长任务标题挤压状态或创建时间 " + width);
    const clear = button(panel, "清空筛选");
    await search.press("Tab");
    if (!await clear.evaluate(el => el === document.activeElement)) throw Error("无法从筛选框移入清空动作");
    await clear.press("Enter");
    if (await search.inputValue() || !await search.evaluate(el => el === document.activeElement) ||
        await group.locator(".task-row").count() !== 3) throw Error("清空匹配项未恢复焦点或原组");
    await search.fill("不在本页");
    await panel.getByRole("status").filter({ hasText: "本页任务与待办无匹配" }).waitFor();
    await clear.click();
    if (await clear.count() || await search.inputValue() || !await search.evaluate(el => el === document.activeElement) ||
        await group.locator(".task-row").count() !== 3) throw Error("无匹配时未正确恢复列表");
  }
  await row.press("Shift+F10");
  await page.getByRole("menuitem", { name: "查看任务详情" }).waitFor();
  await page.keyboard.press("Escape");
  if (!await row.evaluate(el => el === document.activeElement)) throw Error("未恢复任务焦点");
  return "已结束筛选、长标题、键盘菜单与焦点检查通过";
}
