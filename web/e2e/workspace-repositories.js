async page => {
  const button = (name, root = page) => root.getByRole("button", { name, exact: true });
  const panel = page.getByRole("region", { name: "实时变更列表" });
  const rows = panel.getByRole("button", { name: /shared\.txt/ });
  const dialog = page.getByRole("dialog", { name: /查看文件/ });
  const timeline = page.getByRole("region", { name: "消息时间线" });
  let rootReads = 0;
  page.on("request", request => {
    if (new URL(request.url()).pathname.endsWith("/workspace-changes/file")) rootReads++;
  });
  const checkWidth = async region => {
    if (await region.evaluate(el => el.scrollWidth > el.clientWidth || document.documentElement.scrollWidth > window.innerWidth)) {
      throw Error("页面横向溢出");
    }
  };
  const check = async (width, mode, index, fallback = false) => {
    const tag = width + "-" + mode;
    const row = rows.nth(index);
    const name = index === 1 ? "网页仓" : "接口仓";
    const expected = "task-" + index;
    const wrong = "task-" + (1 - index);
    await panel.getByText(expected, { exact: true }).waitFor();
    if (await rows.count() !== 2 || !(await row.innerText()).includes(name) ||
        await row.getAttribute("aria-expanded") !== "true" || await rows.nth(1 - index).getAttribute("aria-expanded") !== "false") {
      throw Error(tag + " 未选中 " + name + " shared.txt");
    }
    await checkWidth(panel);
    await page.screenshot({ animations: "disabled", path: tag + "-preview.png" });
    const read = page.waitForResponse(response => {
      const url = new URL(response.url());
      return url.pathname.includes("/changes/") && url.searchParams.has("key") && url.searchParams.get("content") === "1";
    });
    const open = button("打开文件", panel);
    await open.click();
    const response = await read;
    const { file } = await response.json();
    const url = new URL(response.url());
    if (file.repository_name !== name || file.key !== url.searchParams.get("key") || !file.tree_id ||
        !file.repository_id || !url.pathname.endsWith("/changes/" + file.run_id + "/file")) {
      throw Error(tag + " 请求与所选文件不符");
    }
    await dialog.getByText(expected, { exact: true }).waitFor();
    const content = await dialog.innerText();
    if (!content.includes(name) || content.includes("root-only") || content.includes(wrong) || content.includes("changed-after-seal")) {
      throw Error(tag + " 文件内容串仓 " + content);
    }
    await checkWidth(dialog);
    if (fallback) {
      if (await button("文件内容", dialog).count() || !content.includes("仅显示已保存的差异")) {
        throw Error(tag + " 工作副本变化后仍展示文件内容");
      }
    } else {
      if (content.includes("base") || await button("文件内容", dialog).getAttribute("aria-pressed") !== "true") {
        throw Error(tag + " 未显示已校验的文件内容");
      }
      await page.screenshot({ animations: "disabled", path: tag + "-content.png" });
      await button("完整差异", dialog).click();
    }
    await dialog.getByText("base", { exact: true }).waitFor();
    const diff = await dialog.innerText();
    if (!diff.includes(expected) || diff.includes(wrong) || diff.includes("root-only") || diff.includes("changed-after-seal")) {
      throw Error(tag + " 完整差异串仓 " + diff);
    }
    await checkWidth(dialog);
    await page.screenshot({ animations: "disabled", path: tag + "-diff.png" });
    await button("关闭文件", dialog).click();
    await dialog.waitFor({ state: "detached" });
    if (!await open.evaluate(node => node === document.activeElement)) throw Error(tag + " 关闭文件后焦点未返回打开按钮");
    return file.run_id;
  };
  await page.setViewportSize({ width: 1440, height: 900 });
  await button("测试").click();
  await button("群").click();
  await button("频道侧栏").click();
  await button("项目变更").click();
  await rows.nth(1).click();
  const current = await check(1440, "current", 1);
  await page.setViewportSize({ width: 390, height: 844 });
  await check(390, "current", 1);
  await button("返回聊天").click();
  await timeline.getByRole("button", { name: /同步接口和网页/ }).click();
  const changes = page.getByRole("region", { name: "变更文件，共 4 个" });
  await changes.getByRole("button", { name: /变更文件/ }).click();
  await changes.getByRole("button", { name: /shared\.txt/ }).nth(1).click();
  await button("返回当前变更").waitFor();
  const previous = await check(390, "history", 1);
  if (previous === current) throw Error("历史选择打开了当前轮次");
  await rows.nth(0).click();
  await check(390, "fallback", 0, true);
  await page.setViewportSize({ width: 1440, height: 900 });
  await check(1440, "fallback", 0, true);
  await rows.nth(1).click();
  await check(1440, "history", 1);
  await button("返回当前变更").click();
  await button("返回当前变更").waitFor({ state: "hidden" });
  if (rootReads !== 0) throw Error("打开工作树文件时读取了项目根目录");
  return "workspace-repositories-e2e passed 1440/390 current, history, changed worktree, zero project root reads";
}
