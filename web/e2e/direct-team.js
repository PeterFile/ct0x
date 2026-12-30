async page => {
  page.setDefaultTimeout(15000);
  const button = (name, scope = page) => scope.getByRole("button", { name, exact: true });
  const composer = page.getByRole("textbox", { name: "消息", exact: true });
  const nav = page.getByRole("group", { name: "会话导航" });
  const team = page.getByRole("region", { name: "Bot 团队方案" });
  const assertBots = async expected => {
    const bots = await page.evaluate(async () => {
      const response = await fetch("/api/v1/bots");
      if (!response.ok) throw Error("无法读取工作区 Bot");
      return (await response.json()).items.map(bot => bot.name).sort();
    });
    if (JSON.stringify(bots) !== JSON.stringify(expected.sort())) throw Error("工作区 Bot 名单不符");
    const body = await page.locator(".message-stream").innerText();
    if (body.includes("proposal") || body.includes("模型的中间提案")) throw Error("直接展示了模型内部提案");
  };
  const request = async content => {
    await composer.fill(content);
    await composer.press("Enter");
  };
  await page.setViewportSize({ width: 1440, height: 900 });
  await button("Bot", nav).click();
  await button("总管", page.locator("#project-list")).click();
  await composer.fill("产品发布");
  const planner = button("dr eggbot · 规划 Bot 团队");
  await planner.hover();
  await page.getByRole("tooltip", { name: "组队", exact: true }).waitFor();
  await planner.click();
  if (!(await composer.inputValue()).startsWith("dr eggbot") || !(await composer.inputValue()).endsWith("产品发布")) {
    throw Error("引导入口丢失草稿");
  }
  await composer.press("Enter");
  await button("创建 2 个 Bot", team.first()).waitFor();
  await assertBots(["总管"]);
  await page.screenshot({ path: "review-team.png", animations: "disabled" });
  await button("创建 2 个 Bot", team.first()).click();
  await button("与市场调研员私聊", team.first()).waitFor();
  await assertBots(["总管", "市场调研员", "文案助手"]);
  await page.setViewportSize({ width: 390, height: 844 });
  await request("请帮我创建一个负责校对的 Bot");
  await button("与校对员私聊", team.nth(1)).waitFor();
  await assertBots(["总管", "市场调研员", "文案助手", "校对员"]);
  await page.screenshot({ path: "automatic-bot.png", animations: "disabled" });
  await request("dr eggbot，规划财务助手");
  await button("忽略", team.nth(2)).click();
  await team.nth(2).getByText("已忽略", { exact: true }).waitFor();
  await page.reload();
  await team.nth(2).getByText("已忽略", { exact: true }).waitFor();
  if (await button("忽略").count()) throw Error("已处理方案重新出现可执行操作");
  if (await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)) throw Error("窄屏溢出");
  await assertBots(["总管", "市场调研员", "文案助手", "校对员"]);
  const completed = page.locator(".message-stream").getByText("已整理营业报表。", { exact: true });
  for (const [i, period] of ["上周", "本周"].entries()) {
    await request("整理" + period + "的营业报表");
    await completed.nth(i).waitFor();
    if (await team.count() !== 3) throw Error("第三次之前就提出建专员");
  }
  await request("整理今天的营业报表");
  const specialist = team.nth(3);
  await button("创建 1 个 Bot", specialist).waitFor();
  await specialist.getByText("报表专员", { exact: true }).waitFor();
  await assertBots(["总管", "市场调研员", "文案助手", "校对员"]);
  await page.screenshot({ path: "suggest-specialist.png", animations: "disabled" });
  await button("忽略", specialist).click();
  await specialist.getByText("已忽略", { exact: true }).waitFor();
  await request("整理昨天的营业报表");
  await completed.nth(2).waitFor();
  if (await team.count() !== 4 || await button("忽略").count()) throw Error("重复提出已忽略的方案");
  await assertBots(["总管", "市场调研员", "文案助手", "校对员"]);
  await button("与校对员私聊", team.nth(1)).click();
  await page.getByRole("heading", { name: "校对员", exact: true }).waitFor();
  await composer.waitFor();
  await page.setViewportSize({ width: 1440, height: 900 });
  await button("工作区设置").click();
  const query = page.getByRole("searchbox", { name: "查找设置项" });
  await query.fill("language");
  await query.press("Enter");
  await button("English").click();
  await button("Back to workspace").click();
  const translated = button("dr eggbot · Plan a Bot team");
  await translated.hover();
  await page.getByRole("tooltip", { name: "Plan team", exact: true }).waitFor();
  await page.screenshot({ path: "planner-language.png", animations: "disabled" });
  return "direct-team-e2e passed";
}
