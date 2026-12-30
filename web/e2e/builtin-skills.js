async page => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const button = name => page.getByRole("button", { name, exact: true });
  await button("工作区设置").click();
  await button("技能库").click();
  const list = page.getByRole("region", { name: "技能列表" });
  await list.waitFor();
  const links = list.getByRole("button", { name: /ct0x-.* 内置/ });
  await list.getByText(/暂无技能|ct0x-/).first().waitFor();
  await page.screenshot({ path: "library.png" });
  if (await links.count() !== 2) throw Error("工作区缺少内置技能");
  const detail = page.getByRole("region", { name: "技能详情" });
  for (const [name, source] of [["ct0x-skill-creator", "chindden/skill-creator"], ["ct0x-darwin-skill", "alchaincyf/darwin-skill"]]) {
    await button(name + " 内置").click();
    await detail.getByRole("heading", { name, exact: true }).waitFor();
    await detail.getByLabel("技能正文").filter({ hasText: source }).waitFor();
    await page.screenshot({ path: name + ".png" });
    await button("返回技能库").click();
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
