async page => {
  page.setDefaultTimeout(10000);
  const posts = [];
  page.on("request", req => {
    if (req.method() === "POST" && req.url().endsWith("/subareas")) posts.push(req.postDataJSON());
  });
  const button = name => page.getByRole("button", { name, exact: true });
  await page.setViewportSize({ width: 1440, height: 900 });
  await button("项目").click();
  await button("群").click();
  const chat = page.getByRole("textbox", { name: "消息", exact: true });
  await chat.fill("原频道草稿");
  await button("频道侧栏").click();
  await button("新建任务").click();
  const title = page.getByRole("textbox", { name: "任务目标", exact: true });
  const create = button("创建并开始");
  if (await create.isEnabled() || await button("丢弃草稿").count()) throw Error("空表单不能提交或丢弃");
  await page.getByText("从频道原话填写", { exact: true }).click();
  const sources = page.getByLabel("本频道中你发过的消息");
  await sources.getByRole("option", { name: /周报的数字/ }).waitFor({ state: "attached" });
  await sources.selectOption({ index: 1 });
  if (await title.inputValue()) throw Error("仅选中原话就替换目标");
  await button("填入任务目标").click();
  if (await title.inputValue() !== "周报的数字" || !await title.evaluate(el => el === document.activeElement)) throw Error("未填入摘要或焦点丢失");
  await title.fill(" 核对周报 ");
  await page.getByText("说明、类型和负责人", { exact: true }).click();
  const owner = page.getByRole("combobox", { name: "负责成员", exact: true });
  await owner.selectOption({ label: "小周" });
  const budget = page.getByRole("textbox", { name: "任务消费上限（美元，可选）", exact: true });
  await budget.fill("0.0000001");
  if (await create.isEnabled()) throw Error("不能舍入超出精度的金额");
  await budget.fill("0.125001");
  await page.setViewportSize({ width: 1440, height: 405 });
  const panel = page.locator(".task-panel > .ops");
  await title.focus();
  await title.evaluate(el => el.setSelectionRange(1, 3));
  await title.press("Tab");
  await panel.hover();
  await page.mouse.wheel(0, 165);
  await page.waitForFunction(() => document.querySelector(".task-panel > .ops").scrollTop > 40);
  const position = await panel.evaluate(el => el.scrollTop);
  await button("成员").focus();
  if (await panel.evaluate(el => el.scrollTop) !== position) throw Error("固定标题栏获取焦点时改变了表单滚动");
  await page.keyboard.press("Enter");
  await button("详情").click();
  await title.waitFor();
  if (await panel.evaluate(el => el.scrollTop) !== position || !await title.evaluate(el => el.selectionStart === 1 && el.selectionEnd === 3)) {
    throw Error("切回任务未恢复表单滚动和选区");
  }
  await page.setViewportSize({ width: 1440, height: 900 });
  await button("返回任务列表").click();
  await button("新建任务").click();
  if (await title.inputValue() !== " 核对周报 " || await owner.locator("option:checked").innerText() !== "小周") throw Error("重开后未恢复负责人和目标");
  await button("丢弃草稿").click();
  if (!await button("继续编辑").evaluate(el => el === document.activeElement)) throw Error("危险确认初始焦点错误");
  await page.keyboard.press("Escape");
  await page.getByRole("dialog", { name: "丢弃任务草稿" }).waitFor({ state: "hidden" });
  if (posts.length || await chat.inputValue() !== "原频道草稿") throw Error("确认前发生写入或清空聊天草稿");
  if (await budget.inputValue() !== "0.125001") throw Error("重开后未保留任务上限");
  for (const width of [1440, 1200, 900, 390, 1440]) {
    await page.setViewportSize({ width, height: 900 });
    await budget.scrollIntoViewIfNeeded();
    if (await page.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth)) {
      throw Error("任务表单超出页面宽度 " + width);
    }
    await page.screenshot({ path: "draft-" + width + ".png" });
  }
  await page.screenshot({ path: "draft.png" });
  await create.click();
  await page.getByText("子区已创建 核对周报", { exact: true }).waitFor();
  await page.getByRole("region", { name: "任务详情" }).getByRole("heading", { name: "核对周报" }).waitFor();
  if (posts.length !== 1 || Object.keys(posts[0]).sort().join(",") !== "assignee_member_id,description,initial_budget_usd,kind,title" ||
      posts[0].initial_budget_usd !== 0.125001 || posts[0].title !== "核对周报" || posts[0].description !== "周报的数字。\n逐条留存来源。") throw Error("创建请求内容或次数错误");
  await page.screenshot({ path: "created.png" });
  return "task-create-e2e passed";
}
