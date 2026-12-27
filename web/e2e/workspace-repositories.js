async page => {
  const button = (name, root = page) => root.getByRole("button", { name, exact: true });
  const panel = page.getByRole("region", { name: "实时变更列表" });
  const rows = panel.getByRole("button", { name: /shared\.txt/ });
  const dialog = page.getByRole("dialog", { name: /查看文件/ });
  await page.setViewportSize({ width: 1440, height: 900 });
  await button("测试").click();
  await button("群").click();
  await button("频道侧栏").click();
  await button("项目变更").click();
  await rows.nth(1).click();
  await panel.getByText("task-1", { exact: true }).waitFor();
  await page.screenshot({ path: "second.png" });
  await button("打开文件", panel).click();
  await dialog.waitFor();
  await dialog.getByText(/root-only|task-1/).first().waitFor();
  const content = await dialog.innerText();
  await page.screenshot({ path: "content.png" });
  if (await button("完整差异", dialog).isVisible()) await button("完整差异", dialog).click();
  const diff = await dialog.innerText();
  await page.screenshot({ path: "diff.png" });
  if (content.includes("root-only") || !diff.includes("task-1") || diff.includes("task-0")) {
    throw Error("网页仓 shared.txt 预览为 task-1，打开文件 " + content + "，完整差异 " + diff);
  }
  return "workspace-repositories-e2e passed";
}
