async page => {
  const button = (name, root = page) => root.getByRole("button", { name, exact: true });
  const check = name => page.getByRole("checkbox", { name, exact: true });
  const screenshot = async (name, width) => {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    if (await page.evaluate(() => document.documentElement.scrollWidth > innerWidth ||
      [...document.querySelectorAll(".task-repository-field, .dependency-options")].some(el => el.scrollWidth > el.clientWidth + 1))) {
      throw Error("仓库选择横向溢出 " + width);
    }
    await page.screenshot({ path: name + "-" + width + ".png" });
  };
  const writes = [];
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  page.on("request", request => {
    if (request.method() === "POST" && request.url().endsWith("/subareas")) writes.push(request.postDataJSON());
  });
  try {
    await page.setViewportSize({ width: 1440, height: 900 });
    await button("测试").click();
    await button("群").click();
    await page.setViewportSize({ width: 390, height: 844 });
    const dialog = page.getByRole("dialog", { name: "子区", exact: true });
    await button("子区").click();
    await button("创建", dialog).click();
    await dialog.getByLabel("子区名称", { exact: true }).fill("仅改网页");
    await dialog.getByRole("combobox", { name: "负责人" }).selectOption({ label: "小林" });
    await dialog.getByText("工作仓库", { exact: true }).click();
    await check("网页仓").check();
    await button("关闭子区", dialog).click();
    await button("子区").click();
    await button("创建", dialog).click();
    await check("网页仓").waitFor();
    if (!await check("网页仓").isChecked() || await check("接口仓").isChecked()) throw Error("子区选仓草稿变化");
    await screenshot("subarea", 390);
    await button("创建并开始", dialog).click();
    const timeline = page.getByRole("region", { name: "消息时间线" });
    await timeline.getByText(/已在 1 个仓库改写同名文件|执行失败/).first().waitFor({ timeout: 60000 });
    if (!await timeline.getByText(/已在 1 个仓库改写同名文件/).isVisible()) throw Error("单仓执行失败");
    await button("返回主频道").click();
    await page.setViewportSize({ width: 1440, height: 900 });
    await button("频道侧栏").click();
    await button("新建任务").click();
    await page.getByLabel("任务目标", { exact: true }).fill("同步接口和网页");
    await page.getByText("说明、类型和负责人", { exact: true }).click();
    await page.getByRole("combobox", { name: "任务类型", exact: true }).selectOption("coding");
    await page.getByRole("combobox", { name: "负责成员", exact: true }).selectOption({ label: "小林" });
    await page.getByText("工作仓库", { exact: true }).click();
    await check("接口仓").check();
    await check("网页仓").check();
    await button("返回任务列表").click();
    await button("新建任务").click();
    await check("网页仓").waitFor();
    if (!await check("接口仓").isChecked() || !await check("网页仓").isChecked()) throw Error("任务选仓草稿变化");
    await screenshot("task", 1440);
    await screenshot("task", 390);
    await page.setViewportSize({ width: 1440, height: 900 });
    await button("创建并开始").click();
    const details = page.getByRole("region", { name: "任务详情" });
    await details.getByText("已完成", { exact: true }).first().waitFor({ timeout: 60000 });
    if (writes.length !== 2 || writes[0].repository_ids?.length !== 1 || writes[1].repository_ids?.length !== 2 ||
      writes[0].repository_ids[0] !== writes[1].repository_ids[1] || writes[1].kind !== "coding" || errors.length) {
      throw Error("创建时仓库顺序或执行结果错误 " + errors.join("、"));
    }
    return "task-repositories-e2e passed";
  } catch (error) {
    await page.screenshot({ path: "create-failure.png" });
    throw Error(String(error) + "\n" + await page.locator("body").innerText());
  }
}
