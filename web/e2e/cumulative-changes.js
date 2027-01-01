async page => {
  const button = name => page.getByRole("button", { name, exact: true });
  await button("项目").click();
  await button("群").click();
  const timeline = page.getByRole("region", { name: "消息时间线" });
  const question = timeline.getByRole("article").filter({ hasText: "继续处理吗？" });
  const entry = timeline.getByRole("button", { name: /请修改文件并发布结果.*已完成/ });
  await entry.waitFor();
  if (await question.count()) throw new Error("子区提问出现在主频道");
  await entry.click();
  await page.getByRole("region", { name: "当前子区" }).getByText("请修改文件并发布结果", { exact: true }).waitFor();
  await question.getByText("工作已恢复 是", { exact: true }).click();
  await question.getByText("继续处理吗？", { exact: true }).waitFor();
  const changed = question.getByRole("region", { name: "变更文件，共 1 个", exact: true });
  const toggle = changed.getByRole("button", { name: /^变更文件 1 / });
  await toggle.click();
  const summary = question.getByRole("button", { name: /1 个文件有变更/ });
  await summary.waitFor();
  const text = await summary.innerText();
  if (await timeline.locator(".change-summary").count() !== 1 || !text.includes("本轮未直接合入") || !text.includes("续办工作树已合入 review/continued")) {
    throw new Error("未能区分本轮工作树与续办工作树的合入状态");
  }
  await page.screenshot({ path: "summary.png" });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.reload();
  await toggle.press("Enter");
  await summary.press("Enter");
  const dialog = page.getByRole("dialog", { name: "本次变更" });
  await dialog.getByRole("region", { name: "文件差异" }).getByText("提问前的内容", { exact: true }).waitFor();
  await page.screenshot({ path: "diff-mobile.png" });
  await dialog.getByText(/这里显示本轮差异。续办时可能已修改或删除本轮内容/).waitFor();
  if (await dialog.getByText(/查看来源标识|续办尝试|执行尝试|起始提交|差异版本/).count()) throw new Error("续办差异显示内部标识");
  if (!(await dialog.innerText()).includes("续办工作树已合入 review/continued") ||
      await dialog.evaluate(el => el.scrollWidth > el.clientWidth)) throw new Error("窄屏续办去向不完整");
  await page.screenshot({ path: "dialog-mobile.png" });
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "detached" });
  return "cumulative-changes-e2e passed";
}
