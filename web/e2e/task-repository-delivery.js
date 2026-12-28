async page => {
  const button = (name, root = page) => root.getByRole("button", { name, exact: true });
  const trees = page.getByRole("dialog", { name: "任务工作树", exact: true });
  const review = page.getByRole("dialog", { name: "审阅工作树变更", exact: true });
  const api = trees.getByRole("article", { name: /第 1 轮.*接口仓/ });
  const web = trees.getByRole("article", { name: /第 1 轮.*网页仓/ });
  const deliveries = [];
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  page.on("request", request => {
    const path = new URL(request.url()).pathname;
    if (request.method() === "POST" && path.includes("/attempts/")) deliveries.push(path);
  });
  const screen = async (dialog, name, width) => {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await dialog.waitFor();
    if (await dialog.evaluate(el => {
      const box = el.getBoundingClientRect();
      return box.left < 0 || box.right > innerWidth || box.top < 0 || box.bottom > innerHeight ||
        document.documentElement.scrollWidth > innerWidth || el.scrollWidth > el.clientWidth + 1;
    })) throw Error("弹窗越界 " + name + " " + width);
    await page.screenshot({ path: name + "-" + width + ".png" });
  };
  const openTrees = async () => {
    await button("更多任务操作", page.getByRole("region", { name: "任务详情" })).click();
    const response = page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/attempts") && response.ok());
    await page.getByRole("menuitem", { name: "工作树" }).click();
    const { items } = await (await response).json();
    await api.waitFor();
    await web.waitFor();
    if (items.length !== 1 || items[0].repository_worktrees?.length !== 2 ||
      await button("GitHub 发布", trees).count() !== 2 || await trees.getByRole("article").count() !== 2) {
      throw Error("双仓执行记录与入口不符");
    }
    return items[0].repository_worktrees;
  };
  const openReview = async (row, tree, text) => {
    await button("查看本轮变更", row).click();
    await review.getByRole("navigation", { name: "变更文件" }).getByText("shared.txt", { exact: true }).click();
    await review.getByText(text, { exact: true }).first().waitFor();
    const compact = await button("补丁", review).isVisible();
    if (compact) await button("补丁", review).click();
    const patch = review.getByRole("link", { name: "导出 .patch" });
    const url = new URL(await patch.getAttribute("href"), page.url());
    if (!url.pathname.endsWith("/attempts/" + tree.id + "/worktree/patch") || !url.searchParams.get("revision")) {
      throw Error("补丁未绑定所选仓库");
    }
    const download = await page.request.get(url.href);
    if (!download.ok() || !(await download.text()).includes("+" + text)) throw Error("导出的补丁不属于本仓");
    if (compact) await page.keyboard.press("Escape");
  };
  try {
    await page.setViewportSize({ width: 1440, height: 900 });
    await button("项目").click();
    await button("群").click();
    await button("子区").click();
    await page.getByRole("dialog", { name: "子区", exact: true }).getByRole("button", { name: /同步接口和网页/ }).click();
    await page.getByRole("button", { name: /变更文件.*4/ }).click();
    await page.getByRole("button", { name: /网页仓.*shared.txt/ }).click();
    const files = page.getByRole("dialog", { name: "本次变更" });
    const diff = files.getByRole("region", { name: "文件差异" });
    await diff.getByText("task-1", { exact: true }).first().waitFor();
    await screen(files, "web-diff", 1440);
    await files.getByRole("button", { name: /接口仓.*shared.txt/ }).click();
    await diff.getByText("task-0", { exact: true }).first().waitFor();
    await screen(files, "api-diff", 390);
    await button("关闭变更", files).click();
    await page.setViewportSize({ width: 1440, height: 900 });
    await button("详情", page.getByRole("region", { name: "当前子区" })).click();
    const [first, second] = await openTrees();
    await screen(trees, "trees", 1440);
    await screen(trees, "trees", 390);
    await openReview(api, first, "task-0");
    await button("选择合回方式", review).click();
    const preview = page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/worktree/three-way"));
    await review.getByLabel("合入方式").selectOption("three_way");
    const plan = await preview;
    if (!new URL(plan.url()).pathname.endsWith("/attempts/" + first.id + "/worktree/three-way") ||
      (await plan.json()).state !== "conflict") throw Error("接口仓未按自己的版本识别冲突");
    await review.getByRole("region", { name: "冲突差异" }).getByText(/<<<<<<< /).first().waitFor();
    if (!await button("确认合回", review).isDisabled()) throw Error("冲突允许合回");
    await screen(review, "conflict", 390);
    await screen(review, "conflict", 1440);
    await button("关闭审阅", review).click();
    await openReview(web, second, "task-1");
    await button("选择合回方式", review).click();
    await review.getByLabel("提交作者").fill("小林");
    await review.getByLabel("作者邮箱").fill("browser@example.invalid");
    await review.getByLabel("提交说明").fill("仅合回网页仓");
    await screen(review, "confirm", 390);
    await button("确认合回", review).click();
    await review.getByText("已合回 main。", { exact: true }).waitFor();
    await button("关闭审阅", review).click();
    await button("安全释放工作树", web).click();
    await button("确认安全释放", web).click();
    await web.getByText("网页仓 · 已释放", { exact: true }).waitFor();
    await button("关闭任务工作树", trees).click();
    const [kept, released] = await openTrees();
    if (kept.id !== first.id || kept.worktree.state !== "active" || released.id !== second.id || released.worktree.state !== "released" ||
      deliveries.length !== 2 || !deliveries[0].endsWith("/attempts/" + second.id + "/apply-worktree") ||
      !deliveries[1].endsWith("/attempts/" + second.id + "/release-worktree")) throw Error("跨仓写入或释放回执不符");
    await screen(trees, "released", 390);
    await openReview(api, first, "task-0");
    await screen(review, "retained", 1440);
    if (errors.length) throw Error(errors.join("、"));
    return "task-repository-delivery-e2e passed";
  } catch (error) {
    await page.screenshot({ path: "delivery-failure.png" });
    throw Error(String(error) + "\n" + await page.locator("body").innerText());
  }
}
