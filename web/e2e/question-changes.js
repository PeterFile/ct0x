async page => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const button = name => page.getByRole("button", { name, exact: true });
  await button("项目").click();
  await button("群").click();
  const timeline = page.getByRole("region", { name: "消息时间线" });
  const questions = timeline.getByRole("article").filter({ hasText: "要保留周末的样本吗？" });
  await questions.waitFor();
  const mainSource = await questions.getAttribute("data-message");
  if (!mainSource || await timeline.locator(".change-summary").count() ||
      await timeline.getByRole("region", { name: /^变更文件，共/ }).count()) {
    throw new Error("主频道同文提问误带了负责人的变更");
  }
  await button("子区").click();
  const areas = page.getByRole("dialog", { name: "子区", exact: true });
  await areas.getByText("核查固定版本", { exact: true }).click();
  const expand = row => row.getByRole("region", { name: "变更文件，共 1 个", exact: true })
    .getByRole("button", { name: /^变更文件 1 / }).click();
  await expand(questions);
  const owner = questions.filter({ has: page.getByRole("button", { name: /1 个文件有变更/ }) });
  const summary = owner.getByRole("button", { name: /1 个文件有变更/ });
  await summary.waitFor();
  const source = await owner.getAttribute("data-message");
  if (!source || source === mainSource || await questions.count() !== 1 || await timeline.locator(".change-summary").count() !== 1) {
    throw new Error("子区提问的来源或文件变更不符");
  }
  const input = page.getByRole("textbox", { name: "消息", exact: true });
  const draft = "周末请只保留有效样本";
  await owner.hover();
  await owner.getByRole("button", { name: "回复", exact: true }).click();
  await input.fill(draft);
  const target = page.getByRole("button", { name: /答复 任务负责人.*要保留周末的样本吗/ });
  await target.waitFor();
  await button("发送答复").waitFor();
  await page.screenshot({ path: "question-changes.png" });
  const counts = summary.locator(".change-counts");
  await counts.waitFor();
  const full = await counts.innerText();
  await button("频道侧栏").click();
  await button("更多频道操作").click();
  await page.getByRole("menuitem", { name: "项目变更", exact: true }).click();
  await button("历史记录").click();
  const project = page.getByRole("region", { name: "项目变更记录" });
  const statistics = project.locator(".change-counts");
  await statistics.waitFor();
  await counts.waitFor({ state: "hidden", timeout: 4000 });
  if (!full || await statistics.innerText() !== full || !await summary.isVisible() || await input.inputValue() !== draft) {
    throw Error("同轮变更未保留统计、聊天入口或草稿");
  }
  await page.screenshot({ path: "question-shared.png" });
  await button("关闭详情").click();
  await counts.waitFor();
  if (await counts.innerText() !== full || !await target.isVisible()) throw Error("关闭项目历史后未恢复本轮增删数或答复对象");
  await summary.press("Enter");
  const dialog = page.getByRole("dialog", { name: "本次变更" });
  await dialog.getByRole("region", { name: "文件差异" }).getByText("样本预览", { exact: true }).waitFor();
  const detail = await dialog.innerText();
  if (!detail.includes("preview.txt") || !detail.includes("任务负责人")) throw new Error("成员或变更文件不符");
  await page.screenshot({ path: "question-diff.png" });
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "detached" });
  if (!await summary.evaluate(el => el === document.activeElement) || !await target.isVisible() ||
      await input.inputValue() !== draft || !await button("发送答复").isEnabled()) {
    throw new Error("关闭变更后焦点、待答对象或草稿发生变化");
  }
  await button("返回主频道").click();
  await timeline.locator('[data-message="' + mainSource + '"]').waitFor();
  if (await input.inputValue()) throw new Error("子区答复草稿串入了主频道");
  await button("频道侧栏").click();
  await button("更多频道操作").click();
  await page.getByRole("menuitem", { name: "项目变更", exact: true }).click();
  await button("历史记录").click();
  const history = page.getByRole("region", { name: "项目变更记录" });
  await history.getByRole("button", { name: "定位成员消息" }).press("Enter");
  const located = timeline.locator('[data-message="' + source + '"][data-located="true"]');
  await expand(located);
  await located.getByRole("button", { name: /1 个文件有变更/ }).waitFor();
  await button("返回主频道").waitFor();
  await target.waitFor();
  if (await input.inputValue() !== draft) throw new Error("从项目变更定位后丢失了子区草稿");
  await page.screenshot({ path: "question-history.png" });
  return "question-changes-e2e passed";
}
