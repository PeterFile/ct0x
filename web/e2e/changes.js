async page => {
  const patches = [];
  page.on("request", request => {
    const url = new URL(request.url());
    if (url.pathname.includes("/changes/") && url.pathname.endsWith("/file")) patches.push(url.searchParams.get("key"));
  });
  await page.setViewportSize({ width: 1440, height: 900 });
  const button = name => page.getByRole("button", { name, exact: true });
  await button("测试").click();
  await button("群").click();
  const timeline = page.getByRole("region", { name: "消息时间线" });
  const summary = timeline.getByRole("button", { name: /5 个文件有变更/ });
  await summary.waitFor();
  if (patches.length || await summary.count() !== 1 || !(await summary.innerText()).includes("+3") ||
      !(await summary.innerText()).includes("−2")) throw new Error("回复变更摘要或按需读取不符");
  const answer = timeline.getByRole("article").filter({ hasText: "5 个文件有变更" });
  if (!(await answer.innerText()).includes("结束")) throw new Error("变更未关联到本次回复");
  await page.screenshot({ path: "changes-reply.png" });
  await summary.press("Enter");
  const dialog = page.getByRole("dialog", { name: "本次变更" });
  const files = dialog.getByRole("navigation", { name: "变更文件" });
  const diff = dialog.getByRole("region", { name: "文件差异" });
  await diff.getByText("new", { exact: true }).waitFor();
  await files.getByRole("button", { name: /note.txt/ }).click();
  await diff.getByText("second", { exact: true }).waitFor();
  const text = await diff.innerText();
  if (!text.includes("before") || !text.includes("after") || !text.includes("原目录已有改动") ||
      text.includes("private user") || text.includes("unverified later")) throw new Error("与本轮 Git 补丁不符");
  if (!(await dialog.innerText()).includes("编码") || !(await dialog.innerText()).includes("工作树未合入")) {
    throw new Error("显示的成员或合入状态不符");
  }
  await page.screenshot({ path: "changes-desktop.png" });
  await page.setViewportSize({ width: 390, height: 844 });
  const visible = await files.getByRole("button", { name: /note.txt/ }).evaluate(button => {
    const rect = button.getBoundingClientRect();
    const list = button.closest("nav").getBoundingClientRect();
    return rect.top >= list.top && rect.bottom <= list.bottom;
  });
  if (!visible) throw new Error("窄屏未显示选中文件");
  await page.screenshot({ path: "changes-mobile.png" });
  if (await dialog.evaluate(el => el.scrollWidth > el.clientWidth)) throw new Error("窄屏对话框横向溢出");
  await files.getByRole("button", { name: /old.txt.*新名字.txt.*重命名/ }).click();
  await diff.getByText("新名字.txt", { exact: true }).waitFor();
  await files.getByRole("button", { name: /drop.txt.*删除/ }).click();
  await diff.getByText("removed", { exact: true }).waitFor();
  await files.getByRole("button", { name: /bin.dat/ }).click();
  await diff.getByText(/二进制文件/).waitFor();
  if (patches.length !== 4) throw new Error("二进制不得额外加载补丁");
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "detached" });
  await page.reload();
  await summary.click();
  await dialog.getByRole("button", { name: "定位来源消息" }).click();
  await timeline.locator('[data-located="true"]').waitFor();
  return "changes-e2e passed";
}
