async page => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const button = name => page.getByRole("button", { name, exact: true });
  await button("工作区设置").click();
  await page.locator('#settings-navigation [data-route="skills"]').click();
  const list = page.getByRole("region", { name: "技能列表" });
  await list.waitFor();
  const links = list.getByRole("button", { name: /ct0x-.* 内置/ });
  await list.getByText(/暂无技能|ct0x-/).first().waitFor();
  await page.screenshot({ path: "library.png" });
  if (await links.count() !== 2) throw Error("工作区缺少内置技能");
  const detail = page.getByRole("dialog", { name: "技能详情" });
  for (const [name, source] of [["ct0x-skill-creator", "chindden/skill-creator"], ["ct0x-darwin-skill", "alchaincyf/darwin-skill"]]) {
    await button(name + " 内置").click();
    await detail.getByRole("heading", { name, exact: true }).waitFor();
    await detail.getByLabel("技能正文").filter({ hasText: source }).waitFor();
    if (await detail.getByText(/^(查看工作方式|工具权限)$/).count()) throw Error("设置详情仍包含折叠正文或工具权限");
    await detail.getByRole("button", { name: "修改范围" }).click({ trial: true });
    await page.screenshot({ path: name + ".png" });
    await button("关闭技能详情").click();
    await list.waitFor();
  }
  await button("返回工作区").click();
  const sidebar = page.locator("#project-list");
  await sidebar.getByRole("button", { name: "Bot", exact: true }).click();
  const assistant = sidebar.getByRole("button", { name: "技能助手", exact: true });
  await assistant.hover();
  await button("管理 技能助手").click();
  await page.getByRole("menuitem", { name: "编辑 Bot", exact: true }).click();
  const editor = page.getByRole("region", { name: "Bot 工作区", exact: true });
  await editor.getByRole("textbox", { name: "技能", exact: true }).fill("ct0x-skill-creator");
  await editor.getByRole("option", { name: /ct0x-skill-creator/ }).waitFor();
  for (const width of [390, 1440]) {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    const overlapped = await editor.evaluate(async node => {
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
      const list = node.querySelector('[role="listbox"]').getBoundingClientRect();
      const model = node.querySelector(".model-trigger").getBoundingClientRect();
      const submit = node.querySelector('button[type="submit"]').getBoundingClientRect();
      return list.top < model.bottom || list.bottom > submit.top || node.scrollWidth > node.clientWidth;
    });
    if (overlapped) throw Error("技能候选遮挡其他控件或超出资料区 " + width);
  }
  const [response] = await Promise.all([
    page.waitForResponse(r => r.request().method() === "PUT" && new URL(r.url()).pathname.startsWith("/api/v1/bots/")),
    editor.getByRole("button", { name: "保存更改", exact: true }).click(),
  ]);
  if (!response.ok() || (await response.json()).skills?.join() !== "ct0x-skill-creator") throw Error("未保存内置技能");
  await assistant.click();
  const message = page.getByRole("textbox", { name: "消息", exact: true });
  await message.fill("请把核对引用的步骤整理为技能草稿。");
  await message.press("Enter");
  await page.getByText("已收到", { exact: true }).first().waitFor();
  return "builtin-skills-e2e passed";
}
