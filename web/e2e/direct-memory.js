async page => {
  page.setDefaultTimeout(15000);
  const button = (name, root = page) => root.getByRole("button", { name, exact: true });
  const field = page.getByRole("textbox", { name: "消息", exact: true });
  const command = async text => {
    await field.fill(text);
    await field.press("Enter");
  };
  const visible = async text => page.getByText(text, { exact: true }).first().waitFor();
  const write = page.getByRole("region", { name: "私聊记忆" });
  const sources = page.getByRole("region", { name: "本轮记忆来源" });
  const proof = async (label, target, width) => {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await target.scrollIntoViewIfNeeded();
    if (!await target.evaluate(node => {
      const rect = node.getBoundingClientRect();
      return rect.width > 0 && rect.left >= 0 && rect.right <= innerWidth && document.documentElement.scrollWidth <= innerWidth &&
        node.contains(document.elementFromPoint(rect.x + rect.width / 2, rect.y + rect.height / 2));
    })) throw Error(label + " 遮挡或横向溢出");
    await page.screenshot({ path: label + "-" + width + ".png", animations: "disabled" });
  };
  await page.setViewportSize({ width: 1440, height: 900 });
  await button("Bot", page.getByRole("group", { name: "会话导航" })).click();
  await button("日程小助理", page.locator("#project-list")).click();
  await command("请记住并保密：周报周五归档");
  await write.getByText(/仅私聊可用/).waitFor();
  const save = button("保存记忆", write);
  await proof("remember", save, 1440);
  await save.click();
  await visible("已记住");
  if (await field.inputValue()) throw Error("保存后没有清理指令草稿");
  await command("请整理时间表");
  await visible("已整理好时间表。");
  await page.reload();
  await command("你这次调用了哪些记忆？");
  await sources.getByText("MEMORY.md · 周报周五归档", { exact: true }).waitFor();
  await proof("sources", button("关闭", sources), 390);
  await button("关闭", sources).click();
  await command("把记忆里的周报周五归档改成月报月底归档");
  await write.getByText("改为 月报月底归档", { exact: true }).waitFor();
  await proof("edit", save, 390);
  await save.click();
  await visible("已修改记忆");
  await command("再核对时间表");
  await visible("已调整时间表。");
  await command("请忘掉月报月底归档");
  await proof("forget", button("确认忘掉", write), 390);
  await button("确认忘掉", write).click();
  await visible("已从当前记忆中移除");
  await command("你这次调用了哪些记忆？");
  await sources.getByText(/1 条参考已变更/).waitFor();
  if ((await sources.innerText()).includes("归档")) throw Error("回查显示了已遗忘的内容");
  await command("再次核对");
  await visible("已重新核对。");
  return "direct-memory-e2e passed";
}
