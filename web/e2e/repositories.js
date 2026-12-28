async page => {
  const button = name => page.getByRole("button", { name, exact: true });
  const input = name => page.getByRole("textbox", { name, exact: true });
  const capture = async path => {
    if (await page.locator("dialog:modal").count() !== 1) throw Error("同一时间应只有一个弹窗");
    if (await page.evaluate(() => [document.documentElement, ...document.querySelectorAll("dialog:modal, dialog:modal .ui-dialog-body")]
      .some(el => el.scrollWidth > el.clientWidth + 1))) throw Error("页面或弹窗出现横向溢出");
    await page.screenshot({ path });
  };
  await page.setViewportSize({ width: 1440, height: 900 });
  await button("项目").click();
  await button("管理项目 测试").click();
  const root = await input("简介（可选）").inputValue();
  await input("简介（可选）").fill("待保存的项目简介");
  await button("管理仓库").click();
  await page.getByText("尚未添加仓库", { exact: true }).waitFor();
  await button("添加仓库").click();
  const transparent = await input("仓库名称").evaluate(node => {
    const drawer = node.closest("dialog");
    return Number(getComputedStyle(drawer).opacity) < 1 ||
      drawer.getAnimations().some(animation => !animation.effect.pseudoElement && animation.transitionProperty === "opacity");
  });
  if (transparent) throw Error("仓库抽屉滑入时应遮挡后方内容");
  await input("仓库名称").fill("用户端");
  await button("浏览本机目录").click();
  await page.getByRole("navigation", { name: "目录层级" }).waitFor();
  await input("绝对路径").fill(root);
  await button("前往").click();
  await page.getByText(root, { exact: true }).waitFor({ state: "attached" });
  await button("选择当前目录").click();
  if (await input("仓库名称").inputValue() !== "用户端") throw Error("选择目录丢失仓库名称");
  await button("确认添加").click();
  await page.getByText(/touch NOT_EXECUTED/).waitFor();
  if (await button("信任此脚本").isEnabled()) throw Error("未确认即可信任");
  await capture("desktop-preview.png");
  await page.getByRole("checkbox").check();
  await button("信任此脚本").click();
  await page.getByText("已信任当前内容", { exact: true }).waitFor();
  await page.setViewportSize({ width: 390, height: 844 });
  await capture("narrow-trusted.png");
  await button("撤销信任").click();
  await button("信任此脚本").waitFor();
  if (await button("信任此脚本").isEnabled()) throw Error("撤销后仍保留旧确认");
  await input("仓库名称").fill("新版用户端");
  await button("保存仓库设置").click();
  const [overlap] = await Promise.all([
    page.evaluate(() => new Promise(resolve => {
      const drawer = document.querySelector("dialog:modal");
      drawer.addEventListener("close", () => {
        const mask = getComputedStyle(drawer, "::backdrop");
        resolve(!!document.querySelector("dialog:modal") && Number(mask.opacity) > 0);
      }, { once: true });
    })),
    button("返回仓库列表").click(),
  ]);
  if (overlap) throw Error("恢复仓库列表后，编辑抽屉仍有一层可见遮罩");
  await button("管理仓库 新版用户端").waitFor();
  await capture("narrow-list.png");
  await button("管理仓库 新版用户端").click();
  await button("移除仓库").click();
  await capture("narrow-remove.png");
  await button("确认移除").click();
  await page.getByText("尚未添加仓库", { exact: true }).waitFor();
  await button("返回项目设置").click();
  if (await input("简介（可选）").inputValue() !== "待保存的项目简介" ||
      !await button("管理仓库").evaluate(el => el === document.activeElement)) throw Error("未恢复项目草稿或焦点");
  return "repositories-e2e passed";
}
