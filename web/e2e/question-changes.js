async page => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const button = name => page.getByRole("button", { name, exact: true });
  await button("测试").click();
  await button("群").click();
  const timeline = page.getByRole("region", { name: "消息时间线" });
  const questions = timeline.getByRole("article").filter({ hasText: "要保留周末的样本吗？" });
  const summary = questions.getByRole("button", { name: /1 个文件有变更/ });
  await summary.waitFor();
  if (await questions.count() !== 2 || await timeline.locator(".change-summary").count() !== 1) {
    throw new Error("同文提问的文件变更重复或缺失");
  }
  const owner = questions.filter({ has: page.getByRole("button", { name: /1 个文件有变更/ }) });
  const input = page.getByRole("textbox", { name: "消息", exact: true });
  const draft = "周末请只保留有效样本";
  await owner.hover();
  await owner.getByRole("button", { name: "回复", exact: true }).click();
  await input.fill(draft);
  const target = page.getByRole("button", { name: /答复 任务负责人.*要保留周末的样本吗/ });
  await target.waitFor();
  await button("发送答复").waitFor();
  await page.screenshot({ path: "question-changes.png" });
  const source = await summary.evaluate(button => button.closest("article").dataset.message);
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
  await button("查看项目变更").click();
  const history = page.getByRole("region", { name: "项目变更记录" });
  await history.getByRole("button", { name: "定位成员消息" }).press("Enter");
  await timeline.locator('[data-message="' + source + '"][data-located="true"]').getByRole("button", { name: /1 个文件有变更/ }).waitFor();
  await page.screenshot({ path: "question-history.png" });
  return "question-changes-e2e passed";
}
