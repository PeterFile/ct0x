async page => {
  const dialog = page.getByRole("dialog", { name: "GitHub 发布" });
  const button = (name, root = dialog) => root.getByRole("button", { name, exact: true });
  const text = value => dialog.getByText(value, { exact: true });
  const fixture = action => new URL("/__fixture/" + action, page.url()).href;
  const advance = async action => {
    const response = await page.request.post(fixture(action));
    if (response.status() !== 204) throw Error("无法更新受控 GitHub " + action);
  };
  const writes = async expected => {
    const response = await page.request.get(fixture("writes"));
    const actual = (await response.text()).trim().replace(/\s+/g, " ");
    if (!response.ok() || actual !== expected) throw Error("实际写入与预期不符 " + actual);
  };
  const screen = async (width, name) => {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await dialog.waitFor();
    if (await dialog.evaluate(el => {
      const bounds = el.getBoundingClientRect();
      return document.documentElement.scrollWidth > innerWidth || bounds.right > innerWidth || bounds.left < 0 ||
        [el, ...el.querySelectorAll(".ui-dialog-body, .ui-dialog-footer, dd")].some(item => item.scrollWidth > item.clientWidth + 1);
    })) throw Error("发布页横向溢出 " + width);
    await page.screenshot({ path: name + "-" + width + ".png" });
  };
  const focus = async locator => {
    if (!await locator.evaluate(el => el === document.activeElement)) throw Error("未恢复焦点 " + await locator.innerText());
  };
  const open = button("GitHub 发布", page);
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  try {
    await page.setViewportSize({ width: 1440, height: 900 });
    await button("测试", page).click();
    await button("群", page).click();
    await button("频道侧栏", page).click();
    const tasks = page.getByRole("region", { name: "任务列表" });
    await button("修改 task-manager 的任务导出顺序 已完成", tasks).click();
    await button("更多任务操作", page.getByRole("region", { name: "任务详情" })).click();
    await page.getByRole("menuitem", { name: "工作树" }).click();
    await open.press("Enter");
    await text("fixture/example").waitFor();
    await button("推送分支").press("Enter");
    await button("确认推送分支").waitFor();
    await focus(button("取消"));
    const head = await dialog.locator("code").filter({ hasText: /^[0-9a-f]{40}$/ }).innerText();
    await screen(1440, "push");
    await page.keyboard.press("Escape");
    await focus(button("推送分支"));
    await button("关闭 GitHub 发布").click();
    await focus(open);
    await writes("");
    await open.click();
    await button("推送分支").click();
    await button("确认推送分支").click();
    await button("创建 PR").waitFor();
    await text(head).waitFor();
    await writes("push");
    await button("创建 PR").click();
    await text("PR 标题").waitFor();
    await screen(1200, "create");
    await button("取消").click();
    await focus(button("创建 PR"));
    await writes("push");
    await button("创建 PR").click();
    await button("确认创建 PR").click();
    await text("创建 PR · 结果待核对").waitFor();
    if (await button("创建 PR").count()) throw Error("未核对时可重复创建 PR");
    await writes("push create");
    await screen(900, "uncertain");
    await advance("reconnect");
    await button("刷新 GitHub 状态").click();
    const pr = dialog.getByRole("link", { name: "#42" });
    if (await pr.getAttribute("href") !== "https://github.com/fixture/example/pull/42") throw Error("PR 链接错误");
    await text("已批准 · 未解决讨论 1 项").waitFor();
    await text("进行中").waitFor();
    if (await button("合并 PR").count()) throw Error("检查未完成时可合并");
    await screen(390, "review");
    for (const count of [2, 0]) {
      await button("导回未解决评论").click();
      await dialog.getByText("已导回 " + count + " 条新评论。").waitFor();
    }
    await writes("push create");
    await advance("approve");
    await button("刷新 GitHub 状态").click();
    await button("合并 PR").click();
    await text("创建合并提交").waitFor();
    await text("已批准 · 未解决讨论 0 项").waitFor();
    await text(head).waitFor();
    await screen(390, "merge");
    await button("取消").click();
    await focus(button("合并 PR"));
    await writes("push create");
    await button("合并 PR").click();
    await button("确认合并 PR").click();
    await dialog.getByText("#42 · 已合并").waitFor();
    await writes("push create merge");
    await screen(1440, "merged");
    await page.keyboard.press("Escape");
    await focus(open);
    await open.click();
    await dialog.getByText("#42 · 已合并").waitFor();
    if (await button("合并 PR").count() || errors.length) throw Error("合并后的发布状态错误 " + errors.join("\n"));
    return "publication-e2e passed";
  } catch (error) {
    await page.screenshot({ path: "publication-error.png" });
    throw Error(String(error) + "\n" + await page.locator("body").innerText());
  }
}
