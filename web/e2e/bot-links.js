async page => {
  page.setDefaultTimeout(15000);
  const button = (host, name) => host.getByRole("button", { name, exact: true });
  await page.setViewportSize({ width: 1440, height: 900 });
  const notice = page.locator(".member-notice").filter({ hasText: "已加入频道" });
  const admin = button(notice, "查看成员 频道管理员");
  await admin.locator("svg").waitFor();
  await admin.click();
  const menu = page.getByRole("menu", { name: /^频道管理员/ });
  await menu.waitFor();
  await page.screenshot({ path: "joined.png", animations: "disabled" });
  await page.keyboard.press("Escape");
  if (!await admin.evaluate(node => document.activeElement === node)) throw Error("关闭资料卡后未返回通知入口");
  await button(page, "添加附件或引用文件、任务").click();
  await page.getByRole("menuitem", { name: "频道产物", exact: true }).click();
  const artifacts = page.getByRole("dialog", { name: "项目产物" });
  await button(artifacts, "关闭产物").click();
  await artifacts.waitFor({ state: "hidden" });
  await admin.waitFor();
  await button(page.getByRole("group", { name: "会话导航" }), "Bot").click();
  await button(page.locator("#project-list"), "小云").click();
  const user = page.locator(".message[data-outgoing=true] .chat-markdown");
  const answer = page.locator(".message[data-outgoing=false] .chat-markdown");
  await answer.filter({ hasText: "稍后交给" }).waitFor();
  if (await user.getByRole("button", { name: /频道管理员/ }).count()) throw Error("私聊沿用了频道资料入口");
  const original = await user.textContent();
  await button(page, "工作区设置").click();
  await button(page, "通用设置").click();
  await button(page, "English").click();
  await button(page, "Back to workspace").click();
  await button(user, "View Bot 记忆管理员").waitFor();
  if (await user.textContent() !== original) throw Error("切换语言改变了聊天内容");
  await page.screenshot({ path: "direct-en.png", animations: "disabled" });
  await button(page, "Workspace settings").click();
  await button(page, "General").click();
  await button(page, "简体中文").click();
  await button(page, "返回工作区").click();
  await button(user, "查看 Bot 记忆管理员").waitFor();
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await answer.scrollIntoViewIfNeeded();
    await page.screenshot({ path: "references-" + width + ".png", animations: "disabled" });
    if (await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)) throw Error("消息横向溢出");
  }
  for (const [message, names] of [[user, ["小云", "记忆管理员"]], [answer, ["记忆管理员", "小圆"]]]) {
    for (const name of names) {
      const link = button(message, "查看 Bot " + name);
      if (await link.count() !== 1 || !await link.locator("svg").isVisible()) throw Error("缺少 Bot 头像或入口 " + name);
    }
  }
  if (await answer.locator("code button, a button").count()) throw Error("代码或链接中嵌套了 Bot 入口");
  const open = button(answer, "查看 Bot 记忆管理员");
  await open.press("Enter");
  const profile = page.getByRole("region", { name: "Bot 工作区" });
  const field = name => profile.getByRole("textbox", { name, exact: true }).inputValue();
  if (await field("名称") !== "记忆管理员" || await field("角色") !== "管理记忆") throw Error("打开了其他 Bot 的资料");
  return "bot-links-e2e passed";
}
