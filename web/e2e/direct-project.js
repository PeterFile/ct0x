async page => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const button = name => page.getByRole("button", { name, exact: true });
  await button("测试").click();
  await button("群").click();
  const input = page.getByRole("textbox", { name: "消息", exact: true });
  const timeline = page.getByRole("region", { name: "消息时间线" });
  async function turn(prompt, reply) {
    await input.fill(prompt);
    await input.press("Enter");
    await timeline.getByText(reply, { exact: true }).waitFor();
  }
  await turn("把标题改成新标题，保留原有草稿", "标题已更新");
  const changes = timeline.getByRole("region", { name: "变更文件，共 1 个", exact: true });
  await changes.getByRole("button", { name: "变更文件 1 +1 −1", exact: true }).click();
  await changes.getByRole("button", { name: "copy.txt +1 −1", exact: true }).click();
  const preview = page.getByRole("region", { name: "copy.txt 最近变更片段", exact: true });
  await preview.getByText("新标题", { exact: true }).waitFor();
  if ((await preview.innerText()).includes("私人笔记")) throw new Error("预览显示了无关草稿");
  await turn("把刚才这次修改单独开树提交", "已单独提交标题");
  await turn("把旧说明改成新说明，另开树提交", "说明行和用户草稿冲突，未提交");
  if (await timeline.getByRole("button", { name: /变更文件/ }).count() !== 1) {
    throw new Error("独立提交或冲突生成了空变更");
  }
  await page.screenshot({ path: "project-selective-commit.png" });
  await button("工作区设置").click();
  await button("Agent 运行日志").click();
  const runs = page.getByRole("region", { name: "运行列表" });
  await runs.getByRole("button", { name: /^已完成.*3 轮/ }).click();
  if (await runs.getByRole("button").count() !== 1) throw Error("同一原生会话应只占一行");
  const detail = page.getByRole("region", { name: "运行详情" });
  await detail.getByText("工作位置", { exact: true }).waitFor();
  await detail.getByText(/切换轮次/).click();
  const rounds = detail.getByRole("list", { name: "会话轮次" });
  await rounds.getByRole("button").nth(2).waitFor();
  await page.screenshot({ path: "session-rounds.png" });
  await rounds.getByRole("button", { name: /把标题改成新标题，保留原有草稿/ }).click();
  await detail.getByRole("list", { name: "运行时间线" }).getByText("把标题改成新标题，保留原有草稿", { exact: true }).waitFor();
  await detail.getByText("工作位置", { exact: true }).waitFor();
  await detail.getByText("项目原目录", { exact: true }).waitFor();
  await page.screenshot({ path: "project-run-directory.png" });
  const summary = detail.getByRole("button", { name: /1 个文件有变更.*原目录 运行期间观察到/ });
  await summary.click();
  const dialog = page.getByRole("dialog", { name: "本次变更" });
  await dialog.getByText(/运行前原目录已有改动/).waitFor();
  await dialog.getByText(/可能包含同时进行的其他改动/).waitFor();
  await dialog.getByText("新标题", { exact: true }).waitFor();
  if ((await dialog.innerText()).includes("私人笔记")) throw new Error("显示了无关草稿");
  await page.screenshot({ path: "project-observed.png" });
  await button("关闭变更").click();
  await dialog.waitFor({ state: "detached" });
  if (!await summary.evaluate(node => node === document.activeElement)) throw Error("关闭变更未回焦本轮记录");
  return "direct-project-e2e passed";
}
