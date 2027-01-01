async (page, openMemberWork) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const button = name => page.getByRole("button", { name, exact: true });
  await button("项目").click();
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
  const { panel, records, result: detail } = await openMemberWork(page, "执行成员");
  const turns = records.filter(row => row.kind === "turn" && row.section === "history");
  if (new Set(turns.map(row => row.id)).size !== 3 || turns.length !== 3) throw Error("原有三次工作缺失或重复");
  const rounds = panel.getByRole("group", { name: "历史记录" });
  for (const row of turns) await rounds.getByText(row.title, { exact: true }).waitFor();
  await page.screenshot({ path: "session-rounds.png" });
  const selected = turns.find(row => row.title === "把标题改成新标题，保留原有草稿");
  if (!selected) throw Error("成员记录缺少首次修改");
  const loaded = page.waitForResponse(r => new URL(r.url()).pathname.endsWith("/me/agent-runs/" + selected.id) && r.ok());
  await rounds.getByRole("button", { name: /把标题改成新标题，保留原有草稿/ }).click();
  const run = await (await loaded).json();
  if (run.id !== selected.id || run.trigger?.content !== selected.title || !run.has_changes) throw Error("原目录变更与所选消息不符");
  await detail.getByText("标题已更新", { exact: true }).waitFor();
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
