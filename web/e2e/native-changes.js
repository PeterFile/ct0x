async page => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const button = name => page.getByRole("button", { name, exact: true });
  await button("项目").click();
  await button("群").click();
  const timeline = page.getByRole("region", { name: "消息时间线" });
  const answer = timeline.getByRole("article").filter({ hasText: "已更新" });
  const changed = answer.getByRole("region", { name: "变更文件，共 5 个", exact: true });
  await changed.getByRole("button", { name: /^变更文件 5 / }).click();
  const summary = answer.getByRole("button", { name: /5 个文件有变更.*原目录 运行期间观察到，归属不确定/ });
  await summary.waitFor();
  if (await timeline.getByRole("button", { name: /个文件有变更/ }).count() !== 1 ||
      (await summary.innerText()).includes("合入")) throw new Error("原目录变更摘要误标工作树或回复");
  await page.screenshot({ path: "native-reply.png" });
  await summary.click();
  const dialog = page.getByRole("dialog", { name: "本次变更" });
  await dialog.getByText(/可能包含同时进行的其他改动/).waitFor();
  await dialog.getByRole("button", { name: /note.txt.*归属不确定/ }).click();
  const diff = dialog.getByRole("region", { name: "文件差异" });
  await diff.getByText("改写", { exact: true }).waitFor();
  const text = await dialog.innerText();
  if (!text.includes("执行成员") || !text.includes("旧行") || !text.includes("补充") ||
      /合入|工作树|执行后另行修改|unrelated-private-content/.test(text)) throw new Error("观察归因或原目录差异不符");
  await page.screenshot({ path: "native-desktop.png" });
  await page.setViewportSize({ width: 390, height: 844 });
  if (await dialog.evaluate(node => node.scrollWidth > node.clientWidth)) throw new Error("原目录差异在窄屏溢出");
  await page.screenshot({ path: "native-mobile.png" });
  return "native-changes-e2e passed";
}
