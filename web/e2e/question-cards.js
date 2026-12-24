async page => {
  page.setDefaultTimeout(12000);
  const button = (root, name) => root.getByRole("button", { name, exact: true });
  const chat = root => root.getByRole("region", { name: "消息时间线" });
  const receipt = (root, stage) => root.getByText(stage + " · 确认导出范围", { exact: true });
  const form = root => root.getByRole("form", { name: "确认导出范围" });
  const answer = root => root.getByRole("textbox", { name: "自定义或补充" });
  const inbox = page.getByRole("dialog", { name: "收件箱" });
  const task = page.getByRole("region", { name: "任务详情" });
  const message = form(chat(page));
  const enterArea = async root => {
    await button(root, "子区").click();
    const menu = root.getByRole("dialog", { name: "子区", exact: true });
    await menu.getByText("核查固定版本", { exact: true }).click();
    await form(chat(root)).waitFor();
  };
  const select = async root => {
    await root.setViewportSize({ width: 1440, height: 900 });
    await button(root, "测试").click();
    await button(root, "群").click();
    await enterArea(root);
  };
  const first = async root => {
    await root.getByRole("radio", { name: "是", exact: true }).press("ArrowDown");
    if (!await root.getByRole("radio", { name: "否", exact: true }).isChecked()) throw Error("无法用键盘选择答案");
    await button(root, "下一题").click();
    await root.getByRole("radio", { name: "CSV" }).check();
  };
  const last = async root => {
    await button(root, "下一题").click();
    await root.getByRole("checkbox", { name: "名称" }).check();
    await root.getByRole("checkbox", { name: "日期" }).check();
    await answer(root).fill("日期用本地时间");
  };
  await select(page);
  if ((await chat(page).innerText()).split("现有数据只有工作日").length !== 2) throw Error("重复展示问题正文或未显示推荐理由");
  if ((await chat(page).getByRole("form").count()) !== 1) throw Error("普通消息也出现了问题卡");
  await page.setViewportSize({ width: 390, height: 844 });
  const current = page.getByRole("region", { name: "当前子区" }).locator(".subarea-current[data-state]");
  await current.filter({ hasText: "等待你" }).waitFor();
  if (await current.evaluate(node => node.scrollWidth > node.clientWidth || node.getBoundingClientRect().right > innerWidth)) {
    throw Error("窄屏子区状态被截断");
  }
  await message.scrollIntoViewIfNeeded();
  await page.screenshot({ path: "mobile.png" });
  if (await message.evaluate(node => node.scrollWidth > node.clientWidth)) throw Error("窄屏问题卡横向溢出");
  await first(message);
  await answer(message).fill("按中文排序");
  await page.setViewportSize({ width: 1440, height: 900 });
  await button(page, "其他频道").click();
  await message.waitFor({ state: "hidden" });
  await button(page, "群").click();
  await enterArea(page);
  if (await answer(message).inputValue() !== "按中文排序") throw Error("切换频道后草稿丢失");
  await button(chat(page), "查看关联任务").click();
  await button(task, "在此作答").waitFor();
  if (await form(task).count() || await answer(message).inputValue() !== "按中文排序") throw Error("查看任务抢走了聊天编辑");
  await button(task, "定位原题").click();
  if (await form(task).count() || await answer(message).inputValue() !== "按中文排序") throw Error("定位原题误转移编辑");
  await button(task, "在此作答").click();
  if (await message.count()) throw Error("同一题在两处可编辑");
  if (await answer(form(task)).inputValue() !== "按中文排序") throw Error("任务与聊天草稿不一致");
  if (await task.getByText(/独立验证|验证约定/).count()) throw Error("任务详情仍显示独立验证");
  await last(form(task));
  await button(chat(page), "在此作答").click();
  if (await answer(message).inputValue() !== "日期用本地时间") throw Error("任务输入未同步到聊天");
  await button(task, "在此作答").click();
  if (await answer(form(task)).inputValue() !== "日期用本地时间") throw Error("再次切回丢失补充");
  await page.screenshot({ path: "task.png" });
  await button(page, "收件箱").click();
  await inbox.getByRole("tab", { name: "待我处理", exact: true }).click();
  if (await answer(form(inbox)).inputValue() !== "日期用本地时间") throw Error("收件箱草稿不一致");
  const other = await page.context().browser().newPage();
  try {
    other.setDefaultTimeout(12000);
    await other.goto(page.url());
    await select(other);
    const second = form(chat(other));
    await first(second);
    await answer(second).fill("按中文排序");
    await last(second);
    await button(chat(other), "查看关联任务").click();
    const otherTask = other.getByRole("region", { name: "任务详情" });
    await button(otherTask, "在此作答").waitFor();
    if (await form(otherTask).count() || await answer(second).inputValue() !== "日期用本地时间") throw Error("详情重复展示作答表单");
    let reached = 0;
    let release;
    const gate = new Promise(resolve => { release = resolve; });
    const target = "**/me/decisions/*/answer";
    for (const client of [page, other]) await client.route(target, async route => {
      if (++reached === 2) release();
      await gate;
      await route.continue();
    });
    const responses = await Promise.all([
      page.waitForResponse(target), other.waitForResponse(target),
      button(form(inbox), "提交答复").click(), button(second, "提交答复").click(),
    ]);
    const [a, b] = await Promise.all(responses.slice(0, 2).map(response => response.json()));
    if (!a.answer_id || a.answer_id !== b.answer_id || !a.subarea_id || a.subarea_id !== b.subarea_id || a.answers?.[2].text !== "日期用本地时间") throw Error("跨入口作答未复用回执");
    if (a.answer_progress !== "saved" || b.answer_progress !== "saved") throw Error("未接收时提前显示工作已恢复");
    await inbox.getByRole("tab", { name: "已答回执", exact: true }).click();
    const fixture = async action => {
      const response = await page.request.post(new URL("/__fixture/" + action, page.url()).href);
      if (!response.ok()) throw Error("无法推进运行器状态 " + action);
    };
    for (const [state, label] of [["saved", "答复已保存"], ["received", "答复已接收"], ["resumed", "工作已恢复"]]) {
      if (state === "received") {
        await fixture("disconnect-events");
        const offline = other.getByText("连接中断，正在重连", { exact: true });
        await offline.waitFor();
        await other.screenshot({ path: "disconnected.png" });
        await fixture(state);
        const restored = other.waitForResponse(response => {
          const url = new URL(response.url());
          return url.pathname === "/api/v1/events" && url.searchParams.get("after") &&
            url.searchParams.get("activity_subarea_id") === a.subarea_id && response.ok();
        });
        await fixture("reconnect-events");
        await restored;
        await offline.waitFor({ state: "hidden" });
      } else if (state === "resumed") {
        await fixture(state);
      }
      for (const root of [inbox, chat(other), otherTask]) {
        const summary = receipt(root, label);
        await summary.waitFor();
        const stages = root.getByRole("status").filter({ hasText: "确认导出范围" });
        if (await stages.count() !== 1) throw Error("同一问题显示多份进度");
        const details = root.locator("details").filter({ hasText: "确认导出范围" });
        if (state === "saved") {
          if (await summary.evaluate(n => n.closest("details").open)) throw Error("答复未折叠");
          await summary.click();
        }
        const answer = details.getByText(/日期用本地时间/);
        await answer.waitFor();
        const text = await answer.innerText();
        for (const part of ["否", "CSV", "按中文排序", "名称", "日期"]) {
          if (!text.includes(part)) throw Error("答复详情缺少 " + part);
        }
      }
      await page.screenshot({ path: "inbox-" + state + ".png" });
      await other.screenshot({ path: "chat-task-" + state + ".png" });
    }
    await button(inbox, "关闭收件箱").click();
    await form(task).waitFor({ state: "hidden" });
    await receipt(task, "工作已恢复").waitFor();
    await page.reload();
    const summary = receipt(chat(page), "工作已恢复");
    await summary.waitFor();
    if (await summary.evaluate(n => n.closest("details").open)) throw Error("刷新后回执未折叠");
    await summary.click();
    await chat(page).locator("details").filter({ hasText: "确认导出范围" }).getByText(/日期用本地时间/).waitFor();
    await page.screenshot({ path: "receipt.png" });
  } finally {
    await other.close();
  }
  return "question-cards-e2e passed";
}
