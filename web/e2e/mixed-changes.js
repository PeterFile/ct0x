async page => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const button = name => page.getByRole("button", { name, exact: true });
  await button("测试").click();
  await button("群").click();
  const timeline = page.getByRole("region", { name: "消息时间线" });
  const answer = timeline.getByRole("article").filter({ hasText: "已更新" });
  const summary = answer.getByRole("button", { name: /5 个文件有变更/ });
  const text = (await summary.innerText()).replace(/\s/g, "");
  if (!text.includes("成员写入1个+2−1") || !text.includes("仅观察到4个+1−1") || text.includes("合入")) {
    throw new Error("混合来源的回复未按文件区分统计");
  }
  await page.screenshot({ path: "mixed-reply.png" });
  await summary.click();
  const dialog = page.getByRole("dialog", { name: "本次变更" });
  const files = dialog.getByRole("navigation", { name: "变更文件" });
  const diff = dialog.getByRole("region", { name: "文件差异" });
  await files.getByRole("button", { name: /note.txt.*成员写入/ }).click();
  await diff.getByText("补充", { exact: true }).waitFor();
  if (!(await diff.innerText()).includes("仅统计成员") || /其他进程写入|其他改动|执行后另行修改/.test(await diff.innerText())) {
    throw new Error("确认的写入混入其他改动");
  }
  await page.screenshot({ path: "mixed-desktop.png" });
  await page.setViewportSize({ width: 390, height: 844 });
  await files.getByRole("button", { name: /added.txt.*仅观察到/ }).click();
  await diff.getByText("新建", { exact: true }).waitFor();
  await diff.getByText(/可能包含同时进行的其他改动/).waitFor();
  if ((await diff.innerText()).includes("仅统计成员") || await dialog.evaluate(el => el.scrollWidth > el.clientWidth)) {
    throw new Error("切换文件后误标成员或窄屏溢出");
  }
  await page.screenshot({ path: "mixed-mobile.png" });
  await button("关闭变更").click();
  await page.getByLabel("更多", { exact: true }).click();
  await button("项目变更").click();
  const history = page.getByRole("region", { name: "项目变更记录" });
  const entry = history.getByRole("button", { name: /5 个文件有变更/ });
  if ((await entry.innerText()).replace(/\s/g, "") !== text || await history.evaluate(el => el.scrollWidth > el.clientWidth)) {
    throw new Error("项目历史的来源分组与原消息不一致或窄屏溢出");
  }
  await page.screenshot({ path: "mixed-history.png" });
  await entry.press("Enter");
  await files.getByRole("button", { name: /note.txt.*成员写入/ }).waitFor();
  await files.getByRole("button", { name: /added.txt.*仅观察到/ }).waitFor();
  return "mixed-changes-e2e passed";
}
