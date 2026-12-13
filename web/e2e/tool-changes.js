async page => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const button = name => page.getByRole("button", { name, exact: true });
  await button("测试").click();
  await button("群").click();
  const timeline = page.getByRole("region", { name: "消息时间线" });
  const answer = timeline.getByRole("article").filter({ hasText: "已提交" });
  const summary = answer.getByRole("button", { name: /1 个文件有变更.*成员写入/ });
  if (!(await summary.innerText()).replace(/\s/g, "").includes("+2−0")) throw new Error("摘要多算了用户写入");
  await page.screenshot({ path: "tool-reply.png" });
  const file = page.waitForResponse(r => /\/changes\/[^/]+\/file$/.test(new URL(r.url()).pathname) && r.ok());
  await summary.click();
  const dialog = page.getByRole("dialog", { name: "本次变更" });
  const diff = dialog.getByRole("region", { name: "文件差异" });
  await diff.getByText("成员再添加", { exact: true }).waitFor();
  const text = await diff.innerText();
  if (!text.includes("原目录已有改动") || !text.includes("两次写入之间另有改动") ||
      !text.includes("第 1 段写入") || !text.includes("第 2 段写入") ||
      (await diff.locator(".diff-code-insert").allTextContents()).join(",") !== "成员添加,成员再添加") {
    throw new Error("两次工具差异未按实际写入区分");
  }
  await page.screenshot({ path: "tool-desktop.png" });
  await page.setViewportSize({ width: 390, height: 844 });
  if (await dialog.evaluate(el => el.scrollWidth > el.clientWidth)) throw new Error("窄屏对话框横向溢出");
  await page.screenshot({ path: "tool-mobile.png" });
  await page.evaluate(async file => {
    const [project, suffix] = new URL(file).pathname.split("/changes/");
    const result = await fetch(project + "/changes?run_id=" + suffix.split("/")[0]);
    const [run] = (await result.json()).items;
    if (location.hostname !== "127.0.0.1" || run.member_name !== "修改草稿" || run.source !== "workspace") {
      throw new Error("仅可撤销本地测试成员的权限");
    }
    const path = project + "/channels/" + run.channel_id + "/workspace-grants";
    const { items } = await (await fetch(path)).json();
    const grant = items.find(item => item.member_id === run.member_id && item.status === "active");
    const response = await fetch(path + "/" + grant.id, { method: "DELETE", headers: { "Idempotency-Key": crypto.randomUUID() } });
    if (!response.ok) throw new Error("撤销测试权限失败");
  }, (await file).url());
  await dialog.waitFor({ state: "detached" });
  await summary.waitFor({ state: "detached" });
  await answer.waitFor();
  await page.screenshot({ path: "tool-revoked.png" });
  return "tool-changes-e2e passed";
}
