async page => {
  const button = name => page.getByRole("button", { name, exact: true });
  const input = name => page.getByRole("textbox", { name, exact: true });
  const tab = name => page.getByRole("tab", { name, exact: true });
  const checkDialog = async () => {
    if (!await settings.evaluate(node => node.matches("dialog:modal") && !node.querySelector("dialog") &&
        document.querySelectorAll("dialog:modal").length === 1)) throw Error("仓库与目录选择应复用项目设置弹窗");
  };
  const capture = async path => {
    await checkDialog();
    if (await page.evaluate(() => [document.documentElement, ...document.querySelectorAll("dialog:modal, dialog:modal .ui-dialog-body")]
      .some(el => el.scrollWidth > el.clientWidth + 1))) throw Error("页面或弹窗出现横向溢出");
    await page.screenshot({ path });
  };
  await page.setViewportSize({ width: 1440, height: 900 });
  await button("项目").click();
  await button("管理项目 测试").click();
  const settings = await page.getByRole("dialog", { name: "项目设置" }).elementHandle();
  const root = await input("简介").inputValue();
  const archiveHelp = button("归档说明");
  await archiveHelp.press("Enter");
  const tip = page.getByRole("tooltip");
  await tip.filter({ hasText: "归档后历史只读，可在此恢复" }).waitFor();
  await archiveHelp.press("Escape");
  await tip.waitFor({ state: "hidden" });
  await checkDialog();
  await input("简介").fill("待保存的项目简介");
  await archiveHelp.click();
  await tip.filter({ hasText: "归档不会保存上面的修改" }).waitFor();
  await tab("Git 仓库").click();
  await page.getByText("尚未添加仓库", { exact: true }).waitFor();
  await button("添加仓库").click();
  await checkDialog();
  await input("仓库名称").fill("用户端");
  await button("浏览本机目录").click();
  await page.getByRole("navigation", { name: "目录层级" }).waitFor();
  await checkDialog();
  await page.keyboard.press("Escape");
  await button("浏览本机目录").waitFor();
  if (!await button("浏览本机目录").evaluate(node => node === document.activeElement)) throw Error("未恢复目录选择焦点");
  await button("浏览本机目录").click();
  await page.getByRole("navigation", { name: "目录层级" }).waitFor();
  await capture("desktop-directory.png");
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
  await page.setViewportSize({ width: 900, height: 720 });
  await capture("medium-trusted.png");
  await page.setViewportSize({ width: 390, height: 844 });
  await capture("narrow-trusted.png");
  await button("撤销信任").click();
  await button("信任此脚本").waitFor();
  if (await button("信任此脚本").isEnabled()) throw Error("撤销后仍保留旧确认");
  await input("仓库名称").fill("新版用户端");
  await button("保存仓库设置").click();
  await button("返回仓库列表").click();
  await button("管理仓库 新版用户端").waitFor();
  await capture("narrow-list.png");
  await button("管理仓库 新版用户端").click();
  await button("移除仓库").click();
  await capture("narrow-remove.png");
  await button("确认移除").click();
  await page.getByText("尚未添加仓库", { exact: true }).waitFor();
  await tab("基本设置").click();
  await checkDialog();
  if (await input("简介").inputValue() !== "待保存的项目简介" ||
      !await tab("基本设置").evaluate(el => el === document.activeElement)) throw Error("未恢复项目草稿或焦点");
  return "repositories-e2e passed";
}
