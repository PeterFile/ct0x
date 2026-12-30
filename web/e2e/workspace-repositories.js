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
  const widths = {};
  const checkWidth = async (region, tag) => {
    const bounds = await region.evaluate(el => {
      const root = document.documentElement;
      const rect = node => {
        const { left, right } = node.getBoundingClientRect();
        return { left, right, scrollWidth: node.scrollWidth, clientWidth: node.clientWidth };
      };
      const parent = el.getBoundingClientRect();
      const over = [...el.querySelectorAll("*")].filter(node => {
        const box = node.getBoundingClientRect();
        return box.width > 0 && box.height > 0 && (box.left < parent.left - 0.5 || box.right > parent.right + 0.5);
      });
      return {
        viewport: window.innerWidth, page: [root.scrollWidth, root.clientWidth],
        target: rect(el), overflow: over.slice(0, 8).map(node => ({ name: node.className || node.tagName, ...rect(node) })),
      };
    });
    widths[tag] = bounds;
    if (bounds.target.scrollWidth > bounds.target.clientWidth || bounds.page[0] > bounds.viewport || bounds.overflow.length) {
      await page.screenshot({ animations: "disabled", path: tag + "-overflow.png" });
      throw Error(tag + " 页面横向溢出 " + JSON.stringify(bounds));
    }
  };
  const check = async (width, mode, index, fallback = false) => {
    const tag = width + "-" + mode;
    const row = rows.nth(index);
    const name = index === 1 ? "网页仓" : "接口仓";
    const expected = "task-" + index;
    const wrong = "task-" + (1 - index);
    await panel.getByText(expected, { exact: true }).waitFor();
    if (mode === "history" && width === 390 && !await row.evaluate(node => node === document.activeElement)) {
      throw Error("从本次变更打开项目变更后，焦点未移到网页仓文件");
    }
    if (await rows.count() !== 2 || !(await row.innerText()).includes(name) ||
        await row.getAttribute("aria-expanded") !== "true" || await rows.nth(1 - index).getAttribute("aria-expanded") !== "false") {
      throw Error(tag + " 未选中 " + name + " shared.txt");
    }
    await page.screenshot({ animations: "disabled", path: tag + "-preview.png" });
    await checkWidth(panel, tag + "-preview");
    if (!await row.getByText(name, { exact: true }).evaluate(node => node.scrollWidth <= node.clientWidth)) {
      throw Error(tag + " 仓库名显示不全");
    }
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
    await checkWidth(dialog, tag + "-content");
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
    await checkWidth(dialog, tag + "-diff");
    const colors = await dialog.evaluate(el => [...el.querySelectorAll(".diff-code")].map(node => {
      const style = getComputedStyle(node);
      return [style.color, style.backgroundColor];
    }));
    if (colors.length !== 2 || colors[0][1] === colors[1][1]) throw Error(tag + " 未区分新增行和删除行");
    widths[tag + "-diff"].colors = colors;
    await page.screenshot({ animations: "disabled", path: tag + "-diff.png" });
    await button("关闭文件", dialog).click();
    await dialog.waitFor({ state: "detached" });
    if (!await open.evaluate(node => node === document.activeElement)) throw Error(tag + " 关闭文件后焦点未返回打开按钮");
    return file.run_id;
  };
  await page.setViewportSize({ width: 1440, height: 900 });
  await button("项目").click();
  await button("群").click();
  await button("频道侧栏").click();
  await button("更多频道操作").click();
  await page.getByRole("menuitem", { name: "项目变更", exact: true }).click();
  await rows.nth(1).click();
  const current = await check(1440, "current", 1);
  await page.setViewportSize({ width: 390, height: 844 });
  await check(390, "current", 1);
  await button("返回聊天").click();
  await timeline.getByRole("button", { name: /同步接口和网页/ }).click();
  const changes = page.getByRole("region", { name: "变更文件，共 4 个" });
  await changes.getByRole("button", { name: /变更文件/ }).click();
  await changes.getByRole("button", { name: /网页仓.*shared\.txt/ }).click();
  const review = page.getByRole("dialog", { name: "本次变更", exact: true });
  const diff = review.getByRole("region", { name: "文件差异" });
  await diff.getByText("task-1", { exact: true }).waitFor();
  await review.getByRole("button", { name: /接口仓.*shared\.txt/ }).click();
  await diff.getByText("task-0", { exact: true }).waitFor();
  const web = review.getByRole("button", { name: /网页仓.*shared\.txt/ });
  await web.click();
  await diff.getByText("task-1", { exact: true }).waitFor();
  if (await web.getAttribute("aria-pressed") !== "true" || !(await diff.innerText()).includes("工作树未合入")) {
    throw Error("逐仓审阅未保留网页仓选中状态或合入信息");
  }
  await review.getByText("查看来源标识", { exact: true }).click();
  await review.getByText("起始提交", { exact: true }).waitFor();
  await review.getByText("查看来源标识", { exact: true }).click();
  await page.screenshot({ animations: "disabled", path: "390-review.png" });
  await button("打开项目变更", review).press("Enter");
  await review.waitFor({ state: "detached" });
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
  return "workspace-repositories-e2e passed 1440/390 current, history, changed worktree, zero project root reads " + JSON.stringify(widths);
}
