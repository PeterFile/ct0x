async page => {
  const panel = page.getByRole("complementary", { name: "频道详情" });
  const button = (root, name) => root.getByRole("button", { name, exact: true });
  const title = "核对本季度数据及附录中的同名文件和长中文项目路径".repeat(5);
  await page.route(/\/channels\/[^/]+\/tasks(?:\/test-task-0)?(?:\?.*)?$/, async route => {
    const url = new URL(route.request().url());
    if (route.request().method() !== "GET") return route.continue();
    const items = Array.from({ length: 6 }, (_, i) => ({
      project_id: url.pathname.split("/")[4], channel_id: url.pathname.split("/")[6],
      id: "test-task-" + i, title: title + i, status: i ? "completed" : "stopped",
      assignee_member_id: "m1", repository_ids: ["api", "web"],
      revision: 1, created_at: "2026-12-10T08:00:00Z",
    }));
    if (url.pathname.endsWith("/tasks/test-task-0")) return route.fulfill({ json: items[0] });
    if (url.pathname.endsWith("/tasks")) return route.fulfill({ json: { items } });
    return route.continue();
  });
  await page.setViewportSize({ width: 1440, height: 900 });
  await button(page, "频道侧栏").click();
  const group = panel.getByRole("region", { name: "已结束" });
  await button(panel, "筛选任务").click();
  const search = panel.getByRole("searchbox", { name: "筛选任务" });
  const row = button(group, title + "0 已停止");
  await row.waitFor();
  for (const width of [1440, 1200, 900, 704, 703, 390, 1440]) {
    await page.setViewportSize({ width, height: 900 });
    if (await group.locator(".task-row").count() !== 3) throw Error("已结束首屏条数错误");
    await search.fill("同名文件");
    if (await group.locator(".task-row").count() !== 6) throw Error("筛选遗漏已结束任务");
    const fits = await row.evaluate(el => {
      const time = el.querySelector("time");
      const date = time.getBoundingClientRect();
      const heading = el.querySelector(".ops-pick-title").getBoundingClientRect();
      const mark = el.querySelector(".status-mark").getBoundingClientRect();
      const number = el.querySelector("code").getBoundingClientRect();
      const owner = el.querySelector(".avatar-art").getBoundingClientRect();
      return el.offsetHeight >= 30 && mark.width === 14 && getComputedStyle(time).fontSize === "11px" &&
        heading.width > 0 && heading.right < mark.left && heading.bottom <= date.top && mark.bottom <= owner.top &&
        date.left === heading.left && date.right < number.left && number.width > 0 && number.right < owner.left &&
        owner.right <= el.getBoundingClientRect().right && el.scrollWidth <= el.clientWidth &&
        document.documentElement.scrollWidth <= innerWidth;
    });
    if (!fits) throw Error("长标题、状态、日期、编号或负责人头像错位 " + width);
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
  await row.click();
  const detail = panel.getByRole("region", { name: "任务详情" });
  await detail.getByText("工作仓库", { exact: true }).waitFor();
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 900 });
    const fits = await detail.locator(".task-byline").evaluate(el => {
      const [status, created, repositories] = [...el.querySelectorAll("dt")].map(label => label.getBoundingClientRect());
      const [mark, date, count] = [...el.querySelectorAll("dd")].map(value => value.getBoundingClientRect());
      return status.top === created.top && status.right < created.left && status.bottom <= mark.top &&
        created.bottom <= date.top && repositories.bottom <= count.top && el.scrollWidth <= el.clientWidth &&
        document.documentElement.scrollWidth <= innerWidth;
    });
    if (!fits) throw Error("摘要信息未分栏或横向溢出 " + width);
  }
  await button(detail, "返回任务列表").click();
  if (!await row.evaluate(el => el === document.activeElement)) throw Error("离开任务详情后未恢复焦点");
  return "已结束筛选、两行任务卡、详情分栏、键盘菜单与焦点检查通过";
}
